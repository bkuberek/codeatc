package console_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// startedClaude launches a managed Claude Code worker and reports it started as process 4242, working.
func startedClaude(h *harness, d *daemon) (store.Session, protocol.SessionRow) {
	h.t.Helper()
	d.mustBeat(report(), nil)
	pending := h.launch(d, protocol.ProviderClaude)
	started := protocol.LaunchStarted{
		LaunchID: *pending.LaunchID, PID: 4242, ProcessStartedAt: h.nowMs(), TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxConsole: true,
		TmuxTarget: "lab-x:@1.%1", CWD: "/home/user/src/codeatc", CLIVersion: "2.1.353",
	}
	if reply := d.upload(d.event(protocol.EventSessionLaunchStarted, pending.LaneID, 1, started)); len(reply.Rejected) != 0 {
		h.t.Fatalf("rejected %+v", reply.Rejected)
	}
	row := h.row(4242)
	row.Kind, row.LaneID, row.ProcessStartedAt, row.Title = protocol.KindManaged, protocol.NullString(pending.LaneID), started.ProcessStartedAt, ""
	row.State, row.StateAt = protocol.StateWorking, h.nowMs()+1
	if reply := d.upload(d.event(protocol.EventSessionUpdated, pending.LaneID, 1, row)); len(reply.Rejected) != 0 {
		h.t.Fatalf("rejected %+v", reply.Rejected)
	}
	s, err := h.st.GetSession(h.ctx(), pending.LaneID)
	if err != nil || s.State != store.StateWorking {
		h.t.Fatalf("the worker is %+v, %v", s, err)
	}
	return s, row
}

// Observed with Claude Code: a managed Claude Code worker ran `codex` in its pane, a daemon reported the Codex process
// under the worker's lane, and the Codex process's end ended the lane while the worker still ran. A row of another
// provider than its live lane's is about another process: it is refused, and neither moves nor ends the lane.
func TestARowOfAnotherProviderDoesNotMoveOrEndALiveLane(t *testing.T) {
	h := newHarness(t)
	d := h.joined("alpha")
	worker, _ := startedClaude(h, d)

	child := h.row(5000)
	child.Provider, child.Kind, child.LaneID = protocol.ProviderCodex, protocol.KindManaged, protocol.NullString(worker.LaneID)
	child.State, child.StateAt, child.CWD = protocol.StateStarting, h.nowMs()+2, "/tmp/a-codex-check"
	ended := child
	ended.State, ended.StateAt = protocol.StateEnded, h.nowMs()+3
	reply := d.upload(
		d.event(protocol.EventSessionUpdated, worker.LaneID, 1, child),
		d.event(protocol.EventSessionEnded, worker.LaneID, 1, protocol.SessionEnded{
			SessionRow: ended, SessionEndInfo: protocol.SessionEndInfo{EndReason: protocol.EndProcessGone},
		}),
	)
	if len(reply.Rejected) != 2 {
		t.Errorf("rejected %+v, want both rows of the Codex process", reply.Rejected)
	}
	s, _ := h.st.GetSession(h.ctx(), worker.LaneID)
	if s.State != store.StateWorking || *s.PID != 4242 || s.Provider != protocol.ProviderClaude || *s.CWD == child.CWD {
		t.Errorf("the worker's lane moved: %s pid %d %s %s", s.State, *s.PID, s.Provider, *s.CWD)
	}
	// The snapshot of a daemon that still reports the Codex process under the lane skips that row alone.
	d.mustBeat(nil, []protocol.SessionRow{child})
	if s, _ := h.st.GetSession(h.ctx(), worker.LaneID); s.State != store.StateWorking {
		t.Errorf("the snapshot moved the worker to %s", s.State)
	}
}

// A managed lane that the console ended as gone while its process still runs is not lost: the next row of that
// process adopts it as an observed session, under a new lane that replaces the ended one, with the lane's project
// and name, so it can be messaged again; its handle derives from the lane's, and it keeps the launch's role. The
// ended lane stays ended.
func TestAManagedLaneWhoseProcessOutlivedItsEndIsAdopted(t *testing.T) {
	h := newHarness(t)
	d := h.joined("alpha")
	worker, row := startedClaude(h, d)
	if _, _, err := h.st.EndSession(h.ctx(), worker.LaneID, store.EndParams{Reason: store.EndProcessGone}); err != nil {
		t.Fatal(err)
	}

	row.StateAt = h.nowMs() + 5
	reply := d.upload(d.event(protocol.EventSessionUpdated, worker.LaneID, 1, row))
	if len(reply.Rejected) != 0 || len(reply.Lanes) != 1 {
		t.Fatalf("rejected %+v, assignments %+v", reply.Rejected, reply.Lanes)
	}
	a := reply.Lanes[0]
	if a.Replaces != worker.LaneID || a.LaneID == worker.LaneID || a.PID != 4242 || a.ProcessStartedAt != row.ProcessStartedAt {
		t.Errorf("assignment = %+v, want a new lane for process 4242 that replaces %s", a, worker.LaneID)
	}
	adopted, err := h.st.GetSession(h.ctx(), a.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	if adopted.Kind != store.KindObserved || !adopted.Live() || deref(adopted.ProjectID) != deref(worker.ProjectID) ||
		deref(adopted.Title) != deref(worker.Title) || deref(adopted.Title) == "" {
		t.Errorf("adopted = %s live %v project %q title %q, want the ended lane's project %q and name %q", adopted.Kind,
			adopted.Live(), deref(adopted.ProjectID), deref(adopted.Title), deref(worker.ProjectID), deref(worker.Title))
	}
	// Handles never move between sessions: the ended lane keeps its own, and the adopted one derives from it. The
	// adopted session keeps the launch's role and the coordinator that launched it.
	if adopted.Handle != worker.Handle+"-2" || adopted.Role != worker.Role || adopted.Role != store.RoleWorker ||
		deref(adopted.CoordinatorLaneID) != deref(worker.CoordinatorLaneID) {
		t.Errorf("adopted handle %q role %s coordinator %v, want %q %s %v", adopted.Handle, adopted.Role, adopted.CoordinatorLaneID,
			worker.Handle+"-2", worker.Role, worker.CoordinatorLaneID)
	}
	if s, _ := h.st.GetSession(h.ctx(), worker.LaneID); s.State != store.StateEnded || s.Handle != worker.Handle {
		t.Errorf("the ended lane came back as %s, handle %q", s.State, s.Handle)
	}
	// The daemon has not taken the assignment yet: a repeat names the same lane, and no second session starts.
	again := d.upload(d.event(protocol.EventSessionUpdated, worker.LaneID, 1, row))
	if len(again.Lanes) != 1 || again.Lanes[0] != a || len(h.sessions(d.machineID)) != 2 {
		t.Errorf("the adoption repeated as %+v, with %d sessions", again.Lanes, len(h.sessions(d.machineID)))
	}
}

// A lane a stop ended is not taken back by a row of its process, whatever its end reason: the row can be older than
// the stop.
func TestAStoppedManagedLaneIsNotAdopted(t *testing.T) {
	h := newHarness(t)
	d := h.joined("alpha")
	worker, row := startedClaude(h, d)
	if _, _, err := h.st.RequestStop(h.ctx(), worker.LaneID, store.StopRequest{Mode: store.StopGraceful, By: store.OwnerActor(ownerLogin)}); err != nil {
		t.Fatal(err)
	}
	// The process exited on its own while it was asked to stop: the end reason is exited, as for a lane gone.
	stopped := d.upload(d.event(protocol.EventSessionStopped, worker.LaneID, 1, protocol.SessionStopped{
		Mode: protocol.StopGraceful, EndReason: protocol.EndExited,
	}))
	if len(stopped.Rejected) != 0 {
		t.Fatalf("rejected %+v", stopped.Rejected)
	}
	reply := d.upload(d.event(protocol.EventSessionUpdated, worker.LaneID, 1, row))
	if len(reply.Lanes) != 0 || len(h.sessions(d.machineID)) != 1 {
		t.Errorf("a stopped lane's row adopted its process: %+v, %d sessions", reply.Lanes, len(h.sessions(d.machineID)))
	}
	// Nor is a row of another process that names the ended lane.
	other := row
	other.PID, other.ProcessStartedAt = 4343, row.ProcessStartedAt+1
	if reply := d.upload(d.event(protocol.EventSessionUpdated, worker.LaneID, 1, other)); len(reply.Lanes) != 0 {
		t.Errorf("another process took the ended lane's place: %+v", reply.Lanes)
	}
}

// Observed with Claude Code: a recipient that answered at once had its reply stored before its machine reported the
// message admitted, and the console refused the report. A report of a step the message has passed changes nothing
// and is no refusal; a move the table does not allow still is.
func TestAReportOfAStepTheMessagePassedIsNoRefusal(t *testing.T) {
	h := newHarness(t)
	d := h.joined("alpha")
	lane := d.mustBeat(report(), []protocol.SessionRow{h.row(100)}).Lanes[0].LaneID
	msg, _, err := h.st.CreateMessage(h.ctx(), store.NewMessage{
		Address: "lane:" + lane, ToLaneID: lane, FromKind: store.FromOwner, FromID: ownerLogin, SenderSeq: 1,
		Kind: store.MsgInstruction, Body: "please look at the failing test",
	})
	if err != nil {
		t.Fatal(err)
	}
	report := func(state string) protocol.Event {
		return d.event(protocol.EventMessageReport, "", 0, protocol.MessageReport{MessageID: msg.ID, State: state, DeliveredVia: protocol.ViaClaudeSocket})
	}
	if reply := d.upload(report(protocol.MessageAtWorker), report(protocol.MessageHandedOff)); len(reply.Rejected) != 0 {
		t.Fatalf("rejected %+v", reply.Rejected)
	}
	if _, _, err := h.st.TransitionMessage(h.ctx(), msg.ID, store.MsgReplied, store.Transition{}); err != nil {
		t.Fatal(err)
	}
	before := h.countEvents("message.changed")
	if reply := d.upload(report(protocol.MessageAdmitted), report(protocol.MessageHandedOff)); len(reply.Rejected) != 0 {
		t.Errorf("late reports were refused: %+v", reply.Rejected)
	}
	if got, _ := h.st.GetMessage(h.ctx(), msg.ID); got.State != store.MsgReplied {
		t.Errorf("the message moved back to %s", got.State)
	}
	if h.countEvents("message.changed") != before {
		t.Error("a late report wrote message.changed")
	}
	if reply := d.upload(report(protocol.MessageRefused)); len(reply.Rejected) != 1 {
		t.Errorf("a refusal after the reply was taken: %+v", reply.Rejected)
	}
}

// An adopted worker whose observed lane the absence rule ended while its process ran comes back, as any process no
// lane owns does, under a new lane, and that lane keeps the launch's role and coordinator: the kill switches and the
// idle-worker safeguard, which select by role, would miss a driven one.
func TestAnAdoptedWorkerSeenAgainKeepsTheLaunchsOwnership(t *testing.T) {
	h := newHarness(t)
	d := h.joined("alpha")
	worker, row := startedClaude(h, d)
	if _, _, err := h.st.EndSession(h.ctx(), worker.LaneID, store.EndParams{Reason: store.EndProcessGone}); err != nil {
		t.Fatal(err)
	}
	row.StateAt = h.nowMs() + 5
	adopted := d.upload(d.event(protocol.EventSessionUpdated, worker.LaneID, 1, row)).Lanes[0].LaneID

	// A snapshot that lacked it ended the adopted lane; the process runs on and its next row names no lane.
	if _, _, err := h.st.EndSession(h.ctx(), adopted, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	again := row
	again.Kind, again.LaneID, again.StateAt = protocol.KindObserved, "", h.nowMs()+10
	reply := d.upload(d.event(protocol.EventSessionUpdated, "", 0, again))
	if len(reply.Rejected) != 0 || len(reply.Lanes) != 1 || reply.Lanes[0].LaneID == adopted {
		t.Fatalf("rejected %+v, assignments %+v", reply.Rejected, reply.Lanes)
	}
	back, err := h.st.GetSession(h.ctx(), reply.Lanes[0].LaneID)
	if err != nil {
		t.Fatal(err)
	}
	if back.Kind != store.KindObserved || back.Role != worker.Role || back.Role != store.RoleWorker ||
		deref(back.CoordinatorLaneID) != deref(worker.CoordinatorLaneID) || deref(back.ProjectID) != deref(worker.ProjectID) {
		t.Errorf("seen again = %s role %s coordinator %v project %v, want the launch's %s %v %v", back.Kind, back.Role,
			back.CoordinatorLaneID, back.ProjectID, worker.Role, worker.CoordinatorLaneID, worker.ProjectID)
	}
	if lineage, err := h.st.FindLaunchLineage(h.ctx(), back); err != nil || lineage.LaneID != worker.LaneID {
		t.Errorf("lineage = %s, %v, want %s", lineage.LaneID, err, worker.LaneID)
	}

	// A process with no launch is discovered driven, as ever.
	other := h.row(5100)
	other.StateAt = h.nowMs() + 20
	lane := ""
	for _, a := range d.upload(d.event(protocol.EventSessionUpdated, "", 0, other)).Lanes {
		if a.PID == 5100 {
			lane = a.LaneID
		}
	}
	if s, err := h.st.GetSession(h.ctx(), lane); err != nil || s.Role != store.RoleDriven || s.CoordinatorLaneID != nil {
		t.Errorf("a process with no launch = role %s coordinator %v, %v", s.Role, s.CoordinatorLaneID, err)
	}
}

// The owner's release of an adopted worker survives the absence rule: when its observed lane is ended while the
// process runs and the process is seen again, the new lane is driven with no coordinator, because the session before
// it no longer held the launch's role; the launch's lineage does not give the worker back to its coordinator.
func TestAReleasedAdoptedWorkerSeenAgainStaysTheOwners(t *testing.T) {
	h := newHarness(t)
	d := h.joined("alpha")
	worker, row := startedClaude(h, d)
	if _, _, err := h.st.EndSession(h.ctx(), worker.LaneID, store.EndParams{Reason: store.EndProcessGone}); err != nil {
		t.Fatal(err)
	}
	row.StateAt = h.nowMs() + 5
	adopted := d.upload(d.event(protocol.EventSessionUpdated, worker.LaneID, 1, row)).Lanes[0].LaneID
	if _, err := h.st.SetSessionRole(h.ctx(), adopted, store.RoleDriven, deref(worker.ProjectID), store.OwnerActor(ownerLogin)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.st.EndSession(h.ctx(), adopted, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	again := row
	again.Kind, again.LaneID, again.StateAt = protocol.KindObserved, "", h.nowMs()+10
	if reply := d.upload(d.event(protocol.EventSessionUpdated, "", 0, again)); len(reply.Rejected) != 0 {
		t.Fatalf("rejected %+v", reply.Rejected)
	}
	back, err := h.st.FindLiveSessionByProcess(h.ctx(), d.machineID, row.PID, row.ProcessStartedAt)
	if err != nil || back.LaneID == adopted || back.Role != store.RoleDriven || back.CoordinatorLaneID != nil {
		t.Fatalf("released and seen again = %s role %s coordinator %v, %v; want a new driven lane", back.LaneID, back.Role, back.CoordinatorLaneID, err)
	}
}

func TestManagedWorkerKeepsLaunchProject(t *testing.T) {
	h := newHarness(t)
	d := h.joined("alpha")
	worker, row := startedClaude(h, d)
	other, err := h.st.CreateProject(h.ctx(), store.NewProject{Slug: "beta", Name: "beta", Repositories: []store.NewRepository{{Slug: "repo", RepoURL: "git@github.com:example/atc-tower.git"}}}, ownerLogin)
	if err != nil {
		t.Fatal(err)
	}
	row.ProjectID = other.ID
	row.StateAt = h.nowMs() + 10
	d.upload(d.event(protocol.EventSessionUpdated, worker.LaneID, 1, row))
	got, err := h.st.GetSession(h.ctx(), worker.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	if deref(got.ProjectID) != deref(worker.ProjectID) {
		t.Fatal("discovery moved managed worker to another project")
	}
}
