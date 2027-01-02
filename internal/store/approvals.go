package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Approval states from the approvals table.
const (
	ApprovalPending  = "pending"
	ApprovalApproved = "approved"
	ApprovalDenied   = "denied"
	ApprovalExpired  = "expired"
	ApprovalCanceled = "canceled"
)

// Approval kinds: a coordinator's atc_launch, or its atc_relaunch of a worker it launched.
const (
	ApprovalKindLaunch   = "launch"
	ApprovalKindRelaunch = "relaunch"
)

// ApprovalLaneChanged is the reason an approval of a relaunch is canceled when the owner approves it after its lane
// went live again or moved past the generation it named.
const ApprovalLaneChanged = "lane_changed"

// ApprovalTTL is how long a supervised launch waits for the owner.
const ApprovalTTL = 2 * time.Hour

// Approval holds one launch a coordinator proposed under the supervised
// autonomy level, until the owner decides it.
type Approval struct {
	ID                string          `db:"id"`
	ProjectID         string          `db:"project_id"`
	Kind              string          `db:"kind"`
	RequestedByLaneID *string         `db:"requested_by_lane_id"`
	LaunchID          string          `db:"launch_id"`
	Request           json.RawMessage `db:"request"`
	State             string          `db:"state"`
	DecidedBy         *string         `db:"decided_by"`
	DecidedAt         *int64          `db:"decided_at"`
	Note              *string         `db:"note"`
	CreatedAt         int64           `db:"created_at"`
	ExpiresAt         int64           `db:"expires_at"`
	ResultingLaneID   *string         `db:"resulting_lane_id"`
}

const approvalCols = `id, project_id, kind, requested_by_lane_id, launch_id, request, state, decided_by, decided_at,
  note, created_at, expires_at, resulting_lane_id`

// NewApproval is a launch awaiting the owner.
type NewApproval struct {
	ID                string // generated when empty
	ProjectID         string
	RequestedByLaneID string
	LaunchID          string          // becomes sessions.launch_id on approval
	Request           json.RawMessage // the atc_launch arguments as sent

	// For the approval.requested event.
	Provider  string
	MachineID string
	IssueRef  string

	// Kind is launch (the default) or relaunch. A relaunch names the lane, the generation that ended and whether it
	// resumes, for the event.
	Kind       string
	LaneID     string
	Generation int
	Resume     bool
}

// CreateApproval stores a pending approval that expires after ApprovalTTL and
// writes approval.requested. It is idempotent on LaunchID: a retry returns the
// stored approval with created false.
func (q *Queries) CreateApproval(ctx context.Context, a NewApproval) (Approval, bool, error) {
	if a.ProjectID == "" || a.LaunchID == "" || len(a.Request) == 0 {
		return Approval{}, false, invalid("approval needs a project, a launch ID and the request")
	}
	if a.Kind == "" {
		a.Kind = ApprovalKindLaunch
	}
	var out Approval
	var created bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		now := q.nowMs()
		id := a.ID
		if id == "" {
			id = q.newID()
		}
		rows, err := q.db.Query(ctx, `
INSERT INTO approvals (id, project_id, kind, requested_by_lane_id, launch_id, request, state, created_at, expires_at)
VALUES ($1, $2, $8, $3, $4, $5, 'pending', $6, $7)
ON CONFLICT (launch_id) DO NOTHING
RETURNING `+approvalCols,
			id, a.ProjectID, nullString(a.RequestedByLaneID), a.LaunchID, []byte(a.Request), now, now+ApprovalTTL.Milliseconds(), a.Kind)
		if err != nil {
			return fmt.Errorf("store: create approval: %w", mapErr(err))
		}
		inserted, err := collectApprovals(rows)
		if err != nil {
			return fmt.Errorf("store: create approval: %w", mapErr(err))
		}
		if len(inserted) == 0 {
			out, err = q.GetApprovalByLaunchID(ctx, a.LaunchID)
			return err
		}
		out, created = inserted[0], true
		actor := SystemActor
		if a.RequestedByLaneID != "" {
			actor = SessionActor(a.RequestedByLaneID)
		}
		data := map[string]any{
			"launch_id": a.LaunchID, "project_id": a.ProjectID, "provider": nullString(a.Provider),
			"machine_id": nullString(a.MachineID), "issue_ref": nullString(a.IssueRef), "kind": a.Kind,
		}
		if a.Kind == ApprovalKindRelaunch {
			data["lane_id"], data["generation"], data["resume"] = a.LaneID, a.Generation, a.Resume
		}
		if err := q.enqueueNotification(ctx, "approval", id, "pending", a.ProjectID); err != nil {
			return err
		}
		return q.emit(ctx, actor, "approval.requested", Subject{SubjectApproval, id}, data)
	})
	return out, created, err
}

func collectApprovals(rows interface {
	Close()
	Next() bool
	Err() error
	Scan(...any) error
}) ([]Approval, error) {
	defer rows.Close()
	var out []Approval
	for rows.Next() {
		var a Approval
		if err := rows.Scan(&a.ID, &a.ProjectID, &a.Kind, &a.RequestedByLaneID, &a.LaunchID, &a.Request, &a.State,
			&a.DecidedBy, &a.DecidedAt, &a.Note, &a.CreatedAt, &a.ExpiresAt, &a.ResultingLaneID); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetApproval returns one approval.
func (q *Queries) GetApproval(ctx context.Context, id string) (Approval, error) {
	return queryOne[Approval](ctx, q.db, "SELECT "+approvalCols+" FROM approvals WHERE id = $1", id)
}

// GetApprovalByLaunchID returns the approval of a launch.
func (q *Queries) GetApprovalByLaunchID(ctx context.Context, launchID string) (Approval, error) {
	return queryOne[Approval](ctx, q.db, "SELECT "+approvalCols+" FROM approvals WHERE launch_id = $1", launchID)
}

// ApprovalFilter selects approvals. Zero fields do not filter.
type ApprovalFilter struct {
	ProjectID string
	State     string
	Limit     int
	// SettledSince, when set, keeps only the approvals that are no longer pending and were decided (or, with no
	// decision time, expired) at or after this time, in epoch milliseconds.
	SettledSince int64
	// Newest lists the latest created first; the default is the oldest first.
	Newest bool
}

// ListApprovals returns approvals, oldest first, or the newest first when f.Newest is set.
func (q *Queries) ListApprovals(ctx context.Context, f ApprovalFilter) ([]Approval, error) {
	var conds []string
	var args []any
	if f.ProjectID != "" {
		args = append(args, f.ProjectID)
		conds = append(conds, "project_id = $"+strconv.Itoa(len(args)))
	}
	if f.State != "" {
		args = append(args, f.State)
		conds = append(conds, "state = $"+strconv.Itoa(len(args)))
	}
	if f.SettledSince > 0 {
		args = append(args, f.SettledSince)
		conds = append(conds, "state <> 'pending' AND COALESCE(decided_at, expires_at) >= $"+strconv.Itoa(len(args)))
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	order := "created_at, id"
	if f.Newest {
		order = "created_at DESC, id DESC"
	}
	args = append(args, clampLimit(f.Limit))
	return queryAll[Approval](ctx, q.db,
		"SELECT "+approvalCols+" FROM approvals"+where+" ORDER BY "+order+" LIMIT $"+strconv.Itoa(len(args)), args...)
}

// Decision is the owner's answer to an approval.
type Decision struct {
	Queue   *QueuedLaunch
	Approve bool
	By      string // owner login
	Note    string
	// Source is where the owner decided, for approval.decided: empty, or protocol.AnswerSourceNotification.
	Source string

	// Launch describes the session that approval creates. The store sets its
	// LaunchID to the approval's, its ApprovalID and its ProjectID. Required
	// when Approve is true for an approval of kind launch.
	Launch LaunchRequest
	// Relaunch is the next generation an approval of kind relaunch starts, of the lane at RelaunchFrom, the
	// generation the request named. The store sets its LaunchID and ApprovalID to the approval's. A lane that is
	// live, or past that generation, cancels the approval (lane_changed) and returns ErrApprovalLaneChanged.
	Relaunch     *Relaunch
	RelaunchFrom int
}

// DecideApproval approves or denies a pending approval and writes
// approval.decided. Approving creates the pending session with the approval's
// launch ID in the same transaction and returns it. A decided approval returns
// ErrApprovalNotPending. A pending approval past its expiry becomes expired
// and returns ErrApprovalExpired.
func (q *Queries) DecideApproval(ctx context.Context, id string, d Decision) (Approval, *Session, error) {
	var out Approval
	var launched *Session
	var expired, laneChanged bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		a, err := queryOne[Approval](ctx, q.db, "SELECT "+approvalCols+" FROM approvals WHERE id = $1 FOR UPDATE", id)
		if err != nil {
			return fmt.Errorf("store: decide approval: %w", err)
		}
		out = a
		if a.State != ApprovalPending {
			return ErrApprovalNotPending
		}
		now := q.nowMs()
		if a.ExpiresAt <= now {
			expired = true
			out, err = q.settleApproval(ctx, a, ApprovalExpired, "", "", "")
			if err != nil {
				return err
			}
			return q.emit(ctx, SystemActor, "approval.expired", Subject{SubjectApproval, id}, map[string]any{"reason": "expired"})
		}
		state, lane := ApprovalDenied, ""
		if d.Approve && a.Kind == ApprovalKindRelaunch {
			if d.Relaunch == nil {
				return invalid("approving a relaunch needs the relaunch")
			}
			s, err := q.lockSession(ctx, d.Relaunch.LaneID)
			if err != nil {
				return err
			}
			if s.State != StateEnded || s.Generation != d.RelaunchFrom {
				laneChanged = true
				if out, err = q.settleApproval(ctx, a, ApprovalCanceled, "", "", ""); err != nil {
					return err
				}
				return q.emit(ctx, SystemActor, "approval.canceled", Subject{SubjectApproval, id}, map[string]any{"reason": ApprovalLaneChanged})
			}
			r := *d.Relaunch
			r.LaunchID, r.ApprovalID, r.RequestedBy = a.LaunchID, a.ID, OwnerActor(d.By)
			relaunched, err := q.RelaunchSession(ctx, r)
			if err != nil {
				return err
			}
			out, err = q.settleApproval(ctx, a, ApprovalApproved, d.By, d.Note, relaunched.LaneID)
			if err != nil {
				return err
			}
			launched = &relaunched
			return q.emit(ctx, OwnerActor(d.By), "approval.decided", Subject{SubjectApproval, id},
				decidedData(d, map[string]any{"state": ApprovalApproved, "note": nullString(d.Note), "resulting_lane_id": relaunched.LaneID}))
		}
		if d.Approve && d.Queue != nil {
			queued := *d.Queue
			queued.LaunchID, queued.ProjectID, queued.ApprovalID = a.LaunchID, a.ProjectID, &a.ID
			if _, err := q.QueueLaunch(ctx, queued); err != nil {
				return err
			}
			out, err = q.settleApproval(ctx, a, ApprovalApproved, d.By, d.Note, "")
			if err != nil {
				return err
			}
			return q.emit(ctx, OwnerActor(d.By), "approval.decided", Subject{SubjectApproval, id},
				decidedData(d, map[string]any{"state": ApprovalApproved, "note": nullString(d.Note), "queue_id": queued.ID}))
		}
		if d.Approve {
			state = ApprovalApproved
			l := d.Launch
			l.LaunchID, l.ApprovalID, l.ProjectID = a.LaunchID, a.ID, a.ProjectID
			l.RequestedBy = OwnerActor(d.By)
			s, created, err := q.CreateLaunch(ctx, l)
			if err != nil {
				return err
			}
			if !created {
				return fmt.Errorf("store: decide approval: launch %s already exists: %w", a.LaunchID, ErrConflict)
			}
			launched, lane = &s, s.LaneID
		}
		out, err = q.settleApproval(ctx, a, state, d.By, d.Note, lane)
		if err != nil {
			return err
		}
		return q.emit(ctx, OwnerActor(d.By), "approval.decided", Subject{SubjectApproval, id},
			decidedData(d, map[string]any{"state": state, "note": nullString(d.Note), "resulting_lane_id": nullString(lane)}))
	})
	if err != nil {
		return out, nil, err
	}
	if expired {
		return out, nil, ErrApprovalExpired
	}
	if laneChanged {
		return out, nil, ErrApprovalLaneChanged
	}
	return out, launched, nil
}

func (q *Queries) settleApproval(ctx context.Context, a Approval, state, by, note, lane string) (Approval, error) {
	var decidedAt *int64
	if state == ApprovalApproved || state == ApprovalDenied {
		now := q.nowMs()
		decidedAt = &now
	}
	out, err := queryOne[Approval](ctx, q.db, `
UPDATE approvals SET state = $2, decided_by = $3, decided_at = $4, note = $5, resulting_lane_id = $6
WHERE id = $1 RETURNING `+approvalCols,
		a.ID, state, nullString(by), decidedAt, nullString(note), nullString(lane))
	if err != nil {
		return a, fmt.Errorf("store: settle approval: %w", err)
	}
	return out, nil
}

// CancelPendingApprovals cancels the pending approvals of a project, or of
// every project when projectID is empty, and writes approval.canceled with the
// reason for each. It returns how many it canceled.
func (q *Queries) CancelPendingApprovals(ctx context.Context, projectID, reason string) (int, error) {
	var n int
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		var err error
		n, err = q.cancelPendingApprovals(ctx, projectID, reason)
		return err
	})
	return n, err
}

func (q *Queries) cancelPendingApprovals(ctx context.Context, projectID, reason string) (int, error) {
	return q.closePending(ctx, ApprovalCanceled, "approval.canceled", reason,
		"state = 'pending' AND ($2::text = '' OR project_id = $2)", projectID)
}

// ExpireApprovals moves every pending approval past its expiry to expired and
// writes approval.expired. The retention run calls it; the console may call it
// more often. It returns how many it expired.
func (q *Queries) ExpireApprovals(ctx context.Context) (int, error) {
	var n int
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		var err error
		n, err = q.closePending(ctx, ApprovalExpired, "approval.expired", "expired",
			"state = 'pending' AND expires_at <= $2", q.nowMs())
		return err
	})
	return n, err
}

// closePending moves the pending approvals that match where to state, in the
// caller's transaction, and writes an event with the reason for each. where
// numbers its parameters from $2; $1 is the state. A system closure leaves
// decided_at empty: only the owner decides.
func (q *Queries) closePending(ctx context.Context, state, eventType, reason, where string, whereArgs ...any) (int, error) {
	args := append([]any{state}, whereArgs...)
	ids, err := queryAll[idRef](ctx, q.db, "UPDATE approvals SET state = $1 WHERE "+where+" RETURNING id", args...)
	if err != nil {
		return 0, fmt.Errorf("store: close approvals: %w", err)
	}
	for _, ref := range ids {
		if err := q.emit(ctx, SystemActor, eventType, Subject{SubjectApproval, ref.ID}, map[string]any{"reason": reason}); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

// decidedData is the data of approval.decided with the decision's source when it has one.
func decidedData(d Decision, data map[string]any) map[string]any {
	if d.Source != "" {
		data["source"] = d.Source
	}
	return data
}
