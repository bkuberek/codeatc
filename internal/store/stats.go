package store

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// This file holds the queries of the machine and project pages' stats panels (metrics.md, "Stats panels",
// "Queries"), and RolledThrough, which splits a range into the days the nightly rollup finished and the minutes
// after them. Every query is a constant string: nothing a request sends reaches the SQL text. Each names the
// index it runs on in metrics.md, and stats_test.go checks the plans.

// statsState is what the stats panels keep in memory, shared by a Store and its transactions.
type statsState struct {
	load sync.Mutex // held while RolledThrough reads the database, so the read happens once
	mu   sync.Mutex
	// rolledThrough is the midnight of the time zone at or before the start of the newest rollup run, 0 with none.
	rolledThrough int64
	rolledLoaded  bool
	ring          *ResourceRing
}

func newStatsState() *statsState { return &statsState{ring: newResourceRing()} }

func (s *statsState) rolled() (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rolledThrough, s.rolledLoaded
}

// setRolledThrough records a run of the rollup that wrote a row.
func (s *statsState) setRolledThrough(at int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rolledThrough, s.rolledLoaded = max(s.rolledThrough, at), true
}

// RolledThrough answers the midnight of the console's time zone at or before the start of the newest run of the
// daily rollup, in epoch milliseconds: the days before it are rolled up, and the daily tables hold them whole. It is
// 0 when nothing is rolled up. The store sets it after each run that wrote a row, and reads it once, on the first
// call after the console starts, from the newest updated_at of the rollup's rows; every other call is memory.
func (q *Queries) RolledThrough(ctx context.Context) (int64, error) {
	if at, ok := q.stats.rolled(); ok {
		return at, nil
	}
	q.stats.load.Lock()
	defer q.stats.load.Unlock()
	if at, ok := q.stats.rolled(); ok {
		return at, nil
	}
	var newest *int64
	if err := q.db.QueryRow(ctx, rolledThroughSQL).Scan(&newest); err != nil {
		return 0, fmt.Errorf("store: rolled through: %w", mapErr(err))
	}
	var at int64
	if newest != nil {
		settings, err := q.GetSettings(ctx)
		if err != nil {
			return 0, err
		}
		at = DayStart(time.UnixMilli(*newest), settings.TimeZone)
	}
	q.stats.setRolledThrough(at)
	at, _ = q.stats.rolled()
	return at, nil
}

const rolledThroughSQL = `SELECT max(updated_at) FROM usage_daily WHERE source = 'rollup'`

// StatsScope is the scope of a stats panel: a machine, or a project with its ID and its slug, the label its usage
// carries. Exactly one of MachineID and ProjectID is set.
type StatsScope struct {
	MachineID   string
	ProjectID   string
	ProjectSlug string
}

func (s StatsScope) machine() bool { return s.MachineID != "" }

// pick returns the machine's query or the project's.
func (s StatsScope) pick(machineSQL, projectSQL string) string {
	if s.machine() {
		return machineSQL
	}
	return projectSQL
}

// key is the scope's ID for the sessions queries.
func (s StatsScope) key() string {
	if s.machine() {
		return s.MachineID
	}
	return s.ProjectID
}

// StatsUsage is one sum of usage rows: a bucket of minutes (T) of U1, or a day (Day, YYYY-MM-DD) of U2 and U3.
// Source is the daily row's source, for U2.
type StatsUsage struct {
	T                   int64    `db:"t"`
	Day                 string   `db:"day"`
	MachineID           string   `db:"machine_id"`
	Provider            string   `db:"provider"`
	Source              string   `db:"source"`
	InputTokens         int64    `db:"input_tokens"`
	OutputTokens        int64    `db:"output_tokens"`
	CacheReadTokens     int64    `db:"cache_read_tokens"`
	CacheCreationTokens int64    `db:"cache_creation_tokens"`
	CostUSD             *float64 `db:"cost_usd"`
}

// TotalTokens is input, output, cache read and cache creation, as the Usage page counts them.
func (u StatsUsage) TotalTokens() int64 {
	return u.InputTokens + u.OutputTokens + u.CacheReadTokens + u.CacheCreationTokens
}

const statsMinuteSums = `sum(input_tokens)::bigint AS input_tokens, sum(output_tokens)::bigint AS output_tokens,
  sum(cache_read_tokens)::bigint AS cache_read_tokens, sum(cache_creation_tokens)::bigint AS cache_creation_tokens`

// U1, on usage_minute_machine or usage_minute_project.
const (
	statsMinutesSelect = `SELECT (minute_at / $4) * $4 AS t, '' AS day, machine_id, provider, '' AS source, ` + statsMinuteSums + `,
  sum(cost_usd)::float8 AS cost_usd FROM usage_minute WHERE `
	statsMinutesRange      = ` AND minute_at >= $2 AND minute_at < $3 GROUP BY 1, 3, 4 ORDER BY 1, 3, 4`
	statsMachineMinutesSQL = statsMinutesSelect + `machine_id = $1` + statsMinutesRange
	statsProjectMinutesSQL = statsMinutesSelect + `project_id = $1` + statsMinutesRange
)

// StatsMinutes is U1: the scope's usage_minute rows of [from, to) summed in SQL into buckets of stepMs, by machine
// and provider. A project's rows are those labelled with its slug.
func (q *Queries) StatsMinutes(ctx context.Context, scope StatsScope, from, to, stepMs int64) ([]StatsUsage, error) {
	if stepMs < StepMinute {
		return nil, invalid("the step is at least a minute")
	}
	id := scope.MachineID
	if !scope.machine() {
		id = scope.ProjectSlug
	}
	out, err := queryAll[StatsUsage](ctx, q.db, scope.pick(statsMachineMinutesSQL, statsProjectMinutesSQL), id, from, to, stepMs)
	if err != nil {
		return nil, fmt.Errorf("store: stats minutes: %w", err)
	}
	return out, nil
}

// U2, on the primary key of usage_daily, whose machine_id leads.
const statsMachineDaysSQL = `SELECT 0::bigint AS t, to_char(day, 'YYYY-MM-DD') AS day, machine_id, provider, source,
  sum(input_tokens)::bigint AS input_tokens, sum(output_tokens)::bigint AS output_tokens,
  sum(cache_read_tokens)::bigint AS cache_read_tokens, sum(cache_creation_tokens)::bigint AS cache_creation_tokens,
  sum(cost_estimate_usd)::float8 AS cost_usd
FROM usage_daily WHERE machine_id = $1 AND day >= $2::date AND day < $3::date
GROUP BY day, machine_id, provider, source ORDER BY day, provider, source`

// StatsMachineDays is U2: a machine's usage_daily rows of the days [fromDay, toDay), summed over models, per day,
// provider and source. The caller drops the ccusage rows of a day and provider that has rollup rows.
func (q *Queries) StatsMachineDays(ctx context.Context, machineID, fromDay, toDay string) ([]StatsUsage, error) {
	out, err := queryAll[StatsUsage](ctx, q.db, statsMachineDaysSQL, machineID, fromDay, toDay)
	if err != nil {
		return nil, fmt.Errorf("store: stats machine days: %w", err)
	}
	return out, nil
}

// U3, on the primary key of usage_daily_project.
const statsProjectDaysSQL = `SELECT 0::bigint AS t, to_char(day, 'YYYY-MM-DD') AS day, machine_id, provider, 'rollup' AS source,
  input_tokens, output_tokens, cache_read_tokens, cache_creation_tokens, cost_usd::float8 AS cost_usd
FROM usage_daily_project WHERE project = $1 AND day >= $2::date AND day < $3::date ORDER BY day, machine_id, provider`

// StatsProjectDays is U3: the usage_daily_project rows of a project label for the days [fromDay, toDay).
func (q *Queries) StatsProjectDays(ctx context.Context, slug, fromDay, toDay string) ([]StatsUsage, error) {
	out, err := queryAll[StatsUsage](ctx, q.db, statsProjectDaysSQL, slug, fromDay, toDay)
	if err != nil {
		return nil, fmt.Errorf("store: stats project days: %w", err)
	}
	return out, nil
}

// CountBy is a count of one key.
type CountBy struct {
	Key   *string `db:"key"`
	Count int     `db:"count"`
}

// S1, on sessions_ended.
const (
	statsEndedSelect      = `SELECT end_reason AS key, count(*)::int AS count FROM sessions WHERE state = 'ended' AND ended_at >= $2 AND ended_at < $3 AND `
	statsMachineEndedSQL  = statsEndedSelect + `machine_id = $1 GROUP BY 1`
	statsProjectEndedSQL  = statsEndedSelect + `project_id = $1 GROUP BY 1`
	statsRecentSelect     = `SELECT lane_id, handle, project_id, machine_id, provider, kind, role, title, started_at, created_at, ended_at, end_reason FROM sessions WHERE state = 'ended' AND ended_at >= $2 AND ended_at < $3 AND `
	statsRecentOrder      = ` ORDER BY ended_at DESC LIMIT 20`
	statsMachineRecentSQL = statsRecentSelect + `machine_id = $1` + statsRecentOrder
	statsProjectRecentSQL = statsRecentSelect + `project_id = $1` + statsRecentOrder
)

// StatsEndedByReason is S1: the scope's sessions that ended in [from, to), counted by end reason.
func (q *Queries) StatsEndedByReason(ctx context.Context, scope StatsScope, from, to int64) ([]CountBy, error) {
	out, err := queryAll[CountBy](ctx, q.db, scope.pick(statsMachineEndedSQL, statsProjectEndedSQL), scope.key(), from, to)
	if err != nil {
		return nil, fmt.Errorf("store: stats ended sessions: %w", err)
	}
	return out, nil
}

// EndedSession is a row of a panel's recent sessions.
type EndedSession struct {
	LaneID    string  `db:"lane_id"`
	Handle    string  `db:"handle"`
	ProjectID *string `db:"project_id"`
	MachineID string  `db:"machine_id"`
	Provider  string  `db:"provider"`
	Kind      string  `db:"kind"`
	Role      string  `db:"role"`
	Title     *string `db:"title"`
	StartedAt *int64  `db:"started_at"`
	CreatedAt int64   `db:"created_at"`
	EndedAt   *int64  `db:"ended_at"`
	EndReason *string `db:"end_reason"`
}

// StatsRecentSessions is S2: the latest 20 of the scope's sessions that ended in [from, to), newest first.
func (q *Queries) StatsRecentSessions(ctx context.Context, scope StatsScope, from, to int64) ([]EndedSession, error) {
	out, err := queryAll[EndedSession](ctx, q.db, scope.pick(statsMachineRecentSQL, statsProjectRecentSQL), scope.key(), from, to)
	if err != nil {
		return nil, fmt.Errorf("store: stats recent sessions: %w", err)
	}
	return out, nil
}

// LaunchCount is one role and start reason's launches of a range.
type LaunchCount struct {
	Role        string `db:"role"`
	StartReason string `db:"start_reason"`
	Count       int    `db:"count"`
	Failed      int    `db:"failed"`
	// LastHourWorkers is the limit's count: worker launches since an hour before the range's end.
	LastHourWorkers int `db:"last_hour_workers"`
}

// L1, on session_generations_started, then the primary key of sessions.
const (
	statsLaunchesSelect = `SELECT s.role, g.start_reason, count(*)::int AS count,
  count(*) FILTER (WHERE g.end_reason IN ('launch_failed', 'launch_expired'))::int AS failed,
  count(*) FILTER (WHERE s.role = 'worker' AND g.started_at >= $4)::int AS last_hour_workers
FROM session_generations g JOIN sessions s ON s.lane_id = g.lane_id
WHERE g.start_reason IN ('initial', 'resume', 'relaunch') AND g.started_at >= $2 AND g.started_at < $3
  AND s.kind = 'managed' AND `
	statsMachineLaunchesSQL = statsLaunchesSelect + `s.machine_id = $1 GROUP BY 1, 2 ORDER BY 1, 2`
	statsProjectLaunchesSQL = statsLaunchesSelect + `s.project_id = $1 GROUP BY 1, 2 ORDER BY 1, 2`
)

// StatsLaunches is L1: the generations of the scope's managed sessions that a launch or relaunch started in
// [from, to) (start reasons initial, resume and relaunch; a /clear is not one), by role and start reason, with those
// that ended launch_failed or launch_expired, and the worker launches since hourAgo.
func (q *Queries) StatsLaunches(ctx context.Context, scope StatsScope, from, to, hourAgo int64) ([]LaunchCount, error) {
	out, err := queryAll[LaunchCount](ctx, q.db, scope.pick(statsMachineLaunchesSQL, statsProjectLaunchesSQL), scope.key(), from, to, hourAgo)
	if err != nil {
		return nil, fmt.Errorf("store: stats launches: %w", err)
	}
	return out, nil
}

// L2, on events_type, then the primary key of sessions.
const (
	statsFailuresSelect = `SELECT e.data->>'code' AS key, count(*)::int AS count FROM events e JOIN sessions s ON s.lane_id = e.subject_id
WHERE e.type = 'session.launch_failed' AND e.subject_kind = 'session' AND e.recorded_at >= $2 AND e.recorded_at < $3 AND `
	statsMachineFailuresSQL = statsFailuresSelect + `s.machine_id = $1 GROUP BY 1`
	statsProjectFailuresSQL = statsFailuresSelect + `s.project_id = $1 GROUP BY 1`
)

// StatsLaunchFailures is L2: the session.launch_failed events of [from, to) of the scope's sessions, by code.
func (q *Queries) StatsLaunchFailures(ctx context.Context, scope StatsScope, from, to int64) ([]CountBy, error) {
	out, err := queryAll[CountBy](ctx, q.db, scope.pick(statsMachineFailuresSQL, statsProjectFailuresSQL), scope.key(), from, to)
	if err != nil {
		return nil, fmt.Errorf("store: stats launch failures: %w", err)
	}
	return out, nil
}

// R2, on events_subject read backward.
const connectedSinceSQL = `SELECT coalesce(occurred_at, recorded_at) FROM events
WHERE subject_kind = 'machine' AND subject_id = $1 AND type = 'machine.session_opened' ORDER BY rev DESC LIMIT 1`

// MachineConnectedSince is R2: when atcd opened its current epoch, from the newest machine.session_opened event,
// nil when none is kept.
func (q *Queries) MachineConnectedSince(ctx context.Context, machineID string) (*int64, error) {
	rows, err := q.db.Query(ctx, connectedSinceSQL, machineID)
	if err != nil {
		return nil, fmt.Errorf("store: connected since: %w", mapErr(err))
	}
	defer rows.Close()
	var at *int64
	if rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("store: connected since: %w", mapErr(err))
		}
		at = &v
	}
	return at, mapErr(rows.Err())
}

// ApprovalStat is an approval of a project panel's range.
type ApprovalStat struct {
	Kind      string `db:"kind"`
	State     string `db:"state"`
	CreatedAt int64  `db:"created_at"`
	DecidedAt *int64 `db:"decided_at"`
}

// A1: a sequential scan of approvals, which retention keeps small.
const statsApprovalsSQL = `SELECT kind, state, created_at, decided_at FROM approvals
WHERE project_id = $1 AND created_at >= $2 AND created_at < $3 LIMIT 10000`

// StatsApprovals is A1: a project's approvals created in [from, to), at most 10,000.
func (q *Queries) StatsApprovals(ctx context.Context, projectID string, from, to int64) ([]ApprovalStat, error) {
	out, err := queryAll[ApprovalStat](ctx, q.db, statsApprovalsSQL, projectID, from, to)
	if err != nil {
		return nil, fmt.Errorf("store: stats approvals: %w", err)
	}
	return out, nil
}

// RequestStat is an owner request of a project panel's range.
type RequestStat struct {
	Kind       string  `db:"kind"`
	State      string  `db:"state"`
	AnsweredBy *string `db:"answered_by"`
	Escalated  bool    `db:"escalated"`
	CreatedAt  int64   `db:"created_at"`
	ClosedAt   *int64  `db:"closed_at"`
}

// Q1: a sequential scan of owner_requests, which retention keeps small.
const statsRequestsSQL = `SELECT kind, state, answered_by, escalated_at IS NOT NULL AS escalated, created_at, closed_at
FROM owner_requests WHERE project_id = $1 AND created_at >= $2 AND created_at < $3 LIMIT 10000`

// StatsRequests is Q1: a project's owner requests created in [from, to), at most 10,000.
func (q *Queries) StatsRequests(ctx context.Context, projectID string, from, to int64) ([]RequestStat, error) {
	out, err := queryAll[RequestStat](ctx, q.db, statsRequestsSQL, projectID, from, to)
	if err != nil {
		return nil, fmt.Errorf("store: stats requests: %w", err)
	}
	return out, nil
}

// schedulesOfProjectWhere selects, against the alias s and with the project's ID as $1, the schedules whose action
// names the project: a launch's, a coordinator's or a send's to its coordinator, and a resume of a lane of the
// project. The archive of a project pauses them, and the project's stats panel lists them.
const schedulesOfProjectWhere = `s.action->>'project' = $1
  OR (s.action->>'kind' = 'resume' AND EXISTS (SELECT 1 FROM sessions x WHERE x.lane_id = s.action->>'lane_id' AND x.project_id = $1))`

// ScheduleStat is a schedule of a project panel.
type ScheduleStat struct {
	ID          string  `db:"id"`
	Name        string  `db:"name"`
	Kind        string  `db:"kind"`
	Paused      bool    `db:"paused"`
	NextRunAt   *int64  `db:"next_run_at"`
	LastRunAt   *int64  `db:"last_run_at"`
	LastOutcome *string `db:"last_outcome"`
}

// H1: a sequential scan of schedules, and the primary key of sessions for a resume.
const statsSchedulesSQL = `SELECT s.id, s.name, coalesce(s.action->>'kind', '') AS kind, s.paused, s.next_run_at, s.last_run_at, s.last_outcome
FROM schedules s WHERE (` + schedulesOfProjectWhere + `) ORDER BY s.name`

// StatsSchedules is H1: the schedules whose action names the project, by name.
func (q *Queries) StatsSchedules(ctx context.Context, projectID string) ([]ScheduleStat, error) {
	out, err := queryAll[ScheduleStat](ctx, q.db, statsSchedulesSQL, projectID)
	if err != nil {
		return nil, fmt.Errorf("store: stats schedules: %w", err)
	}
	return out, nil
}

// ScheduleRunCount is a count of one schedule's runs of one outcome and reason.
type ScheduleRunCount struct {
	ScheduleID string `db:"schedule_id"`
	Outcome    string `db:"outcome"`
	Reason     string `db:"reason"`
	Count      int    `db:"count"`
}

// H2, on schedule_runs_fired or schedule_runs_schedule.
const statsScheduleRunsSQL = `SELECT schedule_id, outcome, coalesce(reason, '') AS reason, count(*)::int AS count FROM schedule_runs
WHERE schedule_id = ANY($1) AND fired_at >= $2 AND fired_at < $3 GROUP BY 1, 2, 3`

// StatsScheduleRuns is H2: the runs of the schedules fired in [from, to), by schedule, outcome and reason. With no
// schedule it runs no query.
func (q *Queries) StatsScheduleRuns(ctx context.Context, scheduleIDs []string, from, to int64) ([]ScheduleRunCount, error) {
	if len(scheduleIDs) == 0 {
		return nil, nil
	}
	out, err := queryAll[ScheduleRunCount](ctx, q.db, statsScheduleRunsSQL, scheduleIDs, from, to)
	if err != nil {
		return nil, fmt.Errorf("store: stats schedule runs: %w", err)
	}
	return out, nil
}
