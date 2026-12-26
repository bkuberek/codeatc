package terminal_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// socketFile is where tmux keeps the socket of the rig's server.
func (r *rig) socketFile() string {
	return filepath.Join("/tmp", fmt.Sprintf("tmux-%d", os.Getuid()), r.socket)
}

func TestASocketThatMacOSDeletedIsBroughtBackWithSIGUSR1(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	first := r.launchItem(rp)
	started := r.launched(first)

	// macOS's cleanup of /tmp deletes an idle socket while its server runs.
	if err := os.Remove(r.socketFile()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.console.ListSessions(context.Background()); !errors.Is(err, tmux.ErrNotFound) {
		t.Fatalf("with the socket gone the server answers %v, want not found", err)
	}

	// The next launch finds the lane free only after it has asked the server, and the server is there again.
	second := r.launchItem(rp)
	r.applyLaunch(second)
	r.waitEvent(protocol.EventSessionLaunchStarted, 2)
	if _, err := os.Lstat(r.socketFile()); err != nil {
		t.Errorf("the socket was not recreated: %v", err)
	}
	sessions, err := r.console.ListSessions(context.Background())
	if err != nil || len(sessions) != 2 {
		t.Fatalf("sessions = %+v, %v: the second launch started a server of its own", sessions, err)
	}
	pane, err := r.console.Pane(context.Background(), session(first.LaneID))
	if err != nil || pane.Dead || pane.PID != started.PID {
		t.Errorf("the first session was lost: %+v, %v", pane, err)
	}
	if !strings.Contains(r.logs.String(), "tmux recreated it") {
		t.Errorf("the recovery was not logged:\n%s", r.logs.String())
	}
	if got := r.events.ofType(protocol.EventSessionEnded); len(got) != 0 {
		t.Errorf("a session was reported gone while its server ran: %+v", got)
	}
}

func TestAnAttachFindsTheSessionAfterTheSocketIsBroughtBack(t *testing.T) {
	r, stub, rp := relayRig(t)
	item := r.launchItem(rp)
	started := r.launched(item)
	if err := os.Remove(r.socketFile()); err != nil {
		t.Fatal(err)
	}
	relay := r.relayItem(protocol.RelayAttach, item, started)
	r.applyRelay(relay)
	tm := &terminalOf{t: t, conn: stub.accepted(t, relay.RelayID)}
	if !tm.until("fake claude ready", 10*time.Second) {
		t.Fatalf("the attach did not find the session: %q", tm.seen.String())
	}
}

func TestAServerThatIsReallyGoneIsNotSignaledAndALaunchStartsANewOne(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	r.launched(r.launchItem(rp))
	if err := r.console.KillServer(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(r.socketFile())

	item := r.launchItem(rp)
	r.applyLaunch(item)
	r.waitEvent(protocol.EventSessionLaunchStarted, 2)
	if strings.Contains(r.logs.String(), "tmux recreated it") {
		t.Error("atcd claimed to recover a server that was gone")
	}
}

func TestARebootEndsEveryLiveManagedLaneWithProcessGone(t *testing.T) {
	r := newRig(t, func(o *rigOptions) { o.timing.ReapEvery = 100 * time.Millisecond })
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/rebooted")
	started := r.launched(item)

	// The machine reboots: the tmux server and every process in it are gone.
	if err := r.console.KillServer(context.Background()); err != nil {
		t.Fatal(err)
	}
	ended := decode[protocol.SessionEnded](t, r.waitEvent(protocol.EventSessionEnded, 1))
	if ended.EndReason != protocol.EndProcessGone || ended.State != protocol.StateEnded || ended.Kind != protocol.KindManaged {
		t.Errorf("session.ended = %+v", ended)
	}
	if string(ended.LaneID) != item.LaneID || ended.Generation != 1 || ended.PID != started.PID || ended.LaunchID != item.LaunchID {
		t.Errorf("the ended row names %+v", ended.SessionRow)
	}
	// Its worktree had nothing in it, so it is cleaned up, and the report says so.
	r.waitEvent(protocol.EventSessionWorktreeRemoved, 1)
	exited := decode[protocol.ProcessExited](t, r.waitEvent(protocol.EventSessionProcessExited, 1))
	if exited.Cause != protocol.ExitCauseTmuxGone || exited.ExitCode != nil || exited.Signal != "" || exited.ScreenTail != "" ||
		exited.Worktree == nil || exited.Worktree.Outcome != protocol.WorktreeOutcomeRemoved {
		t.Errorf("process_exited = %+v", exited)
	}
	if !strings.Contains(r.logs.String(), "evidence=\"the console's tmux server is gone\"") {
		t.Errorf("the end is not logged with its evidence:\n%s", r.logs.String())
	}
	time.Sleep(400 * time.Millisecond)
	if got := len(r.events.ofType(protocol.EventSessionEnded)); got != 1 {
		t.Errorf("the lane was reported ended %d times", got)
	}
}

func TestLabdStartingAfterARebootEndsTheLanesItLaunched(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.launched(item)
	r.cancel()
	r.handler.Wait()
	if err := r.console.KillServer(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(r.socketFile())

	again := newRigOn(t, r)
	ended := decode[protocol.SessionEnded](t, again.waitEvent(protocol.EventSessionEnded, 1))
	if ended.EndReason != protocol.EndProcessGone || string(ended.LaneID) != item.LaneID {
		t.Errorf("session.ended = %+v", ended)
	}
}

func TestARestartOfLabdLeavesTheSessionsRunningAndReportsNothingGone(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	started := r.launched(item)

	again := newRigOn(t, r)
	notes := again.discovery.noted()
	if len(notes) != 1 || notes[0].LaunchID != item.LaunchID || notes[0].PID != started.PID || notes[0].ProcessStartedAt != started.ProcessStartedAt {
		t.Fatalf("restart did not restore launch identity: %+v", notes)
	}
	time.Sleep(500 * time.Millisecond)
	if got := again.events.all(); len(got) != 0 {
		t.Errorf("a restart reported %+v", got)
	}
	pane, err := again.console.Pane(context.Background(), session(item.LaneID))
	if err != nil || pane.Dead || pane.PID != started.PID {
		t.Fatalf("the session did not survive: %+v, %v", pane, err)
	}

	// The console still lists the launch (it has not seen the report), and the journal of this atcd is new: the
	// session that is there with this launch's @lab_launch is reported again, with the same process.
	again.applyLaunch(item)
	restarted := decode[protocol.LaunchStarted](t, again.waitEvent(protocol.EventSessionLaunchStarted, 1))
	if restarted.PID != started.PID || restarted.ProcessStartedAt != started.ProcessStartedAt {
		t.Errorf("the repeat names process %d@%d, want %d@%d", restarted.PID, restarted.ProcessStartedAt, started.PID, started.ProcessStartedAt)
	}
	if sessions, _ := again.console.ListSessions(context.Background()); len(sessions) != 1 {
		t.Errorf("sessions = %+v", sessions)
	}
}

func TestADeadManagedPaneKeepsItsScreenForTheOwnerAndThenIsClosed(t *testing.T) {
	r := newRig(t, fastStart(), func(o *rigOptions) {
		o.timing.ReapEvery, o.timing.DeadPaneKept = 100*time.Millisecond, 600*time.Millisecond
	})
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.launched(item)
	r.waitStartWatch(item)
	// The CLI quits on its own, as a person who typed /exit would make it.
	if err := r.console.Type(context.Background(), session(item.LaneID), "quit"); err != nil {
		t.Fatal(err)
	}
	if err := r.console.Keys(context.Background(), session(item.LaneID), "Enter"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the pane to die", func() bool {
		pane, err := r.console.Pane(context.Background(), session(item.LaneID))
		return err == nil && pane.Dead
	})
	if !r.screenHas(session(item.LaneID), "fake quit") {
		t.Error("the last screen of the dead pane is not readable")
	}
	waitFor(t, "the dead pane to be closed", func() bool {
		sessions, err := r.console.ListSessions(context.Background())
		return err != nil || len(sessions) == 0
	})
	// Discovery reports the end of a process that went away; atcd adds no session.ended of its own for it, and reports
	// what it saw of the dead pane once (terminal.md, "Exit reports").
	if got := r.events.ofType(protocol.EventSessionEnded); len(got) != 0 {
		t.Errorf("atcd reported an end discovery reports: %+v", got)
	}
	reports := r.events.ofType(protocol.EventSessionProcessExited)
	if len(reports) != 1 {
		t.Fatalf("process_exited reports = %d, want 1", len(reports))
	}
	exited := decode[protocol.ProcessExited](t, reports[0])
	if exited.Cause != protocol.ExitCausePaneDead || exited.ExitCode == nil || *exited.ExitCode != 0 || exited.Signal != "" ||
		!strings.Contains(exited.ScreenTail, "fake quit") || exited.Worktree != nil || exited.Generation != 1 || string(reports[0].LaneID) != item.LaneID ||
		exited.LaunchID != item.LaunchID {
		t.Errorf("process_exited = %+v", exited)
	}
	if !strings.Contains(r.logs.String(), "a managed session's process ended without a stop") || strings.Contains(r.logs.String(), "fake quit") {
		t.Errorf("the end is logged without the pane's lines:\n%s", r.logs.String())
	}
}

// A worker killed from outside (no stop asked for it) is reported with the signal, the pane's last lines and the
// worktree it left: kept, since it holds uncommitted work.
func TestAWorkerKilledFromOutsideIsReportedWithItsSignalAndWorktree(t *testing.T) {
	r := newRig(t, fastStart(), func(o *rigOptions) { o.timing.ReapEvery = 100 * time.Millisecond })
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/killed")
	started := r.launched(item)
	r.waitStartWatch(item)
	if err := os.WriteFile(filepath.Join(item.Worktree.Path, "notes.txt"), []byte("work in progress\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(started.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	exited := decode[protocol.ProcessExited](t, r.waitEvent(protocol.EventSessionProcessExited, 1))
	if exited.Cause != protocol.ExitCausePaneDead || exited.Signal != "SIGKILL" || exited.ExitCode != nil || !strings.Contains(exited.ScreenTail, "ready") ||
		exited.LaunchID != item.LaunchID {
		t.Errorf("process_exited = %+v", exited)
	}
	if w := exited.Worktree; w == nil || w.Path != item.Worktree.Path || w.Outcome != protocol.WorktreeOutcomeKept || w.Reason != protocol.KeptUncommitted {
		t.Errorf("worktree = %+v", exited.Worktree)
	}
	if err := exited.Validate(); err != nil {
		t.Errorf("the report does not validate: %v", err)
	}
	// atcd journals the report, then logs the end: the event can come before the line.
	waitFor(t, "the end in the log", func() bool { return strings.Contains(r.logs.String(), "process ended without a stop") })
	for _, want := range []string{"lane=" + item.LaneID, "cause=pane_dead", "signal=SIGKILL", "worktree=kept", "worktree_reason=uncommitted"} {
		if !strings.Contains(r.logs.String(), want) {
			t.Errorf("the log lacks %q:\n%s", want, r.logs.String())
		}
	}
}

func TestTheProcessSIGUSR1IsNotSentToAClientOfTheSameServer(t *testing.T) {
	// A tmux client has the command line of a server's starter and holds no pane, so it is never signaled: a
	// SIGUSR1 would end it.
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	started := r.launched(item)
	relay, stub := r.relayItem(protocol.RelayAttach, item, started), newConsoleStub(t)
	r.host.mu.Lock()
	r.host.relayTo = stub.wsURL()
	r.host.mu.Unlock()
	r.applyRelay(relay)
	tm := &terminalOf{t: t, conn: stub.accepted(t, relay.RelayID)}
	tm.until("fake claude ready", 10*time.Second)
	if err := os.Remove(r.socketFile()); err != nil {
		t.Fatal(err)
	}
	second := r.launchItem(rp)
	r.applyLaunch(second)
	r.waitEvent(protocol.EventSessionLaunchStarted, 2)
	// The attached client survived the recovery.
	if n, err := r.console.Clients(context.Background(), session(item.LaneID)); err != nil || n != 1 {
		t.Errorf("clients = %d, %v", n, err)
	}
	if err := syscall.Kill(started.PID, 0); err != nil {
		t.Errorf("the first session's process is gone: %v", err)
	}
}

// An exit report that cannot be journaled stays in launches.json, with the worktree's outcome, and is journaled once
// after a restart of atcd (terminal.md, "Exit reports"). The pane's lines are redacted before they are written.
func TestAnExitReportOutlivesAJournalFailureAndARestart(t *testing.T) {
	r := newRig(t, fastStart(), func(o *rigOptions) { o.timing.ReapEvery = 100 * time.Millisecond })
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/journal")
	started := r.launched(item)
	r.waitStartWatch(item)
	if err := os.WriteFile(filepath.Join(item.Worktree.Path, "notes.txt"), []byte("work in progress\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A credential the pane shows, in a shape the redactor knows.
	secret := "ghp_" + strings.Repeat("A1b2C3d4", 5)
	if err := r.console.Type(context.Background(), session(item.LaneID), "say "+secret); err != nil {
		t.Fatal(err)
	}
	if err := r.console.Keys(context.Background(), session(item.LaneID), "Enter"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the pane to show the line", func() bool { return r.screenHas(session(item.LaneID), "echo: say") })

	r.host.fail(protocol.EventSessionProcessExited, true)
	if err := syscall.Kill(started.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a journaling failure", func() bool { return strings.Contains(r.logs.String(), "an exit report could not be journaled") })
	time.Sleep(400 * time.Millisecond) // several upkeeps try again
	if got := strings.Count(r.logs.String(), "an exit report could not be journaled"); got != 1 {
		t.Errorf("a refusal that lasts was logged %d times, want once", got)
	}
	ledger, err := os.ReadFile(filepath.Join(r.host.paths.Dir, "launches.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ledger), `"pending_exit"`) || strings.Contains(string(ledger), secret) {
		t.Fatalf("launches.json holds no redacted pending report:\n%s", ledger)
	}

	again := newRigOn(t, r)
	exited := decode[protocol.ProcessExited](t, again.waitEvent(protocol.EventSessionProcessExited, 1))
	if exited.LaunchID != item.LaunchID || exited.Signal != "SIGKILL" || exited.Worktree == nil ||
		exited.Worktree.Reason != protocol.KeptUncommitted || strings.Contains(exited.ScreenTail, secret) ||
		!strings.Contains(exited.ScreenTail, "[redacted:github_token]") {
		t.Errorf("process_exited after the restart = %+v", exited)
	}
	time.Sleep(500 * time.Millisecond) // several upkeeps
	if got := len(again.events.ofType(protocol.EventSessionProcessExited)); got != 1 {
		t.Errorf("the report was journaled %d times", got)
	}
	ledger, err = os.ReadFile(filepath.Join(r.host.paths.Dir, "launches.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ledger), `"pending_exit"`) {
		t.Errorf("the journaled report stays in launches.json:\n%s", ledger)
	}
}

// A CLI that dies while its launch is still in the start watch is reported once, by the watch, as exited_at_start:
// the upkeep, which looks far more often here, leaves the lane alone until the watch is over, so the launch never
// also gets an exit report and an unrequested-end notice.
func TestACLIThatDiesInItsStartWatchIsReportedOnlyAsALaunchFailure(t *testing.T) {
	r := newRig(t, func(o *rigOptions) {
		o.timing.StartWatch = []time.Duration{1500 * time.Millisecond}
		o.timing.ReapEvery = 50 * time.Millisecond
	})
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	started := r.launched(item)
	if err := syscall.Kill(started.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
	if failed.Code != protocol.LaunchExitedAtStart || failed.LaunchID != item.LaunchID {
		t.Errorf("session.launch_failed = %+v", failed)
	}
	time.Sleep(500 * time.Millisecond) // many upkeeps after the watch
	if got := r.events.ofType(protocol.EventSessionProcessExited); len(got) != 0 {
		t.Errorf("a launch that failed at start was also reported as an exit: %+v", got)
	}
}

// A stop carries the lane's current generation, which a /clear raised above the launch's. While it runs, the upkeep
// leaves the lane alone all the same: the process that dies under the stop is the stop's to report. Once no stop
// runs, the upkeep reports the exit.
func TestAStopAfterAClearIsNotTakenForAnUnrequestedEnd(t *testing.T) {
	r := newRig(t, fastStart(), func(o *rigOptions) { o.timing.ReapEvery = 50 * time.Millisecond })
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	started := r.launched(item)
	r.waitStartWatch(item)

	release := r.handler.HoldStop(item.LaneID, item.Generation+1) // the worker ran /clear, and a stop of it runs
	if err := syscall.Kill(started.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the pane to die", func() bool {
		pane, err := r.console.Pane(context.Background(), session(item.LaneID))
		return err == nil && pane.Dead
	})
	time.Sleep(300 * time.Millisecond) // several upkeeps
	if got := r.events.ofType(protocol.EventSessionProcessExited); len(got) != 0 {
		t.Fatalf("a lane under a stop was reported as an unrequested end: %+v", got)
	}
	release()
	r.waitEvent(protocol.EventSessionProcessExited, 1)
}

// waitStartWatch waits until a launch's start watch is over, after which the upkeep reports its exit.
func (r *rig) waitStartWatch(item protocol.LaunchItem) {
	r.t.Helper()
	waitFor(r.t, "the start watch to end", func() bool { return !r.handler.InStartWatch(item.LaneID, item.LaunchID) })
}
