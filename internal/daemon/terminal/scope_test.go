package terminal_test

import (
	"context"
	"fmt"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/testwait"
)

type isolatedScopes struct {
	mu      sync.Mutex
	units   map[int]string
	alive   map[string]bool
	stopped []string
}

func (s *isolatedScopes) Pane(pid int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Naming a unit only observes it, as the cgroup read of systemScopes does: a stopped unit stays stopped.
	unit := fmt.Sprintf("atc-test-%d.scope", pid)
	if _, known := s.alive[unit]; !known {
		s.alive[unit] = true
	}
	s.units[pid] = unit
	return unit
}

func (s *isolatedScopes) Alive(unit string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alive[unit]
}

func (s *isolatedScopes) Members(string) ([]int, error) { return nil, nil }

func (s *isolatedScopes) Stop(_ context.Context, unit string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if unit == "" {
		return nil
	}
	if !s.alive[unit] {
		return fmt.Errorf("unexpected scope: %s", unit)
	}
	s.stopped = append(s.stopped, unit)
	s.alive[unit] = false
	return nil
}

func TestManagedStopOnlyStopsRecordedPaneScope(t *testing.T) {
	s := &isolatedScopes{units: map[int]string{}, alive: map[string]bool{}}
	r := newRig(t, func(o *rigOptions) { o.scopes = s })
	a := r.launchItem(r.newRepo("alpha"))
	startedA := r.launched(a)
	b := r.launchItem(r.newRepo("beta"))
	startedB := r.launched(b)
	r.applyStop(stopItem(a, startedA, protocol.StopKill))
	r.waitEvent(protocol.EventSessionStopped, 1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, found := s.units[os.Getpid()]; found {
		t.Fatal("scope resolution used the test process")
	}
	if len(s.units) != 2 || s.units[startedA.PID] == "" || s.units[startedB.PID] == "" {
		t.Fatalf("scope resolution did not use the launched pane PIDs: %v", s.units)
	}
	if len(s.stopped) != 1 || s.stopped[0] != s.units[startedA.PID] || !s.alive[s.units[startedB.PID]] {
		t.Fatalf("stop crossed lane scopes: %v", s.stopped)
	}
	if err := syscall.Kill(startedB.PID, 0); err != nil {
		t.Fatalf("lane B was stopped: %v", err)
	}
}

// heldScopes is a scope controller over invented units whose first stop waits until the test releases it, so a test
// can hold a managed stop in its child cleanup.
type heldScopes struct {
	mu      sync.Mutex
	alive   map[string]bool
	stopped []string
	entered chan struct{}
	release chan struct{}
}

func (s *heldScopes) Pane(pid int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	unit := fmt.Sprintf("atc-test-%d.scope", pid)
	if _, known := s.alive[unit]; !known {
		s.alive[unit] = true
	}
	return unit
}

func (s *heldScopes) Alive(unit string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alive[unit]
}

func (s *heldScopes) Members(string) ([]int, error) { return nil, nil }

func (s *heldScopes) Stop(ctx context.Context, unit string) error {
	s.mu.Lock()
	s.stopped = append(s.stopped, unit)
	first := len(s.stopped) == 1
	s.mu.Unlock()
	if first {
		close(s.entered)
		select {
		case <-s.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.mu.Lock()
	s.alive[unit] = false
	s.mu.Unlock()
	return nil
}

func (s *heldScopes) stops() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.stopped)
}

// TestAStartWatchLeavesARunningStopsCleanupAlone holds a managed stop in its scope cleanup while the start watch reads
// the dead pane: the watch neither stops the scope a second time nor reports the stopped CLI as exited at start.
func TestAStartWatchLeavesARunningStopsCleanupAlone(t *testing.T) {
	s := &heldScopes{alive: map[string]bool{}, entered: make(chan struct{}), release: make(chan struct{})}
	r := newRig(t, func(o *rigOptions) {
		o.scopes = s
		// The watch reads the pane every 100 milliseconds for 30 seconds, so it reads the dead pane while the stop is held.
		for at := 100 * time.Millisecond; at <= 30*time.Second; at += 100 * time.Millisecond {
			o.timing.StartWatch = append(o.timing.StartWatch, at)
		}
	})
	item := r.launchItem(r.newRepo("alpha"))
	started := r.launched(item)
	r.applyStop(stopItem(item, started, protocol.StopKill))
	select {
	case <-s.entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the stop never reached the scope cleanup")
	}
	waitFor(t, "the start watch to stop the scope again or wait for the stop", func() bool {
		return s.stops() > 1 || r.handler.CleanupLockUsers(item.LaneID) > 1
	})
	close(s.release)
	r.waitEvent(protocol.EventSessionStopped, 1)
	waitFor(t, "the start watch to end", func() bool { return !r.handler.InStartWatch(item.LaneID, item.LaunchID) })
	if got := s.stops(); got != 1 {
		t.Errorf("the lane's scope was stopped %d times, want 1", got)
	}
	if failed := r.events.ofType(protocol.EventSessionLaunchFailed); len(failed) != 0 {
		t.Errorf("the start watch reported the stopped CLI as %d launch failure(s)", len(failed))
	}
}

// TestAStartWatchThatWakesAfterTheStopReportsNothing holds the start watch, once it has the lane's cleanup lock, until
// the stop it waited for has returned: the stop closed the session and the entry, so the watch neither reports the CLI
// as exited at start nor writes an entry back for the lane.
func TestAStartWatchThatWakesAfterTheStopReportsNothing(t *testing.T) {
	s := &heldScopes{alive: map[string]bool{}, entered: make(chan struct{}), release: make(chan struct{})}
	r := newRig(t, func(o *rigOptions) {
		o.scopes = s
		for at := 100 * time.Millisecond; at <= 30*time.Second; at += 100 * time.Millisecond {
			o.timing.StartWatch = append(o.timing.StartWatch, at)
		}
	})
	// The hook runs in the watch's goroutine with the lane's lock held. The stop that held the lock first has released
	// it; the hook waits until that stop has returned, as a watch scheduled late would.
	r.handler.OnWatchLocked(func(laneID string) {
		testwait.Until(30*time.Second, 10*time.Millisecond, func() bool { return !r.handler.Stopping(laneID, 0) })
	})
	item := r.launchItem(r.newRepo("alpha"))
	started := r.launched(item)
	r.applyStop(stopItem(item, started, protocol.StopKill))
	select {
	case <-s.entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the stop never reached the scope cleanup")
	}
	waitFor(t, "the start watch to wait for the stop", func() bool { return r.handler.CleanupLockUsers(item.LaneID) > 1 })
	close(s.release)
	r.waitEvent(protocol.EventSessionStopped, 1)
	waitFor(t, "the start watch to end", func() bool { return !r.handler.InStartWatch(item.LaneID, item.LaunchID) })
	if failed := r.events.ofType(protocol.EventSessionLaunchFailed); len(failed) != 0 {
		t.Errorf("the start watch reported the stopped CLI as %d launch failure(s) after session.stopped", len(failed))
	}
	if e, ok := r.handler.LedgerOf(item.LaneID); ok && e.State == "dead" {
		t.Errorf("the start watch wrote back a dead entry for the stopped lane: %+v", e)
	}
	if got := s.stops(); got != 1 {
		t.Errorf("the lane's scope was stopped %d times, want 1", got)
	}
}

// TestACleanupRetryForAForgottenLaneRunsNothing retries a pending cleanup read before the lane's entry was forgotten:
// an entry is forgotten only after its cleanup finished, so the retry stops no scope.
func TestACleanupRetryForAForgottenLaneRunsNothing(t *testing.T) {
	s := &isolatedScopes{units: map[int]string{}, alive: map[string]bool{"atc-test-gone.scope": true}}
	r := newRig(t, func(o *rigOptions) { o.scopes = s })
	stale := terminal.LedgerEntry{LaneID: "lane-gone", LaunchID: "launch-gone", State: "closed", Scope: "atc-test-gone.scope", CleanupPending: true}
	if !r.handler.FinishCleanup(stale) {
		t.Fatal("the retry for a forgotten lane reported its cleanup unfinished")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.stopped) != 0 {
		t.Fatalf("the retry for a forgotten lane stopped %v", s.stopped)
	}
}

// TestAStopAfterTheStartWatchReportedTheCLIDeadWritesNoSecondEnd holds the start watch after it has found the launch
// its to report, with the lane's cleanup lock held, until a stop of the lane waits for that lock: the watch reports
// the CLI as exited at start, and the stop that follows cleans the children once and writes no session.stopped.
func TestAStopAfterTheStartWatchReportedTheCLIDeadWritesNoSecondEnd(t *testing.T) {
	s := &isolatedScopes{units: map[int]string{}, alive: map[string]bool{}}
	r := newRig(t, func(o *rigOptions) {
		o.scopes = s
		for at := 100 * time.Millisecond; at <= 30*time.Second; at += 100 * time.Millisecond {
			o.timing.StartWatch = append(o.timing.StartWatch, at)
		}
	})
	var stop protocol.StopItem
	stopReady := make(chan struct{})
	r.handler.OnWatchReports(func(laneID string) {
		<-stopReady
		r.applyStop(stop)
		testwait.Until(30*time.Second, 10*time.Millisecond, func() bool { return r.handler.CleanupLockUsers(laneID) > 1 })
	})
	item := r.launchItem(r.newRepo("alpha"))
	started := r.launched(item)
	stop = stopItem(item, started, protocol.StopKill)
	close(stopReady)
	// The CLI dies on its own, in its start watch.
	if err := syscall.Kill(started.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	r.waitEvent(protocol.EventSessionLaunchFailed, 1)
	key := terminal.StopKey(item.LaneID, item.Generation)
	waitFor(t, "the stop to be applied", func() bool {
		return r.host.outcome(key) != "" && !r.handler.Stopping(item.LaneID, 0)
	})
	if got := len(r.events.ofType(protocol.EventSessionStopped)); got != 0 {
		t.Errorf("the stop wrote %d session.stopped after the watch's session.launch_failed", got)
	}
	if got := len(r.events.ofType(protocol.EventSessionLaunchFailed)); got != 1 {
		t.Errorf("%d session.launch_failed, want 1", got)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.stopped) != 1 || s.stopped[0] != s.units[started.PID] {
		t.Errorf("scope stops = %v, want the lane's scope once", s.stopped)
	}
}
