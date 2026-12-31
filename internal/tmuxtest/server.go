// Package tmuxtest owns disposable tmux servers and their pane processes.
package tmuxtest

import (
	"bufio"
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

// The watchdog is this test binary run again, once per test process, in a session of its own (so that a Ctrl-C of go
// test does not reach it), with watchdogEnv set. It is started through a launcher, the binary run with watchdogStageEnv
// set, which starts the watchdog and exits at once: the watchdog is then no descendant of the test process, and its
// environment has no lane markers (laneMarkers), so the stop of a managed session that ran the test, which ends the
// session's descendants and the processes that carry its markers but never a tmux server (terminal.md, "Stop"), leaves
// it to stop the servers the test left. Both run in /, so neither keeps a checkout or worktree in use.
//
// The test process registers each socket (Own) and each tmux directory (WatchDir) with it by a line on its standard
// input, and releases it by another once its cleanup has stopped the server. The watchdog reads until its standard
// input closes, which happens when the test process that holds the pipe's other end exits, however it exits, and then
// stops what is still registered the way Stop does, through stopSocket: the pane processes and their descendants are
// captured with their start times before the server is killed, and a process is killed only while its PID still has
// that start time, so a PID reused meanwhile is never signaled. A directory's servers are every socket below it when
// the watchdog fires.
const (
	watchdogEnv      = "ATC_TMUXTEST_WATCHDOG"
	watchdogStageEnv = "ATC_TMUXTEST_WATCHDOG_LAUNCHER"
)

// The watchdog's messages, one per line: "own <id> <quoted socket>", "dir <id> <quoted directory>", "release <id>".
const (
	msgOwn     = "own"
	msgDir     = "dir"
	msgRelease = "release"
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
	if os.Getenv(watchdogEnv) == "1" {
		runWatchdog(os.Stdin)
		os.Exit(0)
	}
	_ = os.Setenv(proc.TestProcessEnv, "1")
}

// launchWatchdog is the launcher: it starts the watchdog, this binary again without watchdogStageEnv, in a session of
// its own, with the launcher's standard input, and returns the launcher's exit code at once.
func launchWatchdog() int {
	self, err := os.Executable()
	if err != nil {
		return 1
	}
	cmd := exec.Command(self, "-test.run=^$")
	cmd.Env = withoutVariables(os.Environ(), watchdogStageEnv)
	cmd.Stdin = os.Stdin
	cmd.Dir = "/"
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

// watchTarget is a registered socket, or a tmux directory when dir is set.
type watchTarget struct {
	path string
	dir  bool
}

// runWatchdog reads registrations and releases until in ends, then stops every target still registered.
func runWatchdog(in io.Reader) {
	for _, target := range readRegistrations(in) {
		sockets := []string{target.path}
		if target.dir {
			sockets, _ = filepath.Glob(filepath.Join(target.path, "tmux-*", "*"))
		}
		for _, socket := range sockets {
			if info, err := os.Lstat(socket); err != nil || info.Mode()&os.ModeSocket == 0 {
				continue
			}
			stopSocket(socket, proc.System(), func(string, ...any) {})
		}
	}
}

// readRegistrations reads the watchdog's messages to the end of in and returns the targets registered and not
// released, in the order of their registration. A line it cannot read is skipped, whatever its length. It reads to
// the end of in: a read error other than the end is the end too, because nothing can be released any more, and a
// server left running is the worse outcome.
func readRegistrations(in io.Reader) []watchTarget {
	registered := map[string]watchTarget{}
	var order []string
	reader := bufio.NewReader(in)
	for {
		line, readErr := reader.ReadString('\n')
		kind, rest, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		id, quoted, _ := strings.Cut(rest, " ")
		switch kind {
		case msgOwn, msgDir:
			path, err := strconv.Unquote(quoted)
			if err != nil || id == "" {
				break
			}
			if _, ok := registered[id]; !ok {
				order = append(order, id)
			}
			registered[id] = watchTarget{path: path, dir: kind == msgDir}
		case msgRelease:
			delete(registered, id)
		}
		if readErr != nil {
			break
		}
	}
	targets := make([]watchTarget, 0, len(registered))
	for _, id := range order {
		if target, ok := registered[id]; ok {
			targets = append(targets, target)
		}
	}
	return targets
}

// watch registers a socket with the watchdog and returns the release that a normal cleanup calls once the server is
// stopped.
func watch(t testing.TB, socket string) (release func()) {
	t.Helper()
	return register(t, msgOwn, socket)
}

// WatchDir registers a tmux directory (a TMUX_TMPDIR) with the watchdog, which stops every tmux server whose socket
// lies in it when the test process exits without its cleanup: for a harness whose servers the code under test
// starts, under names not known in advance. Its release is registered as a cleanup, so register WatchDir before the
// cleanup that stops the servers, which then runs first.
func WatchDir(t testing.TB, dir string) {
	t.Helper()
	t.Cleanup(register(t, msgDir, dir))
}

// watchdog is this test process's one watchdog: the write end of its standard input, which only this process holds
// (os.Pipe sets close-on-exec, so no server or pane inherits it), and the number of the last registration.
var watchdog struct {
	once     sync.Once
	err      error
	mu       sync.Mutex
	w        *os.File
	next     uint64
	launches int
}

// register starts the watchdog the first time, and registers a target with it. The release sends the target's
// release; it does not wait for the watchdog, which exits after the test process.
func register(t testing.TB, kind, path string) (release func()) {
	t.Helper()
	watchdog.once.Do(func() { watchdog.w, watchdog.err = startWatchdog() })
	if watchdog.err != nil {
		t.Fatalf("start the tmux watchdog: %v", watchdog.err)
	}
	watchdog.mu.Lock()
	watchdog.next++
	id := strconv.FormatUint(watchdog.next, 10)
	err := sendWatchdog(kind + " " + id + " " + strconv.Quote(path))
	watchdog.mu.Unlock()
	if err != nil {
		t.Fatalf("register %s with the tmux watchdog: %v", path, err)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			watchdog.mu.Lock()
			defer watchdog.mu.Unlock()
			if err := sendWatchdog(msgRelease + " " + id); err != nil {
				t.Errorf("release %s from the tmux watchdog: %v", path, err)
			}
		})
	}
}

// sendWatchdog writes one message. The caller holds watchdog.mu.
func sendWatchdog(line string) error {
	_, err := watchdog.w.WriteString(line + "\n")
	return err
}

// startWatchdog starts the watchdog through the launcher, and returns the write end of its standard input once the
// launcher has exited. -test.run=^$ keeps a binary that ignored the variables from running any test.
func startWatchdog() (*os.File, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("the test binary: %w", err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(self, "-test.run=^$")
	cmd.Env = append(withoutVariables(os.Environ(), laneMarkers...), watchdogEnv+"=1", watchdogStageEnv+"=1",
		"PATH="+watchdogPath(os.Getenv("PATH")))
	cmd.Stdin = r
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Run()
	_ = r.Close()
	if err != nil {
		_ = w.Close()
		return nil, err
	}
	watchdog.launches++
	return w, nil
}

// startPath is the PATH the test process had when it started, before any test changed it.
var startPath = os.Getenv("PATH")

// watchdogPath is the PATH of the watchdog, which keeps it for as long as the test process lives: the process's
// current PATH, the one it started with, and the system directories of ps and lsof. A test that points the PATH at
// fakes, before or after the first registration, then never leaves the watchdog without tmux.
func watchdogPath(current string) string {
	dirs := append(filepath.SplitList(current), filepath.SplitList(startPath)...)
	return strings.Join(append(dirs, "/usr/sbin", "/usr/bin", "/sbin", "/bin"), string(filepath.ListSeparator))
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
