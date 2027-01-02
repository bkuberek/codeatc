package store

import (
	"context"
	"fmt"
	"strings"
)

// NextSenderSeq returns the next sequence number of a sender: one more than the largest it has used. A sender's
// sequence only grows, and it stays unique among the sender's messages to one recipient, which the table
// enforces. The caller holds the events lock (it runs in Store.InTx, as every write does), so two sends of one
// sender never take the same number.
func (q *Queries) NextSenderSeq(ctx context.Context, fromKind, fromID string) (int64, error) {
	var n int64
	err := q.db.QueryRow(ctx,
		"SELECT coalesce(max(sender_seq), 0) + 1 FROM messages WHERE from_kind = $1 AND from_id = $2", fromKind, fromID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: next sender sequence: %w", mapErr(err))
	}
	return n, nil
}

// MessagesByBroadcast returns the rows of one broadcast, a project message's or an owner broadcast's, oldest first.
// The retry check of every send that names an ID reads it, and so do the owner's broadcast pages. No index serves
// broadcast_id yet: the follow-up is a partial index on (broadcast_id, created_at) where broadcast_id is not null
// (messaging.md, "Open questions").
func (q *Queries) MessagesByBroadcast(ctx context.Context, broadcastID string) ([]Message, error) {
	return queryAll[Message](ctx, q.db,
		"SELECT "+messageCols+" FROM messages WHERE broadcast_id = $1 ORDER BY created_at, id", broadcastID)
}

// OldestToLaneSince returns when a sender's oldest message to one lane since a time was created, which says
// when the sender's window of the loop guard has room again.
func (q *Queries) OldestToLaneSince(ctx context.Context, fromID, toLaneID string, since int64) (int64, bool, error) {
	var at *int64
	err := q.db.QueryRow(ctx,
		"SELECT min(created_at) FROM messages WHERE from_id = $1 AND to_lane_id = $2 AND created_at >= $3",
		fromID, toLaneID, since).Scan(&at)
	if err != nil {
		return 0, false, mapErr(err)
	}
	if at == nil {
		return 0, false, nil
	}
	return *at, true, nil
}

// OldestBroadcastSince returns when a sender's oldest project broadcast since a time was created.
func (q *Queries) OldestBroadcastSince(ctx context.Context, fromID string, since int64) (int64, bool, error) {
	var at *int64
	err := q.db.QueryRow(ctx,
		"SELECT min(created_at) FROM messages WHERE from_id = $1 AND broadcast_id IS NOT NULL AND created_at >= $2",
		fromID, since).Scan(&at)
	if err != nil {
		return 0, false, mapErr(err)
	}
	if at == nil {
		return 0, false, nil
	}
	return *at, true, nil
}

// ThreadSummary is one thread in a list: the root message, and what the thread holds now.
type ThreadSummary struct {
	ThreadID  string `db:"thread_id"`
	Messages  int    `db:"messages"`
	CreatedAt int64  `db:"created_at"`
	LastAt    int64  `db:"last_at"`
	// Open counts what still needs the recipient: messages not yet handed over (queued, at_worker) and instructions
	// handed over that the recipient has not taken up (handed_off). A handed-off answer or notice needs nothing more.
	Open int `db:"open"`
	// Awaiting counts the instructions of coordinators in the owner's inbox that the owner has not answered.
	Awaiting int `db:"awaiting"`
	// Unread counts the messages of the owner's inbox in the thread that the owner has not read.
	Unread int `db:"unread"`
}

// MessageFilter narrows the owner's inbox and the threads (console-api.md, "Messages"). The zero value is no
// filter; the fields combine.
type MessageFilter struct {
	Item string
	// ProjectID keeps the messages from or to a session of the project, and those addressed to the project
	// (project:<ProjectSlug> or coordinator:<ProjectSlug>). With Item, it instead
	// matches the thread root's immutable item project.
	ProjectID   string
	ProjectSlug string
	// LaneID keeps the messages the session sent or was sent.
	LaneID string
	// Unread keeps the messages of the owner's inbox that the owner has not read.
	Unread bool
}

// narrows says whether the filter narrows anything.
func (f MessageFilter) narrows() bool {
	return f.Item != "" || f.ProjectID != "" || f.LaneID != "" || f.Unread
}

// where is the filter as conditions on the messages alias m, with its arguments appended to args.
func (f MessageFilter) where(args *[]any) string {
	arg := func(v any) string {
		*args = append(*args, v)
		return fmt.Sprintf("$%d", len(*args))
	}
	conds := []string{"TRUE"}
	if f.Item != "" {
		conds = append(conds, "EXISTS (SELECT 1 FROM messages root WHERE root.id = m.thread_id AND root.item = "+arg(f.Item)+")")
	}
	if f.ProjectID != "" && f.Item != "" {
		conds = append(conds, "EXISTS (SELECT 1 FROM messages root WHERE root.id = m.thread_id AND root.item_project_id = "+arg(f.ProjectID)+")")
	} else if f.ProjectID != "" {
		p := arg(f.ProjectID)
		conds = append(conds, `(EXISTS (SELECT 1 FROM sessions fs WHERE fs.project_id = `+p+`
			AND (fs.lane_id = m.to_lane_id OR (m.from_kind = 'session' AND fs.lane_id = m.from_id)))
			OR m.address IN (`+arg("project:"+f.ProjectSlug)+`, `+arg("coordinator:"+f.ProjectSlug)+`))`)
	}
	if f.LaneID != "" {
		l := arg(f.LaneID)
		conds = append(conds, "(m.to_lane_id = "+l+" OR (m.from_kind = 'session' AND m.from_id = "+l+"))")
	}
	if f.Unread {
		conds = append(conds, "(m.to_lane_id IS NULL AND m.address = 'owner' AND m.read_at IS NULL)")
	}
	return strings.Join(conds, " AND ")
}

// Cursor is a place in a list that is ordered newest first: the time of the last item a page held and its ID.
// The zero value is the start.
type Cursor struct {
	At int64
	ID string
}

// ListThreads lists threads, the most recently changed first. A before above zero lists the threads whose last
// change is older than it, so a client pages by the LastAt of the last thread it has.
func (q *Queries) ListThreads(ctx context.Context, limit int, before int64) ([]ThreadSummary, error) {
	return q.ListThreadsFiltered(ctx, MessageFilter{}, limit, Cursor{At: before})
}

// ListThreadsFiltered lists the threads that hold a message the filter keeps, the most recently changed first,
// after the cursor: the threads whose last change is older than its time, or as old and with a smaller ID when it
// names one.
func (q *Queries) ListThreadsFiltered(ctx context.Context, f MessageFilter, limit int, after Cursor) ([]ThreadSummary, error) {
	args := []any{after.At, after.ID, clampLimit(limit)}
	scope := "TRUE"
	if f.narrows() {
		scope = "thread_id IN (SELECT m.thread_id FROM messages m WHERE " + f.where(&args) + ")"
	}
	return queryAll[ThreadSummary](ctx, q.db, `
SELECT thread_id, count(*)::int AS messages, min(created_at) AS created_at, max(updated_at) AS last_at,
       (count(*) FILTER (WHERE state IN ('queued', 'at_worker') OR (state = 'handed_off' AND kind = 'instruction')))::int AS open,
       (count(*) FILTER (WHERE to_lane_id IS NULL AND address = 'owner' AND state = 'admitted' AND kind = 'instruction'
                           AND from_kind = 'session' AND (request_id IS NOT NULL
                             OR from_id IN (SELECT lane_id FROM sessions WHERE role = 'coordinator'))))::int AS awaiting,
       (count(*) FILTER (WHERE to_lane_id IS NULL AND address = 'owner' AND read_at IS NULL))::int AS unread
FROM messages WHERE `+scope+` GROUP BY thread_id
HAVING $1::bigint = 0 OR max(updated_at) < $1::bigint OR ($2::text <> '' AND max(updated_at) = $1::bigint AND thread_id < $2::text)
ORDER BY max(updated_at) DESC, thread_id DESC LIMIT $3`, args...)
}

// ListInbox returns the owner's inbox (messages addressed to owner), newest first. A reply to the console has no lane
// either, and is no message of the inbox.
func (q *Queries) ListInbox(ctx context.Context, limit int) ([]Message, error) {
	return q.ListInboxFiltered(ctx, MessageFilter{}, limit, Cursor{})
}

// ListInboxFiltered returns the messages of the owner's inbox that the filter keeps, newest first, after the
// cursor: older than its time, or as old and with a smaller ID.
func (q *Queries) ListInboxFiltered(ctx context.Context, f MessageFilter, limit int, after Cursor) ([]Message, error) {
	args := []any{after.At, after.ID, clampLimit(limit)}
	return queryAll[Message](ctx, q.db, `SELECT `+prefixed("m", messageCols)+` FROM messages m
WHERE m.to_lane_id IS NULL AND m.address = 'owner' AND `+f.where(&args)+`
  AND ($1::bigint = 0 OR m.created_at < $1::bigint OR (m.created_at = $1::bigint AND m.id < $2::text))
ORDER BY m.created_at DESC, m.id DESC LIMIT $3`, args...)
}

// CountInboxUnread counts the messages of the owner's inbox that the owner has not read: the badge of the inbox.
func (q *Queries) CountInboxUnread(ctx context.Context) (int, error) {
	var n int
	err := q.db.QueryRow(ctx, `SELECT count(*) FROM messages WHERE to_lane_id IS NULL AND address = 'owner' AND read_at IS NULL`).Scan(&n)
	return n, mapErr(err)
}

// CountInboxBadge counts the unread messages of the owner's inbox that the Inbox shows: every one while the
// notices_in_inbox setting is on, and all but the console's notices while it is off, which stay unread but uncounted
// (messaging.md, "Owner inbox"). It is the Inbox tab's badge and the count a Web Push payload carries.
func (q *Queries) CountInboxBadge(ctx context.Context) (int, error) {
	s, err := q.GetSettings(ctx)
	if err != nil {
		return 0, err
	}
	var n int
	err = q.db.QueryRow(ctx, `SELECT count(*) FROM messages
		WHERE to_lane_id IS NULL AND address = 'owner' AND read_at IS NULL AND ($1::boolean OR from_kind <> 'system')`, s.NoticesInInbox).Scan(&n)
	return n, mapErr(err)
}

// MarkInboxRead) marks messages of the owner's inbox read: those the IDs name, or every unread one when all is
// set. It returns how many it marked.
func (q *Queries) MarkInboxRead(ctx context.Context, ids []string, all bool) (int64, error) {
	if ids == nil {
		ids = []string{}
	}
	var n int64
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		tag, err := q.db.Exec(ctx, `UPDATE messages SET read_at = $1
			WHERE to_lane_id IS NULL AND address = 'owner' AND read_at IS NULL AND ($3::boolean OR id = ANY($2::text[]))`, q.nowMs(), ids, all)
		n = tag.RowsAffected()
		return mapErr(err)
	})
	return n, err
}

// CountInboxAwaiting counts the instructions that coordinators sent to the owner and the owner has not answered, and
// the messages of owner requests that wait on the owner (their message is admitted while the request is open): the
// badge of the session list (messaging.md, "Owner inbox").
func (q *Queries) CountInboxAwaiting(ctx context.Context) (int, error) {
	var n int
	err := q.db.QueryRow(ctx, `SELECT count(*) FROM messages
		WHERE to_lane_id IS NULL AND address = 'owner' AND state = 'admitted' AND kind = 'instruction' AND from_kind = 'session'
		  AND (request_id IS NOT NULL OR from_id IN (SELECT lane_id FROM sessions WHERE role = 'coordinator'))`).Scan(&n)
	return n, mapErr(err)
}

// SaturatedProjects returns the projects that have had limit messages or more since a time. Their later messages
// are held back (see DesiredMessages).
func (q *Queries) SaturatedProjects(ctx context.Context, since int64, limit int) ([]string, error) {
	rows, err := queryAll[idRef](ctx, q.db, `
SELECT s.project_id AS id FROM messages m JOIN sessions s ON s.lane_id = m.to_lane_id
WHERE s.project_id IS NOT NULL AND m.created_at >= $1 GROUP BY s.project_id HAVING count(*) >= $2`, since, limit)
	if err != nil {
		return nil, fmt.Errorf("store: saturated projects: %w", err)
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return ids, nil
}

// MachinesWithQueued returns the machines that have a queued message to a live lane. With project IDs it returns
// those whose queued messages are to the lanes of the projects; with none it returns every such machine.
func (q *Queries) MachinesWithQueued(ctx context.Context, projectIDs ...string) ([]string, error) {
	if projectIDs == nil {
		projectIDs = []string{} // a NULL array would match nothing
	}
	rows, err := queryAll[machineRef](ctx, q.db, `
SELECT DISTINCT s.machine_id FROM messages m JOIN sessions s ON s.lane_id = m.to_lane_id
WHERE m.state = 'queued' AND s.state <> 'ended' AND (cardinality($1::text[]) = 0 OR s.project_id = ANY($1::text[]))`, projectIDs)
	if err != nil {
		return nil, fmt.Errorf("store: machines with queued messages: %w", err)
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return ids, nil
}

type machineRef struct {
	ID string `db:"machine_id"`
}

// bumpMachinesWithQueuedFrom raises the desired revision of every machine that has a queued message from a
// session of the project (of any project when projectID is empty), so that the messages a kill switch held back
// reach their machines once the switch is off. It returns nothing the caller must act on.
func (q *Queries) bumpMachinesWithQueuedFrom(ctx context.Context, projectID string) error {
	rows, err := queryAll[machineRef](ctx, q.db, `
SELECT DISTINCT s.machine_id FROM messages m
JOIN sessions s ON s.lane_id = m.to_lane_id JOIN sessions f ON f.lane_id = m.from_id
WHERE m.state = 'queued' AND m.from_kind = 'session' AND s.state <> 'ended' AND ($1 = '' OR f.project_id = $1)`, projectID)
	if err != nil {
		return fmt.Errorf("store: machines with held messages: %w", err)
	}
	for _, r := range rows {
		if _, err := q.bumpDesiredRev(ctx, r.ID); err != nil {
			return err
		}
	}
	return nil
}
