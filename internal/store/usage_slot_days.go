package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// slotDayBounds passes local calendar boundaries as epochs to both SQL backends.
// No database time zone installation or conversion function is required.
func (q *Queries) slotDayBounds(ctx context.Context, fromDay, toDay string, inclusive bool) (string, []any, map[string]legacyDay, error) {
	settings, err := q.GetSettings(ctx)
	if err != nil {
		return "", nil, nil, err
	}
	loc := settings.Location()
	var first, last *int64
	if fromDay == "" || toDay == "" {
		if err := q.db.QueryRow(ctx, "SELECT min(slot_at),max(slot_at) FROM usage_slot").Scan(&first, &last); err != nil {
			return "", nil, nil, err
		}
		if first == nil {
			return "", nil, nil, nil
		}
		if fromDay == "" {
			fromDay = time.UnixMilli(*first).In(loc).Format(time.DateOnly)
		}
		if toDay == "" {
			toDay = time.UnixMilli(*last + StepSlot).In(loc).Format(time.DateOnly)
			inclusive = true
		}
	}
	// Use UTC dates for iteration: AddDate on a skipped local midnight can repeat a date.
	from, err := time.Parse(time.DateOnly, fromDay)
	if err != nil {
		return "", nil, nil, err
	}
	to, err := time.Parse(time.DateOnly, toDay)
	if err != nil {
		return "", nil, nil, err
	}
	if inclusive {
		to = to.AddDate(0, 0, 1)
	}
	bounds := map[string]legacyDay{}
	var sql strings.Builder
	args := []any{}
	for date := from; date.Before(to); date = date.AddDate(0, 0, 1) {
		day := date.Format(time.DateOnly)
		start := calendarDayStart(date, loc)
		end := calendarDayStart(date.AddDate(0, 0, 1), loc)
		if end <= start {
			continue
		}
		if len(args) > 0 {
			sql.WriteString(",")
		}
		n := len(args)
		fmt.Fprintf(&sql, "($%d::text,$%d::bigint,$%d::bigint,$%d::bigint)", n+1, n+2, n+3, n+4)
		args = append(args, day, start, end, floorSlot(start))
		bounds[day] = legacyDay{Day: day, TimeZone: settings.TimeZone, FromMs: start, ToMs: end}
	}
	if len(args) == 0 {
		return "", nil, bounds, nil
	}
	return "WITH day_bounds(day,from_ms,to_ms,slot_from) AS (VALUES " + sql.String() + ") ", args, bounds, nil
}

// calendarDayStart finds the first instant with the requested date even when a
// clock change skips midnight. UTC date labels make the search independent of
// time.Date's choice of side of a transition.
func calendarDayStart(date time.Time, loc *time.Location) int64 {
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

const slotDayJoin = ` FROM day_bounds d JOIN usage_slot s ON s.slot_at >= d.slot_from AND s.slot_at < d.to_ms
 AND s.from_ms >= d.from_ms AND s.from_ms < d.to_ms`
const slotDaySums = `sum(s.input_tokens)::bigint AS input_tokens,sum(s.output_tokens)::bigint AS output_tokens,
 sum(s.cache_read_tokens)::bigint AS cache_read_tokens,sum(s.cache_creation_tokens)::bigint AS cache_creation_tokens`

// UsageTelemetryStart finds the first authoritative usage without scanning a
// machine's retained slots. ccusage is a chart fallback only before this day.
func (q *Queries) UsageTelemetryStart(ctx context.Context, machineID, provider string) (*int64, error) {
	var first *int64
	err := q.db.QueryRow(ctx, `SELECT min(at) FROM (
 SELECT from_ms AS at FROM (SELECT from_ms FROM usage_slot WHERE machine_id=$1 AND provider=$2 ORDER BY slot_at LIMIT 1) first_slot
 UNION ALL SELECT min(ld.from_ms) AS at FROM usage_daily ud JOIN usage_legacy_day ld ON ld.day=ud.day
 WHERE ud.machine_id=$1 AND ud.provider=$2 AND ud.source='rollup'
 ) first_usage`, machineID, provider).Scan(&first)
	return first, err
}
