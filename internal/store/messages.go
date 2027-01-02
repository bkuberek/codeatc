package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Message states, kinds, reasons and routes from the messages table.
const (
	MsgQueued    = "queued"
	MsgAtWorker  = "at_worker"
	MsgHandedOff = "handed_off"
	MsgAdmitted  = "admitted"
	MsgReplied   = "replied"
	MsgRefused   = "refused"
	MsgExpired   = "expired"

	MsgInstruction = "instruction"
	MsgNotice      = "notice"
	MsgAnswer      = "answer"

	FromSession = "session"
	FromOwner   = "owner"
	FromSystem  = "system"

	ReasonTimedOut           = "timed_out"
	ReasonGenerationEnded    = "generation_ended"
	ReasonUndeliverable      = "undeliverable"
	ReasonChannelUnavailable = "channel_unavailable"
	// ReasonAttachmentUnavailable is atcd's refusal of a message whose files it could not fetch.
	ReasonAttachmentUnavailable = "attachment_unavailable"
)

// Message defaults from messaging.md and data-model.md.
const (
	MaxBodyBytes      = 8192
	DefaultStaleAfter = 10 * time.Minute
	DefaultExpiresIn  = 24 * time.Hour
	// DesiredMessageLimit is how many queued messages desired state carries.
	DesiredMessageLimit = 50

	// The guards of messaging.md, "Guards".
	SenderTargetLimit    = 20
	SenderTargetWindow   = 10 * time.Minute
	ProjectMessageLimit  = 300
	ProjectMessageWindow = time.Hour
	BroadcastLimit       = 5
	BroadcastWindow      = time.Hour
)

// messageMoves is RopeShift's moves table, as data-model.md copies it.
var messageMoves = map[string][]string{
	MsgQueued:    {MsgAtWorker, MsgExpired},
	MsgAtWorker:  {MsgHandedOff, MsgAdmitted, MsgReplied, MsgRefused, MsgExpired},
	MsgHandedOff: {MsgAdmitted, MsgReplied, MsgRefused, MsgExpired},
	MsgAdmitted:  {MsgReplied},
	MsgExpired:   {MsgAdmitted, MsgReplied},
}

// MessageMoveAllowed reports whether a message may move from one state to
// another.
func MessageMoveAllowed(from, to string) bool { return slices.Contains(messageMoves[from], to) }

// deliverySteps are the states a message passes on its way to an answer, in order.
var deliverySteps = []string{MsgQueued, MsgAtWorker, MsgHandedOff, MsgAdmitted, MsgReplied}

// MessagePassed reports whether a message in state stored has gone past the
// step reported on its way to an answer: an admitted report of a message that
// was replied to meanwhile, say. A refused or expired message has passed
// nothing, since it may still be admitted late or refused.
func MessagePassed(stored, reported string) bool {
	s, r := slices.Index(deliverySteps, stored), slices.Index(deliverySteps, reported)
	return s >= 0 && r >= 0 && r < s
}

var (
	messageKinds   = []string{MsgInstruction, MsgNotice, MsgAnswer}
	messageFroms   = []string{FromSession, FromOwner, FromSystem}
	messageReasons = []string{ReasonTimedOut, ReasonGenerationEnded, ReasonUndeliverable, ReasonChannelUnavailable, ReasonAttachmentUnavailable}
	messageRoutes  = []string{"codex_queue", "claude_socket", "claude_hook", "tmux_keys"}
)

// Message is one row of messages: one recipient of one message.
type Message struct {
	Item         *string `db:"item"`
	ID           string  `db:"id"`
	Envelope     int     `db:"envelope"`
	Address      string  `db:"address"`
	BroadcastID  *string `db:"broadcast_id"`
	ToLaneID     *string `db:"to_lane_id"` // nil for the owner's inbox (address owner) and the console (address console)
	ToGeneration *int    `db:"to_generation"`
	ThreadID     string  `db:"thread_id"`
	FromKind     string  `db:"from_kind"`
	FromID       string  `db:"from_id"`
	SenderSeq    int64   `db:"sender_seq"`
	ReplyTo      *string `db:"reply_to"`
	Kind         string  `db:"kind"`
	Body         string  `db:"body"`
	CreatedAt    int64   `db:"created_at"`
	StaleAt      int64   `db:"stale_at"`
	ExpiresAt    int64   `db:"expires_at"`
	ReplyBy      *int64  `db:"reply_by"`
	Traceparent  *string `db:"traceparent"`
	State        string  `db:"state"`
	Reason       *string `db:"reason"`
	Reply        *string `db:"reply"`
	DeliveredVia *string `db:"delivered_via"`
	UpdatedAt    int64   `db:"updated_at"`
	// ReadAt is when the owner read a message of the inbox, nil while it is unread or for a message to a lane.
	ReadAt *int64 `db:"read_at"`
	// ItemProjectID fixes the item context when the message is sent.
	ItemProjectID *string `db:"item_project_id"`
	// RequestID is the owner request the message carries, answers or settles (owner-requests.md), nil for none.
	RequestID *string `db:"request_id"`
	// ScheduleID is the schedule that sent the owner's message (schedules.md), nil for any other.
	ScheduleID *string `db:"schedule_id"`
	// AboutLaneID is the session a notice of the console to the owner is about, which decides where the owner's reply
	// goes (messaging.md, "Replies to notices of the console"); nil for a notice about no session and any other message.
	AboutLaneID *string `db:"about_lane_id"`
	NoticeKind  string  `db:"notice_kind"`
	// DigestClass is the Digest class of a message the console held for a coordinator (messaging.md, "Digest"), nil
	// for every other; DigestID the message whose delivery carried it, nil while it is held.
	DigestClass *string `db:"digest_class"`
	DigestID    *string `db:"digest_id"`
}

// Notice kinds are written only by console code, not by senders.
const (
	NoticeAcknowledgement = "acknowledgement"
	NoticeInputWaiting    = "input_waiting"
)

const messageCols = `id, envelope, address, broadcast_id, to_lane_id, to_generation, thread_id, from_kind, from_id,
  sender_seq, reply_to, kind, body, created_at, stale_at, expires_at, reply_by, traceparent, state, reason,
  reply, delivered_via, updated_at, read_at, request_id, schedule_id, about_lane_id, notice_kind, digest_class, digest_id, item, item_project_id`

// NewMessage is a message to store for one recipient.
type NewMessage struct {
	ItemProjectID string // explicit destination project for owner broadcasts and role sends
	Item          string
	ID            string // client-generated ULID; generated when empty
	Address       string // as the sender wrote it
	BroadcastID   string // shared by the rows of one project broadcast
	ToLaneID      string // empty for the owner's inbox and for the console
	ToGeneration  *int
	ThreadID      string // the first message's ID; replies inherit it
	FromKind      string
	FromID        string
	SenderSeq     int64
	ReplyTo       string
	Kind          string
	Body          string
	StaleAt       int64 // defaults to created_at + DefaultStaleAfter
	ExpiresAt     int64 // defaults to created_at + DefaultExpiresIn
	ReplyBy       *int64
	Traceparent   string
	Actor         Actor  // for message.changed; defaults from the sender
	RequestID     string // the owner request the message carries, answers or settles; empty for none
	ScheduleID    string // the schedule that sends the owner's message; empty for none
	NoticeKind    string // explicit console notice behavior; empty for ordinary notices
	AboutLaneID   string // the session a notice of the console to the owner is about; empty for none
	// Class is the console's class of the message for a coordinator's digest (messaging.md, "Digest"): ClassWake, one
	// of the Digest classes, or empty to derive it from the sender and kind (DigestClassOf).
	Class string
}

// CreateMessage stores a message for one recipient and writes message.changed.
// It is idempotent: a retry with the same ID, or the same sender, sender
// sequence and recipient lane, returns the stored message with created false.
// A message to a lane starts queued and bumps its machine's desired revision;
// a message to the owner (no lane) starts admitted, because the inbox admits
// it at once. A message with ReplyTo inherits its parent's thread and moves
// the parent to replied, when that move is allowed, with the body as the
// parent's reply. The request of a pending approval stays admitted: only the
// approval's decision answers it, and its notice to the coordinator waits for
// an admitted request (ApprovalsAwaitingNotice). So does the message of an open
// owner request: only one of its options answers it, and its outcome settles
// the message (settleRequestMessages).
func (q *Queries) CreateMessage(ctx context.Context, m NewMessage) (Message, bool, error) {
	if err := validateNewMessage(m); err != nil {
		return Message{}, false, err
	}
	var out Message
	var created bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		var err error
		out, created, err = q.createMessage(ctx, m)
		return err
	})
	return out, created, err
}

func validateNewMessage(m NewMessage) error {
	if err := protocol.CheckRequestItem(m.Item); err != nil {
		return invalid("%s", err)
	}
	switch {
	case len(m.Body) < 1 || len(m.Body) > MaxBodyBytes:
		return invalid("message body must be 1 to %d bytes", MaxBodyBytes)
	case !slices.Contains(messageKinds, m.Kind):
		return invalid("unknown message kind %q", m.Kind)
	case !slices.Contains(messageFroms, m.FromKind) || m.FromID == "":
		return invalid("message needs a sender kind and ID")
	case m.Address == "":
		return invalid("message needs an address")
	}
	return nil
}

func (q *Queries) createMessage(ctx context.Context, m NewMessage) (Message, bool, error) {
	now := q.nowMs()
	id := m.ID
	if id == "" {
		id = q.newID()
	}
	thread := m.ThreadID
	if thread == "" {
		thread = id
		if m.ReplyTo != "" {
			parent, err := q.GetMessage(ctx, m.ReplyTo)
			if err != nil {
				return Message{}, false, fmt.Errorf("store: reply target: %w", err)
			}
			thread = parent.ThreadID
		}
	}
	// Resolve the item project inside the send transaction, before any lane can move.
	itemProject := nullString(m.ItemProjectID)
	if m.Item != "" {
		lane := m.FromID
		if m.FromKind != FromSession {
			lane = m.ToLaneID
		}
		if lane != "" && itemProject == nil {
			session, err := q.GetSession(ctx, lane)
			if err != nil {
				return Message{}, false, err
			}
			itemProject = session.ProjectID
		}
	}
	stale, expires := m.StaleAt, m.ExpiresAt
	if stale == 0 {
		stale = now + DefaultStaleAfter.Milliseconds()
	}
	if expires == 0 {
		expires = now + DefaultExpiresIn.Milliseconds()
	}
	state := MsgQueued
	if m.ToLaneID == "" {
		state = MsgAdmitted
	}
	digestClass, economy, err := q.digestHold(ctx, m, now, expires)
	if err != nil {
		return Message{}, false, err
	}
	rows, err := q.db.Query(ctx, `
INSERT INTO messages (id, address, broadcast_id, to_lane_id, to_generation, thread_id, from_kind, from_id,
  sender_seq, reply_to, kind, body, created_at, stale_at, expires_at, reply_by, traceparent, state, updated_at, request_id,
  schedule_id, about_lane_id, notice_kind, digest_class, item, item_project_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $13, $19, $20, $21, $22, $23, $24, $25)
ON CONFLICT DO NOTHING
RETURNING `+messageCols,
		id, m.Address, nullString(m.BroadcastID), nullString(m.ToLaneID), m.ToGeneration, thread, m.FromKind,
		m.FromID, m.SenderSeq, nullString(m.ReplyTo), m.Kind, m.Body, now, stale, expires, m.ReplyBy,
		nullString(m.Traceparent), state, nullString(m.RequestID), nullString(m.ScheduleID), nullString(m.AboutLaneID), m.NoticeKind, nullString(digestClass), nullString(m.Item), itemProject)
	if err != nil {
		return Message{}, false, fmt.Errorf("store: create message: %w", mapErr(err))
	}
	inserted, err := collect(rows, scanStruct[Message])
	if err != nil {
		return Message{}, false, fmt.Errorf("store: create message: %w", mapErr(err))
	}
	if len(inserted) == 0 {
		existing, err := q.findExistingMessage(ctx, id, m)
		return existing, false, err
	}
	out := inserted[0]
	if m.ToLaneID != "" {
		if err := q.InvalidateIdleWorker(ctx, m.ToLaneID); err != nil {
			return Message{}, false, err
		}
		if _, err := q.exec(ctx, `
UPDATE machines SET desired_rev = nextval('desired_rev_seq'), updated_at = $2
WHERE id = (SELECT machine_id FROM sessions WHERE lane_id = $1)`, m.ToLaneID, now); err != nil {
			return Message{}, false, fmt.Errorf("store: create message: %w", mapErr(err))
		}
	}
	if err := q.emit(ctx, messageActor(m), "message.changed", Subject{SubjectMessage, out.ID}, messageEventData(out)); err != nil {
		return Message{}, false, err
	}
	if digestClass != "" {
		// The last item the digest holds flushes it at once.
		if held, err := q.heldDigests(ctx, m.ToLaneID); err != nil {
			return Message{}, false, err
		} else if len(held) > 0 && held[0].Held >= economy.DigestMaxItems {
			if _, _, err := q.flushDigest(ctx, m.ToLaneID); err != nil {
				return Message{}, false, err
			}
		}
	} else if _, err := q.attachRiders(ctx, out); err != nil {
		return Message{}, false, err
	}
	if m.ReplyTo != "" {
		pending, err := q.PendingApprovals(ctx, []string{m.ReplyTo})
		if err != nil {
			return Message{}, false, err
		}
		open, err := q.OpenRequestMessages(ctx, []string{m.ReplyTo})
		if err != nil {
			return Message{}, false, err
		}
		if _, request := open[m.ReplyTo]; !pending[m.ReplyTo] && !request {
			if _, _, err := q.settleReplied(ctx, m.ReplyTo, m.Body, messageActor(m)); err != nil {
				return Message{}, false, err
			}
		}
	}
	if err := q.enqueueOwnerMessage(ctx, out); err != nil {
		return Message{}, false, err
	}
	return out, true, nil
}

func (q *Queries) findExistingMessage(ctx context.Context, id string, m NewMessage) (Message, error) {
	existing, err := queryOne[Message](ctx, q.db, `SELECT `+messageCols+` FROM messages
		WHERE id = $1 OR (from_kind = $2 AND from_id = $3 AND sender_seq = $4 AND to_lane_id = $5)
		ORDER BY (id = $1) DESC LIMIT 1`, id, m.FromKind, m.FromID, m.SenderSeq, nullString(m.ToLaneID))
	if err != nil {
		return Message{}, fmt.Errorf("store: create message: duplicate not found: %w", err)
	}
	return existing, nil
}

// settleReplied moves a message to replied when a reply arrives and the move
// is allowed; any other state is left alone.
func (q *Queries) settleReplied(ctx context.Context, id, reply string, actor Actor) (Message, bool, error) {
	parent, err := q.lockMessage(ctx, id)
	if err != nil {
		return Message{}, false, err
	}
	if !MessageMoveAllowed(parent.State, MsgReplied) {
		return parent, false, nil
	}
	return q.transitionLocked(ctx, parent, MsgReplied, Transition{Reply: reply, Actor: actor})
}

func messageActor(m NewMessage) Actor {
	if m.Actor.Kind != "" {
		return m.Actor
	}
	switch m.FromKind {
	case FromOwner:
		return OwnerActor(m.FromID)
	case FromSession:
		return SessionActor(m.FromID)
	default:
		return SystemActor
	}
}

// messageEventData is the message row except body and reply, so message
// retention decides how long text lives.
func messageEventData(m Message) map[string]any {
	return map[string]any{
		"id": m.ID, "envelope": m.Envelope, "address": m.Address, "broadcast_id": m.BroadcastID,
		"to_lane_id": m.ToLaneID, "to_generation": m.ToGeneration, "thread_id": m.ThreadID,
		"from_kind": m.FromKind, "from_id": m.FromID, "sender_seq": m.SenderSeq, "reply_to": m.ReplyTo,
		"kind": m.Kind, "created_at": m.CreatedAt, "stale_at": m.StaleAt, "expires_at": m.ExpiresAt,
		"reply_by": m.ReplyBy, "state": m.State, "reason": m.Reason, "delivered_via": m.DeliveredVia,
		"updated_at": m.UpdatedAt, "request_id": m.RequestID, "schedule_id": m.ScheduleID, "about_lane_id": m.AboutLaneID, "notice_kind": m.NoticeKind,
		"item": m.Item, "item_project_id": m.ItemProjectID, "digest_class": m.DigestClass, "digest_id": m.DigestID,
	}
}

// CreateBroadcast stores one row per recipient lane, sharing the BroadcastID
// of base, in one transaction. Each row gets its own ID. A retry with the same
// sender sequence stores nothing new and returns the stored rows.
func (q *Queries) CreateBroadcast(ctx context.Context, base NewMessage, laneIDs []string) ([]Message, error) {
	if base.BroadcastID == "" {
		return nil, invalid("a broadcast needs a broadcast ID")
	}
	if len(laneIDs) == 0 {
		return nil, invalid("a broadcast needs recipients")
	}
	var out []Message
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		for _, lane := range laneIDs {
			m := base
			m.ID, m.ThreadID, m.ToLaneID = "", "", lane
			stored, _, err := q.CreateMessage(ctx, m)
			if err != nil {
				return err
			}
			out = append(out, stored)
		}
		return nil
	})
	return out, err
}

// Transition describes a message state change.
type Transition struct {
	Reason       string // timed_out, generation_ended, undeliverable or channel_unavailable
	Reply        string // the reply text, for replied
	DeliveredVia string // codex_queue, claude_socket, claude_hook or tmux_keys
	Actor        Actor  // defaults to system
}

// TransitionMessage moves a message along RopeShift's moves table and writes
// message.changed. Moving to the state the message is already in changes
// nothing and returns changed false, so a repeated message.report is safe.
// Any other move outside the table returns ErrInvalidTransition.
func (q *Queries) TransitionMessage(ctx context.Context, id, to string, t Transition) (Message, bool, error) {
	if t.Reason != "" && !slices.Contains(messageReasons, t.Reason) {
		return Message{}, false, invalid("unknown message reason %q", t.Reason)
	}
	if t.DeliveredVia != "" && !slices.Contains(messageRoutes, t.DeliveredVia) {
		return Message{}, false, invalid("unknown delivery route %q", t.DeliveredVia)
	}
	var out Message
	var changed bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		m, err := q.lockMessage(ctx, id)
		if err != nil {
			return err
		}
		out = m
		if m.State == to {
			return nil
		}
		out, changed, err = q.transitionLocked(ctx, m, to, t)
		return err
	})
	return out, changed, err
}

func (q *Queries) lockMessage(ctx context.Context, id string) (Message, error) {
	m, err := queryOne[Message](ctx, q.db, "SELECT "+messageCols+" FROM messages WHERE id = $1 FOR UPDATE", id)
	if err != nil {
		return Message{}, fmt.Errorf("store: message %s: %w", id, err)
	}
	return m, nil
}

func (q *Queries) transitionLocked(ctx context.Context, m Message, to string, t Transition) (Message, bool, error) {
	if !MessageMoveAllowed(m.State, to) {
		return m, false, fmt.Errorf("store: message %s %s -> %s: %w", m.ID, m.State, to, ErrInvalidTransition)
	}
	out, err := queryOne[Message](ctx, q.db, `
UPDATE messages SET state = $2, reason = coalesce($3, reason), reply = coalesce($4, reply),
  delivered_via = coalesce($5, delivered_via), updated_at = $6
WHERE id = $1 RETURNING `+messageCols,
		m.ID, to, nullString(t.Reason), nullString(t.Reply), nullString(t.DeliveredVia), q.nowMs())
	if err != nil {
		return m, false, fmt.Errorf("store: transition message: %w", err)
	}
	if m.ToLaneID != nil && (to == MsgAtWorker || to == MsgHandedOff || to == MsgAdmitted) {
		if err := q.InvalidateIdleWorker(ctx, *m.ToLaneID); err != nil {
			return m, false, err
		}
	}
	actor := t.Actor
	if actor.Kind == "" {
		actor = SystemActor
	}
	if err := q.emit(ctx, actor, "message.changed", Subject{SubjectMessage, m.ID}, messageEventData(out)); err != nil {
		return m, false, err
	}
	if err := q.moveRiders(ctx, out, to, t); err != nil {
		return m, false, err
	}
	if to == MsgRefused && out.RequestID != nil && out.ToLaneID != nil {
		// A request's message its coordinator never had: the console passes the request to the owner.
		if err := q.escalateUndelivered(ctx, *out.RequestID, *out.ToLaneID); err != nil {
			return m, false, err
		}
	}
	return out, true, nil
}

// ExpireMessages moves every queued, at_worker or handed_off message to a lane
// whose expires_at has passed to expired with reason timed_out, and returns how
// many it moved. The console runs it every few seconds. Owner inbox messages
// never expire. A message that rides a carrier (messaging.md, "Digest") moves
// with it instead, unless its carrier is settled and it is still open.
func (q *Queries) ExpireMessages(ctx context.Context) (int, error) {
	var n int
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		ids, err := queryAll[idRef](ctx, q.db, `
SELECT m.id FROM messages m
WHERE m.state IN ('queued', 'at_worker', 'handed_off') AND m.to_lane_id IS NOT NULL AND m.expires_at <= $1
  AND (m.digest_id IS NULL OR NOT EXISTS (SELECT 1 FROM messages c WHERE c.id = m.digest_id
                                            AND c.state IN ('queued', 'at_worker', 'handed_off')))
ORDER BY m.expires_at LIMIT 500`, q.nowMs())
		if err != nil {
			return fmt.Errorf("store: expire messages: %w", err)
		}
		for _, ref := range ids {
			m, err := q.lockMessage(ctx, ref.ID)
			if err != nil {
				return err
			}
			if !MessageMoveAllowed(m.State, MsgExpired) {
				continue
			}
			if _, _, err := q.transitionLocked(ctx, m, MsgExpired, Transition{Reason: ReasonTimedOut}); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

type idRef struct {
	ID string `db:"id"`
}

// settleMessages settles the open messages of a lane that can no longer be
// delivered: all of them when belowGeneration is nil (the lane ended), or those
// addressed to a generation older than *belowGeneration. Queued and at_worker
// messages expire and handed_off ones are refused, all with reason
// generation_ended.
func (q *Queries) settleMessages(ctx context.Context, laneID string, belowGeneration *int) error {
	ids, err := queryAll[idRef](ctx, q.db, `
SELECT id FROM messages
WHERE to_lane_id = $1 AND state IN ('queued', 'at_worker', 'handed_off')
  AND ($2::int IS NULL OR (to_generation IS NOT NULL AND to_generation < $2::int))
ORDER BY created_at`, laneID, belowGeneration)
	if err != nil {
		return fmt.Errorf("store: settle messages: %w", err)
	}
	for _, ref := range ids {
		m, err := q.lockMessage(ctx, ref.ID)
		if err != nil {
			return err
		}
		to := MsgExpired
		if m.State == MsgHandedOff {
			to = MsgRefused
		}
		if !MessageMoveAllowed(m.State, to) {
			continue
		}
		if _, _, err := q.transitionLocked(ctx, m, to, Transition{Reason: ReasonGenerationEnded}); err != nil {
			return err
		}
	}
	return nil
}

// GetMessage returns one message.
func (q *Queries) GetMessage(ctx context.Context, id string) (Message, error) {
	return queryOne[Message](ctx, q.db, "SELECT "+messageCols+" FROM messages WHERE id = $1", id)
}

// ListThread returns a thread's messages, oldest first.
func (q *Queries) ListThread(ctx context.Context, threadID string) ([]Message, error) {
	return queryAll[Message](ctx, q.db,
		"SELECT "+messageCols+" FROM messages WHERE thread_id = $1 ORDER BY created_at, (id <> thread_id), id", threadID)
}

// ListOpenMessages returns a lane's queued, at_worker and handed_off messages,
// oldest first.
func (q *Queries) ListOpenMessages(ctx context.Context, laneID string) ([]Message, error) {
	return queryAll[Message](ctx, q.db, `SELECT `+messageCols+` FROM messages
		WHERE to_lane_id = $1 AND state IN ('queued', 'at_worker', 'handed_off') ORDER BY created_at, id`, laneID)
}

// DesiredMessages returns the machine's messages that atcd has to deliver, oldest first, at most
// DesiredMessageLimit: the messages item of desired state. They are the queued ones and the ones atcd already
// holds (at_worker), because an atcd that restarts after it took a message and before it handed it off has to be
// offered it again; the atcd that has handed it off reports that, and the message leaves the list.
//
// A queued message is held back, and so left out, while its sender is stopped by a kill switch (coordinators.md,
// "Kill switches": a coordinator, worker or role session of a paused project, and a coordinator or a standing role's
// session while hands-off is on, roles.md, "Autonomy and kill switches"), and
// while its project has already had ProjectMessageLimit messages in the last ProjectMessageWindow (messaging.md,
// "Guards"): the messages past the limit wait, oldest first, until the window has room. The console's own notices
// (from_kind system) are held by neither: they bypass message holds (messaging.md, "What the recipient sees"), so a
// notice reaches a session of a saturated project, though it still counts toward the project's limit.
func (q *Queries) DesiredMessages(ctx context.Context, machineID string) ([]Message, error) {
	handsOff, err := q.HandsOff(ctx)
	if err != nil {
		return nil, err
	}
	now := q.nowMs()
	// The project hold is decided once per project, not once per message: a message waits when the project has a
	// ProjectMessageLimit+1-th message in the window and the message does not rank before it. That is the same as
	// counting, for each message, the project's messages of the window up to it and holding it past the limit, but
	// its cost does not grow with the square of the messages a looping project keeps storing (X121).
	return queryAll[Message](ctx, q.db, `
WITH cut AS MATERIALIZED (
  SELECT p.project_id,
    (SELECT m2.created_at FROM messages m2 JOIN sessions s2 ON s2.lane_id = m2.to_lane_id
     WHERE s2.project_id = p.project_id AND m2.created_at >= $4
     ORDER BY m2.created_at, m2.id LIMIT 1 OFFSET $5) AS cut_at,
    (SELECT m2.id FROM messages m2 JOIN sessions s2 ON s2.lane_id = m2.to_lane_id
     WHERE s2.project_id = p.project_id AND m2.created_at >= $4
     ORDER BY m2.created_at, m2.id LIMIT 1 OFFSET $5) AS cut_id
  FROM (SELECT DISTINCT project_id FROM sessions
        WHERE machine_id = $1 AND state <> 'ended' AND project_id IS NOT NULL) p
)
SELECT `+prefixed("m", messageCols)+` FROM messages m JOIN sessions s ON s.lane_id = m.to_lane_id
  LEFT JOIN cut c ON c.project_id = s.project_id
WHERE s.machine_id = $1 AND s.state <> 'ended' AND m.digest_class IS NULL
  AND (m.state = 'at_worker' OR (m.state = 'queued'
    AND NOT `+heldBySwitch("m", "$3")+`
    AND (m.from_kind = 'system' OR c.cut_at IS NULL OR (m.created_at, m.id) < (c.cut_at, c.cut_id))))
ORDER BY m.created_at, m.id LIMIT $2`,
		machineID, DesiredMessageLimit, handsOff, now-ProjectMessageWindow.Milliseconds(), ProjectMessageLimit)
}

func prefixed(alias, cols string) string {
	parts := strings.Split(cols, ",")
	for i, c := range parts {
		parts[i] = alias + "." + strings.TrimSpace(c)
	}
	return strings.Join(parts, ", ")
}

// CountMessagesToLane counts messages one sender created for one lane since a
// time: the 20 in 10 minutes loop guard.
func (q *Queries) CountMessagesToLane(ctx context.Context, fromID, toLaneID string, since int64) (int, error) {
	var n int
	err := q.db.QueryRow(ctx,
		"SELECT count(*) FROM messages WHERE from_id = $1 AND to_lane_id = $2 AND created_at >= $3",
		fromID, toLaneID, since).Scan(&n)
	return n, mapErr(err)
}

// CountProjectMessages counts messages created for the project's lanes since a
// time: the 300 per hour project guard.
func (q *Queries) CountProjectMessages(ctx context.Context, projectID string, since int64) (int, error) {
	var n int
	err := q.db.QueryRow(ctx, `SELECT count(*) FROM messages m JOIN sessions s ON s.lane_id = m.to_lane_id
		WHERE s.project_id = $1 AND m.created_at >= $2`, projectID, since).Scan(&n)
	return n, mapErr(err)
}

// CountBroadcasts counts the project broadcasts one sender sent since a time:
// the 5 per hour broadcast guard.
func (q *Queries) CountBroadcasts(ctx context.Context, fromID string, since int64) (int, error) {
	var n int
	err := q.db.QueryRow(ctx,
		"SELECT count(DISTINCT broadcast_id) FROM messages WHERE from_id = $1 AND broadcast_id IS NOT NULL AND created_at >= $2",
		fromID, since).Scan(&n)
	return n, mapErr(err)
}
