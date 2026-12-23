package store

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// This file holds the chart queries of the console's usage views (metrics.md, "Console charts"). They aggregate
// usage_minute in SQL, at 1-minute, 5-minute or hourly steps, and read the cumulative counters and the windows
// for the live numbers. The raw reads are in usage.go.

// The steps a series may be aggregated at, in milliseconds.
const (
	StepMinute = int64(60_000)
	Step5Min   = 5 * StepMinute
	StepHour   = 60 * StepMinute
)

// The dimensions a series may be grouped by. The empty group is one series.
const (
	GroupNone     = ""
	GroupProvider = "provider"
	GroupMachine  = "machine"
	GroupProject  = "project"
	GroupModel    = "model"
	GroupLane     = "lane"
)

// UnassignedProject is the project of a rollup that no rule placed.
const UnassignedProject = "unassigned"

// groupExpr maps a dimension to its SQL expression. The strings are constants of this file, so nothing a caller
// sends reaches the SQL text.
var groupExpr = map[string]string{
	GroupNone:     "'all'",
	GroupProvider: "provider",
	GroupMachine:  "machine_id",
	GroupProject:  "coalesce(project_id, '" + UnassignedProject + "')",
	GroupModel:    "model",
	GroupLane:     "coalesce(lane_id, '')",
}

// ValidGroup says whether g is a dimension a series may be grouped by.
func ValidGroup(g string) bool { _, ok := groupExpr[g]; return ok }

// SeriesQuery selects rollup rows to aggregate. From and To bound minute_at, [From, To). StepMs is one of the
// steps above, or a multiple of a minute.
type SeriesQuery struct {
	From, To int64
	StepMs   int64
	GroupBy  string
	// The filters. Zero fields do not filter. Project is a label, and UnassignedProject selects the rollups with none.
	MachineID string
	Provider  string
	LaneID    string
	Project   string
	Model     string
}

// seriesDetailKeys are the detail counters a series sums, in the order of the columns.
var seriesDetailKeys = []string{
	"lines_added", "lines_removed", "commits", "pull_requests", "edit_accepted", "edit_rejected",
	"request_ms_sum", "turn_ms_sum", "turn_count", "ttft_ms_sum", "ttft_count",
}

// SeriesRow is the sum of one group over one step.
type SeriesRow struct {
	T                   int64
	Group               string
	InputTokens         int64
	OutputTokens        int64
	CacheReadTokens     int64
	CacheCreationTokens int64
	ReasoningTokens     int64
	CostUSD             *float64
	ActiveMs            int64
	Requests            int64
	Errors              int64
	// Detail holds the sums of seriesDetailKeys.
	Detail map[string]float64
}

// where builds the shared WHERE clause and its arguments.
func (f SeriesQuery) where() (string, []any, error) {
	if f.StepMs < StepMinute || f.StepMs%StepMinute != 0 {
		return "", nil, invalid("the step is a whole number of minutes")
	}
	if f.To <= f.From {
		return "", nil, invalid("the range is empty")
	}
	var conds []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	add("minute_at >= ?", f.From)
	add("minute_at < ?", f.To)
	if f.MachineID != "" {
		add("machine_id = ?", f.MachineID)
	}
	if f.Provider != "" {
		add("provider = ?", f.Provider)
	}
	if f.LaneID != "" {
		add("lane_id = ?", f.LaneID)
	}
	if f.Model != "" {
		add("model = ?", f.Model)
	}
	switch f.Project {
	case "":
	case UnassignedProject:
		conds = append(conds, "project_id IS NULL")
	default:
		add("project_id = ?", f.Project)
	}
	return " WHERE " + strings.Join(conds, " AND "), args, nil
}

// UsageSeries sums the rollup rows of a range into steps, per group, in SQL. A step with no row has no result: a
// minute with no row is a gap, not zero. Rows come back oldest step first.
func (q *Queries) UsageSeries(ctx context.Context, f SeriesQuery) ([]SeriesRow, error) {
	group, ok := groupExpr[f.GroupBy]
	if !ok {
		return nil, invalid("unknown group %q", f.GroupBy)
	}
	where, args, err := f.where()
	if err != nil {
		return nil, err
	}
	var detail strings.Builder
	for _, key := range seriesDetailKeys {
		fmt.Fprintf(&detail, ", coalesce(sum(CASE WHEN %s THEN (detail->>'%s')::numeric END), 0)::float8",
			q.dialect.jsonIsNumber("detail", key), key)
	}
	args = append(args, f.StepMs)
	step := "$" + strconv.Itoa(len(args))
	sql := fmt.Sprintf(`SELECT (minute_at / %[1]s::bigint) * %[1]s::bigint AS t, %[2]s AS g,
  sum(input_tokens)::bigint, sum(output_tokens)::bigint, sum(cache_read_tokens)::bigint, sum(cache_creation_tokens)::bigint,
  sum(reasoning_tokens)::bigint, sum(cost_usd)::float8, sum(active_ms)::bigint, sum(request_count)::bigint, sum(error_count)::bigint%[3]s
FROM usage_minute%[4]s GROUP BY 1, 2 ORDER BY 1, 2`, step, group, detail.String(), where)
	rows, err := q.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("store: usage series: %w", mapErr(err))
	}
	defer rows.Close()
	var out []SeriesRow
	for rows.Next() {
		r := SeriesRow{Detail: make(map[string]float64, len(seriesDetailKeys))}
		sums := make([]float64, len(seriesDetailKeys))
		dest := []any{
			&r.T, &r.Group, &r.InputTokens, &r.OutputTokens, &r.CacheReadTokens, &r.CacheCreationTokens, &r.ReasoningTokens,
			&r.CostUSD, &r.ActiveMs, &r.Requests, &r.Errors,
		}
		for i := range sums {
			dest = append(dest, &sums[i])
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("store: usage series: %w", mapErr(err))
		}
		for i, key := range seriesDetailKeys {
			r.Detail[key] = sums[i]
		}
		out = append(out, r)
	}
	return out, mapErr(rows.Err())
}

// The nested detail counters a series can break down: errors by status, and tool calls by tool and result.
const (
	NestedErrorsByStatus = "errors_by_status"
	NestedToolCalls      = "tool_calls"
)

// NestedRow is one counter of a nested detail object, summed over a step. Key is the status or the tool, and Sub
// is the result of a tool call ("" for errors by status).
type NestedRow struct {
	T     int64
	Key   string
	Sub   string
	Value float64
}

// UsageNested sums one nested detail counter of the rollup rows into steps. The group of the query is ignored: the
// series are the keys of the counter.
func (q *Queries) UsageNested(ctx context.Context, f SeriesQuery, which string) ([]NestedRow, error) {
	where, args, err := f.where()
	if err != nil {
		return nil, err
	}
	args = append(args, f.StepMs)
	step := "$" + strconv.Itoa(len(args))
	var sql string
	switch which {
	case NestedErrorsByStatus:
		sql = fmt.Sprintf(`SELECT (u.minute_at / %[1]s::bigint) * %[1]s::bigint AS t, kv.key, '' AS sub,
  sum((kv.value #>> '{}')::numeric)::float8
FROM usage_minute u, LATERAL jsonb_each(CASE WHEN jsonb_typeof(u.detail->'errors_by_status') = 'object' THEN u.detail->'errors_by_status' ELSE '{}'::jsonb END) kv
%[2]s AND jsonb_typeof(kv.value) = 'number' GROUP BY 1, 2, 3 ORDER BY 1, 2`, step, qualify(where))
	case NestedToolCalls:
		sql = fmt.Sprintf(`SELECT (u.minute_at / %[1]s::bigint) * %[1]s::bigint AS t, tool.key, res.key,
  sum((res.value #>> '{}')::numeric)::float8
FROM usage_minute u,
  LATERAL jsonb_each(CASE WHEN jsonb_typeof(u.detail->'tool_calls') = 'object' THEN u.detail->'tool_calls' ELSE '{}'::jsonb END) tool,
  LATERAL jsonb_each(CASE WHEN jsonb_typeof(tool.value) = 'object' THEN tool.value ELSE '{}'::jsonb END) res
%[2]s AND jsonb_typeof(res.value) = 'number' GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`, step, qualify(where))
	default:
		return nil, invalid("unknown nested counter %q", which)
	}
	if q.dialect.name == "sqlite" {
		sql = sqliteNested(which, step, qualify(where))
	}
	rows, err := q.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("store: usage nested: %w", mapErr(err))
	}
	defer rows.Close()
	var out []NestedRow
	for rows.Next() {
		var r NestedRow
		if err := rows.Scan(&r.T, &r.Key, &r.Sub, &r.Value); err != nil {
			return nil, fmt.Errorf("store: usage nested: %w", mapErr(err))
		}
		out = append(out, r)
	}
	return out, mapErr(rows.Err())
}

// sqliteNested is UsageNested on SQLite: json_each walks the objects, and its type column keeps the numbers.
func sqliteNested(which, step, where string) string {
	if which == NestedErrorsByStatus {
		return fmt.Sprintf(`SELECT (u.minute_at / %[1]s::bigint) * %[1]s::bigint AS t, kv.key, '' AS sub, sum(kv.value)::float8
FROM usage_minute u, json_each(CASE WHEN json_type(u.detail, '$.errors_by_status') = 'object'
  THEN json_extract(u.detail, '$.errors_by_status') ELSE '{}' END) kv
%[2]s AND kv.type IN ('integer', 'real') GROUP BY 1, 2, 3 ORDER BY 1, 2`, step, where)
	}
	return fmt.Sprintf(`SELECT (u.minute_at / %[1]s::bigint) * %[1]s::bigint AS t, tool.key, res.key, sum(res.value)::float8
FROM usage_minute u,
  json_each(CASE WHEN json_type(u.detail, '$.tool_calls') = 'object' THEN json_extract(u.detail, '$.tool_calls') ELSE '{}' END) tool,
  json_each(CASE WHEN tool.type = 'object' THEN tool.value ELSE '{}' END) res
%[2]s AND res.type IN ('integer', 'real') GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`, step, where)
}

// qualify prefixes the columns of a where clause with the alias u, for the queries that join the detail object.
func qualify(where string) string {
	for _, col := range []string{"minute_at", "machine_id", "provider", "lane_id", "model", "project_id"} {
		where = strings.ReplaceAll(where, " "+col+" ", " u."+col+" ")
	}
	return strings.Replace(where, " WHERE minute_at", " WHERE u.minute_at", 1)
}

// DroppedMinute is a rollup that a machine's atcd discarded from its buffer: the chart draws a break there.
type DroppedMinute struct {
	MachineID string
	MinuteAt  int64
}

// DroppedMinutes returns the dropped-rollup markers of a range, oldest first. Each is stored as an event with the
// machine as its subject.
func (q *Queries) DroppedMinutes(ctx context.Context, from, to int64, machineID string) ([]DroppedMinute, error) {
	args := []any{from, to}
	machine := ""
	if machineID != "" {
		args = append(args, machineID)
		machine = " AND subject_id = $3"
	}
	rows, err := q.db.Query(ctx, `SELECT subject_id, (data->>'minute_at')::bigint AS minute_at FROM events
WHERE type = 'usage.minute' AND subject_kind = 'machine' AND `+q.dialect.jsonIsNumber("data", "minute_at")+`
  AND (data->>'minute_at')::bigint >= $1 AND (data->>'minute_at')::bigint < $2`+machine+` ORDER BY 2, 1`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: dropped minutes: %w", mapErr(err))
	}
	defer rows.Close()
	var out []DroppedMinute
	for rows.Next() {
		var d DroppedMinute
		if err := rows.Scan(&d.MachineID, &d.MinuteAt); err != nil {
			return nil, fmt.Errorf("store: dropped minutes: %w", mapErr(err))
		}
		out = append(out, d)
	}
	return out, mapErr(rows.Err())
}

// MachineBreak is a span in which a machine was unreachable. To is 0 while it still is.
type MachineBreak struct {
	MachineID string
	From, To  int64
}

// MachineBreaks returns the spans of a range in which machines were unreachable, from machine.unreachable and
// machine.reachable events. A span that began before the range starts at its beginning.
func (q *Queries) MachineBreaks(ctx context.Context, from, to int64, machineID string) ([]MachineBreak, error) {
	args := []any{to}
	machine := ""
	if machineID != "" {
		args = append(args, machineID)
		machine = " AND subject_id = $2"
	}
	// The events up to the end of the range, oldest first: the state at its start is the last one before it.
	rows, err := q.db.Query(ctx, `SELECT subject_id, type, coalesce(occurred_at, recorded_at) AS at FROM events
WHERE type IN ('machine.unreachable', 'machine.reachable') AND subject_kind = 'machine'
  AND coalesce(occurred_at, recorded_at) < $1`+machine+` ORDER BY rev`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: machine breaks: %w", mapErr(err))
	}
	defer rows.Close()
	open := map[string]int64{}
	var out []MachineBreak
	for rows.Next() {
		var id, typ string
		var at int64
		if err := rows.Scan(&id, &typ, &at); err != nil {
			return nil, fmt.Errorf("store: machine breaks: %w", mapErr(err))
		}
		if typ == "machine.unreachable" {
			if _, already := open[id]; !already {
				open[id] = at
			}
			continue
		}
		if start, was := open[id]; was {
			delete(open, id)
			if at > from {
				out = append(out, MachineBreak{MachineID: id, From: max(start, from), To: at})
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	for id, start := range open {
		out = append(out, MachineBreak{MachineID: id, From: max(start, from)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].From != out[j].From {
			return out[i].From < out[j].From
		}
		return out[i].MachineID < out[j].MachineID
	})
	return out, nil
}

// TodayRow is one provider, machine and project's counters since a moment: for each generation, the latest
// cumulative counters minus the last ones before the moment, summed.
type TodayRow struct {
	Provider            string   `db:"provider"`
	MachineID           string   `db:"machine_id"`
	Project             string   `db:"project"`
	InputTokens         int64    `db:"input_tokens"`
	OutputTokens        int64    `db:"output_tokens"`
	CacheReadTokens     int64    `db:"cache_read_tokens"`
	CacheCreationTokens int64    `db:"cache_creation_tokens"`
	ReasoningTokens     int64    `db:"reasoning_tokens"`
	CostUSD             *float64 `db:"cost_usd"`
}

// UsageToday computes "today" the way metrics.md defines it (Live usage in the console): the sum, over
// generations, of each counter's latest value minus its last value before the start of the day. A generation
// that did not report since the start of the day adds nothing. The project is the slug of the registry project.
func (q *Queries) UsageToday(ctx context.Context, since int64) ([]TodayRow, error) {
	return queryAll[TodayRow](ctx, q.db, `
WITH `+q.latestSnapshots("latest", "", false)+`,
`+q.latestSnapshots("before", "WHERE taken_at < $1", false)+`
SELECT l.provider, l.machine_id, coalesce(p.slug, '`+UnassignedProject+`') AS project,
  sum(greatest(l.input_tokens - coalesce(b.input_tokens, 0), 0))::bigint AS input_tokens,
  sum(greatest(l.output_tokens - coalesce(b.output_tokens, 0), 0))::bigint AS output_tokens,
  sum(greatest(l.cache_read_tokens - coalesce(b.cache_read_tokens, 0), 0))::bigint AS cache_read_tokens,
  sum(greatest(l.cache_creation_tokens - coalesce(b.cache_creation_tokens, 0), 0))::bigint AS cache_creation_tokens,
  sum(greatest(l.reasoning_tokens - coalesce(b.reasoning_tokens, 0), 0))::bigint AS reasoning_tokens,
  sum(CASE WHEN l.cost_usd IS NULL THEN NULL ELSE greatest(l.cost_usd - coalesce(b.cost_usd, 0), 0) END)::float8 AS cost_usd
FROM latest l
LEFT JOIN before b ON b.lane_id = l.lane_id AND b.generation = l.generation
LEFT JOIN projects p ON p.id = l.project_id
WHERE l.taken_at >= $1
GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`, since)
}

// latestSnapshots is the CTE name: the newest snapshot of each lane and generation in session_usage, of the rows
// where selects. Postgres keeps DISTINCT ON, which reads the whole table about a third faster than the window form
// does there; SQLite has no DISTINCT ON. ranked adds gen_rank, 1 for a lane's newest generation, which SQLite's
// newestGenerationContext reads.
func (q *Queries) latestSnapshots(name, where string, ranked bool) string {
	if q.dialect.name != "sqlite" {
		return name + ` AS (
  SELECT DISTINCT ON (lane_id, generation) * FROM session_usage ` + where + ` ORDER BY lane_id, generation, taken_at DESC)`
	}
	inner := `SELECT su.*, row_number() OVER (PARTITION BY lane_id, generation ORDER BY taken_at DESC) AS rn
    FROM session_usage su ` + where
	if ranked {
		return name + ` AS (
  SELECT y.*, row_number() OVER (PARTITION BY lane_id ORDER BY generation DESC) AS gen_rank FROM (
    ` + inner + `
  ) y WHERE rn = 1)`
	}
	return name + ` AS (
  SELECT * FROM (
    ` + inner + `
  ) x WHERE rn = 1)`
}

// newestGenerationContext is the context_tokens of a lane's newest generation, in a GROUP BY lane_id of the ranked
// latest CTE.
func (q *Queries) newestGenerationContext() string {
	if q.dialect.name != "sqlite" {
		return "(array_agg(context_tokens ORDER BY generation DESC))[1]"
	}
	return "max(CASE WHEN gen_rank = 1 THEN context_tokens END)"
}

// SessionUsageFilter selects the lanes of the session table. Zero fields do not filter.
type SessionUsageFilter struct {
	Provider  string
	MachineID string
	ProjectID string // the registry ID
	LaneID    string
	LiveOnly  bool
	// Since keeps the lanes with activity at or after it, in epoch milliseconds.
	Since int64
	Limit int
}

// SessionUsageRow is a lane with its counters, summed over its generations.
type SessionUsageRow struct {
	LaneID              string   `db:"lane_id"`
	MachineID           string   `db:"machine_id"`
	MachineName         string   `db:"machine_name"`
	ProjectID           *string  `db:"project_id"`
	Project             *string  `db:"project"`
	Provider            string   `db:"provider"`
	Kind                string   `db:"kind"`
	Role                string   `db:"role"`
	State               string   `db:"state"`
	Title               *string  `db:"title"`
	Model               *string  `db:"model"`
	Generation          int      `db:"generation"`
	IssueRef            *string  `db:"issue_ref"`
	Warnings            []string `db:"warnings"`
	StartedAt           *int64   `db:"started_at"`
	LastActivityAt      *int64   `db:"last_activity_at"`
	EndedAt             *int64   `db:"ended_at"`
	InputTokens         int64    `db:"input_tokens"`
	OutputTokens        int64    `db:"output_tokens"`
	CacheReadTokens     int64    `db:"cache_read_tokens"`
	CacheCreationTokens int64    `db:"cache_creation_tokens"`
	ReasoningTokens     int64    `db:"reasoning_tokens"`
	ContextTokens       *int64   `db:"context_tokens"`
	CostUSD             *float64 `db:"cost_usd"`
}

// SessionsWithUsage lists lanes with the latest cumulative counters of each generation summed, newest activity
// first. A lane that reported no usage has zero counters and no estimate.
func (q *Queries) SessionsWithUsage(ctx context.Context, f SessionUsageFilter) ([]SessionUsageRow, error) {
	var conds []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	if f.Provider != "" {
		add("s.provider = ?", f.Provider)
	}
	if f.MachineID != "" {
		add("s.machine_id = ?", f.MachineID)
	}
	if f.ProjectID != "" {
		add("s.project_id = ?", f.ProjectID)
	}
	if f.LaneID != "" {
		add("s.lane_id = ?", f.LaneID)
	}
	if f.LiveOnly {
		conds = append(conds, "s.state <> 'ended'")
	}
	if f.Since > 0 {
		add("coalesce(s.last_activity_at, s.state_at) >= ?", f.Since)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	args = append(args, clampLimit(f.Limit))
	return queryAll[SessionUsageRow](ctx, q.db, `
WITH `+q.latestSnapshots("latest", "", true)+`,
totals AS (
  SELECT lane_id, sum(input_tokens)::bigint AS input_tokens, sum(output_tokens)::bigint AS output_tokens,
    sum(cache_read_tokens)::bigint AS cache_read_tokens, sum(cache_creation_tokens)::bigint AS cache_creation_tokens,
    sum(reasoning_tokens)::bigint AS reasoning_tokens, sum(cost_usd)::float8 AS cost_usd,
    `+q.newestGenerationContext()+` AS context_tokens
  FROM latest GROUP BY lane_id)
SELECT s.lane_id, s.machine_id, m.name AS machine_name, s.project_id, p.slug AS project, s.provider, s.kind, s.role,
  s.state, s.title, s.model, s.generation, s.issue_ref, s.warnings, s.started_at, s.last_activity_at, s.ended_at,
  coalesce(t.input_tokens, 0) AS input_tokens, coalesce(t.output_tokens, 0) AS output_tokens,
  coalesce(t.cache_read_tokens, 0) AS cache_read_tokens, coalesce(t.cache_creation_tokens, 0) AS cache_creation_tokens,
  coalesce(t.reasoning_tokens, 0) AS reasoning_tokens, t.context_tokens, t.cost_usd
FROM sessions s
JOIN machines m ON m.id = s.machine_id
LEFT JOIN projects p ON p.id = s.project_id
LEFT JOIN totals t ON t.lane_id = s.lane_id`+where+`
ORDER BY coalesce(s.last_activity_at, s.state_at) DESC, s.lane_id LIMIT $`+strconv.Itoa(len(args)), args...)
}

// SessionUsageRows returns a lane's latest cumulative counters per generation, oldest generation first.
func (q *Queries) SessionUsageByGeneration(ctx context.Context, laneID string) ([]SessionUsage, error) {
	return queryAll[SessionUsage](ctx, q.db, `
SELECT `+sessionUsageCols+` FROM (
  SELECT su.*, row_number() OVER (PARTITION BY generation ORDER BY taken_at DESC) AS rn FROM session_usage su WHERE lane_id = $1
) x WHERE rn = 1 ORDER BY generation`, laneID)
}

// DayStart returns the start of the day of zone (the time_zone setting) that holds t, in epoch milliseconds, which
// is what "today" means in the console (metrics.md, "Live usage in the console"). A zone that does not load is UTC;
// a settled zone always loads, because the zone data is embedded (store.go).
func DayStart(t time.Time, zone string) int64 {
	loc := LoadZone(zone)
	local := t.In(loc)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc).UnixMilli()
}
