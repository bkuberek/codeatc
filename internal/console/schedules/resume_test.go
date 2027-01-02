package schedules

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A resume is stored by its lane, so a rename keeps it; it relaunches the ended worker with its conversation, by
// the system with the schedule, under the gates: a live lane follows if_running, a worker's limits apply.
func TestResumeAction(t *testing.T) {
	r := newRig(t)
	beta := r.machine("beta")
	p := r.project("lyra", map[string]any{"max_workers": 5})
	w := r.launched(beta, p.ID, store.RoleWorker, "fixer")
	s := r.create(map[string]any{"name": "keep-fixing", "cron": "*/5 * * * *",
		"action": map[string]any{"kind": "resume", "lane": w.Handle, "prompt": "Carry on."}})
	if s.Action["lane_id"] != w.LaneID || s.Action["handle"] != w.Handle || s.Action["if_running"] != "skip" || s.Action["lane"] != nil {
		t.Fatalf("stored = %v", s.Action)
	}
	if _, _, err := r.st.SetHandle(t.Context(), w.LaneID, "fixer-two", store.OwnerActor(ownerLogin)); err != nil {
		t.Fatal(err)
	}

	// Live: skipped.
	if run := r.fireNext(s.ID); run.Outcome != "skipped" || reasonOf(run) != "lane_running" {
		t.Errorf("live: %+v", run)
	}
	// Ended with no provider session ID: the resume fails the run.
	ended := r.end(r.session(w.LaneID), "")
	if run := r.fireNext(s.ID); run.Outcome != "failed" || reasonOf(run) != "invalid" || !strings.Contains(deref(run.Detail), "provider session ID") {
		t.Errorf("no provider session: %+v %q", run, deref(run.Detail))
	}
	// A provider session ID that a live session holds: conversation_in_use.
	if _, err := r.st.BindProviderSession(t.Context(), ended.LaneID, ended.Generation, "psid-1"); err != nil {
		t.Fatal(err)
	}
	holder := r.launched(beta, p.ID, store.RoleWorker, "holder")
	if _, err := r.st.BindProviderSession(t.Context(), holder.LaneID, holder.Generation, "psid-1"); err != nil {
		t.Fatal(err)
	}
	if run := r.fireNext(s.ID); run.Outcome != "failed" || reasonOf(run) != protocol.CodeConversationInUse {
		t.Errorf("held conversation: %+v %q", run, deref(run.Detail))
	}
	r.end(r.session(holder.LaneID), "")

	run := r.fireNext(s.ID)
	if run.Outcome != "done" || deref(run.LaneID) != w.LaneID {
		t.Fatalf("resume: %+v %q", run, deref(run.Detail))
	}
	resumed := r.session(w.LaneID)
	var item protocol.LaunchItem
	_ = json.Unmarshal(resumed.LaunchSpec, &item)
	if resumed.Generation != 2 || resumed.State != store.StatePending || item.ResumeProviderSessionID != "psid-1" || item.Prompt != "Carry on." {
		t.Errorf("resumed: gen %d %s, resume %q, prompt %q", resumed.Generation, resumed.State, item.ResumeProviderSessionID, item.Prompt)
	}
	events := r.events(store.SubjectSession, w.LaneID, "session.launch_requested")
	last := events[len(events)-1]
	if last.ActorKind != store.ActorSystem || !strings.Contains(string(last.Data), s.ID) || !strings.Contains(string(last.Data), `"start_reason": "resume"`) {
		t.Errorf("launch_requested: %s %s", last.ActorKind, last.Data)
	}

	// if_running send: the prompt goes to the live lane as the owner's message.
	if got := r.do(http.MethodPatch, "/v1/schedules/keep-fixing", map[string]any{"action": map[string]any{"if_running": "send"}}); got.status != 200 {
		t.Fatalf("patch = %d %s", got.status, got.body)
	}
	if got := r.schedule(s.ID); !strings.Contains(string(got.Action), w.LaneID) || !strings.Contains(string(got.Action), "fixer-two") {
		t.Errorf("a patch kept the lane: %s", got.Action)
	}
	r.start(resumed)
	run = r.fireNext(s.ID)
	var ids []string
	_ = json.Unmarshal([]byte(deref(run.MessageIDs)), &ids)
	if run.Outcome != "done" || len(ids) != 1 {
		t.Fatalf("send to a live lane: %+v", run)
	}
	if msg, _ := r.st.GetMessage(t.Context(), ids[0]); deref(msg.ToLaneID) != w.LaneID || msg.Body != "Carry on." {
		t.Errorf("message %+v", msg)
	}
}

// A worker's resume is bound by the project's limits; a deleted lane fails the run.
func TestResumeLimitsAndADeletedLane(t *testing.T) {
	r := newRig(t)
	beta := r.machine("beta")
	p := r.project("lyra", map[string]any{"max_workers": 1})
	w := r.end(r.launched(beta, p.ID, store.RoleWorker, "w"), "psid-w")
	s := r.create(map[string]any{"name": "again", "cron": "*/5 * * * *", "action": map[string]any{"kind": "resume", "lane": "lane:" + w.LaneID}})
	other := r.launched(beta, p.ID, store.RoleWorker, "busy")
	if run := r.fireNext(s.ID); run.Outcome != "skipped" || reasonOf(run) != "limit_reached" {
		t.Errorf("limit: %+v", run)
	}
	r.end(other, "")
	// Retention deleted the lane while the schedule was paused for something else: a run of it fails.
	r.deleteLane(w.LaneID)
	got := r.schedule(s.ID)
	if !got.Paused || got.NextRunAt != nil {
		t.Errorf("retention did not pause the resume schedule: %+v", got)
	}
	paused := r.events(store.SubjectSchedule, s.ID, protocol.EventSchedulePaused)
	if len(paused) != 1 || paused[0].ActorKind != store.ActorSystem || !strings.Contains(string(paused[0].Data), "lane_deleted") {
		t.Errorf("paused by: %+v", paused)
	}
	run, err := r.sched.runNow(t.Context(), s.ID, store.OwnerActor(ownerLogin))
	if err != nil || run.Outcome != "failed" || reasonOf(run) != "not_found" {
		t.Errorf("run of a deleted lane: %+v %v", run, err)
	}
}

// deleteLane deletes an ended lane as retention does: ended long enough ago, then the retention run.
func (r *rig) deleteLane(lane string) {
	r.t.Helper()
	now := r.clock.Now()
	r.clock.Set(now.Add(401 * 24 * time.Hour))
	if _, err := r.st.RunRetention(r.t.Context()); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.st.GetSession(r.t.Context(), lane); err == nil {
		r.t.Fatalf("retention kept lane %s", lane)
	}
}

// A resume is checked when stored: an observed lane and a coordinator lane that is not its project's coordinator
// as the console launched it are refused; the project's coordinator resumes through the coordinator start and stays
// its coordinator.
func TestResumeOfCoordinators(t *testing.T) {
	r := newRig(t)
	beta := r.machine("beta")
	p := r.coordinatorProject("lyra", nil)
	observed, _, err := r.st.DiscoverSession(t.Context(), store.Discovered{MachineID: beta.id, Provider: store.ProviderClaude,
		State: store.StateIdle, StateSource: store.StateSourceRegistry, PID: ptr(77), ProcessStartedAt: ptr(int64(1)), CWD: "/tmp"})
	if err != nil {
		t.Fatal(err)
	}
	former := r.end(r.launched(beta, p.ID, store.RoleCoordinator, "old-coord"), "psid-old")
	coord := r.launched(beta, p.ID, store.RoleCoordinator, "coord")
	if err := r.st.SetProjectCoordinator(t.Context(), p.ID, coord.LaneID, false, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	for lane, want := range map[string]string{observed.Handle: "observed", former.Handle: "not its project's coordinator"} {
		got := r.do(http.MethodPost, protocol.PathSchedules, map[string]any{"name": "x", "cron": "@daily", "action": map[string]any{"kind": "resume", "lane": lane}})
		if got.code() != "invalid" || !strings.Contains(string(got.body), want) {
			t.Errorf("resume %s = %d %s", lane, got.status, got.body)
		}
	}
	got := r.do(http.MethodPost, protocol.PathSchedules, map[string]any{"name": "x", "cron": "@daily",
		"action": map[string]any{"kind": "resume", "lane": coord.Handle, "if_running": "send"}})
	if got.code() != "invalid" {
		t.Errorf("send with no prompt = %d %s", got.status, got.body)
	}

	s := r.create(map[string]any{"name": "wake-coord", "cron": "*/5 * * * *", "action": map[string]any{"kind": "resume", "lane": coord.Handle}})
	r.end(r.session(coord.LaneID), "psid-coord")
	run := r.fireNext(s.ID)
	if run.Outcome != "done" || deref(run.LaneID) != coord.LaneID {
		t.Fatalf("resume of the coordinator: %+v %q", run, deref(run.Detail))
	}
	lane := r.session(coord.LaneID)
	proj, _ := r.st.GetProject(t.Context(), p.ID)
	var item protocol.LaunchItem
	_ = json.Unmarshal(lane.LaunchSpec, &item)
	if lane.Generation != 2 || lane.Role != store.RoleCoordinator || deref(proj.CoordinatorLaneID) != coord.LaneID || proj.CoordinatorAdopted ||
		item.ResumeProviderSessionID != "psid-coord" || item.Prompt != "" {
		t.Errorf("resumed coordinator: gen %d role %s project's %v, resume %q prompt %q", lane.Generation, lane.Role, proj.CoordinatorLaneID, item.ResumeProviderSessionID, item.Prompt)
	}
}

// The owner's relaunch and a schedule's resume of one ended lane race: every write transaction takes the events
// lock first, so they run one after the other, and the second finds the lane live and is refused. One generation
// starts, never two writers of one conversation.
func TestResumeRacesTheOwnersRelaunch(t *testing.T) {
	r := newRig(t)
	beta := r.machine("beta")
	beta.healthy()
	p := r.project("lyra", nil)
	for i := range 5 {
		w := r.end(r.launched(beta, p.ID, store.RoleWorker, "racer"), "psid-race-"+string(rune('a'+i)))
		name := "race-" + string(rune('a'+i))
		r.create(map[string]any{"name": name, "cron": "@daily", "action": map[string]any{"kind": "resume", "lane": "lane:" + w.LaneID}})
		var wg sync.WaitGroup
		var owner answer
		var run store.ScheduleRun
		var runErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			owner = r.do(http.MethodPost, "/v1/sessions/"+w.LaneID+"/relaunch", map[string]any{"resume": true, "override": true})
		}()
		go func() {
			defer wg.Done()
			s, _ := r.st.GetSchedule(t.Context(), name)
			run, runErr = r.sched.runNow(t.Context(), s.ID, store.OwnerActor(ownerLogin))
		}()
		wg.Wait()
		if runErr != nil {
			t.Fatal(runErr)
		}
		lane := r.session(w.LaneID)
		ownerWon := owner.status == http.StatusCreated
		scheduleWon := run.Outcome == "done"
		if lane.Generation != 2 || ownerWon == scheduleWon {
			t.Errorf("race %d: generation %d, owner %d %s, schedule %+v %q", i, lane.Generation, owner.status, owner.body, run, deref(run.Detail))
		}
		if scheduleWon && owner.code() != "invalid" {
			t.Errorf("race %d: the owner's refusal = %d %s", i, owner.status, owner.body)
		}
		if ownerWon && (run.Outcome != "skipped" || reasonOf(run) != "lane_running") {
			t.Errorf("race %d: the schedule's run = %+v", i, run)
		}
	}
}

// A worker's resume is bound by its stream's max_workers beside the project's: a resume while the stream is full is
// skipped with limit_reached naming the stream, though the project has room (coordinators.md, "Limits").
func TestResumeIsBoundByItsStreamsCap(t *testing.T) {
	r := newRig(t)
	beta := r.machine("beta")
	p := r.project("lyra", map[string]any{"max_workers": 5})
	if got := r.do(http.MethodPost, "/v1/projects/lyra/streams", map[string]any{"name": "Billing", "paths": []string{"services/billing/"}, "max_workers": 1}); got.status != http.StatusCreated {
		t.Fatalf("create stream = %d %s", got.status, got.body)
	}
	billing, err := r.st.FindStream(t.Context(), p.ID, "billing")
	if err != nil {
		t.Fatal(err)
	}
	inBilling := func(name string) store.Session {
		t.Helper()
		s, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{
			LaunchID: r.st.NewID(), MachineID: beta.id, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleWorker,
			Spec: json.RawMessage(`{"prompt":"hi","mode":"checkout","name":"` + name + `"}`), RequestedBy: store.OwnerActor(ownerLogin),
			Handle: store.HandleSource{Name: name}, Title: name, StreamID: billing.ID,
		})
		if err != nil {
			t.Fatal(err)
		}
		return r.start(s)
	}
	w := r.end(inBilling("w"), "psid-w")
	s := r.create(map[string]any{"name": "again", "cron": "*/5 * * * *", "action": map[string]any{"kind": "resume", "lane": "lane:" + w.LaneID}})
	other := inBilling("busy")
	if run := r.fireNext(s.ID); run.Outcome != "skipped" || reasonOf(run) != "limit_reached" || !strings.Contains(deref(run.Detail), "stream billing") {
		t.Fatalf("a resume into a full stream: %+v %q", run, deref(run.Detail))
	}
	r.end(other, "")
	if run := r.fireNext(s.ID); run.Outcome != "done" || deref(run.LaneID) != w.LaneID {
		t.Fatalf("a resume into a stream with room: %+v %q", run, deref(run.Detail))
	}
}
