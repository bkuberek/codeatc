package store

import (
	"context"
	"fmt"
	"time"
)

// statsSlotDays groups UTC slots into the current display zone's calendar days.
func (q *Queries) statsSlotDays(ctx context.Context, scope StatsScope, fromDay, toDay string) ([]StatsUsage, error) {
	cte, args, bounds, err := q.slotDayBounds(ctx, fromDay, toDay, false)
	if err != nil || cte == "" {
		return nil, err
	}
	column, id := "project_id", scope.ProjectSlug
	if scope.machine() {
		column, id = "machine_id", scope.MachineID
	}
	args = append(args, id)
	rows, err := queryAll[StatsUsage](ctx, q.db, cte+"SELECT 0::bigint AS t,d.day,s.machine_id,s.provider,'rollup' AS source,"+slotDaySums+
		",sum(s.cost_usd)::float8 AS cost_usd"+slotDayJoin+fmt.Sprintf(" WHERE s.%s=$%d GROUP BY d.day,s.machine_id,s.provider ORDER BY d.day,s.machine_id,s.provider", column, len(args)), args...)
	for i := range rows {
		d := bounds[rows[i].Day]
		rows[i].TimeZone = d.TimeZone
		rows[i].FromMs = d.FromMs
		rows[i].ToMs = d.ToMs
	}
	return rows, err
}

func (q *Queries) statsLegacyDays(ctx context.Context, rows []StatsUsage) ([]StatsUsage, error) {
	legacy, err := q.legacyDays(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]StatsUsage, 0, len(rows))
	firstTelemetry := map[string]*int64{}
	for _, r := range rows {
		d, ok := legacy[r.Day]
		if !ok {
			if r.Source != SourceCcusage {
				continue
			}
			// ccusage remains independent history when telemetry does not cover the day.
			settings, e := q.GetSettings(ctx)
			if e != nil {
				return nil, e
			}
			key := r.MachineID + "\x00" + r.Provider
			first, loaded := firstTelemetry[key]
			if !loaded {
				first, e = q.UsageTelemetryStart(ctx, r.MachineID, r.Provider)
				if e != nil {
					return nil, e
				}
				firstTelemetry[key] = first
			}
			if first != nil && r.Day > time.UnixMilli(*first).In(settings.Location()).Format(time.DateOnly) {
				continue
			}
			date, e := time.Parse(time.DateOnly, r.Day)
			if e != nil {
				return nil, e
			}
			start := calendarDayStart(date, settings.Location())
			end := calendarDayStart(date.AddDate(0, 0, 1), settings.Location())
			d = legacyDay{TimeZone: settings.TimeZone, FromMs: start, ToMs: end}
		}
		r.TimeZone, r.FromMs, r.ToMs, r.Legacy = d.TimeZone, d.FromMs, d.ToMs, true
		out = append(out, r)
	}
	return out, nil
}
