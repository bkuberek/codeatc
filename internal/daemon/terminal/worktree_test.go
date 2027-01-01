package terminal_test

import (
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// worktreeRig launches a worktree session, and stops it so that its worktree is up for cleanup with the state
// the test sets up first.
func worktreeRig(t *testing.T, branch string, prepare func(wt string), stops ...func(*protocol.StopItem)) (*rig, repo, protocol.LaunchItem) {
	t.Helper()
	return stoppedWorktree(t, newRig(t), false, branch, prepare, stops...)
}

// settledWorktreeRig is worktreeRig for a test that counts the events of the launches and stops, or that relies on
// what a stop records: its rig watches a start briefly, and the stop waits until that is over, so the stop is the only
// thing that ends the launch and no report of a process that died at start can come between.
func settledWorktreeRig(t *testing.T, opts []func(*rigOptions), branch string, prepare func(wt string), stops ...func(*protocol.StopItem)) (*rig, repo, protocol.LaunchItem) {
	t.Helper()
	return stoppedWorktree(t, newRig(t, append([]func(*rigOptions){fastStart()}, opts...)...), true, branch, prepare, stops...)
}

func stoppedWorktree(t *testing.T, r *rig, settle bool, branch string, prepare func(wt string), stops ...func(*protocol.StopItem)) (*rig, repo, protocol.LaunchItem) {
	t.Helper()
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, branch)
	started := r.launched(item)
	if settle {
		r.settled(item)
	}
	if prepare != nil {
		prepare(item.Worktree.Path)
	}
	stop := stopItem(item, started, protocol.StopGraceful)
	for _, change := range stops {
		change(&stop)
	}
	r.applyStop(stop)
	r.waitEvent(protocol.EventSessionStopped, 1)
	return r, rp, item
}

// settled waits until the start watch of a launch is over.
func (r *rig) settled(item protocol.LaunchItem) {
	r.t.Helper()
	waitFor(r.t, "the start watch to end", func() bool { return !r.handler.InStartWatch(item.LaneID, item.LaunchID) })
}

func TestAWorktreeWithUncommittedChangesIsKept(t *testing.T) {
	r, _, item := worktreeRig(t, "lab/dirty", func(wt string) {
		if err := os.WriteFile(filepath.Join(wt, "notes.md"), []byte("unsaved\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	kept := decode[protocol.WorktreeKept](t, r.waitEvent(protocol.EventSessionWorktreeKept, 1))
	if kept.Reason != protocol.KeptUncommitted || kept.Path != item.Worktree.Path {
		t.Errorf("worktree_kept = %+v", kept)
	}
	if _, err := os.Stat(item.Worktree.Path); err != nil {
		t.Errorf("a kept worktree is gone: %v", err)
	}
	if got := len(r.events.ofType(protocol.EventSessionWorktreeRemoved)); got != 0 {
		t.Errorf("%d worktree_removed events for a kept worktree", got)
	}
}

func TestAWorktreeWithCommitsOnNoRemoteIsKept(t *testing.T) {
	r, _, _ := worktreeRig(t, "lab/unpushed", func(wt string) {
		if err := os.WriteFile(filepath.Join(wt, "work.md"), []byte("work\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, wt, "add", ".")
		git(t, wt, "commit", "-m", "work")
	})
	kept := decode[protocol.WorktreeKept](t, r.waitEvent(protocol.EventSessionWorktreeKept, 1))
	if kept.Reason != protocol.KeptUnpushed {
		t.Errorf("worktree_kept = %+v", kept)
	}
}

func TestAWorktreeAProcessWorksInIsKept(t *testing.T) {
	var busy *exec.Cmd
	r, _, item := worktreeRig(t, "lab/busy", func(wt string) {
		// A process of the owner's, started in the worktree, as a shell the owner opened there would be.
		busy = exec.Command("sleep", "600")
		busy.Dir = wt
		if err := busy.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = busy.Process.Kill(); _ = busy.Wait() })
	})
	kept := decode[protocol.WorktreeKept](t, r.waitEvent(protocol.EventSessionWorktreeKept, 1))
	if kept.Reason != protocol.KeptInUse {
		t.Errorf("worktree_kept = %+v", kept)
	}
	// The detail names the process, so the owner sees what holds the worktree.
	if want := fmt.Sprintf("sleep (pid %d)", busy.Process.Pid); !strings.Contains(kept.Detail, want) {
		t.Errorf("worktree_kept detail %q does not name %q", kept.Detail, want)
	}

	// The owner confirms and asks for a forced removal: the checks are skipped, and the branch stays.
	r.apply(protocol.DesiredState{Rev: 5, WorktreeRemovals: []protocol.WorktreeRemoval{{
		LaneID: item.LaneID, Generation: 1, Path: item.Worktree.Path, Force: true, RequestedAt: time.Now().UnixMilli(),
	}}})
	removed := decode[protocol.WorktreeRemoved](t, r.waitEvent(protocol.EventSessionWorktreeRemoved, 1))
	if removed.BranchDeleted {
		t.Errorf("a forced removal deleted the branch: %+v", removed)
	}
	if _, err := os.Stat(item.Worktree.Path); !os.IsNotExist(err) {
		t.Errorf("the worktree is still there: %v", err)
	}
	if out := git(t, filepath.Join(item.Project.CheckoutPath), "branch", "--list", "lab/busy"); out == "" {
		t.Error("a forced removal deleted the branch")
	}
}

func TestAnOwnerRequestToRemoveAKeptWorktreeRunsTheChecksAgain(t *testing.T) {
	r, _, item := worktreeRig(t, "lab/fixed", func(wt string) {
		if err := os.WriteFile(filepath.Join(wt, "notes.md"), []byte("unsaved\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	r.waitEvent(protocol.EventSessionWorktreeKept, 1)
	// The owner cleans the worktree up, and asks again without force.
	if err := os.Remove(filepath.Join(item.Worktree.Path, "notes.md")); err != nil {
		t.Fatal(err)
	}
	request := protocol.WorktreeRemoval{LaneID: item.LaneID, Generation: 1, Path: item.Worktree.Path, RequestedAt: time.Now().UnixMilli()}
	r.apply(protocol.DesiredState{Rev: 5, WorktreeRemovals: []protocol.WorktreeRemoval{request}})
	removed := decode[protocol.WorktreeRemoved](t, r.waitEvent(protocol.EventSessionWorktreeRemoved, 1))
	if !removed.BranchDeleted || removed.Path != item.Worktree.Path {
		t.Errorf("worktree_removed = %+v", removed)
	}

	// The same request again changes nothing; a new one for a worktree that is gone is answered as removed.
	r.apply(protocol.DesiredState{Rev: 6, WorktreeRemovals: []protocol.WorktreeRemoval{request}})
	time.Sleep(200 * time.Millisecond)
	if got := len(r.events.ofType(protocol.EventSessionWorktreeRemoved)); got != 1 {
		t.Errorf("%d worktree_removed events for one request", got)
	}
}

func TestTheDailySweepRemovesAWorktreeThatWasKeptEarlier(t *testing.T) {
	var wt string
	r, _, item := worktreeRig(t, "lab/later", func(path string) {
		wt = path
		if err := os.WriteFile(filepath.Join(wt, "notes.md"), []byte("unsaved\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	r.waitEvent(protocol.EventSessionWorktreeKept, 1)
	if err := os.Remove(filepath.Join(wt, "notes.md")); err != nil {
		t.Fatal(err)
	}
	// atcd starts again (the sweep runs at every start): a new handler on the same state directory.
	again := newRigOn(t, r)
	again.waitEvent(protocol.EventSessionWorktreeRemoved, 1)
	if _, err := os.Stat(item.Worktree.Path); !os.IsNotExist(err) {
		t.Errorf("the worktree is still there: %v", err)
	}
}

func TestAWorktreeLockedForAnotherReasonIsKept(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/locked")
	started := r.launched(item)
	git(t, rp.checkout, "worktree", "lock", "--reason", "kept by a person", item.Worktree.Path)
	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	r.waitEvent(protocol.EventSessionStopped, 1)
	kept := decode[protocol.WorktreeKept](t, r.waitEvent(protocol.EventSessionWorktreeKept, 1))
	if kept.Reason != protocol.KeptRemoveFailed {
		t.Fatalf("locked worktree outcome = %+v", kept)
	}
	if _, err := os.Stat(item.Worktree.Path); err != nil {
		t.Fatalf("a worktree locked for another reason was removed: %v", err)
	}
	if got := worktreeLock(t, item.Worktree.Path); got != "kept by a person" {
		t.Errorf("the lock reason is now %q", got)
	}
}

func TestInitializingWorktreeLockIsRecovered(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/initializing")
	started := r.launched(item)
	dir := strings.TrimSpace(git(t, item.Worktree.Path, "rev-parse", "--absolute-git-dir"))
	if err := os.WriteFile(filepath.Join(dir, "locked"), []byte("initializing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	r.waitEvent(protocol.EventSessionWorktreeRemoved, 1)
	if _, err := os.Stat(item.Worktree.Path); !os.IsNotExist(err) {
		t.Fatalf("worktree remains: %v", err)
	}
}

// On macOS the home and the temporary directories are reached through links (/tmp and /var lead to /private): the
// worktree root, the recorded worktree path and the paths Git and lsof report differ by them. A clean, pushed worktree
// left locked as initializing is still removed.
func TestAWorktreeUnderALinkedHomeIsRemoved(t *testing.T) {
	r := newRig(t, func(o *rigOptions) { o.linkHome = true })
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/linked")
	started := r.launched(item)
	git(t, item.Project.CheckoutPath, "worktree", "lock", "--reason", "initializing", item.Worktree.Path)
	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	r.waitEvent(protocol.EventSessionWorktreeRemoved, 1)
	if got := len(r.events.ofType(protocol.EventSessionWorktreeKept)); got != 0 {
		t.Errorf("%d worktree_kept events", got)
	}
	if _, err := os.Stat(item.Worktree.Path); !os.IsNotExist(err) {
		t.Fatalf("worktree remains: %v", err)
	}
}

// worktreeLock is the reason Git holds the worktree locked for, or "" when it is not locked.
func worktreeLock(t *testing.T, wt string) string {
	t.Helper()
	dir := git(t, wt, "rev-parse", "--absolute-git-dir")
	reason, err := os.ReadFile(filepath.Join(dir, "locked"))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(reason))
}

// addInterrupted leaves the worktree of a launch item as a git worktree add that did not finish leaves it: on its
// branch, locked as initializing. noCheckout leaves it with no files checked out.
func addInterrupted(t *testing.T, rp repo, item protocol.LaunchItem, noCheckout bool) {
	t.Helper()
	args := []string{"worktree", "add", "-b", item.Worktree.Branch, item.Worktree.Path, "origin/main"}
	if noCheckout {
		args = append(args[:2], append([]string{"--no-checkout"}, args[2:]...)...)
	}
	git(t, rp.checkout, args...)
	git(t, rp.checkout, "worktree", "lock", "--reason", "initializing", item.Worktree.Path)
}

// writeNotes leaves uncommitted work in a worktree.
func writeNotes(t *testing.T, wt string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(wt, "notes.md"), []byte("unsaved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// relaunch is the next generation of a launch: the same lane and worktree, a new launch.
func relaunch(item protocol.LaunchItem) protocol.LaunchItem {
	item.LaunchID, item.Generation = protocol.NewULID(), item.Generation+1
	return item
}

// slowReap keeps the upkeep from looking at the panes again while a test changes what the ledger records.
func slowReap() func(*rigOptions) {
	return func(o *rigOptions) { o.timing.ReapEvery = time.Hour }
}

// holdBack makes git worktree remove fail, as a removal that something else prevents does, and passes every other Git
// command to the real one. It returns the function that puts the real Git back.
func (r *rig) holdBack(t *testing.T) (restore func()) {
	t.Helper()
	link := filepath.Join(r.bin, "git")
	target, err := os.Readlink(link)
	if err != nil {
		t.Fatal(err)
	}
	// The link goes first: writing through it would overwrite the real Git.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nif [ \"$1\" = worktree ] && [ \"$2\" = remove ]; then\n\techo 'fatal: remove refused' >&2\n\texit 1\nfi\nexec '" +
		strings.ReplaceAll(target, "'", `'\''`) + "' \"$@\"\n"
	f, err := os.OpenFile(link, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(script); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		mustLink(t, target, link)
	}
}

func TestAnInterruptedWorktreeThatPassesTheChecksIsRemovedAndTheLaunchGoesOn(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/restarted")
	addInterrupted(t, rp, item, false)

	r.applyLaunch(item)
	removedEvent := r.waitEvent(protocol.EventSessionWorktreeRemoved, 1)
	if removed := decode[protocol.WorktreeRemoved](t, removedEvent); removed.Path != item.Worktree.Path {
		t.Errorf("worktree_removed = %+v", removed)
	}
	startedEvent := r.waitEvent(protocol.EventSessionLaunchStarted, 1)
	started := decode[protocol.LaunchStarted](t, startedEvent)
	if removedEvent.Seq > startedEvent.Seq {
		t.Error("the launch started before the interrupted worktree was removed")
	}
	if started.WorktreePath != item.Worktree.Path || started.Branch != "lab/restarted" {
		t.Errorf("launch_started = %+v", started)
	}
	if got := git(t, item.Worktree.Path, "rev-parse", "--abbrev-ref", "HEAD"); got != "lab/restarted" {
		t.Errorf("the new worktree is on %q", got)
	}
	if got := worktreeLock(t, item.Worktree.Path); got != "" {
		t.Errorf("the new worktree is locked for %q", got)
	}
	if got := len(r.events.ofType(protocol.EventSessionWorktreeKept)); got != 0 {
		t.Errorf("%d worktree_kept events", got)
	}
}

func TestAnInterruptedWorktreeThatCleanupKeepsFailsEveryLaunchAndStaysLocked(t *testing.T) {
	cases := []struct {
		name   string
		reason string
		leave  func(t *testing.T, rp repo, item protocol.LaunchItem)
	}{
		{name: "uncommitted work", reason: protocol.KeptUncommitted, leave: func(t *testing.T, rp repo, item protocol.LaunchItem) {
			addInterrupted(t, rp, item, false)
			writeNotes(t, item.Worktree.Path)
		}},
		{name: "an incomplete checkout", reason: protocol.KeptUncommitted, leave: func(t *testing.T, rp repo, item protocol.LaunchItem) {
			addInterrupted(t, rp, item, true)
		}},
		{name: "a commit on no remote", reason: protocol.KeptUnpushed, leave: func(t *testing.T, rp repo, item protocol.LaunchItem) {
			addInterrupted(t, rp, item, false)
			writeNotes(t, item.Worktree.Path)
			git(t, item.Worktree.Path, "add", ".")
			git(t, item.Worktree.Path, "commit", "-m", "work")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			rp := r.newRepo("demo")
			item := r.launchItem(rp)
			r.worktreeOf(&item, "lab/interrupted")
			tc.leave(t, rp, item)

			for n, launch := range []protocol.LaunchItem{item, relaunch(item)} {
				r.applyLaunch(launch)
				failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, n+1))
				if failed.Code != protocol.LaunchWorktreeFailed || failed.LaunchID != launch.LaunchID {
					t.Fatalf("launch_failed = %+v", failed)
				}
				for _, want := range []string{item.Worktree.Path, tc.reason, "git worktree unlock " + item.Worktree.Path, "commit and push"} {
					if !strings.Contains(failed.Detail, want) {
						t.Errorf("the detail %q does not hold %q", failed.Detail, want)
					}
				}
				if got := worktreeLock(t, item.Worktree.Path); got != "initializing" {
					t.Errorf("after launch %d the worktree is locked for %q", n+1, got)
				}
			}
			kept := decode[protocol.WorktreeKept](t, r.waitEvent(protocol.EventSessionWorktreeKept, 1))
			if kept.Reason != tc.reason || kept.Path != item.Worktree.Path {
				t.Errorf("worktree_kept = %+v", kept)
			}
			if got := len(r.events.ofType(protocol.EventSessionLaunchStarted)); got != 0 {
				t.Errorf("%d launches started in an interrupted worktree", got)
			}
			if got := len(r.events.ofType(protocol.EventSessionWorktreeRemoved)); got != 0 {
				t.Errorf("%d worktree_removed events for a worktree with work in it", got)
			}
			if _, err := os.Stat(item.Worktree.Path); err != nil {
				t.Errorf("the worktree is gone: %v", err)
			}
		})
	}
}

func TestAnInterruptedWorktreeKeepsWhatTheLedgerRecordsOfTheLane(t *testing.T) {
	// An idle stop retained the worktree; Git's lock then says its add did not finish. The relaunch updates the lane's
	// entry, so the retention stays and the clean, pushed worktree is not removed.
	r, _, item := settledWorktreeRig(t, nil, "lab/retained", nil, func(stop *protocol.StopItem) { stop.KeepWorktree = true })
	if kept := decode[protocol.WorktreeKept](t, r.waitEvent(protocol.EventSessionWorktreeKept, 1)); kept.Reason != protocol.KeptRetained {
		t.Fatalf("worktree_kept = %+v", kept)
	}
	git(t, item.Project.CheckoutPath, "worktree", "lock", "--reason", "initializing", item.Worktree.Path)

	next := relaunch(item)
	r.applyLaunch(next)
	failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
	if failed.Code != protocol.LaunchWorktreeFailed || !strings.Contains(failed.Detail, protocol.KeptRetained) {
		t.Errorf("launch_failed = %+v", failed)
	}
	if _, err := os.Stat(item.Worktree.Path); err != nil {
		t.Errorf("the retained worktree is gone: %v", err)
	}
	if e, ok := r.handler.LedgerOf(item.LaneID); !ok || !e.KeepWorktree || e.Worktree != "kept" {
		t.Errorf("the ledger entry is now %+v", e)
	}
}

func TestAnInterruptedWorktreeOfALaneThatHasNotEndedIsLeftAlone(t *testing.T) {
	cases := map[string]func(e *terminal.LedgerEntry){
		"a live launch":                 func(e *terminal.LedgerEntry) { e.State = "live" },
		"a child cleanup still pending": func(e *terminal.LedgerEntry) { e.CleanupPending = true },
		"an earlier launch's child cleanup still pending": func(e *terminal.LedgerEntry) {
			e.EarlierCleanups = []terminal.LedgerEarlierCleanup{{
				// Started in the far future, so no process of the machine is taken for its child.
				LaunchID: "launch-earlier", Generation: 1, ProcessStartedAt: 1 << 62,
			}}
		},
		"an exit report not yet journaled": func(e *terminal.LedgerEntry) { e.PendingExit = &terminal.LedgerPendingExit{ID: protocol.NewULID()} },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			// Retained and clean: the checks would pass, so only the lane's state keeps the worktree.
			r, _, item := settledWorktreeRig(t, []func(*rigOptions){slowReap()}, "lab/ending", nil, func(stop *protocol.StopItem) { stop.KeepWorktree = true })
			r.waitEvent(protocol.EventSessionWorktreeKept, 1)
			git(t, item.Project.CheckoutPath, "worktree", "lock", "--reason", "initializing", item.Worktree.Path)
			if !r.handler.EditLedger(item.LaneID, func(e *terminal.LedgerEntry) { e.KeepWorktree = false; change(e) }) {
				t.Fatal("the lane has no ledger entry")
			}

			r.applyLaunch(relaunch(item))
			failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
			if failed.Code != protocol.LaunchWorktreeFailed || !strings.Contains(failed.Detail, "has not finished ending") {
				t.Errorf("launch_failed = %+v", failed)
			}
			if got := worktreeLock(t, item.Worktree.Path); got != "initializing" {
				t.Errorf("the worktree is locked for %q", got)
			}
			if got := len(r.events.ofType(protocol.EventSessionWorktreeRemoved)); got != 0 {
				t.Errorf("%d worktree_removed events", got)
			}
		})
	}
}

func TestTheInitializingLockIsLiftedOnlyForAnEndedLaneWithAWorktreeOnRecord(t *testing.T) {
	// A live lane's removal is refused before any check (in_use, terminal.md "Worktrees"), so the unlock's own guard on
	// a live entry is not reached by an owner's removal any more; one with no worktree on record, or a record of another
	// path, reaches Git, which refuses the locked worktree.
	cases := map[string]struct {
		change func(e *terminal.LedgerEntry)
		reason string
	}{
		"a live lane":                       {func(e *terminal.LedgerEntry) { e.State = "live" }, protocol.KeptInUse},
		"a lane with no worktree on record": {func(e *terminal.LedgerEntry) { e.Worktree = "" }, protocol.KeptRemoveFailed},
		// The guard on the unlock itself, with the lane ended: the record names another path than the one removed.
		"a record of another path": {func(e *terminal.LedgerEntry) { e.WorktreePath += "-elsewhere" }, protocol.KeptRemoveFailed},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r, _, item := settledWorktreeRig(t, []func(*rigOptions){slowReap()}, "lab/gate", nil, func(stop *protocol.StopItem) { stop.KeepWorktree = true })
			r.waitEvent(protocol.EventSessionWorktreeKept, 1)
			git(t, item.Project.CheckoutPath, "worktree", "lock", "--reason", "initializing", item.Worktree.Path)
			var before terminal.LedgerEntry
			r.handler.EditLedger(item.LaneID, func(e *terminal.LedgerEntry) { before = *e; tc.change(e) })

			// The checks pass; only the lane's record keeps the lock in place.
			request := protocol.WorktreeRemoval{LaneID: item.LaneID, Generation: 1, Path: item.Worktree.Path, RequestedAt: time.Now().UnixMilli()}
			r.apply(protocol.DesiredState{Rev: 5, WorktreeRemovals: []protocol.WorktreeRemoval{request}})
			kept := decode[protocol.WorktreeKept](t, r.waitEvent(protocol.EventSessionWorktreeKept, 2))
			if kept.Reason != tc.reason || (tc.reason == protocol.KeptRemoveFailed && !strings.Contains(kept.Detail, "locked")) {
				t.Errorf("worktree_kept = %+v", kept)
			}
			if got := worktreeLock(t, item.Worktree.Path); got != "initializing" {
				t.Errorf("the worktree is locked for %q", got)
			}

			// With the lane's record back, the same lock is lifted and the worktree goes.
			r.handler.EditLedger(item.LaneID, func(e *terminal.LedgerEntry) { *e = before })
			request.RequestedAt++
			r.apply(protocol.DesiredState{Rev: 6, WorktreeRemovals: []protocol.WorktreeRemoval{request}})
			r.waitEvent(protocol.EventSessionWorktreeRemoved, 1)
			if _, err := os.Stat(item.Worktree.Path); !os.IsNotExist(err) {
				t.Errorf("the worktree remains: %v", err)
			}
		})
	}
}

func TestTheInitializingLockOfAWorktreeOutsideTheRootIsNotLifted(t *testing.T) {
	cases := map[string]func(r *rig, item *protocol.LaunchItem){
		"a path beside the root": func(r *rig, item *protocol.LaunchItem) {
			item.Worktree.Path = filepath.Join(r.home, "elsewhere", item.LaneID)
		},
		"a link below the root to a directory outside it": func(r *rig, item *protocol.LaunchItem) {
			outside := filepath.Join(r.home, "outside")
			link := filepath.Join(filepath.Dir(item.Worktree.Path), "link")
			if err := os.MkdirAll(outside, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, link); err != nil {
				t.Fatal(err)
			}
			item.Worktree.Path = filepath.Join(link, item.LaneID)
		},
	}
	for name, place := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, fastStart())
			rp := r.newRepo("demo")
			item := r.launchItem(rp)
			r.worktreeOf(&item, "lab/outside")
			place(r, &item)
			started := r.launched(item)
			r.settled(item)
			git(t, item.Project.CheckoutPath, "worktree", "lock", "--reason", "initializing", item.Worktree.Path)
			r.applyStop(stopItem(item, started, protocol.StopGraceful))
			kept := decode[protocol.WorktreeKept](t, r.waitEvent(protocol.EventSessionWorktreeKept, 1))
			if kept.Reason != protocol.KeptRemoveFailed {
				t.Errorf("worktree_kept = %+v", kept)
			}
			if got := worktreeLock(t, item.Worktree.Path); got != "initializing" {
				t.Errorf("the worktree is locked for %q", got)
			}
		})
	}
}

func TestAFailedRemoveAfterTheUnlockLocksTheWorktreeAgain(t *testing.T) {
	r := newRig(t, fastStart())
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/relock")
	started := r.launched(item)
	r.settled(item)
	git(t, rp.checkout, "worktree", "lock", "--reason", "initializing", item.Worktree.Path)
	restore := r.holdBack(t)

	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	kept := decode[protocol.WorktreeKept](t, r.waitEvent(protocol.EventSessionWorktreeKept, 1))
	if kept.Reason != protocol.KeptRemoveFailed || !strings.Contains(kept.Detail, "remove refused") {
		t.Errorf("worktree_kept = %+v", kept)
	}
	if got := worktreeLock(t, item.Worktree.Path); got != "initializing" {
		t.Errorf("the worktree is locked for %q after the failed removal", got)
	}

	// Locked as before, it is removed once the removal can work.
	restore()
	r.apply(protocol.DesiredState{Rev: 5, WorktreeRemovals: []protocol.WorktreeRemoval{{
		LaneID: item.LaneID, Generation: 1, Path: item.Worktree.Path, RequestedAt: time.Now().UnixMilli(),
	}}})
	r.waitEvent(protocol.EventSessionWorktreeRemoved, 1)
	if _, err := os.Stat(item.Worktree.Path); !os.IsNotExist(err) {
		t.Errorf("the worktree remains: %v", err)
	}
}

func TestAKeptWorktreeReportsALockReasonWithoutACredential(t *testing.T) {
	token := "ghp_" + strings.Repeat("a", 36)
	r := newRig(t, fastStart())
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/secret")
	started := r.launched(item)
	r.settled(item)
	git(t, rp.checkout, "worktree", "lock", "--reason", "held by "+token, item.Worktree.Path)

	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	kept := decode[protocol.WorktreeKept](t, r.waitEvent(protocol.EventSessionWorktreeKept, 1))
	if kept.Reason != protocol.KeptRemoveFailed || !strings.Contains(kept.Detail, "[redacted:github_token]") {
		t.Errorf("worktree_kept = %+v", kept)
	}
	if strings.Contains(kept.Detail, token) {
		t.Error("the event carries the credential")
	}
	if logs := r.logs.String(); strings.Contains(logs, token) || !strings.Contains(logs, "[redacted:github_token]") {
		t.Errorf("the log does not hide the credential or lacks the detail:\n%s", logs)
	}
}

func TestARelaunchStartsAfterTheOwnerRemovedTheKeptWorktree(t *testing.T) {
	r, rp, item := settledWorktreeRig(t, nil, "lab/relaunch", func(wt string) { writeNotes(t, wt) })
	r.waitEvent(protocol.EventSessionWorktreeKept, 1)
	// The owner reviewed the worktree and removed it, as the kept report says; the ledger still lists it.
	git(t, rp.checkout, "worktree", "remove", "--force", item.Worktree.Path)

	r.applyLaunch(relaunch(item))
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 2))
	if started.WorktreePath != item.Worktree.Path || started.Branch != "lab/relaunch" {
		t.Errorf("launch_started = %+v", started)
	}
	if got := len(r.events.ofType(protocol.EventSessionLaunchFailed)); got != 0 {
		t.Errorf("%d launches failed", got)
	}
}

func TestALaunchOnTheBranchOfAWorktreeTheOwnerRemovedStarts(t *testing.T) {
	r, rp, item := settledWorktreeRig(t, nil, "lab/shared", func(wt string) { writeNotes(t, wt) })
	r.waitEvent(protocol.EventSessionWorktreeKept, 1)
	git(t, rp.checkout, "worktree", "remove", "--force", item.Worktree.Path)

	other := r.launchItem(rp)
	r.worktreeOf(&other, "lab/shared")
	r.applyLaunch(other)
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 2))
	if started.WorktreePath != other.Worktree.Path {
		t.Errorf("launch_started = %+v", started)
	}
}

func TestABranchHeldByAnEndedLaneNamesItsLaneAndWorktree(t *testing.T) {
	r, rp, item := settledWorktreeRig(t, nil, "lab/shared", func(wt string) { writeNotes(t, wt) })
	r.waitEvent(protocol.EventSessionWorktreeKept, 1)

	other := r.launchItem(rp)
	r.worktreeOf(&other, "lab/shared")
	r.applyLaunch(other)
	failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
	if failed.Code != protocol.LaunchWorktreeFailed || failed.LaunchID != other.LaunchID {
		t.Fatalf("launch_failed = %+v", failed)
	}
	for _, want := range []string{item.LaneID, item.Worktree.Path, "git worktree remove", "unlock it first", "git worktree prune"} {
		if !strings.Contains(failed.Detail, want) {
			t.Errorf("the detail %q does not hold %q", failed.Detail, want)
		}
	}

	// The steps free the branch.
	git(t, rp.checkout, "worktree", "remove", "--force", item.Worktree.Path)
	again := relaunch(other)
	r.applyLaunch(again)
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 2))
	if started.WorktreePath != other.Worktree.Path {
		t.Errorf("launch_started = %+v", started)
	}
}

func TestABranchHeldByAWorktreeAtcdDoesNotKnowKeepsGitsError(t *testing.T) {
	cases := map[string]func(t *testing.T, r *rig, rp repo){
		"a worktree made by hand": func(t *testing.T, _ *rig, rp repo) {
			git(t, rp.checkout, "worktree", "add", "-b", "lab/shared", filepath.Join(filepath.Dir(rp.checkout), "by-hand"), "origin/main")
		},
		"a live lane": func(_ *testing.T, r *rig, rp repo) {
			live := r.launchItem(rp)
			r.worktreeOf(&live, "lab/shared")
			r.launched(live)
		},
	}
	for name, hold := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			rp := r.newRepo("demo")
			hold(t, r, rp)
			other := r.launchItem(rp)
			r.worktreeOf(&other, "lab/shared")
			r.applyLaunch(other)
			failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
			if failed.Code != protocol.LaunchWorktreeFailed || !strings.Contains(failed.Detail, "already") || strings.Contains(failed.Detail, "ended lane") {
				t.Errorf("launch_failed = %+v", failed)
			}
		})
	}
}

func TestGitCommandsRunWithEnglishMessages(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	owner := []string{"HOME=" + r.home, "LANG=de_DE.UTF-8", "LC_ALL=de_DE.UTF-8", "LC_MESSAGES=de_DE.UTF-8", "LANGUAGE=de:fr"}
	out, err := r.handler.Git(context.Background(), owner, 10*time.Second, rp.checkout,
		"-c", `alias.envdump=!printf '%s|%s|%s' "$LC_ALL" "${LANGUAGE-unset}" "$GIT_TERMINAL_PROMPT"`, "envdump")
	if err != nil {
		t.Fatal(err)
	}
	if want := "C|unset|0"; out != want {
		t.Errorf("Git ran with LC_ALL, LANGUAGE and GIT_TERMINAL_PROMPT as %q, want %q", out, want)
	}
}

// blockBrief puts a file where the launch's brief directory goes, so the launch fails at spawn after its directory is
// ready.
func blockBrief(t *testing.T, r *rig, item protocol.LaunchItem) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(r.state, "launch"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.state, "launch", item.LaunchID), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Q2-C: a launch that fails after it added its worktree (here: the brief cannot be written) removes the worktree again,
// so no orphan holds the branch and the next launch on the branch starts.
func TestASpawnFailureAfterTheWorktreeLeavesNoOrphan(t *testing.T) {
	r := newRig(t, fastStart())
	rp := r.newRepo("demo")
	item := r.launchItem(rp, func(l *protocol.LaunchItem) { l.Prompt = "do the task" })
	r.worktreeOf(&item, "lab/q2-orphan")
	blockBrief(t, r, item)
	r.applyLaunch(item)
	failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
	if failed.Code != protocol.LaunchSpawnFailed {
		t.Fatalf("launch_failed code %s: %s", failed.Code, failed.Detail)
	}
	terminal.SweepWorktrees(r.handler)
	if _, err := os.Stat(item.Worktree.Path); err == nil {
		t.Errorf("a launch that failed with %s left its worktree %s behind, and the sweep keeps it", failed.Code, item.Worktree.Path)
	}
	if hasBranch(t, rp.checkout, "lab/q2-orphan") {
		t.Errorf("a launch that failed with %s kept the branch lab/q2-orphan it made", failed.Code)
	}

	// The coordinator launches the issue again on a new lane, same branch.
	again := r.launchItem(rp)
	r.worktreeOf(&again, "lab/q2-orphan")
	r.applyLaunch(again)
	waitFor(t, "the second launch's outcome", func() bool {
		return len(r.events.ofType(protocol.EventSessionLaunchFailed))+len(r.events.ofType(protocol.EventSessionLaunchStarted)) > 1
	})
	if f := r.events.ofType(protocol.EventSessionLaunchFailed); len(f) > 1 {
		second := decode[protocol.LaunchFailed](t, f[1])
		t.Errorf("the next launch on the branch fails: %s: %s", second.Code, second.Detail)
	}
}

// A relaunch that reuses its lane's kept worktree and fails at spawn leaves that worktree, and the work in it, alone:
// only a worktree the failed launch added is removed.
func TestASpawnFailureLeavesAReusedWorktreeAlone(t *testing.T) {
	r := newRig(t, fastStart())
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/reused")
	started := r.launched(item)
	r.settled(item)
	notes := filepath.Join(item.Worktree.Path, "notes.md")
	if err := os.WriteFile(notes, []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	r.waitEvent(protocol.EventSessionWorktreeKept, 1)

	relaunch := r.launchItem(rp, func(l *protocol.LaunchItem) {
		l.LaneID, l.Generation, l.Handle, l.TmuxSession = item.LaneID, 2, item.Handle, item.TmuxSession
		l.Prompt = "go on"
	})
	relaunch.Mode, relaunch.Worktree = item.Mode, item.Worktree
	blockBrief(t, r, relaunch)
	r.applyLaunch(relaunch)
	failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
	if failed.Code != protocol.LaunchSpawnFailed {
		t.Fatalf("launch_failed code %s: %s", failed.Code, failed.Detail)
	}
	if _, err := os.Stat(notes); err != nil {
		t.Fatalf("the failed relaunch removed the lane's kept worktree: %v", err)
	}
}

// hasBranch says whether a checkout has a local branch.
func hasBranch(t *testing.T, checkout, branch string) bool {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	cmd.Dir = checkout
	return cmd.Run() == nil
}

// A launch on a branch that was already there, with a commit of its own, fails at spawn: its worktree goes, and the
// branch and its commit stay, because the launch did not make the branch.
func TestASpawnFailureKeepsABranchThatWasThere(t *testing.T) {
	r := newRig(t, fastStart())
	rp := r.newRepo("demo")
	git(t, rp.checkout, "checkout", "-b", "lab/had-work")
	if err := os.WriteFile(filepath.Join(rp.checkout, "work.md"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, rp.checkout, "add", "work.md")
	git(t, rp.checkout, "commit", "-m", "local work")
	tip := git(t, rp.checkout, "rev-parse", "HEAD")
	git(t, rp.checkout, "checkout", "main")

	item := r.launchItem(rp, func(l *protocol.LaunchItem) { l.Prompt = "do the task" })
	r.worktreeOf(&item, "lab/had-work")
	blockBrief(t, r, item)
	r.applyLaunch(item)
	failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
	if failed.Code != protocol.LaunchSpawnFailed {
		t.Fatalf("launch_failed code %s: %s", failed.Code, failed.Detail)
	}
	if _, err := os.Stat(item.Worktree.Path); err == nil {
		t.Errorf("the failed launch left its worktree %s behind", item.Worktree.Path)
	}
	if !hasBranch(t, rp.checkout, "lab/had-work") {
		t.Fatal("the failed launch deleted the branch lab/had-work, which it did not make")
	}
	if got := git(t, rp.checkout, "rev-parse", "refs/heads/lab/had-work"); got != tip {
		t.Errorf("lab/had-work points at %s, want its commit %s", got, tip)
	}
}

// A launch that made its branch from the local default branch (the fetch failed) cannot delete it with -d when the
// checkout's HEAD lacks that branch's tip: the branch stays, and the failure's detail names it, so the stale base a
// later launch on the branch would start from is visible.
func TestASpawnFailureNamesTheBranchGitKept(t *testing.T) {
	r := newRig(t, fastStart())
	rp := r.newRepo("demo")
	// The local main is ahead of the HEAD the checkout is on, and origin cannot be fetched.
	git(t, rp.checkout, "checkout", "-b", "elsewhere")
	git(t, rp.checkout, "checkout", "main")
	if err := os.WriteFile(filepath.Join(rp.checkout, "local.md"), []byte("local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, rp.checkout, "add", "local.md")
	git(t, rp.checkout, "commit", "-m", "local only")
	git(t, rp.checkout, "checkout", "elsewhere")
	git(t, rp.checkout, "remote", "set-url", "origin", filepath.Join(filepath.Dir(rp.origin), "gone.git"))

	item := r.launchItem(rp, func(l *protocol.LaunchItem) { l.Prompt = "do the task" })
	r.worktreeOf(&item, "lab/stale")
	blockBrief(t, r, item)
	r.applyLaunch(item)
	failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
	if failed.Code != protocol.LaunchSpawnFailed {
		t.Fatalf("launch_failed code %s: %s", failed.Code, failed.Detail)
	}
	if _, err := os.Stat(item.Worktree.Path); err == nil {
		t.Errorf("the failed launch left its worktree %s behind", item.Worktree.Path)
	}
	if !hasBranch(t, rp.checkout, "lab/stale") {
		t.Fatal("git branch -d deleted lab/stale; the test needs Git to refuse it")
	}
	if !strings.Contains(failed.Detail, "the branch lab/stale it made was kept") {
		t.Errorf("the detail does not name the kept branch: %s", failed.Detail)
	}
}

// faultTmux puts a wrapper where the handler finds tmux. When the file fault holds a tmux command name, that command
// fails; "after-new-session" runs new-session and then fails, as when a set-option chained after it fails.
func faultTmux(t *testing.T, r *rig) (fault string) {
	t.Helper()
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	fault = filepath.Join(r.state, "tmux-fault")
	script := fmt.Sprintf(`#!/bin/sh
f=$(cat %[1]q 2>/dev/null)
for a in "$@"; do
	case "$a" in
	new-session)
		if [ "$f" = after-new-session ]; then %[2]q "$@"; echo "simulated fault after new-session" >&2; exit 1; fi ;;
	list-panes|kill-session)
		case " $f " in *" $a "*) echo "simulated fault in $a" >&2; exit 1 ;; esac ;;
	esac
done
exec %[2]q "$@"
`, fault, tmuxPath)
	wrapper := filepath.Join(r.bin, "tmux")
	if err := os.Remove(wrapper); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return fault
}

// X82 review: a launch that fails once tmux may have started its session removes its worktree only when no session of
// the launch is there; otherwise the CLI may run in it, so the worktree and branch stay and the detail says so.
func TestASpawnFailureKeepsTheWorktreeOfASessionThatMayRun(t *testing.T) {
	cases := []struct {
		name, fault string
		kept        bool
	}{
		{"the pane cannot be read and the session cannot be closed", "list-panes kill-session", true},
		{"tmux fails after it made the session", "after-new-session", true},
		{"the pane cannot be read and the session is closed", "list-panes", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, fastStart())
			rp := r.newRepo("demo")
			fault := faultTmux(t, r)
			if err := os.WriteFile(fault, []byte(c.fault), 0o600); err != nil {
				t.Fatal(err)
			}
			item := r.launchItem(rp)
			r.worktreeOf(&item, "lab/may-run")
			r.applyLaunch(item)
			failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
			if failed.Code != protocol.LaunchSpawnFailed {
				t.Fatalf("launch_failed code %s: %s", failed.Code, failed.Detail)
			}
			_, statErr := os.Stat(item.Worktree.Path)
			if !c.kept {
				if statErr == nil {
					t.Errorf("the session is gone, but the worktree %s stays: %s", item.Worktree.Path, failed.Detail)
				}
				return
			}
			if statErr != nil {
				t.Fatalf("the worktree of a session that may still run was removed (%v): %s", statErr, failed.Detail)
			}
			if !hasBranch(t, rp.checkout, "lab/may-run") {
				t.Error("the branch of a session that may still run was deleted")
			}
			if !strings.Contains(failed.Detail, "the worktree "+item.Worktree.Path+" it added is kept") {
				t.Errorf("the detail does not say the worktree is kept: %s", failed.Detail)
			}
		})
	}
}

// X82 review: a launch that added its worktree, then waited (here: for the Codex lock of its directory) when atcd
// restarted, is retried and finds the worktree there. The journal says the launch added it, so a spawn failure of
// the retry removes it and the branch it made, as the first attempt would have.
func TestARetriedLaunchRemovesTheWorktreeItAddedBeforeARestart(t *testing.T) {
	r := newRig(t, fastStart())
	rp := r.newRepo("demo")
	item := codexItem(r, rp, func(l *protocol.LaunchItem) { l.Prompt = "do the task" })
	r.worktreeOf(&item, "lab/retried")
	r.handler.HoldDirectory(item.Worktree.Path)
	r.applyLaunch(item)
	key := terminal.WorktreeAddedKey(item.LaunchID)
	waitFor(t, "the journal records the added worktree", func() bool { return r.host.outcome(key) != "" })

	// atcd restarts with the journal it had: the launch has no outcome, so it runs again.
	r.host.mu.Lock()
	applied := maps.Clone(r.host.applied)
	r.host.mu.Unlock()
	again := newRigOn(t, r)
	again.host.mu.Lock()
	maps.Copy(again.host.applied, applied)
	again.host.mu.Unlock()
	if _, err := os.Stat(item.Worktree.Path); err != nil {
		t.Fatalf("the first attempt left no worktree to retry in: %v", err)
	}
	blockBrief(t, again, item)
	again.applyLaunch(item)
	failed := decode[protocol.LaunchFailed](t, again.waitEvent(protocol.EventSessionLaunchFailed, 1))
	if failed.Code != protocol.LaunchSpawnFailed {
		t.Fatalf("launch_failed code %s: %s", failed.Code, failed.Detail)
	}
	if _, err := os.Stat(item.Worktree.Path); err == nil {
		t.Errorf("the retried launch left the worktree %s it added before the restart", item.Worktree.Path)
	}
	if hasBranch(t, rp.checkout, "lab/retried") {
		t.Error("the retried launch kept the branch lab/retried it made before the restart")
	}
}
