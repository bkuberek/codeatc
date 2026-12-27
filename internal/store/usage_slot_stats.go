package store

import (
	"context"
	"sort"
	"time"
)

// statsSlotDays groups UTC slots into the current display zone's calendar days.
func (q *Queries) statsSlotDays(ctx context.Context, scope StatsScope, fromDay, toDay string) ([]StatsUsage, error) {
	settings, err := q.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	loc := settings.Location()
	from, err := time.ParseInLocation(time.DateOnly, fromDay, loc)
	if err != nil {
		return nil, err
	}
	to, err := time.ParseInLocation(time.DateOnly, toDay, loc)
	if err != nil {
		return nil, err
	}
	slots, err := q.usageSlots(ctx, SeriesQuery{From: from.UnixMilli(), To: to.UnixMilli(), StepMs: StepSlot, MachineID: scope.MachineID, Project: scope.ProjectSlug})
	if err != nil {
		return nil, err
	}
	type key struct{ day, machine, provider string }
	grouped := map[key]*StatsUsage{}
	for _, u := range slots {
		if u.FromMs < from.UnixMilli() || u.FromMs >= to.UnixMilli() {
			continue
		}
		if scope.machine() && u.MachineID != scope.MachineID || !scope.machine() && (u.ProjectID == nil || *u.ProjectID != scope.ProjectSlug) {
			continue
		}
		day := time.UnixMilli(u.FromMs).In(loc).Format(time.DateOnly)
		k := key{day, u.MachineID, u.Provider}
		r := grouped[k]
		if r == nil {
			start, _ := time.ParseInLocation(time.DateOnly, day, loc)
			r = &StatsUsage{Day: day, MachineID: u.MachineID, Provider: u.Provider, Source: SourceRollup,
				TimeZone: settings.TimeZone, FromMs: start.UnixMilli(), ToMs: start.AddDate(0, 0, 1).UnixMilli()}
			grouped[k] = r
		}
		r.InputTokens += u.InputTokens
		r.OutputTokens += u.OutputTokens
		r.CacheReadTokens += u.CacheReadTokens
		r.CacheCreationTokens += u.CacheCreationTokens
		r.CostUSD = addNullable(r.CostUSD, u.CostUSD)
	}
	out := make([]StatsUsage, 0, len(grouped))
	for _, r := range grouped {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Day != b.Day {
			return a.Day < b.Day
		}
		if a.MachineID != b.MachineID {
			return a.MachineID < b.MachineID
		}
		return a.Provider < b.Provider
	})
	return out, nil
}

func (q *Queries) statsLegacyDays(ctx context.Context, rows []StatsUsage) ([]StatsUsage, error) {
	legacy, err := q.legacyDays(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]StatsUsage, 0, len(rows))
	for _, r := range rows {
		d, ok := legacy[r.Day]
		if !ok {
			continue
		}
		r.TimeZone, r.FromMs, r.ToMs, r.Legacy = d.TimeZone, d.FromMs, d.ToMs, true
		out = append(out, r)
	}
	return out, nil
}
