package store

import (
	"context"
	"fmt"
)

// ConversationPage returns a session's conversation with the owner, newest first, after the cursor: older than its
// time, or as old and with a smaller ID. It is the owner's messages to the lane (messages_to_lane) and the lane's
// messages to the owner's inbox (messages_from_session), across every generation, which each half reads for one
// page's worth at most before the two are merged (messaging.md, "Conversation with a session").
func (q *Queries) ConversationPage(ctx context.Context, laneID string, limit int, after Cursor) ([]Message, error) {
	cols := messageCols
	cursor := `($2::bigint = 0 OR created_at < $2::bigint OR (created_at = $2::bigint AND id < $3::text))`
	return queryAll[Message](ctx, q.db, `
SELECT `+cols+` FROM (
  SELECT `+cols+` FROM messages
  WHERE to_lane_id = $1 AND from_kind = 'owner' AND `+cursor+`
  ORDER BY created_at DESC, id DESC LIMIT $4) AS to_session
UNION ALL
SELECT `+cols+` FROM (
  SELECT `+cols+` FROM messages
  WHERE from_kind = 'session' AND from_id = $1 AND to_lane_id IS NULL AND address = 'owner' AND `+cursor+`
  ORDER BY created_at DESC, id DESC LIMIT $4) AS from_session
ORDER BY created_at DESC, id DESC LIMIT $4`, laneID, after.At, after.ID, clampLimit(limit))
}

// BroadcastBodies returns the body of each broadcast the IDs name, read from the rows that remain: the rows of a
// broadcast share one body, so any of them holds it, and a broadcast whose rows retention has deleted in part still
// has its body. A broadcast whose rows are all gone has no entry.
func (q *Queries) BroadcastBodies(ctx context.Context, broadcastIDs []string) (map[string]string, error) {
	out := make(map[string]string, len(broadcastIDs))
	if len(broadcastIDs) == 0 {
		return out, nil
	}
	rows, err := queryAll[broadcastBody](ctx, q.db, `
SELECT broadcast_id, max(body) AS body FROM messages
WHERE broadcast_id = ANY($1::text[]) GROUP BY broadcast_id`, broadcastIDs)
	if err != nil {
		return nil, fmt.Errorf("store: broadcast bodies: %w", err)
	}
	for _, r := range rows {
		out[r.BroadcastID] = r.Body
	}
	return out, nil
}

type broadcastBody struct {
	BroadcastID string `db:"broadcast_id"`
	Body        string `db:"body"`
}

// BroadcastStateCounts counts the rows of each broadcast by state, for the broadcasts the IDs name. A broadcast
// whose rows are gone has no entry.
func (q *Queries) BroadcastStateCounts(ctx context.Context, broadcastIDs []string) (map[string]map[string]int, error) {
	out := make(map[string]map[string]int, len(broadcastIDs))
	if len(broadcastIDs) == 0 {
		return out, nil
	}
	rows, err := queryAll[broadcastCount](ctx, q.db, `
SELECT broadcast_id, state, count(*)::int AS n FROM messages
WHERE broadcast_id = ANY($1::text[]) GROUP BY broadcast_id, state`, broadcastIDs)
	if err != nil {
		return nil, fmt.Errorf("store: broadcast counts: %w", err)
	}
	for _, r := range rows {
		if out[r.BroadcastID] == nil {
			out[r.BroadcastID] = map[string]int{}
		}
		out[r.BroadcastID][r.State] = r.N
	}
	return out, nil
}

type broadcastCount struct {
	BroadcastID string `db:"broadcast_id"`
	State       string `db:"state"`
	N           int    `db:"n"`
}

// BroadcastsOfMessages returns, for each message ID that names a row of a broadcast, the broadcast's ID: what a
// reply to that row carries as reply_to_broadcast_id. A message that belongs to no broadcast has no entry.
func (q *Queries) BroadcastsOfMessages(ctx context.Context, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := queryAll[messageBroadcast](ctx, q.db,
		"SELECT id, broadcast_id FROM messages WHERE id = ANY($1::text[]) AND broadcast_id IS NOT NULL", ids)
	if err != nil {
		return nil, fmt.Errorf("store: broadcasts of messages: %w", err)
	}
	for _, r := range rows {
		out[r.ID] = r.BroadcastID
	}
	return out, nil
}

type messageBroadcast struct {
	ID          string `db:"id"`
	BroadcastID string `db:"broadcast_id"`
}

// OwnerMessagesInThreads returns the messages to the owner's inbox in the threads, oldest first: the replies to the
// rows of a broadcast, which share their rows' threads.
func (q *Queries) OwnerMessagesInThreads(ctx context.Context, threadIDs []string) ([]Message, error) {
	if len(threadIDs) == 0 {
		return nil, nil
	}
	return queryAll[Message](ctx, q.db, `SELECT `+messageCols+` FROM messages
WHERE thread_id = ANY($1::text[]) AND to_lane_id IS NULL AND address = 'owner' ORDER BY created_at, id`, threadIDs)
}

// RecentEventsOfType returns up to limit events of one type, newest first, with a rev below before when it is
// above zero.
func (q *Queries) RecentEventsOfType(ctx context.Context, typ string, before int64, limit int) ([]Event, error) {
	return queryAll[Event](ctx, q.db,
		"SELECT "+eventCols+" FROM events WHERE type = $1 AND ($2::bigint = 0 OR rev < $2::bigint) ORDER BY rev DESC LIMIT $3",
		typ, before, clampLimit(limit))
}

// EventOfSubject returns the newest event of one type about one subject, or ErrNotFound.
func (q *Queries) EventOfSubject(ctx context.Context, typ string, subject Subject) (Event, error) {
	return queryOne[Event](ctx, q.db, "SELECT "+eventCols+` FROM events
WHERE type = $1 AND subject_kind = $2 AND subject_id = $3 ORDER BY rev DESC LIMIT 1`, typ, subject.Kind, subject.ID)
}
