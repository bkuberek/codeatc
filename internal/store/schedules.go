package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// The owner's schedules and their runs (schedules.md; data-model.md, "Schedules"). The schedules module decides
// what a schedule does and when; the store keeps its rows, its claims and its events.

// Schedule is a row of schedules.
type Schedule struct {
	ID          string          `db:"id"`
	Name        string          `db:"name"`
	Cron        *string         `db:"cron"`
	RunAt       *int64          `db:"run_at"`
	Action      json.RawMessage `db:"action"`
	Paused      bool            `db:"paused"`
	NextRunAt   *int64          `db:"next_run_at"`
	LastRunAt   *int64          `db:"last_run_at"`
	LastOutcome *string         `db:"last_outcome"`
	CreatedAt   int64           `db:"created_at"`
	UpdatedAt   int64           `db:"updated_at"`
}

const scheduleCols = `id, name, cron, run_at, action, paused, next_run_at, last_run_at, last_outcome, created_at, updated_at`

// ScheduleRun is a row of schedule_runs.
type ScheduleRun struct {
	ID         string  `db:"id"`
	ScheduleID string  `db:"schedule_id"`
	Trigger    string  `db:"trigger"`
	DueAt      int64   `db:"due_at"`
	FiredAt    int64   `db:"fired_at"`
	Outcome    string  `db:"outcome"`
	Reason     *string `db:"reason"`
	Detail     *string `db:"detail"`
	LaneID     *string `db:"lane_id"`
	LaunchID   *string `db:"launch_id"`
	MessageIDs *string `db:"message_ids"`
}

const scheduleRunCols = `id, schedule_id, trigger, due_at, fired_at, outcome, reason, detail, lane_id, launch_id, message_ids`

// The run triggers, outcomes and the reasons the console pauses a schedule.
const (
	RunTriggerSchedule = "schedule"
	RunTriggerManual   = "manual"
	RunDone            = "done"
	RunSkipped         = "skipped"
	RunFailed          = "failed"
)

// Retention of schedule_runs (data-model.md, "Retention").
const (
	retentionScheduleRuns = 90 * 24 * time.Hour
	// ScheduleRunsKept is how many runs of one schedule retention keeps.
	ScheduleRunsKept = 1000
)

// ErrSlotClaimed says a run of the slot exists: the firing rolls back and the timer reads again.
var ErrSlotClaimed = errors.New("store: the slot has a run already")

// ErrScheduleMoved says next_run_at is not the instant the timer read: the owner changed the schedule.
var ErrScheduleMoved = errors.New("store: the schedule's next run moved")

// NewSchedule is a schedule to store. NextRunAt is nil for a paused one.
type NewSchedule struct {
	Name      string
	Cron      string // exactly one of Cron and RunAt
	RunAt     *int64
	Action    json.RawMessage
	Paused    bool
	NextRunAt *int64
}

// CreateSchedule stores a schedule and writes schedule.created with changes, the fields as the event records them.
// A name in use is ErrNameTaken.
func (q *Queries) CreateSchedule(ctx context.Context, n NewSchedule, changes map[string]any, by Actor) (Schedule, error) {
	var out Schedule
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		now := q.nowMs()
		var err error
		out, err = queryOne[Schedule](ctx, q.db, `
INSERT INTO schedules (id, name, cron, run_at, action, paused, next_run_at, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8) RETURNING `+scheduleCols,
			q.newID(), n.Name, nullString(n.Cron), n.RunAt, n.Action, n.Paused, n.NextRunAt, now)
		if errors.Is(err, ErrConflict) {
			return fmt.Errorf("%w: a schedule is named %s", ErrNameTaken, n.Name)
		}
		if err != nil {
			return fmt.Errorf("store: create schedule: %w", err)
		}
		return q.emit(ctx, by, "schedule.created", Subject{SubjectSchedule, out.ID}, changes)
	})
	return out, err
}

// ListedSchedule is a schedule with the reason of its latest slot's run, for the lists.
type ListedSchedule struct {
	Schedule
	LastReason *string `db:"last_reason"`
}

// ListSchedules returns every schedule, by name, each with its latest slot's reason, in one read.
func (q *Queries) ListSchedules(ctx context.Context) ([]ListedSchedule, error) {
	return queryAll[ListedSchedule](ctx, q.db, "SELECT "+prefixed("s", scheduleCols)+`, r.reason AS last_reason
FROM schedules s LEFT JOIN schedule_runs r ON r.schedule_id = s.id AND r.trigger = 'schedule' AND r.due_at = s.last_run_at
ORDER BY s.name`)
}

// GetListedSchedule reads a schedule by ID or name with its latest slot's reason.
func (q *Queries) GetListedSchedule(ctx context.Context, idOrName string) (ListedSchedule, error) {
	return queryOne[ListedSchedule](ctx, q.db, "SELECT "+prefixed("s", scheduleCols)+`, r.reason AS last_reason
FROM schedules s LEFT JOIN schedule_runs r ON r.schedule_id = s.id AND r.trigger = 'schedule' AND r.due_at = s.last_run_at
WHERE s.id = $1 OR s.name = $1 ORDER BY (s.id = $1) DESC LIMIT 1`, idOrName)
}

// GetSchedule reads a schedule by ID or name.
func (q *Queries) GetSchedule(ctx context.Context, idOrName string) (Schedule, error) {
	return queryOne[Schedule](ctx, q.db,
		"SELECT "+scheduleCols+" FROM schedules WHERE id = $1 OR name = $1 ORDER BY (id = $1) DESC LIMIT 1", idOrName)
}

// LockSchedule reads a schedule by ID and locks its row for the transaction.
func (q *Queries) LockSchedule(ctx context.Context, id string) (Schedule, error) {
	if !q.inScope {
		return Schedule{}, errors.New("store: LockSchedule needs a transaction")
	}
	return queryOne[Schedule](ctx, q.db, "SELECT "+scheduleCols+" FROM schedules WHERE id = $1 FOR UPDATE", id)
}

// NextRun computes a schedule's next run from its row as the transaction locked it, in the time zone the transaction
// reads: nil for none. The store calls it inside the transaction, so no change that commits between the caller's
// read and its write can leave a next run of a timing, a zone or a pause state that is no longer stored.
type NextRun func(s Schedule, loc *time.Location) (*int64, error)

// ScheduleUpdate is an owner's change of a schedule: each field that is set replaces the stored one. Timing set
// replaces both cron and run_at.
type ScheduleUpdate struct {
	Name   *string
	Timing bool
	Cron   string
	RunAt  *int64
	Action json.RawMessage
	// Next, with Timing set, computes next_run_at from the changed row when the locked row is not paused. A paused
	// row keeps no next run, whatever the caller read before the lock.
	Next NextRun
}

// UpdateSchedule changes a locked or unlocked schedule and writes schedule.updated with changes. A name in use is
// ErrNameTaken.
func (q *Queries) UpdateSchedule(ctx context.Context, id string, u ScheduleUpdate, changes map[string]any, by Actor) (Schedule, error) {
	var out Schedule
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		cur, err := q.LockSchedule(ctx, id)
		if err != nil {
			return err
		}
		name, cron, runAt, action, next := cur.Name, cur.Cron, cur.RunAt, cur.Action, cur.NextRunAt
		if u.Name != nil {
			name = *u.Name
		}
		if u.Timing {
			cron, runAt = nil, u.RunAt
			if u.Cron != "" {
				cron = &u.Cron
			}
		}
		if u.Action != nil {
			action = u.Action
		}
		if u.Timing && u.Next != nil && !cur.Paused {
			changed := cur
			changed.Cron, changed.RunAt = cron, runAt
			if next, err = q.nextRun(ctx, changed, u.Next); err != nil {
				return err
			}
		}
		out, err = queryOne[Schedule](ctx, q.db, `
UPDATE schedules SET name = $2, cron = $3, run_at = $4, action = $5, next_run_at = $6, updated_at = $7
WHERE id = $1 RETURNING `+scheduleCols, id, name, cron, runAt, action, next, q.nowMs())
		if errors.Is(err, ErrConflict) {
			return fmt.Errorf("%w: a schedule is named %s", ErrNameTaken, name)
		}
		if err != nil {
			return fmt.Errorf("store: update schedule: %w", err)
		}
		return q.emit(ctx, by, "schedule.updated", Subject{SubjectSchedule, id}, changes)
	})
	return out, err
}

// SetSchedulePaused pauses a schedule (next_run_at NULL) or resumes it (next_run_at from next, computed from the
// locked row) and writes schedule.paused or schedule.resumed. A schedule already in that state changes nothing and
// writes nothing; changed says which. reason is the system's (project_archived, machine_revoked, lane_deleted),
// empty for the owner.
func (q *Queries) SetSchedulePaused(ctx context.Context, id string, paused bool, next NextRun, reason string, by Actor) (Schedule, bool, error) {
	var out Schedule
	var changed bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		cur, err := q.LockSchedule(ctx, id)
		if err != nil {
			return err
		}
		out = cur
		if cur.Paused == paused {
			return nil
		}
		var at *int64
		if !paused && next != nil {
			if at, err = q.nextRun(ctx, cur, next); err != nil {
				return err
			}
		}
		if out, err = queryOne[Schedule](ctx, q.db, `
UPDATE schedules SET paused = $2, next_run_at = $3, updated_at = $4 WHERE id = $1 RETURNING `+scheduleCols,
			id, paused, at, q.nowMs()); err != nil {
			return fmt.Errorf("store: pause schedule: %w", err)
		}
		changed = true
		typ := "schedule.resumed"
		if paused {
			typ = "schedule.paused"
		}
		data := map[string]any{}
		if reason != "" {
			data["reason"] = reason
		}
		return q.emit(ctx, by, typ, Subject{SubjectSchedule, id}, data)
	})
	return out, changed, err
}

// nextRun calls next with s and the time_zone the transaction reads. The row, not the memory copy: a change of the
// zone updates the memory copy after its commit, and this transaction may already hold the events lock by then.
func (q *Queries) nextRun(ctx context.Context, s Schedule, next NextRun) (*int64, error) {
	var raw json.RawMessage
	err := q.db.QueryRow(ctx, "SELECT value FROM console_settings WHERE key = $1", SettingTimeZone).Scan(&raw)
	var zone string
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// No zone is stored before the console settles one at start: the memory copy has the default.
		settings, err := q.GetSettings(ctx)
		if err != nil {
			return nil, err
		}
		zone = settings.TimeZone
	case err != nil:
		return nil, fmt.Errorf("store: read time zone: %w", mapErr(err))
	default:
		if err := json.Unmarshal(raw, &zone); err != nil {
			return nil, fmt.Errorf("store: read time zone: %w", err)
		}
	}
	return next(s, LoadZone(zone))
}

// DeleteSchedule deletes a schedule with its runs and writes schedule.deleted with its name.
func (q *Queries) DeleteSchedule(ctx context.Context, id string, by Actor) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		var name string
		err := q.db.QueryRow(ctx, "DELETE FROM schedules WHERE id = $1 RETURNING name", id).Scan(&name)
		if err != nil {
			return fmt.Errorf("store: delete schedule: %w", mapErr(err))
		}
		return q.emit(ctx, by, "schedule.deleted", Subject{SubjectSchedule, id}, map[string]any{"name": name})
	})
}

// EarliestScheduleRun is min(next_run_at) of the schedules that have one, through schedules_next; false when none
// has one.
func (q *Queries) EarliestScheduleRun(ctx context.Context) (int64, bool, error) {
	var at *int64
	if err := q.db.QueryRow(ctx, "SELECT min(next_run_at) FROM schedules WHERE next_run_at IS NOT NULL").Scan(&at); err != nil {
		return 0, false, fmt.Errorf("store: earliest schedule run: %w", mapErr(err))
	}
	if at == nil {
		return 0, false, nil
	}
	return *at, true, nil
}

// DueSchedules reads the schedules whose next run has come, oldest first, at most limit.
func (q *Queries) DueSchedules(ctx context.Context, now int64, limit int) ([]Schedule, error) {
	return queryAll[Schedule](ctx, q.db, `
SELECT `+scheduleCols+` FROM schedules WHERE next_run_at IS NOT NULL AND next_run_at <= $1
ORDER BY next_run_at, id LIMIT $2`, now, limit)
}

// InsertScheduleRuns inserts runs. A run whose (schedule, trigger, slot) has one is ErrSlotClaimed, which rolls the
// caller's transaction back.
func (q *Queries) InsertScheduleRuns(ctx context.Context, runs []ScheduleRun) error {
	if len(runs) == 0 {
		return nil
	}
	if !q.inScope {
		return errors.New("store: InsertScheduleRuns needs a transaction")
	}
	n := len(runs)
	// One multi-row VALUES, which both backends take; a tick claims a handful of runs.
	var values strings.Builder
	args := make([]any, 0, n*11)
	for i, r := range runs {
		if i > 0 {
			values.WriteString(", ")
		}
		values.WriteString("(")
		for c := range 11 {
			if c > 0 {
				values.WriteString(", ")
			}
			values.WriteString("$" + strconv.Itoa(i*11+c+1))
		}
		values.WriteString(")")
		args = append(args, r.ID, r.ScheduleID, r.Trigger, r.DueAt, r.FiredAt, r.Outcome, r.Reason, r.Detail, r.LaneID,
			r.LaunchID, r.MessageIDs)
	}
	tag, err := q.exec(ctx, `
INSERT INTO schedule_runs (`+scheduleRunCols+`) VALUES `+values.String()+`
ON CONFLICT (schedule_id, trigger, due_at) DO NOTHING`, args...)
	if err != nil {
		return fmt.Errorf("store: insert schedule runs: %w", mapErr(err))
	}
	if tag.RowsAffected() != int64(n) {
		return ErrSlotClaimed
	}
	return nil
}

// GetScheduleRun reads a run by its schedule, trigger and slot.
func (q *Queries) GetScheduleRun(ctx context.Context, scheduleID, trigger string, dueAt int64) (ScheduleRun, error) {
	return queryOne[ScheduleRun](ctx, q.db, "SELECT "+scheduleRunCols+` FROM schedule_runs
WHERE schedule_id = $1 AND trigger = $2 AND due_at = $3`, scheduleID, trigger, dueAt)
}

// ScheduleRunCursor is where a page of runs starts: below the slot and ID of the last run of the page before.
type ScheduleRunCursor struct {
	DueAt int64
	ID    string
}

// ScheduleRuns reads a schedule's runs, newest first, through schedule_runs_schedule: at most limit, below after
// when it is not nil.
func (q *Queries) ScheduleRuns(ctx context.Context, scheduleID string, limit int, after *ScheduleRunCursor) ([]ScheduleRun, error) {
	if after == nil {
		return queryAll[ScheduleRun](ctx, q.db, "SELECT "+scheduleRunCols+` FROM schedule_runs
WHERE schedule_id = $1 ORDER BY due_at DESC, id DESC LIMIT $2`, scheduleID, limit)
	}
	return queryAll[ScheduleRun](ctx, q.db, "SELECT "+scheduleRunCols+` FROM schedule_runs
WHERE schedule_id = $1 AND (due_at, id) < ($3, $4) ORDER BY due_at DESC, id DESC LIMIT $2`,
		scheduleID, limit, after.DueAt, after.ID)
}

// AdvanceSchedule records a firing on its locked row: the next slot (nil when there is none), and the latest slot
// with its outcome.
func (q *Queries) AdvanceSchedule(ctx context.Context, id string, next *int64, lastRunAt int64, lastOutcome string) error {
	if _, err := q.exec(ctx, `
UPDATE schedules SET next_run_at = $2, last_run_at = $3, last_outcome = $4, updated_at = $5 WHERE id = $1`,
		id, next, lastRunAt, lastOutcome, q.nowMs()); err != nil {
		return fmt.Errorf("store: advance schedule: %w", mapErr(err))
	}
	return nil
}

// ScheduleFired writes schedule.fired.
func (q *Queries) ScheduleFired(ctx context.Context, id string, data any, by Actor) error {
	return q.emit(ctx, by, "schedule.fired", Subject{SubjectSchedule, id}, data)
}

// CronSchedulesRunning reads the cron schedules that are not paused: the ones a change of the time zone moves.
func (q *Queries) CronSchedulesRunning(ctx context.Context) ([]Schedule, error) {
	return queryAll[Schedule](ctx, q.db,
		"SELECT "+scheduleCols+" FROM schedules WHERE cron IS NOT NULL AND NOT paused ORDER BY id")
}

// SetScheduleNext sets next_run_at alone: the settings hook's recomputation in a new zone.
func (q *Queries) SetScheduleNext(ctx context.Context, id string, next *int64) error {
	if _, err := q.exec(ctx, "UPDATE schedules SET next_run_at = $2, updated_at = $3 WHERE id = $1 AND NOT paused",
		id, next, q.nowMs()); err != nil {
		return fmt.Errorf("store: set schedule next run: %w", mapErr(err))
	}
	return nil
}

// ClearPausedScheduleNext clears next_run_at of a schedule that is paused: a row the pre-X103 race left with a next run.
func (q *Queries) ClearPausedScheduleNext(ctx context.Context, id string) error {
	if _, err := q.exec(ctx, "UPDATE schedules SET next_run_at = NULL, updated_at = $2 WHERE id = $1 AND paused",
		id, q.nowMs()); err != nil {
		return fmt.Errorf("store: clear paused schedule next run: %w", mapErr(err))
	}
	return nil
}

// ScheduleName is the name of a schedule, for the wrapper line of a message it sent; empty when it is gone.
func (q *Queries) ScheduleName(ctx context.Context, id string) (string, error) {
	var name string
	err := q.db.QueryRow(ctx, "SELECT name FROM schedules WHERE id = $1", id).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, mapErr(err)
}

// pauseSchedulesWhere pauses the schedules that are not paused and match where (against the alias s, with one
// parameter $1), each with schedule.paused by the system and reason, in the caller's transaction.
func (q *Queries) pauseSchedulesWhere(ctx context.Context, where string, arg any, reason string) error {
	ids, err := queryAll[idRow](ctx, q.db, `
UPDATE schedules s SET paused = true, next_run_at = NULL, updated_at = $2
WHERE NOT s.paused AND (`+where+`) RETURNING s.id`, arg, q.nowMs())
	if err != nil {
		return fmt.Errorf("store: pause schedules: %w", err)
	}
	for _, r := range ids {
		if err := q.emit(ctx, SystemActor, "schedule.paused", Subject{SubjectSchedule, r.ID}, map[string]any{"reason": reason}); err != nil {
			return err
		}
	}
	return nil
}

type idRow struct {
	ID string `db:"id"`
}

// pauseSchedulesOfProject pauses the schedules whose action names an archived project: a launch's, a coordinator's
// or a send's to its coordinator, and a resume of a lane of the project.
func (q *Queries) pauseSchedulesOfProject(ctx context.Context, projectID string) error {
	return q.pauseSchedulesWhere(ctx, schedulesOfProjectWhere, projectID, "project_archived")
}

// pauseSchedulesOfMachine pauses the launch schedules on a revoked machine and the resume schedules of its lanes.
func (q *Queries) pauseSchedulesOfMachine(ctx context.Context, machineID string) error {
	return q.pauseSchedulesWhere(ctx, `(s.action->>'kind' = 'launch' AND s.action->>'machine' = $1)
  OR (s.action->>'kind' = 'resume' AND EXISTS (SELECT 1 FROM sessions x WHERE x.lane_id = s.action->>'lane_id' AND x.machine_id = $1))`,
		machineID, "machine_revoked")
}

// deleteSessionsInBatches is retention's delete of ended sessions: each batch, in its own transaction, also pauses
// the resume schedules that name a deleted lane.
func (q *Queries) deleteSessionsInBatches(ctx context.Context, where string, arg int64) (int64, error) {
	sql := fmt.Sprintf(
		"DELETE FROM sessions WHERE ctid IN (SELECT t.ctid FROM sessions t WHERE %s LIMIT %d) RETURNING lane_id",
		where, RetentionBatch)
	var total int64
	for {
		var n int
		err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
			lanes, err := queryAll[laneRef](ctx, q.db, sql, arg)
			if err != nil {
				return fmt.Errorf("store: retention delete from sessions: %w", err)
			}
			n = len(lanes)
			if n == 0 {
				return nil
			}
			ids := make([]string, n)
			for i, l := range lanes {
				ids[i] = l.LaneID
			}
			return q.pauseSchedulesWhere(ctx, `s.action->>'kind' = 'resume' AND s.action->>'lane_id' = ANY($1)`, ids, "lane_deleted")
		})
		total += int64(n)
		if err != nil {
			return total, err
		}
		if n < RetentionBatch {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}
