package coordinators_test

import (
	"net/http"
	"strings"
	"testing"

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

// A project trusts its own worktrees by default, and its launches say so to atcd; turned off, they do not.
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

// A worker that waits on a dialog atcd left is reported once to the coordinator that launched it, with how to answer,
// and to the owner, with an operational notification (terminal.md, "First-run dialogs"). A report about an earlier
// launch tells no one.
func TestAWorkerWaitingOnADialogIsReportedToItsCoordinatorAndTheOwner(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateIdle, "")
	launched, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "work"})
	if err != nil {
		t.Fatal(err)
	}
	worker := r.started(launched, store.StateStarting, "")
	report := protocol.DialogWaiting{LaunchID: deref(worker.LaunchID), Generation: worker.Generation, Dialog: protocol.DialogTrust, Cause: protocol.DialogTrustOff}
	id := protocol.NewULID()
	uploadDialog(t, alpha, 1, id, worker.LaneID, report)

	told := notices(t, r, coord.LaneID)
	if len(told) != 1 {
		t.Fatalf("the coordinator got %d notices, want 1", len(told))
	}
	for _, want := range []string{worker.Handle, "lane:" + worker.LaneID, "alpha", "trust dialog", "is off", "atc screen lane:" + worker.LaneID, "Down Enter"} {
		if !strings.Contains(told[0].Body, want) {
			t.Errorf("the coordinator's notice lacks %q: %s", want, told[0].Body)
		}
	}
	owner := ownerNotices(t, r, "lane:"+worker.LaneID)
	if len(owner) != 1 || deref(owner[0].AboutLaneID) != worker.LaneID || !strings.Contains(owner[0].Body, "trust dialog") {
		t.Fatalf("owner notices = %+v", owner)
	}
	// A repeat of the report, and a report about an earlier launch, tell no one again.
	uploadDialog(t, alpha, 2, id, worker.LaneID, report)
	stale := report
	stale.LaunchID = protocol.NewULID()
	uploadDialog(t, alpha, 3, protocol.NewULID(), worker.LaneID, stale)
	if got := len(notices(t, r, coord.LaneID)); got != 1 {
		t.Errorf("the coordinator was told %d times", got)
	}
	if got := len(ownerNotices(t, r, "lane:"+worker.LaneID)); got != 1 {
		t.Errorf("the owner was told %d times", got)
	}
}
