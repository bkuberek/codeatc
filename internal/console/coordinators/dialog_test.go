package coordinators_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// desiredLaunch is the launch item of a lane in the machine's desired state.
func (m *machine) desiredLaunch(lane string) protocol.LaunchItem {
	m.r.t.Helper()
	d, err := m.client.Desired(m.r.t.Context(), m.epoch, 0)
	if err != nil {
		m.r.t.Fatal(err)
	}
	for _, item := range d.Launches {
		if item.LaneID == lane {
			return item
		}
	}
	m.r.t.Fatalf("no launch of lane:%s in desired state", lane)
	return protocol.LaunchItem{}
}

// A project trusts its own worktrees by default, and its launches say so to atcd; turned off, they do not, a launch
// accepted while it was on and still waiting for its machine included: desired state reads the setting anew.
func TestALaunchCarriesTheProjectsTrustSetting(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous", "max_workers": 6})
	if !p.TrustOwnWorktrees {
		t.Fatal("a new project does not trust its own worktrees")
	}
	coord := r.coordinator(alpha, p.ID)
	r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateIdle, "")
	on, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "work"})
	if err != nil {
		t.Fatal(err)
	}
	if !alpha.desiredLaunch(on.LaneID).TrustOwnDirs {
		t.Error("the launch does not carry the setting")
	}
	if got := r.do(http.MethodPatch, "/v1/projects/zeta", map[string]any{"trust_own_worktrees": false}); got.status != http.StatusOK {
		t.Fatalf("patch: %d", got.status)
	}
	off, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "work"})
	if err != nil {
		t.Fatal(err)
	}
	if alpha.desiredLaunch(off.LaneID).TrustOwnDirs {
		t.Error("the launch carries a setting that is off")
	}
	if alpha.desiredLaunch(on.LaneID).TrustOwnDirs {
		t.Error("a launch accepted before the setting was turned off still carries it")
	}
	// A repeat of the first request is the same launch, whatever the setting says now.
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "work", LaunchID: on.LaunchID}); err != nil {
		t.Errorf("a repeated launch request after the setting changed: %v", err)
	}
}

func uploadDialog(t *testing.T, m *machine, seq int64, id, lane string, report protocol.DialogWaiting) {
	t.Helper()
	ev, err := protocol.NewEvent(seq, id, protocol.EventSessionDialogWaiting, 1765690000000+seq, lane, report.Generation, report)
	if err != nil {
		t.Fatal(err)
	}
	if reply, err := m.client.Upload(t.Context(), protocol.UploadRequest{Epoch: m.epoch, Events: []protocol.Event{ev}}); err != nil || len(reply.Rejected) != 0 {
		t.Fatalf("upload: %+v %v", reply, err)
	}
}

// launchWorker launches a Claude Code worker for the coordinator and starts it.
func launchWorker(t *testing.T, r *rig, m *machine, coord store.Session) store.Session {
	t.Helper()
	launched, err := m.launch(coord.LaneID, protocol.LabLaunch{Machine: m.name, Provider: "claude", Prompt: "work"})
	if err != nil {
		t.Fatal(err)
	}
	return r.started(launched, store.StateStarting, "")
}

// A worker that waits on a dialog atcd left is reported once to the coordinator that launched it, and to the owner,
// with an operational notification (terminal.md, "First-run dialogs"). The coordinator gets the trust keys only for
// the trust dialog of the worker's own directory that atcd answered and saw stay; with the project's setting off it
// is told that the owner answers, and for any other dialog to read the screen and leave it to the owner. A repeat of
// the report, and a report about an earlier launch, tell no one.
func TestAWorkerWaitingOnADialogIsReportedToItsCoordinatorAndTheOwner(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous", "max_workers": 10})
	coord := r.coordinator(alpha, p.ID)
	r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateIdle, "")
	seq := int64(0)
	for _, c := range []struct {
		dialog, cause string
		has, lacks    []string
	}{
		{protocol.DialogTrust, protocol.DialogUnanswered, []string{"trust dialog", "answered it and it stayed", "atc screen", "Down Enter"}, nil},
		{protocol.DialogTrust, protocol.DialogTrustOff, []string{"trust dialog", "is off", "The owner must answer it"}, []string{"Down Enter", "atc answer"}},
		{protocol.DialogTrust, protocol.DialogOutsideProject, []string{"other than the worker's own", "atc screen", "tell the owner"}, []string{"Down Enter", "atc answer"}},
		{protocol.DialogUnknown, protocol.DialogNotRecognized, []string{"does not recognize", "atc screen", "tell the owner"}, []string{"Down Enter", "atc answer"}},
		{protocol.DialogLogin, protocol.DialogNotAnswered, []string{"login menu", "atc screen", "tell the owner"}, []string{"Down Enter", "atc answer"}},
	} {
		t.Run(c.dialog+"/"+c.cause, func(t *testing.T) {
			worker := launchWorker(t, r, alpha, coord)
			before := len(notices(t, r, coord.LaneID))
			report := protocol.DialogWaiting{LaunchID: deref(worker.LaunchID), Generation: worker.Generation, Dialog: c.dialog, Cause: c.cause}
			id := protocol.NewULID()
			seq++
			uploadDialog(t, alpha, seq, id, worker.LaneID, report)
			told := notices(t, r, coord.LaneID)
			if len(told) != before+1 {
				t.Fatalf("the coordinator got %d notices, want 1", len(told)-before)
			}
			body := ""
			for _, m := range told {
				if strings.Contains(m.Body, "lane:"+worker.LaneID) {
					body = m.Body
				}
			}
			for _, want := range append([]string{worker.Handle, "lane:" + worker.LaneID, "alpha"}, c.has...) {
				if !strings.Contains(body, want) {
					t.Errorf("the coordinator's notice lacks %q: %s", want, body)
				}
			}
			for _, not := range c.lacks {
				if strings.Contains(body, not) {
					t.Errorf("the coordinator's notice has %q: %s", not, body)
				}
			}
			owner := ownerNotices(t, r, "lane:"+worker.LaneID)
			if len(owner) != 1 || deref(owner[0].AboutLaneID) != worker.LaneID || strings.Contains(owner[0].Body, "Down Enter") {
				t.Fatalf("owner notices = %+v", owner)
			}
			seq++
			uploadDialog(t, alpha, seq, id, worker.LaneID, report)
			stale := report
			stale.LaunchID = protocol.NewULID()
			seq++
			uploadDialog(t, alpha, seq, protocol.NewULID(), worker.LaneID, stale)
			// Another report of the same generation, under another event ID, is the same dialog.
			seq++
			uploadDialog(t, alpha, seq, protocol.NewULID(), worker.LaneID, report)
			if got := len(notices(t, r, coord.LaneID)) - before; got != 1 {
				t.Errorf("the coordinator was told %d times", got)
			}
			if got := len(ownerNotices(t, r, "lane:"+worker.LaneID)); got != 1 {
				t.Errorf("the owner was told %d times", got)
			}
		})
	}
}

// dialogRow is what discovery reports of a managed worker whose screen shows a dialog before its first prompt.
func dialogRow(r *rig, worker store.Session) protocol.SessionRow {
	return protocol.SessionRow{
		LaneID: protocol.NullString(worker.LaneID), Generation: worker.Generation, Provider: worker.Provider, Kind: protocol.KindManaged,
		LaunchID: deref(worker.LaunchID), PID: *worker.PID, ProcessStartedAt: *worker.ProcessStartedAt,
		State: protocol.StateWaitingForInput, StateReason: protocol.StateReasonAwaitingDialog, StateSource: store.StateSourceProcess,
		StateAt: r.clock.Now().UnixMilli(), TmuxSocket: deref(worker.TmuxSocket), TmuxConsole: worker.TmuxConsole,
		TmuxTarget: deref(worker.TmuxTarget), TerminalKind: protocol.TerminalTmux,
	}
}

// A dialog that discovery reads on a worker's screen once atcd's watch is over (one that came later, or that an atcd
// restart left unreported) is told once per generation, with no keys, as atcd's own report is; one that atcd's watch
// still covers is left to atcd, and atcd's report after the console told tells no one again.
func TestADialogDiscoverySeesAfterTheWatchIsReported(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateIdle, "")
	worker := launchWorker(t, r, alpha, coord)

	seq := int64(0)
	row := func() {
		t.Helper()
		seq++
		ev, err := protocol.NewEvent(seq, protocol.NewULID(), protocol.EventSessionUpdated, r.clock.Now().UnixMilli(), worker.LaneID, worker.Generation, dialogRow(r, worker))
		if err != nil {
			t.Fatal(err)
		}
		if reply, err := alpha.client.Upload(t.Context(), protocol.UploadRequest{Epoch: alpha.epoch, Events: []protocol.Event{ev}}); err != nil || len(reply.Rejected) != 0 {
			t.Fatalf("upload: %+v %v", reply, err)
		}
	}
	r.clock.Advance(10 * time.Second)
	row()
	if got := len(notices(t, r, coord.LaneID)); got != 0 {
		t.Fatalf("a dialog inside atcd's watch was told: %d notices", got)
	}
	if s, err := r.st.GetSession(t.Context(), worker.LaneID); err != nil || deref(s.StateReason) != protocol.StateReasonAwaitingDialog {
		t.Fatalf("the worker is %+v, %v: want awaiting_dialog", s.StateReason, err)
	}
	// The same state, reported after the watch: told once, however often it is reported again.
	r.clock.Advance(console.DialogSeenAfter)
	row()
	r.clock.Advance(time.Second)
	row()
	told := notices(t, r, coord.LaneID)
	if len(told) != 1 {
		t.Fatalf("the coordinator got %d notices, want 1", len(told))
	}
	for _, want := range []string{"lane:" + worker.LaneID, "does not recognize", "atc screen", "tell the owner"} {
		if !strings.Contains(told[0].Body, want) {
			t.Errorf("the notice lacks %q: %s", want, told[0].Body)
		}
	}
	if strings.Contains(told[0].Body, "Down Enter") {
		t.Errorf("the notice gives keys: %s", told[0].Body)
	}
	seq++
	uploadDialog(t, alpha, seq, protocol.NewULID(), worker.LaneID, protocol.DialogWaiting{
		LaunchID: deref(worker.LaunchID), Generation: worker.Generation, Dialog: protocol.DialogTrust, Cause: protocol.DialogUnanswered,
	})
	if got := len(notices(t, r, coord.LaneID)); got != 1 {
		t.Errorf("the coordinator was told %d times", got)
	}
	if got := len(ownerNotices(t, r, "lane:"+worker.LaneID)); got != 1 {
		t.Errorf("the owner was told %d times", got)
	}
}
