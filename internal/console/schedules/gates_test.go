package schedules

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// fireAt sets the clock to the schedule's next run and fires it, answering the run of that slot.
func (r *rig) fireNext(id string) store.ScheduleRun {
	r.t.Helper()
	s := r.schedule(id)
	if s.NextRunAt == nil {
		r.t.Fatalf("schedule %s has no next run", s.Name)
	}
	r.clock.Set(time.UnixMilli(*s.NextRunAt))
	runs := r.mustFire(id)
	return runs[0]
}

func launchAction(machine, project string, extra map[string]any) map[string]any {
	a := map[string]any{"kind": "launch", "machine": machine, "project": project, "provider": "claude", "mode": "checkout",
		"prompt": "Review the pull requests opened today."}
	for k, v := range extra {
		a[k] = v
	}
	return a
}

// A launch stores the machine and the project by ID and shows their names; it fires as a worker's launch by the
// system with the schedule in session.launch_requested, and a daily launch with one name never fails on its handle.
func TestLaunchAction(t *testing.T) {
	r := newRig(t)
	beta := r.machine("beta")
	p := r.project("lyra", nil)
	s := r.create(map[string]any{"name": "nightly", "cron": "0 2 * * *", "action": launchAction("beta", "lyra", map[string]any{"name": "nightly-review"})})
	if s.Action["machine"] != beta.id || s.Action["machine_name"] != "beta" || s.Action["project"] != p.ID || s.Action["project_slug"] != "lyra" {
		t.Fatalf("stored action = %v", s.Action)
	}
	var lanes []string
	for i := range 2 {
		run := r.fireNext(s.ID)
		if run.Outcome != "done" || run.LaneID == nil || run.LaunchID == nil {
			t.Fatalf("run %d = %+v", i, run)
		}
		lanes = append(lanes, *run.LaneID)
		lane := r.session(*run.LaneID)
		if lane.Role != store.RoleWorker || lane.State != store.StatePending || deref(lane.LaunchID) != *run.LaunchID {
			t.Errorf("launched %+v", lane)
		}
		events := r.events(store.SubjectSession, lane.LaneID, "session.launch_requested")
		var data map[string]any
		_ = json.Unmarshal(events[0].Data, &data)
		if events[0].ActorKind != store.ActorSystem || data["schedule_id"] != s.ID {
			t.Errorf("launch_requested by %s with %v", events[0].ActorKind, data["schedule_id"])
		}
		// The machine is down: the launch waits in desired state until its expiry, 10 minutes by default.
		if *lane.LaunchExpiresAt != r.clock.Now().Add(10*time.Minute).UnixMilli() {
			t.Errorf("expires at %d", *lane.LaunchExpiresAt)
		}
	}
	first, second := r.session(lanes[0]), r.session(lanes[1])
	if first.Handle != "nightly-review" || second.Handle == first.Handle || !strings.HasPrefix(second.Handle, "nightly-review") {
		t.Errorf("handles %s and %s", first.Handle, second.Handle)
	}
	// It expires as any launch does.
	r.clock.Advance(11 * time.Minute)
	if _, err := r.st.ExpireLaunches(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := r.session(lanes[1]); got.State != store.StateEnded || deref(got.EndReason) != store.EndLaunchExpired {
		t.Errorf("expired launch = %s %v", got.State, got.EndReason)
	}
}

// A launch with options to an atcd that cannot apply them fails the run, and its writes roll back alone.
func TestLaunchWithOptionsToAnOldLabdFailsTheRun(t *testing.T) {
	r := newRig(t)
	r.machine("old", protocol.FeatureHandles)
	r.project("lyra", nil)
	s := r.create(map[string]any{"name": "opts", "cron": "*/5 * * * *",
		"action": launchAction("old", "lyra", map[string]any{"add_dirs": []string{"/srv/data"}})})
	run := r.fireNext(s.ID)
	if run.Outcome != "failed" || reasonOf(run) != protocol.CodeLaunchOptionsUnsupported || run.LaneID != nil {
		t.Fatalf("run = %+v %q", run, deref(run.Detail))
	}
	if n, _ := r.st.CountSessions(t.Context(), store.SessionFilter{}); n != 0 {
		t.Errorf("a refused launch left %d sessions", n)
	}
	got := r.schedule(s.ID)
	if deref(got.LastOutcome) != "failed" || *got.NextRunAt <= r.clock.Now().UnixMilli() {
		t.Errorf("after a failure: %+v", got)
	}
	if r.notices("Schedule opts failed: launch_options_unsupported") != 1 {
		t.Errorf("no notice of the failure")
	}
	// Within the hour the owner hears no more of it.
	r.fireNext(s.ID)
	if n := r.notices("Schedule opts failed"); n != 1 {
		t.Errorf("notices within an hour = %d", n)
	}
}

// The gates, in their order: hands-off, a paused project, the project limits (the launch rate counting the
// owner's own launches), each a skip with its reason and no action.
func TestLaunchGates(t *testing.T) {
	r := newRig(t)
	beta := r.machine("beta")
	p := r.project("lyra", map[string]any{"max_workers": 5, "launches_per_hour": 2})
	s := r.create(map[string]any{"name": "gated", "cron": "*/5 * * * *", "action": launchAction("beta", "lyra", nil)})

	if err := r.st.SetHandsOff(t.Context(), true, ownerLogin); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.SetPaused(t.Context(), p.ID, true, ownerLogin); err != nil {
		t.Fatal(err)
	}
	if run := r.fireNext(s.ID); run.Outcome != "skipped" || reasonOf(run) != "hands_off" {
		t.Errorf("hands-off: %+v", run)
	}
	if err := r.st.SetHandsOff(t.Context(), false, ownerLogin); err != nil {
		t.Fatal(err)
	}
	if run := r.fireNext(s.ID); run.Outcome != "skipped" || reasonOf(run) != "paused" {
		t.Errorf("paused: %+v", run)
	}
	if _, err := r.st.SetPaused(t.Context(), p.ID, false, ownerLogin); err != nil {
		t.Fatal(err)
	}
	if n := r.notices("gated"); n != 0 {
		t.Errorf("the owner's own switches sent %d notices", n)
	}

	// The owner launched two workers in the last hour, over the machine's safeties: the rate is reached, whoever
	// launched them.
	beta.healthy()
	for range 2 {
		if got := r.do(http.MethodPost, "/v1/launches", map[string]any{"machine": "beta", "project": "lyra", "provider": "claude", "mode": "checkout", "override": true}); got.status != http.StatusCreated {
			t.Fatalf("owner's launch = %d %s", got.status, got.body)
		}
	}
	run := r.fireNext(s.ID)
	if run.Outcome != "skipped" || reasonOf(run) != "limit_reached" || !strings.Contains(deref(run.Detail), "launched 2 workers in the last hour") {
		t.Errorf("launch rate: %+v %q", run, deref(run.Detail))
	}
	if r.notices("Schedule gated was skipped: a limit of its project was reached") != 1 {
		t.Errorf("no notice of the limit")
	}

	// Two hours later the rate has room; max_workers comes first with five live workers.
	r.clock.Advance(2 * time.Hour)
	for _, name := range []string{"a", "b", "c"} {
		r.launched(beta, p.ID, store.RoleWorker, name)
	}
	if got := r.do(http.MethodPatch, "/v1/schedules/gated", map[string]any{"cron": "*/5 * * * *"}); got.status != 200 {
		t.Fatalf("patch = %d %s", got.status, got.body)
	}
	run = r.fireNext(s.ID)
	if run.Outcome != "skipped" || reasonOf(run) != "limit_reached" || !strings.Contains(deref(run.Detail), "5 workers of the project are live") {
		t.Errorf("max workers: %+v %q", run, deref(run.Detail))
	}
	if n, _ := r.st.CountSessions(t.Context(), store.SessionFilter{ProjectID: p.ID}); n != 5 {
		t.Errorf("a skipped run launched: %d sessions", n)
	}
}

// The subscription ceiling of the provider on the machine skips a launch; a reading past its reset does not.
func TestLaunchSubscriptionCeiling(t *testing.T) {
	r := newRig(t)
	beta := r.machine("beta")
	r.project("lyra", map[string]any{"subscription_ceiling_pct": 80})
	s := r.create(map[string]any{"name": "ceiling", "cron": "*/5 * * * *", "action": launchAction("beta", "lyra", nil)})
	resets := r.clock.Now().Add(3 * time.Hour).UnixMilli()
	if _, err := r.st.RecordProviderWindow(t.Context(), store.ProviderWindow{
		MachineID: beta.id, Provider: "claude", WindowName: "five_hour", UsedPct: 91, ResetsAt: &resets, ObservedAt: r.clock.Now().UnixMilli(), Source: "statusline",
	}); err != nil {
		t.Skipf("provider windows: %v", err)
	}
	run := r.fireNext(s.ID)
	if run.Outcome != "skipped" || reasonOf(run) != "limit_reached" || !strings.Contains(deref(run.Detail), "above the ceiling of 80%") {
		t.Errorf("ceiling: %+v %q", run, deref(run.Detail))
	}
	r.clock.Set(time.UnixMilli(resets).Add(time.Minute))
	if run := r.mustFire(s.ID)[0]; run.Outcome != "done" {
		t.Errorf("after the reset: %+v %q", run, deref(run.Detail))
	}
}

// coordinatorProject is a project whose coordinator the console can start on the only machine.
func (r *rig) coordinatorProject(slug string, settings map[string]any) store.Project {
	r.t.Helper()
	body := map[string]any{"coordinator_provider": "claude"}
	for k, v := range settings {
		body[k] = v
	}
	return r.project(slug, body)
}

// A coordinator start launches one the console launched, by the system, which it restarts when it ends; while it
// runs, if_running skip skips and send sends the prompt as the owner's message.
func TestCoordinatorAction(t *testing.T) {
	r := newRigTick(t, 50*time.Millisecond)
	beta := r.machine("beta")
	p := r.coordinatorProject("lyra", nil)
	s := r.create(map[string]any{"name": "morning", "cron": "0 8 * * *",
		"action": map[string]any{"kind": "coordinator", "project": "lyra", "prompt": "Plan the day."}})
	if s.Action["if_running"] != "skip" || s.Action["project"] != p.ID {
		t.Fatalf("stored = %v", s.Action)
	}
	run := r.fireNext(s.ID)
	if run.Outcome != "done" || run.LaneID == nil {
		t.Fatalf("start: %+v %q", run, deref(run.Detail))
	}
	got, _ := r.st.GetProject(t.Context(), p.ID)
	lane := r.session(*run.LaneID)
	if deref(got.CoordinatorLaneID) != lane.LaneID || got.CoordinatorAdopted || lane.Role != store.RoleCoordinator {
		t.Fatalf("project coordinator %v adopted %v, lane role %s", got.CoordinatorLaneID, got.CoordinatorAdopted, lane.Role)
	}
	events := r.events(store.SubjectSession, lane.LaneID, "session.launch_requested")
	if events[0].ActorKind != store.ActorSystem || !strings.Contains(string(events[0].Data), s.ID) {
		t.Errorf("launch_requested: %s %s", events[0].ActorKind, events[0].Data)
	}
	lane = r.start(lane)
	_ = beta

	// It runs: skip.
	if run := r.fireNext(s.ID); run.Outcome != "skipped" || reasonOf(run) != "coordinator_running" {
		t.Errorf("running: %+v", run)
	}
	// send: the prompt goes to it as the owner's message, in parts when it is long.
	long := strings.Repeat("plan the day carefully.\n", 700)
	if got := r.do(http.MethodPatch, "/v1/schedules/morning", map[string]any{"action": map[string]any{"if_running": "send", "prompt": long}}); got.status != 200 {
		t.Fatalf("patch = %d %s", got.status, got.body)
	}
	run = r.fireNext(s.ID)
	var ids []string
	_ = json.Unmarshal([]byte(deref(run.MessageIDs)), &ids)
	if run.Outcome != "done" || len(ids) != 3 {
		t.Fatalf("send to a running coordinator: %+v (%d messages)", run, len(ids))
	}
	for i, id := range ids {
		msg, _ := r.st.GetMessage(t.Context(), id)
		if deref(msg.ToLaneID) != lane.LaneID || msg.FromKind != store.FromOwner || !strings.HasPrefix(msg.Body, "(part ") || len(msg.Body) > protocol.MaxMessageBody {
			t.Errorf("part %d: to %s from %s %q", i, deref(msg.ToLaneID), msg.FromKind, msg.Body[:20])
		}
	}

	// It ends: the console restarts it, as one it launched.
	r.end(lane, "")
	eventually(t, "the restart of the scheduled coordinator", func() bool {
		s := r.session(lane.LaneID)
		return s.Generation == 2 && s.State == store.StatePending
	})
}

// A coordinator's stored checks and its refusals when it fires: a too-long send prompt, and a project at manual.
func TestCoordinatorRefusals(t *testing.T) {
	r := newRig(t)
	r.machine("beta")
	r.coordinatorProject("lyra", map[string]any{"autonomy": "manual"})
	got := r.do(http.MethodPost, protocol.PathSchedules, map[string]any{"name": "big", "cron": "@daily",
		"action": map[string]any{"kind": "coordinator", "project": "lyra", "if_running": "send", "prompt": strings.Repeat("x", 65<<10)}})
	if got.code() != "too_large" {
		t.Errorf("a long send prompt = %d %s", got.status, got.body)
	}
	got = r.do(http.MethodPost, protocol.PathSchedules, map[string]any{"name": "nope", "cron": "@daily",
		"action": map[string]any{"kind": "coordinator", "project": "nope"}})
	if got.code() != "not_found" {
		t.Errorf("an unknown project = %d %s", got.status, got.body)
	}
	s := r.create(map[string]any{"name": "manual", "cron": "@daily", "action": map[string]any{"kind": "coordinator", "project": "lyra"}})
	if run := r.fireNext(s.ID); run.Outcome != "failed" || reasonOf(run) != "invalid" || !strings.Contains(deref(run.Detail), "manual") {
		t.Errorf("at manual: %+v %q", run, deref(run.Detail))
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A schedule is not the owner at the console: an action that asks to launch over a machine's safeties is refused
// when it is saved, and a launch it fires on a machine with no room carries no owner_override, so atcd leaves it
// pending (terminal.md, "Owner override").
func TestASchedulesLaunchNeverGoesOverTheMachinesSafeties(t *testing.T) {
	r := newRig(t)
	r.machine("beta")
	r.project("lyra", nil)
	for _, action := range []map[string]any{
		launchAction("beta", "lyra", map[string]any{"override": true}),
		{"kind": "coordinator", "project": "lyra", "override": true},
	} {
		got := r.do(http.MethodPost, protocol.PathSchedules, map[string]any{"name": "over", "cron": "@daily", "action": action})
		if got.status != http.StatusForbidden || got.code() != protocol.CodeForbidden {
			t.Errorf("a %s action with override = %d %s", action["kind"], got.status, got.body)
		}
	}
	// beta never reported, which blocks the owner's launch; the schedule's launch is stored as it is.
	s := r.create(map[string]any{"name": "plain", "cron": "@daily", "action": launchAction("beta", "lyra", nil)})
	run := r.fireNext(s.ID)
	if run.Outcome != "done" || run.LaneID == nil {
		t.Fatalf("run = %+v %q", run, deref(run.Detail))
	}
	var item protocol.LaunchItem
	if err := json.Unmarshal(r.session(*run.LaneID).LaunchSpec, &item); err != nil || item.OwnerOverride {
		t.Errorf("the schedule's launch item = %+v, %v", item, err)
	}
	events := r.events(store.SubjectSession, *run.LaneID, "session.launch_requested")
	var data map[string]any
	_ = json.Unmarshal(events[0].Data, &data)
	if _, ok := data["override"]; ok {
		t.Errorf("the schedule's launch_requested = %v", data)
	}
}

func TestScheduledLaunchEffort(t *testing.T) {
	r := newRig(t)
	r.machine("alpha", protocol.FeatureLaunchEffort)
	r.project("example", nil)
	s := r.create(map[string]any{"name": "review", "cron": "0 2 * * *", "action": launchAction("alpha", "example", map[string]any{"provider": "codex", "effort": "ultra"})})
	if s.Action["effort"] != "ultra" {
		t.Fatalf("stored effort: %+v", s.Action)
	}
	run := r.fireNext(s.ID)
	if run.Outcome != "done" || run.LaneID == nil {
		t.Fatalf("fire: %+v", run)
	}
	lane := r.session(*run.LaneID)
	var item protocol.LaunchItem
	if err := json.Unmarshal(lane.LaunchSpec, &item); err != nil {
		t.Fatal(err)
	}
	if item.Effort != "ultra" {
		t.Fatalf("scheduled effort: %+v", item)
	}
	events := r.events(store.SubjectSession, lane.LaneID, "session.launch_requested")
	var data map[string]any
	if err := json.Unmarshal(events[0].Data, &data); err != nil {
		t.Fatal(err)
	}
	if data["effort"] != "ultra" {
		t.Fatalf("launch event effort: %+v", data)
	}
}
