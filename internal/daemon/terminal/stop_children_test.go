package terminal_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestManagedStopEndsDetachedChildren(t *testing.T) {
	for _, mode := range []string{protocol.StopGraceful, protocol.StopKill, "already-exited"} {
		t.Run(mode, func(t *testing.T) {
			r := newRig(t, func(o *rigOptions) { o.timing.StopGrace = 200 * time.Millisecond })
			r.writeEnv(map[string]string{fakeModeEnv: "daemon-child"})
			item := r.launchItem(r.newRepo("example"))
			started := r.launched(item)
			var child fakeRecord
			var childStart int64
			waitFor(t, "detached child record", func() bool {
				raw, err := os.ReadFile(filepath.Join(r.state, "fake-record.json.child"))
				if err != nil || json.Unmarshal(raw, &child) != nil || child.PID <= 0 {
					return false
				}
				table, err := proc.System().Table(t.Context())
				if err != nil {
					return false
				}
				p, ok := table.Get(child.PID)
				childStart = p.StartedAt()
				return ok
			})
			t.Cleanup(func() {
				table, err := proc.System().Table(context.Background())
				if err != nil {
					return
				}
				if p, ok := table.Get(child.PID); ok && p.StartedAt() == childStart {
					_ = syscall.Kill(child.PID, syscall.SIGKILL)
				}
			})
			if pgid, err := syscall.Getpgid(child.PID); err != nil || pgid != child.PID {
				t.Fatalf("child did not detach: pgid=%d err=%v", pgid, err)
			}
			if mode == "already-exited" {
				if err := syscall.Kill(started.PID, syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
				waitFor(t, "parent to exit", func() bool {
					table, err := proc.System().Table(t.Context())
					if err != nil {
						return false
					}
					_, alive := table.Get(started.PID)
					return !alive
				})
				mode = protocol.StopGraceful
			}
			r.applyStop(stopItem(item, started, mode))
			r.waitEvent(protocol.EventSessionStopped, 1)
			table, err := proc.System().Table(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if _, alive := table.Get(child.PID); alive {
				t.Fatal("stop reported completion while its detached child still runs")
			}
		})
	}
}

// detachedChild waits for the fake CLI's detached child, one other than exclude, and kills it when the test ends if
// it still runs with the same start time.
func (r *rig) detachedChild(t *testing.T, exclude int) (int, int64) {
	t.Helper()
	var child fakeRecord
	var start int64
	waitFor(t, "detached child record", func() bool {
		raw, err := os.ReadFile(filepath.Join(r.state, "fake-record.json.child"))
		if err != nil || json.Unmarshal(raw, &child) != nil || child.PID <= 0 || child.PID == exclude {
			return false
		}
		table, err := proc.System().Table(t.Context())
		if err != nil {
			return false
		}
		p, ok := table.Get(child.PID)
		start = p.StartedAt()
		return ok
	})
	t.Cleanup(func() {
		if childRuns(context.Background(), child.PID, start) {
			_ = syscall.Kill(child.PID, syscall.SIGKILL)
		}
	})
	return child.PID, start
}

func childRuns(ctx context.Context, pid int, start int64) bool {
	table, err := proc.System().Table(ctx)
	if err != nil {
		return false
	}
	p, ok := table.Get(pid)
	return ok && p.StartedAt() == start
}

func TestStopOfOneLaneLeavesAnotherLanesMarkedChild(t *testing.T) {
	r := newRig(t, func(o *rigOptions) { o.timing.StopGrace = 200 * time.Millisecond })
	r.writeEnv(map[string]string{fakeModeEnv: "daemon-child"})
	a := r.launchItem(r.newRepo("alpha"))
	startedA := r.launched(a)
	childA, startA := r.detachedChild(t, 0)
	b := r.launchItem(r.newRepo("beta"))
	startedB := r.launched(b)
	childB, startB := r.detachedChild(t, childA)

	r.applyStop(stopItem(a, startedA, protocol.StopGraceful))
	r.waitEvent(protocol.EventSessionStopped, 1)
	if childRuns(t.Context(), childA, startA) {
		t.Fatal("lane A's detached child survived its stop")
	}
	if !childRuns(t.Context(), childB, startB) {
		t.Fatal("a stop of lane A ended lane B's detached child")
	}
	if !childRuns(t.Context(), startedB.PID, startedB.ProcessStartedAt) {
		t.Fatal("a stop of lane A ended lane B's provider")
	}
}

// failingScopes is a scope controller over invented units whose stop fails until the test allows it; nothing reaches
// systemd.
type failingScopes struct {
	mu      sync.Mutex
	failing bool
	alive   bool
	stops   int
}

func (s *failingScopes) Pane(pid int) string           { return fmt.Sprintf("atc-test-%d.scope", pid) }
func (s *failingScopes) Members(string) ([]int, error) { return nil, nil }
func (s *failingScopes) Alive(string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alive
}

func (s *failingScopes) Stop(context.Context, string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stops++
	if s.failing {
		return errors.New("scope kill timed out")
	}
	s.alive = false
	return nil
}

func (s *failingScopes) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stops
}

// TestFailedChildCleanupHoldsTheWorktreeAndTheExitReport covers terminal.md, "Stop": a stop whose child cleanup
// fails reports nothing, and neither the upkeep that finds the dead pane nor the launch's start watch removes the
// worktree, nor does the upkeep report the exit, until a retry of the cleanup succeeds.
func TestFailedChildCleanupHoldsTheWorktreeAndTheExitReport(t *testing.T) {
	for _, during := range []string{"upkeep", "start watch"} {
		t.Run(during, func(t *testing.T) {
			scopes := &failingScopes{failing: true, alive: true}
			r := newRig(t, func(o *rigOptions) {
				o.scopes, o.timing.ReapEvery, o.timing.DeadPaneKept = scopes, 100*time.Millisecond, 300*time.Millisecond
				if during == "upkeep" {
					o.timing.StartWatch = []time.Duration{200 * time.Millisecond, 400 * time.Millisecond}
				}
			})
			t.Cleanup(func() {
				if t.Failed() {
					t.Log(r.logs.String())
				}
			})
			item := r.launchItem(r.newRepo("alpha"))
			r.worktreeOf(&item, "lab/held")
			started := r.launched(item)
			if during == "upkeep" {
				waitFor(t, "the start watch to end", func() bool { return !r.handler.InStartWatch(item.LaneID, item.LaunchID) })
			}

			r.applyStop(stopItem(item, started, protocol.StopKill))
			// The stop and at least two later passes tried the cleanup and failed, unless the worktree went first.
			waitFor(t, "the cleanup to fail three times", func() bool {
				_, err := os.Stat(item.Worktree.Path)
				return scopes.count() >= 3 || errors.Is(err, os.ErrNotExist)
			})
			if childRuns(t.Context(), started.PID, started.ProcessStartedAt) {
				t.Fatal("the provider survived its stop")
			}
			if got := len(r.events.ofType(protocol.EventSessionStopped)); got != 0 {
				t.Fatalf("a stop whose cleanup failed was reported %d times", got)
			}
			if got := len(r.events.ofType(protocol.EventSessionProcessExited)); got != 0 {
				t.Fatal("the upkeep reported the exit while the cleanup was pending")
			}
			if _, err := os.Stat(item.Worktree.Path); err != nil {
				t.Fatalf("the worktree was removed while the cleanup was pending: %v", err)
			}

			scopes.mu.Lock()
			scopes.failing = false
			scopes.mu.Unlock()
			r.waitEvent(protocol.EventSessionWorktreeRemoved, 1)
			if _, err := os.Stat(item.Worktree.Path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the worktree outlived the retried cleanup: %v", err)
			}
			if during == "upkeep" {
				exited := decode[protocol.ProcessExited](t, r.waitEvent(protocol.EventSessionProcessExited, 1))
				if exited.Worktree == nil || exited.Worktree.Outcome != protocol.WorktreeOutcomeRemoved {
					t.Fatalf("process_exited after the retry = %+v", exited)
				}
			}
			if scopes.Alive("") {
				t.Fatal("the scope still runs after the cleanup succeeded")
			}
		})
	}
}
