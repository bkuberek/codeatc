package store_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestDiscoverSessionIsKeyedByProcess(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "gamma")
	pid, started := 4242, f.ms()
	d := store.Discovered{
		MachineID: m.ID, Provider: store.ProviderClaude, State: store.StateWorking, StateSource: store.StateSourceTranscript,
		ProviderSessionID: "sess-1", PID: &pid, ProcessStartedAt: &started, TerminalKind: "tmux",
		TmuxSocket: "/tmp/tmux-501/default", TmuxTarget: "main:@1.%1", CWD: "/home/user/repo", Title: "demo",
		Model: "opus", Subagents: 2, Messaging: json.RawMessage(`{"socket_path":"/tmp/cc-socks/4242.sock"}`),
		Warnings: []string{"untested cli"},
	}
	s, created, err := f.DiscoverSession(f.ctx, d)
	if err != nil || !created {
		t.Fatalf("DiscoverSession = %v, created=%v", err, created)
	}
	if len(s.LaneID) != 26 || s.Kind != store.KindObserved || s.Role != store.RoleDriven || s.Generation != 1 ||
		s.State != store.StateWorking || *s.ProviderSessionID != "sess-1" || s.Subagents != 2 || s.Warnings[0] != "untested cli" {
		t.Fatalf("session = %+v", s)
	}
	gens, _ := f.ListGenerations(f.ctx, s.LaneID)
	if len(gens) != 1 || gens[0].StartReason != store.StartDiscovered || *gens[0].ProviderSessionID != "sess-1" {
		t.Fatalf("generations = %+v", gens)
	}
	f.hasEvents(t, store.SubjectSession, s.LaneID, "session.discovered")

	// The same process key returns the same lane and writes no second event.
	again, created, err := f.DiscoverSession(f.ctx, d)
	if err != nil || created || again.LaneID != s.LaneID {
		t.Fatalf("second DiscoverSession = %+v created=%v err=%v", again.LaneID, created, err)
	}
	if n := len(f.eventTypes(t, store.SubjectSession, s.LaneID)); n != 1 {
		t.Fatalf("events = %d, want 1", n)
	}
	// A different start time for the same pid is a different process (pid reuse).
	reused := d
	later := started + 5000
	reused.ProcessStartedAt = &later
	other, created, err := f.DiscoverSession(f.ctx, reused)
	if err != nil || !created || other.LaneID == s.LaneID {
		t.Fatalf("reused pid = %+v created=%v err=%v", other.LaneID, created, err)
	}
	if got, err := f.FindLiveSessionByProcess(f.ctx, m.ID, pid, started); err != nil || got.LaneID != s.LaneID {
		t.Fatalf("FindLiveSessionByProcess = %v, %v", got.LaneID, err)
	}
}

func TestDiscoverSessionValidates(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "gamma")
	pid := 1
	for name, d := range map[string]store.Discovered{
		"pid without start": {MachineID: m.ID, Provider: "claude", State: "idle", PID: &pid},
		"pending":           {MachineID: m.ID, Provider: "claude", State: "pending"},
		"no state":          {MachineID: m.ID, Provider: "claude"},
	} {
		if _, _, err := f.DiscoverSession(f.ctx, d); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	if _, _, err := f.DiscoverSession(f.ctx, store.Discovered{MachineID: "missing", Provider: "claude", State: "idle"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown machine: err = %v, want ErrNotFound", err)
	}
}

func TestEndedSessionFreesItsProcessKey(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "gamma")
	s := f.observed(t, m.ID, 77)
	if _, changed, err := f.EndSession(f.ctx, s.LaneID, store.EndParams{Reason: store.EndProcessGone}); err != nil || !changed {
		t.Fatalf("EndSession = %v, %v", changed, err)
	}
	// The same key may start a new lane once the first has ended.
	started := *s.ProcessStartedAt
	pid := 77
	again, created, err := f.DiscoverSession(f.ctx, store.Discovered{
		MachineID: m.ID, Provider: store.ProviderClaude, State: store.StateIdle, PID: &pid, ProcessStartedAt: &started,
	})
	if err != nil || !created || again.LaneID == s.LaneID {
		t.Fatalf("rediscovery = %+v created=%v err=%v", again.LaneID, created, err)
	}
}

func TestCreateLaunchIsIdempotentOnLaunchID(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "ropeshift")
	req := store.LaunchRequest{
		LaunchID: "launch-1", MachineID: m.ID, ProjectID: p.ID, Provider: store.ProviderCodex, Role: store.RoleWorker,
		Spec: json.RawMessage(`{"prompt":"go"}`), IssueRef: "cfg-42", Branch: "lab/cfg-42", Mode: "worktree",
		PromptBytes: 2, RequestedBy: store.OwnerActor(owner),
	}
	before, _ := f.GetMachine(f.ctx, m.ID)
	s, created, err := f.CreateLaunch(f.ctx, req)
	if err != nil || !created {
		t.Fatalf("CreateLaunch = %v created=%v", err, created)
	}
	if s.State != store.StatePending || s.Kind != store.KindManaged || *s.LaunchID != "launch-1" || s.Generation != 1 ||
		*s.LaunchExpiresAt != f.ms()+store.DefaultLaunchTTL.Milliseconds() || *s.IssueRef != "cfg-42" {
		t.Fatalf("session = %+v", s)
	}
	after, _ := f.GetMachine(f.ctx, m.ID)
	if after.DesiredRev <= before.DesiredRev {
		t.Fatalf("desired_rev %d -> %d: the machine was not told", before.DesiredRev, after.DesiredRev)
	}
	gens, _ := f.ListGenerations(f.ctx, s.LaneID)
	if len(gens) != 1 || gens[0].StartReason != store.StartInitial {
		t.Fatalf("generations = %+v", gens)
	}
	evs, _ := f.EventsForSubject(f.ctx, store.Subject{Kind: store.SubjectSession, ID: s.LaneID}, 0, 10)
	if len(evs) != 1 || evs[0].Type != "session.launch_requested" || jsonField(t, evs[0].Data, "mode") != "worktree" ||
		jsonField(t, evs[0].Data, "prompt_bytes") != float64(2) {
		t.Fatalf("events = %+v", evs)
	}

	// A retry reuses the session, writes nothing, and does not bump the revision again.
	again, created, err := f.CreateLaunch(f.ctx, req)
	if err != nil || created || again.LaneID != s.LaneID {
		t.Fatalf("retry = %v created=%v err=%v", again.LaneID, created, err)
	}
	if n := len(f.eventTypes(t, store.SubjectSession, s.LaneID)); n != 1 {
		t.Fatalf("events after retry = %d, want 1", n)
	}
	if again2, _ := f.GetMachine(f.ctx, m.ID); again2.DesiredRev != after.DesiredRev {
		t.Fatal("a retried launch bumped the desired revision")
	}
}

func TestCreateLaunchValidates(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	base := store.LaunchRequest{LaunchID: "l", MachineID: m.ID, Provider: "codex", Role: store.RoleWorker}
	tests := map[string]func(*store.LaunchRequest){
		"no launch id":    func(r *store.LaunchRequest) { r.LaunchID = "" },
		"driven role":     func(r *store.LaunchRequest) { r.Role = store.RoleDriven },
		"expiry in past":  func(r *store.LaunchRequest) { r.ExpiresAt = f.ms() - 1 },
		"expiry too far":  func(r *store.LaunchRequest) { r.ExpiresAt = f.ms() + 25*time.Hour.Milliseconds() },
		"unknown machine": func(r *store.LaunchRequest) { r.MachineID = "nope" },
		"unknown provider": func(r *store.LaunchRequest) {
			r.Provider = "gemini"
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			r := base
			mutate(&r)
			if _, _, err := f.CreateLaunch(f.ctx, r); err == nil {
				t.Fatal("CreateLaunch succeeded, want an error")
			}
		})
	}
}

func TestLaunchStartedMovesPendingToStarting(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "ropeshift")
	s := f.launch(t, m.ID, p.ID)

	l := store.LaunchStarted{
		LaunchID: *s.LaunchID, PID: 9001, ProcessStartedAt: f.ms(), TmuxSocket: "/tmp/tmux-1000/codeatc",
		TmuxConsole: true, TmuxTarget: "lab-x:@1.%1", CWD: "/wt", WorktreePath: "/wt", Branch: "lab/x", CLIVersion: "2.1.346",
	}
	got, changed, err := f.ApplyLaunchStarted(f.ctx, l)
	if err != nil || !changed {
		t.Fatalf("ApplyLaunchStarted = %v, changed=%v", err, changed)
	}
	if got.State != store.StateStarting || *got.PID != 9001 || !got.TmuxConsole || *got.TerminalKind != "tmux" ||
		got.WorktreeState != store.WorktreePresent || *got.CLIVersion != "2.1.346" || *got.StateSource != store.StateSourceProcess {
		t.Fatalf("session = %+v", got)
	}
	f.hasEvents(t, store.SubjectSession, s.LaneID, "session.launch_requested", "session.state_changed")

	// The same report again changes nothing.
	again, changed, err := f.ApplyLaunchStarted(f.ctx, l)
	if err != nil || changed || again.State != store.StateStarting {
		t.Fatalf("repeat = %+v changed=%v err=%v", again.State, changed, err)
	}
	if _, _, err := f.ApplyLaunchStarted(f.ctx, store.LaunchStarted{LaunchID: "unknown"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown launch = %v, want ErrNotFound", err)
	}
	if ds, _ := f.DesiredLaunches(f.ctx, m.ID); len(ds) != 0 {
		t.Fatalf("desired launches after start = %d, want 0", len(ds))
	}
}

// Discovery can see a launched process before atcd reports the launch. The
// process key is unique among live sessions, so the report is refused and the
// transaction leaves the pending launch as it was.
func TestLaunchStartedRefusesAProcessDiscoveryAlreadyClaimed(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	obs := f.observed(t, m.ID, 4321)
	launch := f.launch(t, m.ID, "")

	_, changed, err := f.ApplyLaunchStarted(f.ctx, store.LaunchStarted{
		LaunchID: *launch.LaunchID, PID: 4321, ProcessStartedAt: *obs.ProcessStartedAt,
	})
	if !errors.Is(err, store.ErrConflict) || changed {
		t.Fatalf("ApplyLaunchStarted = changed=%v err=%v, want ErrConflict", changed, err)
	}
	if got, _ := f.GetSession(f.ctx, launch.LaneID); got.State != store.StatePending {
		t.Fatalf("launch state = %s, want pending", got.State)
	}
}

func TestLaunchFailureAndExpiry(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "ropeshift")

	failed := f.launch(t, m.ID, p.ID)
	s, changed, err := f.FailLaunch(f.ctx, *failed.LaunchID, "cli_missing", 0)
	if err != nil || !changed || s.State != store.StateEnded || *s.EndReason != store.EndLaunchFailed {
		t.Fatalf("FailLaunch = %+v changed=%v err=%v", s.State, changed, err)
	}
	if _, changed, _ := f.FailLaunch(f.ctx, *failed.LaunchID, "cli_missing", 0); changed {
		t.Fatal("a second failure changed the session")
	}

	expired := f.launch(t, m.ID, p.ID)
	live := f.launch(t, m.ID, p.ID)
	if ended, err := f.ExpireLaunches(f.ctx); err != nil || len(ended) != 0 {
		t.Fatalf("ExpireLaunches too early = %d, %v", len(ended), err)
	}
	f.clock.Advance(store.DefaultLaunchTTL + time.Second)
	// One launch is picked up in time.
	if _, _, err := f.ApplyLaunchStarted(f.ctx, store.LaunchStarted{LaunchID: *live.LaunchID, PID: 5, ProcessStartedAt: f.ms()}); err != nil {
		t.Fatal(err)
	}
	ended, err := f.ExpireLaunches(f.ctx)
	if err != nil || len(ended) != 1 || ended[0].LaneID != expired.LaneID {
		t.Fatalf("ExpireLaunches = %+v, %v", ended, err)
	}
	if *ended[0].EndReason != store.EndLaunchExpired {
		t.Fatalf("end reason = %s", *ended[0].EndReason)
	}
	f.hasEvents(t, store.SubjectSession, expired.LaneID, "session.launch_requested", "session.launch_failed")
	evs, _ := f.EventsOfType(f.ctx, "session.launch_failed", 0, 10)
	if len(evs) != 1 || evs[0].ActorKind != store.ActorSystem || jsonField(t, evs[0].Data, "code") != "launch_expired" {
		t.Fatalf("launch_failed events = %+v", evs)
	}
	if s, _ := f.GetSession(f.ctx, live.LaneID); s.State != store.StateStarting {
		t.Fatalf("the started launch was ended: %s", s.State)
	}
	if again, _ := f.ExpireLaunches(f.ctx); len(again) != 0 {
		t.Fatal("expired launches ended twice")
	}
}

// LaunchFailures reads the latest session.launch_failed of each lane's current generation, and none of an earlier
// generation.
func TestLaunchFailuresOfTheCurrentGeneration(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "ropeshift")
	failed := func(s store.Session, code, detail string, at int64) {
		t.Helper()
		if _, err := f.AppendEvent(f.ctx, store.NewEvent{
			Type: "session.launch_failed", Actor: store.MachineActor(m.ID), Subject: store.Subject{Kind: store.SubjectSession, ID: s.LaneID},
			Data: map[string]any{"launch_id": *s.LaunchID, "code": code, "detail": detail}, OccurredAt: &at,
		}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := f.FailLaunch(f.ctx, *s.LaunchID, code, at); err != nil {
			t.Fatal(err)
		}
	}

	a := f.launch(t, m.ID, p.ID)
	b := f.launch(t, m.ID, p.ID)
	quiet := f.launch(t, m.ID, p.ID)
	failed(a, "lane_busy", "", 1000)
	failed(b, "cli_missing", "claude is not on PATH", 2000)
	got, err := f.LaunchFailures(f.ctx, []string{a.LaneID, b.LaneID, quiet.LaneID})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[a.LaneID].Code != "lane_busy" || got[b.LaneID] != (store.LaunchFailure{
		LaneID: b.LaneID, Code: "cli_missing", Detail: "claude is not on PATH", OccurredAt: 2000,
	}) {
		t.Fatalf("LaunchFailures = %+v", got)
	}

	// The next generation has not failed: the failure of the last one is not its own.
	again, err := f.RelaunchSession(f.ctx, store.Relaunch{LaneID: b.LaneID, LaunchID: f.NewID(), Reason: store.StartRelaunch, RequestedBy: store.OwnerActor(owner)})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := f.LastLaunchFailure(f.ctx, b.LaneID); err != nil || ok {
		t.Fatalf("LastLaunchFailure of a new generation = %v, %v", ok, err)
	}
	failed(again, "not_logged_in", "run claude /login", 3000)
	if last, ok, err := f.LastLaunchFailure(f.ctx, b.LaneID); err != nil || !ok || last.Code != "not_logged_in" || last.OccurredAt != 3000 {
		t.Fatalf("LastLaunchFailure = %+v %v %v", last, ok, err)
	}
	if none, err := f.LaunchFailures(f.ctx, nil); err != nil || len(none) != 0 {
		t.Fatalf("LaunchFailures of no lane = %+v, %v", none, err)
	}
}

func TestSetSessionStateRules(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "gamma")
	s := f.observed(t, m.ID, 10) // idle

	got, changed, err := f.SetSessionState(f.ctx, s.LaneID, store.StateChange{
		To: store.StateWorking, Reason: "turn_started", Source: store.StateSourceTranscript,
	})
	if err != nil || !changed || got.State != store.StateWorking || *got.StateReason != "turn_started" {
		t.Fatalf("idle -> working = %+v changed=%v err=%v", got.State, changed, err)
	}
	evs, _ := f.EventsOfType(f.ctx, "session.state_changed", 0, 10)
	if len(evs) != 1 || jsonField(t, evs[0].Data, "from") != "idle" || jsonField(t, evs[0].Data, "to") != "working" {
		t.Fatalf("events = %+v", evs)
	}
	// Same state: nothing changes, nothing is written.
	if _, changed, err := f.SetSessionState(f.ctx, s.LaneID, store.StateChange{To: store.StateWorking}); err != nil || changed {
		t.Fatalf("same state: changed=%v err=%v", changed, err)
	}
	if n := f.countEvents(t, "session.state_changed"); n != 1 {
		t.Fatalf("state_changed events = %d, want 1", n)
	}
	// G43: a compaction keeps the state working but is kept as a change, as is its end.
	got, changed, err = f.SetSessionState(f.ctx, s.LaneID, store.StateChange{To: store.StateWorking, Reason: "compacting", Source: store.StateSourceProcess, At: got.StateAt + 1})
	if err != nil || !changed || got.State != store.StateWorking || got.StateReason == nil || *got.StateReason != "compacting" {
		t.Fatalf("working -> working (compacting) = %+v changed=%v err=%v", got.StateReason, changed, err)
	}
	got, changed, err = f.SetSessionState(f.ctx, s.LaneID, store.StateChange{To: store.StateWorking, Reason: "turn_started", Source: store.StateSourceRegistry, At: got.StateAt + 1})
	if err != nil || !changed || *got.StateReason != "turn_started" {
		t.Fatalf("compaction ended = %+v changed=%v err=%v", got.StateReason, changed, err)
	}
	if evs, _ := f.EventsOfType(f.ctx, "session.state_changed", 0, 10); len(evs) != 3 || jsonField(t, evs[1].Data, "reason") != "compacting" || jsonField(t, evs[1].Data, "from") != "working" {
		t.Fatalf("events = %+v", evs)
	}
	// Another reason within the same state is still no change.
	if _, changed, err := f.SetSessionState(f.ctx, s.LaneID, store.StateChange{To: store.StateWorking, Reason: "other", At: got.StateAt + 1}); err != nil || changed {
		t.Fatalf("same state, another reason: changed=%v err=%v", changed, err)
	}

	for _, to := range []string{store.StatePending, store.StateEnded, "paused"} {
		if _, _, err := f.SetSessionState(f.ctx, s.LaneID, store.StateChange{To: to, At: s.StateAt - 1}); !errors.Is(err, store.ErrInvalidTransition) {
			t.Errorf("-> %s: err = %v, want ErrInvalidTransition", to, err)
		}
	}
	if _, _, err := f.EndSession(f.ctx, s.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.SetSessionState(f.ctx, s.LaneID, store.StateChange{To: store.StateIdle}); !errors.Is(err, store.ErrInvalidTransition) {
		t.Fatalf("ended -> idle: err = %v, want ErrInvalidTransition", err)
	}
}

func TestEndSession(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "gamma")
	s := f.observed(t, m.ID, 10)
	code := 1
	got, changed, err := f.EndSession(f.ctx, s.LaneID, store.EndParams{
		Reason: store.EndExited, ExitCode: &code, Signal: "SIGTERM", Source: store.StateSourceProcess,
	})
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	if got.State != store.StateEnded || *got.EndReason != store.EndExited || got.EndedAt == nil || *got.StateSource != store.StateSourceProcess {
		t.Fatalf("session = %+v", got)
	}
	gens, _ := f.ListGenerations(f.ctx, s.LaneID)
	if gens[0].EndedAt == nil || *gens[0].EndReason != store.EndExited {
		t.Fatalf("generation not closed: %+v", gens[0])
	}
	evs, _ := f.EventsOfType(f.ctx, "session.ended", 0, 10)
	if len(evs) != 1 || jsonField(t, evs[0].Data, "exit_code") != float64(1) || jsonField(t, evs[0].Data, "signal") != "SIGTERM" {
		t.Fatalf("events = %+v", evs)
	}
	if _, changed, err := f.EndSession(f.ctx, s.LaneID, store.EndParams{Reason: store.EndKilled}); err != nil || changed {
		t.Fatalf("ending an ended session: changed=%v err=%v", changed, err)
	}
	if _, _, err := f.EndSession(f.ctx, s.LaneID, store.EndParams{Reason: "bored"}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("unknown reason: %v", err)
	}
	if again, _ := f.GetSession(f.ctx, s.LaneID); *again.EndReason != store.EndExited {
		t.Fatal("end reason was overwritten")
	}
}

func TestStartGenerationFollowsClear(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "gamma")
	s := f.observed(t, m.ID, 10)

	got, err := f.StartGeneration(f.ctx, s.LaneID, store.GenerationStart{Reason: store.StartClear, ProviderSessionID: "sess-2"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Generation != 2 || *got.ProviderSessionID != "sess-2" {
		t.Fatalf("session = gen %d id %v", got.Generation, got.ProviderSessionID)
	}
	gens, _ := f.ListGenerations(f.ctx, s.LaneID)
	if len(gens) != 2 || gens[0].EndedAt == nil || *gens[0].EndReason != store.StartClear || gens[1].StartReason != store.StartClear {
		t.Fatalf("generations = %+v", gens)
	}
	evs, _ := f.EventsOfType(f.ctx, "session.generation_started", 0, 10)
	if len(evs) != 1 || jsonField(t, evs[0].Data, "previous_session_id") != *s.ProviderSessionID {
		t.Fatalf("events = %+v", evs)
	}
	for _, reason := range []string{store.StartInitial, store.StartDiscovered, "bogus"} {
		if _, err := f.StartGeneration(f.ctx, s.LaneID, store.GenerationStart{Reason: reason}); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("reason %s: err = %v, want ErrInvalid", reason, err)
		}
	}
	if _, _, err := f.EndSession(f.ctx, s.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.StartGeneration(f.ctx, s.LaneID, store.GenerationStart{Reason: store.StartClear}); !errors.Is(err, store.ErrInvalidTransition) {
		t.Fatalf("generation of an ended lane: %v", err)
	}
}

func TestBindProviderSession(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	s := f.started(t, m.ID, "", 7)
	changed, err := f.BindProviderSession(f.ctx, s.LaneID, 1, "codex-thread-1")
	if err != nil || !changed {
		t.Fatalf("bind = %v, %v", changed, err)
	}
	got, _ := f.GetSession(f.ctx, s.LaneID)
	gens, _ := f.ListGenerations(f.ctx, s.LaneID)
	if *got.ProviderSessionID != "codex-thread-1" || *gens[0].ProviderSessionID != "codex-thread-1" {
		t.Fatalf("session %v, generation %v", got.ProviderSessionID, gens[0].ProviderSessionID)
	}
	if changed, _ := f.BindProviderSession(f.ctx, s.LaneID, 1, "codex-thread-1"); changed {
		t.Fatal("binding the same ID reported a change")
	}
	if changed, _ := f.BindProviderSession(f.ctx, s.LaneID, 5, "stale"); changed {
		t.Fatal("a fact for another generation was applied")
	}
	if got, _ := f.GetSession(f.ctx, s.LaneID); *got.ProviderSessionID != "codex-thread-1" {
		t.Fatalf("provider session = %v", got.ProviderSessionID)
	}
}

func TestRequestStop(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "ropeshift")

	t.Run("managed session", func(t *testing.T) {
		s := f.started(t, m.ID, p.ID, 100)
		got, changed, err := f.RequestStop(f.ctx, s.LaneID, store.StopRequest{Mode: store.StopGraceful, By: store.OwnerActor(owner)})
		if err != nil || !changed || *got.StopMode != store.StopGraceful || *got.StopRequestedBy != "owner:"+owner {
			t.Fatalf("RequestStop = %+v changed=%v err=%v", got.StopMode, changed, err)
		}
		if stops, _ := f.DesiredStops(f.ctx, m.ID); len(stops) != 1 || stops[0].LaneID != s.LaneID {
			t.Fatalf("desired stops = %+v", stops)
		}
		if _, changed, _ := f.RequestStop(f.ctx, s.LaneID, store.StopRequest{Mode: store.StopGraceful, By: store.OwnerActor(owner)}); changed {
			t.Fatal("a repeated graceful stop changed the session")
		}
		got, changed, _ = f.RequestStop(f.ctx, s.LaneID, store.StopRequest{Mode: store.StopKill, By: store.OwnerActor(owner)})
		if !changed || *got.StopMode != store.StopKill {
			t.Fatalf("kill did not escalate: %v changed=%v", got.StopMode, changed)
		}
		if _, changed, _ := f.RequestStop(f.ctx, s.LaneID, store.StopRequest{Mode: store.StopGraceful, By: store.OwnerActor(owner)}); changed {
			t.Fatal("a graceful stop downgraded a kill")
		}
		f.hasEvents(t, store.SubjectSession, s.LaneID, "session.stop_requested", "session.stop_requested")
	})
	t.Run("observed needs confirmation", func(t *testing.T) {
		s := f.observed(t, m.ID, 200)
		if _, _, err := f.RequestStop(f.ctx, s.LaneID, store.StopRequest{Mode: store.StopGraceful, By: store.OwnerActor(owner)}); !errors.Is(err, store.ErrNotConfirmed) {
			t.Fatalf("unconfirmed = %v, want ErrNotConfirmed", err)
		}
		if _, changed, err := f.RequestStop(f.ctx, s.LaneID, store.StopRequest{Mode: store.StopGraceful, By: store.OwnerActor(owner), ObservedConfirmed: true}); err != nil || !changed {
			t.Fatalf("confirmed = changed=%v err=%v", changed, err)
		}
	})
	t.Run("pending launch ends at once", func(t *testing.T) {
		s := f.launch(t, m.ID, p.ID)
		got, _, err := f.RequestStop(f.ctx, s.LaneID, store.StopRequest{Mode: store.StopGraceful, By: store.OwnerActor(owner)})
		if err != nil || got.State != store.StateEnded || *got.EndReason != store.EndStopped {
			t.Fatalf("pending stop = %+v, %v", got.State, err)
		}
	})
	t.Run("ended session", func(t *testing.T) {
		s := f.observed(t, m.ID, 300)
		if _, _, err := f.EndSession(f.ctx, s.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
			t.Fatal(err)
		}
		if _, changed, err := f.RequestStop(f.ctx, s.LaneID, store.StopRequest{Mode: store.StopKill, By: store.OwnerActor(owner), ObservedConfirmed: true}); err != nil || changed {
			t.Fatalf("stop of an ended session: changed=%v err=%v", changed, err)
		}
	})
	t.Run("bad mode", func(t *testing.T) {
		if _, _, err := f.RequestStop(f.ctx, "x", store.StopRequest{Mode: "polite"}); !errors.Is(err, store.ErrInvalid) {
			t.Fatalf("err = %v, want ErrInvalid", err)
		}
	})
}

func TestRelaunchStartsTheNextGeneration(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "ropeshift")
	s := f.started(t, m.ID, p.ID, 100)
	if _, err := f.RelaunchSession(f.ctx, store.Relaunch{LaneID: s.LaneID, LaunchID: "again", Reason: store.StartResume}); !errors.Is(err, store.ErrInvalidTransition) {
		t.Fatalf("relaunch of a live lane = %v, want ErrInvalidTransition", err)
	}
	if _, err := f.BindProviderSession(f.ctx, s.LaneID, 1, "provider-one"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.EndSession(f.ctx, s.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	got, err := f.RelaunchSession(f.ctx, store.Relaunch{
		LaneID: s.LaneID, LaunchID: "again", Reason: store.StartResume, Spec: json.RawMessage(`{"resume":"x"}`),
		RequestedBy: store.OwnerActor(owner),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.StatePending || got.Generation != 2 || *got.LaunchID != "again" || got.PID != nil || got.EndedAt != nil || got.EndReason != nil {
		t.Fatalf("session = %+v", got)
	}
	if got.ProviderSessionID != nil {
		t.Fatalf("the new generation holds the old provider session %q", *got.ProviderSessionID)
	}
	gens, _ := f.ListGenerations(f.ctx, s.LaneID)
	if len(gens) != 2 || gens[1].StartReason != store.StartResume {
		t.Fatalf("generations = %+v", gens)
	}
	if ds, _ := f.DesiredLaunches(f.ctx, m.ID); len(ds) != 1 || ds[0].LaneID != s.LaneID {
		t.Fatalf("desired launches = %+v", ds)
	}
	f.hasEvents(t, store.SubjectSession, s.LaneID, "session.ended", "session.launch_requested", "session.generation_started")
	obs := f.observed(t, m.ID, 55)
	if _, err := f.RelaunchSession(f.ctx, store.Relaunch{LaneID: obs.LaneID, LaunchID: "x", Reason: store.StartResume}); !errors.Is(err, store.ErrInvalidTransition) {
		t.Fatalf("relaunch of an observed lane = %v", err)
	}
}

func TestUpdateSessionPatchesAndThrottlesActivityEvents(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "gamma")
	s := f.observed(t, m.ID, 10)
	act := f.ms()

	got, err := f.UpdateSession(f.ctx, s.LaneID, store.SessionUpdate{
		Model: ptr("opus"), Branch: ptr("main"), Subagents: ptr(3), Warnings: ptr([]string{"w1"}),
		LastActivityAt: &act, Messaging: json.RawMessage(`{"queue_capable":true}`), TmuxConsole: ptr(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	if *got.Model != "opus" || got.Subagents != 3 || got.Warnings[0] != "w1" || *got.LastActivityAt != act ||
		!got.TmuxConsole || *got.CWD != "/home/user/repo" || jsonField(t, got.Messaging, "queue_capable") != true {
		t.Fatalf("session = %+v", got)
	}
	if n := f.countEvents(t, "session.activity"); n != 1 {
		t.Fatalf("activity events = %d, want 1", n)
	}
	// Within a minute: patched, but no new event.
	f.clock.Advance(30 * time.Second)
	later := f.ms()
	if _, err := f.UpdateSession(f.ctx, s.LaneID, store.SessionUpdate{LastActivityAt: &later}); err != nil {
		t.Fatal(err)
	}
	if n := f.countEvents(t, "session.activity"); n != 1 {
		t.Fatalf("activity events within a minute = %d, want 1", n)
	}
	f.clock.Advance(31 * time.Second)
	later = f.ms()
	if _, err := f.UpdateSession(f.ctx, s.LaneID, store.SessionUpdate{LastActivityAt: &later}); err != nil {
		t.Fatal(err)
	}
	if n := f.countEvents(t, "session.activity"); n != 2 {
		t.Fatalf("activity events after a minute = %d, want 2", n)
	}
	// A patch without activity writes no event; an empty warnings list clears them.
	got, err = f.UpdateSession(f.ctx, s.LaneID, store.SessionUpdate{Warnings: ptr([]string{})})
	if err != nil || len(got.Warnings) != 0 {
		t.Fatalf("warnings = %v, %v", got.Warnings, err)
	}
	if n := f.countEvents(t, "session.activity"); n != 2 {
		t.Fatalf("activity events = %d, want 2", n)
	}
}

func TestListAndCountSessions(t *testing.T) {
	f := newFixture(t)
	alpha, beta := f.machine(t, "alpha"), f.machine(t, "beta")
	p := f.project(t, "ropeshift")
	w1 := f.started(t, alpha.ID, p.ID, 1)
	f.started(t, alpha.ID, p.ID, 2)
	f.started(t, beta.ID, p.ID, 3)
	f.observed(t, alpha.ID, 4)
	if _, _, err := f.EndSession(f.ctx, w1.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}

	count := func(filter store.SessionFilter) int {
		t.Helper()
		n, err := f.CountSessions(f.ctx, filter)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(store.SessionFilter{}); n != 4 {
		t.Fatalf("all = %d", n)
	}
	if n := count(store.SessionFilter{ProjectID: p.ID, Role: store.RoleWorker, Live: true}); n != 2 {
		t.Fatalf("live workers of the project = %d, want 2", n)
	}
	if n := count(store.SessionFilter{MachineID: alpha.ID, Role: store.RoleWorker, Live: true}); n != 1 {
		t.Fatalf("live workers on alpha = %d, want 1", n)
	}
	if n := count(store.SessionFilter{Kind: store.KindObserved}); n != 1 {
		t.Fatalf("observed = %d", n)
	}
	if n := count(store.SessionFilter{States: []string{store.StateEnded}}); n != 1 {
		t.Fatalf("ended = %d", n)
	}
	if n := count(store.SessionFilter{Kind: store.KindManaged, CreatedSince: f.ms() + 1}); n != 0 {
		t.Fatalf("launches since the future = %d", n)
	}
	list, err := f.ListSessions(f.ctx, store.SessionFilter{MachineID: beta.ID})
	if err != nil || len(list) != 1 || list[0].MachineID != beta.ID {
		t.Fatalf("ListSessions = %+v, %v", list, err)
	}
	got, err := f.GetSessionByLaunchID(f.ctx, *w1.LaunchID)
	if err != nil || got.LaneID != w1.LaneID {
		t.Fatalf("GetSessionByLaunchID = %v, %v", got.LaneID, err)
	}
	if _, err := f.GetSession(f.ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetSession missing = %v", err)
	}
}

func TestWorktreeOutcome(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	s := f.started(t, m.ID, "", 1)
	if err := f.WorktreeOutcome(f.ctx, s.LaneID, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetSession(f.ctx, s.LaneID); got.WorktreeState != store.WorktreeKept {
		t.Fatalf("state = %s", got.WorktreeState)
	}
	if err := f.WorktreeOutcome(f.ctx, s.LaneID, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetSession(f.ctx, s.LaneID); got.WorktreeState != store.WorktreeRemoved {
		t.Fatalf("state = %s", got.WorktreeState)
	}
	if err := f.WorktreeOutcome(f.ctx, "missing", true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestSetSessionStateRejectsStaleSnapshotUnderLock(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	s := f.observed(t, m.ID, 10)
	newer := s.StateAt + 20
	if _, changed, err := f.SetSessionState(f.ctx, s.LaneID, store.StateChange{To: store.StateWorking, At: newer}); err != nil || !changed {
		t.Fatalf("new state: %v %v", changed, err)
	}
	for _, at := range []int64{newer - 10, newer} {
		got, changed, err := f.SetSessionState(f.ctx, s.LaneID, store.StateChange{To: store.StateIdle, At: at})
		if err != nil || changed || got.State != store.StateWorking || got.StateAt != newer {
			t.Fatalf("stale write: %+v %v %v", got, changed, err)
		}
	}
}

// A launch stores the lane it escalates in its transaction, and a relaunch of that launch keeps it (migration 0058;
// coordinators.md, "Escalation").
func TestALaunchKeepsTheLaneItEscalates(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "example")
	failed := f.launch(t, m.ID, p.ID)
	if failed.EscalatedFromLaneID != nil {
		t.Fatalf("a launch that escalates nothing: %v", *failed.EscalatedFromLaneID)
	}
	up, created, err := f.CreateLaunch(f.ctx, store.LaunchRequest{
		LaunchID: f.NewID(), MachineID: m.ID, ProjectID: p.ID, Provider: store.ProviderCodex, Role: store.RoleWorker,
		Spec: json.RawMessage(`{"prompt":"hi"}`), RequestedBy: store.OwnerActor(owner), Tier: "deep", EscalatedFromLaneID: failed.LaneID,
	})
	if err != nil || !created || up.EscalatedFromLaneID == nil || *up.EscalatedFromLaneID != failed.LaneID {
		t.Fatalf("escalation: %+v, created %v, %v", up.EscalatedFromLaneID, created, err)
	}
	if _, _, err := f.EndSession(f.ctx, up.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	again, err := f.RelaunchSession(f.ctx, store.Relaunch{LaneID: up.LaneID, LaunchID: f.NewID(), Reason: store.StartRelaunch, RequestedBy: store.OwnerActor(owner)})
	if err != nil || again.EscalatedFromLaneID == nil || *again.EscalatedFromLaneID != failed.LaneID {
		t.Fatalf("relaunch: %v, %v", again.EscalatedFromLaneID, err)
	}
}

// The escalation's link to the failed lane is a foreign key: a launch that names no lane is refused, and retention's
// delete of the failed lane clears the link (ON DELETE SET NULL) and leaves the escalation (migration 0058).
func TestRetentionClearsTheLinkToADeletedFailedLane(t *testing.T) {
	f := newFixture(t)
	f.zone(t, "Europe/Paris")
	m := f.machine(t, "alpha")
	p := f.project(t, "example")
	spec := func(from string) store.LaunchRequest {
		return store.LaunchRequest{
			LaunchID: f.NewID(), MachineID: m.ID, ProjectID: p.ID, Provider: store.ProviderCodex, Role: store.RoleWorker,
			Spec: json.RawMessage(`{"prompt":"hi"}`), RequestedBy: store.OwnerActor(owner), Tier: "deep", EscalatedFromLaneID: from,
		}
	}
	if _, _, err := f.CreateLaunch(f.ctx, spec("01JF3ZZZZZZZZZZZZZZZZZZZZZ")); err == nil {
		t.Fatal("an escalation of a lane that does not exist was accepted")
	}
	failed := f.launch(t, m.ID, p.ID)
	up, _, err := f.CreateLaunch(f.ctx, spec(failed.LaneID))
	if err != nil || up.EscalatedFromLaneID == nil {
		t.Fatalf("escalation: %v, %v", up.EscalatedFromLaneID, err)
	}
	f.end(t, failed.LaneID, store.EndExited)
	f.clock.Advance(401 * 24 * time.Hour)
	report, err := f.RunRetention(f.ctx)
	if err != nil || report.Deleted["sessions"] != 1 {
		t.Fatalf("retention: %+v, %v", report.Deleted, err)
	}
	if _, err := f.GetSession(f.ctx, failed.LaneID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the failed lane after retention: %v", err)
	}
	after, err := f.GetSession(f.ctx, up.LaneID)
	if err != nil || after.EscalatedFromLaneID != nil {
		t.Fatalf("the escalation after its failed lane went: link %v, %v", after.EscalatedFromLaneID, err)
	}
}
