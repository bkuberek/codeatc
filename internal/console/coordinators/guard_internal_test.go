package coordinators

import (
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A window's level under the guard: hard counts the launch's expected points, soft is the threshold or, with pace on,
// ahead of pace, whose hold ends when even use catches up; under both, nothing.
func TestWindowLevel(t *testing.T) {
	hour := time.Hour.Milliseconds()
	now := 100 * hour
	weekly := func(used float64, resetsIn int64) store.ProviderWindow {
		reset := now + resetsIn
		return store.ProviderWindow{WindowName: "weekly", UsedPct: used, ResetsAt: &reset}
	}
	g := store.DefaultBudgetGuard()
	for _, tc := range []struct {
		name     string
		g        store.BudgetGuard
		w        store.ProviderWindow
		expected float64
		level    string
		why      string
		until    int64
	}{
		{"hard", g, weekly(91, 24*hour), 0, levelHard, "past the hard threshold of 90%", now + 24*hour},
		{"hard with the launch", g, weekly(84, 24*hour), 7, levelHard, "expected to take 7.0 points", now + 24*hour},
		{"under hard with the launch", g, weekly(60, 24*hour), 7, levelUnder, "", 0},
		// The launch's own cost counts at most hard − soft, 20 points: a rate measured from little spend cannot hold a
		// window under soft, yet past soft the bound still makes it hard.
		{"a huge expected cost at 0%", g, weekly(0, 24*hour), 120, levelUnder, "", 0},
		{"a huge expected cost at soft", g, weekly(70, 24*hour), 120, levelUnder, "", 0},
		{"a huge expected cost past soft", g, weekly(71, 24*hour), 120, levelHard, "expected to take 20.0 points", now + 24*hour},
		{"soft", g, weekly(71, 24*hour), 0, levelSoft, "past the soft threshold of 70%", now + 24*hour},
		{"at soft", g, weekly(70, 24*hour), 0, levelUnder, "", 0},
		{"ahead of pace", g, weekly(40, 144*hour), 0, levelSoft, "ahead of pace", now + 144*hour - 168*hour*70/100},
		{"pace off", store.BudgetGuard{Enabled: true, SoftPct: 70, HardPct: 90}, weekly(40, 144*hour), 0, levelUnder, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			level, why, until := windowLevel(tc.g, tc.w, tc.expected, now)
			if level != tc.level || !strings.Contains(why, tc.why) || (level != levelUnder && until != tc.until) {
				t.Fatalf("= %q %q %d; want %q %q %d", level, why, until, tc.level, tc.why, tc.until)
			}
		})
	}
}

// A hold queues for up to its end and a minute, within the queue's 24 hours; beyond them it refuses.
func TestGuardHoldsAndTheirTTL(t *testing.T) {
	now := int64(1_000_000_000)
	hold := newGuardHold("example", protocol.BlockSubscriptionPace, "held", now+2*time.Hour.Milliseconds(), now+3*time.Hour.Milliseconds(), now)
	if hold.refuse || queueTTLFor(hold, now) != 2*time.Hour+time.Minute || !strings.Contains(hold.block.Message, "the window resets in 3h0m0s; the hold ends in 2h0m0s") {
		t.Fatalf("two hours = %+v, ttl %s", hold.block, queueTTLFor(hold, now))
	}
	// The queue entry's reason says the launch waits; the error, which only a path that queues nothing returns, says
	// the launch is refused.
	if !strings.Contains(hold.block.Message, "and the launch waits for it") || !strings.Contains(hold.Error(), "the hold ends in 2h0m0s, and this launch is refused, not queued") || strings.Contains(hold.Error(), "waits") {
		t.Fatalf("two hours: block %q, error %q", hold.block.Message, hold.Error())
	}
	far := newGuardHold("example", protocol.BlockSubscriptionPace, "held", now+25*time.Hour.Milliseconds(), now+25*time.Hour.Milliseconds(), now)
	if !far.refuse || len(far.err.Detail.Blocks) != 1 || !strings.Contains(far.Error(), "beyond the queue's 24 hours") {
		t.Fatalf("25 hours = %+v", far)
	}
	unknown := newGuardHold("example", protocol.BlockSubscriptionPace, "held", 0, 0, now)
	if unknown.refuse || queueTTLFor(unknown, now) != 24*time.Hour {
		t.Fatalf("unknown end = %+v", unknown)
	}
	asked := guardTTL([]protocol.LaunchBlock{{Code: protocol.CodeLimitReached}, hold.block}, time.Minute, now)
	if asked != 2*time.Hour+time.Minute || guardTTL([]protocol.LaunchBlock{unknown.block}, time.Minute, now) != time.Minute {
		t.Fatalf("asked ttl = %s", asked)
	}
}

// With the budget guard on, the brief's limits state the guard in the ceiling's place, and that a held relaunch is
// refused while a held launch queues; with it off, the ceiling as before.
func TestTheBriefStatesTheBudgetGuard(t *testing.T) {
	d := briefData{Name: "Example", Slug: "example", Machine: "alpha", Home: "repo", DefaultBranch: "main", Tracker: briefTool{Kind: "none"}, Memory: briefTool{Kind: "none"},
		Autonomy: "autonomous", AutonomyText: "Launch as needed.", MergePolicy: "owner", MergeText: "The owner merges.", CycleMerge: "Report to the owner.",
		Machines: "alpha", MachineCaps: "alpha 2", MaxWorkers: 2, LaunchesPerHour: 12, Ceiling: 80, MemoryFloor: "4 GiB"}
	off, err := executeBrief("", d)
	if err != nil {
		t.Fatal(err)
	}
	d.BudgetGuard, d.SoftPct, d.HardPct = true, 60, 85
	on, err := executeBrief("", d)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(off, "subscription window is above 80%") || strings.Contains(off, "budget guard") {
		t.Errorf("guard off: the limits say %q", limitsOf(off))
	}
	if strings.Contains(on, "above 80%") || !strings.Contains(on, "past 85%") || !strings.Contains(on, "past 60%") ||
		!strings.Contains(on, "A held atc_launch is queued until the hold ends") || !strings.Contains(on, "A held atc_relaunch is refused, not queued") {
		t.Errorf("guard on: the limits say %q", limitsOf(on))
	}
}

func limitsOf(brief string) string {
	_, after, _ := strings.Cut(brief, "## Limits")
	limits, _, _ := strings.Cut(after, "## Tools")
	return limits
}
