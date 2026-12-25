package tmuxtest

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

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
