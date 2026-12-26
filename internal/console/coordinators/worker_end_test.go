package coordinators_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// uploadExit uploads one session.process_exited for a lane, as atcd's upkeep reports it.
func uploadExit(t *testing.T, m *machine, seq int64, id, lane string, report protocol.ProcessExited) {
	t.Helper()
	ev, err := protocol.NewEvent(seq, id, protocol.EventSessionProcessExited, 1765690000000+seq, lane, report.Generation, report)
	if err != nil {
		t.Fatal(err)
	}
	if reply, err := m.client.Upload(t.Context(), protocol.UploadRequest{Epoch: m.epoch, Events: []protocol.Event{ev}}); err != nil || len(reply.Rejected) != 0 {
		t.Fatalf("upload: %+v %v", reply, err)
	}
}

func notices(t *testing.T, r *rig, lane string) []store.Message {
	t.Helper()
	messages, err := r.st.ListOpenMessages(t.Context(), lane)
	if err != nil {
		t.Fatal(err)
	}
	return messages
}

func ownerNotices(t *testing.T, r *rig, about string) []store.Message {
	t.Helper()
	inbox, err := r.st.ListInbox(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []store.Message
	for _, m := range inbox {
		if m.FromKind == store.FromSystem && strings.Contains(m.Body, about) {
			out = append(out, m)
		}
	}
	return out
}

// A worker whose process ends without a stop request is ended with what atcd saw, and its coordinator and the owner
// are told once: the coordinator with the pane's last lines, the owner without them (coordinators.md, "Unrequested
// ends").
func TestAWorkerThatEndsUnrequestedIsReportedToItsCoordinatorAndTheOwner(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateIdle, "")
	launched, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "work"})
	if err != nil {
		t.Fatal(err)
	}
	worker := r.started(launched, store.StateWorking, "")
	report := protocol.ProcessExited{
		Generation: worker.Generation, Cause: protocol.ExitCausePaneDead, Signal: "SIGKILL", ScreenTail: "running the tests",
		Worktree: &protocol.WorktreeOutcome{Path: "/home/user/development/.worktrees/zeta/repo/" + worker.LaneID, Outcome: protocol.WorktreeOutcomeKept, Reason: protocol.KeptUncommitted},
	}
	id := protocol.NewULID()
	uploadExit(t, alpha, 1, id, worker.LaneID, report)

	ended, err := r.st.GetSession(t.Context(), worker.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	if ended.State != store.StateEnded || deref(ended.EndReason) != protocol.EndExited {
		t.Fatalf("the worker is %s (%s), want ended as exited", ended.State, deref(ended.EndReason))
	}
	told := notices(t, r, coord.LaneID)
	if len(told) != 1 {
		t.Fatalf("the coordinator got %d notices, want 1", len(told))
	}
	body := told[0].Body
	for _, want := range []string{worker.Handle, "lane:" + worker.LaneID, "alpha", "exited", "SIGKILL", report.Worktree.Path, "uncommitted", "running the tests"} {
		if !strings.Contains(body, want) {
			t.Errorf("the coordinator's notice lacks %q: %s", want, body)
		}
	}
	if told[0].FromKind != store.FromSystem || told[0].Kind != store.MsgNotice {
		t.Errorf("notice from %s kind %s", told[0].FromKind, told[0].Kind)
	}
	owner := ownerNotices(t, r, "lane:"+worker.LaneID)
	if len(owner) != 1 || strings.Contains(owner[0].Body, "running the tests") || !strings.Contains(owner[0].Body, "uncommitted") {
		t.Fatalf("owner notices = %+v, want one without the pane's lines", owner)
	}

	// atcd sends the report again (a lost answer): the console applies a fact once.
	uploadExit(t, alpha, 2, id, worker.LaneID, report)
	if got := len(notices(t, r, coord.LaneID)); got != 1 {
		t.Errorf("a repeated report told the coordinator %d times", got)
	}
	if got := len(ownerNotices(t, r, "lane:"+worker.LaneID)); got != 1 {
		t.Errorf("a repeated report told the owner %d times", got)
	}
}

// Discovery usually ends the lane first, as process_gone; the report that follows still tells, with that reason.
// A worker that was asked to stop, and a report about another generation, tell no one.
func TestOnlyAnUnrequestedEndOfTheCurrentGenerationIsReported(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous", "max_workers": 6})
	coord := r.coordinator(alpha, p.ID)
	r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateIdle, "")
	launch := func() store.Session {
		launched, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "work"})
		if err != nil {
			t.Fatal(err)
		}
		return r.started(launched, store.StateIdle, "")
	}
	gone, stopped, other := launch(), launch(), launch()

	if _, _, err := r.st.EndSession(t.Context(), gone.LaneID, store.EndParams{Reason: protocol.EndProcessGone, Source: store.StateSourceProcess}); err != nil {
		t.Fatal(err)
	}
	uploadExit(t, alpha, 1, protocol.NewULID(), gone.LaneID, protocol.ProcessExited{Generation: gone.Generation, Cause: protocol.ExitCausePaneDead, ExitCode: new(int)})
	told := notices(t, r, coord.LaneID)
	if len(told) != 1 || !strings.Contains(told[0].Body, "process_gone, exit status 0") || !strings.Contains(told[0].Body, "no worktree") {
		t.Fatalf("notices = %+v, want one for the lane discovery ended", told)
	}

	if _, _, err := r.st.RequestStop(t.Context(), stopped.LaneID, store.StopRequest{Mode: store.StopGraceful, By: store.OwnerActor(ownerLogin)}); err != nil {
		t.Fatal(err)
	}
	uploadExit(t, alpha, 2, protocol.NewULID(), stopped.LaneID, protocol.ProcessExited{Generation: stopped.Generation, Cause: protocol.ExitCauseTmuxGone})
	uploadExit(t, alpha, 3, protocol.NewULID(), other.LaneID, protocol.ProcessExited{Generation: other.Generation + 1, Cause: protocol.ExitCauseTmuxGone})
	if got := notices(t, r, coord.LaneID); len(got) != 1 {
		t.Errorf("the coordinator got %d notices, want only the first: %+v", len(got), got)
	}
	still, err := r.st.GetSession(t.Context(), other.LaneID)
	if err != nil || still.State == store.StateEnded {
		t.Errorf("a report for another generation ended the lane: %+v %v", still.State, err)
	}
}
