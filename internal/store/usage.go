package store

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Usage sources.
const (
	SourceTranscript = "transcript"
	SourceOTel       = "otel"
	SourceCcusage    = "ccusage"
	SourceRollup     = "rollup"

	SourceStatusline      = "statusline"
	SourceCodexTokenCount = "codex_token_count"
)

const (
	unknownModel            = "unknown"
	providerWindowMinGap    = time.Minute
	windowAgedAfter         = 15 * time.Minute
	minuteMs                = int64(60000)
	defaultUsageMinuteLimit = 1440
)

// SessionUsage is one cumulative counter snapshot of a session generation (a
// usage.session event).
type SessionUsage struct {
	SubscriptionID      *string  `db:"subscription_id"`
	LaneID              string   `db:"lane_id"`
	Generation          int      `db:"generation"`
	TakenAt             int64    `db:"taken_at"`
	Provider            string   `db:"provider"`
	MachineID           string   `db:"machine_id"`
	ProjectID           *string  `db:"project_id"`
	Model               *string  `db:"model"`
	InputTokens         int64    `db:"input_tokens"`
	OutputTokens        int64    `db:"output_tokens"`
	CacheReadTokens     int64    `db:"cache_read_tokens"`
	CacheCreationTokens int64    `db:"cache_creation_tokens"`
	ReasoningTokens     int64    `db:"reasoning_tokens"`
	ContextTokens       *int64   `db:"context_tokens"`
	CostUSD             *float64 `db:"cost_usd"`
	Source              string   `db:"source"`
	ContextUsedTokens   *int64   `db:"context_used_tokens"`
	ContextWindowTokens *int64   `db:"context_window_tokens"`
	ContextPct          *float64 `db:"context_pct"`
}

const sessionUsageCols = `lane_id, generation, taken_at, provider, machine_id, project_id, model, input_tokens,
  output_tokens, cache_read_tokens, cache_creation_tokens, reasoning_tokens, context_tokens, cost_usd, source,
  context_used_tokens, context_window_tokens, context_pct, subscription_id`

// RecordSessionUsage stores one usage.session snapshot. It is idempotent: a
// snapshot with the same lane, generation and time is not stored twice.
func (q *Queries) RecordSessionUsage(ctx context.Context, u SessionUsage) (bool, error) {
	tag, err := q.exec(ctx, `
INSERT INTO session_usage (`+sessionUsageCols+`)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)
ON CONFLICT (lane_id, generation, taken_at) DO NOTHING`,
		u.LaneID, u.Generation, u.TakenAt, u.Provider, u.MachineID, u.ProjectID, u.Model, u.InputTokens,
		u.OutputTokens, u.CacheReadTokens, u.CacheCreationTokens, u.ReasoningTokens, u.ContextTokens, u.CostUSD, u.Source,
		u.ContextUsedTokens, u.ContextWindowTokens, u.ContextPct, u.SubscriptionID)
	if err != nil {
		return false, fmt.Errorf("store: record session usage: %w", mapErr(err))
	}
	return tag.RowsAffected() == 1, nil
}

// LatestSessionUsage returns the newest snapshot of a lane's generation.
func (q *Queries) LatestSessionUsage(ctx context.Context, laneID string, generation int) (SessionUsage, error) {
	return queryOne[SessionUsage](ctx, q.db, `SELECT `+sessionUsageCols+` FROM session_usage
		WHERE lane_id = $1 AND generation = $2 ORDER BY taken_at DESC LIMIT 1`, laneID, generation)
}

// ContextUse is how full a session's context window is, as its newest snapshot says.
type ContextUse struct {
	LaneID       string   `db:"lane_id"`
	UsedTokens   *int64   `db:"context_used_tokens"`
	WindowTokens *int64   `db:"context_window_tokens"`
	Pct          *float64 `db:"context_pct"`
	TakenAt      int64    `db:"taken_at"`
}

// LatestContextUse returns the context use of each of the lanes from its newest snapshot of its newest
// generation, by lane ID. A lane with no snapshot, or one that reported none, is absent.
func (q *Queries) LatestContextUse(ctx context.Context, laneIDs []string) (map[string]ContextUse, error) {
	if len(laneIDs) == 0 {
		return map[string]ContextUse{}, nil
	}
	rows, err := queryAll[ContextUse](ctx, q.db, `
SELECT lane_id, context_used_tokens, context_window_tokens, context_pct, taken_at FROM (
  SELECT lane_id, context_used_tokens, context_window_tokens, context_pct, taken_at,
    row_number() OVER (PARTITION BY lane_id ORDER BY generation DESC, taken_at DESC) AS rn
  FROM session_usage WHERE lane_id = ANY($1::text[])
) x WHERE rn = 1`, laneIDs)
	if err != nil {
		return nil, fmt.Errorf("store: latest context use: %w", err)
	}
	out := make(map[string]ContextUse, len(rows))
	for _, r := range rows {
		if r.WindowTokens != nil && r.UsedTokens != nil && r.Pct != nil {
			out[r.LaneID] = r
		}
	}
	return out, nil
}

// ProviderWindow is one subscription window reading.
type ProviderWindow struct {
	SubscriptionID *string `db:"subscription_id"`
	Provider       string  `db:"provider"`
	WindowName     string  `db:"window_name"`
	ObservedAt     int64   `db:"observed_at"`
	MachineID      string  `db:"machine_id"`
	UsedPct        float64 `db:"used_pct"`
	ResetsAt       *int64  `db:"resets_at"`
	WindowMinutes  *int    `db:"window_minutes"`
	PlanType       *string `db:"plan_type"`
	Source         string  `db:"source"`
}

const providerWindowCols = "provider, window_name, observed_at, machine_id, used_pct, resets_at, window_minutes, plan_type, source, subscription_id"

// Window freshness states from metrics.md.
const (
	WindowFresh   = "fresh"
	WindowAged    = "aged"
	WindowExpired = "expired"
)

// Freshness computes the reading's freshness at now (epoch ms): expired when
// the reset time has passed, aged when older than 15 minutes, else fresh.
// Consumers must treat expired as unknown.
func (w ProviderWindow) Freshness(now int64) string {
	switch {
	case w.ResetsAt != nil && *w.ResetsAt <= now:
		return WindowExpired
	case now-w.ObservedAt > windowAgedAfter.Milliseconds():
		return WindowAged
	default:
		return WindowFresh
	}
}

// RecordProviderWindow stores a reading, keeping at most one row per minute for the same provider, window, machine
// and subscription. A reading within a minute of a stored row of that key replaces the row when it is newer than
// every such row, and is dropped otherwise (data-model.md, "Usage snapshots"): atcd holds a changed reading until
// a minute after its last report but stamps it with its observed time, so the newer reading must win. It reports
// whether the reading was stored, as a new row or in place of an older one.
func (q *Queries) RecordProviderWindow(ctx context.Context, w ProviderWindow) (bool, error) {
	if !windowNamePattern.MatchString(w.WindowName) {
		return false, invalid("window name %q does not match %s", w.WindowName, windowNamePattern)
	}
	args := []any{w.Provider, w.WindowName, w.ObservedAt, w.MachineID, w.UsedPct, w.ResetsAt, w.WindowMinutes, w.PlanType,
		w.Source, providerWindowMinGap.Milliseconds(), w.SubscriptionID}
	// The newest row of the key in the minute before the reading (only one: after a subscription merge a key can
	// hold two rows less than a minute apart, and moving both would collide), if no row of the key is as new or
	// newer within the minute, and no row of another subscription already holds the primary key the reading would take.
	tag, err := q.exec(ctx, `
UPDATE provider_windows SET observed_at = $3::bigint, used_pct = $5::numeric, resets_at = $6::bigint,
  window_minutes = $7::int, plan_type = $8::text, source = $9::text
WHERE provider = $1::text AND window_name = $2::text AND machine_id = $4::text
  AND subscription_id IS NOT DISTINCT FROM $11::text
  AND observed_at = (SELECT max(o.observed_at) FROM provider_windows o
    WHERE o.provider = $1::text AND o.window_name = $2::text AND o.machine_id = $4::text
      AND o.subscription_id IS NOT DISTINCT FROM $11::text
      AND o.observed_at > $3::bigint - $10::bigint AND o.observed_at < $3::bigint)
  AND NOT EXISTS (
    SELECT 1 FROM provider_windows n
    WHERE n.provider = $1::text AND n.window_name = $2::text AND n.machine_id = $4::text
      AND ((n.subscription_id IS NOT DISTINCT FROM $11::text AND n.observed_at >= $3::bigint AND n.observed_at < $3::bigint + $10::bigint)
        OR n.observed_at = $3::bigint))`, args...)
	if err != nil {
		return false, fmt.Errorf("store: record provider window: %w", mapErr(err))
	}
	if tag.RowsAffected() > 0 {
		return true, nil
	}
	tag, err = q.exec(ctx, `
INSERT INTO provider_windows (`+providerWindowCols+`)
SELECT $1::text, $2::text, $3::bigint, $4::text, $5::numeric, $6::bigint, $7::int, $8::text, $9::text, $11::text
WHERE NOT EXISTS (
  SELECT 1 FROM provider_windows
  WHERE provider = $1 AND window_name = $2 AND machine_id = $4
    AND observed_at > $3::bigint - $10::bigint AND observed_at < $3::bigint + $10::bigint AND subscription_id IS NOT DISTINCT FROM $11::text)
ON CONFLICT DO NOTHING`, args...)
	if err != nil {
		return false, fmt.Errorf("store: record provider window: %w", mapErr(err))
	}
	return tag.RowsAffected() == 1, nil
}

// LatestProviderWindows returns the newest reading per provider, window, machine,
// and historical subscription, for Usage views.
func (q *Queries) LatestProviderWindows(ctx context.Context) ([]ProviderWindow, error) {
	return queryAll[ProviderWindow](ctx, q.db, `
SELECT `+providerWindowCols+` FROM (
  SELECT pw.*, row_number() OVER (PARTITION BY provider, window_name, machine_id, subscription_id ORDER BY observed_at DESC) AS rn
  FROM provider_windows pw
) x WHERE rn = 1 ORDER BY provider, window_name, machine_id`)
}

// CurrentProviderWindows returns, for each machine, provider and window, the newest
// reading of the machine's effective current subscription, whichever machine reported
// it: a window is the account's, so a machine that reports none of its own still has
// its account's. MachineID is the machine the reading applies to. A machine with no
// effective subscription has only its own unattributed readings. Of readings observed
// at the same instant, the one of the lowest machine ID counts. Historical readings
// stay available through LatestProviderWindows.
//
// It never ranks the window history (data-model.md, provider_windows): one query lists
// the reading groups, the accounts machines are on and each machine on none, and one
// query per group seeks that group's window names and newest readings by index.
func (q *Queries) CurrentProviderWindows(ctx context.Context) ([]ProviderWindow, error) {
	groups, err := queryAll[windowGroup](ctx, q.db, `
WITH effective AS (
  SELECT machine_id, provider, coalesce(override_id, detected_id) AS subscription_id FROM machine_subscriptions
)
SELECT machine_id, provider, subscription_id FROM effective WHERE subscription_id IS NOT NULL
UNION ALL
SELECT m.id, p.provider, NULL FROM machines m CROSS JOIN (SELECT 'claude' AS provider UNION ALL SELECT 'codex') p
WHERE NOT EXISTS (SELECT 1 FROM effective e
  WHERE e.machine_id = m.id AND e.provider = p.provider AND e.subscription_id IS NOT NULL)`)
	if err != nil {
		return nil, fmt.Errorf("store: current provider windows: %w", mapErr(err))
	}
	// An account's readings apply to every machine on it; read them once.
	type key struct{ provider, subscription string }
	machinesOf := map[key][]string{}
	var order []windowGroup
	for _, g := range groups {
		if g.SubscriptionID == nil {
			order = append(order, g)
			continue
		}
		k := key{g.Provider, *g.SubscriptionID}
		if _, seen := machinesOf[k]; !seen {
			order = append(order, g)
		}
		machinesOf[k] = append(machinesOf[k], g.MachineID)
	}
	var out []ProviderWindow
	for _, g := range order {
		query, args := newestOfUnattributed, []any{g.Provider, g.MachineID}
		appliesTo := []string{g.MachineID}
		if g.SubscriptionID != nil {
			query, args = newestOfAccount, []any{g.Provider, *g.SubscriptionID}
			appliesTo = machinesOf[key{g.Provider, *g.SubscriptionID}]
		}
		newest, err := queryAll[ProviderWindow](ctx, q.db, query, args...)
		if err != nil {
			return nil, fmt.Errorf("store: current provider windows: %w", mapErr(err))
		}
		for _, w := range newest {
			for _, machine := range appliesTo {
				w.MachineID = machine
				out = append(out, w)
			}
		}
	}
	slices.SortFunc(out, func(a, b ProviderWindow) int {
		return cmp.Or(cmp.Compare(a.Provider, b.Provider), cmp.Compare(a.WindowName, b.WindowName),
			cmp.Compare(a.MachineID, b.MachineID))
	})
	return out, nil
}

// windowGroup is a group of readings CurrentProviderWindows takes the newest of: an account a machine is on, or the
// unattributed readings of a machine on no account of the provider.
type windowGroup struct {
	MachineID      string  `db:"machine_id"`
	Provider       string  `db:"provider"`
	SubscriptionID *string `db:"subscription_id"`
}

// newestOfAccount and newestOfUnattributed return the newest reading of each window of one group of readings: an
// account's ($1 provider, $2 subscription) whichever machine reported it, or a machine's unattributed ones ($1
// provider, $2 machine). They walk the group's window names one index seek at a time and read each newest reading
// by primary key, so neither ranks the history nor depends on a planner estimate of the walk: the account's readings
// use provider_windows_subscription, the unattributed ones provider_windows_unattributed.
var (
	newestOfAccount      = newestOfGroup("pw.subscription_id = $2 AND pw.provider = $1")
	newestOfUnattributed = newestOfGroup("pw.subscription_id IS NULL AND pw.machine_id = $2 AND pw.provider = $1")
)

func newestOfGroup(group string) string {
	cols := []string{"used_pct", "resets_at", "window_minutes", "plan_type", "source", "subscription_id"}
	for i, col := range cols {
		cols[i] = "(SELECT r." + col + " FROM provider_windows r WHERE r.provider = $1 AND r.window_name = n.window_name" +
			" AND r.observed_at = n.observed_at AND r.machine_id = n.machine_id) AS " + col
	}
	return `
WITH RECURSIVE names (window_name) AS (
  SELECT (SELECT pw.window_name FROM provider_windows pw WHERE ` + group + ` ORDER BY pw.window_name LIMIT 1)
  UNION ALL
  SELECT (SELECT pw.window_name FROM provider_windows pw WHERE ` + group + ` AND pw.window_name > names.window_name
    ORDER BY pw.window_name LIMIT 1)
  FROM names WHERE names.window_name IS NOT NULL
), latest (window_name, observed_at) AS (
  SELECT names.window_name, (SELECT max(pw.observed_at) FROM provider_windows pw
    WHERE ` + group + ` AND pw.window_name = names.window_name)
  FROM names WHERE names.window_name IS NOT NULL
), n (window_name, observed_at, machine_id) AS (
  SELECT latest.window_name, latest.observed_at, (SELECT min(pw.machine_id) FROM provider_windows pw
    WHERE ` + group + ` AND pw.window_name = latest.window_name AND pw.observed_at = latest.observed_at)
  FROM latest
)
SELECT $1 AS provider, n.window_name, n.observed_at, n.machine_id, ` + strings.Join(cols, ", ") + `
FROM n`
}

// ListProviderWindows returns the readings of one provider and window since a
// time, oldest first, for the window charts.
func (q *Queries) ListProviderWindows(ctx context.Context, provider, windowName string, since int64, limit int) ([]ProviderWindow, error) {
	return queryAll[ProviderWindow](ctx, q.db, `SELECT `+providerWindowCols+` FROM provider_windows
		WHERE provider = $1 AND window_name = $2 AND observed_at >= $3 ORDER BY observed_at, machine_id LIMIT $4`,
		provider, windowName, since, clampLimit(limit))
}

// ListSubscriptionWindows filters before limiting so other subscriptions cannot consume the result budget.
func (q *Queries) ListSubscriptionWindows(ctx context.Context, provider, window, subscription string, from, to int64, limit int) ([]ProviderWindow, error) {
	cond := ""
	args := []any{provider, window, from, to, limit}
	if subscription != "" {
		if subscription == "unattributed" {
			subscription = ""
		}
		cond = " AND coalesce(subscription_id,'')=$6"
		args = append(args, subscription)
	}
	return queryAll[ProviderWindow](ctx, q.db, `SELECT `+providerWindowCols+` FROM provider_windows WHERE provider=$1 AND window_name=$2 AND observed_at >= $3 AND observed_at <= $4`+cond+` ORDER BY observed_at,machine_id LIMIT $5`, args...)
}

// UsageMinute is one rollup row: a session's use of a model in one UTC minute.
type UsageMinute struct {
	SubscriptionBucket  string          `db:"subscription_bucket"`
	SubscriptionID      *string         `db:"subscription_id"`
	MachineID           string          `db:"machine_id"`
	Provider            string          `db:"provider"`
	ProviderSessionID   string          `db:"provider_session_id"` // empty when no session ID could label the point
	Model               string          `db:"model"`
	MinuteAt            int64           `db:"minute_at"` // start of the UTC minute, epoch ms
	LaneID              *string         `db:"lane_id"`
	Generation          *int            `db:"generation"`
	ProjectID           *string         `db:"project_id"`
	InputTokens         int64           `db:"input_tokens"`
	OutputTokens        int64           `db:"output_tokens"`
	CacheReadTokens     int64           `db:"cache_read_tokens"`
	CacheCreationTokens int64           `db:"cache_creation_tokens"`
	ReasoningTokens     int64           `db:"reasoning_tokens"`
	CostUSD             *float64        `db:"cost_usd"`
	ActiveMs            int64           `db:"active_ms"`
	RequestCount        int             `db:"request_count"`
	ErrorCount          int             `db:"error_count"`
	Detail              json.RawMessage `db:"detail"`
}

const usageMinuteCols = `machine_id, provider, provider_session_id, model, minute_at, lane_id, generation, project_id,
  input_tokens, output_tokens, cache_read_tokens, cache_creation_tokens, reasoning_tokens, cost_usd, active_ms,
  request_count, error_count, detail, subscription_id, subscription_bucket`

// AddUsageMinute adds a usage.minute event to its row: every counter is added
// to the existing row, cost only when either side is not null, and the numbers
// in detail are summed key by key (nested objects too). Idempotency is the
// caller's: the upload's sequence rule skips an event already processed.
func (q *Queries) AddUsageMinute(ctx context.Context, u UsageMinute) error {
	if u.MinuteAt%minuteMs != 0 {
		return invalid("minute_at %d is not the start of a UTC minute", u.MinuteAt)
	}
	if u.Model == "" {
		u.Model = unknownModel
	}
	if u.SubscriptionID != nil {
		u.SubscriptionBucket = *u.SubscriptionID
	}
	detail := jsonArg(u.Detail, "{}")
	delta := u
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		if err := q.lockUsageDay(ctx, u.MinuteAt); err != nil {
			return err
		}
		previous, err := queryAll[UsageMinute](ctx, q.db, "SELECT "+usageMinuteCols+" FROM usage_minute WHERE machine_id=$1 AND provider=$2 AND provider_session_id=$3 AND model=$4 AND minute_at=$5 AND subscription_bucket=$6", u.MachineID, u.Provider, u.ProviderSessionID, u.Model, u.MinuteAt, u.SubscriptionBucket)
		if err != nil {
			return err
		}
		// Postgres reports insert/update via xmax; SQLite reuses the previous-row lookup.
		returning, existed := "(xmax = 0)", false
		if q.dialect.name == "sqlite" {
			returning = "true"
			existed = len(previous) > 0
		}
		var inserted bool
		err = q.db.QueryRow(ctx, `
INSERT INTO usage_minute (`+usageMinuteCols+`)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)
ON CONFLICT (machine_id, provider, provider_session_id, model, minute_at, subscription_bucket) DO UPDATE SET
  lane_id = coalesce(usage_minute.lane_id, EXCLUDED.lane_id),
  generation = coalesce(usage_minute.generation, EXCLUDED.generation),
  project_id = coalesce(usage_minute.project_id, EXCLUDED.project_id),
  input_tokens = usage_minute.input_tokens + EXCLUDED.input_tokens,
  output_tokens = usage_minute.output_tokens + EXCLUDED.output_tokens,
  cache_read_tokens = usage_minute.cache_read_tokens + EXCLUDED.cache_read_tokens,
  cache_creation_tokens = usage_minute.cache_creation_tokens + EXCLUDED.cache_creation_tokens,
  reasoning_tokens = usage_minute.reasoning_tokens + EXCLUDED.reasoning_tokens,
  cost_usd = CASE WHEN usage_minute.cost_usd IS NULL AND EXCLUDED.cost_usd IS NULL THEN NULL
                  ELSE coalesce(usage_minute.cost_usd, 0) + coalesce(EXCLUDED.cost_usd, 0) END,
  active_ms = usage_minute.active_ms + EXCLUDED.active_ms,
  request_count = usage_minute.request_count + EXCLUDED.request_count,
  error_count = usage_minute.error_count + EXCLUDED.error_count
RETURNING `+returning+`,lane_id,generation,project_id,input_tokens,output_tokens,cache_read_tokens,cache_creation_tokens,reasoning_tokens,cost_usd,active_ms,request_count,error_count`,
			u.MachineID, u.Provider, u.ProviderSessionID, u.Model, u.MinuteAt, u.LaneID, u.Generation, u.ProjectID,
			u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheCreationTokens, u.ReasoningTokens, u.CostUSD,
			u.ActiveMs, u.RequestCount, u.ErrorCount, detail, u.SubscriptionID, u.SubscriptionBucket).Scan(&inserted, &u.LaneID, &u.Generation, &u.ProjectID, &u.InputTokens, &u.OutputTokens, &u.CacheReadTokens, &u.CacheCreationTokens, &u.ReasoningTokens, &u.CostUSD, &u.ActiveMs, &u.RequestCount, &u.ErrorCount)
		if err != nil {
			return fmt.Errorf("store: add usage minute: %w", mapErr(err))
		}
		inserted = inserted && !existed
		if len(previous) > 0 && labelsForSlot(previous[0]) == labelsForSlot(u) {
			delta.LaneID, delta.Generation, delta.ProjectID = u.LaneID, u.Generation, u.ProjectID
			u = delta
		} else if len(previous) > 0 {
			old := previous[0]
			old.InputTokens = -old.InputTokens
			old.OutputTokens = -old.OutputTokens
			old.CacheReadTokens = -old.CacheReadTokens
			old.CacheCreationTokens = -old.CacheCreationTokens
			old.ReasoningTokens = -old.ReasoningTokens
			old.ActiveMs = -old.ActiveMs
			old.RequestCount = -old.RequestCount
			old.ErrorCount = -old.ErrorCount
			if old.CostUSD != nil {
				old.CostUSD = new(-*old.CostUSD)
			}
			if err := q.addUsageSlot(ctx, old); err != nil {
				return err
			}
			if err := q.removeEmptyUsageSlot(ctx, old); err != nil {
				return err
			}
		}
		if err := q.addUsageSlot(ctx, u); err != nil {
			return err
		}
		if inserted || string(detail) == "{}" {
			return nil
		}
		return q.mergeMinuteDetail(ctx, u, detail)
	})
}

// seedUsageBatch is how many rows SeedUsageMinutes writes in one statement. Measured under the race detector on
// SQLite, 20 rows a statement is fastest: fewer pay more statements, more pay a rewrite and a parse that grow faster
// than the statement.
const seedUsageBatch = 20

// SeedUsageMinutes writes new usage_minute rows many to a statement. Only the demo calls it, to write its invented
// usage history (demo.md, "History"), which would take minutes as one AddUsageMinute each under the race detector.
// Unlike AddUsageMinute it adds to no row: a row that is already there, or two rows with the same key, fail the call.
func (q *Queries) SeedUsageMinutes(ctx context.Context, rows []UsageMinute) error {
	for _, u := range rows {
		if u.MinuteAt%minuteMs != 0 {
			return invalid("minute_at %d is not the start of a UTC minute", u.MinuteAt)
		}
	}
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		for len(rows) > 0 {
			batch := rows[:min(len(rows), seedUsageBatch)]
			rows = rows[len(batch):]
			var sql strings.Builder
			sql.WriteString("INSERT INTO usage_minute (" + usageMinuteCols + ") VALUES ")
			args := make([]any, 0, 20*len(batch))
			for i, u := range batch {
				if u.SubscriptionID != nil {
					u.SubscriptionBucket = *u.SubscriptionID
				}
				if u.Model == "" {
					u.Model = unknownModel
				}
				if i > 0 {
					sql.WriteString(", ")
				}
				sql.WriteString("(")
				for c := range 20 {
					if c > 0 {
						sql.WriteString(", ")
					}
					fmt.Fprintf(&sql, "$%d", len(args)+c+1)
				}
				sql.WriteString(")")
				args = append(args, u.MachineID, u.Provider, u.ProviderSessionID, u.Model, u.MinuteAt, u.LaneID, u.Generation,
					u.ProjectID, u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheCreationTokens, u.ReasoningTokens,
					u.CostUSD, u.ActiveMs, u.RequestCount, u.ErrorCount, jsonArg(u.Detail, "{}"), u.SubscriptionID, u.SubscriptionBucket)
			}
			if _, err := q.db.Exec(ctx, sql.String(), args...); err != nil {
				return fmt.Errorf("store: seed usage minutes: %w", mapErr(err))
			}
			if err := q.seedUsageSlots(ctx, batch); err != nil {
				return err
			}
		}
		return nil
	})
}

// mergeMinuteDetail sums the new detail into the stored row's. The row is
// locked by this transaction's upsert, so the read-merge-write cannot race.
func (q *Queries) mergeMinuteDetail(ctx context.Context, u UsageMinute, detail []byte) error {
	var stored []byte
	if err := q.db.QueryRow(ctx, `
SELECT detail FROM usage_minute
WHERE machine_id = $1 AND provider = $2 AND provider_session_id = $3 AND model = $4 AND minute_at = $5 AND subscription_bucket=$6`,
		u.MachineID, u.Provider, u.ProviderSessionID, u.Model, u.MinuteAt, u.SubscriptionBucket).Scan(&stored); err != nil {
		return fmt.Errorf("store: read minute detail: %w", mapErr(err))
	}
	merged, err := MergeCounters(stored, detail)
	if err != nil {
		return err
	}
	if _, err := q.exec(ctx, `
UPDATE usage_minute SET detail = $6
WHERE machine_id = $1 AND provider = $2 AND provider_session_id = $3 AND model = $4 AND minute_at = $5 AND subscription_bucket=$7`,
		u.MachineID, u.Provider, u.ProviderSessionID, u.Model, u.MinuteAt, []byte(merged), u.SubscriptionBucket); err != nil {
		return fmt.Errorf("store: write minute detail: %w", mapErr(err))
	}
	return nil
}

// MergeCounters adds two JSON objects of counters: numbers under the same key
// are summed, nested objects merge the same way, and any other value from b
// replaces a's.
func MergeCounters(a, b []byte) (json.RawMessage, error) {
	var ma, mb map[string]any
	if len(a) > 0 {
		if err := json.Unmarshal(a, &ma); err != nil {
			return nil, fmt.Errorf("store: detail is not a JSON object: %w", err)
		}
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &mb); err != nil {
			return nil, fmt.Errorf("store: detail is not a JSON object: %w", err)
		}
	}
	out, err := json.Marshal(mergeMaps(ma, mb))
	if err != nil {
		return nil, fmt.Errorf("store: marshal detail: %w", err)
	}
	return out, nil
}

func mergeMaps(a, b map[string]any) map[string]any {
	if a == nil {
		a = map[string]any{}
	}
	for k, bv := range b {
		av, ok := a[k]
		if !ok {
			a[k] = bv
			continue
		}
		switch bvt := bv.(type) {
		case float64:
			if avt, isNum := av.(float64); isNum {
				a[k] = avt + bvt
				continue
			}
		case map[string]any:
			if avt, isMap := av.(map[string]any); isMap {
				a[k] = mergeMaps(avt, bvt)
				continue
			}
		}
		a[k] = bv
	}
	return a
}

// UsageMinuteFilter selects rollup rows. Zero fields do not filter; To is
// exclusive.
type UsageMinuteFilter struct {
	MachineID string
	Provider  string
	LaneID    string
	ProjectID string
	From, To  int64
	Limit     int // defaults to one day of minutes
}

// ListUsageMinutes returns rollup rows, oldest first.
func (q *Queries) ListUsageMinutes(ctx context.Context, f UsageMinuteFilter) ([]UsageMinute, error) {
	var conds []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	if f.MachineID != "" {
		add("machine_id = ?", f.MachineID)
	}
	if f.Provider != "" {
		add("provider = ?", f.Provider)
	}
	if f.LaneID != "" {
		add("lane_id = ?", f.LaneID)
	}
	if f.ProjectID != "" {
		add("project_id = ?", f.ProjectID)
	}
	if f.From > 0 {
		add("minute_at >= ?", f.From)
	}
	if f.To > 0 {
		add("minute_at < ?", f.To)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	limit := f.Limit
	if limit <= 0 {
		limit = defaultUsageMinuteLimit
	}
	args = append(args, limit)
	return queryAll[UsageMinute](ctx, q.db,
		"SELECT "+usageMinuteCols+" FROM usage_minute"+where+
			" ORDER BY minute_at, machine_id, provider, provider_session_id, model LIMIT $"+strconv.Itoa(len(args)), args...)
}

// UsageDaily is one day of use by machine, provider and model.
type UsageDaily struct {
	TimeZone            string   `db:"-" json:"time_zone"`
	FromMs              int64    `db:"-" json:"from_ms"`
	ToMs                int64    `db:"-" json:"to_ms"`
	Legacy              bool     `db:"-" json:"legacy"`
	MachineID           string   `db:"machine_id"`
	Provider            string   `db:"provider"`
	Day                 string   `db:"day"` // YYYY-MM-DD
	Model               string   `db:"model"`
	Source              string   `db:"source"` // ccusage or rollup
	InputTokens         int64    `db:"input_tokens"`
	OutputTokens        int64    `db:"output_tokens"`
	CacheReadTokens     int64    `db:"cache_read_tokens"`
	CacheCreationTokens int64    `db:"cache_creation_tokens"`
	CostEstimateUSD     *float64 `db:"cost_estimate_usd"`
	CcusageVersion      *string  `db:"ccusage_version"`
	UpdatedAt           int64    `db:"updated_at"`
}

const usageDailyCols = `machine_id, provider, to_char(day, 'YYYY-MM-DD') AS day, model, source, input_tokens,
  output_tokens, cache_read_tokens, cache_creation_tokens, cost_estimate_usd, ccusage_version, updated_at`

// UpsertUsageDaily writes a ccusage backfill row, replacing the row with the
// same key, so a rerun is safe. The version is required for source ccusage and
// forbidden for rollup (a CHECK constraint says so).
func (q *Queries) UpsertUsageDaily(ctx context.Context, u UsageDaily) error {
	if u.Source != SourceCcusage && u.Source != SourceRollup {
		return invalid("usage_daily source must be ccusage or rollup")
	}
	if (u.Source == SourceCcusage) != (u.CcusageVersion != nil) {
		return invalid("usage_daily needs a ccusage version exactly when its source is ccusage")
	}
	_, err := q.exec(ctx, `
INSERT INTO usage_daily (machine_id, provider, day, model, source, input_tokens, output_tokens, cache_read_tokens,
  cache_creation_tokens, cost_estimate_usd, ccusage_version, updated_at)
VALUES ($1, $2, $3::date, $4, $5, $6, $7, $8, $9, $10, $11, $12)
ON CONFLICT (machine_id, provider, day, model, source) DO UPDATE SET
  input_tokens = EXCLUDED.input_tokens, output_tokens = EXCLUDED.output_tokens,
  cache_read_tokens = EXCLUDED.cache_read_tokens, cache_creation_tokens = EXCLUDED.cache_creation_tokens,
  cost_estimate_usd = EXCLUDED.cost_estimate_usd, ccusage_version = EXCLUDED.ccusage_version,
  updated_at = EXCLUDED.updated_at`,
		u.MachineID, u.Provider, u.Day, u.Model, u.Source, u.InputTokens, u.OutputTokens, u.CacheReadTokens,
		u.CacheCreationTokens, u.CostEstimateUSD, u.CcusageVersion, q.nowMs())
	if err != nil {
		return fmt.Errorf("store: upsert usage daily: %w", mapErr(err))
	}
	return nil
}

// UsageDailyFilter selects daily rows. Zero fields do not filter; the days are
// inclusive YYYY-MM-DD strings.
type UsageDailyFilter struct {
	MachineID string
	Provider  string
	Source    string
	FromDay   string
	ToDay     string
}

// ListUsageDaily returns daily rows by day, machine, provider, model and source.
func (q *Queries) ListUsageDaily(ctx context.Context, f UsageDailyFilter) ([]UsageDaily, error) {
	var conds []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	if f.MachineID != "" {
		add("machine_id = ?", f.MachineID)
	}
	if f.Provider != "" {
		add("provider = ?", f.Provider)
	}
	if f.Source != "" {
		add("source = ?", f.Source)
	}
	if f.FromDay != "" {
		add("day >= ?::date", f.FromDay)
	}
	if f.ToDay != "" {
		add("day <= ?::date", f.ToDay)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	raw, err := queryAll[UsageDaily](ctx, q.db,
		"SELECT "+usageDailyCols+" FROM usage_daily"+where+" ORDER BY usage_daily.day, machine_id, provider, model, source", args...)
	if err != nil {
		return nil, err
	}
	legacy, err := q.legacyDays(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]UsageDaily, 0, len(raw))
	for _, r := range raw {
		if r.Source == SourceRollup {
			d, ok := legacy[r.Day]
			if !ok {
				continue
			}
			r.TimeZone, r.FromMs, r.ToMs, r.Legacy = d.TimeZone, d.FromMs, d.ToMs, true
		}
		out = append(out, r)
	}
	if f.Source == "" || f.Source == SourceRollup {
		rows, err := q.slotUsageDays(ctx, f)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	sortUsageDays(out)
	return out, nil
}

// UsageSessionTotal is the ccusage backfill's total for one provider session.
type UsageSessionTotal struct {
	MachineID           string   `db:"machine_id"`
	Provider            string   `db:"provider"`
	ProviderSessionID   string   `db:"provider_session_id"`
	FirstAt             *int64   `db:"first_at"`
	LastAt              *int64   `db:"last_at"`
	Models              []string `db:"models"`
	InputTokens         int64    `db:"input_tokens"`
	OutputTokens        int64    `db:"output_tokens"`
	CacheReadTokens     int64    `db:"cache_read_tokens"`
	CacheCreationTokens int64    `db:"cache_creation_tokens"`
	CostEstimateUSD     *float64 `db:"cost_estimate_usd"`
	CcusageVersion      string   `db:"ccusage_version"`
	UpdatedAt           int64    `db:"updated_at"`
}

const usageSessionCols = `machine_id, provider, provider_session_id, first_at, last_at, models, input_tokens,
  output_tokens, cache_read_tokens, cache_creation_tokens, cost_estimate_usd, ccusage_version, updated_at`

// UpsertUsageSession writes a ccusage per-session total, replacing the row with
// the same key, so a rerun is safe.
func (q *Queries) UpsertUsageSession(ctx context.Context, u UsageSessionTotal) error {
	if u.CcusageVersion == "" {
		return invalid("usage_session needs a ccusage version")
	}
	_, err := q.exec(ctx, `
INSERT INTO usage_session (`+usageSessionCols+`)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
ON CONFLICT (machine_id, provider, provider_session_id) DO UPDATE SET
  first_at = EXCLUDED.first_at, last_at = EXCLUDED.last_at, models = EXCLUDED.models,
  input_tokens = EXCLUDED.input_tokens, output_tokens = EXCLUDED.output_tokens,
  cache_read_tokens = EXCLUDED.cache_read_tokens, cache_creation_tokens = EXCLUDED.cache_creation_tokens,
  cost_estimate_usd = EXCLUDED.cost_estimate_usd, ccusage_version = EXCLUDED.ccusage_version,
  updated_at = EXCLUDED.updated_at`,
		u.MachineID, u.Provider, u.ProviderSessionID, u.FirstAt, u.LastAt, nonNil(u.Models), u.InputTokens,
		u.OutputTokens, u.CacheReadTokens, u.CacheCreationTokens, u.CostEstimateUSD, u.CcusageVersion, q.nowMs())
	if err != nil {
		return fmt.Errorf("store: upsert usage session: %w", mapErr(err))
	}
	return nil
}

// GetUsageSession returns one ccusage per-session total.
func (q *Queries) GetUsageSession(ctx context.Context, machineID, provider, providerSessionID string) (UsageSessionTotal, error) {
	return queryOne[UsageSessionTotal](ctx, q.db, `SELECT `+usageSessionCols+` FROM usage_session
		WHERE machine_id = $1 AND provider = $2 AND provider_session_id = $3`, machineID, provider, providerSessionID)
}

// RollupUsageDaily maintains retained UTC slots. The historical name remains for callers.
func (q *Queries) RollupUsageDaily(ctx context.Context) (int64, error) {
	n, _, err := q.rollupUsageDaily(ctx)
	return n, err
}

func (q *Queries) rollupUsageDaily(ctx context.Context) (rows int64, zone string, err error) {
	zone, err = q.storedTimeZone(ctx)
	if err != nil {
		return
	}
	cutoff, err := usageMinuteCutoff(q.now(), zone)
	if err != nil {
		return
	}
	info, err := q.UsageSlotMigration(ctx)
	if err != nil || info == nil {
		return
	}
	var rolled int64
	if err = q.db.QueryRow(ctx, "SELECT rolled_at FROM usage_slot_cutover WHERE id=1").Scan(&rolled); err != nil {
		return
	}
	previous, _ := usageMinuteCutoff(time.UnixMilli(rolled), zone)
	// Never repair the partial migration day or an already expired day.
	firstCompleteDay := usageUTCDay(info.CutoverAt)
	if firstCompleteDay < info.CutoverAt {
		firstCompleteDay += 86400000
	}
	previous = max(previous, firstCompleteDay)
	for day := previous; day < cutoff; day += 86400000 {
		run := func(ctx context.Context, tq *Queries) error {
			if e := tq.lockUsageDay(ctx, day); e != nil {
				return e
			}
			n, e := tq.rebuildUsageSlots(ctx, day, day+86400000)
			rows += n
			return e
		}
		if q.inScope {
			err = run(ctx, q)
		} else {
			err = q.begin.run(ctx, func(ctx context.Context, c conn) error { return run(ctx, q.txQueries(c, nil, 0)) })
		}
		if err != nil {
			return
		}
	}
	_, err = q.exec(ctx, "UPDATE usage_slot_cutover SET rolled_at=$1 WHERE id=1", q.nowMs())
	return
}
