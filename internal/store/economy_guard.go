package store

import (
	"context"
	"encoding/json"
	"math"
)

// The budget guard's defaults and bounds (proposal 0011, "The budget guard"; coordinators.md, "Budget guard").
const (
	DefaultPaceMarginPct = 10
	DefaultSoftPct       = 70
	DefaultHardPct       = 90
	MaxDailySpendCapUSD  = 1_000_000
)

// BudgetGuard is the budget guard's part of a project's economy settings. The guard is off unless the owner turns it
// on; its other values apply only while it is on, and their defaults are filled in for when it is.
type BudgetGuard struct {
	// Enabled is budget_guard: with it on, the guard's thresholds take the subscription ceiling's place.
	Enabled bool `json:"budget_guard"`
	// Pace makes a window ahead of pace count as past soft.
	Pace bool `json:"pace"`
	// PaceMarginPct is how many points above even use count as ahead of pace.
	PaceMarginPct int `json:"pace_margin_pct"`
	// SoftPct and HardPct are the guard's thresholds: past soft, deferrable launches queue; past hard, every
	// coordinator launch does.
	SoftPct int `json:"soft_pct"`
	HardPct int `json:"hard_pct"`
	// ProviderByHeadroom picks the provider furthest behind pace where a launch leaves the choice to the console.
	ProviderByHeadroom bool `json:"provider_by_headroom"`
	// DailySpendCapUSD queues coordinator launches once the project's API-equivalent estimate for the day passes it;
	// nil is no cap.
	DailySpendCapUSD *float64 `json:"daily_spend_cap_usd"`
}

// DefaultBudgetGuard is the guard's settings when the project sets none: off, with the values it takes when on.
func DefaultBudgetGuard() BudgetGuard {
	return BudgetGuard{Pace: true, PaceMarginPct: DefaultPaceMarginPct, SoftPct: DefaultSoftPct, HardPct: DefaultHardPct, ProviderByHeadroom: true}
}

func init() {
	economyKeys["budget_guard"] = isBool("budget_guard")
	economyKeys["pace"] = isBool("pace")
	economyKeys["provider_by_headroom"] = isBool("provider_by_headroom")
	economyKeys["pace_margin_pct"] = intIn("pace_margin_pct", 0, 100)
	economyKeys["soft_pct"] = intIn("soft_pct", 1, 100)
	economyKeys["hard_pct"] = intIn("hard_pct", 1, 100)
	economyKeys["daily_spend_cap_usd"] = func(raw json.RawMessage) error {
		var v float64
		if err := json.Unmarshal(raw, &v); err != nil || !(v > 0) || v > MaxDailySpendCapUSD || math.IsInf(v, 0) {
			return invalid("daily_spend_cap_usd is a number of dollars above 0, at most %d; null removes the cap", MaxDailySpendCapUSD)
		}
		return nil
	}
}

func isBool(key string) func(json.RawMessage) error {
	return func(raw json.RawMessage) error {
		var b bool
		if err := json.Unmarshal(raw, &b); err != nil {
			return invalid("%s is true or false", key)
		}
		return nil
	}
}

// parseBudgetGuard reads the guard's keys of a stored economy object over their defaults.
func parseBudgetGuard(doc map[string]json.RawMessage) BudgetGuard {
	g := DefaultBudgetGuard()
	read := func(key string, into any) {
		if v, ok := doc[key]; ok {
			_ = json.Unmarshal(v, into)
		}
	}
	read("budget_guard", &g.Enabled)
	read("pace", &g.Pace)
	read("pace_margin_pct", &g.PaceMarginPct)
	read("soft_pct", &g.SoftPct)
	read("hard_pct", &g.HardPct)
	read("provider_by_headroom", &g.ProviderByHeadroom)
	if v, ok := doc["daily_spend_cap_usd"]; ok {
		var capUSD float64
		if json.Unmarshal(v, &capUSD) == nil && capUSD > 0 {
			g.DailySpendCapUSD = &capUSD
		}
	}
	return g
}

// validateBudgetGuard checks what one key cannot: the soft threshold is below the hard one, defaults included.
func validateBudgetGuard(doc map[string]json.RawMessage) error {
	if g := parseBudgetGuard(doc); g.SoftPct >= g.HardPct {
		return invalid("soft_pct (%d) must be below hard_pct (%d)", g.SoftPct, g.HardPct)
	}
	return nil
}

// The budget guard's operational notifications (coordinators.md, "Budget guard"; notifications.md, "Sources and
// attention"): one when a window crosses the soft threshold, or goes ahead of pace, and one when it crosses hard, per
// project, window and reset period.
const (
	NoticeBudgetSoft = "budget_soft"
	NoticeBudgetHard = "budget_hard"
)

// guardNotices are the fixed texts of the guard's notifications: the window's figures stay in the console.
var guardNotices = map[string]string{
	NoticeBudgetSoft: "A subscription window passed the budget guard's soft threshold or went ahead of pace",
	NoticeBudgetHard: "A subscription window passed the budget guard's hard threshold",
}

// GuardNotification enqueues the guard's notification of a project once per source: the source names the window, its
// reset and the threshold, so a later crossing in the same period, or after a restart, finds the job or its log entry
// and sends nothing. It reports whether it enqueued.
func (q *Queries) GuardNotification(ctx context.Context, project, source, transition string) (bool, error) {
	if _, ok := guardNotices[transition]; !ok {
		return false, invalid("unknown budget guard notification %q", transition)
	}
	var seen bool
	if err := q.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM notification_jobs WHERE kind='notice' AND source_id=$1)
  OR EXISTS(SELECT 1 FROM notification_log WHERE kind='notice' AND source_id=$1)`, source).Scan(&seen); err != nil {
		return false, err
	}
	if seen {
		return false, nil
	}
	return true, q.enqueueNotification(ctx, "notice", source, transition, project)
}
