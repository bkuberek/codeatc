package terminal_test

import (
	"os"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/terminal"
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
