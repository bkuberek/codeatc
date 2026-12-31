package store_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

// The budget guard is off by default, with the values it takes when on; its keys merge and are checked like the
// other economy settings, and soft must stay below hard (coordinators.md, "Budget guard").
func TestTheBudgetGuardSettings(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "example")
	if g := p.EconomySettings().BudgetGuard; g != store.DefaultBudgetGuard() || g.Enabled || !g.Pace || g.PaceMarginPct != 10 ||
		g.SoftPct != 70 || g.HardPct != 90 || !g.ProviderByHeadroom || g.DailySpendCapUSD != nil {
		t.Fatalf("defaults = %+v", g)
	}
	patch := func(doc string) (store.Project, error) {
		raw := json.RawMessage(doc)
		return f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{Economy: &raw}, owner)
	}
	got, err := patch(`{"budget_guard": true, "pace": false, "pace_margin_pct": 5, "soft_pct": 60, "hard_pct": 80, "provider_by_headroom": false, "daily_spend_cap_usd": 12.5}`)
	if err != nil {
		t.Fatal(err)
	}
	g := got.EconomySettings().BudgetGuard
	if !g.Enabled || g.Pace || g.PaceMarginPct != 5 || g.SoftPct != 60 || g.HardPct != 80 || g.ProviderByHeadroom || g.DailySpendCapUSD == nil || *g.DailySpendCapUSD != 12.5 {
		t.Fatalf("after the patch = %+v", g)
	}
	if got, err = patch(`{"daily_spend_cap_usd": null}`); err != nil || got.EconomySettings().DailySpendCapUSD != nil {
		t.Fatalf("null removes the cap: %+v, %v", got.EconomySettings().BudgetGuard, err)
	}
	for _, bad := range []string{
		`{"budget_guard": "yes"}`, `{"pace": 1}`, `{"pace_margin_pct": -1}`, `{"pace_margin_pct": 101}`, `{"soft_pct": 0}`,
		`{"hard_pct": 101}`, `{"soft_pct": 80}`, `{"hard_pct": 60}`, `{"daily_spend_cap_usd": 0}`, `{"daily_spend_cap_usd": -5}`,
		`{"daily_spend_cap_usd": "5"}`, `{"daily_spend_cap_usd": 2000000}`,
	} {
		if _, err := patch(bad); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("patch %s = %v, want invalid", bad, err)
		}
	}
	// A pair that moves both thresholds at once is checked as a whole.
	if got, err = patch(`{"soft_pct": 85, "hard_pct": 95}`); err != nil || got.EconomySettings().SoftPct != 85 {
		t.Fatalf("both thresholds = %+v, %v", got.EconomySettings().BudgetGuard, err)
	}
}

// Pace is where use would be on an even pace through a window, and a reading ahead of pace is back on it when even
// use reaches its use less the margin.
func TestPaceOfAWindow(t *testing.T) {
	hour := int64(3600000)
	reset := 10 * hour
	minutes := 300
	for _, tc := range []struct {
		name    string
		w       store.ProviderWindow
		now     int64
		even    float64
		ok      bool
		ahead   bool
		catchUp int64
	}{
		{"five hours, one gone", store.ProviderWindow{WindowName: "five_hour", UsedPct: 40, ResetsAt: &reset}, reset - 4*hour, 20, true, true, reset - 3*hour - hour/2},
		{"minutes win over the name", store.ProviderWindow{WindowName: "weekly", WindowMinutes: &minutes, UsedPct: 25, ResetsAt: &reset}, reset - 4*hour, 20, true, false, reset - 4*hour - hour/4},
		{"weekly, a day left", store.ProviderWindow{WindowName: "weekly", UsedPct: 75, ResetsAt: &reset}, reset - 24*hour, 600.0 / 7, true, false, reset - 168*hour*35/100},
		{"m60", store.ProviderWindow{WindowName: "m60", UsedPct: 90, ResetsAt: &reset}, reset - hour/2, 50, true, true, reset - hour/5},
		{"no reset", store.ProviderWindow{WindowName: "weekly", UsedPct: 90}, 0, 0, false, false, 0},
		{"past its reset", store.ProviderWindow{WindowName: "weekly", UsedPct: 90, ResetsAt: &reset}, reset + 1, 0, false, false, 0},
		{"no length", store.ProviderWindow{WindowName: "daily", UsedPct: 90, ResetsAt: &reset}, reset - hour, 0, false, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			even, ok := tc.w.EvenPct(tc.now)
			if ok != tc.ok || (ok && (even-tc.even > 0.001 || tc.even-even > 0.001)) {
				t.Fatalf("even = %v, %v; want %v, %v", even, ok, tc.even, tc.ok)
			}
			if ahead := tc.w.AheadOfPace(tc.now, 10); ahead != tc.ahead {
				t.Fatalf("ahead = %v, want %v", ahead, tc.ahead)
			}
			if at, ok := tc.w.PaceCatchUpAt(10); tc.catchUp != 0 && (!ok || at != tc.catchUp) {
				t.Fatalf("catch-up = %d, %v; want %d", at, ok, tc.catchUp)
			}
		})
	}
}
