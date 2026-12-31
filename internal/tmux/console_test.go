package tmux_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/tmux"
)

// These tests run against real tmux, on a disposable server named lab-test-<random> that the test kills when it ends,
// in a directory of the test's own.

func TestOpenStartsASessionWithItsOptionsAndPane(t *testing.T) {
	console := newConsole(t)
	dir := t.TempDir()
	pane, err := console.Open(t.Context(), tmux.PaneSpec{
		Name: "lab-01jf2sess10n00000000000000", Window: "claude", Dir: dir,
		Command: shell("pwd; echo ready; exec sleep 60"),
		Options: []tmux.Option{
			{Key: tmux.OptionLane, Value: "01JF2SESS10N00000000000000"},
			{Key: tmux.OptionLaunch, Value: "01JF6SPAWN0000000000000000"},
			{Key: tmux.OptionGeneration, Value: "2"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if pane.PID < 2 {
		t.Fatalf("pane %+v", pane)
	}
	waitFor(t, "the pane to print", func() bool { return screenHas(t.Context(), console, pane.Name, "ready") })

	read, err := console.Pane(t.Context(), pane.Name)
	if err != nil || read.Dead || read.PID != pane.PID {
		t.Errorf("pane read as %+v, %v; want alive with pid %d", read, err, pane.PID)
	}

	panes, err := console.ListPanes(t.Context())
	if err != nil || len(panes) != 1 {
		t.Fatalf("list-panes: %+v, %v", panes, err)
	}
	got := panes[0]
	wantDir, _ := filepath.EvalSymlinks(dir)
	if got.Session != pane.Name || got.PID != pane.PID || got.Dead {
		t.Errorf("pane info %+v", got)
	}
	waitFor(t, "the pane's working directory", func() bool {
		current, err := console.ListPanes(t.Context())
		if err != nil || len(current) != 1 {
			return false
		}
		gotDir, _ := filepath.EvalSymlinks(current[0].CurrentPath)
		return gotDir == wantDir
	})
	if got.Lane != "01JF2SESS10N00000000000000" || got.Launch != "01JF6SPAWN0000000000000000" || got.Generation != "2" {
		t.Errorf("session options of the pane: lane %q launch %q generation %q", got.Lane, got.Launch, got.Generation)
	}
	if want := got.Session + ":" + got.WindowID + "." + got.PaneID; got.Target() != want || !strings.HasPrefix(got.WindowID, "@") || !strings.HasPrefix(got.PaneID, "%") {
		t.Errorf("target %q, want %q", got.Target(), want)
	}

	sessions, err := console.ListSessions(t.Context())
	if err != nil || len(sessions) != 1 || sessions[0].Name != pane.Name || sessions[0].Windows != 1 || sessions[0].Attached != 0 || sessions[0].Lane != got.Lane {
		t.Errorf("list-sessions: %+v, %v", sessions, err)
	}
	for key, want := range map[string]string{tmux.OptionLane: "01JF2SESS10N00000000000000", tmux.OptionLaunch: "01JF6SPAWN0000000000000000", tmux.OptionGeneration: "2", "@lab_unset": ""} {
		if value, err := console.SessionOption(t.Context(), pane.Name, key); err != nil || value != want {
			t.Errorf("option %s is %q, %v; want %q", key, value, err, want)
		}
	}
	path, err := console.SocketPath(t.Context())
	if err != nil || !strings.HasSuffix(path, "/"+console.SocketName()) || !filepath.IsAbs(path) {
		t.Errorf("socket path %q, %v", path, err)
	}
}

// The server is configured in the call that creates its first session, as terminal.md lists.
func TestOpenConfiguresTheServer(t *testing.T) {
	console := newConsole(t)
	if _, err := console.Open(t.Context(), tmux.PaneSpec{Name: "lab-conf", Window: "codex", Dir: t.TempDir(), Command: shell("exec sleep 60")}); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"status": "off", "history-limit": "50000", "mouse": "on", "default-terminal": "screen-256color", "window-size": "latest",
	}
	for option, value := range want {
		got, err := tmux.RunOnConsole(t.Context(), console, "show-options", "-gv", option)
		if err != nil || strings.TrimSpace(got) != value {
			t.Errorf("global option %s is %q, %v; want %q", option, got, err, value)
		}
	}
	if got, err := tmux.RunOnConsole(t.Context(), console, "show-options", "-wgv", "remain-on-exit"); err != nil || strings.TrimSpace(got) != "on" {
		t.Errorf("remain-on-exit is %q, %v", got, err)
	}
	// One window, named for the provider, at the default size.
	got, err := tmux.RunOnConsole(t.Context(), console, "list-windows", "-t", "=lab-conf:", "-F", "#{window_name} #{window_width}x#{window_height}")
	if err != nil || strings.TrimSpace(got) != "codex 200x50" {
		t.Errorf("window %q, %v", got, err)
	}
}

// A retry of the same launch uses the same name, and tmux refuses a second session with it.
func TestOpenRefusesADuplicateName(t *testing.T) {
	console := newConsole(t)
	spec := tmux.PaneSpec{Name: "lab-dup", Command: shell("exec sleep 60"), Dir: t.TempDir()}
	if _, err := console.Open(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	_, err := console.Open(t.Context(), spec)
	if err == nil || errors.Is(err, tmux.ErrNotFound) || !strings.Contains(err.Error(), "duplicate session") {
		t.Errorf("a second session of the same name: %v", err)
	}
}

func TestOpenRefusesWhatTmuxWouldChange(t *testing.T) {
	console := newConsole(t)
	tests := []struct {
		name string
		spec tmux.PaneSpec
	}{
		{"one word", tmux.PaneSpec{Name: "lab-a", Command: []string{"/bin/true"}}},
		{"no name", tmux.PaneSpec{Command: shell("true")}},
		{"colon in name", tmux.PaneSpec{Name: "atc:a", Command: shell("true")}},
		{"period in name", tmux.PaneSpec{Name: "lab.a", Command: shell("true")}},
		{"leading hyphen", tmux.PaneSpec{Name: "-lab", Command: shell("true")}},
		{"option without @", tmux.PaneSpec{Name: "lab-a", Command: shell("true"), Options: []tmux.Option{{Key: "lane", Value: "x"}}}},
		{"option with space", tmux.PaneSpec{Name: "lab-a", Command: shell("true"), Options: []tmux.Option{{Key: "@a b", Value: "x"}}}},
	}
	for _, tt := range tests {
		if _, err := console.Open(t.Context(), tt.spec); err == nil {
			t.Errorf("%s: opened", tt.name)
		}
	}
	// None of them started a server.
	if _, err := console.ListSessions(t.Context()); !errors.Is(err, tmux.ErrNotFound) {
		t.Errorf("a refused open left a server behind: %v", err)
	}
}

// tmux reads an argument that ends in a semicolon as the end of a command, and Open puts commands after the
// session's own, so each argument must reach the program as it was written.
func TestOpenPassesArgumentsWithSemicolonsIntact(t *testing.T) {
	console := newConsole(t)
	script := `printf '[%s]' "$@"; echo; exec sleep 60`
	words := []string{"/bin/sh", "-c", script, "sh", "ends;", ";", "mid;dle", `back\;`, "-x", "plain", "two words", "ünï"}
	if _, err := console.Open(t.Context(), tmux.PaneSpec{
		Name: "lab-semi", Dir: t.TempDir(), Command: words,
		Options: []tmux.Option{{Key: "@lab_note", Value: "value;"}},
	}); err != nil {
		t.Fatal(err)
	}
	want := `[ends;][;][mid;dle][back\;][-x][plain][two words][ünï]`
	waitFor(t, "the program's report of its arguments", func() bool { return screenHas(t.Context(), console, "lab-semi", want) })
	if value, err := console.SessionOption(t.Context(), "lab-semi", "@lab_note"); err != nil || value != "value;" {
		t.Errorf("option value %q, %v", value, err)
	}
}

// A pane that ends stays, and says how it ended, whether it exited or was killed.
func TestADeadPaneReadsHowItsProcessEnded(t *testing.T) {
	console := newConsole(t)
	tests := []struct {
		name   string
		script string
		exit   tmux.ExitStatus
	}{
		{"code 7", "exit 7", tmux.ExitStatus{Code: 7}},
		{"clean", "exit 0", tmux.ExitStatus{}},
		{"killed", "kill -9 $$", tmux.ExitStatus{Signal: tmux.SignalKill}},
		{"terminated", "kill -TERM $$", tmux.ExitStatus{Signal: tmux.SignalTerminate}},
	}
	for _, tt := range tests {
		name := "lab-dead-" + strings.ReplaceAll(tt.name, " ", "-")
		if _, err := console.Open(t.Context(), tmux.PaneSpec{Name: name, Dir: t.TempDir(), Command: shell("echo last words; " + tt.script)}); err != nil {
			t.Fatal(err)
		}
		var pane tmux.Pane
		waitFor(t, tt.name+" to end", func() bool {
			var err error
			pane, err = console.Pane(t.Context(), name)
			return err == nil && pane.Dead
		})
		if pane.Exit != tt.exit {
			t.Errorf("%s: exit %+v, want %+v", tt.name, pane.Exit, tt.exit)
		}
		// remain-on-exit keeps the last output for the owner to read, on the screen or above it in the history.
		if tail, err := console.Tail(t.Context(), name, 40); err != nil || !strings.Contains(tail, "last words") {
			t.Errorf("%s: the dead pane lost its output: %q, %v", tt.name, tail, err)
		}
		// The screen itself stays as it was, with no "Pane is dead" line over it (tmux 3.8's default).
		if !screenHas(t.Context(), console, name, "last words") {
			t.Errorf("%s: the dead pane's screen changed", tt.name)
		}
	}
}

func TestSignalReachesTheProcessOfTheRecordedPane(t *testing.T) {
	console := newConsole(t)
	if _, err := console.Open(t.Context(), tmux.PaneSpec{Name: "lab-sig", Dir: t.TempDir(), Command: shell("exec sleep 60")}); err != nil {
		t.Fatal(err)
	}
	if err := console.Signal(t.Context(), "lab-sig", tmux.SignalTerminate); err != nil {
		t.Fatal(err)
	}
	var pane tmux.Pane
	waitFor(t, "the process to end", func() bool {
		var err error
		pane, err = console.Pane(t.Context(), "lab-sig")
		return err == nil && pane.Dead
	})
	if pane.Exit.Signal != tmux.SignalTerminate {
		t.Errorf("exit %+v, want SIGTERM", pane.Exit)
	}
	// A dead pane holds nothing to signal, because its PID may name another process now.
	if err := console.Signal(t.Context(), "lab-sig", tmux.SignalKill); err != nil {
		t.Errorf("signal to a dead pane: %v", err)
	}
	if err := console.Signal(t.Context(), "lab-sig", tmux.Signal("SIGHUP")); err == nil {
		t.Error("a signal outside the set was sent")
	}
	if err := console.Signal(t.Context(), "lab-none", tmux.SignalTerminate); !errors.Is(err, tmux.ErrNotFound) {
		t.Errorf("signal to a missing pane: %v", err)
	}
}

func TestMissingSessionsAndServersAreNotFound(t *testing.T) {
	console := newConsole(t)
	ctx := t.Context()
	if _, err := console.Pane(ctx, "lab-none"); !errors.Is(err, tmux.ErrNotFound) {
		t.Errorf("pane of a server that is not running: %v", err)
	}
	if err := console.Close(ctx, "lab-none"); err != nil {
		t.Errorf("close of a missing session: %v", err)
	}
	if err := console.KillServer(ctx); err != nil {
		t.Errorf("kill of a server that is not running: %v", err)
	}
	if _, err := console.Open(ctx, tmux.PaneSpec{Name: "lab-one", Dir: t.TempDir(), Command: shell("exec sleep 60")}); err != nil {
		t.Fatal(err)
	}
	if _, err := console.Pane(ctx, "lab-on"); !errors.Is(err, tmux.ErrNotFound) {
		t.Errorf("a prefix of a name matched a session: %v", err)
	}
	if _, err := console.Capture(ctx, "lab-none"); !errors.Is(err, tmux.ErrNotFound) {
		t.Errorf("capture of a missing session: %v", err)
	}
	if _, err := console.Clients(ctx, "lab-none"); !errors.Is(err, tmux.ErrNotFound) {
		t.Errorf("clients of a missing session: %v", err)
	}
	if err := console.Keys(ctx, "lab-none", "Enter"); !errors.Is(err, tmux.ErrNotFound) {
		t.Errorf("keys to a missing session: %v", err)
	}
	// Closing the last session takes the server with it, which leaves no process behind.
	if err := console.Close(ctx, "lab-one"); err != nil {
		t.Fatal(err)
	}
	if err := console.Close(ctx, "lab-one"); err != nil {
		t.Errorf("a second close: %v", err)
	}
	waitFor(t, "the server to leave with its last session", func() bool {
		_, err := console.ListPanes(ctx)
		return errors.Is(err, tmux.ErrNotFound)
	})
}

// A restart of atcd drops its adapter and builds another, and the sessions it left are still there.
func TestSessionsOutliveTheAdapter(t *testing.T) {
	console := newConsole(t)
	opened, err := console.Open(t.Context(), tmux.PaneSpec{Name: "lab-keep", Dir: t.TempDir(), Command: shell("exec sleep 60")})
	if err != nil {
		t.Fatal(err)
	}
	again, err := tmux.NewConsole(tmux.Options{SocketName: console.SocketName()})
	if err != nil {
		t.Fatal(err)
	}
	pane, err := again.Pane(t.Context(), "lab-keep")
	if err != nil || pane.PID != opened.PID || pane.Dead {
		t.Errorf("the session after a new adapter: %+v, %v", pane, err)
	}
}

func TestTypingAndKeysReachThePane(t *testing.T) {
	console := newConsole(t)
	ctx := t.Context()
	if _, err := console.Open(ctx, tmux.PaneSpec{Name: "lab-type", Dir: t.TempDir(), Command: shell(`while read x; do echo "got:[$x]"; done`)}); err != nil {
		t.Fatal(err)
	}
	send := func(text string) {
		t.Helper()
		if err := console.Type(ctx, "lab-type", text); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		if err := console.Keys(ctx, "lab-type", "Enter"); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct{ typed, want string }{
		{"hello world", "got:[hello world]"},
		{"ends with semicolon;", "got:[ends with semicolon;]"},
		{";", "got:[;]"},
		{"-l --", "got:[-l --]"},
		// A program in the pane would read an escape as a key, so a control character never goes through.
		{"a\x1b[31mb\x03c\r", "got:[a[31mbc]"},
		{"ünïcode ✓", "got:[ünïcode ✓]"},
	}
	for _, tt := range tests {
		send(tt.typed)
		want := tt.want
		waitFor(t, "the pane to answer "+want, func() bool { return screenHas(ctx, console, "lab-type", want) })
	}
	// Named keys and chords, including the key that is a semicolon.
	if err := console.Type(ctx, "lab-type", "abc"); err != nil {
		t.Fatal(err)
	}
	if err := console.Keys(ctx, "lab-type", "C-u", ";", "q", "Enter"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the semicolon key", func() bool { return screenHas(ctx, console, "lab-type", "got:[;q]") })
	if err := console.Keys(ctx, "lab-type"); err == nil {
		t.Error("an empty key list was sent")
	}
}

// Text over the paste threshold goes through a buffer of its own, in one piece, with its line feeds intact, and
// leaves no buffer behind.
func TestALongTextIsPastedWhole(t *testing.T) {
	console := newConsole(t)
	ctx := t.Context()
	out := filepath.Join(t.TempDir(), "pasted.txt")
	if _, err := console.Open(ctx, tmux.PaneSpec{Name: "lab-paste", Dir: t.TempDir(), Command: shell("exec cat > " + out)}); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for i := range 400 {
		lines = append(lines, strings.Repeat("x", 30)+" line "+string(rune('a'+i%26))+" é;")
	}
	text := strings.Join(lines, "\n") + "\n"
	if len(text) <= tmux.PasteThreshold*2 {
		t.Fatalf("test text is only %d bytes", len(text))
	}
	if err := console.Type(ctx, "lab-paste", text); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the pasted text in the file", func() bool {
		got, err := os.ReadFile(out)
		return err == nil && string(got) == text
	})
	// The server holds no leftover buffer.
	if buffers, err := console.Buffers(ctx); err != nil || len(buffers) != 0 {
		t.Errorf("buffers left behind: %v, %v", buffers, err)
	}
}

func TestHistoryReadsTheScrollbackAndItsLimit(t *testing.T) {
	console := newConsole(t)
	ctx := t.Context()
	if _, err := console.Open(ctx, tmux.PaneSpec{Name: "lab-hist", Dir: t.TempDir(), Height: 20, Command: shell(`i=1; while [ $i -le 100 ]; do echo "line $i"; i=$((i+1)); done; exec sleep 60`)}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the last line", func() bool { return screenHas(ctx, console, "lab-hist", "line 100") })
	history, err := console.History(ctx, "lab-hist", 10)
	if err != nil {
		t.Fatal(err)
	}
	if history.Limit != 50000 || history.Size < 70 {
		t.Errorf("history size %d limit %d, want the configured limit of 50000", history.Size, history.Limit)
	}
	got := strings.Split(strings.TrimSpace(history.Lines), "\n")
	if len(got) != 10 || !strings.HasPrefix(got[9], "line ") {
		t.Errorf("read %d lines: %q", len(got), history.Lines)
	}
	// Ten lines, the newest of the history first read last: they end right above the screen's first line.
	screen, _ := console.Screen(ctx, "lab-hist")
	if first := strings.SplitN(screen, "\n", 2)[0]; strings.TrimSpace(first) == strings.TrimSpace(got[9]) {
		t.Errorf("the scrollback repeats the screen's first line %q", first)
	}
	if _, err := console.History(ctx, "lab-hist", 0); err == nil {
		t.Error("a read of zero lines was answered")
	}
	// A pane with no history reads as none.
	if _, err := console.Open(ctx, tmux.PaneSpec{Name: "lab-nohist", Dir: t.TempDir(), Command: shell("echo hi; exec sleep 60")}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "hi", func() bool { return screenHas(ctx, console, "lab-nohist", "hi") })
	if h, err := console.History(ctx, "lab-nohist", 5); err != nil || h.Size != 0 || h.Lines != "" {
		t.Errorf("empty history read as %+v, %v", h, err)
	}
}

func TestScreenKeepsColourAndCaptureDoesNot(t *testing.T) {
	console := newConsole(t)
	ctx := t.Context()
	if _, err := console.Open(ctx, tmux.PaneSpec{Name: "lab-colour", Dir: t.TempDir(), Command: shell(`printf '\033[31mred\033[0m\n'; exec sleep 60`)}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "red", func() bool { return screenHas(ctx, console, "lab-colour", "red") })
	screen, err := console.Screen(ctx, "lab-colour")
	if err != nil || !strings.Contains(screen, "\x1b[31m") {
		t.Errorf("screen %q, %v: want the colour escape", screen, err)
	}
	plain, _ := console.Capture(ctx, "lab-colour")
	if strings.Contains(plain, "\x1b") {
		t.Errorf("capture %q holds an escape", plain)
	}
}

func TestNewConsoleFindsTmuxInTheFallbackDirectories(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// An empty PATH, as a service manager may give, finds tmux through the search directories.
	if _, err := tmux.NewConsole(tmux.Options{Env: []string{"PATH="}, SearchDirs: []string{dir}}); err != nil {
		t.Errorf("tmux in a fallback directory: %v", err)
	}
}

func TestNewConsoleRefusesWhatItCannotUse(t *testing.T) {
	requireTmux(t)
	for _, name := range []string{"a/b", "-x", "/tmp/sock"} {
		if _, err := tmux.NewConsole(tmux.Options{SocketName: name}); err == nil {
			t.Errorf("socket name %q accepted", name)
		}
	}
	if _, err := tmux.NewConsole(tmux.Options{Env: []string{"PATH=/nonexistent"}, SearchDirs: []string{t.TempDir()}}); !errors.Is(err, tmux.ErrNoTmux) {
		t.Errorf("no directory with tmux: %v", err)
	}
	// Building the adapter touches no server, so the default can be built here.
	console, err := tmux.NewConsole(tmux.Options{})
	if err != nil || console.SocketName() != "codeatc" || tmux.ConsoleSocket != "codeatc" {
		t.Errorf("default socket %v, %v", console, err)
	}
}

func TestACanceledCallEndsWithTheContext(t *testing.T) {
	console := newConsole(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := console.ListPanes(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("a canceled call: %v", err)
	}
}

// open starts a session that sleeps, and returns what the server says of it.
func openSleeper(t *testing.T, console *tmux.Console, name, lane string) tmux.SessionInfo {
	t.Helper()
	spec := tmux.PaneSpec{Name: name, Dir: t.TempDir(), Command: shell("exec sleep 60")}
	if lane != "" {
		spec.Options = []tmux.Option{{Key: tmux.OptionLane, Value: lane}, {Key: tmux.OptionGeneration, Value: "1"}}
	}
	if _, err := console.Open(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	sessions, err := console.ListSessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sessions {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no session %s in %+v", name, sessions)
	return tmux.SessionInfo{}
}

// A rename changes the name and nothing else: the options, the pane and the process stay, and the ID is the same.
func TestRenameKeepsTheSessionItsOptionsAndItsProcess(t *testing.T) {
	console := newConsole(t)
	ctx := t.Context()
	before := openSleeper(t, console, "lab-01jf2old", "01JF2")
	pane, err := console.Pane(ctx, "lab-01jf2old")
	if err != nil {
		t.Fatal(err)
	}
	if err := console.Rename(ctx, "lab-01jf2old", "lab-configuration-worker-3"); err != nil {
		t.Fatal(err)
	}
	if _, err := console.Pane(ctx, "lab-01jf2old"); !errors.Is(err, tmux.ErrNotFound) {
		t.Errorf("the old name still names a session: %v", err)
	}
	after, err := console.Pane(ctx, "lab-configuration-worker-3")
	if err != nil || after.PID != pane.PID || after.Dead {
		t.Errorf("pane after the rename: %+v, %v", after, err)
	}
	sessions, err := console.ListSessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}
	got := sessions[0]
	if got.Name != "lab-configuration-worker-3" || got.ID != before.ID || got.Lane != "01JF2" || got.Generation != "1" {
		t.Errorf("session after the rename = %+v, before %+v", got, before)
	}
	if found, ok := tmux.LaneSession(sessions, "01JF2"); !ok || found.Name != "lab-configuration-worker-3" {
		t.Errorf("the lane's session = %+v, %v", found, ok)
	}
}

// A client attached to the session stays attached across a rename, and keeps typing into the same pane.
func TestAnAttachedClientStaysAttachedAcrossARename(t *testing.T) {
	console := newConsole(t)
	ctx := t.Context()
	if _, err := console.Open(ctx, tmux.PaneSpec{Name: "lab-before", Dir: t.TempDir(), Command: shell(`while read x; do echo "got:[$x]"; done`)}); err != nil {
		t.Fatal(err)
	}
	client := attach(t, console, "lab-before", false)
	waitFor(t, "one client", func() bool {
		n, err := console.Clients(ctx, "lab-before")
		return err == nil && n == 1
	})
	if err := console.Rename(ctx, "lab-before", "lab-after"); err != nil {
		t.Fatal(err)
	}
	if n, err := console.Clients(ctx, "lab-after"); err != nil || n != 1 {
		t.Errorf("clients of the renamed session = %d, %v", n, err)
	}
	client.send(t, "still here\r")
	waitFor(t, "the line typed after the rename", func() bool { return screenHas(ctx, console, "lab-after", "got:[still here]") })
	select {
	case err := <-client.done:
		t.Fatalf("the client ended with %v", err)
	default:
	}
}

// A name another session holds is refused as a duplicate, and the session keeps its name.
func TestRenameToAHeldNameIsADuplicate(t *testing.T) {
	console := newConsole(t)
	ctx := t.Context()
	openSleeper(t, console, "lab-mine", "L1")
	openSleeper(t, console, "lab-theirs", "L2")
	err := console.Rename(ctx, "lab-mine", "lab-theirs")
	if !errors.Is(err, tmux.ErrDuplicate) || errors.Is(err, tmux.ErrNotFound) {
		t.Errorf("rename to a held name: %v", err)
	}
	if _, err := console.Pane(ctx, "lab-mine"); err != nil {
		t.Errorf("the session lost its name: %v", err)
	}
	// So does a second open of a held name, with the same sentinel.
	_, err = console.Open(ctx, tmux.PaneSpec{Name: "lab-theirs", Command: shell("exec sleep 60"), Dir: t.TempDir()})
	if !errors.Is(err, tmux.ErrDuplicate) {
		t.Errorf("open of a held name: %v", err)
	}
	if err := console.Rename(ctx, "lab-nowhere", "lab-x"); !errors.Is(err, tmux.ErrNotFound) {
		t.Errorf("rename of a session that is not there: %v", err)
	}
	for _, bad := range []string{"", "atc:x", "lab.x", "-lab", "$7"} {
		if err := console.Rename(ctx, "lab-mine", bad); err == nil {
			t.Errorf("renamed to %q", bad)
		}
	}
}

// A session given by its ID is the same session after a rename, and an ID never names another one.
func TestASessionByIDSurvivesARename(t *testing.T) {
	console := newConsole(t)
	ctx := t.Context()
	mine := openSleeper(t, console, "lab-mine", "L1")
	if !strings.HasPrefix(mine.ID, "$") {
		t.Fatalf("session ID %q", mine.ID)
	}
	if err := console.Rename(ctx, mine.ID, "lab-renamed"); err != nil {
		t.Fatal(err)
	}
	// Another session takes the old name: the ID still names the renamed one.
	other := openSleeper(t, console, "lab-mine", "L2")
	if other.ID == mine.ID {
		t.Fatalf("two sessions share the ID %s", mine.ID)
	}
	pane, err := console.Pane(ctx, mine.ID)
	if err != nil || pane.Dead {
		t.Fatalf("pane by ID: %+v, %v", pane, err)
	}
	if got, err := console.SessionOption(ctx, mine.ID, tmux.OptionLane); err != nil || got != "L1" {
		t.Errorf("@lab_lane by ID = %q, %v", got, err)
	}
	if got, err := console.SessionOption(ctx, "lab-mine", tmux.OptionLane); err != nil || got != "L2" {
		t.Errorf("@lab_lane by the old name = %q, %v", got, err)
	}
	if err := console.Type(ctx, mine.ID, "echo hi"); err != nil {
		t.Errorf("type by ID: %v", err)
	}
	if _, _, err := console.WindowSize(ctx, mine.ID); err != nil {
		t.Errorf("window size by ID: %v", err)
	}
	if err := console.Close(ctx, mine.ID); err != nil {
		t.Fatal(err)
	}
	sessions, err := console.ListSessions(ctx)
	if err != nil || len(sessions) != 1 || sessions[0].ID != other.ID {
		t.Errorf("closing by ID left %+v, %v", sessions, err)
	}
	if _, err := console.Pane(ctx, mine.ID); !errors.Is(err, tmux.ErrNotFound) {
		t.Errorf("pane of a closed session by ID: %v", err)
	}
	// An attach command by ID, and a name that reads as an ID is refused.
	cmd, err := console.AttachCommand(ctx, other.ID, false)
	if err != nil || cmd.Args[len(cmd.Args)-1] != other.ID+":" {
		t.Errorf("attach command by ID: %v, %v", cmd, err)
	}
	if _, err := console.Open(ctx, tmux.PaneSpec{Name: "$9", Command: shell("true"), Dir: t.TempDir()}); err == nil {
		t.Error("opened a session named like an ID")
	}
}

// A line longer than the pane, a token that tmux wrapped at the pane's width, comes back in one piece from Tail, so
// redaction sees the whole token (security.md, "Secrets in data").
func TestTailJoinsTheLinesTmuxWrapped(t *testing.T) {
	console := newConsole(t)
	token := strings.Repeat("0123456789abcdef", 4) // 64 characters, wider than the pane
	if _, err := console.Open(t.Context(), tmux.PaneSpec{
		Name: "lab-wrapped", Dir: t.TempDir(), Width: 20, Height: 10, Command: shell("echo " + token + "; exit 0"),
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the pane to end", func() bool {
		pane, err := console.Pane(t.Context(), "lab-wrapped")
		return err == nil && pane.Dead
	})
	tail, err := console.Tail(t.Context(), "lab-wrapped", 40)
	if err != nil || !strings.Contains(tail, token) {
		t.Errorf("the wrapped token did not come back in one piece: %q, %v", tail, err)
	}
}

// The server runs in the root directory whatever directory atcd runs in, so a server that outlives the process
// that started it keeps no checkout or worktree in use (terminal.md, "Worktrees"). A test runs in its package's
// directory, which is inside the checkout.
func TestTheServerKeepsNoDirectoryInUse(t *testing.T) {
	console := newConsole(t)
	if _, err := console.Open(t.Context(), tmux.PaneSpec{Name: "lab-cwd", Dir: t.TempDir(), Command: shell("exec sleep 60")}); err != nil {
		t.Fatal(err)
	}
	out, err := tmux.RunOnConsole(t.Context(), console, "display-message", "-p", "#{pid}")
	if err != nil {
		t.Fatal(err)
	}
	pid := strings.TrimSpace(out)
	var cwd string
	if runtime.GOOS == "linux" {
		cwd, err = os.Readlink(filepath.Join("/proc", pid, "cwd"))
	} else {
		var raw []byte
		raw, err = exec.Command("lsof", "-w", "-a", "-p", pid, "-d", "cwd", "-Fn").Output()
		for line := range strings.SplitSeq(string(raw), "\n") {
			if name, ok := strings.CutPrefix(line, "n"); ok {
				cwd = name
			}
		}
	}
	if err != nil || cwd != "/" {
		t.Fatalf("the server's working directory is %q, %v; want /", cwd, err)
	}
}
