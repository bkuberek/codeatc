package tmuxtest

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/testwait"
)

// Measured on CI on December 31, 2026: a watchdog process per test server, two starts of the race-built test binary,
// doubled the shortest rig test (1.1 s to 2.1 s) and slowed internal/daemon/terminal from 326 s to 531 s. A test
// process starts one watchdog, however many servers and directories it registers.
func TestOneWatchdogServesEveryServerOfATestProcess(t *testing.T) {
	for range 3 {
		Own(t, filepath.Join(t.TempDir(), "server"))
	}
	WatchDir(t, t.TempDir())
	if watchdog.launches != 1 {
		t.Fatalf("the test process started %d watchdogs", watchdog.launches)
	}
}

// The watchdog stops what is registered and not released, once its standard input ends.
func TestTheWatchdogKeepsWhatIsRegisteredAndNotReleased(t *testing.T) {
	in := strings.Join([]string{
		`own 1 "/tmp/a"`,
		`dir 2 "/tmp/b dir"`,
		`own 3 "/tmp/c"`,
		`release 1`,
		`own 4 "/tmp/a"`,
		`not a message`,
		`own 5 unquoted`,
		`release 9`,
	}, "\n") + "\n"
	got := readRegistrations(strings.NewReader(in))
	want := []watchTarget{{path: "/tmp/b dir", dir: true}, {path: "/tmp/c"}, {path: "/tmp/a"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("registered = %+v, want %+v", got, want)
	}
}

// A test process killed with SIGKILL, with servers it owns still running and one it released, runs no cleanup: its
// one watchdog stops every server still registered, and leaves alone a server that now runs on a released socket.
func TestAKilledTestProcessLeavesNoServerItOwns(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	dir := t.TempDir()
	released, kept := filepath.Join(dir, "released"), []string{filepath.Join(dir, "a"), filepath.Join(dir, "b")}
	// The parent owns every socket too, so that a failing watchdog leaves nothing behind.
	Own(t, released)
	for _, socket := range kept {
		Own(t, socket)
	}
	panesFile := filepath.Join(dir, "panes")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, "-test.run=^TestKilledProcessHelper$")
	cmd.Env = append(os.Environ(), "ATC_TEST_RELEASED="+released, "ATC_TEST_SOCKETS="+strings.Join(kept, ":"), "ATC_TEST_PANE_FILE="+panesFile)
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
	raw := waitForFile(t, panesFile)
	var panes []int
	for _, word := range strings.Fields(raw) {
		pane, err := strconv.Atoi(word)
		if err != nil {
			t.Fatal(err)
		}
		panes = append(panes, pane)
	}
	if len(panes) != len(kept) {
		t.Fatalf("the helper named panes %v", panes)
	}
	// A server on the released socket, started after its release: the helper's watchdog must not stop it.
	if out, err := exec.Command("tmux", "-f", "/dev/null", "-S", released, "new-session", "-d", "sleep", "300").CombinedOutput(); err != nil {
		t.Fatalf("start: %v %s", err, out)
	}

	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	waited = true

	// The watchdog stops its targets in the order of their registration, the released socket's first: once the
	// later ones are gone, it has passed the released one.
	var left []string
	if !testwait.Until(10*time.Second, 10*time.Millisecond, func() bool {
		left = nil
		for i, socket := range kept {
			_, statErr := os.Lstat(socket)
			server := exec.Command("tmux", "-S", socket, "list-sessions").Run() == nil
			alive := syscall.Kill(panes[i], 0) == nil && !zombie(panes[i])
			if !os.IsNotExist(statErr) || server || alive {
				left = append(left, socket)
			}
		}
		return len(left) == 0
	}) {
		t.Fatalf("after the test process was killed, servers or panes are left on %v", left)
	}
	if exec.Command("tmux", "-S", released, "list-sessions").Run() != nil {
		t.Fatal("the watchdog stopped a server on a socket the test process had released")
	}
}

func TestKilledProcessHelper(t *testing.T) {
	released, sockets, panesFile := os.Getenv("ATC_TEST_RELEASED"), os.Getenv("ATC_TEST_SOCKETS"), os.Getenv("ATC_TEST_PANE_FILE")
	if released == "" || sockets == "" || panesFile == "" {
		return
	}
	// A test that ends normally: its cleanup stops its server and releases the socket.
	t.Run("released", func(t *testing.T) {
		Own(t, released)
		if out, err := exec.Command("tmux", "-f", "/dev/null", "-S", released, "new-session", "-d", "sleep", "300").CombinedOutput(); err != nil {
			t.Fatalf("start: %v %s", err, out)
		}
	})
	var panes strings.Builder
	for _, socket := range strings.Split(sockets, ":") {
		Own(t, socket)
		if out, err := exec.Command("tmux", "-f", "/dev/null", "-S", socket, "new-session", "-d", "sh", "-c", "trap '' HUP TERM; sleep 300").CombinedOutput(); err != nil {
			t.Fatalf("start: %v %s", err, out)
		}
		out, err := exec.Command("tmux", "-S", socket, "list-panes", "-a", "-F", "#{pane_pid}").Output()
		if err != nil {
			t.Fatal(err)
		}
		panes.Write(out)
	}
	partial := panesFile + ".part"
	if err := os.WriteFile(partial, []byte(panes.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(partial, panesFile); err != nil {
		t.Fatal(err)
	}
	// The parent kills this process here, while it waits on its standard input.
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// waitForFile waits for a helper to write a file whole, and returns it.
func waitForFile(t *testing.T, path string) string {
	t.Helper()
	var raw []byte
	if !testwait.Until(10*time.Second, 10*time.Millisecond, func() bool {
		var err error
		raw, err = os.ReadFile(path)
		return err == nil
	}) {
		t.Fatalf("the helper wrote no %s", path)
	}
	return string(raw)
}
