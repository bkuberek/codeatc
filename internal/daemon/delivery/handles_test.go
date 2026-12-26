package delivery_test

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/delivery"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

// These tests are about where text for a managed session goes: into the pane of the tmux session whose @lab_lane is
// the lane, found when the text is typed, and not into the target of discovery's row, which can lag a rename by a few
// seconds (terminal.md, "Session naming").

// managedOnTheConsole makes a row a managed session on the console's socket, with the tmux_target it had before a
// rename.
func managedOnTheConsole(socket string) func(*protocol.SessionRow) {
	return func(r *protocol.SessionRow) {
		r.Kind, r.TmuxConsole, r.TmuxSocket, r.TmuxTarget = protocol.KindManaged, true, socket, "lab-old:@1.%1"
		r.Messaging = nil // no messaging socket: the pane is the only route
	}
}

// A message typed into a managed session goes to the pane of the session found by @lab_lane (by its pane ID), with
// one listing of the server, and never to the stale target of the row.
func TestAMessageByTmuxKeysGoesToThePaneFoundByTheLanesOption(t *testing.T) {
	e := newEnv(t)
	s := e.claude("worker", managedOnTheConsole("/tmp/tmux-1000/codeatc"))
	e.panes.listing = []tmux.PaneInfo{
		{Session: "lab-someone-else", SessionID: "$3", PaneID: "%3", Lane: protocol.NewULID()},
		{Session: "lab-old", SessionID: "$4", PaneID: "%4"}, // a session by the old name, of no lane
		{Session: "lab-renamed", SessionID: "$7", PaneID: "%7", Lane: s.lane},
	}
	msg := message(s.lane, "after the rename")
	e.start()
	e.apply(msg)
	eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, "handed_off"); return ok })

	calls := e.panes.all()
	if len(calls) != 2 || calls[0] != "type %7 "+delivery.Wrap(msg) || calls[1] != "keys %7 Enter" {
		t.Fatalf("the pane was given %q", calls)
	}
	if n := e.panes.listed(); n != 1 {
		t.Errorf("the server was listed %d times for one delivery", n)
	}
	if r, _ := e.report(msg.ID, "handed_off"); r.DeliveredVia != protocol.ViaTmuxKeys {
		t.Errorf("the route recorded = %q", r.DeliveredVia)
	}
}

// A session that works is not listed for: a message waits for it without a tmux call, and the listing happens when
// it goes idle.
func TestAMessageForABusyManagedSessionCostsNoTmuxCall(t *testing.T) {
	e := newEnv(t)
	s := e.claude("worker", managedOnTheConsole("/tmp/tmux-1000/codeatc"), func(r *protocol.SessionRow) { r.State = protocol.StateWorking })
	e.panes.listing = []tmux.PaneInfo{{Session: "lab-renamed", SessionID: "$7", PaneID: "%7", Lane: s.lane}}
	msg := message(s.lane, "when you are free")
	e.start()
	e.apply(msg)
	eventually(t, "at_worker", func() bool { _, ok := e.report(msg.ID, "at_worker"); return ok })
	time.Sleep(60 * time.Millisecond)
	if n := e.panes.listed(); n != 0 || len(e.panes.all()) != 0 {
		t.Fatalf("a busy session cost %d listings and %q", n, e.panes.all())
	}
	e.source.change(s.lane, func(r *protocol.SessionRow) { r.State = protocol.StateIdle })
	eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, "handed_off"); return ok })
	if n := e.panes.listed(); n != 1 {
		t.Errorf("the server was listed %d times", n)
	}
}

// A managed session whose lane has no pane on the server (it ended) is not typed into at the row's stale target, even
// if a session of that name exists: the message waits and is refused as undeliverable.
func TestAMessageForAManagedSessionWithNoPaneIsNeverTypedAtTheStaleTarget(t *testing.T) {
	e := newEnv(t)
	s := e.claude("worker", managedOnTheConsole("/tmp/tmux-1000/codeatc"))
	e.panes.listing = []tmux.PaneInfo{{Session: "lab-old", SessionID: "$4", PaneID: "%4", Lane: protocol.NewULID()}}
	msg := message(s.lane, "nobody home")
	e.start()
	e.apply(msg)
	eventually(t, "refused", func() bool {
		r, ok := e.report(msg.ID, "refused")
		return ok && r.Reason == protocol.ReasonUndeliverable
	})
	if got := e.panes.all(); len(got) != 0 {
		t.Fatalf("text was typed into %q", got)
	}
}

// An observed session on the console's socket has no @lab_lane and is typed into at the target of its row, with no
// listing; so is any session on another socket.
func TestAnObservedSessionIsTypedIntoAtTheTargetOfItsRow(t *testing.T) {
	for name, mutate := range map[string]func(*protocol.SessionRow){
		"observed on the console's socket": func(r *protocol.SessionRow) {
			r.Kind, r.TmuxConsole, r.TmuxSocket, r.TmuxTarget = protocol.KindObserved, true, "/tmp/tmux-1000/codeatc", "byhand:@1.%1"
			r.Messaging = nil
		},
		"on another socket": func(r *protocol.SessionRow) {
			r.Kind, r.TmuxConsole, r.TmuxSocket, r.TmuxTarget = protocol.KindObserved, false, "/tmp/tmux-1000/default", "byhand:@1.%1"
			r.Messaging = nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			s := e.claude("worker", mutate)
			msg := message(s.lane, "to the owner's own session")
			e.start()
			e.apply(msg)
			eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, "handed_off"); return ok })
			if calls := e.panes.all(); len(calls) != 2 || calls[0] != "type byhand:@1.%1 "+delivery.Wrap(msg) || calls[1] != "keys byhand:@1.%1 Enter" {
				t.Fatalf("the pane was given %q", calls)
			}
			if n := e.panes.listed(); n != 0 {
				t.Errorf("the server was listed %d times", n)
			}
		})
	}
}

// A coordinator's pending command is typed into the pane found by @lab_lane too, the text and then Enter (both by
// the pane's ID, so a rename between them changes nothing).
func TestAPendingCommandGoesToThePaneFoundByTheLanesOption(t *testing.T) {
	e := newEnv(t)
	s := e.claude("worker", managedOnTheConsole("/tmp/tmux-1000/codeatc"))
	e.panes.listing = []tmux.PaneInfo{{Session: "lab-renamed", SessionID: "$7", PaneID: "%7", Lane: s.lane}}
	e.start()
	cmd := command(s.lane, "/compact keep the plan", time.Now().Add(time.Hour))
	e.applyAll(nil, cmd)
	eventually(t, "the command's report", func() bool { return len(e.typedReports()) == 1 })
	if got := joinedCommandCalls(e.panes.all()); len(got) != 2 || got[0] != "type %7 /compact keep the plan" || got[1] != "keys %7 Enter" {
		t.Fatalf("typed %q", got)
	}
}

// realConsoleSocket starts a tmux server of the test's own, with a session that runs cat, carries @lab_lane, and has
// been renamed since the row of discovery was written. It returns the socket's path.
func realConsoleSocket(t *testing.T, e *env, lane string) (tmuxBin, socket string, run func(args ...string) string) {
	t.Helper()
	bin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux is not installed: this test runs against real tmux")
	}
	socket = filepath.Join(e.dir, "console.sock")
	run = func(args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, append([]string{"-u", "-f", "/dev/null", "-S", socket}, args...)...)
		cmd.Env = append(cmd.Environ(), "TMUX=", "TMUX_PANE=")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// Two sessions, so a wrong target would have somewhere else to go: the one by the old name holds another lane.
	tmuxtest.Own(t, socket)
	run("new-session", "-d", "-s", "lab-old", "-x", "250", "-y", "50", "sh", "-c", "printf '❯ '; exec cat", ";", "set-option", "-t", "=lab-old:", tmux.OptionLane, lane)
	run("new-session", "-d", "-s", "lab-bystander", "-x", "250", "-y", "50", "sh", "-c", "printf '❯ '; exec cat", ";", "set-option", "-t", "=lab-bystander:", tmux.OptionLane, protocol.NewULID())

	run("rename-session", "-t", "=lab-old", "lab-renamed")
	// What discovery's row still says: the session was called lab-old, and now another session of another lane
	// has that name.
	run("rename-session", "-t", "=lab-bystander", "lab-old")
	return bin, socket, run
}

// Message delivery by typing into the pane reaches a managed session right after a rename, in real tmux, and
// does not type into the session that now holds the old name.
func TestAMessageByTmuxKeysReachesTheRenamedSessionInRealTmux(t *testing.T) {
	e := newEnv(t)
	lane := protocol.NewULID()
	bin, socket, run := realConsoleSocket(t, e, lane)
	e.d = delivery.New(delivery.Config{
		Home: e.home, Logger: e.host.log, Timing: daemon.Timing{Scale: scale}, Queue: e.queue.run,
		Lookup: func(name string) (string, bool) { return bin, name == "tmux" },
	})
	// The row's lane is the one the session carries.
	e.claude("worker", managedOnTheConsole(socket), func(r *protocol.SessionRow) { r.LaneID = protocol.NullString(lane) })

	msg := message(lane, "ping after the rename")
	e.start()
	e.apply(msg)
	eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, "handed_off"); return ok })
	eventually(t, "the message in the renamed session's pane", func() bool {
		return strings.Contains(run("capture-pane", "-p", "-t", "=lab-renamed:"), "ping after the rename")
	})
	if got := run("capture-pane", "-p", "-t", "=lab-old:"); strings.Contains(got, "ping after the rename") {
		t.Errorf("the message was typed into the session that holds the old name:\n%s", got)
	}
}

// A pending command reaches a managed session right after a rename, in real tmux: the text and then Enter, into the
// pane of the lane's session and not into the session that now holds the old name.
func TestAPendingCommandReachesTheRenamedSessionInRealTmux(t *testing.T) {
	e := newEnv(t)
	lane := protocol.NewULID()
	bin, socket, run := realConsoleSocket(t, e, lane)
	run("respawn-pane", "-k", "-t", "=lab-renamed:", "sh", "-c", "printf '❯ '; while IFS= read -r line; do printf '\033[2J\033[Hsubmitted: %s\n❯ ' \"$line\"; done")
	e.d = delivery.New(delivery.Config{
		Home: e.home, Logger: e.host.log, Timing: daemon.Timing{Scale: scale}, Queue: e.queue.run,
		Lookup: func(name string) (string, bool) { return bin, name == "tmux" },
	})
	e.claude("worker", managedOnTheConsole(socket), func(r *protocol.SessionRow) { r.LaneID = protocol.NullString(lane) })

	e.start()
	e.applyAll(nil, command(lane, "/compact keep the plan", time.Now().Add(time.Hour)))
	eventually(t, "the command's report", func() bool { return len(e.typedReports()) == 1 })
	eventually(t, "the command and its echo in the renamed session's pane", func() bool {
		// A fresh empty prompt follows the submitted command.
		return strings.Contains(run("capture-pane", "-p", "-t", "=lab-renamed:"), "submitted: /compact keep the plan")
	})
	if got := run("capture-pane", "-p", "-t", "=lab-old:"); strings.Contains(got, "/compact") {
		t.Errorf("the command was typed into the session that holds the old name:\n%s", got)
	}
}
