package coordinators_test

import (
	"net/http"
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

// A session that an older console adopted is driven, with no coordinator: its lineage is still proved by the process
// key that both rows keep, so the coordinator stops it too, after any restart. A lane a stop ended is no lineage.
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
	if _, err := alpha.stop(coord.LaneID, old.Handle); err != nil {
		t.Fatalf("the coordinator's stop of a worker an older console adopted = %v", err)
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
