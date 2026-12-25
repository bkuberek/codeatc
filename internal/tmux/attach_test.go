package tmux_test

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/bkuberek/codeatc/internal/tmux"
)

// attached is a tmux client running on a PTY, as atcd runs one for a browser.
type attached struct {
	ptmx   *os.File
	cancel context.CancelFunc
	done   chan error
}

// attach starts a client for a session of the console on a PTY of 100 by 30, and drains what it draws so the
// client never blocks on a full PTY.
func attach(t *testing.T, console *tmux.Console, name string, readOnly bool) *attached {
	t.Helper()
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Fatalf("open a PTY: %v", err)
	}
	if err := pty.Setsize(ptmx, &pty.Winsize{Rows: 30, Cols: 100}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	a := &attached{ptmx: ptmx, cancel: cancel, done: make(chan error, 1)}
	go func() {
		a.done <- console.Attach(ctx, name, readOnly, tmux.Terminal{TTY: tty})
		_ = tty.Close()
	}()
	go func() { _, _ = io.Copy(io.Discard, ptmx) }()
	t.Cleanup(func() {
		cancel()
		_ = ptmx.Close()
	})
	return a
}

func (a *attached) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-a.done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the client did not end")
		return nil
	}
}

func (a *attached) send(t *testing.T, s string) {
	t.Helper()
	if _, err := io.WriteString(a.ptmx, s); err != nil {
		t.Fatal(err)
	}
}

// A browser's client is a real tmux client of the session: it counts as a viewer, its keystrokes reach the pane,
// and ending it leaves the session and its process running.
func TestAnAttachedClientTypesIntoThePaneAndLeavesItRunning(t *testing.T) {
	console := newConsole(t)
	ctx := t.Context()
	opened, err := console.Open(ctx, tmux.PaneSpec{Name: "lab-attach", Dir: t.TempDir(), Command: shell(`while read x; do echo "got:[$x]"; done`)})
	if err != nil {
		t.Fatal(err)
	}
	client := attach(t, console, "lab-attach", false)
	waitFor(t, "one client", func() bool {
		n, err := console.Clients(ctx, "lab-attach")
		return err == nil && n == 1
	})
	client.send(t, "from the browser\r")
	waitFor(t, "the typed line in the pane", func() bool { return screenHas(ctx, console, "lab-attach", "got:[from the browser]") })

	// A closed tab ends the context: SIGTERM to the client, and the session goes on.
	client.cancel()
	if err := client.wait(t); !errors.Is(err, context.Canceled) {
		t.Errorf("attach ended with %v, want the context's error", err)
	}
	waitFor(t, "no clients", func() bool {
		n, err := console.Clients(ctx, "lab-attach")
		return err == nil && n == 0
	})
	pane, err := console.Pane(ctx, "lab-attach")
	if err != nil || pane.Dead || pane.PID != opened.PID {
		t.Errorf("the pane after the detach: %+v, %v", pane, err)
	}
}

// The tmux detach key ends the client with no error, as the browser's Ctrl-b d does.
func TestTheDetachKeyEndsTheClientCleanly(t *testing.T) {
	console := newConsole(t)
	if _, err := console.Open(t.Context(), tmux.PaneSpec{Name: "lab-detach", Dir: t.TempDir(), Command: shell("exec sleep 60")}); err != nil {
		t.Fatal(err)
	}
	client := attach(t, console, "lab-detach", false)
	waitFor(t, "one client", func() bool {
		n, _ := console.Clients(t.Context(), "lab-detach")
		return n == 1
	})
	// Client registration can precede terminal readiness. Observe tmux accepting
	// the prefix before sending its detach binding; retry a prefix lost in setup.
	waitFor(t, "the client to accept its prefix", func() bool {
		out, err := exec.CommandContext(t.Context(), "tmux", "-L", console.SocketName(), "list-clients", "-t", "=lab-detach:", "-F", "#{client_prefix}").Output()
		if err == nil && strings.TrimSpace(string(out)) == "1" {
			return true
		}
		client.send(t, "\x02")
		return false
	})
	client.send(t, "d")
	if err := client.wait(t); err != nil {
		t.Errorf("the detach key ended the client with %v", err)
	}
}

// Several viewers each get a client of their own, and a read-only client ignores what it is typed.
func TestSeveralViewersAndAReadOnlyOne(t *testing.T) {
	console := newConsole(t)
	ctx := t.Context()
	if _, err := console.Open(ctx, tmux.PaneSpec{Name: "lab-view", Dir: t.TempDir(), Command: shell(`while read x; do echo "got:[$x]"; done`)}); err != nil {
		t.Fatal(err)
	}
	writer := attach(t, console, "lab-view", false)
	reader := attach(t, console, "lab-view", true)
	waitFor(t, "two clients", func() bool {
		n, err := console.Clients(ctx, "lab-view")
		return err == nil && n == 2
	})
	reader.send(t, "ignored\r")
	writer.send(t, "allowed\r")
	waitFor(t, "the writer's line", func() bool { return screenHas(ctx, console, "lab-view", "got:[allowed]") })
	if screenHas(ctx, console, "lab-view", "ignored") {
		t.Error("a read-only client typed into the pane")
	}
	reader.cancel()
	_ = reader.wait(t)
	waitFor(t, "one client", func() bool {
		n, _ := console.Clients(ctx, "lab-view")
		return n == 1
	})
}

func TestAttachToAMissingSessionIsNotFound(t *testing.T) {
	console := newConsole(t)
	if _, err := console.Open(t.Context(), tmux.PaneSpec{Name: "lab-here", Dir: t.TempDir(), Command: shell("exec sleep 60")}); err != nil {
		t.Fatal(err)
	}
	client := attach(t, console, "lab-nowhere", false)
	if err := client.wait(t); !errors.Is(err, tmux.ErrNotFound) {
		t.Errorf("attach to a session that is not there: %v", err)
	}
}

// With no PTY, plain streams are used, and tmux refuses a client that has no terminal, with its own words.
func TestAttachWithPlainStreamsIsRefusedByTmux(t *testing.T) {
	console := newConsole(t)
	if _, err := console.Open(t.Context(), tmux.PaneSpec{Name: "lab-plain", Dir: t.TempDir(), Command: shell("exec sleep 60")}); err != nil {
		t.Fatal(err)
	}
	if err := console.Attach(t.Context(), "lab-plain", false, tmux.Terminal{Stdin: nil, Stdout: io.Discard}); err == nil {
		t.Error("a client with no terminal was attached")
	}
	if _, err := console.AttachCommand(t.Context(), "bad:name", false); err == nil {
		t.Error("an attach command was built for a name tmux would not keep")
	}
}

// The command a caller starts with its own PTY is the spec's: private server flags, exact target, read-only flag.
func TestAttachCommandIsTheSpecsClient(t *testing.T) {
	console := newConsole(t)
	cmd, err := console.AttachCommand(t.Context(), "lab-x", true)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-u", "-f", os.DevNull, "-L", console.SocketName(), "attach-session", "-r", "-t", "=lab-x:"}
	if got := cmd.Args[1:]; len(got) != len(want) {
		t.Fatalf("args %v, want %v", got, want)
	} else {
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("args %v, want %v", got, want)
				break
			}
		}
	}
	env := map[string]bool{}
	for _, entry := range cmd.Env {
		env[entry] = true
	}
	if !env["TERM=xterm-256color"] {
		t.Error("the client's TERM is not xterm-256color")
	}
}
