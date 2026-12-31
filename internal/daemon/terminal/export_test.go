package terminal

import (
	"context"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Stopping exposes stopping to the tests of package terminal_test: true until every step of a stop, the close of
// its tmux session included, has run.
func (h *Handler) Stopping(laneID string, _ int) bool { return h.stopping(laneID) }

// WantRenames and Rename run a tmux_renames item the way a snapshot does, without the goroutine: what the newest
// snapshot wants, and one rename.
func (h *Handler) WantRenames(items []protocol.TmuxRenameItem) { h.wantRenames(items) }

// Rename applies one tmux_renames item and returns when it is done.
func (h *Handler) Rename(item protocol.TmuxRenameItem) { h.rename(item) }

// CodexNotice exposes codexNotice to the tests of package terminal_test.
func CodexNotice(atc, codexVersion string) []string { return codexNotice(atc, codexVersion) }

// SweepWorktrees runs the startup/daily cleanup synchronously for regression tests.
func SweepWorktrees(h *Handler) { h.sweepWorktrees(h.ctx) }

// InStartWatch exposes inStartWatch: true while a launch is in its start watch.
func (h *Handler) InStartWatch(laneID, launchID string) bool { return h.inStartWatch(laneID, launchID) }

// HoldStop marks a stop of the lane's generation as being carried out, as spawn does while it runs, until the returned
// function is called.
func (h *Handler) HoldStop(laneID string, generation int) func() {
	key := stopKey(laneID, generation)
	h.mu.Lock()
	h.inflight[key] = true
	h.mu.Unlock()
	return func() { h.release(key) }
}

// Git runs a Git command the way the handler does, for the tests that read what environment it gets.
func (h *Handler) Git(ctx context.Context, env []string, limit time.Duration, dir string, args ...string) (string, error) {
	return h.git(ctx, env, limit, dir, args...)
}

// LedgerEntry is an entry of launches.json, for tests that set up a state a launch cannot reach in the time of a test.
type LedgerEntry = entry

// EditLedger changes a lane's ledger entry, and reports whether the lane has one.
func (h *Handler) EditLedger(laneID string, change func(*LedgerEntry)) bool {
	found, _ := h.ledger.update(laneID, change)
	return found
}

// LedgerOf returns a copy of a lane's ledger entry.
func (h *Handler) LedgerOf(laneID string) (LedgerEntry, bool) { return h.ledger.get(laneID) }

// LedgerPendingExit is the exit report an entry holds until it is journaled.
type LedgerPendingExit = pendingExit

// LedgerEarlierCleanup is an earlier launch's pending child cleanup that an entry holds until it succeeds.
type LedgerEarlierCleanup = earlierCleanup

// Reap runs one upkeep pass synchronously.
func (h *Handler) Reap() { h.reap(h.ctx) }

// WorktreeAddedKey is the journal key that records a launch added its worktree.
func WorktreeAddedKey(launchID string) string { return worktreeAddedKey(launchID) }

// HoldDirectory takes the Codex launch lock of a directory, so a Codex launch in it waits after its worktree is
// added, until the returned function is called or the handler stops.
func (h *Handler) HoldDirectory(dir string) func() {
	release, _ := h.lockDirectory(h.ctx, dir)
	return release
}

// OnWatchLocked sets a function a start watch that found the pane dead runs once it holds the lane's cleanup lock,
// before it checks whether the launch is still its to report. Set it before the launch.
func (h *Handler) OnWatchLocked(hook func(laneID string)) { h.watchLocked = hook }

// CleanupLockUsers is how many callers hold or wait for the lane's cleanup lock.
func (h *Handler) CleanupLockUsers(laneID string) int {
	h.laneCleanups.mu.Lock()
	defer h.laneCleanups.mu.Unlock()
	if l := h.laneCleanups.held[laneID]; l != nil {
		return l.users
	}
	return 0
}

// FinishCleanup runs finishCleanup: the retry of a pending child cleanup, with the entry as the caller read it.
func (h *Handler) FinishCleanup(e LedgerEntry) bool { return h.finishCleanup(h.ctx, e) }

// OnWatchReports sets a function a start watch runs once it holds the lane's cleanup lock and has found the launch
// still its to report, right before it reports the CLI dead. Set it before the launch.
func (h *Handler) OnWatchReports(hook func(laneID string)) { h.watchReports = hook }

// StopKey is the journal key a stop of the lane's generation is applied under.
func StopKey(laneID string, generation int) string { return stopKey(laneID, generation) }

// OnRemovalLocking sets a function an owner's worktree removal runs before it takes the removal locks.
func (h *Handler) OnRemovalLocking(hook func(laneID string)) { h.removalLocking = hook }

// OnWorktreeReused sets a function a launch runs once it decided to reuse the worktree it found.
func (h *Handler) OnWorktreeReused(hook func(laneID string)) { h.worktreeReused = hook }

// OnStopClosing sets a function a stop runs before ("close") and after ("closed") it closes the stopped launch's entry.
func (h *Handler) OnStopClosing(hook func(laneID, phase string)) { h.stopClosing = hook }
