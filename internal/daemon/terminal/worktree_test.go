package terminal_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// worktreeRig launches a worktree session, and stops it so that its worktree is up for cleanup with the state
// the test sets up first.
func worktreeRig(t *testing.T, branch string, prepare func(wt string), stops ...func(*protocol.StopItem)) (*rig, repo, protocol.LaunchItem) {
	t.Helper()
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, branch)
	started := r.launched(item)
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

func TestLockedWorktreeIsRetriedAfterUnlock(t *testing.T) {
	r := newRig(t, func(o *rigOptions) { o.timing.ReapEvery = 100 * time.Millisecond })
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/locked")
	started := r.launched(item)
	git(t, rp.checkout, "worktree", "lock", item.Worktree.Path)
	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	r.waitEvent(protocol.EventSessionStopped, 1)
	kept := decode[protocol.WorktreeKept](t, r.waitEvent(protocol.EventSessionWorktreeKept, 1))
	if kept.Reason != protocol.KeptRemoveFailed {
		t.Fatalf("locked worktree outcome = %+v", kept)
	}
	git(t, rp.checkout, "worktree", "unlock", item.Worktree.Path)
	r.waitEvent(protocol.EventSessionWorktreeRemoved, 1)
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
