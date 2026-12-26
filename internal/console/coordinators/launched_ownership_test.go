package coordinators_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// outlive ends a started launch as gone while its process still runs, as an atcd before release v0.12.0 did when a
// Codex worker's pane briefly held a second Codex process, and has atcd report that process again: the console adopts
// it as an observed session under a new lane that replaces the ended one. It returns the adopted session.
func (r *rig) outlive(m *machine, worker store.Session) store.Session {
	r.t.Helper()
	ended := protocol.SessionRow{
		LaneID: protocol.NullString(worker.LaneID), Generation: worker.Generation, Provider: worker.Provider, Kind: protocol.KindManaged,
		LaunchID: deref(worker.LaunchID), PID: *worker.PID, ProcessStartedAt: *worker.ProcessStartedAt,
		State: protocol.StateEnded, StateReason: "process_exited", StateSource: store.StateSourceProcess, StateAt: r.clock.Now().UnixMilli() + 1,
		TmuxSocket: deref(worker.TmuxSocket), TmuxConsole: worker.TmuxConsole, TmuxTarget: deref(worker.TmuxTarget), TerminalKind: protocol.TerminalTmux,
	}
	live := ended
	live.State, live.StateReason, live.StateSource, live.StateAt = protocol.StateIdle, "turn_finished", store.StateSourceRollout, ended.StateAt+1
	// A Codex row names its thread, which messages, and so a role's work, need.
	live.ProviderSessionID = "019b0000-0000-7000-8000-" + fmt.Sprintf("%012d", *worker.PID)
	end, err := protocol.NewEvent(1, protocol.NewULID(), protocol.EventSessionEnded, ended.StateAt, worker.LaneID, worker.Generation,
		protocol.SessionEnded{SessionRow: ended, SessionEndInfo: protocol.SessionEndInfo{EndReason: protocol.EndProcessGone}})
	if err != nil {
		r.t.Fatal(err)
	}
	again, err := protocol.NewEvent(2, protocol.NewULID(), protocol.EventSessionUpdated, live.StateAt, worker.LaneID, worker.Generation, live)
	if err != nil {
		r.t.Fatal(err)
	}
	reply, err := m.client.Upload(r.t.Context(), protocol.UploadRequest{Epoch: m.epoch, Events: []protocol.Event{end, again}})
	if err != nil || len(reply.Rejected) != 0 || len(reply.Lanes) != 1 || reply.Lanes[0].Replaces != worker.LaneID {
		r.t.Fatalf("upload = %+v, %v: want the process adopted under a lane that replaces %s", reply, err, worker.LaneID)
	}
	adopted, err := r.st.GetSession(r.t.Context(), reply.Lanes[0].LaneID)
	if err != nil {
		r.t.Fatal(err)
	}
	return adopted
}

func (m *machine) stop(from, lane string) (protocol.LabStopReply, error) {
	return m.client.LabStop(m.r.t.Context(), protocol.LabStopRequest{
		Epoch: m.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: from}, LabStop: protocol.LabStop{LaneID: lane},
	})
}

// Observed on Linux on December 24, 2026: a Codex worker a coordinator launched had its managed lane ended as
// process_gone while it ran (the lane split of release v0.12.0's X2, under an older atcd). The console adopted the
// process as an observed `driven` session with the handle `<name>-2`, and the coordinator's `atc stop` of it was
// refused: the launch link was gone. The adopted session keeps the launch's ownership, the coordinator stops it, and
// the stop needs no owner confirmation; a session the coordinator did not launch is still refused.
func TestACoordinatorStopsTheWorkerItLaunchedAfterTheConsoleAdoptedItsProcess(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}}, "autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	launched, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "codex", Name: "example-fix", Prompt: "fix it"})
	if err != nil {
		t.Fatal(err)
	}
	worker := r.started(launched, store.StateIdle, "turn_finished")

	adopted := r.outlive(alpha, worker)
	if adopted.Kind != store.KindObserved || adopted.Role != store.RoleWorker || deref(adopted.CoordinatorLaneID) != coord.LaneID ||
		deref(adopted.ProjectID) != p.ID || adopted.Handle != worker.Handle+"-2" {
		t.Fatalf("adopted = %s role %s coordinator %v project %v handle %q, want the observed worker %q of %s",
			adopted.Kind, adopted.Role, adopted.CoordinatorLaneID, adopted.ProjectID, adopted.Handle, worker.Handle+"-2", coord.LaneID)
	}

	// A session the owner started by hand in the same project is not the coordinator's.
	pid, started := 9100, r.clock.Now().UnixMilli()
	byHand, _, err := r.st.DiscoverSession(t.Context(), store.Discovered{
		MachineID: alpha.id, ProjectID: p.ID, Provider: store.ProviderCodex, State: store.StateIdle, PID: &pid, ProcessStartedAt: &started,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := alpha.stop(coord.LaneID, byHand.Handle); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("the coordinator's stop of a session it did not launch = %v, want forbidden", err)
	}

	stopped, err := alpha.stop(coord.LaneID, adopted.Handle)
	if err != nil || stopped.LaneID != adopted.LaneID || !stopped.Changed {
		t.Fatalf("the coordinator's stop of its adopted worker = %+v, %v", stopped, err)
	}
	d, err := alpha.client.Desired(t.Context(), alpha.epoch, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Stops) != 1 || d.Stops[0].LaneID != adopted.LaneID || !d.Stops[0].ObservedConfirmed {
		t.Fatalf("alpha's stops = %+v, want the adopted worker's, confirmed", d.Stops)
	}
}

// A session that an older console adopted is driven, with no coordinator. Its lineage is proved by the process key that
// both rows keep, and migration 0039 gives it the launch's role and coordinator, after which the coordinator stops it.
// A lane a stop ended is no lineage.
func TestTheLaunchLineageOfAnOlderAdoptionIsProvedByTheProcessKey(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}}, "autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	adoptOld := func(worker store.Session, reason string) store.Session {
		t.Helper()
		if _, _, err := r.st.EndSession(t.Context(), worker.LaneID, store.EndParams{Reason: reason, Actor: store.SystemActor}); err != nil {
			t.Fatal(err)
		}
		r.clock.Advance(time.Second)
		s, _, err := r.st.DiscoverSession(t.Context(), store.Discovered{
			MachineID: alpha.id, ProjectID: p.ID, Provider: worker.Provider, State: store.StateIdle,
			PID: worker.PID, ProcessStartedAt: worker.ProcessStartedAt, HandleName: worker.Handle,
		})
		if err != nil {
			t.Fatal(err)
		}
		if s.Role != store.RoleDriven || s.CoordinatorLaneID != nil {
			t.Fatalf("the older adoption = role %s coordinator %v", s.Role, s.CoordinatorLaneID)
		}
		return s
	}
	launch := func(name string) store.Session {
		t.Helper()
		reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "codex", Name: name, Prompt: "fix it"})
		if err != nil {
			t.Fatal(err)
		}
		return r.started(reply, store.StateIdle, "turn_finished")
	}

	old := adoptOld(launch("example-old"), store.EndProcessGone)
	lineage, err := r.st.FindLaunchLineage(t.Context(), old)
	if err != nil || lineage.Kind != store.KindManaged || deref(lineage.CoordinatorLaneID) != coord.LaneID {
		t.Fatalf("lineage = %+v, %v", lineage, err)
	}
	// Driven, it is not the launch's worker: the owner may have released it. Migration 0039 gives it the launch's
	// role and coordinator, and then it is.
	if _, err := alpha.stop(coord.LaneID, old.Handle); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("the coordinator's stop of a driven older adoption = %v, want forbidden", err)
	}
	backfill(t, r.st)
	if s, _ := r.st.GetSession(t.Context(), old.LaneID); s.Role != store.RoleWorker || deref(s.CoordinatorLaneID) != coord.LaneID {
		t.Fatalf("after 0039 the older adoption = role %s coordinator %v", s.Role, s.CoordinatorLaneID)
	}
	if _, err := alpha.stop(coord.LaneID, old.Handle); err != nil {
		t.Fatalf("the coordinator's stop of a worker an older console adopted, after 0039 = %v", err)
	}

	// A lane ended by a stop proves nothing: a row of its process may be older than the stop.
	stoppedWorker := launch("example-stopped")
	if _, _, err := r.st.RequestStop(t.Context(), stoppedWorker.LaneID, store.StopRequest{Mode: store.StopGraceful, By: store.OwnerActor(ownerLogin)}); err != nil {
		t.Fatal(err)
	}
	other := adoptOld(stoppedWorker, store.EndExited)
	if _, err := r.st.FindLaunchLineage(t.Context(), other); err == nil {
		t.Error("a lane a stop ended counts as a lineage")
	}
	if _, err := alpha.stop(coord.LaneID, other.Handle); codeOf(err) != protocol.CodeForbidden {
		t.Errorf("the coordinator's stop of a session whose lane a stop ended = %v, want forbidden", err)
	}
}

// A coordinator's own lane is the owner's to restart or adopt: its process adopted the same way is driven, with no
// coordinator, and launches nothing as the project's coordinator.
func TestAnAdoptedCoordinatorProcessIsDriven(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}}, "autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	running := r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateIdle, "turn_finished")

	adopted := r.outlive(alpha, running)
	if adopted.Role != store.RoleDriven || adopted.CoordinatorLaneID != nil {
		t.Fatalf("the adopted coordinator process = role %s coordinator %v, want driven", adopted.Role, adopted.CoordinatorLaneID)
	}
	if _, err := alpha.launch(adopted.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "codex", Prompt: "fix it"}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("the adopted coordinator process launched: %v, want forbidden", err)
	}
}

// The switches and the coordinator's commands reach an adopted worker as they reach a managed one: atc_command queues
// for it, a pause tells it and holds its messages, and stop-workers stops it. A switch that missed it would leave a
// worker running.
func TestTheSwitchesAndCommandsReachAnAdoptedWorker(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}}, "autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateIdle, "turn_finished")
	launched, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "codex", Name: "example-fix", Prompt: "fix it"})
	if err != nil {
		t.Fatal(err)
	}
	adopted := r.outlive(alpha, r.started(launched, store.StateWorking, "turn_started"))
	adopted = r.state(adopted.LaneID, store.StateWorking, "turn_started")

	queued, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: adopted.Handle, Command: "/compact", WhenIdle: true})
	if err != nil || queued.CommandID == "" {
		t.Fatalf("atc_command to the adopted worker = %+v, %v", queued, err)
	}
	if got := alpha.commandsOf(); len(got) != 1 || got[0].LaneID != adopted.LaneID {
		t.Fatalf("desired commands = %+v, want the adopted worker's", got)
	}

	if got := r.do(http.MethodPost, "/v1/projects/lyra/pause", nil); got.status != http.StatusOK {
		t.Fatalf("pause = %d %s", got.status, got.body)
	}
	told := false
	if msgs, err := r.st.ListOpenMessages(t.Context(), adopted.LaneID); err == nil {
		for _, m := range msgs {
			told = told || strings.Contains(m.Body, "paused the project lyra")
		}
	}
	if !told {
		t.Error("the pause did not tell the adopted worker")
	}
	held, _, err := r.st.CreateMessage(t.Context(), store.NewMessage{
		Address: "lane:" + coord.LaneID, ToLaneID: coord.LaneID, FromKind: store.FromSession, FromID: adopted.LaneID, SenderSeq: 1,
		Kind: store.MsgNotice, Body: "done",
	})
	if err != nil {
		t.Fatal(err)
	}
	d, err := alpha.client.Desired(t.Context(), alpha.epoch, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range d.Messages {
		if m.ID == held.ID {
			t.Error("the adopted worker's message went out while the project is paused")
		}
	}
	if got := r.do(http.MethodPost, "/v1/projects/lyra/resume", nil); got.status != http.StatusOK {
		t.Fatalf("resume = %d %s", got.status, got.body)
	}

	if got := r.do(http.MethodPost, "/v1/projects/lyra/stop-workers", nil); got.status != http.StatusOK {
		t.Fatalf("stop-workers = %d %s", got.status, got.body)
	}
	if s, _ := r.st.GetSession(t.Context(), adopted.LaneID); s.StopRequestedAt == nil {
		t.Fatal("stop-workers left the adopted worker running")
	}
	if s, _ := r.st.GetSession(t.Context(), coord.LaneID); s.StopRequestedAt != nil {
		t.Error("stop-workers stopped the coordinator")
	}
}

// A launch's lineage is its exact process: an observed session that differs from the ended managed lane in its
// machine, provider, PID or process start time (a PID reused after a restart or a reboot), or that existed before the
// lane, is not the launch's, and the coordinator's stop, command, screen and answer refuse it. Another project's
// coordinator refuses an adopted worker too, and the coordinator that launched it reads its screen and answers it.
func TestTheLaunchRulesHoldTheProcessIdentityAndTheProject(t *testing.T) {
	r := newRig(t)
	alpha, beta := r.machine("alpha"), r.machine("beta")
	alpha.servePanes()
	p := r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}}, "autonomy": "autonomous"})
	q := r.project(map[string]any{"slug": "vega", "name": "Vega", "repositories": []map[string]any{{"repo_url": "https://github.com/example/vega"}}, "autonomy": "autonomous"})
	coord, otherCoord := r.coordinator(alpha, p.ID), r.coordinator(alpha, q.ID)
	ctx := t.Context()
	tools := func(from, lane string) map[string]error {
		f := protocol.SendFrom{Kind: protocol.FromSession, LaneID: from, Generation: 1}
		_, stopErr := alpha.client.LabStop(ctx, protocol.LabStopRequest{Epoch: alpha.epoch, From: f, LabStop: protocol.LabStop{LaneID: lane}})
		_, commandErr := alpha.client.LabCommand(ctx, protocol.LabCommandRequest{Epoch: alpha.epoch, From: f,
			LabCommand: protocol.LabCommand{LaneID: lane, Command: protocol.CommandCompact, WhenIdle: true}})
		_, screenErr := alpha.client.LabScreen(ctx, protocol.LabScreenRequest{Epoch: alpha.epoch, From: f, LabScreen: protocol.LabScreen{LaneID: lane}})
		_, answerErr := alpha.client.LabAnswer(ctx, protocol.LabAnswerRequest{Epoch: alpha.epoch, From: f, LabAnswer: protocol.LabAnswer{LaneID: lane, Key: "Enter"}})
		return map[string]error{"atc_stop": stopErr, "atc_command": commandErr, "atc_screen": screenErr, "atc_answer": answerErr}
	}
	launched, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "codex", Name: "example-fix", Prompt: "fix it"})
	if err != nil {
		t.Fatal(err)
	}
	worker := r.started(launched, store.StateWaitingForInput, protocol.StateReasonAwaitingInput)
	adopted := r.outlive(alpha, worker)
	adopted = r.state(adopted.LaneID, store.StateWaitingForInput, protocol.StateReasonAwaitingInput)

	for name, err := range tools(otherCoord.LaneID, adopted.LaneID) {
		if codeOf(err) != protocol.CodeForbidden {
			t.Errorf("another project's coordinator: %s = %v, want forbidden", name, err)
		}
	}
	f := protocol.SendFrom{Kind: protocol.FromSession, LaneID: coord.LaneID, Generation: 1}
	if _, err := alpha.client.LabScreen(ctx, protocol.LabScreenRequest{Epoch: alpha.epoch, From: f, LabScreen: protocol.LabScreen{LaneID: adopted.Handle}}); err != nil {
		t.Errorf("the coordinator's screen of its adopted worker = %v", err)
	}
	if _, err := alpha.client.LabAnswer(ctx, protocol.LabAnswerRequest{Epoch: alpha.epoch, From: f, LabAnswer: protocol.LabAnswer{LaneID: adopted.Handle, Key: "Enter"}}); err != nil {
		t.Errorf("the coordinator's answer to its adopted worker = %v", err)
	}

	// The owner makes the adopted worker a standing role's session, then releases it: it is the owner's from then on,
	// and the coordinator's stop, command, screen and answer refuse it, though its lineage still names the launch.
	r.role("lyra", map[string]any{"slug": "planner", "name": "Planner", "lifecycle": "standing", "home": "lyra"})
	if got := r.do(http.MethodPut, "/v1/projects/lyra/roles/planner/session", map[string]string{"lane_id": adopted.LaneID, "brief": "You plan."}); got.status != http.StatusOK {
		t.Fatalf("adopt into the planner role = %d %s", got.status, got.body)
	}
	for _, step := range []string{"adopted into a standing role", "released"} {
		if step == "released" {
			if got := r.do(http.MethodDelete, "/v1/projects/lyra/roles/planner/session", nil); got.status != http.StatusOK {
				t.Fatalf("release the planner = %d %s", got.status, got.body)
			}
		}
		s, err := r.st.GetSession(ctx, adopted.LaneID)
		if err != nil || s.State == store.StateEnded || s.Role == store.RoleWorker {
			t.Fatalf("%s: the session = role %s state %s, %v", step, s.Role, s.State, err)
		}
		for tool, err := range tools(coord.LaneID, adopted.LaneID) {
			if codeOf(err) != protocol.CodeForbidden {
				t.Errorf("%s: %s = %v, want forbidden", step, tool, err)
			}
		}
		if lanes, err := r.st.StopProjectWorkers(ctx, p.ID, ownerLogin); err != nil || len(lanes) != 0 {
			t.Errorf("%s: stop-workers stopped %v, %v", step, lanes, err)
		}
	}

	// The released session's lane is ended as absent while its process runs, and the process is seen again: the new
	// lane stays the owner's, driven with no coordinator, and the coordinator's tools and stop-workers refuse it.
	if _, _, err := r.st.EndSession(ctx, adopted.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	again := protocol.SessionRow{
		Generation: 1, Provider: worker.Provider, Kind: protocol.KindObserved, PID: *worker.PID, ProcessStartedAt: *worker.ProcessStartedAt,
		State: protocol.StateWaitingForInput, StateReason: protocol.StateReasonAwaitingInput, StateSource: store.StateSourceRollout,
		StateAt: r.clock.Now().UnixMilli() + 100, TmuxSocket: deref(worker.TmuxSocket), TmuxConsole: worker.TmuxConsole,
		TmuxTarget: deref(worker.TmuxTarget), TerminalKind: protocol.TerminalTmux,
	}
	seen, err := protocol.NewEvent(3, protocol.NewULID(), protocol.EventSessionUpdated, again.StateAt, "", 0, again)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := alpha.client.Upload(ctx, protocol.UploadRequest{Epoch: alpha.epoch, Events: []protocol.Event{seen}})
	if err != nil || len(reply.Rejected) != 0 {
		t.Fatalf("upload = %+v, %v", reply, err)
	}
	back, err := r.st.FindLiveSessionByProcess(ctx, alpha.id, *worker.PID, *worker.ProcessStartedAt)
	if err != nil || back.LaneID == adopted.LaneID || back.Role != store.RoleDriven || back.CoordinatorLaneID != nil {
		t.Fatalf("released and seen again = %s role %s coordinator %v, %v; want a new driven lane", back.LaneID, back.Role, back.CoordinatorLaneID, err)
	}
	for tool, err := range tools(coord.LaneID, back.LaneID) {
		if codeOf(err) != protocol.CodeForbidden {
			t.Errorf("released and seen again: %s = %v, want forbidden", tool, err)
		}
	}
	if lanes, err := r.st.StopProjectWorkers(ctx, p.ID, ownerLogin); err != nil || len(lanes) != 0 {
		t.Errorf("released and seen again: stop-workers stopped %v, %v", lanes, err)
	}

	// Sessions that differ from an ended lane in one part of its identity, each found in the coordinator's project,
	// one at a time.
	second, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "codex", Name: "example-other", Prompt: "fix it"})
	if err != nil {
		t.Fatal(err)
	}
	r.started(second, store.StateIdle, "turn_finished")
	ended, _, err := r.st.EndSession(ctx, second.LaneID, store.EndParams{Reason: store.EndProcessGone, Actor: store.SystemActor})
	if err != nil {
		t.Fatal(err)
	}
	pid, start := *ended.PID, *ended.ProcessStartedAt
	variants := map[string]store.Discovered{
		"another machine":       {MachineID: beta.id, Provider: ended.Provider, PID: ptr(pid), ProcessStartedAt: ptr(start)},
		"another provider":      {MachineID: alpha.id, Provider: store.ProviderClaude, PID: ptr(pid), ProcessStartedAt: ptr(start)},
		"another PID":           {MachineID: alpha.id, Provider: ended.Provider, PID: ptr(pid + 1), ProcessStartedAt: ptr(start)},
		"a reused PID":          {MachineID: alpha.id, Provider: ended.Provider, PID: ptr(pid), ProcessStartedAt: ptr(start + 60_000)},
		"older than the launch": {MachineID: alpha.id, Provider: ended.Provider, PID: ptr(pid), ProcessStartedAt: ptr(start)},
	}
	for name, d := range variants {
		d.ProjectID, d.State, d.StateReason, d.TmuxTarget = p.ID, store.StateWaitingForInput, protocol.StateReasonAwaitingInput, "byhand:@1.%1"
		s, _, err := r.st.DiscoverSession(ctx, d)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if name == "older than the launch" {
			// The same process key as the lane, in a session created before it: the console never adopts that way.
			if err := r.st.RawExec(ctx, "UPDATE sessions SET created_at = $2 WHERE lane_id = $1", s.LaneID, ended.CreatedAt-1); err != nil {
				t.Fatal(err)
			}
			if s, err = r.st.GetSession(ctx, s.LaneID); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := r.st.FindLaunchLineage(ctx, s); err == nil {
			t.Errorf("%s: a lineage was found", name)
		}
		for tool, err := range tools(coord.LaneID, s.LaneID) {
			if codeOf(err) != protocol.CodeForbidden {
				t.Errorf("%s: %s = %v, want forbidden", name, tool, err)
			}
		}
		if _, _, err := r.st.EndSession(ctx, s.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
			t.Fatal(err)
		}
	}
	// The exact process, discovered after the lane, is the launch's: the control of the matrix.
	exact, _, err := r.st.DiscoverSession(ctx, store.Discovered{MachineID: alpha.id, ProjectID: p.ID, Provider: ended.Provider,
		PID: ptr(pid), ProcessStartedAt: ptr(start), State: store.StateWaitingForInput, StateReason: protocol.StateReasonAwaitingInput})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.FindLaunchLineage(ctx, exact); err != nil {
		t.Errorf("the exact process has no lineage: %v", err)
	}
}

func ptr[T any](v T) *T { return &v }

// backfill runs the statement of migration 0039 again, as an upgrade over sessions an older console adopted does.
func backfill(t *testing.T, st *store.Store) {
	t.Helper()
	sql, err := os.ReadFile(filepath.Join("..", "..", "store", "migrations", st.Backend(), "0039_adopted_launch_ownership.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RawExec(t.Context(), string(sql)); err != nil {
		t.Fatal(err)
	}
}
