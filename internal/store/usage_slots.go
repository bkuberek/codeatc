package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// StepSlot is the retained usage resolution, independent of the display zone.
const StepSlot = 15 * StepMinute

// UsageSlotMigration reports retained history that cannot be regrouped into UTC slots.
type UsageSlotMigration struct {
	TimeZone   string `db:"time_zone" json:"time_zone"`
	CutoverAt  int64  `db:"cutover_at" json:"cutover_at"`
	LegacyDays int64  `db:"legacy_days" json:"legacy_days"`
}

func (q *Queries) UsageSlotMigration(ctx context.Context) (*UsageSlotMigration, error) {
	rows, err := queryAll[UsageSlotMigration](ctx, q.db, `SELECT time_zone,cutover_at,legacy_days FROM usage_slot_cutover WHERE id=1`)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

const slotKey = `machine_id,provider,provider_session_id,model,subscription_bucket,lane_id,generation,project_id,slot_at`
const slotCounters = `input_tokens,output_tokens,cache_read_tokens,cache_creation_tokens,reasoning_tokens,cost_usd,active_ms,request_count,error_count`
const slotColumns = slotKey + `,subscription_id,from_ms,to_ms,` + slotCounters + `,updated_at`

// This statement is part of migration 0043. Keep it independent of the runtime
// slot projection: later schema changes must not break upgrades through 0043.
const migration0043Slots = `INSERT INTO usage_slot (
 machine_id,provider,provider_session_id,model,subscription_bucket,lane_id,generation,project_id,slot_at,
 subscription_id,from_ms,to_ms,input_tokens,output_tokens,cache_read_tokens,cache_creation_tokens,
 reasoning_tokens,cost_usd,active_ms,request_count,error_count,updated_at)
SELECT machine_id,provider,provider_session_id,model,subscription_bucket,coalesce(lane_id,''),coalesce(generation,0),coalesce(project_id,''),
 (minute_at - ((minute_at % 900000 + 900000) % 900000)),min(subscription_id),
 greatest((minute_at - ((minute_at % 900000 + 900000) % 900000)),$1::bigint),
 (minute_at - ((minute_at % 900000 + 900000) % 900000)) + 900000,
 sum(input_tokens),sum(output_tokens),sum(cache_read_tokens),sum(cache_creation_tokens),sum(reasoning_tokens),sum(cost_usd),
 sum(active_ms),sum(request_count),sum(error_count),$2::bigint
FROM usage_minute WHERE minute_at >= $1 GROUP BY 1,2,3,4,5,6,7,8,9`

const slotAddConflict = ` ON CONFLICT (` + slotKey + `) DO UPDATE SET
 input_tokens=usage_slot.input_tokens+EXCLUDED.input_tokens,
 output_tokens=usage_slot.output_tokens+EXCLUDED.output_tokens,
 cache_read_tokens=usage_slot.cache_read_tokens+EXCLUDED.cache_read_tokens,
 cache_creation_tokens=usage_slot.cache_creation_tokens+EXCLUDED.cache_creation_tokens,
 reasoning_tokens=usage_slot.reasoning_tokens+EXCLUDED.reasoning_tokens,
 cost_usd=CASE WHEN usage_slot.cost_usd IS NULL AND EXCLUDED.cost_usd IS NULL THEN NULL
 ELSE coalesce(usage_slot.cost_usd,0)+coalesce(EXCLUDED.cost_usd,0) END,
 active_ms=usage_slot.active_ms+EXCLUDED.active_ms,request_count=usage_slot.request_count+EXCLUDED.request_count,
 error_count=usage_slot.error_count+EXCLUDED.error_count,updated_at=EXCLUDED.updated_at`

// lockUsageDay serializes ingestion and repair of one UTC day without the events lock.
func (q *Queries) lockUsageDay(ctx context.Context, at int64) error {
	if q.dialect.name != "postgres" {
		return nil
	}
	_, err := q.exec(ctx, "SELECT pg_advisory_xact_lock(7843,$1::int)", int32(usageUTCDay(at)/86400000))
	return err
}

// rebuildUsageSlots repairs one expiring UTC day; callers hold its day lock.
func (q *Queries) rebuildUsageSlots(ctx context.Context, from, to int64) (int64, error) {
	replace := " ON CONFLICT (" + slotKey + ") DO UPDATE SET "
	for i, col := range strings.Split(slotCounters+",updated_at", ",") {
		if i > 0 {
			replace += ","
		}
		replace += col + "=EXCLUDED." + col
	}
	sql := strings.Replace(migration0043Slots, "minute_at >= $1 GROUP BY", "minute_at >= $1 AND minute_at < $3 GROUP BY", 1)
	tag, err := q.exec(ctx, sql+replace, from, q.nowMs(), to)
	if err != nil {
		return 0, fmt.Errorf("store: repair usage slots: %w", mapErr(err))
	}
	return tag.RowsAffected(), nil
}

// addUsageSlot is in the same transaction as its minute and the upload sequence.
func (q *Queries) addUsageSlot(ctx context.Context, u UsageMinute) error {
	_, err := q.exec(ctx, `INSERT INTO usage_slot (`+slotColumns+`)
SELECT $1,$2,$3,$4,$5,coalesce($6::text,''),coalesce($7::int,0),coalesce($8::text,''),$9::bigint,$10::text,
 greatest($9::bigint,coalesce((SELECT cutover_at FROM usage_slot_cutover WHERE id=1),$9::bigint)),$9::bigint+900000,
 $11::bigint,$12::bigint,$13::bigint,$14::bigint,$15::bigint,$16::numeric,$17::bigint,$18::bigint,$19::bigint,$20::bigint
WHERE $21::bigint >= coalesce((SELECT cutover_at FROM usage_slot_cutover WHERE id=1),$21::bigint)`+slotAddConflict,
		u.MachineID, u.Provider, u.ProviderSessionID, u.Model, u.SubscriptionBucket, u.LaneID, u.Generation, u.ProjectID,
		floorSlot(u.MinuteAt), u.SubscriptionID, u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheCreationTokens,
		u.ReasoningTokens, u.CostUSD, u.ActiveMs, u.RequestCount, u.ErrorCount, q.nowMs(), u.MinuteAt)
	return mapErr(err)
}

// seedUsageSlots reads the just-inserted minute keys in one batch. Aggregating
// stored values preserves each backend's cost precision and nullable sums.
func (q *Queries) seedUsageSlots(ctx context.Context, minutes []UsageMinute) error {
	if len(minutes) == 0 {
		return nil
	}
	days := map[int64]bool{}
	for _, u := range minutes {
		days[usageUTCDay(u.MinuteAt)] = true
	}
	ordered := make([]int64, 0, len(days))
	for d := range days {
		ordered = append(ordered, d)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	for _, d := range ordered {
		if err := q.lockUsageDay(ctx, d); err != nil {
			return err
		}
	}
	var b strings.Builder
	b.WriteString("WITH seed_keys(machine_id,provider,provider_session_id,model,minute_at,subscription_bucket) AS (VALUES ")
	args := make([]any, 0, 6*len(minutes)+1)
	for i, u := range minutes {
		if i > 0 {
			b.WriteString(",")
		}
		if u.Model == "" {
			u.Model = unknownModel
		}
		if u.SubscriptionID != nil {
			u.SubscriptionBucket = *u.SubscriptionID
		}
		n := len(args)
		fmt.Fprintf(&b, "($%d::text,$%d::text,$%d::text,$%d::text,$%d::bigint,$%d::text)", n+1, n+2, n+3, n+4, n+5, n+6)
		args = append(args, u.MachineID, u.Provider, u.ProviderSessionID, u.Model, u.MinuteAt, u.SubscriptionBucket)
	}
	b.WriteString(") INSERT INTO usage_slot (" + slotColumns + ") ")
	args = append(args, q.nowMs())
	fmt.Fprintf(&b, `SELECT u.machine_id,u.provider,u.provider_session_id,u.model,u.subscription_bucket,
 coalesce(u.lane_id,''),coalesce(u.generation,0),coalesce(u.project_id,''),
 (u.minute_at - ((u.minute_at %% 900000 + 900000) %% 900000)),min(u.subscription_id),
 greatest((u.minute_at - ((u.minute_at %% 900000 + 900000) %% 900000)),coalesce((SELECT cutover_at FROM usage_slot_cutover WHERE id=1),(u.minute_at - ((u.minute_at %% 900000 + 900000) %% 900000)))),
 (u.minute_at - ((u.minute_at %% 900000 + 900000) %% 900000)) + 900000,
 sum(u.input_tokens),sum(u.output_tokens),sum(u.cache_read_tokens),sum(u.cache_creation_tokens),sum(u.reasoning_tokens),sum(u.cost_usd),
 sum(u.active_ms),sum(u.request_count),sum(u.error_count),$%d::bigint
 FROM usage_minute u JOIN seed_keys k ON u.machine_id=k.machine_id AND u.provider=k.provider
 AND u.provider_session_id=k.provider_session_id AND u.model=k.model AND u.minute_at=k.minute_at AND u.subscription_bucket=k.subscription_bucket
 WHERE u.minute_at >= coalesce((SELECT cutover_at FROM usage_slot_cutover WHERE id=1),u.minute_at)
 GROUP BY 1,2,3,4,5,6,7,8,9`, len(args))
	b.WriteString(slotAddConflict)
	if _, err := q.exec(ctx, b.String(), args...); err != nil {
		return fmt.Errorf("store: seed UTC slots: %w", mapErr(err))
	}
	return nil
}

func floorSlot(at int64) int64 {
	r := at % StepSlot
	if r < 0 {
		r += StepSlot
	}
	return at - r
}

// backfillUsageSlots runs inside migration 0043's schema/version transaction.
func (q *Queries) backfillUsageSlots(ctx context.Context) error {
	var oldest *int64
	if err := q.db.QueryRow(ctx, `SELECT min(minute_at) FROM usage_minute`).Scan(&oldest); err != nil {
		return err
	}
	type legacyDate struct {
		Day string `db:"day"`
	}
	days, err := queryAll[legacyDate](ctx, q.db, `SELECT to_char(day,'YYYY-MM-DD') AS day FROM usage_daily WHERE source='rollup'
 UNION SELECT to_char(day,'YYYY-MM-DD') AS day FROM usage_daily_project
 UNION SELECT to_char(day,'YYYY-MM-DD') AS day FROM usage_subscription_daily ORDER BY day`)
	if err != nil || oldest == nil && len(days) == 0 {
		return err
	}
	zone := "America/New_York" // The pre-settings rollup's fixed zone.
	var raw json.RawMessage
	if err := q.db.QueryRow(ctx, "SELECT value FROM console_settings WHERE key='time_zone'").Scan(&raw); err == nil {
		if err := json.Unmarshal(raw, &zone); err != nil {
			return err
		}
	} else if !errors.Is(mapErr(err), ErrNotFound) {
		return err
	}
	if zone == "" || zone == "Local" {
		return fmt.Errorf("migration 0043: invalid time zone")
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return err
	}
	cutover := migration0043DayStart(q.now(), loc)
	if oldest != nil {
		cutover = max(migration0043DayStart(time.UnixMilli(*oldest), loc), migration0043DayStart(q.now().Add(-30*24*time.Hour-time.Millisecond), loc))
	} else if len(days) > 0 {
		last, err := time.Parse(time.DateOnly, days[len(days)-1].Day)
		if err != nil {
			return err
		}
		cutover = max(cutover, migration0043DateStart(last.AddDate(0, 0, 1), loc))
	}
	var count int64
	for _, d := range days {
		date, err := time.Parse(time.DateOnly, d.Day)
		if err != nil {
			return err
		}
		start := migration0043DateStart(date, loc)
		end := migration0043DateStart(date.AddDate(0, 0, 1), loc)
		if end > cutover {
			continue
		}
		if _, err := q.exec(ctx, `INSERT INTO usage_legacy_day(day,time_zone,from_ms,to_ms) VALUES($1::date,$2,$3,$4)`,
			d.Day, zone, start, end); err != nil {
			return err
		}
		count++
	}
	if _, err := q.exec(ctx, `INSERT INTO usage_slot_cutover(id,time_zone,cutover_at,legacy_days,rolled_at) VALUES(1,$1,$2,$3,$4)`,
		zone, cutover, count, q.nowMs()); err != nil {
		return err
	}
	_, err = q.exec(ctx, migration0043Slots, cutover, q.nowMs())
	return err
}

// legacyDay is immutable coverage, rather than a day in the current display zone.
type legacyDay struct {
	Day      string `db:"day" json:"day"`
	TimeZone string `db:"time_zone" json:"time_zone"`
	FromMs   int64  `db:"from_ms" json:"from_ms"`
	ToMs     int64  `db:"to_ms" json:"to_ms"`
}

func (q *Queries) legacyDays(ctx context.Context) (map[string]legacyDay, error) {
	rows, err := queryAll[legacyDay](ctx, q.db, `SELECT to_char(day,'YYYY-MM-DD') AS day,time_zone,from_ms,to_ms FROM usage_legacy_day ORDER BY day`)
	if err != nil {
		return nil, err
	}
	out := make(map[string]legacyDay, len(rows))
	for _, d := range rows {
		out[d.Day] = d
	}
	return out, nil
}

func sortUsageDays(rows []UsageDaily) {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Day != b.Day {
			return a.Day < b.Day
		}
		if a.MachineID != b.MachineID {
			return a.MachineID < b.MachineID
		}
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		return a.Source < b.Source
	})
}

func (q *Queries) slotUsageDays(ctx context.Context, f UsageDailyFilter) ([]UsageDaily, error) {
	cte, args, bounds, err := q.slotDayBounds(ctx, f.FromDay, f.ToDay, true)
	if err != nil || cte == "" {
		return nil, err
	}
	where := " WHERE true"
	if f.MachineID != "" {
		args = append(args, f.MachineID)
		where += fmt.Sprintf(" AND s.machine_id=$%d", len(args))
	}
	if f.Provider != "" {
		args = append(args, f.Provider)
		where += fmt.Sprintf(" AND s.provider=$%d", len(args))
	}
	rows, err := queryAll[UsageDaily](ctx, q.db, cte+"SELECT d.day,s.machine_id,s.provider,s.model,'rollup' AS source,NULL AS ccusage_version,0::bigint AS updated_at,"+slotDaySums+
		",sum(s.cost_usd)::float8 AS cost_estimate_usd"+slotDayJoin+where+" GROUP BY d.day,s.machine_id,s.provider,s.model ORDER BY d.day,s.machine_id,s.provider,s.model", args...)
	for i := range rows {
		d := bounds[rows[i].Day]
		rows[i].TimeZone = d.TimeZone
		rows[i].FromMs = d.FromMs
		rows[i].ToMs = d.ToMs
	}
	return rows, err
}

// Frozen calendar helpers for migration 0043. Do not replace these with runtime
// projections: an upgrade must retain its original date-boundary semantics.
func migration0043DayStart(at time.Time, loc *time.Location) int64 {
	local := at.In(loc)
	return migration0043DateStart(time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC), loc)
}
func migration0043DateStart(date time.Time, loc *time.Location) int64 {
	label := date.UTC().Format(time.DateOnly)
	lo, hi := date.UnixMilli()-48*time.Hour.Milliseconds(), date.UnixMilli()+48*time.Hour.Milliseconds()
	for lo < hi {
		mid := lo + (hi-lo)/2
		if time.UnixMilli(mid).In(loc).Format(time.DateOnly) < label {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}

type slotLabels struct {
	lane, project string
	generation    int
}

func labelsForSlot(u UsageMinute) slotLabels {
	var labels slotLabels
	if u.LaneID != nil {
		labels.lane = *u.LaneID
	}
	if u.ProjectID != nil {
		labels.project = *u.ProjectID
	}
	if u.Generation != nil {
		labels.generation = *u.Generation
	}
	return labels
}

// A newly learned label moves that minute's old counters to its stored label.
// Drop a now-empty old key so chart categories and session counts stay stable.
func (q *Queries) removeEmptyUsageSlot(ctx context.Context, u UsageMinute) error {
	labels := labelsForSlot(u)
	where := ""
	// Cost is REAL on SQLite, so adding and subtracting minute costs can leave
	// float noise; treat less than half a micro-dollar (the NUMERIC(12,6) scale) as zero.
	for _, column := range strings.Split(slotCounters, ",") {
		if column == "cost_usd" {
			where += " AND abs(coalesce(cost_usd,0))<0.0000005"
			continue
		}
		where += " AND coalesce(" + column + ",0)=0"
	}
	_, err := q.exec(ctx, `DELETE FROM usage_slot WHERE machine_id=$1 AND provider=$2 AND provider_session_id=$3 AND model=$4
 AND subscription_bucket=$5 AND lane_id=$6 AND generation=$7 AND project_id=$8 AND slot_at=$9`+where,
		u.MachineID, u.Provider, u.ProviderSessionID, u.Model, u.SubscriptionBucket, labels.lane, labels.generation, labels.project, floorSlot(u.MinuteAt))
	return err
}

func usageUTCDay(at int64) int64 {
	remainder := at % 86400000
	if remainder < 0 {
		remainder += 86400000
	}
	return at - remainder
}
