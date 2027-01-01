package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// ErrQueueFull is the durable queue's project or global bound.
var ErrQueueFull = errors.New("launch queue limit reached (20 per project, 50 overall)")

// QueuedLaunch is a validated launch waiting for capacity, independent of a session's lifetime.
type QueuedLaunch struct {
	ID              string          `db:"id"`
	LaunchID        string          `db:"launch_id"`
	ProjectID       string          `db:"project_id"`
	MachineID       *string         `db:"machine_id"`
	Request         json.RawMessage `db:"request"`
	RequestedByKind string          `db:"requested_by_kind"`
	RequestedByID   string          `db:"requested_by_id"`
	ApprovalID      *string         `db:"approval_id"`
	CreatedAt       int64           `db:"created_at"`
	ExpiresAt       int64           `db:"expires_at"`
	State           string          `db:"state"`
	LaneID          *string         `db:"lane_id"`
	LastReasons     json.RawMessage `db:"last_reasons"`
	LastCheckedAt   *int64          `db:"last_checked_at"`
	EndedAt         *int64          `db:"ended_at"`
}

const queueCols = `id, launch_id, project_id, machine_id, request, requested_by_kind, requested_by_id, approval_id,
 created_at, expires_at, state, lane_id, last_reasons, last_checked_at, ended_at`

// QueueLaunch enforces both bounds in the events-serialized write transaction.
func (q *Queries) QueueLaunch(ctx context.Context, in QueuedLaunch) (QueuedLaunch, error) {
	var out QueuedLaunch
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		existing, err := q.GetQueuedLaunchByLaunchID(ctx, in.LaunchID)
		if err == nil {
			out = existing
			return nil
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		if _, err := q.GetSessionByLaunchID(ctx, in.LaunchID); err == nil {
			return protocol.NewError(protocol.CodeLaunchIDConflict, "launch_id already names a session")
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		if approval, err := q.GetApprovalByLaunchID(ctx, in.LaunchID); err == nil {
			if in.ApprovalID == nil || *in.ApprovalID != approval.ID {
				return protocol.NewError(protocol.CodeLaunchIDConflict, "launch_id already names an approval")
			}
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		var total, project int
		if err := q.db.QueryRow(ctx, `SELECT count(*), COALESCE(sum(CASE WHEN project_id = $1 THEN 1 ELSE 0 END), 0)
   FROM launch_queue WHERE state = 'queued'`, in.ProjectID).Scan(&total, &project); err != nil {
			return err
		}
		if total >= 50 || project >= 20 {
			return ErrQueueFull
		}
		if in.ID == "" {
			in.ID = q.newID()
		}
		now := q.nowMs()
		if !json.Valid(in.Request) || len(in.Request) > 4*protocol.MaxBodyBytes || in.ExpiresAt <= now {
			return invalid("queue needs a bounded request and a future expiry")
		}
		if len(in.LastReasons) == 0 {
			in.LastReasons = json.RawMessage(`[]`)
		}
		out, err = queryOne[QueuedLaunch](ctx, q.db, `INSERT INTO launch_queue
   (id, launch_id, project_id, machine_id, request, requested_by_kind, requested_by_id, approval_id, created_at, expires_at, state, last_reasons)
   VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'queued',$11) RETURNING `+queueCols,
			in.ID, in.LaunchID, in.ProjectID, in.MachineID, in.Request, in.RequestedByKind, in.RequestedByID, in.ApprovalID, now, in.ExpiresAt, in.LastReasons)
		if err != nil {
			return fmt.Errorf("store: queue launch: %w", err)
		}
		return q.emit(ctx, Actor{in.RequestedByKind, in.RequestedByID}, "launch.queued", Subject{SubjectProject, in.ProjectID},
			map[string]any{"queue_id": out.ID, "launch_id": out.LaunchID, "machine_id": out.MachineID, "expires_at": out.ExpiresAt, "reasons": out.LastReasons})
	})
	return out, err
}

// GetQueuedLaunch reads a queue entry in any state.
func (q *Queries) GetQueuedLaunch(ctx context.Context, id string) (QueuedLaunch, error) {
	return queryOne[QueuedLaunch](ctx, q.db, "SELECT "+queueCols+" FROM launch_queue WHERE id = $1", id)
}

// GetQueuedLaunchByLaunchID supports idempotent submission and recovery after a restart.
func (q *Queries) GetQueuedLaunchByLaunchID(ctx context.Context, launchID string) (QueuedLaunch, error) {
	return queryOne[QueuedLaunch](ctx, q.db, "SELECT "+queueCols+" FROM launch_queue WHERE launch_id = $1", launchID)
}

// ListLaunchQueue returns active entries in stable FIFO order. Empty filters select all.
func (q *Queries) ListLaunchQueue(ctx context.Context, project, machine string) ([]QueuedLaunch, error) {
	return queryAll[QueuedLaunch](ctx, q.db, "SELECT "+queueCols+` FROM launch_queue
  WHERE state = 'queued' AND ($1 = '' OR project_id = $1) AND ($2 = '' OR machine_id = $2) ORDER BY created_at, id`, project, machine)
}

// CheckQueuedLaunch records the most recent blocking reasons without appending an event per retry.
func (q *Queries) CheckQueuedLaunch(ctx context.Context, id string, reasons []protocol.LaunchBlock) error {
	raw, err := json.Marshal(reasons)
	if err != nil {
		return err
	}
	_, err = q.exec(ctx, `UPDATE launch_queue SET last_reasons = $2, last_checked_at = $3 WHERE id = $1 AND state = 'queued'`, id, raw, q.nowMs())
	return err
}

// FinishQueuedLaunch makes a terminal transition once. Call on the same transaction as its launch and notice.
func (q *Queries) FinishQueuedLaunch(ctx context.Context, id, state, lane string, reasons []protocol.LaunchBlock, by Actor) (bool, error) {
	var changed bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		if state == "started" && lane == "" {
			return invalid("a started queued launch needs its lane")
		}
		if state != "started" && state != "expired" && state != "canceled" && state != "failed" {
			return invalid("invalid queue outcome")
		}
		if reasons == nil {
			reasons = []protocol.LaunchBlock{}
		}
		raw, err := json.Marshal(reasons)
		if err != nil {
			return err
		}
		rows, err := queryAll[QueuedLaunch](ctx, q.db, `UPDATE launch_queue SET state = $2, lane_id = $3,
   last_reasons = $4, last_checked_at = $5, ended_at = $5 WHERE id = $1 AND state = 'queued' RETURNING `+queueCols,
			id, state, nullString(lane), raw, q.nowMs())
		if err != nil || len(rows) == 0 {
			return err
		}
		changed = true
		if state == "started" && rows[0].ApprovalID != nil {
			if _, err := q.db.Exec(ctx, "UPDATE approvals SET resulting_lane_id = $2 WHERE id = $1 AND state = 'approved' AND resulting_lane_id IS NULL", *rows[0].ApprovalID, lane); err != nil {
				return err
			}
		}
		return q.emit(ctx, by, "launch.dequeued", Subject{SubjectProject, rows[0].ProjectID},
			map[string]any{"queue_id": id, "reason": state, "lane_id": nullString(lane), "reasons": json.RawMessage(raw)})
	})
	return changed, err
}

// ExtendQueuedLaunch moves a queued entry's expiry later, to expiresAt, and never earlier: the budget guard's recheck
// of a hold whose end moved later (coordinators.md, "Budget guard"). It reports whether the entry changed.
func (q *Queries) ExtendQueuedLaunch(ctx context.Context, id string, expiresAt int64) (bool, error) {
	tag, err := q.exec(ctx, `UPDATE launch_queue SET expires_at = $2 WHERE id = $1 AND state = 'queued' AND expires_at < $2`, id, expiresAt)
	return tag.RowsAffected() > 0, err
}
