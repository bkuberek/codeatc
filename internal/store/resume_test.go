package store_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// end ends a session as its process exiting would.
func (f *fixture) end(t *testing.T, laneID, reason string) store.Session {
	t.Helper()
	s, _, err := f.EndSession(f.ctx, laneID, store.EndParams{Reason: reason})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (f *fixture) relaunch(t *testing.T, laneID, reason string) store.Session {
	t.Helper()
	s, err := f.RelaunchSession(f.ctx, store.Relaunch{
		LaneID: laneID, LaunchID: f.NewID(), Reason: reason, Spec: json.RawMessage(`{}`), RequestedBy: store.OwnerActor(owner),
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// launches_per_hour counts the generations a launch or a relaunch started: a resume and a relaunch count, a /clear,
// a coordinator, an observed session, another project and an hour ago do not.
func TestCountWorkerLaunchesSinceCountsRelaunchesAndNotClear(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "demo")
	other := f.project(t, "other")

	old := f.launch(t, m.ID, p.ID) // an hour and more ago
	f.clock.Advance(61 * time.Minute)
	since := f.ms()
	a := f.started(t, m.ID, p.ID, 101) // 1
	if _, err := f.StartGeneration(f.ctx, a.LaneID, store.GenerationStart{Reason: store.StartClear, ProviderSessionID: "p2"}); err != nil {
		t.Fatal(err)
	}
	f.end(t, a.LaneID, store.EndExited)
	f.relaunch(t, a.LaneID, store.StartRelaunch) // 2
	f.end(t, a.LaneID, store.EndExited)
	f.relaunch(t, a.LaneID, store.StartResume) // 3
	f.end(t, old.LaneID, store.EndLaunchExpired)
	f.launch(t, m.ID, other.ID)
	if _, _, err := f.CreateLaunch(f.ctx, store.LaunchRequest{
		LaunchID: f.NewID(), MachineID: m.ID, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleCoordinator,
		Spec: json.RawMessage(`{}`), RequestedBy: store.OwnerActor(owner),
	}); err != nil {
		t.Fatal(err)
	}
	f.observed(t, m.ID, 202)

	n, err := f.CountWorkerLaunchesSince(f.ctx, p.ID, since)
	if err != nil || n != 3 {
		t.Fatalf("count = %d, %v, want 3", n, err)
	}
	if n, _ := f.CountWorkerLaunchesSince(f.ctx, p.ID, since-2*time.Hour.Milliseconds()); n != 4 {
		t.Fatalf("count over three hours = %d, want 4", n)
	}
}

// The count reads session_generations_started, the partial index of migration 0014.
func TestCountWorkerLaunchesUsesThePartialIndex(t *testing.T) {
	storetest.RequirePostgres(t, "it reads Postgres's query plan")
	f := newFixture(t)
	c, err := pgx.Connect(f.ctx, f.DatabaseURL())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(f.ctx)
	if _, err := c.Exec(f.ctx, "SET enable_seqscan = off"); err != nil {
		t.Fatal(err)
	}
	var plan strings.Builder
	rows, err := c.Query(f.ctx, `EXPLAIN SELECT count(*) FROM session_generations g JOIN sessions s ON s.lane_id = g.lane_id
WHERE g.started_at >= $2 AND g.start_reason IN ('initial', 'resume', 'relaunch')
  AND s.project_id = $1 AND s.role = 'worker' AND s.kind = 'managed'`, "p", int64(1))
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line + "\n")
	}
	rows.Close()
	if !strings.Contains(plan.String(), "session_generations_started") {
		t.Fatalf("the plan does not use session_generations_started:\n%s", plan.String())
	}
}

// A Resume here lane is a new managed lane of role driven, generation 1 with the reason resume, that names the
// observed lane; the observed lane lists it, and deleting the observed lane clears the link.
func TestAResumeHereLaneNamesTheObservedLane(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "demo")
	observed := f.observed(t, m.ID, 300)
	f.end(t, observed.LaneID, store.EndExited)

	s, created, err := f.CreateLaunch(f.ctx, store.LaunchRequest{
		LaunchID: f.NewID(), MachineID: m.ID, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleDriven,
		Spec: json.RawMessage(`{}`), StartReason: store.StartResume, ResumedFromLaneID: observed.LaneID,
		AddDirs: []string{"/srv/a"}, RequestedBy: store.OwnerActor(owner),
	})
	if err != nil || !created {
		t.Fatalf("create = %v, %v", created, err)
	}
	if s.Role != store.RoleDriven || s.Kind != store.KindManaged || s.ResumedFromLaneID == nil || *s.ResumedFromLaneID != observed.LaneID ||
		!strings.Contains(s.Handle, "-driven-") {
		t.Fatalf("session = %+v", s)
	}
	gens, err := f.ListGenerations(f.ctx, s.LaneID)
	if err != nil || len(gens) != 1 || gens[0].StartReason != store.StartResume {
		t.Fatalf("generations = %+v, %v", gens, err)
	}
	evs, _ := f.EventsForSubject(f.ctx, store.Subject{Kind: store.SubjectSession, ID: s.LaneID}, 0, 10)
	if len(evs) != 1 || jsonField(t, evs[0].Data, "start_reason") != "resume" || jsonField(t, evs[0].Data, "resumed_from_lane_id") != observed.LaneID ||
		jsonField(t, evs[0].Data, "generation") != float64(1) {
		t.Fatalf("launch_requested = %s", evs[0].Data)
	}
	if dirs, _ := jsonField(t, evs[0].Data, "add_dirs").([]any); len(dirs) != 1 || dirs[0] != "/srv/a" {
		t.Fatalf("add_dirs = %v", jsonField(t, evs[0].Data, "add_dirs"))
	}
	as, err := f.ResumedAs(f.ctx, observed.LaneID)
	if err != nil || len(as) != 1 || as[0].LaneID != s.LaneID || as[0].Handle != s.Handle {
		t.Fatalf("resumed as = %+v, %v", as, err)
	}
	if none, _ := f.ResumedAs(f.ctx, s.LaneID); none == nil || len(none) != 0 {
		t.Fatalf("resumed as of a lane resumed from nothing = %#v", none)
	}

	if _, _, err := f.CreateLaunch(f.ctx, store.LaunchRequest{LaunchID: f.NewID(), MachineID: m.ID, Provider: store.ProviderClaude,
		Role: store.RoleWorker, StartReason: store.StartRelaunch}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("a new lane started as a relaunch: %v", err)
	}

	// Retention deletes the observed lane, and the link is cleared with it.
	if err := f.RawExec(f.ctx, "DELETE FROM sessions WHERE lane_id = $1", observed.LaneID); err != nil {
		t.Fatal(err)
	}
	after, err := f.GetSession(f.ctx, s.LaneID)
	if err != nil || after.ResumedFromLaneID != nil {
		t.Fatalf("after the observed lane went: %+v, %v", after.ResumedFromLaneID, err)
	}
}

// The live holder of a conversation is found by provider and provider session ID; an ended one holds nothing.
func TestLiveConversationHolder(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	live := f.observed(t, m.ID, 400)
	got, held, err := f.LiveConversationHolder(f.ctx, store.ProviderClaude, *live.ProviderSessionID)
	if err != nil || !held || got.LaneID != live.LaneID {
		t.Fatalf("holder = %v, %v, %v", got.LaneID, held, err)
	}
	if _, held, _ := f.LiveConversationHolder(f.ctx, store.ProviderCodex, *live.ProviderSessionID); held {
		t.Fatal("another provider's conversation is held")
	}
	f.end(t, live.LaneID, store.EndExited)
	if _, held, _ := f.LiveConversationHolder(f.ctx, store.ProviderClaude, *live.ProviderSessionID); held {
		t.Fatal("an ended session holds its conversation")
	}
	if _, held, _ := f.LiveConversationHolder(f.ctx, store.ProviderClaude, ""); held {
		t.Fatal("no ID is held")
	}
}

// An approval of kind relaunch is decided into the lane's next generation, with its launch ID; one whose lane moved
// on in between is canceled with lane_changed.
func TestApprovingARelaunchStartsTheLanesNextGeneration(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "demo")
	coord := f.started(t, m.ID, p.ID, 1)
	worker := f.started(t, m.ID, p.ID, 2)
	f.end(t, worker.LaneID, store.EndExited)

	ask := func(launchID string) store.Approval {
		a, created, err := f.CreateApproval(f.ctx, store.NewApproval{
			ProjectID: p.ID, RequestedByLaneID: coord.LaneID, LaunchID: launchID, Request: json.RawMessage(`{"kind":"relaunch"}`),
			Provider: store.ProviderCodex, MachineID: m.ID, Kind: store.ApprovalKindRelaunch, LaneID: worker.LaneID, Generation: 1, Resume: true,
		})
		if err != nil || !created || a.Kind != store.ApprovalKindRelaunch {
			t.Fatalf("approval = %+v, %v, %v", a, created, err)
		}
		return a
	}
	a := ask(f.NewID())
	evs, _ := f.EventsForSubject(f.ctx, store.Subject{Kind: store.SubjectApproval, ID: a.ID}, 0, 10)
	if jsonField(t, evs[0].Data, "kind") != "relaunch" || jsonField(t, evs[0].Data, "lane_id") != worker.LaneID ||
		jsonField(t, evs[0].Data, "resume") != true || jsonField(t, evs[0].Data, "generation") != float64(1) {
		t.Fatalf("approval.requested = %s", evs[0].Data)
	}
	decided, s, err := f.DecideApproval(f.ctx, a.ID, store.Decision{
		Approve: true, By: owner, RelaunchFrom: 1,
		Relaunch: &store.Relaunch{LaneID: worker.LaneID, Reason: store.StartResume, Spec: json.RawMessage(`{}`), PromptBytes: 0},
	})
	if err != nil || s == nil {
		t.Fatalf("decide = %v, %v", s, err)
	}
	if decided.State != store.ApprovalApproved || *decided.ResultingLaneID != worker.LaneID || s.Generation != 2 ||
		*s.LaunchID != a.LaunchID || *s.ApprovalID != a.ID || s.State != store.StatePending {
		t.Fatalf("approval = %+v, session = %+v", decided, s)
	}
	gens, _ := f.ListGenerations(f.ctx, worker.LaneID)
	if len(gens) != 2 || gens[1].StartReason != store.StartResume {
		t.Fatalf("generations = %+v", gens)
	}

	// A second approval named generation 1, but the lane is live at generation 2 now.
	stale := ask(f.NewID())
	_, s, err = f.DecideApproval(f.ctx, stale.ID, store.Decision{
		Approve: true, By: owner, RelaunchFrom: 1,
		Relaunch: &store.Relaunch{LaneID: worker.LaneID, Reason: store.StartRelaunch, Spec: json.RawMessage(`{}`)},
	})
	if !errors.Is(err, store.ErrApprovalLaneChanged) || s != nil {
		t.Fatalf("a stale relaunch = %v, %v", s, err)
	}
	got, _ := f.GetApproval(f.ctx, stale.ID)
	if got.State != store.ApprovalCanceled {
		t.Fatalf("stale approval = %+v", got)
	}
	evs, _ = f.EventsForSubject(f.ctx, store.Subject{Kind: store.SubjectApproval, ID: stale.ID}, 0, 10)
	if last := evs[len(evs)-1]; last.Type != "approval.canceled" || jsonField(t, last.Data, "reason") != "lane_changed" {
		t.Fatalf("events = %+v", evs)
	}
}

// coordinator_restart_resume is a project setting: a change writes project.updated, the same value writes nothing.
func TestCoordinatorRestartResumeIsAProjectSetting(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "demo")
	if p.CoordinatorRestartResume {
		t.Fatal("on by default")
	}
	on := true
	got, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{CoordinatorRestartResume: &on}, owner)
	if err != nil || !got.CoordinatorRestartResume {
		t.Fatalf("update = %+v, %v", got, err)
	}
	before := f.countEvents(t, "project.updated")
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{CoordinatorRestartResume: &on}, owner); err != nil {
		t.Fatal(err)
	}
	if f.countEvents(t, "project.updated") != before {
		t.Fatal("the same value wrote an event")
	}
}
