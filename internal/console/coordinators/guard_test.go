package coordinators_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// priorities is a work source whose open Work hub knows these items' priorities.
type priorities map[string]int

func (priorities) CachedLinearProjects(string, string, json.RawMessage) map[string]string { return nil }

func (p priorities) CachedItemPriority(_, item string) (int, bool) {
	v, ok := p[item]
	return v, ok
}

// guardProject is an autonomous project on alpha with its coordinator, and the budget guard set by economy (nil
// leaves the guard off).
func guardProject(t *testing.T, r *rig, economy map[string]any) (coordinators.ProjectView, *machine, store.Session) {
	t.Helper()
	p, alpha, coord := queueProject(r, 10)
	if economy != nil {
		if got := r.do(http.MethodPatch, "/v1/projects/queue", map[string]any{"economy": economy}); got.status != http.StatusOK {
			t.Fatalf("economy: %d %s", got.status, got.body)
		}
	}
	return p, alpha, coord
}

// reading stores a reading of the provider's weekly window on the machine, at used percent, resetting after resetsIn;
// the store keeps one a minute.
func (r *rig) reading(machineID, provider string, used float64, resetsIn time.Duration) int64 {
	r.t.Helper()
	return r.readingOf(machineID, provider, "weekly", 10080, used, resetsIn)
}

// readingOf stores a reading of a window of these minutes.
func (r *rig) readingOf(machineID, provider, window string, minutes int, used float64, resetsIn time.Duration) int64 {
	r.t.Helper()
	reset := r.clock.Now().Add(resetsIn).UnixMilli()
	if stored, err := r.st.RecordProviderWindow(r.t.Context(), store.ProviderWindow{MachineID: machineID, Provider: provider, WindowName: window,
		UsedPct: used, ObservedAt: r.clock.Now().UnixMilli(), ResetsAt: &reset, WindowMinutes: &minutes, Source: store.SourceStatusline}); err != nil || !stored {
		r.t.Fatalf("reading stored %t: %v", stored, err)
	}
	return reset
}

func worker(issue string) protocol.LabLaunch {
	return protocol.LabLaunch{LaunchID: protocol.NewULID(), Machine: "alpha", Provider: "claude", Mode: "checkout", Prompt: "Implement a small change", IssueRef: issue}
}

// Off, the default, the budget guard changes nothing: the subscription ceiling refuses, and nothing queues on its own.
func TestTheBudgetGuardIsOffByDefault(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, coord := guardProject(t, r, nil)
	if p.Economy.BudgetGuard != store.DefaultBudgetGuard() || p.Economy.Enabled || p.EconomyDefaults.BudgetGuard != store.DefaultBudgetGuard() {
		t.Fatalf("a new project's guard = %+v, defaults %+v", p.Economy.BudgetGuard, p.EconomyDefaults.BudgetGuard)
	}
	r.reading(alpha.id, "claude", 85, 2*time.Hour)
	reply, err := alpha.launch(coord.LaneID, worker(""))
	if codeOf(err) != protocol.CodeLimitReached || !strings.Contains(err.Error(), "above the ceiling of 80%") || reply.Queued {
		t.Fatalf("launch over the ceiling = %+v, %v", reply, err)
	}
	if entries, _ := r.st.ListLaunchQueue(t.Context(), p.ID, ""); len(entries) != 0 {
		t.Fatal("the ceiling queued a launch")
	}
}

// Past hard, the guard queues every coordinator launch until the window resets, whether it asked to queue or not,
// and starts it once the reading is past its reset.
func TestTheBudgetGuardQueuesPastHardUntilTheReset(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, coord := guardProject(t, r, map[string]any{"budget_guard": true})
	reset := r.reading(alpha.id, "claude", 95, 2*time.Hour)
	in := worker("")
	held, err := alpha.launch(coord.LaneID, in)
	if err != nil || !held.Queued || len(held.Reasons) != 1 {
		t.Fatalf("held = %+v, %v", held, err)
	}
	why := held.Reasons[0]
	if why.Code != protocol.BlockSubscriptionPace || why.ResetsAt != reset || why.Until != reset || !strings.Contains(why.Message, "past the hard threshold of 90%") {
		t.Fatalf("reason = %+v", why)
	}
	if want := r.clock.Now().Add(2*time.Hour + time.Minute).UnixMilli(); held.ExpiresAt != want {
		t.Fatalf("expires at %d, want the reset and a minute, %d", held.ExpiresAt, want)
	}
	// A retry of the same launch answers its entry; a changed request under the same ID is a conflict.
	if again, err := alpha.launch(coord.LaneID, in); err != nil || again.QueueID != held.QueueID {
		t.Fatalf("retry = %+v, %v", again, err)
	}
	changed := in
	changed.Prompt = "Another change"
	if _, err := alpha.launch(coord.LaneID, changed); codeOf(err) != protocol.CodeLaunchIDConflict {
		t.Fatalf("changed retry = %v", err)
	}
	// A launch that asked to queue for a minute waits for the reset too.
	asked := queueInput()
	queued, err := alpha.launch(coord.LaneID, asked)
	if err != nil || !queued.Queued || queued.ExpiresAt != held.ExpiresAt {
		t.Fatalf("asked to queue = %+v, %v; want it to expire with the first", queued, err)
	}
	// Past the reset the reading is unknown, which holds nothing: the queue starts both.
	r.clock.Advance(2*time.Hour + time.Second)
	coordinators.RunLaunchQueue(t.Context(), r.coord)
	for _, id := range []string{held.QueueID, queued.QueueID} {
		if entry, err := r.st.GetQueuedLaunch(t.Context(), id); err != nil || entry.State != "started" {
			t.Fatalf("after the reset = %+v, %v", entry, err)
		}
	}
	if live, err := r.st.CountSessions(t.Context(), store.SessionFilter{ProjectID: p.ID, Role: store.RoleWorker, Kind: store.KindManaged, Live: true}); err != nil || live != 2 {
		t.Fatalf("live workers = %d, %v", live, err)
	}
}

// A hold that ends beyond the queue's 24 hours refuses the launch with the same facts.
func TestTheBudgetGuardRefusesAHoldBeyondTheQueuesLimit(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, coord := guardProject(t, r, map[string]any{"budget_guard": true})
	reset := r.reading(alpha.id, "claude", 95, 72*time.Hour)
	for _, in := range []protocol.LabLaunch{worker(""), queueInput()} {
		_, err := alpha.launch(coord.LaneID, in)
		var refused *protocol.Error
		if codeOf(err) != protocol.CodeLimitReached || !strings.Contains(err.Error(), "beyond the queue's 24 hours") {
			t.Fatalf("launch = %v", err)
		}
		if asRefusal(err, &refused); len(refused.Detail.Blocks) != 1 || refused.Detail.Blocks[0].Code != protocol.BlockSubscriptionPace || refused.Detail.Blocks[0].ResetsAt != reset || refused.Detail.Blocks[0].Until != reset {
			t.Fatalf("blocks = %+v", refused.Detail.Blocks)
		}
	}
	if entries, _ := r.st.ListLaunchQueue(t.Context(), p.ID, ""); len(entries) != 0 {
		t.Fatalf("queued %d", len(entries))
	}
}

// A launch placed automatically skips the machines the guard holds; when it holds every one, the launch is refused,
// not queued, whether it asked to queue or not, as any placement that finds no machine is (coordinators.md, "Budget
// guard"). The same launch on the named machine is queued.
func TestTheBudgetGuardRefusesAnAutoPlacementWhenItHoldsEveryMachine(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, coord := guardProject(t, r, map[string]any{"budget_guard": true})
	r.reading(alpha.id, "claude", 95, 2*time.Hour)
	for _, in := range []protocol.LabLaunch{worker(""), queueInput()} {
		in.Machine = "auto"
		reply, err := alpha.launch(coord.LaneID, in)
		if codeOf(err) != protocol.CodeLimitReached || !strings.Contains(err.Error(), "no machine can take the worker now") || reply.Queued {
			t.Fatalf("auto launch with every machine held = %+v, %v", reply, err)
		}
	}
	if entries, _ := r.st.ListLaunchQueue(t.Context(), p.ID, ""); len(entries) != 0 {
		t.Fatalf("an automatic placement queued %d", len(entries))
	}
	if held, err := alpha.launch(coord.LaneID, worker("")); err != nil || !held.Queued {
		t.Fatalf("the launch on the named machine = %+v, %v; want it queued", held, err)
	}
}

// Past soft, and ahead of pace with pace on, the guard holds only deferrable launches: an item of priority 2 to 4.
// Priorities 0 and 1, an item of no known priority and a launch for no item go ahead.
func TestTheBudgetGuardHoldsDeferrableWorkPastSoftAndAheadOfPace(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour), coordinators.WithWork(priorities{"E-1": 3, "E-2": 1}))
	_, alpha, coord := guardProject(t, r, map[string]any{"budget_guard": true})
	r.reading(alpha.id, "claude", 75, 24*time.Hour) // past soft; on an even week use would be at 86%
	for _, issue := range []string{"E-2", "E-9", ""} {
		if reply, err := alpha.launch(coord.LaneID, worker(issue)); err != nil || reply.Queued || reply.LaneID == "" {
			t.Fatalf("%q past soft = %+v, %v; want a launch", issue, reply, err)
		}
	}
	held, err := alpha.launch(coord.LaneID, worker("E-1"))
	if err != nil || !held.Queued || !strings.Contains(held.Reasons[0].Message, "past the soft threshold of 70%, and its item E-1 has priority 3") {
		t.Fatalf("E-1 past soft = %+v, %v", held, err)
	}
	// 40% an hour into a five-hour window is ahead of pace (20% even, plus 10): soft, while pace is on. A hold for
	// pace alone ends when even use reaches 30%, 30 minutes on, not at the window's reset 4 hours on.
	r.clock.Advance(time.Minute)
	r.reading(alpha.id, "claude", 10, 24*time.Hour)
	reset := r.readingOf(alpha.id, "claude", "five_hour", 300, 40, 4*time.Hour)
	ahead, err := alpha.launch(coord.LaneID, worker("E-1"))
	if err != nil || !ahead.Queued || !strings.Contains(ahead.Reasons[0].Message, "ahead of pace (even use is 20%") {
		t.Fatalf("E-1 ahead of pace = %+v, %v", ahead, err)
	}
	if why := ahead.Reasons[0]; why.ResetsAt != reset || why.Until != r.clock.Now().Add(30*time.Minute).UnixMilli() ||
		ahead.ExpiresAt != r.clock.Now().Add(31*time.Minute).UnixMilli() {
		t.Fatalf("pace hold = %+v, expires %d", why, ahead.ExpiresAt)
	}
	if got := r.do(http.MethodPatch, "/v1/projects/queue", map[string]any{"economy": map[string]any{"pace": false}}); got.status != http.StatusOK {
		t.Fatalf("pace off: %d %s", got.status, got.body)
	}
	if reply, err := alpha.launch(coord.LaneID, worker("E-1")); err != nil || reply.Queued {
		t.Fatalf("E-1 with pace off = %+v, %v; want a launch", reply, err)
	}
}

// With a daily cap, the project's estimate of the day at the cap queues coordinator launches until midnight.
func TestTheBudgetGuardsDailySpendCap(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, coord := guardProject(t, r, map[string]any{"budget_guard": true, "daily_spend_cap_usd": 5})
	if reply, err := alpha.launch(coord.LaneID, worker("")); err != nil || reply.Queued {
		t.Fatalf("under the cap = %+v, %v", reply, err)
	}
	slot := r.clock.Now().UnixMilli() / 900000 * 900000
	if err := r.st.RawExec(t.Context(), `INSERT INTO usage_slot (machine_id, provider, provider_session_id, model, project_id,
  slot_at, from_ms, to_ms, input_tokens, cost_usd, updated_at) VALUES ($1, 'claude', 'psid-1', 'claude-opus-5-5', $2, $3, $3, $4, 100, 6, $3)`,
		alpha.id, p.ID, slot, slot+900000); err != nil {
		t.Fatal(err)
	}
	settings, err := r.st.GetSettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	now := r.clock.Now().In(settings.Location())
	midnight := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location()).UnixMilli()
	held, err := alpha.launch(coord.LaneID, worker(""))
	if err != nil || !held.Queued || held.Reasons[0].Code != protocol.BlockDailySpendCap || held.Reasons[0].Until != midnight || held.Reasons[0].ResetsAt != 0 {
		t.Fatalf("past the cap = %+v, %v", held, err)
	}
}

// The guard sends one operational notification per project, window, reset period and threshold.
func TestTheBudgetGuardNotifiesOncePerCrossing(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, _ := guardProject(t, r, map[string]any{"budget_guard": true})
	if err := r.st.SaveNotificationDestination(t.Context(), store.NotificationDestination{ID: r.st.NewID(), Provider: "webhook", Label: "Example bridge",
		Enabled: true, Primary: true, Secret: "encrypted configuration"}, false, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	if err := r.st.SetNotificationRule(t.Context(), p.ID, &store.NotificationRule{Kinds: []string{"notice"}}, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	jobs := func() map[string]int {
		t.Helper()
		due, err := r.st.DueNotificationJobs(t.Context(), r.clock.Now().UnixMilli()+time.Hour.Milliseconds())
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]int{}
		for _, j := range due {
			out[j.Transition]++
		}
		return out
	}
	notice := func() {
		t.Helper()
		projects, err := r.st.ListProjects(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		if err := coordinators.NoticeGuardWindows(t.Context(), r.coord, projects); err != nil {
			t.Fatal(err)
		}
		r.clock.Advance(time.Minute)
	}
	r.reading(alpha.id, "claude", 50, 24*time.Hour)
	notice()
	if got := jobs(); len(got) != 0 {
		t.Fatalf("under soft: %v", got)
	}
	r.reading(alpha.id, "claude", 75, 24*time.Hour)
	notice()
	notice()
	r.reading(alpha.id, "claude", 95, 24*time.Hour)
	notice()
	notice()
	if got := jobs(); got[store.NoticeBudgetSoft] != 1 || got[store.NoticeBudgetHard] != 1 || len(got) != 2 {
		t.Fatalf("jobs = %v, want one soft and one hard", got)
	}
	// The radar's Needs attention reads the window the guard flags, at its level.
	var flagged struct {
		Alerts []coordinators.GuardAlertView `json:"alerts"`
	}
	r.do(http.MethodGet, "/v1/budget-guard", nil).json(t, &flagged)
	if len(flagged.Alerts) != 1 || flagged.Alerts[0].Level != "hard" || flagged.Alerts[0].Machine != "alpha" || flagged.Alerts[0].UsedPct != 95 ||
		flagged.Alerts[0].EvenPct == nil || len(flagged.Alerts[0].Projects) != 1 {
		t.Fatalf("alerts = %+v", flagged.Alerts)
	}
	// A restarted console remembers nothing in memory, and the store still sends nothing twice.
	coordinators.ForgetGuardNotices(r.coord)
	notice()
	if got := jobs(); got[store.NoticeBudgetSoft] != 1 || got[store.NoticeBudgetHard] != 1 {
		t.Fatalf("after a restart, jobs = %v", got)
	}
}

// With provider_by_headroom, a role whose provider is random runs on the provider furthest behind pace; with the
// guard off the choice stays random.
func TestTheBudgetGuardPicksTheProviderBehindPace(t *testing.T) {
	for _, tc := range []struct {
		name          string
		guard         bool
		claude, codex float64
		want          string
	}{
		{"claude behind", true, 50, 80, "claude"},
		{"codex behind", true, 80, 50, "codex"},
		{"guard off", false, 50, 80, "codex"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, coordinators.WithTick(time.Hour), coordinators.WithRoleRandomSource(func(int) int { return 1 }))
			alpha := r.machine("alpha", protocol.FeatureRoles)
			roleProject(r, "example", "autonomous", nil)
			if tc.guard {
				if got := r.do(http.MethodPatch, "/v1/projects/example", map[string]any{"economy": map[string]any{"budget_guard": true, "soft_pct": 95, "hard_pct": 99, "pace": false}}); got.status != http.StatusOK {
					t.Fatalf("economy: %d %s", got.status, got.body)
				}
			}
			r.reading(alpha.id, "claude", tc.claude, 24*time.Hour)
			r.reading(alpha.id, "codex", tc.codex, 24*time.Hour)
			r.role("example", map[string]any{"slug": "planner", "name": "Planner", "lifecycle": "standing", "home": "example", "provider": "random"})
			got := r.do(http.MethodPost, "/v1/projects/example/roles/planner/start", nil)
			if got.status != http.StatusCreated {
				t.Fatalf("start = %d %s", got.status, got.body)
			}
			var started struct {
				LaneID string `json:"lane_id"`
			}
			got.json(t, &started)
			if s := r.inPane(started.LaneID, 40); s.Provider != tc.want {
				t.Fatalf("provider %s, want %s", s.Provider, tc.want)
			}
		})
	}
}

func asRefusal(err error, into **protocol.Error) bool {
	*into = &protocol.Error{}
	return errors.As(err, into)
}

// A relaunch takes no queue, so one the guard holds is refused, and its message says so rather than promising a wait.
func TestTheBudgetGuardRefusesAHeldRelaunch(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, coord := guardProject(t, r, map[string]any{"budget_guard": true})
	launched, err := alpha.launch(coord.LaneID, worker(""))
	if err != nil || launched.Queued {
		t.Fatalf("launch = %+v, %v", launched, err)
	}
	ended := r.endWith(launched, "")
	r.reading(alpha.id, "claude", 95, 2*time.Hour)
	_, err = alpha.relaunch(coord.LaneID, protocol.LabRelaunch{LaneID: ended.LaneID})
	if codeOf(err) != protocol.CodeLimitReached || !strings.Contains(err.Error(), "the hold ends in 2h0m0s, and this launch is refused, not queued") ||
		strings.Contains(err.Error(), "waits") {
		t.Fatalf("held relaunch = %v", err)
	}
	if entries, _ := r.st.ListLaunchQueue(t.Context(), p.ID, ""); len(entries) != 0 {
		t.Fatalf("a relaunch queued %d entries", len(entries))
	}
}

// guardRoleProject is an autonomous project on alpha with its coordinator, the budget guard on, and an on-demand
// reviewer role whose machine the coordinator leaves to the console (machine_choice: choose).
func guardRoleProject(t *testing.T, r *rig, economy map[string]any) (coordinators.ProjectView, *machine, store.Session) {
	t.Helper()
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "example", "autonomous", map[string]any{"launches_per_hour": 0})
	if got := r.do(http.MethodPatch, "/v1/projects/example", map[string]any{"economy": economy}); got.status != http.StatusOK {
		t.Fatalf("economy: %d %s", got.status, got.body)
	}
	r.role("example", map[string]any{"slug": "reviewer", "name": "Reviewer", "lifecycle": "on_demand", "home": "example", "machine_choice": "choose", "max_sessions": 5})
	return p, alpha, r.coordinator(alpha, p.ID)
}

// A coordinator's launch of a role whose machine the console chooses is queued when the guard holds every machine,
// as any held coordinator launch is, not refused.
func TestTheBudgetGuardQueuesAChosenRoleLaunch(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, coord := guardRoleProject(t, r, map[string]any{"budget_guard": true})
	reset := r.reading(alpha.id, "claude", 95, 2*time.Hour)
	for _, queue := range []bool{false, true} {
		in := protocol.LabLaunch{LaunchID: protocol.NewULID(), Role: "reviewer", Prompt: "Review."}
		if queue {
			in.Queue, in.TTL = true, "1m"
		}
		held, err := alpha.launch(coord.LaneID, in)
		if err != nil || !held.Queued || held.MachineID != alpha.id || len(held.Reasons) != 1 || held.Reasons[0].Code != protocol.BlockSubscriptionPace || held.Reasons[0].Until != reset {
			t.Fatalf("queue %t: held = %+v, %v", queue, held, err)
		}
	}
	if entries, _ := r.st.ListLaunchQueue(t.Context(), p.ID, ""); len(entries) != 2 {
		t.Fatalf("queued %d, want 2", len(entries))
	}
}

// The owner's own role start is bound by none of the guard: neither its thresholds nor its daily cap.
func TestTheBudgetGuardLeavesTheOwnersRoleStartsAlone(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, _ := guardRoleProject(t, r, map[string]any{"budget_guard": true, "soft_pct": 50, "hard_pct": 70, "daily_spend_cap_usd": 1})
	// Past the guard's hard threshold, under the project's ceiling of 80%, and past the day's cap.
	r.reading(alpha.id, "claude", 75, 2*time.Hour)
	slot := r.clock.Now().UnixMilli() / 900000 * 900000
	if err := r.st.RawExec(t.Context(), `INSERT INTO usage_slot (machine_id, provider, provider_session_id, model, project_id,
  slot_at, from_ms, to_ms, input_tokens, cost_usd, updated_at) VALUES ($1, 'claude', 'psid-1', 'claude-opus-5-5', $2, $3, $3, $4, 100, 6, $3)`,
		alpha.id, p.ID, slot, slot+900000); err != nil {
		t.Fatal(err)
	}
	if got := r.do(http.MethodPost, "/v1/projects/example/roles/reviewer/start", map[string]any{}); got.status != http.StatusCreated {
		t.Fatalf("the owner's start = %d %s", got.status, got.body)
	}
}

// A recheck that finds the hold ending later moves the entry's expiry with it: rising use puts a pace hold's end off.
func TestTheBudgetGuardMovesAQueuedExpiryWithItsHold(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour), coordinators.WithWork(priorities{"E-1": 3}))
	_, alpha, coord := guardProject(t, r, map[string]any{"budget_guard": true})
	// 40% an hour into a five-hour window: ahead of pace until even use reaches 30%, 30 minutes on.
	reset := r.readingOf(alpha.id, "claude", "five_hour", 300, 40, 4*time.Hour)
	held, err := alpha.launch(coord.LaneID, worker("E-1"))
	if err != nil || !held.Queued || held.ExpiresAt != r.clock.Now().Add(31*time.Minute).UnixMilli() {
		t.Fatalf("held = %+v, %v", held, err)
	}
	// Use rises to 60%: even use reaches 50% 2.5 hours into the window, 1.5 hours from the first reading.
	r.clock.Advance(time.Minute)
	r.readingOf(alpha.id, "claude", "five_hour", 300, 60, time.Duration(reset-r.clock.Now().UnixMilli())*time.Millisecond)
	coordinators.RunLaunchQueue(t.Context(), r.coord)
	entry, err := r.st.GetQueuedLaunch(t.Context(), held.QueueID)
	until := reset - 150*time.Minute.Milliseconds()
	if err != nil || entry.State != "queued" || entry.ExpiresAt != until+time.Minute.Milliseconds() {
		t.Fatalf("after use rose = %+v, %v; want it to expire at %d", entry, err, until+time.Minute.Milliseconds())
	}
	// Past the first expiry the entry is still queued, waiting for the later end.
	r.clock.Advance(45 * time.Minute)
	coordinators.RunLaunchQueue(t.Context(), r.coord)
	if entry, err := r.st.GetQueuedLaunch(t.Context(), held.QueueID); err != nil || entry.State != "queued" {
		t.Fatalf("past the first expiry = %+v, %v", entry, err)
	}
}

// A launch the guard queued on its own is repeated by a retry that asks to queue, whatever TTL it names.
func TestTheBudgetGuardsRetryThatAsksToQueueRepeatsIt(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	_, alpha, coord := guardProject(t, r, map[string]any{"budget_guard": true})
	r.reading(alpha.id, "claude", 95, 2*time.Hour)
	in := worker("")
	held, err := alpha.launch(coord.LaneID, in)
	if err != nil || !held.Queued {
		t.Fatalf("held = %+v, %v", held, err)
	}
	asked := in
	asked.Queue, asked.TTL = true, "5m"
	if again, err := alpha.launch(coord.LaneID, asked); err != nil || again.QueueID != held.QueueID {
		t.Fatalf("a retry that asks to queue = %+v, %v", again, err)
	}
	changed := asked
	changed.Prompt = "Another change"
	if _, err := alpha.launch(coord.LaneID, changed); codeOf(err) != protocol.CodeLaunchIDConflict {
		t.Fatalf("a changed retry = %v", err)
	}
}

// With the guard off, a retry without queue of a launch that asked to queue is answered as without the guard: its
// launch ID is reserved by the queued launch, not repeated by it.
func TestTheBudgetGuardOffLeavesQueuedRetriesAlone(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, coord := queueProject(r, 1)
	if first, err := alpha.launch(coord.LaneID, worker("")); err != nil || first.Queued {
		t.Fatalf("first = %+v, %v", first, err)
	}
	asked := queueInput()
	queued, err := alpha.launch(coord.LaneID, asked)
	if err != nil || !queued.Queued {
		t.Fatalf("queued = %+v, %v", queued, err)
	}
	retry := asked
	retry.Queue, retry.TTL = false, ""
	if reply, err := alpha.launch(coord.LaneID, retry); codeOf(err) != protocol.CodeLaunchIDConflict {
		t.Fatalf("a retry without queue = %+v, %v; want the queued launch to reserve its ID", reply, err)
	}
	if entries, _ := r.st.ListLaunchQueue(t.Context(), p.ID, ""); len(entries) != 1 {
		t.Fatalf("queued %d", len(entries))
	}
}

// Concurrent launch checks of a new module measure a launch's expected cost and read the cache of what they measured
// under its mutex (go test -race). The store's own lock orders these calls, so -race did not catch the earlier read
// of the cache outside the mutex here; the test guards the path.
func TestTheGuardsEstimatesAreReadUnderTheirLock(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, _ := guardProject(t, r, map[string]any{"budget_guard": true})
	project, err := r.st.GetProject(t.Context(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	subscription := "subscription-1"
	reset := r.clock.Now().Add(time.Hour).UnixMilli()
	w := store.ProviderWindow{MachineID: alpha.id, Provider: "claude", WindowName: "weekly", SubscriptionID: &subscription, ResetsAt: &reset}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := coordinators.ExpectedPoints(t.Context(), r.coord, project, w); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}
