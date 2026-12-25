package terminal_test

import (
	"os"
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
