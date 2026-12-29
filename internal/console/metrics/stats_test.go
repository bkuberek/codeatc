package metrics_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/metrics"
	"github.com/bkuberek/codeatc/internal/store"
)

// counter is a query-counting hook of the store: it records every statement the console sends.
type counter struct {
	mu   sync.Mutex
	sqls []string
	args [][]any
}

func (c *counter) hook(_ context.Context, sql string, args []any) {
	if strings.Contains(sql, "owner_sessions") {
		return // the owner's sign-in of every route, not the stats'
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sqls = append(c.sqls, sql)
	c.args = append(c.args, args)
}

// reset forgets what was counted.
func (c *counter) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sqls, c.args = nil, nil
}

// count is the number of statements since the last reset.
func (c *counter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.sqls)
}

// find returns the arguments of the first statement since the last reset that contains text.
func (c *counter) find(text string) ([]any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, sql := range c.sqls {
		if strings.Contains(sql, text) {
			return c.args[i], true
		}
	}
	return nil, false
}

// age moves the clock past days of the machine's life, so a range is not cut at its creation, and signs in again.
func (r *rig) age(d time.Duration) {
	r.clock.Advance(d)
	r.owner = r.newBrowser().signIn()
}

func newCountedRig(t *testing.T) (*rig, *counter) {
	t.Helper()
	c := &counter{}
	return newRig(t, store.WithQueryHook(c.hook)), c
}

func (r *rig) newProject(slug string) store.Project {
	r.t.Helper()
	p, err := r.st.CreateProject(r.ctx(), store.NewProject{
		Slug: slug, Name: slug, Repositories: []store.NewRepository{{Slug: slug, RepoURL: "git@github.com:example/" + slug + ".git"}},
	}, ownerLogin)
	if err != nil {
		r.t.Fatal(err)
	}
	return p
}

func (r *rig) minute(project string, at time.Time, tokens int64, cost *float64) {
	r.t.Helper()
	u := store.UsageMinute{
		MachineID: r.machine.ID, Provider: store.ProviderClaude, ProviderSessionID: "s", Model: "opus",
		MinuteAt: at.Truncate(time.Minute).UnixMilli(), InputTokens: tokens, CostUSD: cost,
	}
	if project != "" {
		u.ProjectID = &project
	}
	if err := r.st.AddUsageMinute(r.ctx(), u); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) stats(path string) metrics.StatsAnswer {
	r.t.Helper()
	var out metrics.StatsAnswer
	r.owner.getJSON(path, &out)
	return out
}

// pointsOf sums a series list's points by time.
func pointsOf(series []metrics.StatSeries) map[int64]float64 {
	out := map[int64]float64{}
	for _, s := range series {
		for _, p := range s.Points {
			if p.V != nil {
				out[p.T] += *p.V
			}
		}
	}
	return out
}

// The machine and project routes answer their shape for a name or an ID and a slug or an ID, refuse another range
// or step, and know no other machine or project.
func TestTheStatsRoutesAnswerAndRefuse(t *testing.T) {
	r := newRig(t)
	r.join("beta")
	r.age(3 * time.Hour)
	p := r.newProject("codeatc")
	r.minute(p.Slug, r.clock.Now().Add(-2*time.Hour), 1000, new(0.5))
	r.minute("", r.clock.Now().Add(-90*time.Minute), 7, nil)
	lane, _, err := r.st.CreateLaunch(r.ctx(), store.LaunchRequest{
		LaunchID: r.st.NewID(), MachineID: r.machine.ID, ProjectID: p.ID, Provider: store.ProviderClaude,
		Role: store.RoleWorker, Spec: json.RawMessage(`{}`), RequestedBy: store.OwnerActor(ownerLogin),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.st.EndSession(r.ctx(), lane.LaneID, store.EndParams{Reason: store.EndLaunchFailed}); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(time.Minute)

	for _, ref := range []string{"beta", r.machine.ID} {
		got := r.stats(metrics.PathStatsMachines + ref + "?range=24h")
		if got.Scope.Kind != "machine" || got.Scope.ID != r.machine.ID || got.Scope.Name != "beta" || got.Step != "1h" ||
			got.StepMs != store.StepHour || got.Zone != "Europe/Paris" || got.Reachability == nil || got.Approvals != nil {
			t.Fatalf("machine %s = %+v", ref, got)
		}
		if got.Usage.Totals.TotalTokens != 1007 || got.Usage.Totals.CostUSD == nil || *got.Usage.Totals.CostUSD != 0.5 ||
			len(got.Usage.ByProvider) != 1 || got.Usage.ByProvider[0].Label != "Claude Code" {
			t.Errorf("machine usage = %+v", got.Usage)
		}
		if got.Launches.Total != 1 || got.Launches.Failed != 1 || got.Sessions.Ended != 1 || got.Sessions.ByEndReason["launch_failed"] != 1 ||
			len(got.Sessions.Recent) != 1 || got.Sessions.Recent[0].Handle == "" {
			t.Errorf("machine sessions and launches = %+v %+v", got.Sessions, got.Launches)
		}
		if got.Reachability.ConnectedSince == nil || got.Reachability.ReachablePct != 100 {
			t.Errorf("reachability = %+v", got.Reachability)
		}
	}
	for _, ref := range []string{"codeatc", p.ID} {
		got := r.stats(metrics.PathStatsProjects + ref)
		if got.Scope.Kind != "project" || got.Scope.Slug != "codeatc" || got.Range != "7d" || got.Step != "1d" ||
			got.Approvals == nil || got.Requests == nil || got.Schedules == nil || got.Reachability != nil {
			t.Fatalf("project %s = %+v", ref, got)
		}
		if got.Usage.Totals.TotalTokens != 1000 || len(got.Usage.ByMachine) != 1 || got.Usage.ByMachine[0].Machine != "beta" ||
			len(got.Usage.Tokens) != 1 || got.Usage.Tokens[0].Label != "beta" || got.Usage.Cost[0].Key != "claude" {
			t.Errorf("project usage = %+v", got.Usage)
		}
		if got.Launches.LastHourWorkerLaunches == nil || *got.Launches.LastHourWorkerLaunches != 1 ||
			got.Launches.LaunchesPerHour == nil || got.Approvals.DecideMsMedian != nil {
			t.Errorf("project launches = %+v, approvals = %+v", got.Launches, got.Approvals)
		}
	}
	// The JSON is the spec's: a point is [t, value], an estimate with no price is null.
	raw := r.owner.get(metrics.PathStatsMachines + "beta?range=24h").Body
	if !strings.Contains(string(raw), `"points":[[`) || !strings.Contains(string(raw), `"rolled_through":`) {
		t.Errorf("the answer = %s", raw)
	}

	for path, want := range map[string]int{
		metrics.PathStatsMachines + "beta?range=1y":            http.StatusBadRequest,
		metrics.PathStatsProjects + "codeatc?range=6h":         http.StatusBadRequest,
		metrics.PathStatsMachines + "nope":                     http.StatusNotFound,
		metrics.PathStatsProjects + "nope":                     http.StatusNotFound,
		metrics.PathStatsMachines + "beta/resources?step=2m":   http.StatusBadRequest,
		metrics.PathStatsMachines + "nope/resources":           http.StatusNotFound,
		metrics.PathStatsMachines + "beta/resources?step=1m":   http.StatusOK,
		metrics.PathStatsProjects + p.ID + "?range=30d":        http.StatusOK,
		metrics.PathStatsMachines + r.machine.ID + "?range=7d": http.StatusOK,
	} {
		if got := r.owner.get(path); got.StatusCode != want {
			t.Errorf("GET %s = %d, want %d: %s", path, got.StatusCode, want, got.Body)
		}
	}
	anonymous := r.newBrowser()
	if got := anonymous.get(metrics.PathStatsMachines + "beta"); got.StatusCode == http.StatusOK {
		t.Error("the stats answered without the owner's session")
	}
}

// A daily range reads the days the rollup finished from the daily table and the time since from usage_minute, and
// the two parts add up to the minute rows while both still exist.
func TestADailyRangeSplitsAtRolledThrough(t *testing.T) {
	r, c := newCountedRig(t)
	r.join("beta")
	r.age(5 * 24 * time.Hour)
	p := r.newProject("codeatc")
	paris, _ := time.LoadLocation("Europe/Paris")
	now := r.clock.Now()
	var want int64
	for d := 3; d >= 0; d-- {
		at := time.Date(now.In(paris).Year(), now.In(paris).Month(), now.In(paris).Day()-d, 0, 20, 0, 0, paris)
		r.minute(p.Slug, at, int64(100*(d+1)), new(1.0))
		want += int64(100 * (d + 1))
	}
	if _, err := r.st.RollupUsageDaily(r.ctx()); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(2 * time.Hour)
	r.minute(p.Slug, r.clock.Now().Add(-time.Minute), 5, nil)
	want += 5
	rolled := store.DayStart(now, "Europe/Paris")

	c.reset()
	got := r.stats(metrics.PathStatsMachines + "beta?range=7d")
	if got.Usage.RolledThrough != rolled || got.Usage.Totals.TotalTokens != want {
		t.Fatalf("rolled through %d (want %d), tokens %d (want %d)", got.Usage.RolledThrough, rolled, got.Usage.Totals.TotalTokens, want)
	}
	if _, ok := c.find("JOIN usage_slot s ON"); !ok {
		t.Error("the daily range did not sum UTC slots")
	}
	if _, ok := c.find("FROM usage_minute WHERE"); ok {
		t.Error("the daily range read raw minutes")
	}
	points := pointsOf(got.Usage.Tokens)
	if len(points) != 4 || points[rolled] != 105 || points[store.DayStart(now.AddDate(0, 0, -3), "Europe/Paris")] != 400 {
		t.Errorf("daily points = %v", points)
	}
	// The project panel splits the same way, on usage_daily_project.
	c.reset()
	proj := r.stats(metrics.PathStatsProjects + "codeatc?range=30d")
	if proj.Usage.Totals.TotalTokens != want {
		t.Errorf("project tokens = %d, want %d", proj.Usage.Totals.TotalTokens, want)
	}
	if _, ok := c.find("JOIN usage_slot s ON"); !ok {
		t.Error("the project panel did not read UTC slots")
	}
	if proj.Usage.Cost[0].Points[len(proj.Usage.Cost[0].Points)-1].V == nil {
		t.Error("today's estimate is null though a minute of it has one")
	}
}

// The console keeps an answer 60 seconds per scope and range: a second request within a minute runs no query,
// another range runs its own, and after the minute it runs again. A cold machine answer is the lookup and the 7 or 8
// queries of metrics.md; a project answer the two lookups and 9 or 10.
func TestTheStatsCacheBoundsTheQueries(t *testing.T) {
	r, c := newCountedRig(t)
	r.join("beta")
	r.age(2 * 24 * time.Hour)
	p := r.newProject("codeatc")
	if _, err := r.st.CreateSchedule(r.ctx(), store.NewSchedule{Name: "nightly", Cron: "0 3 * * *",
		Action: json.RawMessage(`{"kind":"launch","project":"` + p.ID + `","machine":"` + r.machine.ID + `","provider":"claude","prompt":"x"}`)},
		nil, store.OwnerActor(ownerLogin)); err != nil {
		t.Fatal(err)
	}
	r.minute(p.Slug, r.clock.Now().Add(-time.Hour), 10, nil)
	if _, err := r.st.RollupUsageDaily(r.ctx()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.RolledThrough(r.ctx()); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		path string
		want int
	}{
		{metrics.PathStatsMachines + "beta?range=24h", 1 + 8},
		{metrics.PathStatsMachines + "beta?range=7d", 1 + 10},
		{metrics.PathStatsProjects + "codeatc?range=24h", 2 + 10},
		{metrics.PathStatsProjects + "codeatc?range=30d", 2 + 12},
	} {
		c.reset()
		r.stats(tc.path)
		if n := c.count(); n != tc.want {
			t.Errorf("%s ran %d statements, want %d: %q", tc.path, n, tc.want, c.sqls)
		}
		c.reset()
		for range 5 {
			r.stats(tc.path)
		}
		if n := c.count(); n != 0 {
			t.Errorf("%s within a minute ran %d statements", tc.path, n)
		}
	}
	// Concurrent requests for one key run it once.
	r.clock.Advance(61 * time.Second)
	r.owner = r.newBrowser().signIn()
	c.reset()
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() { r.owner.get(metrics.PathStatsMachines + "beta?range=24h") })
	}
	wg.Wait()
	if n := c.count(); n != 1+8 {
		t.Errorf("six concurrent requests after the minute ran %d statements, want 9", n)
	}
}

// The resource ring answers from memory: the heartbeats fill it, and a request by the machine's ID reads nothing.
func TestTheResourcesRouteAnswersFromTheRing(t *testing.T) {
	r, c := newCountedRig(t)
	r.join("beta")
	r.clock.Advance(time.Second)
	for i := range 3 {
		rep := report()
		rep.Machine.Load1 = float64(i + 1)
		rep.Machine.MemoryAvailableBytes = int64(40-i) << 30
		cpu, swapTotal, swapUsed, cpuPressure := float64(10*(i+1)), int64(8<<30), int64(1<<30), float64(i)+0.5
		rep.Machine.CPUUsedPct, rep.Machine.SwapTotalBytes, rep.Machine.SwapUsedBytes = &cpu, &swapTotal, &swapUsed
		rep.Machine.CPUPressureSomeAvg60 = &cpuPressure
		r.beat(rep)
		r.clock.Advance(20 * time.Second)
	}
	r.clock.Advance(time.Minute)
	r.beat(report())
	c.reset()
	var got metrics.ResourcesAnswer
	r.owner.getJSON(metrics.PathStatsMachines+r.machine.ID+"/resources?step=1m", &got)
	if c.count() != 0 {
		t.Errorf("the resources of a machine with samples ran %q", c.sqls)
	}
	if len(got.T) != 2 || got.Since == nil || *got.Since != got.T[0] || got.Load1[0] != 3 || got.Load1Max[0] != 3 ||
		got.MemoryAvailableMinBytes[0] != 38<<30 || got.Cores[0] != 8 || got.SessionsRunningMax[0] != 1 ||
		got.MemoryFloorBytes == 0 || got.KeptMs != store.RingKeptMs || got.StepMs != store.StepMinute || got.ConsoleStartedAt != t0.UnixMilli() {
		t.Fatalf("resources = %+v", got)
	}
	// The seven columns of machine health are as long as t, and null where a sample lacks the reading: the first
	// minute had them, the second (a report without readings) did not.
	var columns map[string]any
	r.owner.getJSON(metrics.PathStatsMachines+r.machine.ID+"/resources?step=1m", &columns)
	for _, name := range []string{"cpu_used_pct", "cpu_used_pct_max", "swap_total_bytes", "swap_used_bytes",
		"cpu_pressure_some_avg60_max", "memory_pressure_some_avg60_max", "io_pressure_some_avg60_max"} {
		column, ok := columns[name].([]any)
		if !ok || len(column) != len(got.T) {
			t.Fatalf("column %s = %v, want %d elements", name, column, len(got.T))
		}
		wantFirst := name != "memory_pressure_some_avg60_max" && name != "io_pressure_some_avg60_max"
		if (column[0] != nil) != wantFirst || column[1] != nil {
			t.Errorf("column %s = %v: the first minute has it only when the reports did, the second never", name, column)
		}
	}
	if got.CPUUsedPct[0] == nil || *got.CPUUsedPct[0] != 30 || *got.CPUUsedPctMax[0] != 30 || *got.SwapUsedBytes[0] != 1<<30 ||
		*got.CPUPressureSomeAvg60Max[0] != 2.5 {
		t.Errorf("readings = cpu %v swap %v pressure %v", got.CPUUsedPct[0], got.SwapUsedBytes[0], got.CPUPressureSomeAvg60Max[0])
	}
	var five metrics.ResourcesAnswer
	r.owner.getJSON(metrics.PathStatsMachines+"beta/resources", &five)
	if five.StepMs != store.Step5Min || len(five.T) != 1 || five.Load1Max[0] != 3 {
		t.Fatalf("five-minute resources = %+v", five)
	}

	// A revoked machine has none.
	if err := r.st.RevokeMachine(r.ctx(), r.machine.ID, ownerLogin); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(61 * time.Second)
	r.owner = r.newBrowser().signIn()
	var revoked metrics.ResourcesAnswer
	r.owner.getJSON(metrics.PathStatsMachines+r.machine.ID+"/resources", &revoked)
	if len(revoked.T) != 0 || revoked.Since != nil {
		t.Fatalf("a revoked machine's resources = %+v", revoked)
	}
}

// A machine's health is evaluated from memory: the machine list runs the same statements whether the machine has a
// report and a ring or not.
func TestTheMachineListRunsNoQueryForHealth(t *testing.T) {
	r, c := newCountedRig(t)
	r.join("beta")
	p := r.newProject("example")
	if _, err := r.st.UpdateProject(r.ctx(), p.ID, store.ProjectUpdate{CoordinatorMachineID: &r.machine.ID}, ownerLogin); err != nil {
		t.Fatal(err)
	}
	listed := func() int {
		t.Helper()
		c.reset()
		var list struct {
			Machines []struct {
				Health struct {
					State string `json:"state"`
				} `json:"health"`
			} `json:"machines"`
		}
		r.owner.getJSON("/v1/machines", &list)
		if len(list.Machines) != 1 || list.Machines[0].Health.State == "" {
			t.Fatalf("machines = %+v", list)
		}
		return c.count()
	}
	before := listed()
	for range 3 {
		rep := report()
		cpu := 20.0
		rep.Machine.CPUUsedPct = &cpu
		r.beat(rep)
		r.clock.Advance(time.Minute)
	}
	r.beat(report())
	if after := listed(); after != before {
		t.Errorf("the machine list ran %d statements with a ring and %d without", after, before)
	}
}
