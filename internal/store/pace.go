package store

import (
	"context"
	"math"
	"strconv"
	"strings"
)

// WindowLengthMs is the length of a subscription window: its reading's window_minutes, else the minutes its name
// says (five_hour, weekly, or m<minutes>; metrics.md, "Window names"). ok is false when neither says.
func (w ProviderWindow) WindowLengthMs() (int64, bool) {
	minutes := 0
	switch {
	case w.WindowMinutes != nil && *w.WindowMinutes > 0:
		minutes = *w.WindowMinutes
	case w.WindowName == "five_hour":
		minutes = 300
	case w.WindowName == "weekly":
		minutes = 10080
	case strings.HasPrefix(w.WindowName, "m"):
		minutes, _ = strconv.Atoi(w.WindowName[1:])
	}
	if minutes <= 0 {
		return 0, false
	}
	return int64(minutes) * 60000, true
}

// EvenPct is where use would be at now on an even pace through the window: the share of the window that has passed,
// as a percentage, 1 − (resets_at − now) / window (coordinators.md, "Budget guard", Pace). ok is false for a reading
// with no reset time or length, or one past its reset: pacing cannot apply to it.
func (w ProviderWindow) EvenPct(now int64) (float64, bool) {
	length, ok := w.WindowLengthMs()
	if !ok || w.ResetsAt == nil || *w.ResetsAt <= now {
		return 0, false
	}
	elapsed := 1 - float64(*w.ResetsAt-now)/float64(length)
	return 100 * min(max(elapsed, 0), 1), true
}

// AheadOfPace says whether the reading is more than margin points above even use at now.
func (w ProviderWindow) AheadOfPace(now int64, margin int) bool {
	even, ok := w.EvenPct(now)
	return ok && w.UsedPct > even+float64(margin)
}

// ProjectSpendSince is the project's API-equivalent estimate in the usage slots that start at since or later, nil when none of them
// is priced: the budget guard's spend of the day (coordinators.md, "Budget guard"), read on usage_slot_project.
func (q *Queries) ProjectSpendSince(ctx context.Context, projectID string, since int64) (*float64, error) {
	row, err := queryOne[struct {
		Cost *float64 `db:"cost"`
	}](ctx, q.db, `SELECT sum(cost_usd)::float8 AS cost FROM usage_slot WHERE project_id = $1 AND slot_at >= $2`, projectID, since)
	return row.Cost, err
}

// PaceCatchUpAt is when a reading ahead of pace is back on it if it rises no further: when even use reaches its use
// less the margin, resets_at − window × (1 − (used − margin) / 100). ok is false without a reset time or length.
func (w ProviderWindow) PaceCatchUpAt(margin int) (int64, bool) {
	length, ok := w.WindowLengthMs()
	if !ok || w.ResetsAt == nil {
		return 0, false
	}
	share := min(max((w.UsedPct-float64(margin))/100, 0), 1)
	return *w.ResetsAt - int64(math.Round(float64(length)*(1-share))), true
}

// EvenPctOf is EvenPct to a tenth of a point, or nil when the reading has no pace: what a view shows as the window's
// pace mark.
func (w ProviderWindow) EvenPctOf(now int64) *float64 {
	even, ok := w.EvenPct(now)
	if !ok {
		return nil
	}
	even = math.Round(even*10) / 10
	return &even
}

// BudgetGuardOn says whether any live project has its budget guard on: the views draw a window's pace mark only then
// (coordinators.md, "Budget guard", What the owner sees).
func (q *Queries) BudgetGuardOn(ctx context.Context) (bool, error) {
	projects, err := q.ListProjects(ctx, false)
	if err != nil {
		return false, err
	}
	for _, p := range projects {
		if p.ArchivedAt == nil && p.EconomySettings().Enabled {
			return true, nil
		}
	}
	return false, nil
}
