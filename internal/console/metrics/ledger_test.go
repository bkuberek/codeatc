package metrics_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/metrics"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// ledgerAnswer is the answer of GET /v1/usage/tasks.
type ledgerAnswer struct {
	From     int64                       `json:"from"`
	To       int64                       `json:"to"`
	Estimate string                      `json:"estimate"`
	Projects []metrics.ProjectLedgerView `json:"projects"`
	Tasks    []metrics.TaskView          `json:"tasks"`
	Windows  []metrics.WindowRateView    `json:"windows"`
}

// ledgerSession is one session row the ledger test seeds.
type ledgerSession struct {
	lane, handle, role, state, issue, forLane, workState, branch string
	started, ended, workAt                                       time.Time
}

func (r *rig) exec(query string, args ...any) {
	r.t.Helper()
	if err := r.st.RawExec(r.ctx(), query, args...); err != nil {
		r.t.Fatalf("%v\n%s", err, query)
	}
}

func (r *rig) seedLedgerSession(projectID string, s ledgerSession) {
	r.t.Helper()
	millis := func(t time.Time) any {
		if t.IsZero() {
			return nil
		}
		return t.UnixMilli()
	}
	text := func(v string) any {
		if v == "" {
			return nil
		}
		return v
	}
	launch := map[string]any{}
	if s.forLane != "" {
		launch["for_lane"] = s.forLane
	}
	if s.branch != "" {
		launch["worktree"] = map[string]string{"branch": s.branch}
	}
	spec, err := json.Marshal(launch)
	if err != nil {
		r.t.Fatal(err)
	}
	endReason := any(nil)
	if s.state == "ended" {
		endReason = "stopped"
	}
	r.exec(`INSERT INTO sessions (lane_id, handle, handle_set_at, machine_id, project_id, provider, kind, role, state,
  state_at, generation, issue_ref, launch_spec, work_state, work_at, started_at, ended_at, end_reason, model, effort,
  created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, 'claude', 'managed', $6, $7, $3, 1, $8, $9::jsonb, $10, $11, $3, $12, $13,
  'claude-opus-5-5', 'high', $3, $3)`,
		s.lane, s.handle, s.started.UnixMilli(), r.machine.ID, projectID, s.role, s.state, text(s.issue), string(spec),
		text(s.workState), millis(s.workAt), millis(s.ended), endReason)
}

func (r *rig) seedUsage(lane, projectID string, at time.Time, tokens int64, cost *float64, subscription string) {
	r.t.Helper()
	sub := any(nil)
	if subscription != "" {
		sub = subscription
	}
	r.exec(`INSERT INTO session_usage (lane_id, generation, taken_at, provider, machine_id, project_id, model,
  input_tokens, output_tokens, cache_read_tokens, cache_creation_tokens, cost_usd, source, subscription_id)
VALUES ($1, 1, $2, 'claude', $3, $4, 'claude-opus-5-5', $5, 0, 0, 0, $6, 'transcript', $7)`,
		lane, at.UnixMilli(), r.machine.ID, projectID, tokens, cost, sub)
}

func (r *rig) seedMessage(id, to, fromKind, fromID, kind, state, noticeKind string, seq int, at time.Time) {
	r.t.Helper()
	r.exec(`INSERT INTO messages (id, address, to_lane_id, to_generation, thread_id, from_kind, from_id, sender_seq,
  kind, body, created_at, stale_at, expires_at, state, updated_at, notice_kind)
VALUES ($1, $2, $3, 1, $1, $4, $5, $6, $7, 'a message', $8, $8, $8, $9, $8, $10)`,
		id, "lane:"+to, to, fromKind, fromID, seq, kind, at.UnixMilli(), state, noticeKind)
}

func cost(v float64) *float64 { return &v }

// TestTheLedgerSumsTasksCoordinatorsWakesAndWindowPoints seeds a project's sessions, counters, messages, window
// readings and slots as the console would have stored them, and reads the three routes of the ledger
// (metrics.md, "Spend per task").
func TestTheLedgerSumsTasksCoordinatorsWakesAndWindowPoints(t *testing.T) {
	r := newRig(t)
	r.join("alpha")
	p := r.newProject("example")
	day := 24 * time.Hour
	r.exec(`INSERT INTO subscriptions (id, provider, name, created_at) VALUES ('sub-a', 'claude', 'Claude subscription 1', $1)`, t0.UnixMilli())

	for _, s := range []ledgerSession{
		{lane: "COORD", handle: "example-coordinator-1", role: "coordinator", state: "idle", started: t0.Add(-9 * day)},
		{lane: "W1", handle: "example-worker-1", role: "worker", state: "ended", issue: "bd-1", workState: "blocked",
			started: t0.Add(-2 * day), ended: t0.Add(-2*day + time.Hour), workAt: t0.Add(-2*day + 50*time.Minute)},
		{lane: "W2", handle: "example-worker-2", role: "worker", state: "ended", issue: "bd-1", workState: "in_review",
			started: t0.Add(-day), ended: t0.Add(-day + 2*time.Hour), workAt: t0.Add(-day + time.Hour)},
		{lane: "REV", handle: "example-reviewer-1", role: "reviewer", state: "ended", forLane: "W2",
			started: t0.Add(-day + 90*time.Minute), ended: t0.Add(-day + 3*time.Hour)},
		{lane: "W3", handle: "example-worker-3", role: "worker", state: "working", issue: "bd-2", started: t0.Add(-3 * time.Hour)},
		{lane: "OLD", handle: "example-worker-4", role: "worker", state: "ended", issue: "bd-3", workState: "done",
			started: t0.Add(-12 * day), ended: t0.Add(-11 * day), workAt: t0.Add(-11 * day)},
	} {
		r.seedLedgerSession(p.ID, s)
	}
	r.seedUsage("W1", p.ID, t0.Add(-2*day+time.Hour), 1000, cost(1), "")
	r.seedUsage("W2", p.ID, t0.Add(-day+2*time.Hour), 2000, cost(2), "sub-a")
	r.seedUsage("REV", p.ID, t0.Add(-day+3*time.Hour), 500, cost(0.5), "")
	// The coordinator's counters before the range (10) do not count; the range takes 13 - 10.
	r.seedUsage("COORD", p.ID, t0.Add(-8*day), 10000, cost(10), "")
	r.exec(`INSERT INTO session_usage (lane_id, generation, taken_at, provider, machine_id, project_id, model,
  input_tokens, cost_usd, source) VALUES ('COORD', 1, $1, 'claude', $2, $3, 'claude-opus-5-5', 13000, 13, 'transcript')`,
		t0.Add(-time.Hour).UnixMilli(), r.machine.ID, p.ID)

	at := t0.Add(-day + 30*time.Minute)
	r.seedMessage("msg-1", "COORD", "owner", ownerLogin, "instruction", "admitted", "", 1, at)
	r.seedMessage("msg-2", "COORD", "session", "W2", "answer", "replied", "", 1, at)
	r.seedMessage("msg-3", "COORD", "session", "W2", "notice", "admitted", "", 2, at)
	r.seedMessage("msg-4", "COORD", "system", "console", "notice", "admitted", "", 1, at)
	r.seedMessage("msg-5", "COORD", "system", "console", "notice", "admitted", "acknowledgement", 2, at)
	r.seedMessage("msg-6", "COORD", "session", "W3", "instruction", "queued", "", 1, at)                    // never reached it
	r.seedMessage("msg-7", "COORD", "owner", ownerLogin, "instruction", "admitted", "", 2, t0.Add(-10*day)) // before the range

	// The weekly window rose from 10% to 16% in one reset period, while the subscription's slots took $3: 2 points a
	// dollar. A period with one reading measures nothing.
	resets := t0.Add(3 * day).UnixMilli()
	for _, reading := range []struct {
		at     time.Time
		used   float64
		resets int64
	}{{t0.Add(-3 * day), 10, resets}, {t0.Add(-2 * day), 13, resets}, {t0.Add(-day), 16, resets}, {t0.Add(-5 * day), 80, resets - 7*day.Milliseconds()}} {
		r.exec(`INSERT INTO provider_windows (subscription_id, provider, window_name, observed_at, machine_id, used_pct,
  resets_at, window_minutes, source) VALUES ('sub-a', 'claude', 'weekly', $1, $2, $3, $4, 10080, 'statusline')`,
			reading.at.UnixMilli(), r.machine.ID, reading.used, reading.resets)
	}
	for i, slot := range []time.Time{t0.Add(-3 * day), t0.Add(-2 * day), t0.Add(-day - time.Hour), t0.Add(-4 * day)} {
		at := slot.UnixMilli() / 900000 * 900000
		r.exec(`INSERT INTO usage_slot (machine_id, provider, provider_session_id, model, subscription_id, lane_id,
  project_id, slot_at, from_ms, to_ms, input_tokens, cost_usd, updated_at)
VALUES ($1, 'claude', $2, 'claude-opus-5-5', 'sub-a', 'W2', 'example', $3, $3, $4, 100, 1, $3)`,
			r.machine.ID, "psid-"+string(rune('a'+i)), at, at+900000)
	}

	var got ledgerAnswer
	r.owner.getJSON(metrics.PathTasks+"?range=7d", &got)
	if got.Estimate != metrics.EstimateLabel || got.To != t0.UnixMilli() || got.From != t0.Add(-7*day).UnixMilli() {
		t.Fatalf("range and label = %d %d %q", got.From, got.To, got.Estimate)
	}
	if len(got.Tasks) != 2 {
		t.Fatalf("tasks = %+v, want bd-1 and bd-2 (bd-3 ended before the range)", got.Tasks)
	}
	tasks := map[string]metrics.TaskView{}
	for _, task := range got.Tasks {
		tasks[task.Item] = task
	}
	one := tasks["bd-1"]
	if one.Outcome != metrics.OutcomeDelivered || one.Report == nil || *one.Report != "in_review" || one.Live {
		t.Errorf("bd-1 outcome = %q report %v live %v, want delivered by the newest report, in_review", one.Outcome, one.Report, one.Live)
	}
	if one.Attempts != 2 || one.Reviews != 1 || one.SameTierRetries != 1 || one.Escalations != 0 {
		t.Errorf("bd-1 attempts %d reviews %d retries %d escalations %d, want 2, 1, 1, 0", one.Attempts, one.Reviews, one.SameTierRetries, one.Escalations)
	}
	if one.CostUSD == nil || *one.CostUSD != 3.5 || one.TotalTokens != 3500 {
		t.Errorf("bd-1 spend = %v, %d tokens, want 3.5 and 3500 (two attempts and the review)", one.CostUSD, one.TotalTokens)
	}
	if len(one.Tiers) != 1 || one.Tiers[0] != "" {
		t.Errorf("bd-1 tiers = %q, want one empty tier until E1", one.Tiers)
	}
	if len(one.WindowPoints) != 1 || one.WindowPoints[0].Points != 4 || one.WindowPoints[0].Window != "weekly" {
		t.Errorf("bd-1 window points = %+v, want 4 of weekly ($2 on sub-a at 2 points a dollar)", one.WindowPoints)
	}
	parts := map[string]string{}
	for _, s := range one.Sessions {
		parts[s.LaneID] = s.Part
	}
	if parts["W1"] != metrics.PartAttempt || parts["W2"] != metrics.PartAttempt || parts["REV"] != metrics.PartReview {
		t.Errorf("bd-1 parts = %v", parts)
	}
	two := tasks["bd-2"]
	if two.Outcome != metrics.OutcomeOpen || !two.Live || two.CostUSD != nil || two.Attempts != 1 {
		t.Errorf("bd-2 = %+v, want open, live, with no estimate", two)
	}

	if len(got.Projects) != 1 {
		t.Fatalf("projects = %+v", got.Projects)
	}
	proj := got.Projects[0]
	if proj.Project != "example" || proj.Tasks != 2 || proj.Delivered != 1 || proj.Attempts != 3 || proj.ReviewRounds != 1 || proj.SameTierRetries != 1 {
		t.Errorf("project = %+v", proj)
	}
	if proj.TaskCostUSD == nil || *proj.TaskCostUSD != 3.5 || proj.CoordinatorCostUSD == nil || *proj.CoordinatorCostUSD != 3 {
		t.Errorf("project spend = tasks %v coordinator %v, want 3.5 and 3", proj.TaskCostUSD, proj.CoordinatorCostUSD)
	}
	if proj.CostPerDelivered == nil || *proj.CostPerDelivered != 6.5 || proj.CoordinatorCostPerDelivered == nil || *proj.CoordinatorCostPerDelivered != 3 {
		t.Errorf("per delivered = %v, coordinator %v, want 6.5 and 3", proj.CostPerDelivered, proj.CoordinatorCostPerDelivered)
	}
	if proj.CoordinatorShare == nil || *proj.CoordinatorShare != 0.4615 {
		t.Errorf("coordinator share = %v, want 0.4615", proj.CoordinatorShare)
	}
	if proj.Wakes != 5 || proj.WakesPerDelivered == nil || *proj.WakesPerDelivered != 5 {
		t.Errorf("wakes = %d, per delivered %v, want 5", proj.Wakes, proj.WakesPerDelivered)
	}
	if len(proj.Coordinators) != 1 || proj.Coordinators[0].TotalTokens != 3000 || proj.Coordinators[0].Wakes != 5 {
		t.Errorf("coordinators = %+v", proj.Coordinators)
	}

	if len(got.Windows) != 1 {
		t.Fatalf("windows = %+v", got.Windows)
	}
	rate := got.Windows[0]
	if rate.SubscriptionID != "sub-a" || rate.SubscriptionName != "Claude subscription 1" || rate.Periods != 1 || rate.Points != 6 || rate.CostUSD != 3 ||
		rate.PointsPerUSD == nil || *rate.PointsPerUSD != 2 {
		t.Errorf("window rate = %+v, want 6 points for $3 in one period", rate)
	}

	var wakes struct {
		Coordinators []metrics.CoordinatorWakesView `json:"coordinators"`
	}
	r.owner.getJSON(metrics.PathWakes+"?range=7d&project=example", &wakes)
	if len(wakes.Coordinators) != 1 {
		t.Fatalf("wakes = %+v", wakes)
	}
	c := wakes.Coordinators[0]
	if c.Total != 5 || c.ByClass[metrics.ClassWake] != 3 || c.ByClass[metrics.ClassDigest] != 1 || c.ByClass[metrics.ClassConsole] != 1 {
		t.Errorf("wakes by class = %d %v, want 5: 3 wake, 1 digest, 1 console", c.Total, c.ByClass)
	}
	names := map[string]int64{}
	for _, s := range c.Senders {
		names[s.Name+"/"+s.MessageKind] += s.Count
	}
	if names["owner/instruction"] != 1 || names["example-worker-2/answer"] != 1 || names["example-worker-2/notice"] != 1 || names["the console/notice"] != 2 {
		t.Errorf("senders = %v", names)
	}

	var points struct {
		Windows []metrics.WindowRateView `json:"windows"`
	}
	r.owner.getJSON(metrics.PathPoints+"?range=7d", &points)
	if len(points.Windows) != 1 || points.Windows[0].PointsPerUSD == nil || *points.Windows[0].PointsPerUSD != 2 {
		t.Errorf("points = %+v", points.Windows)
	}

	// Another project's ledger holds none of these.
	r.newProject("other")
	var other ledgerAnswer
	r.owner.getJSON(metrics.PathTasks+"?range=7d&project=other", &other)
	if len(other.Tasks) != 0 || len(other.Projects) != 0 {
		t.Errorf("other project = %+v", other)
	}
}

func TestTheLedgerRoutesRefuseALongRangeAndAnUnknownProject(t *testing.T) {
	r := newRig(t)
	for _, path := range []string{metrics.PathTasks, metrics.PathWakes, metrics.PathPoints} {
		if got := r.owner.get(path + "?range=31d"); got.StatusCode != http.StatusBadRequest {
			t.Errorf("%s 31d = %d, want 400", path, got.StatusCode)
		}
		if got := r.owner.get(path); got.StatusCode != http.StatusOK {
			t.Errorf("%s = %d %s, want 200 with the 7-day default", path, got.StatusCode, got.Body)
		}
	}
	for _, path := range []string{metrics.PathTasks, metrics.PathWakes} {
		if got := r.owner.get(path + "?project=nowhere"); got.StatusCode != http.StatusNotFound {
			t.Errorf("%s unknown project = %d, want 404", path, got.StatusCode)
		}
	}
	var empty ledgerAnswer
	r.owner.getJSON(metrics.PathTasks, &empty)
	if empty.Tasks == nil || empty.Projects == nil || empty.Windows == nil || empty.To-empty.From != 7*24*time.Hour.Milliseconds() {
		t.Errorf("empty ledger = %+v, want empty lists over 7 days", empty)
	}
}

// TestTheLedgerCountsReviewersLaunchedWithoutForLaneAsReviews seeds the reviews this project runs today: a worker
// launched on the item with no for_lane, named <project>-<item>-review or on a review/ branch, and a session of the
// role marked reviews. Each is a review round, not an attempt, and its later report leaves the item delivered
// (metrics.md, "Items and their sessions").
func TestTheLedgerCountsReviewersLaunchedWithoutForLaneAsReviews(t *testing.T) {
	r := newRig(t)
	r.join("alpha")
	p := r.newProject("example")
	if _, err := r.st.CreateRole(r.ctx(), p.ID, store.NewRole{
		Slug: "critic", Name: "critic", Lifecycle: protocol.LifecycleOnDemand, HomeKind: protocol.HomeRepository,
		HomeID: *p.HomeRepositoryID, Mode: protocol.ModeWorktree, Reviews: true,
	}, ownerLogin); err != nil {
		t.Fatal(err)
	}
	hour := time.Hour
	for _, s := range []ledgerSession{
		{lane: "W", handle: "example-worker-1", role: "worker", state: "ended", issue: "bd-1", workState: "in_review",
			started: t0.Add(-6 * hour), ended: t0.Add(-5 * hour), workAt: t0.Add(-5 * hour)},
		// Named as a review, still running, and reporting after the worker: it must not reopen the item.
		{lane: "RV1", handle: "example-bd-1-review", role: "worker", state: "working", issue: "bd-1", workState: "in_progress",
			started: t0.Add(-4 * hour), workAt: t0.Add(-3 * hour)},
		// On a review/ branch, ended blocked: it must not abandon the item.
		{lane: "RV2", handle: "example-worker-2", role: "worker", state: "ended", issue: "bd-1", workState: "blocked",
			branch: "review/bd-1", started: t0.Add(-4 * hour), ended: t0.Add(-2 * hour), workAt: t0.Add(-2 * hour)},
		// The role marked reviews, with no for_lane.
		{lane: "RV3", handle: "example-critic-1", role: "critic", state: "ended", issue: "bd-1", workState: "done",
			started: t0.Add(-4 * hour), ended: t0.Add(-hour), workAt: t0.Add(-hour)},
		// A worker whose names say nothing of review stays an attempt.
		{lane: "W2", handle: "example-worker-3", role: "worker", state: "ended", issue: "bd-2", branch: "feat/bd-2",
			started: t0.Add(-4 * hour), ended: t0.Add(-3 * hour)},
	} {
		r.seedLedgerSession(p.ID, s)
	}
	var got ledgerAnswer
	r.owner.getJSON(metrics.PathTasks+"?range=1d", &got)
	tasks := map[string]metrics.TaskView{}
	for _, task := range got.Tasks {
		tasks[task.Item] = task
	}
	one := tasks["bd-1"]
	if one.Attempts != 1 || one.Reviews != 3 || one.SameTierRetries != 0 {
		t.Errorf("bd-1 attempts %d reviews %d retries %d, want 1 attempt and 3 reviews", one.Attempts, one.Reviews, one.SameTierRetries)
	}
	if one.Outcome != metrics.OutcomeDelivered || one.Report == nil || *one.Report != "in_review" || !one.Live {
		t.Errorf("bd-1 outcome %q report %v live %v, want delivered by the worker's in_review while a review runs", one.Outcome, one.Report, one.Live)
	}
	parts := map[string]string{}
	for _, s := range one.Sessions {
		parts[s.LaneID] = s.Part
	}
	if parts["W"] != metrics.PartAttempt || parts["RV1"] != metrics.PartReview || parts["RV2"] != metrics.PartReview || parts["RV3"] != metrics.PartReview {
		t.Errorf("bd-1 parts = %v", parts)
	}
	if two := tasks["bd-2"]; two.Attempts != 1 || two.Reviews != 0 || two.Outcome != metrics.OutcomeAbandoned {
		t.Errorf("bd-2 = %+v, want one attempt, abandoned", two)
	}
	if len(got.Projects) != 1 || got.Projects[0].Delivered != 1 || got.Projects[0].ReviewRounds != 3 || got.Projects[0].Attempts != 2 {
		t.Errorf("projects = %+v, want 1 delivered, 3 review rounds, 2 attempts", got.Projects)
	}
}

// TestTheCoordinatorsSpendAcrossARestartAndRetention reads a coordinator whose first generation started long before
// the range, with its counters from before the range already deleted by retention, and whose second generation started
// inside it: the first counts from its oldest counters in the range, the second from zero (metrics.md, "The
// coordinator's spend").
func TestTheCoordinatorsSpendAcrossARestartAndRetention(t *testing.T) {
	r := newRig(t)
	r.join("alpha")
	p := r.newProject("example")
	day := 24 * time.Hour
	r.seedLedgerSession(p.ID, ledgerSession{lane: "COORD", handle: "example-coordinator-1", role: "coordinator", state: "idle", started: t0.Add(-45 * day)})
	generation := func(gen int, started time.Time, ended any) {
		r.exec(`INSERT INTO session_generations (lane_id, generation, start_reason, started_at, ended_at)
VALUES ('COORD', $1, 'initial', $2, $3)`, gen, started.UnixMilli(), ended)
	}
	usage := func(gen int, at time.Time, tokens int64, cost float64) {
		r.exec(`INSERT INTO session_usage (lane_id, generation, taken_at, provider, machine_id, project_id, model,
  input_tokens, cost_usd, source) VALUES ('COORD', $1, $2, 'claude', $3, $4, 'claude-opus-5-5', $5, $6, 'transcript')`,
			gen, at.UnixMilli(), r.machine.ID, p.ID, tokens, cost)
	}
	generation(1, t0.Add(-45*day), t0.Add(-day).UnixMilli())
	// Generation 1's counters before the 7-day range are gone; its oldest in the range (100) is the baseline.
	usage(1, t0.Add(-7*day+time.Hour), 100000, 100)
	usage(1, t0.Add(-2*day), 130000, 130)
	usage(1, t0.Add(-day), 140000, 140)
	// Generation 2 started inside the range: it counts from zero.
	generation(2, t0.Add(-day), nil)
	usage(2, t0.Add(-12*time.Hour), 5000, 5)

	var got ledgerAnswer
	r.owner.getJSON(metrics.PathTasks+"?range=7d", &got)
	if len(got.Projects) != 1 || len(got.Projects[0].Coordinators) != 1 {
		t.Fatalf("projects = %+v", got.Projects)
	}
	c := got.Projects[0].Coordinators[0]
	if c.CostUSD == nil || *c.CostUSD != 45 || c.TotalTokens != 45000 {
		t.Errorf("coordinator spend = %v, %d tokens, want 45 and 45000: 140 - 100 from generation 1 and 5 from generation 2", c.CostUSD, c.TotalTokens)
	}
}

// The ledger tells an escalation from a same-tier retry (metrics.md, "Spend per task"; coordinators.md,
// "Escalation"): a later attempt at a tier the item already ran at, without escalates, is a retry; an attempt with
// escalates is an escalation, never a retry, even at a tier an earlier attempt ran at.
func TestTheLedgerCountsSameTierRetriesAndEscalations(t *testing.T) {
	r := newRig(t)
	r.join("alpha")
	p := r.newProject("example")
	hour := time.Hour
	for i, s := range []struct {
		lane, tier, from string
	}{
		{"A1", "standard", ""},   // the first attempt
		{"A2", "standard", ""},   // a same-tier retry
		{"A3", "deep", "A2"},     // an escalation of A2
		{"A4", "deep", ""},       // a retry at deep
		{"A5", "standard", "A1"}, // linked, so counted an escalation, not a retry
	} {
		start := t0.Add(time.Duration(i-6) * hour)
		r.seedLedgerSession(p.ID, ledgerSession{lane: s.lane, handle: "example-worker-" + s.lane, role: "worker", state: "ended",
			issue: "bd-9", started: start, ended: start.Add(30 * time.Minute)})
		from := any(nil)
		if s.from != "" {
			from = s.from
		}
		r.exec(`UPDATE sessions SET tier = $2, escalated_from_lane_id = $3 WHERE lane_id = $1`, s.lane, s.tier, from)
	}
	var got ledgerAnswer
	r.owner.getJSON(metrics.PathTasks+"?range=1d", &got)
	if len(got.Tasks) != 1 {
		t.Fatalf("tasks = %+v", got.Tasks)
	}
	task := got.Tasks[0]
	if task.Attempts != 5 || task.SameTierRetries != 2 || task.Escalations != 2 || len(task.Tiers) != 2 || task.Tiers[0] != "standard" || task.Tiers[1] != "deep" {
		t.Errorf("bd-9 attempts %d retries %d escalations %d tiers %v, want 5, 2, 2, [standard deep]", task.Attempts, task.SameTierRetries, task.Escalations, task.Tiers)
	}
	for _, s := range task.Sessions {
		if s.LaneID == "A3" && (s.EscalatedFrom == nil || *s.EscalatedFrom != "A2") {
			t.Errorf("A3 escalated_from_lane_id = %v", s.EscalatedFrom)
		}
	}
	if proj := got.Projects[0]; proj.SameTierRetries != 2 || proj.Escalations != 2 {
		t.Errorf("project retries %d escalations %d, want 2 and 2", proj.SameTierRetries, proj.Escalations)
	}
}
