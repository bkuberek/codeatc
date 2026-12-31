package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The quiet coordinator (messaging.md, "Digest"): the console holds a coordinator's messages of the Digest classes its
// project holds, and delivers them with the next message that wakes it, or as one digest of its own.

// digestRoom is the room a carrier's body leaves for what rides along: at least the line that counts it.
const digestRoom = 512

// heldBySwitch is the condition, on a message aliased alias, that its sender is stopped by a kill switch, so desired
// state holds it back (coordinators.md, "Kill switches"): a coordinator, worker or role session of a paused project,
// and a coordinator or a standing role's session while hands-off is on. handsOff is the placeholder of the hands-off
// switch's value.
func heldBySwitch(alias, handsOff string) string {
	return `EXISTS (SELECT 1 FROM sessions f LEFT JOIN projects fp ON fp.id = f.project_id
                    WHERE ` + alias + `.from_kind = 'session' AND f.lane_id = ` + alias + `.from_id AND f.role <> 'driven'
                      AND (coalesce(fp.paused, false) OR (` + handsOff + `::boolean AND (f.role = 'coordinator'
                        OR EXISTS (SELECT 1 FROM project_roles r WHERE r.project_id = f.project_id AND r.slug = f.role
                                     AND r.lifecycle = 'standing')))))`
}

// heldCond is the condition that a message, aliased alias, is held: queued with a Digest class and carried by nothing.
func heldCond(alias string) string {
	return alias + ".digest_class IS NOT NULL AND " + alias + ".digest_id IS NULL AND " + alias + ".state = 'queued'"
}

type laneEconomy struct {
	Role    string          `db:"role"`
	State   string          `db:"state"`
	Economy json.RawMessage `db:"economy"`
}

type messageSender struct {
	FromKind string `db:"from_kind"`
	FromID   string `db:"from_id"`
}

// digestHold is the Digest class to hold a new message under, or "" when it is delivered as any message: it is held
// only for a live coordinator whose project holds its class, and never when its deadline falls within the hold or
// when it replies to a message the coordinator sent, which answers the coordinator's own question.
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
	if m.ReplyTo != "" {
		parent, err := queryOne[messageSender](ctx, q.db, "SELECT from_kind, from_id FROM messages WHERE id = $1", m.ReplyTo)
		if err != nil {
			return "", e, fmt.Errorf("store: digest hold: reply target: %w", err)
		}
		if parent.FromKind == FromSession && parent.FromID == m.ToLaneID {
			return "", e, nil
		}
	}
	return class, e, nil
}

// attachRiders makes a lane's held messages ride along with a message that wakes it: each held message's digest_id
// becomes the carrier's, so desired state offers them in its body and they follow its moves. A carrier that desired
// state holds back, because a kill switch stops its sender, carries nothing: the held messages stay held, for the
// hold's end and Deliver now. It returns how many it attached.
func (q *Queries) attachRiders(ctx context.Context, carrier Message) (int64, error) {
	// A body that leaves no room to name what rides along carries nothing: the held messages wait for the next carrier.
	if carrier.ToLaneID == nil || carrier.State != MsgQueued || carrier.DigestClass != nil || len(carrier.Body) > MaxBodyBytes-digestRoom {
		return 0, nil
	}
	handsOff, err := q.HandsOff(ctx)
	if err != nil {
		return 0, err
	}
	res, err := q.exec(ctx, `
UPDATE messages SET digest_id = $1, updated_at = $3
WHERE to_lane_id = $2 AND `+heldCond("messages")+` AND id <> $1
  AND NOT EXISTS (SELECT 1 FROM messages c WHERE c.id = $1 AND `+heldBySwitch("c", "$4")+`)`,
		carrier.ID, *carrier.ToLaneID, q.nowMs(), handsOff)
	if err != nil {
		return 0, fmt.Errorf("store: attach held messages: %w", mapErr(err))
	}
	return res.RowsAffected(), nil
}

// releaseStrandedRiders holds again the messages that ride a carrier still queued and held back by a kill switch, on
// one lane, or on every lane when laneID is empty: a switch that came on after they attached would keep the console's
// own notices behind it.
func (q *Queries) releaseStrandedRiders(ctx context.Context, laneID string) error {
	handsOff, err := q.HandsOff(ctx)
	if err != nil {
		return err
	}
	if _, err := q.exec(ctx, `
UPDATE messages SET digest_id = NULL, updated_at = $2
WHERE digest_class IS NOT NULL AND digest_id IS NOT NULL AND state = 'queued' AND ($1 = '' OR to_lane_id = $1)
  AND EXISTS (SELECT 1 FROM messages c WHERE c.id = messages.digest_id AND c.state = 'queued' AND `+heldBySwitch("c", "$3")+`)`,
		laneID, q.nowMs(), handsOff); err != nil {
		return fmt.Errorf("store: release held messages: %w", mapErr(err))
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
WHERE `+heldCond("m")+` AND s.state <> 'ended'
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

// errEmptyDigest rolls back a digest that would carry nothing.
var errEmptyDigest = errors.New("store: the digest carries nothing")

// flushHook runs in a flush after it read what is held and before it stores the digest; nil but in tests.
var flushHook func(ctx context.Context, q *Queries) error

// FlushDigest delivers a lane's held messages now, as one digest of the console that carries them: the owner's
// Deliver now, the hold's end, and digest_max_items. It returns the digest, and false when nothing was held.
func (q *Queries) FlushDigest(ctx context.Context, laneID string) (Message, bool, error) {
	var out Message
	var flushed bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		if err := q.releaseStrandedRiders(ctx, laneID); err != nil {
			return err
		}
		var err error
		out, flushed, err = q.flushDigest(ctx, laneID)
		return err
	})
	if errors.Is(err, errEmptyDigest) {
		return Message{}, false, nil
	}
	return out, flushed, err
}

func digestBody(held int, oldest int64) string {
	noun := "messages"
	if held == 1 {
		noun = "message"
	}
	return fmt.Sprintf("[atc digest] %d held %s, the oldest from %s; delivered together because nothing else woke you.",
		held, noun, time.UnixMilli(oldest).UTC().Format("2006-01-02 15:04 UTC"))
}

type carriedCount struct {
	Held   int    `db:"held"`
	Oldest *int64 `db:"oldest"`
}

// flushDigest stores the digest and attaches what is held. Every write transaction takes the events lock first, so
// no carrier attaches between the read and the digest; the digest still counts what it carried, and one that carries
// nothing fails with errEmptyDigest, which rolls it back, so the coordinator never wakes to an empty digest.
func (q *Queries) flushDigest(ctx context.Context, laneID string) (Message, bool, error) {
	held, err := q.heldDigests(ctx, laneID)
	if err != nil || len(held) == 0 {
		return Message{}, false, err
	}
	if flushHook != nil {
		if err := flushHook(ctx, q); err != nil {
			return Message{}, false, err
		}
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
	generation := s.Generation
	msg, _, err := q.createMessage(ctx, NewMessage{Address: protocol.AddressLane + laneID, ToLaneID: laneID,
		ToGeneration: &generation, FromKind: FromSystem, FromID: SystemActor.ID, SenderSeq: seq, Kind: MsgNotice,
		Body: digestBody(h.Held, h.Oldest), Class: ClassWake})
	if err != nil {
		return Message{}, false, err
	}
	c, err := queryOne[carriedCount](ctx, q.db,
		"SELECT count(*) AS held, min(created_at) AS oldest FROM messages WHERE digest_id = $1", msg.ID)
	if err != nil {
		return Message{}, false, fmt.Errorf("store: digest: %w", err)
	}
	switch {
	case c.Held == 0:
		return Message{}, false, errEmptyDigest
	case c.Held != h.Held || *c.Oldest != h.Oldest:
		msg.Body = digestBody(c.Held, *c.Oldest)
		if _, err := q.exec(ctx, "UPDATE messages SET body = $2 WHERE id = $1", msg.ID, msg.Body); err != nil {
			return Message{}, false, fmt.Errorf("store: digest: %w", mapErr(err))
		}
	}
	return msg, true, nil
}

type heldClass struct {
	Class string `db:"digest_class"`
}

// FlushDueDigests delivers every digest whose time has come: the oldest held message has waited the project's hold,
// as many as digest_max_items are held, the hold is 0 now, or a held message's class is no longer one the project
// holds. Messages that ride a carrier a kill switch holds back are held again first. The console runs it every 30
// seconds. It returns the machines of the lanes it flushed, which have to read desired state again.
func (q *Queries) FlushDueDigests(ctx context.Context) ([]string, error) {
	if err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		return q.releaseStrandedRiders(ctx, "")
	}); err != nil {
		return nil, err
	}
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
		due, err := q.digestDue(ctx, h, e, now)
		if err != nil {
			return machines, err
		}
		if !due {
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

// digestDue says whether a lane's held messages are to be delivered now.
func (q *Queries) digestDue(ctx context.Context, h heldDigest, e Economy, now int64) (bool, error) {
	if e.DigestHoldMinutes <= 0 || h.Held >= e.DigestMaxItems ||
		h.Oldest+int64(e.DigestHoldMinutes)*time.Minute.Milliseconds() <= now {
		return true, nil
	}
	classes, err := queryAll[heldClass](ctx, q.db,
		"SELECT DISTINCT m.digest_class FROM messages m WHERE m.to_lane_id = $1 AND "+heldCond("m"), h.LaneID)
	if err != nil {
		return false, fmt.Errorf("store: held classes: %w", err)
	}
	for _, c := range classes {
		if !slices.Contains(e.DigestClasses, c.Class) {
			return true, nil
		}
	}
	return false, nil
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
// carried message's delivery and admission are its carrier's. A carrier that is replied was delivered, so its
// riders are admitted: a reply is to the carrier alone.
func (q *Queries) moveRiders(ctx context.Context, carrier Message, to string, t Transition) error {
	switch to {
	case MsgAtWorker, MsgHandedOff, MsgAdmitted, MsgRefused, MsgExpired:
	case MsgReplied:
		to, t = MsgAdmitted, Transition{Actor: t.Actor, DeliveredVia: t.DeliveredVia}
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

// readdressHeld moves the messages the console holds for a lane, and the riders of its carriers that have not left the
// console, to the lane's new generation: a new conversation of the coordinator gets what was held for the old one.
// They stay held, with the time they were first held and their deadlines (messaging.md, "Digest").
func (q *Queries) readdressHeld(ctx context.Context, laneID string, generation int) error {
	if _, err := q.exec(ctx, `
UPDATE messages SET to_generation = CASE WHEN to_generation IS NULL THEN NULL ELSE $2::int END, digest_id = NULL, updated_at = $3
WHERE to_lane_id = $1 AND digest_class IS NOT NULL AND state = 'queued'
  AND ((to_generation IS NOT NULL AND to_generation < $2::int)
    OR digest_id IN (SELECT c.id FROM messages c WHERE c.to_lane_id = $1 AND c.state = 'queued'
                       AND c.to_generation IS NOT NULL AND c.to_generation < $2::int))`,
		laneID, generation, q.nowMs()); err != nil {
		return fmt.Errorf("store: readdress held messages: %w", mapErr(err))
	}
	return nil
}
