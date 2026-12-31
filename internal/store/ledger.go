package store

import "context"

// The reads of the spend-per-task ledger (proposal 0011, slice E0; metrics.md, "Spend per task"). They only read
// rows the console already keeps: sessions with their issue and launch, the cumulative counters of session_usage, the
// messages admitted to coordinators, the subscription window readings and the UTC usage slots. The usage module
// builds the ledger from them.

// LedgerFilter is the range of a ledger read, [From, To) in epoch milliseconds, and optionally one project.
type LedgerFilter struct {
	From, To  int64
	ProjectID string
}

// LedgerSession is a session on a work item, or one that served one (a reviewer's for_lane), with its counters summed
// over its generations for one subscription. A session whose usage spans several subscriptions comes once per
// subscription; one with no usage comes once, with no subscription and zero counters. RoleReviews is whether its role
// is the project's role marked reviews, and Branch its launch's worktree branch: the ledger reads both to tell a review
// from an attempt.
type LedgerSession struct {
	LaneID              string   `db:"lane_id"`
	Handle              string   `db:"handle"`
	ProjectID           string   `db:"project_id"`
	Project             string   `db:"project"`
	Provider            string   `db:"provider"`
	Kind                string   `db:"kind"`
	Role                string   `db:"role"`
	State               string   `db:"state"`
	Model               *string  `db:"model"`
	Effort              *string  `db:"effort"`
	Tier                string   `db:"tier"`
	EscalatedFromLaneID *string  `db:"escalated_from_lane_id"`
	IssueRef            *string  `db:"issue_ref"`
	ForLane             *string  `db:"for_lane"`
	RoleReviews         bool     `db:"role_reviews"`
	Branch              *string  `db:"branch"`
	WorkState           *string  `db:"work_state"`
	WorkAt              *int64   `db:"work_at"`
	StartedAt           *int64   `db:"started_at"`
	CreatedAt           int64    `db:"created_at"`
	EndedAt             *int64   `db:"ended_at"`
	SubscriptionID      *string  `db:"subscription_id"`
	InputTokens         int64    `db:"input_tokens"`
	OutputTokens        int64    `db:"output_tokens"`
	CacheReadTokens     int64    `db:"cache_read_tokens"`
	CacheCreationTokens int64    `db:"cache_creation_tokens"`
	CostUSD             *float64 `db:"cost_usd"`
}

// ledgerScope narrows sessions to those of a project that overlap the range: started before its end and not ended
// before its start. $1 and $2 are the range; $3, when present, the project.
func ledgerScope(f LedgerFilter, alias string) (string, []any) {
	cond := "coalesce(" + alias + ".started_at, " + alias + ".created_at) < $2 AND (" + alias + ".ended_at IS NULL OR " +
		alias + ".ended_at >= $1) AND " + alias + ".project_id IS NOT NULL"
	args := []any{f.From, f.To}
	if f.ProjectID != "" {
		cond += " AND " + alias + ".project_id = $3"
		args = append(args, f.ProjectID)
	}
	return cond, args
}

// LedgerSessions returns the sessions of the range that worked on an item (an issue_ref, and not a coordinator) or
// served another session (a for_lane in their launch), with their latest counters per generation summed per
// subscription. Read on sessions_project_state or a scan of the sessions of the range, then session_usage by its key.
func (q *Queries) LedgerSessions(ctx context.Context, f LedgerFilter) ([]LedgerSession, error) {
	scope, args := ledgerScope(f, "s")
	return queryAll[LedgerSession](ctx, q.db, `
WITH cand AS (
  SELECT s.lane_id FROM sessions s
  WHERE `+scope+` AND s.role <> 'coordinator'
    AND (coalesce(s.issue_ref, '') <> '' OR coalesce(s.launch_spec ->> 'for_lane', '') <> '')),
`+q.latestSnapshots("latest", "WHERE lane_id IN (SELECT lane_id FROM cand)", false)+`,
totals AS (
  SELECT lane_id, subscription_id, sum(input_tokens)::bigint AS input_tokens, sum(output_tokens)::bigint AS output_tokens,
    sum(cache_read_tokens)::bigint AS cache_read_tokens, sum(cache_creation_tokens)::bigint AS cache_creation_tokens,
    sum(cost_usd)::float8 AS cost_usd
  FROM latest GROUP BY lane_id, subscription_id)
SELECT s.lane_id, s.handle, s.project_id, coalesce(p.slug, '') AS project, s.provider, s.kind, s.role, s.state, s.model,
  s.effort, s.tier, s.escalated_from_lane_id, s.issue_ref, nullif(s.launch_spec ->> 'for_lane', '') AS for_lane,
  EXISTS (SELECT 1 FROM project_roles r WHERE r.project_id = s.project_id AND r.slug = s.role AND r.reviews) AS role_reviews,
  nullif(s.launch_spec -> 'worktree' ->> 'branch', '') AS branch, s.work_state, s.work_at,
  s.started_at, s.created_at, s.ended_at, t.subscription_id,
  coalesce(t.input_tokens, 0) AS input_tokens, coalesce(t.output_tokens, 0) AS output_tokens,
  coalesce(t.cache_read_tokens, 0) AS cache_read_tokens, coalesce(t.cache_creation_tokens, 0) AS cache_creation_tokens,
  t.cost_usd
FROM sessions s
JOIN cand c ON c.lane_id = s.lane_id
LEFT JOIN projects p ON p.id = s.project_id
LEFT JOIN totals t ON t.lane_id = s.lane_id
ORDER BY s.created_at, s.lane_id`, args...)
}

// CoordinatorSpend is what one coordinator lane used inside a range: for each generation, its newest counters before
// the range's end less its newest counters before the range's start.
type CoordinatorSpend struct {
	LaneID              string   `db:"lane_id"`
	Handle              string   `db:"handle"`
	ProjectID           string   `db:"project_id"`
	Project             string   `db:"project"`
	Provider            string   `db:"provider"`
	Model               *string  `db:"model"`
	Effort              *string  `db:"effort"`
	State               string   `db:"state"`
	InputTokens         int64    `db:"input_tokens"`
	OutputTokens        int64    `db:"output_tokens"`
	CacheReadTokens     int64    `db:"cache_read_tokens"`
	CacheCreationTokens int64    `db:"cache_creation_tokens"`
	CostUSD             *float64 `db:"cost_usd"`
}

// CoordinatorSpendInRange returns each coordinator lane of a project that overlaps the range with what it used in it.
// Counters are cumulative per generation, so a coordinator that ran for days counts only the range's part. A
// generation with no counters before the range counts from zero when it started inside the range; one that started
// before it (or whose start is unknown), whose counters from before the range retention already deleted, counts from
// its oldest counters inside the range, a slight undercount rather than its whole cumulative counter.
func (q *Queries) CoordinatorSpendInRange(ctx context.Context, f LedgerFilter) ([]CoordinatorSpend, error) {
	scope, args := ledgerScope(f, "s")
	return queryAll[CoordinatorSpend](ctx, q.db, `
WITH cl AS (SELECT s.lane_id FROM sessions s WHERE `+scope+` AND s.role = 'coordinator'),
`+q.latestSnapshots("upto", "WHERE lane_id IN (SELECT lane_id FROM cl) AND taken_at < $2", false)+`,
`+q.latestSnapshots("before", "WHERE lane_id IN (SELECT lane_id FROM cl) AND taken_at < $1", false)+`,
`+q.oldestSnapshots("earliest", "WHERE lane_id IN (SELECT lane_id FROM cl) AND taken_at >= $1 AND taken_at < $2")+`,
base AS (
  SELECT lane_id, generation, input_tokens, output_tokens, cache_read_tokens, cache_creation_tokens, cost_usd FROM before
  UNION ALL
  SELECT f.lane_id, f.generation, f.input_tokens, f.output_tokens, f.cache_read_tokens, f.cache_creation_tokens, f.cost_usd
  FROM earliest f
  LEFT JOIN session_generations g ON g.lane_id = f.lane_id AND g.generation = f.generation
  WHERE (g.started_at IS NULL OR g.started_at < $1)
    AND NOT EXISTS (SELECT 1 FROM before b WHERE b.lane_id = f.lane_id AND b.generation = f.generation)),
delta AS (
  SELECT u.lane_id,
    sum(u.input_tokens - coalesce(b.input_tokens, 0))::bigint AS input_tokens,
    sum(u.output_tokens - coalesce(b.output_tokens, 0))::bigint AS output_tokens,
    sum(u.cache_read_tokens - coalesce(b.cache_read_tokens, 0))::bigint AS cache_read_tokens,
    sum(u.cache_creation_tokens - coalesce(b.cache_creation_tokens, 0))::bigint AS cache_creation_tokens,
    sum(u.cost_usd - coalesce(b.cost_usd, 0))::float8 AS cost_usd
  FROM upto u LEFT JOIN base b ON b.lane_id = u.lane_id AND b.generation = u.generation
  GROUP BY u.lane_id)
SELECT s.lane_id, s.handle, s.project_id, coalesce(p.slug, '') AS project, s.provider, s.model, s.effort, s.state,
  coalesce(d.input_tokens, 0) AS input_tokens, coalesce(d.output_tokens, 0) AS output_tokens,
  coalesce(d.cache_read_tokens, 0) AS cache_read_tokens, coalesce(d.cache_creation_tokens, 0) AS cache_creation_tokens,
  d.cost_usd
FROM sessions s
JOIN cl ON cl.lane_id = s.lane_id
LEFT JOIN projects p ON p.id = s.project_id
LEFT JOIN delta d ON d.lane_id = s.lane_id
ORDER BY s.created_at, s.lane_id`, args...)
}

// oldestSnapshots is latestSnapshots' counterpart: a CTE of the oldest session_usage row of each lane and generation
// that where selects.
func (q *Queries) oldestSnapshots(name, where string) string {
	if q.dialect.name != "sqlite" {
		return name + ` AS (
  SELECT DISTINCT ON (lane_id, generation) * FROM session_usage ` + where + ` ORDER BY lane_id, generation, taken_at)`
	}
	return name + ` AS (
  SELECT * FROM (
    SELECT su.*, row_number() OVER (PARTITION BY lane_id, generation ORDER BY taken_at) AS rn
    FROM session_usage su ` + where + `
  ) x WHERE rn = 1)`
}

// CoordinatorWake is a count of messages admitted to one coordinator lane in a range, from one sender, of one kind
// and with or without the marks that class a notice of the console.
type CoordinatorWake struct {
	LaneID       string  `db:"lane_id"`
	Handle       string  `db:"handle"`
	Project      string  `db:"project"`
	FromKind     string  `db:"from_kind"`
	FromID       string  `db:"from_id"`
	SenderHandle *string `db:"sender_handle"`
	SenderRole   *string `db:"sender_role"`
	Kind         string  `db:"kind"`
	NoticeKind   string  `db:"notice_kind"`
	Request      bool    `db:"request"`
	Count        int64   `db:"n"`
}

// CoordinatorWakes counts the messages of the range (by created_at) that reached a coordinator of the project:
// admitted, or replied, which a message passes admission to reach. One admission is one turn of the coordinator.
// Read on messages_to_lane for each coordinator lane.
func (q *Queries) CoordinatorWakes(ctx context.Context, f LedgerFilter) ([]CoordinatorWake, error) {
	scope, args := ledgerScope(f, "c")
	return queryAll[CoordinatorWake](ctx, q.db, `
SELECT c.lane_id, c.handle, coalesce(p.slug, '') AS project, m.from_kind, m.from_id, fs.handle AS sender_handle,
  fs.role AS sender_role, m.kind, m.notice_kind, (m.request_id IS NOT NULL) AS request, count(*) AS n
FROM sessions c
JOIN messages m ON m.to_lane_id = c.lane_id AND m.created_at >= $1 AND m.created_at < $2
  AND m.state IN ('admitted', 'replied')
LEFT JOIN projects p ON p.id = c.project_id
LEFT JOIN sessions fs ON m.from_kind = 'session' AND fs.lane_id = m.from_id
WHERE `+scope+` AND c.role = 'coordinator'
GROUP BY c.lane_id, c.handle, p.slug, m.from_kind, m.from_id, fs.handle, fs.role, m.kind, m.notice_kind,
  (m.request_id IS NOT NULL)
ORDER BY c.lane_id, n DESC, m.from_id`, args...)
}

// WindowPeriod is one reset period of one subscription's window inside a range: the readings of one resets_at, their
// first and last time, and the lowest and highest used percentage.
type WindowPeriod struct {
	SubscriptionID string  `db:"subscription_id"`
	Provider       string  `db:"provider"`
	WindowName     string  `db:"window_name"`
	ResetsAt       *int64  `db:"resets_at"`
	Readings       int64   `db:"readings"`
	FirstAt        int64   `db:"first_at"`
	LastAt         int64   `db:"last_at"`
	MinUsedPct     float64 `db:"min_used"`
	MaxUsedPct     float64 `db:"max_used"`
}

// WindowPeriods returns the attributed readings of one provider's window in the range, grouped by subscription and
// reset time (to the minute, so a second's jitter in resets_at does not split a period), on provider_windows_latest.
func (q *Queries) WindowPeriods(ctx context.Context, provider, window string, from, to int64) ([]WindowPeriod, error) {
	return queryAll[WindowPeriod](ctx, q.db, `
SELECT subscription_id, provider, window_name, min(resets_at) AS resets_at, count(*) AS readings,
  min(observed_at) AS first_at, max(observed_at) AS last_at,
  min(used_pct)::float8 AS min_used, max(used_pct)::float8 AS max_used
FROM provider_windows
WHERE provider = $1 AND window_name = $2 AND observed_at >= $3 AND observed_at < $4 AND subscription_id IS NOT NULL
GROUP BY subscription_id, provider, window_name, resets_at / 60000
ORDER BY subscription_id, first_at`, provider, window, from, to)
}

// SlotSpend is a subscription's API-equivalent estimate in one UTC 15-minute slot.
type SlotSpend struct {
	SubscriptionID string   `db:"subscription_id"`
	SlotAt         int64    `db:"slot_at"`
	CostUSD        *float64 `db:"cost_usd"`
}

// SubscriptionSlotSpend returns the estimate of each attributed subscription per slot of the range, on
// usage_slot_time.
func (q *Queries) SubscriptionSlotSpend(ctx context.Context, from, to int64) ([]SlotSpend, error) {
	return queryAll[SlotSpend](ctx, q.db, `
SELECT subscription_id, slot_at, sum(cost_usd)::float8 AS cost_usd FROM usage_slot
WHERE slot_at >= $1 AND slot_at < $2 AND subscription_id IS NOT NULL
GROUP BY subscription_id, slot_at ORDER BY subscription_id, slot_at`, from/slotMillis*slotMillis, to)
}

// slotMillis is the width of a UTC usage slot.
const slotMillis = int64(900000)
