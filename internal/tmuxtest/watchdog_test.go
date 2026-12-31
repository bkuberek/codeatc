package tmuxtest

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/testwait"
)

// Measured on CI on December 31, 2026: a watchdog process per test server, two starts of the race-built test binary,
// doubled the shortest rig test (1.1 s to 2.1 s) and slowed internal/daemon/terminal from 326 s to 531 s. A test
// process starts one watchdog, however many servers and directories it registers, and when parallel tests register
// at once.
func TestOneWatchdogServesEveryServerOfATestProcess(t *testing.T) {
	var sockets []string
	for range 8 {
		sockets = append(sockets, filepath.Join(t.TempDir(), "server"))
	}
	dir := t.TempDir()
	var wg sync.WaitGroup
	for _, socket := range sockets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			Own(t, socket)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		WatchDir(t, dir)
	}()
	wg.Wait()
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
	killedProcessLeavesNoServer(t, "")
}

// The watchdog finds tmux, ps and lsof whatever the test process does to its PATH after its first registration, and
// whatever PATH it has then: here the helper registers with a PATH that is one empty directory.
func TestTheWatchdogFindsTmuxWhateverThePath(t *testing.T) {
	killedProcessLeavesNoServer(t, t.TempDir())
}

// killedProcessLeavesNoServer runs the helper with helperPath as its PATH from its first registration on, when set.
func killedProcessLeavesNoServer(t *testing.T, helperPath string) {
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
	cmd.Env = append(os.Environ(), "ATC_TEST_RELEASED="+released, "ATC_TEST_SOCKETS="+strings.Join(kept, ":"), "ATC_TEST_PANE_FILE="+panesFile,
		"ATC_TEST_HELPER_PATH="+helperPath)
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
	// With a PATH of its own, set before the first registration, the helper names tmux by its path. The cleanup of
	// its first test, which runs tmux by name, runs with the PATH the helper started with.
	tmux, normal, own := "tmux", os.Getenv("PATH"), os.Getenv("ATC_TEST_HELPER_PATH")
	if own != "" {
		found, err := exec.LookPath("tmux")
		if err != nil {
			t.Fatal(err)
		}
		tmux = found
		t.Setenv("PATH", own)
	}
	// A test that ends normally: its cleanup stops its server and releases the socket.
	t.Run("released", func(t *testing.T) {
		Own(t, released)
		if own != "" {
			t.Cleanup(func() { _ = os.Setenv("PATH", normal) })
		}
		if out, err := exec.Command(tmux, "-f", "/dev/null", "-S", released, "new-session", "-d", "/bin/sleep", "300").CombinedOutput(); err != nil {
			t.Fatalf("start: %v %s", err, out)
		}
	})
	var panes strings.Builder
	for _, socket := range strings.Split(sockets, ":") {
		Own(t, socket)
		if out, err := exec.Command(tmux, "-f", "/dev/null", "-S", socket, "new-session", "-d", "/bin/sh", "-c", "trap '' HUP TERM; /bin/sleep 300").CombinedOutput(); err != nil {
			t.Fatalf("start: %v %s", err, out)
		}
		out, err := exec.Command(tmux, "-S", socket, "list-panes", "-a", "-F", "#{pane_pid}").Output()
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

// A line of any length is read whole and skipped when it is not a registration: what follows it is still read, so a
// long line never ends the watchdog's reading early, which would stop every server of a test process that still runs.
func TestTheWatchdogReadsPastAnOverlongLine(t *testing.T) {
	long := `own 2 "` + strings.Repeat("x", 3<<20) + `"`
	in := strings.Join([]string{`own 1 "/tmp/a"`, long, `own 3 "/tmp/c"`, `release 1`, `own 4 "/tmp/d"`}, "\n") + "\n"
	got := readRegistrations(strings.NewReader(in))
	if len(got) != 3 || got[0].path != strings.Repeat("x", 3<<20) || got[1].path != "/tmp/c" || got[2].path != "/tmp/d" {
		t.Fatalf("registered %d targets after an overlong line", len(got))
	}
}

// A last line cut off by the death of the process is skipped, and so is a read error: both end the input.
func TestTheWatchdogSkipsACutOffLineAndEndsOnAReadError(t *testing.T) {
	got := readRegistrations(io.MultiReader(strings.NewReader("own 1 \"/tmp/a\"\nown 2 \"/tmp/b"), failingReader{}))
	if len(got) != 1 || got[0].path != "/tmp/a" {
		t.Fatalf("registered = %+v", got)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, syscall.EIO }

// The watchdog's PATH keeps the process's own, and adds the directory of tmux and the system directories.
func TestTheWatchdogPathHasTmuxAndTheSystemDirectories(t *testing.T) {
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux unavailable")
	}
	own := t.TempDir()
	got := filepath.SplitList(watchdogPath(own))
	for _, want := range []string{filepath.Dir(tmux), own, "/usr/sbin", "/usr/bin", "/bin"} {
		if !slices.Contains(got, want) {
			t.Errorf("the watchdog's PATH %v lacks %s", got, want)
		}
	}
}
