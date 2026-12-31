package tmuxtest

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
)

func TestCleanupStopsARealServerAndStubbornPane(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	socket := filepath.Join(t.TempDir(), "server")
	Own(t, socket)
	if out, err := exec.Command("tmux", "-f", "/dev/null", "-S", socket, "new-session", "-d", "sh", "-c", "trap '' HUP TERM; sleep 300").CombinedOutput(); err != nil {
		t.Fatalf("start: %v %s", err, out)
	}
	Stop(t, socket)
	if exec.Command("tmux", "-S", socket, "list-sessions").Run() == nil {
		t.Fatal("test server survived")
	}
}

// A failed test must still release its exact socket. Parent-owned paths keep
// TempDir removal from concealing missing socket cleanup in the child process.
func TestCleanupAfterFailureAndSocketLeftoverDetection(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	for _, mode := range []string{"assertion", "process-table", "leftover"} {
		t.Run(mode, func(t *testing.T) {
			socket := filepath.Join(t.TempDir(), "server")
			Own(t, socket)
			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(binary, "-test.run=^TestSocketCleanupHelper$")
			cmd.Env = append(os.Environ(), "ATC_TEST_SOCKET="+socket, "ATC_TEST_SOCKET_MODE="+mode)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatal("child test should fail")
			}
			if mode == "leftover" {
				if !strings.Contains(string(out), "test tmux socket survived cleanup") {
					t.Fatalf("missing socket failure: %s", out)
				}
				if _, err := os.Lstat(socket); err != nil {
					t.Fatalf("leftover fixture missing: %v", err)
				}
				return
			}
			want := "intentional assertion failure"
			if mode == "process-table" {
				want = "read test process table: intentional inspection failure"
			}
			if !strings.Contains(string(out), want) {
				t.Fatalf("unexpected failure: %s", out)
			}
			if _, err := os.Lstat(socket); !os.IsNotExist(err) {
				t.Fatalf("socket remains after failed test: %v", err)
			}
			if exec.Command("tmux", "-S", socket, "list-sessions").Run() == nil {
				t.Fatal("server remains after failed test")
			}
		})
	}
}

func TestSocketCleanupHelper(t *testing.T) {
	socket := os.Getenv("ATC_TEST_SOCKET")
	if socket == "" {
		return
	}
	mode := os.Getenv("ATC_TEST_SOCKET_MODE")
	if mode == "leftover" {
		CheckRemoved(t, socket)
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		listener.SetUnlinkOnClose(false)
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
		return
	}
	if mode == "assertion" {
		Own(t, socket)
	}
	if out, err := exec.Command("tmux", "-f", "/dev/null", "-S", socket, "new-session", "-d", "sleep", "300").CombinedOutput(); err != nil {
		t.Fatalf("start: %v %s", err, out)
	}
	if mode == "process-table" {
		stop(t, socket, brokenProcessSource{})
		return
	}
	t.Fatal("intentional assertion failure")
}

type brokenProcessSource struct{ proc.Source }

func (brokenProcessSource) Table(context.Context) (*proc.Table, error) {
	return nil, errors.New("intentional inspection failure")
}

func TestNewSocketFitsLongTestNamesAndIsRemoved(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	t.Run(strings.Repeat("long", 40), func(t *testing.T) {
		socket := NewSocket(t)
		if len(socket) >= 100 {
			t.Fatalf("socket path is too long: %d", len(socket))
		}
		if out, err := exec.Command("tmux", "-f", "/dev/null", "-S", socket, "new-session", "-d", "sleep", "300").CombinedOutput(); err != nil {
			t.Fatalf("start: %v %s", err, out)
		}
		Stop(t, socket)
		if _, err := os.Lstat(socket); !os.IsNotExist(err) {
			t.Fatalf("socket remains: %v", err)
		}
	})
}

// Observed on Linux on December 25, 2026: an integration run that did not finish left its test tmux servers, with
// fake agents in their panes, running for days, because a killed test binary runs no cleanup. A test process that
// exits without its cleanup still leaves no server, pane process or socket behind: Own's watchdog removes them, and
// WatchDir's removes the servers of a tmux directory whose socket names the code under test chose.
func TestAServerOutlivesNoTestProcessThatExitsWithoutCleanup(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	for _, mode := range []string{"own", "dir"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			socket := filepath.Join(dir, "server")
			if mode == "dir" {
				socket = Socket(dir, "example")
				if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			// The parent owns the socket too, so that a failing watchdog leaves nothing behind.
			Own(t, socket)
			paneFile := filepath.Join(t.TempDir(), "pane")
			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(binary, "-test.run=^TestExitWithoutCleanupHelper$")
			cmd.Env = append(os.Environ(), "ATC_TEST_SOCKET="+socket, "ATC_TEST_PANE_FILE="+paneFile, "ATC_TEST_WATCH_MODE="+mode, "ATC_TEST_TMUX_DIR="+dir)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("child: %v %s", err, out)
			}
			raw, err := os.ReadFile(paneFile)
			if err != nil {
				t.Fatalf("the child named no pane process: %v", err)
			}
			pane, err := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(10 * time.Second)
			for {
				_, statErr := os.Lstat(socket)
				server := exec.Command("tmux", "-S", socket, "list-sessions").Run() == nil
				alive := syscall.Kill(pane, 0) == nil && !zombie(pane)
				if os.IsNotExist(statErr) && !server && !alive {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("after the test process exited: socket %v, server %v, pane process %d alive %v", statErr, server, pane, alive)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

// zombie says a process has exited and waits to be reaped (Linux); elsewhere it says false.
func zombie(pid int) bool {
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	st, err := proc.ParseStat(string(raw))
	return err == nil && st.Exited()
}

func TestExitWithoutCleanupHelper(t *testing.T) {
	socket, paneFile := os.Getenv("ATC_TEST_SOCKET"), os.Getenv("ATC_TEST_PANE_FILE")
	if socket == "" || paneFile == "" {
		return
	}
	if os.Getenv("ATC_TEST_WATCH_MODE") == "dir" {
		WatchDir(t, os.Getenv("ATC_TEST_TMUX_DIR"))
	} else {
		Own(t, socket)
	}
	if out, err := exec.Command("tmux", "-f", "/dev/null", "-S", socket, "new-session", "-d", "sh", "-c", "trap '' HUP TERM; sleep 300").CombinedOutput(); err != nil {
		t.Fatalf("start: %v %s", err, out)
	}
	out, err := exec.Command("tmux", "-S", socket, "list-panes", "-a", "-F", "#{pane_pid}").Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paneFile, out, 0o600); err != nil {
		t.Fatal(err)
	}
	// As a killed test binary does: no cleanup runs.
	os.Exit(0)
}

// reusedSource reports, at the first read of the table, that a pane's descendant has the PID of an unrelated process
// with another start time: the descendant the stop captured exited between the capture and the kill, and its PID was
// given to the unrelated process.
type reusedSource struct {
	proc.Source
	parent, reused int
	reads          int
}

func (s *reusedSource) Table(ctx context.Context) (*proc.Table, error) {
	table, err := s.Source.Table(ctx)
	if err != nil {
		return nil, err
	}
	s.reads++
	if s.reads > 1 {
		return table, nil
	}
	live, ok := table.Get(s.reused)
	if !ok {
		return table, nil
	}
	captured := live
	captured.PPID, captured.Start = s.parent, live.Start.Add(-time.Hour)
	return proc.NewTable(append(table.All(), captured)), nil
}

// A stop, Stop's or the watchdog's, kills a captured process only while its PID still has the start time it had when
// captured: a PID reused meanwhile belongs to another process, which is never signaled.
func TestAStopNeverSignalsAReusedPID(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	socket := filepath.Join(t.TempDir(), "server")
	Own(t, socket)
	if out, err := exec.Command("tmux", "-f", "/dev/null", "-S", socket, "new-session", "-d", "sleep", "300").CombinedOutput(); err != nil {
		t.Fatalf("start: %v %s", err, out)
	}
	out, err := exec.Command("tmux", "-S", socket, "list-panes", "-a", "-F", "#{pane_pid}").Output()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	unrelated := exec.Command("sleep", "300")
	if err := unrelated.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = unrelated.Process.Kill()
		_ = unrelated.Wait()
	})
	source := &reusedSource{Source: proc.System(), parent: pane, reused: unrelated.Process.Pid}
	stopSocket(socket, source, t.Errorf)
	if source.reads < 2 {
		t.Fatalf("the stop read the table %d times", source.reads)
	}
	if syscall.Kill(unrelated.Process.Pid, 0) != nil || zombie(unrelated.Process.Pid) {
		t.Fatal("the stop killed a process that reused a captured PID")
	}
	if exec.Command("tmux", "-S", socket, "list-sessions").Run() == nil {
		t.Fatal("the server survived the stop")
	}
}

// Every process in a test's tmux server carries the test-run marker, whatever runs there, so production discovery
// never reports an agent a test left behind as a session of a real project.
func TestATestServersPanesCarryTheTestRunMarker(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	socket := filepath.Join(t.TempDir(), "server")
	Own(t, socket)
	if out, err := exec.Command("tmux", "-f", "/dev/null", "-S", socket, "new-session", "-d", "sleep", "300").CombinedOutput(); err != nil {
		t.Fatalf("start: %v %s", err, out)
	}
	if out, err := exec.Command("tmux", "-S", socket, "show-environment", "-g", proc.TestProcessEnv).Output(); err != nil ||
		strings.TrimSpace(string(out)) != proc.TestProcessEnv+"=1" {
		t.Fatalf("the server's environment has %q, %v", out, err)
	}
	out, err := exec.Command("tmux", "-S", socket, "list-panes", "-a", "-F", "#{pane_pid}").Output()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	marker, ok := proc.System().(interface {
		TestProcess(context.Context, int) (bool, error)
	})
	if !ok {
		t.Skip("this platform's process source reads no environment")
	}
	// A pane may still be tmux's forked child, or in execve with an empty environment. Neither read decides:
	// wait for the program's environment, never for a time.
	deadline := time.Now().Add(10 * time.Second)
	for {
		test, err := marker.TestProcess(t.Context(), pane)
		if errors.Is(err, proc.ErrEnvironmentPending) && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
			continue
		}
		if err != nil || !test {
			t.Fatalf("the pane process is a test process: %v, %v", test, err)
		}
		return
	}
}

// A managed session's stop ends the descendants of its launch and every process that carries its lane markers, but
// never a tmux process (terminal.md, "Stop"). When a test runs in such a session, the stop takes the test binary with
// no cleanup run, and the watchdog still stops the test's server: it is neither a descendant of the test binary nor
// marked with the lane.
func TestAServerOutlivesNoLaneStop(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	// The parent owns the socket too, so that a failing watchdog leaves nothing behind.
	socket := NewSocket(t)
	paneFile := filepath.Join(t.TempDir(), "pane")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const lane = "01ALPHA0000000000000000000"
	cmd := exec.Command(binary, "-test.run=^TestLaneStopHelper$")
	cmd.Env = append(os.Environ(), "ATC_LANE_ID="+lane, "ATC_GENERATION=1", "ATC_TEST_SOCKET="+socket, "ATC_TEST_PANE_FILE="+paneFile)
	hold, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Close() }()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		if !waited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	pane := waitForPane(t, paneFile)

	source := proc.System()
	table, err := source.Table(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	helper, ok := table.Get(cmd.Process.Pid)
	if !ok {
		t.Fatal("the helper is not in the process table")
	}
	victims := map[int]bool{helper.PID: true}
	for _, pid := range table.Descendants(helper.PID) {
		victims[pid] = true
	}
	if reader, ok := source.(proc.LaneEnvironmentSource); ok {
		for _, p := range table.All() {
			if p.Start.Before(helper.Start) {
				continue
			}
			if env, err := reader.LaneEnvironment(t.Context(), p.PID); err == nil && env.LaneID == lane && env.Generation == "1" {
				victims[p.PID] = true
			}
		}
	}
	for pid := range victims {
		if p, ok := table.Get(pid); ok && (filepath.Base(p.Comm) == "tmux" || strings.HasPrefix(p.Comm, "tmux:") || filepath.Base(p.Exe) == "tmux") {
			continue
		}
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	_ = cmd.Wait()
	waited = true

	deadline := time.Now().Add(10 * time.Second)
	for {
		_, statErr := os.Lstat(socket)
		server := exec.Command("tmux", "-S", socket, "list-sessions").Run() == nil
		alive := syscall.Kill(pane, 0) == nil && !zombie(pane)
		if os.IsNotExist(statErr) && !server && !alive {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("after the lane's stop: socket %v, server %v, pane process %d alive %v", statErr, server, pane, alive)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitForPane waits for the helper to name its pane process.
func waitForPane(t *testing.T, paneFile string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if raw, err := os.ReadFile(paneFile); err == nil && strings.HasSuffix(string(raw), "\n") {
			pane, err := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil {
				t.Fatal(err)
			}
			return pane
		}
		if time.Now().After(deadline) {
			t.Fatal("the helper named no pane process")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLaneStopHelper(t *testing.T) {
	socket, paneFile := os.Getenv("ATC_TEST_SOCKET"), os.Getenv("ATC_TEST_PANE_FILE")
	if socket == "" || paneFile == "" || os.Getenv("ATC_LANE_ID") == "" {
		return
	}
	Own(t, socket)
	if out, err := exec.Command("tmux", "-f", "/dev/null", "-S", socket, "new-session", "-d", "sh", "-c", "trap '' HUP TERM; sleep 300").CombinedOutput(); err != nil {
		t.Fatalf("start: %v %s", err, out)
	}
	out, err := exec.Command("tmux", "-S", socket, "list-panes", "-a", "-F", "#{pane_pid}").Output()
	if err != nil {
		t.Fatal(err)
	}
	partial := paneFile + ".part"
	if err := os.WriteFile(partial, out, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(partial, paneFile); err != nil {
		t.Fatal(err)
	}
	// The stop kills this process here, while it waits on its standard input.
	_, _ = io.Copy(io.Discard, os.Stdin)
}
