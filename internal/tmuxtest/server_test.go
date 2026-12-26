package tmuxtest

import (
	"context"
	"errors"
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
