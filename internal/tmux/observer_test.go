package tmux_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/tmux"
)

// observerOf returns the restricted adapter for the server of a console, addressed by its full socket path as
// atcd addresses every other server, once the console has a session so that the server runs.
func observerOf(t *testing.T, console *tmux.Console) *tmux.Observer {
	t.Helper()
	path, err := console.SocketPath(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	observer, err := tmux.NewObserver(path, tmux.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return observer
}

// What atcd may do on a server that is the owner's: list, read, count clients, type confirmed input, attach.
func TestTheObserverReadsAndTypesIntoAnotherServersPanes(t *testing.T) {
	console := newConsole(t)
	ctx := t.Context()
	if _, err := console.Open(ctx, tmux.PaneSpec{Name: "two words", Dir: t.TempDir(), Command: shell(`echo spaced; exec sleep 60`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := console.Open(ctx, tmux.PaneSpec{Name: "owner", Dir: t.TempDir(), Command: shell(`while read x; do echo "got:[$x]"; done`)}); err != nil {
		t.Fatal(err)
	}
	observer := observerOf(t, console)
	if !filepath.IsAbs(observer.SocketPath()) {
		t.Errorf("socket path %q", observer.SocketPath())
	}

	sessions, err := observer.ListSessions(ctx)
	if err != nil || len(sessions) == 0 {
		t.Fatalf("sessions %+v, %v", sessions, err)
	}
	panes, err := observer.ListPanes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var owner, spaced tmux.PaneInfo
	for _, pane := range panes {
		switch pane.Session {
		case "owner":
			owner = pane
		case "two words":
			spaced = pane
		}
	}
	if owner.PaneID == "" || owner.Dead || spaced.PaneID == "" {
		t.Fatalf("panes %+v", panes)
	}
	// A session whose name holds a space is one argument, and is read as it is named.
	waitFor(t, "the spaced session's screen", func() bool {
		screen, err := observer.Capture(ctx, spaced.Target())
		return err == nil && strings.Contains(screen, "spaced")
	})

	if err := observer.Type(ctx, owner.Target(), "typed by the owner via the console;"); err != nil {
		t.Fatal(err)
	}
	if err := observer.Keys(ctx, owner.Target(), "Enter"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the typed line", func() bool {
		screen, err := observer.Capture(ctx, owner.Target())
		return err == nil && strings.Contains(screen, "got:[typed by the owner via the console;]")
	})
	// The pane's own ID names it too, whatever its session is called.
	if screen, err := observer.Screen(ctx, owner.PaneID); err != nil || !strings.Contains(screen, "got:[typed") {
		t.Errorf("screen by pane ID: %q, %v", screen, err)
	}
	if h, err := observer.History(ctx, owner.Target(), 5); err != nil || h.Limit == 0 {
		t.Errorf("history %+v, %v", h, err)
	}
	if n, err := observer.Clients(ctx, "owner"); err != nil || n != 0 {
		t.Errorf("clients %d, %v", n, err)
	}
	// An observed pane cannot take a paste, so a text too long to type is refused.
	if err := observer.Type(ctx, owner.Target(), strings.Repeat("x", tmux.MaxSendKeysText+1)); !errors.Is(err, tmux.ErrTextTooLong) {
		t.Errorf("a text over the limit: %v", err)
	}
	if err := observer.Type(ctx, owner.Target(), strings.Repeat("y", tmux.MaxSendKeysText)); err != nil {
		t.Errorf("a text at the limit: %v", err)
	}
}

// Whatever a caller asks, the observer runs no command outside the spec's list, and a server it asked about is
// left as it was.
func TestTheObserverNeverRunsAWriteCommand(t *testing.T) {
	console := newConsole(t)
	ctx := t.Context()
	if _, err := console.Open(ctx, tmux.PaneSpec{Name: "owner", Dir: t.TempDir(), Command: shell("exec sleep 60")}); err != nil {
		t.Fatal(err)
	}
	observer := observerOf(t, console)
	forbidden := [][]string{
		{"kill-server"}, {"kill-session", "-t", "owner"}, {"kill-pane"}, {"new-session", "-d"}, {"start-server"},
		{"set-option", "-g", "status", "on"}, {"load-buffer", "-"}, {"paste-buffer"}, {"rename-session", "x"},
		{"run-shell", "true"}, {"source-file", "/dev/null"}, {"if-shell", "true", "kill-server"}, {"send-prefix"},
		// A chain is checked command by command.
		{"list-sessions", ";", "kill-server"}, {"display-message", "-p", "x", ";", "run-shell", "true"},
		{"send-keys", "-t", "owner", "x", ";", "kill-server"},
		{}, {";"}, {"", "x"},
	}
	for _, args := range forbidden {
		if _, err := tmux.RunOnObserver(ctx, observer, args...); !errors.Is(err, tmux.ErrForbidden) {
			t.Errorf("%q: %v", args, err)
		}
	}
	// Data that looks like a command is data: it follows the command that takes it.
	if err := observer.Type(ctx, "owner:", "kill-server"); err != nil {
		t.Errorf("typing the text kill-server: %v", err)
	}
	sessions, err := console.ListSessions(ctx)
	if err != nil || len(sessions) != 1 || sessions[0].Name != "owner" {
		t.Errorf("the server after every attempt: %+v, %v", sessions, err)
	}
}

func TestTheObserverStartsNoServerAndNeedsAFullPath(t *testing.T) {
	requireTmux(t)
	for _, bad := range []string{"", "relative/sock", "default"} {
		if _, err := tmux.NewObserver(bad, tmux.Options{}); err == nil {
			t.Errorf("socket %q accepted", bad)
		}
	}
	missing := filepath.Join(t.TempDir(), "nobody-home")
	observer, err := tmux.NewObserver(missing, tmux.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := observer.ListSessions(t.Context()); !errors.Is(err, tmux.ErrNotFound) {
		t.Errorf("a socket nobody serves: %v", err)
	}
	if _, err := observer.ListPanes(t.Context()); !errors.Is(err, tmux.ErrNotFound) {
		t.Errorf("a socket nobody serves: %v", err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Errorf("reading a socket created it: %v", err)
	}
}

func TestTargetsAreChecked(t *testing.T) {
	console := newConsole(t)
	ctx := t.Context()
	if _, err := console.Open(ctx, tmux.PaneSpec{Name: "owner", Dir: t.TempDir(), Command: shell("exec sleep 60")}); err != nil {
		t.Fatal(err)
	}
	observer := observerOf(t, console)
	for _, tgt := range []string{"", "-t", "a;b", "a\nb", "x\x00"} {
		if _, err := observer.Capture(ctx, tgt); err == nil || errors.Is(err, tmux.ErrNotFound) {
			t.Errorf("target %q: %v", tgt, err)
		}
		if err := observer.Keys(ctx, tgt, "Enter"); err == nil {
			t.Errorf("keys to target %q", tgt)
		}
	}
	if _, err := observer.Clients(ctx, "a:b"); err == nil {
		t.Error("clients of a session name tmux would not keep")
	}
}

// An attach to an observed session uses the owner's own socket and no flag of the console's.
func TestObserverAttachCommandUsesTheOwnersSocket(t *testing.T) {
	console := newConsole(t)
	if _, err := console.Open(t.Context(), tmux.PaneSpec{Name: "owner", Dir: t.TempDir(), Command: shell("exec sleep 60")}); err != nil {
		t.Fatal(err)
	}
	observer := observerOf(t, console)
	cmd, err := observer.AttachCommand(t.Context(), "owner", false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-u", "-S", observer.SocketPath(), "attach-session", "-t", "=owner:"}
	if strings.Join(cmd.Args[1:], " ") != strings.Join(want, " ") {
		t.Errorf("args %v, want %v", cmd.Args[1:], want)
	}
}
