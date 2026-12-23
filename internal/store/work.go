package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// ProjectWork is a project's stored work summary (work.md, "Owner routes"; data-model.md, "Projects"): counts per
// category from the last snapshot of its tracker, and the last read's error.
type ProjectWork struct {
	ProjectID string          `db:"project_id" json:"project_id"`
	MachineID *string         `db:"machine_id" json:"machine_id"`
	Summary   json.RawMessage `db:"summary" json:"summary"`
	ErrorCode *string         `db:"error_code" json:"error_code"`
	ChangedAt int64           `db:"changed_at" json:"changed_at"`
}

const projectWorkCols = "project_id, machine_id, summary, error_code, changed_at"

// ListProjectWork returns every stored summary, by project.
func (q *Queries) ListProjectWork(ctx context.Context) ([]ProjectWork, error) {
	return queryAll[ProjectWork](ctx, q.db, "SELECT "+projectWorkCols+" FROM project_work ORDER BY project_id")
}

// GetProjectWork returns one project's summary, or ErrNotFound.
func (q *Queries) GetProjectWork(ctx context.Context, projectID string) (ProjectWork, error) {
	return queryOne[ProjectWork](ctx, q.db, "SELECT "+projectWorkCols+" FROM project_work WHERE project_id = $1", projectID)
}

// PutProjectWork stores a project's summary when its summary or its error code differs from the stored row, and
// says whether it wrote. The caller keeps the stored row in memory and calls only on a change; the statements guard
// again without locking an unchanged row (an UPDATE whose condition fails and an INSERT that does nothing take no
// row lock), because the database is shared and an unchanged summary must not write.
func (q *Queries) PutProjectWork(ctx context.Context, w ProjectWork) (ProjectWork, bool, error) {
	if len(w.Summary) == 0 {
		return ProjectWork{}, false, errors.New("store: a work summary is required")
	}
	if w.ChangedAt == 0 {
		w.ChangedAt = q.nowMs()
	}
	args := []any{w.ProjectID, w.MachineID, []byte(w.Summary), w.ErrorCode, w.ChangedAt}
	out, err := queryOne[ProjectWork](ctx, q.db, `UPDATE project_work SET machine_id = $2, summary = $3, error_code = $4,
  changed_at = $5 WHERE project_id = $1 AND (summary IS DISTINCT FROM $3::jsonb OR error_code IS DISTINCT FROM $4)
RETURNING `+projectWorkCols, args...)
	if err == nil {
		return out, true, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return ProjectWork{}, false, fmt.Errorf("store: put project work: %w", err)
	}
	out, err = queryOne[ProjectWork](ctx, q.db, `INSERT INTO project_work (project_id, machine_id, summary, error_code, changed_at)
VALUES ($1, $2, $3, $4, $5) ON CONFLICT (project_id) DO NOTHING RETURNING `+projectWorkCols, args...)
	switch {
	case err == nil:
		return out, true, nil
	case errors.Is(err, ErrNotFound): // the row exists and holds these values
		return w, false, nil
	}
	return ProjectWork{}, false, fmt.Errorf("store: put project work: %w", err)
}

// ListWorkSessions returns the sessions a project's Work view joins onto items (work.md, "Sessions on an item"):
// the live ones and those that ended at or after since, newest activity first, at most 500.
func (q *Queries) ListWorkSessions(ctx context.Context, projectID string, since int64) ([]Session, error) {
	return queryAll[Session](ctx, q.db, `SELECT `+sessionCols+` FROM sessions
		WHERE project_id = $1 AND (state <> 'ended' OR ended_at >= $2)
		ORDER BY coalesce(last_activity_at, created_at) DESC, lane_id LIMIT 500`, projectID, since)
}

// Progress is what one atc_progress call says (work.md, "atc_progress"). An empty Item or State keeps the stored
// value; Note is set as it is, so an empty note clears it.
type Progress struct {
	Item  string
	State string
	Note  string
}

// Applied returns the session's values after the call: what the row would hold.
func (p Progress) Applied(s Session) (item, state, note string) {
	item, state = deref(s.IssueRef), deref(s.WorkState)
	if p.Item != "" {
		item = p.Item
	}
	if p.State != "" {
		state = p.State
	}
	return item, state, p.Note
}

// ReportProgress records a session's own atc_progress. It reads the lane by key and writes only when the issue,
// the state or the note changes: one UPDATE and one session.work_changed event, which counts the note's bytes and
// never holds its text. It answers the session as it is after the call and whether it changed. An ended lane is
// ErrConflict-free: the caller checks the state it read.
func (q *Queries) ReportProgress(ctx context.Context, laneID string, p Progress) (Session, bool, error) {
	cur, err := q.GetSession(ctx, laneID)
	if err != nil {
		return Session{}, false, err
	}
	item, state, note := p.Applied(cur)
	if item == deref(cur.IssueRef) && state == deref(cur.WorkState) && note == deref(cur.WorkNote) {
		return cur, false, nil
	}
	var out Session
	err = q.atomic(ctx, func(q *Queries) error {
		now := q.nowMs()
		var err error
		out, err = queryOne[Session](ctx, q.db, `UPDATE sessions SET issue_ref = $2, work_state = $3, work_note = $4,
  work_at = $5, updated_at = $5 WHERE lane_id = $1 AND state <> 'ended' RETURNING `+sessionCols,
			laneID, nullString(item), nullString(state), nullString(note), now)
		if err != nil {
			return fmt.Errorf("store: report progress: %w", err)
		}
		return q.emit(ctx, SessionActor(laneID), "session.work_changed", Subject{SubjectSession, laneID},
			map[string]any{"item": item, "state": state, "note_bytes": len(note)})
	})
	if err != nil {
		return Session{}, false, err
	}
	return out, true, nil
}
