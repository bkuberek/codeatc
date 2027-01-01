package terminal_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

// launched starts a managed launch and returns what the console would hold of it once started.
func (r *rig) launched(item protocol.LaunchItem) protocol.LaunchStarted {
	r.t.Helper()
	before := len(r.events.ofType(protocol.EventSessionLaunchStarted))
	r.applyLaunch(item)
	started := decode[protocol.LaunchStarted](r.t, r.waitEvent(protocol.EventSessionLaunchStarted, before+1))
	waitFor(r.t, "the pane to show the CLI", func() bool { return r.screenHas(session(item.LaneID), "ready") })
	return started
}

// stopItem is the stop the console would ask for a launched session.
func stopItem(item protocol.LaunchItem, started protocol.LaunchStarted, mode string) protocol.StopItem {
	return protocol.StopItem{
		LaneID: item.LaneID, Generation: item.Generation, Kind: protocol.KindManaged, TmuxTarget: started.TmuxTarget,
		PID: started.PID, ProcessStartedAt: started.ProcessStartedAt, Mode: mode, RequestedAt: time.Now().UnixMilli(),
	}
}

func (r *rig) applyStop(s protocol.StopItem) {
	r.t.Helper()
	r.apply(protocol.DesiredState{Rev: 2, Stops: []protocol.StopItem{s}})
}

func TestAGracefulStopEndsTheProcessThenTheSession(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	started := r.launched(item)

	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	stopped := decode[protocol.SessionStopped](t, r.waitEvent(protocol.EventSessionStopped, 1))
	if stopped.Mode != protocol.StopGraceful || stopped.EndReason != protocol.EndStopped || stopped.ExitCode == nil || *stopped.ExitCode != 0 {
		t.Errorf("session.stopped = %+v", stopped)
	}
	ev := r.events.ofType(protocol.EventSessionStopped)[0]
	if ev.LaneID != protocol.NullString(item.LaneID) || ev.Generation != 1 {
		t.Errorf("the event names lane %q generation %d", ev.LaneID, ev.Generation)
	}
	waitFor(t, "the tmux session to be closed", func() bool {
		sessions, err := r.console.ListSessions(context.Background())
		return err != nil || len(sessions) == 0
	})
	waitFor(t, "the outcome in the journal", func() bool { return r.host.outcome("stop:"+item.LaneID+":1") == protocol.EndStopped })

	// The same stop again changes nothing.
	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	time.Sleep(200 * time.Millisecond)
	if got := len(r.events.ofType(protocol.EventSessionStopped)); got != 1 {
		t.Errorf("%d session.stopped events for one stop", got)
	}
}

func TestAStopThatTheProcessIgnoresEndsWithSIGKILL(t *testing.T) {
	r := newRig(t, func(o *rigOptions) { o.timing.StopGrace, o.timing.KillWait = 400*time.Millisecond, 2*time.Second })
	r.writeEnv(map[string]string{fakeModeEnv: "stubborn"})
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	started := r.launched(item)

	began := time.Now()
	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	stopped := decode[protocol.SessionStopped](t, r.waitEvent(protocol.EventSessionStopped, 1))
	if stopped.EndReason != protocol.EndKilled || stopped.Signal != "SIGKILL" {
		t.Errorf("session.stopped = %+v", stopped)
	}
	if time.Since(began) < 400*time.Millisecond {
		t.Errorf("the process was killed after %s, before its grace was over", time.Since(began))
	}
}

func TestAKillStopSendsSIGKILLAtOnce(t *testing.T) {
	r := newRig(t, func(o *rigOptions) { o.timing.StopGrace = time.Minute })
	r.writeEnv(map[string]string{fakeModeEnv: "stubborn"})
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	started := r.launched(item)

	r.applyStop(stopItem(item, started, protocol.StopKill))
	stopped := decode[protocol.SessionStopped](t, r.waitEvent(protocol.EventSessionStopped, 1))
	if stopped.Mode != protocol.StopKill || stopped.EndReason != protocol.EndKilled || stopped.Signal != "SIGKILL" {
		t.Errorf("session.stopped = %+v", stopped)
	}
}

// A stop of a lane whose CLI its start watch already reported dead, as exited_at_start, ends nothing and writes no
// second account of that end: it is applied, and the dead pane's session is closed.
func TestAStopOfALaunchReportedDeadAtStartReportsNothing(t *testing.T) {
	r := newRig(t, fastStart())
	r.writeEnv(map[string]string{fakeModeEnv: "exit"})
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.applyLaunch(item)
	r.waitEvent(protocol.EventSessionLaunchFailed, 1)

	r.applyStop(protocol.StopItem{
		LaneID: item.LaneID, Generation: 1, Kind: protocol.KindManaged, PID: 12345, ProcessStartedAt: time.Now().UnixMilli(),
		Mode: protocol.StopGraceful, RequestedAt: time.Now().UnixMilli(),
	})
	key := terminal.StopKey(item.LaneID, item.Generation)
	waitFor(t, "the stop to be applied", func() bool {
		return r.host.outcome(key) != "" && !r.handler.Stopping(item.LaneID, item.Generation)
	})
	if got := r.host.outcome(key); got != "reported_at_start" {
		t.Errorf("the stop was applied as %q, want reported_at_start", got)
	}
	if got := r.events.ofType(protocol.EventSessionStopped); len(got) != 0 {
		t.Errorf("the stop wrote session.stopped after the watch's exited_at_start: %+v", got)
	}
	waitFor(t, "the dead pane's session to be closed", func() bool {
		sessions, err := r.console.ListSessions(context.Background())
		return err != nil || len(sessions) == 0
	})
}

func TestAStopNeverSignalsAProcessThatIsNotTheOneTheConsoleTracks(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	started := r.launched(item)

	// The console names the right PID with a start time a day off: a PID another process reused.
	wrong := stopItem(item, started, protocol.StopKill)
	wrong.ProcessStartedAt -= 24 * time.Hour.Milliseconds()
	r.applyStop(wrong)
	stopped := decode[protocol.SessionStopped](t, r.waitEvent(protocol.EventSessionStopped, 1))
	if stopped.EndReason != protocol.EndExited {
		t.Errorf("session.stopped = %+v", stopped)
	}
	// Every step of the stop has run, the ones after its event included: closing the tmux session would signal the
	// pane's process (SIGHUP) as surely as a kill.
	waitFor(t, "the stop to finish", func() bool { return !r.handler.Stopping(item.LaneID, item.Generation) })
	if err := syscall.Kill(started.PID, 0); err != nil {
		t.Errorf("the process was signaled: %v", err)
	}
	if sessions, err := r.console.ListSessions(context.Background()); err != nil || len(sessions) != 1 {
		t.Errorf("the tmux session around the process was closed: %v, %v", sessions, err)
	}
}

// otherServer is a tmux server of the test's own, standing in for one the owner runs by hand.
type otherServer struct {
	t    *testing.T
	path string
}

func newOtherServer(t *testing.T) *otherServer {
	t.Helper()
	requireTools(t)
	s := &otherServer{t: t}
	s.path = tmuxtest.NewSocket(t)
	return s
}

func (s *otherServer) tmux(args ...string) *exec.Cmd {
	cmd := exec.Command("tmux", append([]string{"-u", "-f", "/dev/null", "-S", s.path}, args...)...)
	cmd.Env = append(os.Environ(), "TMUX=", "TMUX_PANE=", "TMUX_TMPDIR=")
	return cmd
}

func (s *otherServer) output(args ...string) string {
	s.t.Helper()
	out, err := s.tmux(args...).Output()
	if err != nil {
		s.t.Fatalf("tmux %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

func (s *otherServer) sessionExists(name string) bool {
	return s.tmux("has-session", "-t", "="+name).Run() == nil
}

func TestAStopOfAnObservedSessionEndsItsProviderProcessAndNothingElse(t *testing.T) {
	r := newRig(t)
	other := newOtherServer(t)
	// A pane that runs a shell with a long child, as a hand-made session runs its CLI.
	other.output("new-session", "-d", "-s", "byhand", "-x", "100", "-y", "30", "/bin/sh", "-c", "sleep 600; sleep 600")
	shellPID, err := strconv.Atoi(other.output("list-panes", "-t", "=byhand:", "-F", "#{pane_pid}"))
	if err != nil {
		t.Fatal(err)
	}
	var child proc.Proc
	waitFor(t, "the child of the shell", func() bool {
		table, err := proc.System().Table(context.Background())
		if err != nil {
			return false
		}
		for _, pid := range table.Descendants(shellPID) {
			if p, ok := table.Get(pid); ok {
				child = p
				return true
			}
		}
		return false
	})

	laneID := protocol.NewULID()
	r.apply(protocol.DesiredState{Rev: 2, Stops: []protocol.StopItem{{
		LaneID: laneID, Generation: 1, Kind: protocol.KindObserved, TmuxTarget: "byhand:@0.%0", PID: child.PID,
		ProcessStartedAt: child.StartedAt(), Mode: protocol.StopGraceful, ObservedConfirmed: true, RequestedAt: time.Now().UnixMilli(),
	}}})
	stopped := decode[protocol.SessionStopped](t, r.waitEvent(protocol.EventSessionStopped, 1))
	if stopped.EndReason != protocol.EndStopped {
		t.Errorf("session.stopped = %+v", stopped)
	}
	waitFor(t, "the provider process to be gone", func() bool { return syscall.Kill(child.PID, 0) != nil })
	// The shell around it, the pane, and the tmux session are the owner's, and atcd leaves them.
	if !other.sessionExists("byhand") {
		t.Error("the tmux session of an observed session was closed")
	}
	if err := syscall.Kill(shellPID, 0); err != nil {
		t.Errorf("the shell around the process was signaled: %v", err)
	}
	if sessions, err := r.console.ListSessions(context.Background()); err == nil && len(sessions) != 0 {
		t.Errorf("an observed stop touched the console's server: %+v", sessions)
	}
}

func TestStopsAndRelaysStillApplyWhenTheMachineTakesNoLaunches(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	started := r.launched(item)
	if err := r.handler.Apply(r.ctx, protocol.DesiredState{Rev: 3, AcceptLaunches: false, Stops: []protocol.StopItem{stopItem(item, started, protocol.StopGraceful)}}); err != nil {
		t.Fatal(err)
	}
	r.waitEvent(protocol.EventSessionStopped, 1)
}

func TestAStopOfAManagedSessionRemovesAFinishedWorktree(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/done")
	started := r.launched(item)

	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	r.waitEvent(protocol.EventSessionStopped, 1)
	removed := decode[protocol.WorktreeRemoved](t, r.waitEvent(protocol.EventSessionWorktreeRemoved, 1))
	if removed.Path != item.Worktree.Path || !removed.BranchDeleted {
		t.Errorf("worktree_removed = %+v", removed)
	}
	if _, err := os.Stat(item.Worktree.Path); !os.IsNotExist(err) {
		t.Errorf("the worktree is still there: %v", err)
	}
	if out := git(t, rp.checkout, "branch", "--list", "lab/done"); out != "" {
		t.Errorf("the branch is still there: %q", out)
	}
	// The stop was reported before the worktree was touched.
	order := []string{}
	for _, e := range r.events.all() {
		order = append(order, e.Type)
	}
	stoppedAt, removedAt := indexOf(order, protocol.EventSessionStopped), indexOf(order, protocol.EventSessionWorktreeRemoved)
	if stoppedAt > removedAt {
		t.Errorf("events came in the order %v", order)
	}
}

func indexOf(list []string, want string) int {
	for i, item := range list {
		if item == want {
			return i
		}
	}
	return -1
}

func TestManagedStopTargetsTheOwnerBelowAForkingWrapper(t *testing.T) {
	for _, macOS := range []bool{false, true} {
		name := "native"
		if macOS {
			name = "macos-shaped"
		}
		t.Run(name, func(t *testing.T) {
			managedStopTargetsTheOwnerBelowAForkingWrapper(t, macOS)
		})
	}
}

func managedStopTargetsTheOwnerBelowAForkingWrapper(t *testing.T, macOS bool) {
	source := proc.System()
	if macOS {
		source = macOSProcessSource{Source: source}
	}
	r := newRig(t, func(o *rigOptions) { o.procs = source })
	path := filepath.Join(r.bin, "claude")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Keep the launcher shell alive while it waits for its native child. Probes still exit normally.
	wrapper := strings.Replace(string(raw), "exec -a ", "bash -c 'exec -a ", 1)
	wrapper = strings.Replace(wrapper, " \"$@\"\n", " \"$@\"' -- \"$@\" < /dev/tty &\nwait\n", 1)
	if err = os.WriteFile(path, []byte(wrapper), 0755); err != nil {
		t.Fatal(err)
	}
	rp := r.newRepo("example")
	item := r.launchItem(rp)
	started := r.launched(item)
	owner := r.record()
	if owner.PID == started.PID {
		t.Fatal("test launcher did not fork")
	}
	table, err := source.Table(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p, ok := table.Get(owner.PID)
	if !ok {
		t.Fatal("provider process missing")
	}
	stop := stopItem(item, started, protocol.StopGraceful)
	stop.PID, stop.ProcessStartedAt = p.PID, p.StartedAt()
	r.applyStop(stop)
	stopped := decode[protocol.SessionStopped](t, r.waitEvent(protocol.EventSessionStopped, 1))
	if stopped.EndReason != protocol.EndStopped {
		t.Fatalf("native owner was not stopped: %+v", stopped)
	}
	waitFor(t, "the wrapper session to close", func() bool {
		sessions, err := r.console.ListSessions(t.Context())
		return err != nil || len(sessions) == 0
	})
}

func TestManagedStopRefusesSameExecutableNestedCodex(t *testing.T) {
	for _, macOS := range []bool{false, true} {
		name := "native"
		if macOS {
			name = "macos-shaped"
		}
		t.Run(name, func(t *testing.T) {
			managedStopRefusesSameExecutableNestedCodex(t, macOS)
		})
	}
}

func managedStopRefusesSameExecutableNestedCodex(t *testing.T, macOS bool) {
	source := proc.System()
	if macOS {
		source = macOSProcessSource{Source: source}
	}
	r := newRig(t, func(o *rigOptions) { o.procs = source })
	r.writeEnv(map[string]string{fakeModeEnv: "nested-codex"})
	item := r.launchItem(r.newRepo("example"), func(item *protocol.LaunchItem) { item.Provider = protocol.ProviderCodex })
	started := r.launched(item)
	var child fakeRecord
	waitFor(t, "nested Codex record", func() bool {
		raw, err := os.ReadFile(filepath.Join(r.state, "fake-record.json.child"))
		return err == nil && json.Unmarshal(raw, &child) == nil && child.PID > 0
	})
	table, err := source.Table(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	parent, _ := table.Get(started.PID)
	nested, _ := table.Get(child.PID)
	parent.Exe, err = source.Exe(t.Context(), parent.PID)
	if err != nil {
		t.Fatal(err)
	}
	nested.Exe, err = source.Exe(t.Context(), nested.PID)
	if err != nil {
		t.Fatal(err)
	}
	if nested.PPID != parent.PID || nested.Exe == "" || nested.Exe != parent.Exe {
		t.Fatalf("not a direct same-executable tool child: parent=%+v child=%+v", parent, nested)
	}
	stop := stopItem(item, started, protocol.StopKill)
	stop.PID, stop.ProcessStartedAt = nested.PID, nested.StartedAt()
	r.applyStop(stop)
	stopped := decode[protocol.SessionStopped](t, r.waitEvent(protocol.EventSessionStopped, 1))
	if stopped.EndReason != protocol.EndExited {
		t.Fatalf("nested child was signaled: %+v", stopped)
	}
	waitFor(t, "stop to finish", func() bool { return !r.handler.Stopping(item.LaneID, item.Generation) })
	for _, pid := range []int{parent.PID, nested.PID} {
		if err := syscall.Kill(pid, 0); err != nil {
			t.Fatalf("process %d was signaled: %v", pid, err)
		}
	}
	sessions, err := r.console.ListSessions(t.Context())
	if err != nil || len(sessions) != 1 {
		t.Fatalf("pane was closed: %+v %v", sessions, err)
	}
}

// macOSProcessSource reproduces ps comm= with relative argv[0] on Linux too.
// The inherited Exe method reads the real executable through the OS source.
type macOSProcessSource struct{ proc.Source }

func (s macOSProcessSource) Table(ctx context.Context) (*proc.Table, error) {
	table, err := s.Source.Table(ctx)
	if err != nil {
		return nil, err
	}
	var ps strings.Builder
	for _, p := range table.All() {
		fmt.Fprintf(&ps, "%d %d %s ?? %s\n", p.PID, p.PPID, proc.FormatLstart(p.Start), p.Comm)
	}
	rows, _ := proc.ParsePS(ps.String())
	return proc.NewTable(rows), nil
}

// A stop of a lane whose dead pane the upkeep already reported, as session.process_exited, ends nothing and writes no
// second account of that end: it is applied as reported, and the dead pane's session is closed (terminal.md, "Exit
// reports").
func TestAStopAfterTheUpkeepReportedTheProcessExitedWritesNoSecondEnd(t *testing.T) {
	r := newRig(t, fastStart(), func(o *rigOptions) { o.timing.ReapEvery = 100 * time.Millisecond })
	item := r.launchItem(r.newRepo("alpha"))
	started := r.launched(item)
	r.waitStartWatch(item)
	// The CLI dies on its own, long after its start watch.
	if err := syscall.Kill(started.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	exited := decode[protocol.ProcessExited](t, r.waitEvent(protocol.EventSessionProcessExited, 1))
	if exited.Cause != protocol.ExitCausePaneDead {
		t.Fatalf("process_exited = %+v", exited)
	}
	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	key := terminal.StopKey(item.LaneID, item.Generation)
	waitFor(t, "the stop to be applied", func() bool {
		return r.host.outcome(key) != "" && !r.handler.Stopping(item.LaneID, item.Generation)
	})
	if got := r.host.outcome(key); got != "reported_at_start" {
		t.Errorf("the stop was applied as %q, want reported_at_start", got)
	}
	if got := r.events.ofType(protocol.EventSessionStopped); len(got) != 0 {
		t.Errorf("the stop wrote session.stopped after the upkeep's process_exited: %+v", got)
	}
	waitFor(t, "the dead pane's session to be closed", func() bool {
		sessions, err := r.console.ListSessions(context.Background())
		return err != nil || len(sessions) == 0
	})
}
