package terminal_test

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestReviewIdleStopRetainsCleanWorktree(t *testing.T) {
	// The baseline ordinary graceful item reproduced deletion. Idle stops now
	// carry an explicit retention choice, persisted before signalling.
	r, _, item := worktreeRig(t, "lab/idle-review", nil, func(stop *protocol.StopItem) { stop.KeepWorktree = true })
	kept := decode[protocol.WorktreeKept](t, r.waitEvent(protocol.EventSessionWorktreeKept, 1))
	if kept.Reason != protocol.KeptRetained {
		t.Fatalf("reason=%s", kept.Reason)
	}
	if _, err := os.Stat(item.Worktree.Path); err != nil {
		t.Fatalf("idle stop removed clean worktree: %v", err)
	}
	again := newRigOn(t, r)
	terminal.SweepWorktrees(again.handler)
	if _, err := os.Stat(item.Worktree.Path); err != nil {
		t.Fatalf("restart sweep removed retained worktree: %v", err)
	}
	if len(again.events.ofType(protocol.EventSessionWorktreeRemoved)) != 0 {
		t.Fatal("restart removed retained worktree")
	}
	again.apply(protocol.DesiredState{Rev: 5, WorktreeRemovals: []protocol.WorktreeRemoval{{LaneID: item.LaneID, Generation: 1, Path: item.Worktree.Path, RequestedAt: time.Now().UnixMilli()}}})
	again.waitEvent(protocol.EventSessionWorktreeRemoved, 1)
	if _, err := os.Stat(item.Worktree.Path); !os.IsNotExist(err) {
		t.Fatalf("explicit removal did not remove retained worktree: %v", err)
	}
}

// An idle stop that the guard refuses leaves no retention on the live entry, so a later ordinary stop removes the
// clean, pushed worktree instead of keeping it as retained (Q2 hunt, finding 4).
func TestARefusedIdleStopLeavesNoWorktreeRetention(t *testing.T) {
	r := newRig(t, fastStart())
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/q2-refused")
	started := r.launched(item)
	r.settled(item)

	var checks atomic.Int32
	r.host.idleGuard = func() bool { return checks.Add(1) == 1 } // work arrives after the first check
	idle := stopItem(item, started, protocol.StopGraceful)
	idle.IdleStateAt, idle.KeepWorktree = 1, true
	r.applyStop(idle)
	waitFor(t, "the idle stop to be refused", func() bool {
		return checks.Load() >= 2 && !r.handler.Stopping(item.LaneID, item.Generation)
	})
	if err := syscall.Kill(started.PID, 0); err != nil {
		t.Fatalf("the refused idle stop signaled the worker: %v", err)
	}
	if e, _ := r.handler.LedgerOf(item.LaneID); e.KeepWorktree {
		t.Errorf("a refused idle stop left keep_worktree set on the running launch")
	}

	// The owner stops the worker later, an ordinary stop: the clean, pushed worktree is removed.
	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	r.waitEvent(protocol.EventSessionStopped, 1)
	waitFor(t, "a worktree outcome", func() bool {
		return len(r.events.ofType(protocol.EventSessionWorktreeKept))+len(r.events.ofType(protocol.EventSessionWorktreeRemoved)) > 0
	})
	if kept := r.events.ofType(protocol.EventSessionWorktreeKept); len(kept) > 0 {
		k := decode[protocol.WorktreeKept](t, kept[0])
		t.Fatalf("an ordinary stop kept the worktree: reason=%s", k.Reason)
	}
}

// A refused idle stop takes back only the retention it set itself: one the launch already had stays.
func TestARefusedIdleStopKeepsARetentionItDidNotSet(t *testing.T) {
	r := newRig(t, fastStart())
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/q2-retained")
	started := r.launched(item)
	r.settled(item)
	if !r.handler.EditLedger(item.LaneID, func(e *terminal.LedgerEntry) { e.KeepWorktree = true }) {
		t.Fatal("the lane has no ledger entry")
	}

	var checks atomic.Int32
	r.host.idleGuard = func() bool { return checks.Add(1) == 1 }
	idle := stopItem(item, started, protocol.StopGraceful)
	idle.IdleStateAt, idle.KeepWorktree = 1, true
	r.applyStop(idle)
	waitFor(t, "the idle stop to be refused", func() bool {
		return checks.Load() >= 2 && !r.handler.Stopping(item.LaneID, item.Generation)
	})
	if err := syscall.Kill(started.PID, 0); err != nil {
		t.Fatalf("the refused idle stop signaled the worker: %v", err)
	}
	if e, _ := r.handler.LedgerOf(item.LaneID); !e.KeepWorktree {
		t.Errorf("a refused idle stop cleared a retention it did not set")
	}
}

// failOnceProcs is a process source whose next table read fails once after arm.
type failOnceProcs struct {
	proc.Source
	armed atomic.Bool
	fails atomic.Int32
}

func (s *failOnceProcs) Table(ctx context.Context) (*proc.Table, error) {
	if s.armed.CompareAndSwap(true, false) {
		s.fails.Add(1)
		return nil, errors.New("the process table could not be read")
	}
	return s.Source.Table(ctx)
}

// An idle stop that fails before any signal for another reason than the guard's refusal takes its retention back too:
// the console withdraws the stop once work arrives, so nothing retries it (review of X83, finding 1).
func TestAnIdleStopThatFailsBeforeAnySignalLeavesNoWorktreeRetention(t *testing.T) {
	procs := &failOnceProcs{Source: proc.System()}
	r := newRig(t, fastStart(), func(o *rigOptions) { o.procs = procs })
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/x83-table")
	started := r.launched(item)
	r.settled(item)

	r.host.idleGuard = func() bool { return true }
	procs.armed.Store(true)
	idle := stopItem(item, started, protocol.StopGraceful)
	idle.IdleStateAt, idle.KeepWorktree = 1, true
	r.applyStop(idle)
	waitFor(t, "the idle stop to fail", func() bool {
		return procs.fails.Load() == 1 && !r.handler.Stopping(item.LaneID, item.Generation)
	})
	if err := syscall.Kill(started.PID, 0); err != nil {
		t.Fatalf("the failed idle stop signaled the worker: %v", err)
	}
	if e, _ := r.handler.LedgerOf(item.LaneID); e.KeepWorktree {
		t.Errorf("an idle stop that failed before any signal left keep_worktree set on the running launch")
	}

	// Work arrived and the console withdrew the stop; the owner's ordinary stop removes the clean, pushed worktree.
	r.host.idleGuard = nil
	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	r.waitEvent(protocol.EventSessionStopped, 1)
	waitFor(t, "a worktree outcome", func() bool {
		return len(r.events.ofType(protocol.EventSessionWorktreeKept))+len(r.events.ofType(protocol.EventSessionWorktreeRemoved)) > 0
	})
	if kept := r.events.ofType(protocol.EventSessionWorktreeKept); len(kept) > 0 {
		k := decode[protocol.WorktreeKept](t, kept[0])
		t.Fatalf("an ordinary stop kept the worktree: reason=%s", k.Reason)
	}
}

// The guard that refuses at its last check, inside WithIdleStop, where work really races the signal, takes the
// retention back as well (review of X83, finding 4).
func TestAnIdleStopRefusedAtTheSignalGuardLeavesNoWorktreeRetention(t *testing.T) {
	r := newRig(t, fastStart())
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/x83-third")
	started := r.launched(item)
	r.settled(item)

	var checks atomic.Int32
	r.host.idleGuard = func() bool { return checks.Add(1) <= 2 } // the third check, the signal's own, refuses
	idle := stopItem(item, started, protocol.StopGraceful)
	idle.IdleStateAt, idle.KeepWorktree = 1, true
	r.applyStop(idle)
	waitFor(t, "the idle stop to be refused at the signal", func() bool {
		return checks.Load() >= 3 && !r.handler.Stopping(item.LaneID, item.Generation)
	})
	if err := syscall.Kill(started.PID, 0); err != nil {
		t.Fatalf("the refused idle stop signaled the worker: %v", err)
	}
	if e, _ := r.handler.LedgerOf(item.LaneID); e.KeepWorktree {
		t.Errorf("an idle stop refused at the signal guard left keep_worktree set")
	}
}

// Two stops of one lane at once (a /clear raised the generation): stop B waits on the lane's cleanup lock while
// stop A holds it, A is refused and takes its retention back under the lock, and B records its own before its
// signal, so the idle-stopped worker's worktree is kept (review of X83, finding 2; merged with X80's lock).
func TestAnIdleStopQueuedBehindARefusedOneRetainsItsOwnWorktree(t *testing.T) {
	r := newRig(t, fastStart())
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/x83-concurrent")
	started := r.launched(item)
	r.settled(item)

	var checks atomic.Int32
	var bMarked atomic.Bool
	atA, releaseA := make(chan struct{}), make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(releaseA) }) }
	t.Cleanup(release) // a failed wait never leaves stop A held, so the rig shuts down
	r.host.idleGuard = func() bool {
		switch checks.Add(1) {
		case 2: // stop A's early check, under the lock after its mark: held until stop B waits on the lock, then refused
			close(atA)
			<-releaseA
			return false
		case 4: // stop B's early check, under the lock after its own mark
			e, _ := r.handler.LedgerOf(item.LaneID)
			bMarked.Store(e.KeepWorktree)
			return true
		default:
			return true
		}
	}
	a := stopItem(item, started, protocol.StopGraceful)
	a.IdleStateAt, a.KeepWorktree = 1, true
	r.applyStop(a)
	waitChan(t, atA, "stop A to reach its early check")
	if e, _ := r.handler.LedgerOf(item.LaneID); !e.KeepWorktree {
		t.Fatalf("stop A did not record its retention before its check")
	}
	b := a
	b.Generation = item.Generation + 1
	r.apply(protocol.DesiredState{Rev: 3, Stops: []protocol.StopItem{b}})
	waitFor(t, "stop B to wait on the lane's cleanup lock", func() bool {
		return checks.Load() >= 3 && r.handler.CleanupLockUsers(item.LaneID) == 2
	})
	release()

	r.waitEvent(protocol.EventSessionStopped, 1)
	if !bMarked.Load() {
		t.Errorf("stop B ran its check without a retention on the entry")
	}
	k := decode[protocol.WorktreeKept](t, r.waitEvent(protocol.EventSessionWorktreeKept, 1))
	if k.Reason != protocol.KeptRetained {
		t.Fatalf("reason=%s", k.Reason)
	}
}

func waitChan(t *testing.T, c <-chan struct{}, what string) {
	t.Helper()
	waitFor(t, what, func() bool {
		select {
		case <-c:
			return true
		default:
			return false
		}
	})
}
