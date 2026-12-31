package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The quiet coordinator (messaging.md, "Digest"): the console holds a coordinator's messages of the Digest classes its
// project holds, and delivers them with the next message that wakes it, or as one digest of its own.

// digestRoom is the room a carrier's body leaves for what rides along: at least the line that counts it.
const digestRoom = 512

type laneEconomy struct {
	Role    string          `db:"role"`
	State   string          `db:"state"`
	Economy json.RawMessage `db:"economy"`
}

// digestHold is the Digest class to hold a new message under, or "" when it is delivered as any message: it is held
// only for a live coordinator whose project holds its class, and never when its deadline falls within the hold.
func (q *Queries) digestHold(ctx context.Context, m NewMessage, now, expires int64) (string, Economy, error) {
	class := DigestClassOf(m)
	if m.ToLaneID == "" || class == "" {
		return "", Economy{}, nil
	}
	l, err := queryOne[laneEconomy](ctx, q.db, `
SELECT s.role, s.state, coalesce(p.economy, '{}') AS economy
FROM sessions s LEFT JOIN projects p ON p.id = s.project_id WHERE s.lane_id = $1`, m.ToLaneID)
	if err != nil {
		return "", Economy{}, fmt.Errorf("store: digest hold: %w", err)
	}
	e := ParseEconomy(l.Economy)
	if l.Role != RoleCoordinator || l.State == StateEnded || !e.Holds(class) {
		return "", e, nil
	}
	until := now + int64(e.DigestHoldMinutes)*time.Minute.Milliseconds()
	if expires <= until || (m.ReplyBy != nil && *m.ReplyBy <= until) {
		return "", e, nil
	}
	return class, e, nil
}

// attachRiders makes a lane's held messages ride along with a message that wakes it: each held message's digest_id
// becomes the carrier's, so desired state offers them in its body and they follow its moves.
func (q *Queries) attachRiders(ctx context.Context, carrier Message) error {
	// A body that leaves no room to name what rides along carries nothing: the held messages wait for the next carrier.
	if carrier.ToLaneID == nil || carrier.State != MsgQueued || carrier.DigestClass != nil || len(carrier.Body) > MaxBodyBytes-digestRoom {
		return nil
	}
	if _, err := q.exec(ctx, `
UPDATE messages SET digest_id = $1, updated_at = $3
WHERE to_lane_id = $2 AND digest_class IS NOT NULL AND digest_id IS NULL AND state = 'queued' AND id <> $1`,
		carrier.ID, *carrier.ToLaneID, q.nowMs()); err != nil {
		return fmt.Errorf("store: attach held messages: %w", mapErr(err))
	}
	return nil
}

type heldDigest struct {
	LaneID    string  `db:"lane_id"`
	ProjectID *string `db:"project_id"`
	Held      int     `db:"held"`
	Oldest    int64   `db:"oldest"`
}

func (q *Queries) heldDigests(ctx context.Context, laneID string) ([]heldDigest, error) {
	rows, err := queryAll[heldDigest](ctx, q.db, `
SELECT m.to_lane_id AS lane_id, s.project_id, count(*) AS held, min(m.created_at) AS oldest
FROM messages m JOIN sessions s ON s.lane_id = m.to_lane_id
WHERE m.digest_class IS NOT NULL AND m.digest_id IS NULL AND m.state = 'queued' AND s.state <> 'ended'
  AND ($1 = '' OR m.to_lane_id = $1)
GROUP BY m.to_lane_id, s.project_id ORDER BY m.to_lane_id`, laneID)
	if err != nil {
		return nil, fmt.Errorf("store: held digests: %w", err)
	}
	return rows, nil
}

// HeldDigestCounts returns how many messages the console holds for each lane that has any: the "3 held" of a
// coordinator's card.
func (q *Queries) HeldDigestCounts(ctx context.Context) (map[string]int, error) {
	rows, err := q.heldDigests(ctx, "")
	if err != nil {
		return nil, err
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.LaneID] = r.Held
	}
	return out, nil
}

// FlushDigest delivers a lane's held messages now, as one digest of the console that carries them: the owner's
// Deliver now, the hold's end, and digest_max_items. It returns the digest, and false when nothing was held.
func (q *Queries) FlushDigest(ctx context.Context, laneID string) (Message, bool, error) {
	var out Message
	var flushed bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		var err error
		out, flushed, err = q.flushDigest(ctx, laneID)
		return err
	})
	return out, flushed, err
}

func (q *Queries) flushDigest(ctx context.Context, laneID string) (Message, bool, error) {
	held, err := q.heldDigests(ctx, laneID)
	if err != nil || len(held) == 0 {
		return Message{}, false, err
	}
	s, err := q.GetSession(ctx, laneID)
	if err != nil {
		return Message{}, false, err
	}
	seq, err := q.NextSenderSeq(ctx, FromSystem, SystemActor.ID)
	if err != nil {
		return Message{}, false, err
	}
	h := held[0]
	noun := "messages"
	if h.Held == 1 {
		noun = "message"
	}
	body := fmt.Sprintf("[atc digest] %d held %s, the oldest from %s; delivered together because nothing else woke you.",
		h.Held, noun, time.UnixMilli(h.Oldest).UTC().Format("2006-01-02 15:04 UTC"))
	generation := s.Generation
	msg, _, err := q.createMessage(ctx, NewMessage{Address: protocol.AddressLane + laneID, ToLaneID: laneID,
		ToGeneration: &generation, FromKind: FromSystem, FromID: SystemActor.ID, SenderSeq: seq, Kind: MsgNotice,
		Body: body, Class: ClassWake})
	if err != nil {
		return Message{}, false, err
	}
	return msg, true, nil
}

// FlushDueDigests delivers every digest whose time has come: the oldest held message has waited the project's hold,
// as many as digest_max_items are held, or the hold is 0 now. The console runs it every 30 seconds. It returns the
// machines of the lanes it flushed, which have to read desired state again.
func (q *Queries) FlushDueDigests(ctx context.Context) ([]string, error) {
	held, err := q.heldDigests(ctx, "")
	if err != nil {
		return nil, err
	}
	now := q.nowMs()
	var machines []string
	for _, h := range held {
		e := ParseEconomy(nil)
		if h.ProjectID != nil {
			p, err := q.GetProject(ctx, *h.ProjectID)
			if err != nil {
				return machines, err
			}
			e = p.EconomySettings()
		}
		if e.DigestHoldMinutes > 0 && h.Held < e.DigestMaxItems &&
			h.Oldest+int64(e.DigestHoldMinutes)*time.Minute.Milliseconds() > now {
			continue
		}
		msg, flushed, err := q.FlushDigest(ctx, h.LaneID)
		if err != nil {
			return machines, err
		}
		if flushed {
			if s, err := q.GetSession(ctx, *msg.ToLaneID); err == nil {
				machines = append(machines, s.MachineID)
			}
		}
	}
	return machines, nil
}

// DigestRiders returns the messages each carrier carries, by carrier, oldest first.
func (q *Queries) DigestRiders(ctx context.Context, carrierIDs []string) (map[string][]Message, error) {
	out := map[string][]Message{}
	if len(carrierIDs) == 0 {
		return out, nil
	}
	rows, err := queryAll[Message](ctx, q.db, "SELECT "+messageCols+
		" FROM messages WHERE digest_id = ANY($1::text[]) ORDER BY created_at, id", carrierIDs)
	if err != nil {
		return nil, fmt.Errorf("store: digest riders: %w", err)
	}
	for _, m := range rows {
		out[*m.DigestID] = append(out[*m.DigestID], m)
	}
	return out, nil
}

// moveRiders moves the messages a carrier carries to the state it moved to, with the same route and reason: a
// carried message's delivery and admission are its carrier's.
func (q *Queries) moveRiders(ctx context.Context, carrier Message, to string, t Transition) error {
	switch to {
	case MsgAtWorker, MsgHandedOff, MsgAdmitted, MsgRefused, MsgExpired:
	default:
		return nil
	}
	riders, err := queryAll[idRef](ctx, q.db,
		"SELECT id FROM messages WHERE digest_id = $1 AND state <> $2 ORDER BY created_at, id", carrier.ID, to)
	if err != nil {
		return fmt.Errorf("store: carried messages: %w", err)
	}
	for _, ref := range riders {
		m, err := q.lockMessage(ctx, ref.ID)
		if err != nil {
			return err
		}
		if !MessageMoveAllowed(m.State, to) {
			continue
		}
		if _, _, err := q.transitionLocked(ctx, m, to, t); err != nil {
			return err
		}
	}
	return nil
}
