package terminal

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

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

	// Children the rewrite found are added after those already retained, which the bound drops last.
	more := again
	more.Children = []protocol.ProcessKey{{PID: 71, ProcessStartedAt: 3000}}
	if err := l.put(more); err != nil {
		t.Fatal(err)
	}
	got, _ = l.get("alpha")
	if want := []protocol.ProcessKey{{PID: 70, ProcessStartedAt: 3000}, {PID: 71, ProcessStartedAt: 3000}}; !reflect.DeepEqual(got.Children, want) {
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
	if err := l.forget("alpha", "launch-3"); err != nil {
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
	if failed := h.retryEarlierCleanups(t.Context(), h.ledger.all()); !failed["alpha"] {
		t.Fatalf("failed lanes = %v, want alpha, which the rest of the pass leaves alone", failed)
	}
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

// A lane being stopped is left to its stop, which holds the lane's cleanup lock for its whole run and runs the earlier
// cleanups at its end: the upkeep does not wait for the stop.
func TestUpkeepLeavesTheEarlierCleanupsOfALaneBeingStoppedToTheStop(t *testing.T) {
	h := testHandler(earlierChild(), &fakeScopes{})
	h.ledger, _ = openTestLedger(t)
	h.childSignal = func(pid int, _ syscall.Signal) error {
		t.Errorf("signaled %d while a stop of the lane holds its cleanup", pid)
		return nil
	}
	if err := h.ledger.put(pendingStop("launch-1", 1)); err != nil {
		t.Fatal(err)
	}
	if err := h.ledger.put(entry{LaneID: "alpha", LaunchID: "launch-2", Generation: 2, PID: 50, ProcessStartedAt: 4000, State: stateLive}); err != nil {
		t.Fatal(err)
	}
	h.inflight = map[string]bool{stopKey("alpha", 2): true}
	unlock := h.laneCleanups.lock("alpha")
	defer unlock()
	done := make(chan map[string]bool, 1)
	go func() { done <- h.retryEarlierCleanups(t.Context(), h.ledger.all()) }()
	select {
	case failed := <-done:
		if len(failed) != 0 {
			t.Fatalf("failed lanes = %v, want none", failed)
		}
	case <-time.After(time.Minute):
		t.Fatal("the upkeep waited for the stop of the lane")
	}
	if got, _ := h.ledger.get("alpha"); len(got.EarlierCleanups) != 1 {
		t.Fatalf("earlier cleanups = %+v, want the one the stop's end runs", got.EarlierCleanups)
	}
}

// The upkeep can hold a copy of a launch read before a new launch replaced it. The cleanup that copy has pending was
// carried into the new entry, so it runs once, as an earlier cleanup: never again from the stale copy, whose scope is
// here the new launch's own.
func TestFinishCleanupOfAStaleCopyOfAReplacedLaunchRunsItsCleanupOnce(t *testing.T) {
	source := earlierChild()
	scopes := &namedScopes{fakeScopes: fakeScopes{alive: true}}
	h := testHandler(source, scopes)
	h.ledger, _ = openTestLedger(t)
	var signaled []int
	h.childSignal = func(pid int, _ syscall.Signal) error {
		signaled = append(signaled, pid)
		source.remove(pid)
		return nil
	}
	stale := pendingStop("launch-1", 1)
	stale.State = stateDead
	if err := h.ledger.put(stale); err != nil {
		t.Fatal(err)
	}
	if err := h.ledger.put(entry{LaneID: "alpha", LaunchID: "launch-2", Generation: 2, PID: 50, ProcessStartedAt: 4000,
		State: stateLive, Scope: stale.Scope}); err != nil {
		t.Fatal(err)
	}
	if !h.finishCleanup(t.Context(), stale) {
		t.Fatal("the cleanup did not finish")
	}
	if !reflect.DeepEqual(signaled, []int{70}) {
		t.Fatalf("signaled %v, want the earlier launch's child 70 once", signaled)
	}
	if stopped := scopes.stoppedScopes(); len(stopped) != 0 {
		t.Fatalf("stopped scopes %v, one of them the new launch's own", stopped)
	}
	got, _ := h.ledger.get("alpha")
	if got.LaunchID != "launch-2" || got.State != stateLive || len(got.EarlierCleanups) != 0 {
		t.Fatalf("entry = %+v", got)
	}
}

// A lane whose stops keep failing keeps the newest maxEarlierCleanups earlier cleanups, oldest first, and logs each
// one it drops.
func TestPutKeepsTheNewestEarlierCleanups(t *testing.T) {
	l, _ := openTestLedger(t)
	var logged bytes.Buffer
	l.logger = slog.New(slog.NewTextHandler(&logged, nil))
	launches := maxEarlierCleanups + 2
	for n := 1; n <= launches; n++ {
		if err := l.put(pendingStop(fmt.Sprintf("launch-%d", n), n)); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := l.get("alpha")
	var ids []string
	for _, c := range got.EarlierCleanups {
		ids = append(ids, c.LaunchID)
	}
	var want []string
	for n := launches - maxEarlierCleanups; n < launches; n++ {
		want = append(want, fmt.Sprintf("launch-%d", n))
	}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("earlier cleanups = %v, want %v", ids, want)
	}
	if !got.CleanupPending || got.LaunchID != fmt.Sprintf("launch-%d", launches) {
		t.Fatalf("entry = %+v", got)
	}
	if out := logged.String(); !strings.Contains(out, "launch=launch-1 ") || strings.Contains(out, "launch=launch-2 ") {
		t.Fatalf("log = %q, want only launch-1 dropped", out)
	}
}

// namedScopes is fakeScopes for a test that needs scopes told apart: no scope is the empty one, and it records the
// scopes it stopped.
type namedScopes struct {
	fakeScopes
	stopped []string
}

func (s *namedScopes) Alive(scope string) bool { return scope != "" && s.fakeScopes.Alive(scope) }

func (s *namedScopes) Stop(ctx context.Context, scope string) error {
	s.mu.Lock()
	s.stopped = append(s.stopped, scope)
	s.mu.Unlock()
	return s.fakeScopes.Stop(ctx, scope)
}

func (s *namedScopes) stoppedScopes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.stopped)
}
