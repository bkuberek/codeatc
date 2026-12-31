package terminal

import (
	"path/filepath"
	"reflect"
	"syscall"
	"testing"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// pendingStop is the entry a stop leaves when its child cleanup failed: the launch's scope, its retained children and
// the pending mark.
func pendingStop(launchID string, generation int) entry {
	return entry{
		LaneID: "alpha", LaunchID: launchID, Generation: generation, PID: 40, ProcessStartedAt: launchStart,
		State: stateLive, Scope: "/user.slice/tmux-spawn-" + launchID + ".scope", CleanupPending: true,
		Children: []protocol.ProcessKey{{PID: 70, ProcessStartedAt: 3000}},
	}
}

func openTestLedger(t *testing.T) (*ledger, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "launches.json")
	l, err := openLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	return l, path
}

// A launch's entry written again, as reportRecovered does after an atcd restart or the start watch does for a dead
// pane, keeps the scope, the retained children and the pending cleanup a stop recorded.
func TestPutOfTheSameLaunchKeepsItsCleanupState(t *testing.T) {
	l, _ := openTestLedger(t)
	old := pendingStop("launch-1", 1)
	if err := l.put(old); err != nil {
		t.Fatal(err)
	}
	again := entry{LaneID: "alpha", LaunchID: "launch-1", Generation: 1, PID: 40, ProcessStartedAt: launchStart, State: stateLive}
	if err := l.put(again); err != nil {
		t.Fatal(err)
	}
	got, _ := l.get("alpha")
	if got.Scope != old.Scope || !reflect.DeepEqual(got.Children, old.Children) || !got.CleanupPending {
		t.Fatalf("rewritten entry lost its cleanup state: scope %q, children %v, pending %v", got.Scope, got.Children, got.CleanupPending)
	}

	// Children the rewrite found are added to those already retained.
	more := again
	more.Children = []protocol.ProcessKey{{PID: 71, ProcessStartedAt: 3000}}
	if err := l.put(more); err != nil {
		t.Fatal(err)
	}
	got, _ = l.get("alpha")
	if want := []protocol.ProcessKey{{PID: 71, ProcessStartedAt: 3000}, {PID: 70, ProcessStartedAt: 3000}}; !reflect.DeepEqual(got.Children, want) {
		t.Fatalf("children = %v, want %v", got.Children, want)
	}
}

// A new launch of the lane replaces the entry, and keeps the earlier launch's pending child cleanup, in
// launches.json, until it succeeds.
func TestPutOfANewLaunchKeepsTheEarlierPendingCleanup(t *testing.T) {
	l, path := openTestLedger(t)
	if err := l.put(pendingStop("launch-1", 1)); err != nil {
		t.Fatal(err)
	}
	next := entry{LaneID: "alpha", LaunchID: "launch-2", Generation: 2, PID: 50, ProcessStartedAt: 4000, State: stateLive,
		Scope: "/user.slice/tmux-spawn-launch-2.scope"}
	if err := l.put(next); err != nil {
		t.Fatal(err)
	}
	reopened, err := openLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := reopened.get("alpha")
	want := []earlierCleanup{{
		LaunchID: "launch-1", Generation: 1, PID: 40, ProcessStartedAt: launchStart,
		Scope: "/user.slice/tmux-spawn-launch-1.scope", Children: []protocol.ProcessKey{{PID: 70, ProcessStartedAt: 3000}},
	}}
	if got.LaunchID != "launch-2" || got.CleanupPending || got.Scope != next.Scope || !reflect.DeepEqual(got.EarlierCleanups, want) {
		t.Fatalf("entry = %+v", got)
	}

	// A third launch keeps it too, and an earlier launch with nothing pending adds nothing.
	third := entry{LaneID: "alpha", LaunchID: "launch-3", Generation: 3, PID: 60, ProcessStartedAt: 5000, State: stateLive}
	if err := l.put(third); err != nil {
		t.Fatal(err)
	}
	if got, _ := l.get("alpha"); !reflect.DeepEqual(got.EarlierCleanups, want) {
		t.Fatalf("earlier cleanups after a third launch = %+v, want %+v", got.EarlierCleanups, want)
	}
	if err := l.forget("alpha"); err != nil {
		t.Fatal(err)
	}
	if _, ok := l.get("alpha"); !ok {
		t.Fatal("an entry holding an earlier launch's pending cleanup was forgotten")
	}
}

// earlierChild is the table and markers of an earlier launch (generation 1) whose child 70 outlived its stop.
func earlierChild() childSource {
	return childSource{
		Static:  &proc.Static{Procs: proc.NewTable([]proc.Proc{{PID: 70, PPID: 1, Start: at(3000)}})},
		markers: map[int]proc.LaneEnvironment{70: {LaneID: "alpha", Generation: "1"}},
	}
}

// The relaunch's own end waits for the earlier launch's cleanup, and runs it.
func TestFinishCleanupRunsTheEarlierLaunchsPendingCleanup(t *testing.T) {
	source := earlierChild()
	h := testHandler(source, &fakeScopes{})
	h.ledger, _ = openTestLedger(t)
	var signaled []int
	h.childSignal = func(pid int, _ syscall.Signal) error {
		signaled = append(signaled, pid)
		source.remove(pid)
		return nil
	}
	if err := h.ledger.put(pendingStop("launch-1", 1)); err != nil {
		t.Fatal(err)
	}
	if err := h.ledger.put(entry{LaneID: "alpha", LaunchID: "launch-2", Generation: 2, PID: 50, ProcessStartedAt: 4000, State: stateDead}); err != nil {
		t.Fatal(err)
	}
	cur, _ := h.ledger.get("alpha")
	if !h.finishCleanup(t.Context(), cur) {
		t.Fatal("the cleanup did not finish")
	}
	if !reflect.DeepEqual(signaled, []int{70}) {
		t.Fatalf("signaled %v, want the earlier launch's child 70", signaled)
	}
	if got, _ := h.ledger.get("alpha"); len(got.EarlierCleanups) != 0 {
		t.Fatalf("earlier cleanups left after they succeeded: %+v", got.EarlierCleanups)
	}
}

// While the relaunch runs, the upkeep retries the earlier launch's cleanup on every pass; a failure keeps it, and a
// closed entry with nothing else left is forgotten once it succeeds.
func TestUpkeepRetriesEarlierCleanupsOfALiveLaunch(t *testing.T) {
	source := earlierChild()
	h := testHandler(source, &fakeScopes{})
	h.ledger, _ = openTestLedger(t)
	refuse := true
	h.childSignal = func(pid int, _ syscall.Signal) error {
		if pid != 70 {
			t.Fatalf("signaled %d, which is not the earlier launch's", pid)
		}
		if refuse {
			return syscall.EIO
		}
		source.remove(pid)
		return nil
	}
	if err := h.ledger.put(pendingStop("launch-1", 1)); err != nil {
		t.Fatal(err)
	}
	if err := h.ledger.put(entry{LaneID: "alpha", LaunchID: "launch-2", Generation: 2, PID: 50, ProcessStartedAt: 4000, State: stateLive}); err != nil {
		t.Fatal(err)
	}
	h.retryEarlierCleanups(t.Context(), h.ledger.all())
	if got, _ := h.ledger.get("alpha"); len(got.EarlierCleanups) != 1 {
		t.Fatalf("a failed retry dropped the earlier cleanup: %+v", got.EarlierCleanups)
	}
	refuse = false
	h.retryEarlierCleanups(t.Context(), h.ledger.all())
	got, ok := h.ledger.get("alpha")
	if !ok || len(got.EarlierCleanups) != 0 || got.State != stateLive {
		t.Fatalf("entry after a successful retry = %+v, %v", got, ok)
	}

	// A closed entry kept only for an earlier cleanup leaves once it succeeds.
	if _, err := h.ledger.update("alpha", func(e *entry) {
		e.State = stateClosed
		e.EarlierCleanups = []earlierCleanup{{LaunchID: "launch-1", Generation: 1, PID: 40, ProcessStartedAt: launchStart}}
	}); err != nil {
		t.Fatal(err)
	}
	h.retryEarlierCleanups(t.Context(), h.ledger.all())
	if _, ok := h.ledger.get("alpha"); ok {
		t.Fatal("a closed entry with nothing left was kept")
	}
}
