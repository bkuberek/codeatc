// Package tmuxtest owns disposable tmux servers and their pane processes.
package tmuxtest

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
)

// Socket resolves a test's named socket without starting a server.
func Socket(base, name string) string {
	if base == "" {
		base = os.Getenv("TMUX_TMPDIR")
	}
	if base == "" {
		base = "/tmp"
	}
	return filepath.Join(base, fmt.Sprintf("tmux-%d", os.Getuid()), name)
}

// NewSocket returns an owned socket below the test's temporary directory. Short
// fallback paths also fit Unix socket limits on platforms with long temp roots.
func NewSocket(t testing.TB) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "server")
	if len(path) >= 100 {
		dir, err := os.MkdirTemp("", "tmux-test-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.RemoveAll(dir); err != nil {
				t.Errorf("remove test tmux directory: %v", err)
			}
		})
		path = filepath.Join(dir, "server")
	}
	Own(t, path)
	return path
}

// Own must be called before starting a server. Register daemon shutdown after
// Own so that producers stop before this cleanup runs. A test binary that is
// killed or panics on its -timeout runs no cleanup, so Own also starts a
// watchdog that stops the server when the test process exits, however it exits
// (session-discovery.md, "Test process isolation").
func Own(t testing.TB, socket string) {
	t.Helper()
	CheckRemoved(t, socket)
	release := watch(t, socket)
	t.Cleanup(func() {
		Stop(t, socket)
		release()
	})
}

// The watchdog is this test binary run again, in a session of its own (so that a Ctrl-C of go test does not reach
// it), with watchdogEnv naming its socket, or its tmux directory when watchdogDirEnv is 1. It is started through a
// launcher, the binary run with watchdogStageEnv set, which starts the watchdog and exits at once: the watchdog is then
// no descendant of the test process, and its environment has no lane markers (laneMarkers), so the stop of a managed
// session that ran the test, which ends the session's descendants and the processes that carry its markers but never a
// tmux server (terminal.md, "Stop"), leaves it to stop the servers the test left. It waits for its standard
// input to close, which happens when the test process that holds the pipe's other end exits or releases it, and then
// stops the server the way Stop does, through stopSocket: the pane processes and their descendants are captured with
// their start times before the server is killed, and a process is killed only while its PID still has that start
// time, so a PID reused meanwhile is never signaled. After a normal cleanup it finds nothing left.
const (
	watchdogEnv      = "ATC_TMUXTEST_WATCHDOG"
	watchdogDirEnv   = "ATC_TMUXTEST_WATCHDOG_DIR"
	watchdogStageEnv = "ATC_TMUXTEST_WATCHDOG_LAUNCHER"
)

// laneMarkers are the variables by which a managed session's stop finds the processes of its lane (terminal.md,
// "Stop"), with their old names. The watchdog's environment has none of them.
var laneMarkers = []string{"ATC_LANE_ID", "ATC_GENERATION", "LAB_LANE_ID", "LAB_GENERATION"}

// init runs the watchdog in a test binary started as one, and otherwise marks this test run: every tmux server the
// test starts inherits proc.TestProcessEnv, and so do its panes and every agent in them, which production discovery
// therefore never reports (session-discovery.md, "Test process isolation").
func init() {
	if os.Getenv(watchdogStageEnv) == "1" {
		os.Exit(launchWatchdog())
	}
	if target := os.Getenv(watchdogEnv); target != "" {
		runWatchdog(target, os.Getenv(watchdogDirEnv) == "1")
		os.Exit(0)
	}
	_ = os.Setenv(proc.TestProcessEnv, "1")
}

// launchWatchdog is the launcher: it starts the watchdog, this binary again without watchdogStageEnv, in a session of
// its own, with the launcher's standard input and output, and returns the launcher's exit code at once.
func launchWatchdog() int {
	self, err := os.Executable()
	if err != nil {
		return 1
	}
	cmd := exec.Command(self, "-test.run=^$")
	cmd.Env = withoutVariables(os.Environ(), watchdogStageEnv)
	cmd.Stdin, cmd.Stdout = os.Stdin, os.Stdout
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 1
	}
	return 0
}

// withoutVariables is an environment without the named variables.
func withoutVariables(env []string, names ...string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if !slices.Contains(names, name) {
			out = append(out, entry)
		}
	}
	return out
}

func runWatchdog(target string, dir bool) {
	_, _ = io.Copy(io.Discard, os.Stdin)
	sockets := []string{target}
	if dir {
		sockets, _ = filepath.Glob(filepath.Join(target, "tmux-*", "*"))
	}
	for _, socket := range sockets {
		if info, err := os.Lstat(socket); err != nil || info.Mode()&os.ModeSocket == 0 {
			continue
		}
		stopSocket(socket, proc.System(), func(string, ...any) {})
	}
}

// watch starts the watchdog of a socket and returns the release that a normal cleanup calls once the server is
// stopped.
func watch(t testing.TB, socket string) (release func()) {
	t.Helper()
	return startWatchdog(t, socket, false)
}

// WatchDir starts a watchdog for every tmux server whose socket lies in a tmux directory (a TMUX_TMPDIR) when the
// test process exits without its cleanup: for a harness whose servers the code under test starts, under names not
// known in advance. Its release is registered as a cleanup, so register WatchDir before the cleanup that stops the
// servers, which then runs first.
func WatchDir(t testing.TB, dir string) {
	t.Helper()
	t.Cleanup(startWatchdog(t, dir, true))
}

// startWatchdog starts the watchdog of a target through the launcher, and returns once the launcher has exited. Only
// this process holds the write end of the watchdog's standard input, and only the watchdog the write end of its
// standard output: os.Pipe sets close-on-exec, so no server or pane inherits either. The release closes the one and
// reads the other to its end, which comes when the watchdog exits. -test.run=^$ keeps a binary that ignored the
// variables from running any test.
func startWatchdog(t testing.TB, target string, dir bool) (release func()) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("the test binary for the tmux watchdog: %v", err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("watchdog pipe: %v", err)
	}
	doneR, doneW, err := os.Pipe()
	if err != nil {
		_ = r.Close()
		_ = w.Close()
		t.Fatalf("watchdog pipe: %v", err)
	}
	cmd := exec.Command(self, "-test.run=^$")
	cmd.Env = append(withoutVariables(os.Environ(), laneMarkers...), watchdogEnv+"="+target, watchdogStageEnv+"=1")
	if dir {
		cmd.Env = append(cmd.Env, watchdogDirEnv+"=1")
	}
	cmd.Stdin, cmd.Stdout = r, doneW
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Run()
	_ = r.Close()
	_ = doneW.Close()
	if err != nil {
		_ = w.Close()
		_ = doneR.Close()
		t.Fatalf("start the tmux watchdog: %v", err)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = w.Close()
			_, _ = io.Copy(io.Discard, doneR)
			_ = doneR.Close()
		})
	}
}

// Stop kills the exact test socket and any pane descendants that ignore hangup.
// Re-captured process identities prevent PID reuse from targeting another process.
func Stop(t testing.TB, socket string) {
	t.Helper()
	stop(t, socket, proc.System())
}

// CheckRemoved registers the final assertion before a helper registers shutdown.
func CheckRemoved(t testing.TB, socket string) {
	t.Helper()
	t.Cleanup(func() { checkRemoved(t, socket) })
}

func checkRemoved(t testing.TB, socket string) {
	t.Helper()
	if _, err := os.Lstat(socket); !os.IsNotExist(err) {
		t.Errorf("test tmux socket survived cleanup on %s: %v", socket, err)
	}
}

func stop(t testing.TB, socket string, source proc.Source) {
	t.Helper()
	stopSocket(socket, source, t.Errorf)
	checkRemoved(t, socket)
}

// stopSocket kills the server of a socket, then every pane process and descendant it captured before, each only
// while its PID still has the start time it had then, and removes the socket file. report says what went wrong.
func stopSocket(socket string, source proc.Source, report func(format string, args ...any)) {
	// Use a fresh deadline: process inspection may already have exhausted its own.
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, "tmux", "-S", socket, "kill-server").Run()
		if err := os.Remove(socket); err != nil && !os.IsNotExist(err) {
			report("remove test tmux socket %s: %v", socket, err)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "tmux", "-S", socket, "list-panes", "-a", "-F", "#{pane_pid}").Output()
	table, err := source.Table(ctx)
	if err != nil {
		report("read test process table: %v", err)
		return
	}
	owned := map[int]proc.Proc{}
	for _, word := range strings.Fields(string(out)) {
		pid, err := strconv.Atoi(word)
		if err != nil {
			continue
		}
		for _, child := range append(table.Descendants(pid), pid) {
			if p, ok := table.Get(child); ok {
				owned[child] = p
			}
		}
	}
	_ = exec.CommandContext(ctx, "tmux", "-S", socket, "kill-server").Run()
	for {
		current, err := source.Table(ctx)
		if err != nil {
			report("verify test processes: %v", err)
			return
		}
		alive := false
		for pid, original := range owned {
			p, exists := current.Get(pid)
			if !exists || !p.Start.Equal(original.Start) {
				continue
			}
			if p.Exe == "" {
				if _, err := source.Exe(ctx, pid); err != nil {
					continue
				}
			}
			alive = true
			process, err := os.FindProcess(pid)
			if err == nil {
				_ = process.Kill()
			}
		}
		server := exec.CommandContext(ctx, "tmux", "-S", socket, "list-sessions").Run() == nil
		if !alive && !server {
			return
		}
		select {
		case <-ctx.Done():
			report("test tmux server or pane process survived cleanup on %s", socket)
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
}
