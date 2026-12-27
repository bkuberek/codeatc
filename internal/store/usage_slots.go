package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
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

// rebuildUsageSlots only replaces slots whose complete raw UTC day is still held.
// The caller holds a write transaction, so readers see either complete version.
func (q *Queries) rebuildUsageSlots(ctx context.Context, from int64) (int64, error) {
	if _, err := q.exec(ctx, `DELETE FROM usage_slot WHERE slot_at >= $1`, from); err != nil {
		return 0, err
	}
	tag, err := q.exec(ctx, `INSERT INTO usage_slot (`+slotColumns+`)
SELECT machine_id,provider,provider_session_id,model,subscription_bucket,coalesce(lane_id,''),coalesce(generation,0),coalesce(project_id,''),
 (minute_at - ((minute_at % 900000 + 900000) % 900000)), min(subscription_id),
 greatest((minute_at - ((minute_at % 900000 + 900000) % 900000)),coalesce((SELECT cutover_at FROM usage_slot_cutover WHERE id=1), (minute_at - ((minute_at % 900000 + 900000) % 900000)))),
 (minute_at - ((minute_at % 900000 + 900000) % 900000)) + 900000,
 sum(input_tokens),sum(output_tokens),sum(cache_read_tokens),sum(cache_creation_tokens),sum(reasoning_tokens),sum(cost_usd),
 sum(active_ms),sum(request_count),sum(error_count),$2
FROM usage_minute WHERE minute_at >= $1
 AND minute_at >= coalesce((SELECT cutover_at FROM usage_slot_cutover WHERE id=1),minute_at)
GROUP BY 1,2,3,4,5,6,7,8,9`, from, q.nowMs())
	if err != nil {
		return 0, fmt.Errorf("store: rebuild usage slots: %w", mapErr(err))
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
	if raw, err := q.GetSetting(ctx, SettingTimeZone); err == nil {
		if err := json.Unmarshal(raw, &zone); err != nil {
			return err
		}
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	if err := validateZoneName(zone); err != nil {
		return err
	}
	loc := LoadZone(zone)
	cutover := DayStart(q.now(), zone)
	if oldest != nil {
		cutover = DayStart(time.UnixMilli(*oldest), zone)
	} else if len(days) > 0 {
		last, err := time.ParseInLocation(time.DateOnly, days[len(days)-1].Day, loc)
		if err != nil {
			return err
		}
		cutover = max(cutover, last.AddDate(0, 0, 1).UnixMilli())
	}
	var count int64
	for _, d := range days {
		start, err := time.ParseInLocation(time.DateOnly, d.Day, loc)
		if err != nil {
			return err
		}
		end := start.AddDate(0, 0, 1).UnixMilli()
		if end > cutover {
			continue
		}
		if _, err := q.exec(ctx, `INSERT INTO usage_legacy_day(day,time_zone,from_ms,to_ms) VALUES($1::date,$2,$3,$4)`,
			d.Day, zone, start.UnixMilli(), end); err != nil {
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

// UsageSlot is a retained sum; its labels survive session deletion.
type UsageSlot struct {
	UsageMinute
	SlotAt int64 `db:"slot_at"`
	FromMs int64 `db:"from_ms"`
	ToMs   int64 `db:"to_ms"`
}

func (q *Queries) usageSlots(ctx context.Context, f SeriesQuery) ([]UsageSlot, error) {
	where, args, err := f.where()
	if err != nil {
		return nil, err
	}
	where = strings.ReplaceAll(where, "minute_at", "from_ms")
	where = strings.ReplaceAll(where, "project_id IS NULL", "project_id = ''")
	args = append(args, floorSlot(f.From))
	where += " AND slot_at < $2 AND slot_at >= $" + strconv.Itoa(len(args))
	return queryAll[UsageSlot](ctx, q.db, `SELECT machine_id,provider,provider_session_id,model,subscription_bucket,
 subscription_id,nullif(lane_id,'') AS lane_id,nullif(generation,0) AS generation,nullif(project_id,'') AS project_id,
 slot_at,from_ms,to_ms,slot_at AS minute_at,'{}' AS detail,`+slotCounters+` FROM usage_slot`+where+` ORDER BY slot_at`, args...)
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

func addNullable(a, b *float64) *float64 {
	if b == nil {
		return a
	}
	v := *b
	if a != nil {
		v += *a
	}
	return &v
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
	settings, err := q.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	loc := settings.Location()
	from, to := int64(-62135596800000), int64(253402300799000)
	if f.FromDay != "" {
		t, err := time.ParseInLocation(time.DateOnly, f.FromDay, loc)
		if err != nil {
			return nil, err
		}
		from = t.UnixMilli()
	}
	if f.ToDay != "" {
		t, err := time.ParseInLocation(time.DateOnly, f.ToDay, loc)
		if err != nil {
			return nil, err
		}
		to = t.AddDate(0, 0, 1).UnixMilli()
	}
	slots, err := q.usageSlots(ctx, SeriesQuery{From: from, To: to, StepMs: StepSlot, MachineID: f.MachineID, Provider: f.Provider})
	if err != nil {
		return nil, err
	}
	type key struct{ machine, provider, model, day string }
	grouped := map[key]*UsageDaily{}
	for _, u := range slots {
		if u.FromMs < from || u.FromMs >= to || f.MachineID != "" && f.MachineID != u.MachineID || f.Provider != "" && f.Provider != u.Provider {
			continue
		}
		day := time.UnixMilli(u.FromMs).In(loc).Format(time.DateOnly)
		k := key{u.MachineID, u.Provider, u.Model, day}
		r := grouped[k]
		if r == nil {
			start, _ := time.ParseInLocation(time.DateOnly, day, loc)
			r = &UsageDaily{MachineID: u.MachineID, Provider: u.Provider, Model: u.Model, Day: day, Source: SourceRollup,
				TimeZone: settings.TimeZone, FromMs: start.UnixMilli(), ToMs: start.AddDate(0, 0, 1).UnixMilli()}
			grouped[k] = r
		}
		r.InputTokens += u.InputTokens
		r.OutputTokens += u.OutputTokens
		r.CacheReadTokens += u.CacheReadTokens
		r.CacheCreationTokens += u.CacheCreationTokens
		r.CostEstimateUSD = addNullable(r.CostEstimateUSD, u.CostUSD)
	}
	out := make([]UsageDaily, 0, len(grouped))
	for _, r := range grouped {
		out = append(out, *r)
	}
	sortUsageDays(out)
	return out, nil
}
