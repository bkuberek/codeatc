package terminal_test

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// gatedProcs blocks the first Table call after arm() until the gate opens.
type gatedProcs struct {
	proc.Source
	mu      sync.Mutex
	armed   bool
	entered chan struct{}
	gate    chan struct{}
}

func (g *gatedProcs) arm() {
	g.mu.Lock()
	g.armed, g.entered, g.gate = true, make(chan struct{}), make(chan struct{})
	g.mu.Unlock()
}

func (g *gatedProcs) Table(ctx context.Context) (*proc.Table, error) {
	g.mu.Lock()
	hold := g.armed
	g.armed = false
	entered, gate := g.entered, g.gate
	g.mu.Unlock()
	if hold {
		close(entered)
		<-gate
	}
	return g.Source.Table(ctx)
}

// An upkeep pass that read a lane's dead entry before a relaunch of the lane leaves the relaunch's live entry alone,
// so the relaunch's own end is still reported (terminal.md, "Exit reports").
func TestStaleUpkeepLeavesARelaunchedLanesLiveEntry(t *testing.T) {
	procs := &gatedProcs{Source: proc.System()}
	r := newRig(t, fastStart(), func(o *rigOptions) {
		o.procs = procs
		o.timing.ReapEvery = time.Hour // only the passes the test runs
	})
	rp := r.newRepo("demo")

	// Another live lane, so the pass reads the process table after it read its entries.
	other := r.launchItem(rp)
	r.launched(other)
	r.settled(other)

	first := r.launchItem(rp)
	started := r.launched(first)
	r.settled(first)
	if err := syscall.Kill(started.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the first launch's entry to go dead", func() bool {
		r.handler.Reap()
		e, ok := r.handler.LedgerOf(first.LaneID)
		return ok && e.State == "dead"
	})

	// The pass reads [other live, first dead], then waits in the process table read.
	procs.arm()
	done := make(chan struct{})
	go func() { defer close(done); r.handler.Reap() }()
	<-procs.entered

	// Meanwhile the lane is relaunched: checkLane closes the dead session and a new live entry is written.
	relaunch := r.launchItem(rp, func(l *protocol.LaunchItem) {
		l.LaneID, l.Generation, l.Handle, l.TmuxSession = first.LaneID, 2, first.Handle, first.TmuxSession
	})
	r.launched(relaunch)
	if e, _ := r.handler.LedgerOf(first.LaneID); e.LaunchID != relaunch.LaunchID || e.State != "live" {
		t.Fatalf("before the pass resumes: entry %s %s", e.LaunchID, e.State)
	}
	close(procs.gate)
	<-done

	e, ok := r.handler.LedgerOf(first.LaneID)
	if !ok || e.LaunchID != relaunch.LaunchID || e.State != "live" {
		t.Errorf("the relaunch's running entry was retired by a stale pass: present=%v launch=%s (relaunch %s) state=%q",
			ok, e.LaunchID, relaunch.LaunchID, e.State)
	}

	// The relaunch's start watch is over, so its death is an exit report and not exited_at_start.
	r.settled(relaunch)
	// The relaunch's process ends on its own: its end is reported.
	before := len(r.events.ofType(protocol.EventSessionProcessExited))
	relaunched := decode[protocol.LaunchStarted](t, r.events.ofType(protocol.EventSessionLaunchStarted)[2])
	if err := syscall.Kill(relaunched.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the relaunch's pane to die", func() bool {
		p, err := r.console.Pane(context.Background(), session(first.LaneID))
		return err == nil && p.Dead
	})
	waitFor(t, "the relaunch's exit report", func() bool {
		r.handler.Reap()
		return len(r.events.ofType(protocol.EventSessionProcessExited)) > before
	})
}

// A forced removal asked for while the lane was ended, and still in desired state when the lane is relaunched into
// the same worktree, is refused: the running relaunch's worktree stays, and the removal is answered as kept in_use.
func TestForcedRemovalSparesARelaunchedLiveWorktree(t *testing.T) {
	r := newRig(t, fastStart())
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/force-relaunch")
	started := r.launched(item)
	r.settled(item)
	if err := os.WriteFile(filepath.Join(item.Worktree.Path, "notes.md"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	r.waitEvent(protocol.EventSessionWorktreeKept, 1) // the lane ended, its worktree kept: the owner may remove it

	// The lane is relaunched before atcd saw the owner's forced removal; the relaunch reuses the worktree.
	relaunch := r.launchItem(rp, func(l *protocol.LaunchItem) {
		l.LaneID, l.Generation, l.Handle, l.TmuxSession = item.LaneID, 2, item.Handle, item.TmuxSession
	})
	relaunch.Mode, relaunch.Worktree = item.Mode, item.Worktree
	r.launched(relaunch)
	r.settled(relaunch)

	removal := protocol.WorktreeRemoval{LaneID: item.LaneID, Generation: 1, Path: item.Worktree.Path, Force: true, RequestedAt: time.Now().UnixMilli()}
	r.apply(protocol.DesiredState{Rev: 9, WorktreeRemovals: []protocol.WorktreeRemoval{removal}})
	waitFor(t, "the removal's outcome", func() bool {
		return len(r.events.ofType(protocol.EventSessionWorktreeRemoved))+len(r.events.ofType(protocol.EventSessionWorktreeKept)) > 1
	})
	if _, err := os.Stat(item.Worktree.Path); err != nil {
		t.Fatalf("the worktree of the running relaunch was removed: %v", err)
	}
	kept := decode[protocol.WorktreeKept](t, r.waitEvent(protocol.EventSessionWorktreeKept, 2))
	if kept.Reason != protocol.KeptInUse {
		t.Errorf("the refused removal was answered %q, want %q", kept.Reason, protocol.KeptInUse)
	}
	if n := len(r.events.ofType(protocol.EventSessionWorktreeRemoved)); n != 0 {
		t.Errorf("%d session.worktree_removed reported for a worktree that is still there", n)
	}
	if e, _ := r.handler.LedgerOf(item.LaneID); e.State != "live" || e.Worktree == "" {
		t.Errorf("the relaunch's entry lost its worktree record: state=%q worktree=%q", e.State, e.Worktree)
	}
}

// gate holds the first caller that reaches it until it opens.
type gate struct {
	once    sync.Once
	entered chan struct{}
	open    chan struct{}
}

func newGate() *gate { return &gate{entered: make(chan struct{}), open: make(chan struct{})} }

func (g *gate) hold() {
	first := false
	g.once.Do(func() { first = true })
	if first {
		close(g.entered)
		<-g.open
	}
}

// endedWithWorktree launches a lane into a worktree with uncommitted work and stops it, so its worktree is kept and
// the owner may remove it.
func endedWithWorktree(t *testing.T, r *rig, rp repo, branch string) protocol.LaunchItem {
	t.Helper()
	item := r.launchItem(rp)
	r.worktreeOf(&item, branch)
	started := r.launched(item)
	r.settled(item)
	if err := os.WriteFile(filepath.Join(item.Worktree.Path, "notes.md"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	r.waitEvent(protocol.EventSessionWorktreeKept, 1)
	return item
}

// relaunchOf is the next generation of a lane's launch, into the same worktree.
func relaunchOf(r *rig, rp repo, item protocol.LaunchItem) protocol.LaunchItem {
	relaunch := r.launchItem(rp, func(l *protocol.LaunchItem) {
		l.LaneID, l.Generation, l.Handle, l.TmuxSession = item.LaneID, 2, item.Handle, item.TmuxSession
	})
	relaunch.Mode, relaunch.Worktree = item.Mode, item.Worktree
	return relaunch
}

// spared checks that a forced removal of generation 1 was refused and left the running relaunch's worktree.
func spared(t *testing.T, r *rig, item protocol.LaunchItem) {
	t.Helper()
	if _, err := os.Stat(item.Worktree.Path); err != nil {
		t.Fatalf("the worktree of the relaunch was removed: %v", err)
	}
	if kept := decode[protocol.WorktreeKept](t, r.waitEvent(protocol.EventSessionWorktreeKept, 2)); kept.Reason != protocol.KeptInUse {
		t.Errorf("the refused removal was answered %q, want %q", kept.Reason, protocol.KeptInUse)
	}
	if n := len(r.events.ofType(protocol.EventSessionWorktreeRemoved)); n != 0 {
		t.Errorf("%d session.worktree_removed reported for a worktree that is still there", n)
	}
}

// A forced removal that read the lane as ended and then waited for the removal locks is refused once it holds them
// if the lane was relaunched into the worktree meanwhile: the check runs under the locks (terminal.md, "Worktrees").
func TestAForcedRemovalWaitingForItsLocksSparesARelaunch(t *testing.T) {
	r := newRig(t, fastStart())
	held := newGate()
	r.handler.OnRemovalLocking(func(string) { held.hold() })
	rp := r.newRepo("demo")
	item := endedWithWorktree(t, r, rp, "lab/force-wait")

	removal := protocol.WorktreeRemoval{LaneID: item.LaneID, Generation: 1, Path: item.Worktree.Path, Force: true, RequestedAt: time.Now().UnixMilli()}
	r.apply(protocol.DesiredState{Rev: 9, WorktreeRemovals: []protocol.WorktreeRemoval{removal}})
	<-held.entered

	relaunch := relaunchOf(r, rp, item)
	r.launched(relaunch)
	r.settled(relaunch)
	close(held.open)
	waitFor(t, "the removal's outcome", func() bool {
		return len(r.events.ofType(protocol.EventSessionWorktreeRemoved))+len(r.events.ofType(protocol.EventSessionWorktreeKept)) > 1
	})
	spared(t, r, item)
}

// A forced removal that arrives while a relaunch of the lane is starting in the worktree, after it decided to reuse
// it and before its entry is live, is refused (terminal.md, "Worktrees").
func TestAForcedRemovalDuringARelaunchsStartIsRefused(t *testing.T) {
	r := newRig(t, fastStart())
	reused := newGate()
	r.handler.OnWorktreeReused(func(string) { reused.hold() })
	rp := r.newRepo("demo")
	item := endedWithWorktree(t, r, rp, "lab/force-start")

	relaunch := relaunchOf(r, rp, item)
	r.applyLaunch(relaunch)
	<-reused.entered

	removal := protocol.WorktreeRemoval{LaneID: item.LaneID, Generation: 1, Path: item.Worktree.Path, Force: true, RequestedAt: time.Now().UnixMilli()}
	r.apply(protocol.DesiredState{Rev: 9, WorktreeRemovals: []protocol.WorktreeRemoval{removal}})
	waitFor(t, "the removal's outcome", func() bool {
		return len(r.events.ofType(protocol.EventSessionWorktreeRemoved))+len(r.events.ofType(protocol.EventSessionWorktreeKept)) > 1
	})
	close(reused.open)
	r.waitEvent(protocol.EventSessionLaunchStarted, 2)
	r.settled(relaunch)
	spared(t, r, item)
	if e, _ := r.handler.LedgerOf(item.LaneID); e.LaunchID != relaunch.LaunchID || e.State != "live" {
		t.Errorf("the relaunch's entry: launch=%s state=%q", e.LaunchID, e.State)
	}
}

// A stop closes only the entry of the launch it stopped: a relaunch whose entry went live after the stop reported
// the end keeps its live entry, and its own end is still reported (terminal.md, "Launch flow").
func TestAStopLeavesARelaunchsLiveEntry(t *testing.T) {
	r := newRig(t, fastStart(), func(o *rigOptions) { o.timing.ReapEvery = time.Hour })
	closing, closed := newGate(), make(chan struct{})
	r.handler.OnStopClosing(func(_, phase string) {
		if phase == "close" {
			closing.hold()
			return
		}
		close(closed)
	})
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	started := r.launched(item)
	r.settled(item)

	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	<-closing.entered
	relaunch := r.launchItem(rp, func(l *protocol.LaunchItem) {
		l.LaneID, l.Generation, l.Handle, l.TmuxSession = item.LaneID, 2, item.Handle, item.TmuxSession
	})
	relaunched := r.launched(relaunch)
	r.settled(relaunch)
	close(closing.open)
	<-closed

	if e, ok := r.handler.LedgerOf(item.LaneID); !ok || e.LaunchID != relaunch.LaunchID || e.State != "live" {
		t.Fatalf("the stop closed the relaunch's entry: present=%v launch=%s (relaunch %s) state=%q",
			ok, e.LaunchID, relaunch.LaunchID, e.State)
	}
	before := len(r.events.ofType(protocol.EventSessionProcessExited))
	if err := syscall.Kill(relaunched.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the relaunch's exit report", func() bool {
		r.handler.Reap()
		return len(r.events.ofType(protocol.EventSessionProcessExited)) > before
	})
}
