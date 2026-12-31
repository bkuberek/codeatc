package store

import (
	"context"
	"fmt"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The owner's ways of closing a message of the inbox without a reply (messaging.md, "Owner inbox"). Both move the
// message to replied; an event of its own says which it was.
const (
	// InboxAnswered says the owner answered elsewhere, such as in the session's terminal.
	InboxAnswered = protocol.InboxAnswered
	// InboxDismissed says the message needs no answer.
	InboxDismissed = protocol.InboxDismissed
)

// What MarkInbox did to one message.
const (
	// MarkMarked: the message awaited the owner and is replied now.
	MarkMarked = protocol.InboxMarked
	// MarkUnchanged: the message was replied already, and nothing was written.
	MarkUnchanged = protocol.InboxUnchanged
	// MarkSkipped: the message does not await the owner (the console's own notice, the request of a pending
	// approval, which only the decision answers, or the message of an open owner request, which only one of its
	// options answers), and nothing was written.
	MarkSkipped = protocol.InboxSkipped
	// MarkNotFound: no message of the inbox has the ID.
	MarkNotFound = protocol.InboxNotFound
)

// MaxInboxMark is how many messages one MarkInbox names.
const MaxInboxMark = protocol.MaxInboxMark

// inboxCloseEvents is the event each way of closing writes.
var inboxCloseEvents = map[string]string{InboxAnswered: "message.marked_answered", InboxDismissed: "message.dismissed"}

// InboxMark is what MarkInbox did to one message.
type InboxMark struct {
	ID     string
	Result string // MarkMarked, MarkUnchanged, MarkSkipped or MarkNotFound
}

// awaitsOwner says whether a message of the inbox waits for the owner: a session sent it and nothing has answered
// it. The request of a pending approval is one too, but only its decision answers it (PendingApprovals).
func awaitsOwner(m Message) bool {
	return m.ToLaneID == nil && m.Address == protocol.AddressOwner && m.FromKind == FromSession && m.State == MsgAdmitted
}

// MarkInbox closes messages of the owner's inbox without a reply: as InboxAnswered when the owner answered
// elsewhere, or InboxDismissed when no answer is needed. A message that awaits the owner moves to replied with no
// reply text, and writes message.changed and message.marked_answered or message.dismissed with the owner as actor.
// Nothing is written for any other message: one already replied, however it got there, is MarkUnchanged, one that
// does not await the owner MarkSkipped, and an ID that names no message of the inbox MarkNotFound. The results
// follow the order of ids, once for each distinct ID.
func (q *Queries) MarkInbox(ctx context.Context, ids []string, as, owner string) ([]InboxMark, error) {
	eventType, ok := inboxCloseEvents[as]
	if !ok {
		return nil, invalid("a message is marked %s or %s", InboxAnswered, InboxDismissed)
	}
	ids = distinct(ids)
	if len(ids) == 0 || len(ids) > MaxInboxMark {
		return nil, invalid("a mark names 1 to %d messages", MaxInboxMark)
	}
	actor := OwnerActor(owner)
	var out []InboxMark
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		out = make([]InboxMark, 0, len(ids))
		// The rows are read without a lock, so a message that stays as it is is not written at all, not even a row
		// lock; the one that moves is locked before it does.
		found, err := q.InboxMessages(ctx, ids)
		if err != nil {
			return fmt.Errorf("store: mark inbox: %w", err)
		}
		pending, err := q.PendingApprovals(ctx, ids)
		if err != nil {
			return err
		}
		// The message of an open owner request is skipped too: only one of its options answers it.
		requests, err := q.OpenRequestMessages(ctx, ids)
		if err != nil {
			return err
		}
		for id := range requests {
			pending[id] = true
		}
		byID := make(map[string]Message, len(found))
		for _, m := range found {
			byID[m.ID] = m
		}
		for _, id := range ids {
			result, err := q.markOne(ctx, byID, pending, id, eventType, actor)
			if err != nil {
				return err
			}
			out = append(out, InboxMark{ID: id, Result: result})
		}
		return nil
	})
	return out, err
}

// markOne closes one message of MarkInbox, when it awaits the owner, and says what it did.
func (q *Queries) markOne(ctx context.Context, byID map[string]Message, pending map[string]bool, id, eventType string, actor Actor) (string, error) {
	m, ok := byID[id]
	switch {
	case !ok:
		return MarkNotFound, nil
	case m.State == MsgReplied:
		return MarkUnchanged, nil
	case !awaitsOwner(m) || pending[id]:
		return MarkSkipped, nil
	}
	m, err := q.lockMessage(ctx, id)
	if err != nil {
		return "", err
	}
	if !awaitsOwner(m) {
		return MarkUnchanged, nil
	}
	if _, _, err := q.transitionLocked(ctx, m, MsgReplied, Transition{Actor: actor}); err != nil {
		return "", err
	}
	if err := q.emit(ctx, actor, eventType, Subject{SubjectMessage, id}, map[string]any{"thread_id": m.ThreadID, "from_id": m.FromID}); err != nil {
		return "", err
	}
	return MarkMarked, nil
}

// SettleReplied moves a message to replied with a reply's text, as storing a reply to it does (CreateMessage): the
// owner's one answer to several messages of the inbox is a reply to one of them and settles the others with this.
// A message the move does not leave from, such as one replied already, is left alone and nothing is written, not
// even a row lock; changed says whether it moved.
func (q *Queries) SettleReplied(ctx context.Context, id, reply string, actor Actor) (Message, bool, error) {
	var out Message
	var changed bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		m, err := q.GetMessage(ctx, id)
		if err != nil {
			return fmt.Errorf("store: message %s: %w", id, err)
		}
		out = m
		if !MessageMoveAllowed(m.State, MsgReplied) {
			return nil
		}
		out, changed, err = q.settleReplied(ctx, id, reply, actor)
		return err
	})
	return out, changed, err
}

// InboxMessages returns the messages of the owner's inbox that the IDs name, oldest first. An ID that names no
// message of the inbox is left out.
func (q *Queries) InboxMessages(ctx context.Context, ids []string) ([]Message, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return queryAll[Message](ctx, q.db, `SELECT `+messageCols+` FROM messages
		WHERE id = ANY($1) AND to_lane_id IS NULL AND address = 'owner' ORDER BY created_at, id`, ids)
}

// PendingApprovals says which of the IDs name an approval that is still pending. The request of an approval is the
// inbox message with the approval's ID, and only the approval's decision answers it.
func (q *Queries) PendingApprovals(ctx context.Context, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := queryAll[idRef](ctx, q.db, `SELECT id FROM approvals WHERE id = ANY($1) AND state = 'pending'`, ids)
	if err != nil {
		return nil, fmt.Errorf("store: pending approvals: %w", err)
	}
	for _, r := range rows {
		out[r.ID] = true
	}
	return out, nil
}

type closeRow struct {
	ID   string `db:"id"`
	Type string `db:"type"`
}

// InboxResolutions reads how the owner closed each message the IDs name without a reply: InboxAnswered or
// InboxDismissed, from the latest message.marked_answered or message.dismissed about it. A message with neither is
// left out of the map. It is one read, an index scan of each message's events from the newest (events_subject)
// that stops at the first match, and it writes nothing.
func (q *Queries) InboxResolutions(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := queryAll[closeRow](ctx, q.db, `
SELECT id, type FROM (
  SELECT m.id, (
    SELECT e.type FROM events e
    WHERE e.subject_kind = 'message' AND e.subject_id = m.id AND e.type IN ('message.marked_answered', 'message.dismissed')
    ORDER BY e.rev DESC LIMIT 1
  ) AS type
  FROM unnest($1::text[]) AS m(id)
) c WHERE type IS NOT NULL`, ids)
	if err != nil {
		return nil, fmt.Errorf("store: inbox resolutions: %w", err)
	}
	for _, r := range rows {
		for as, eventType := range inboxCloseEvents {
			if r.Type == eventType {
				out[r.ID] = as
			}
		}
	}
	return out, nil
}

// distinct drops repeated and empty strings, keeping the first of each in order.
func distinct(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
