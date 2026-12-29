package tmux_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/tmux"
	labtmux "github.com/bkuberek/codeatc/internal/tmux"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

func TestParseCaptured(t *testing.T) {
	text := tmux.CapturedHeader + "\n" +
		"pc60667\t99961\tp452615\t@8\t%8\t/dev/ttys018\t\n" +
		"codeatc\t4242\tlab-01JF2\t@1\t%1\t/dev/ttys020\t01JF2AAAAAAAAAAAAAAAAAAAAA\t01JF2BBBBBBBBBBBBBBBBBBBBB\t3\n"
	panes, err := tmux.ParseCaptured(text, "/tmp/tmux-1000")
	if err != nil {
		t.Fatal(err)
	}
	if len(panes) != 2 {
		t.Fatalf("panes = %+v", panes)
	}
	hand := panes[0]
	if hand.SocketPath != "/tmp/tmux-1000/pc60667" || hand.PID != 99961 || hand.Target() != "p452615:@8.%8" || hand.Console() || hand.Managed() {
		t.Errorf("hand-made pane = %+v", hand)
	}
	managed := panes[1]
	if !managed.Console() || !managed.Managed() || managed.Lane != "01JF2AAAAAAAAAAAAAAAAAAAAA" || managed.Generation != "3" {
		t.Errorf("managed pane = %+v", managed)
	}
	if _, err := tmux.ParseCaptured("socket\tx\nbad\tline\n", "/d"); err == nil {
		t.Error("a short pane line read")
	}
	if _, err := tmux.ParseCaptured("s\tnot-a-pid\ta\t@1\t%1\t/dev/x\n", "/d"); err == nil {
		t.Error("a pane with a bad pid read")
	}
}

func TestPaneOnConsoleSocketWithoutLaneIsNotManaged(t *testing.T) {
	pane := tmux.Pane{SocketPath: "/tmp/tmux-1000/codeatc", PID: 1}
	if !pane.Console() || pane.Managed() {
		t.Errorf("a hand-made session on the console's socket must be observed: %+v", pane)
	}
	pilot := tmux.Pane{SocketPath: "/tmp/tmux-1000/lab-console-pilot", Lane: "x"}
	if pilot.Console() {
		t.Error("the pilot's socket is an ordinary other socket")
	}
}

func TestSocketDir(t *testing.T) {
	if got := tmux.SocketDir("", 1000); got != "/tmp/tmux-1000" {
		t.Errorf("default = %s", got)
	}
	if got := tmux.SocketDir("/run/tmux", 501); got != "/run/tmux/tmux-501" {
		t.Errorf("TMUX_TMPDIR = %s", got)
	}
}

func TestStaticSource(t *testing.T) {
	source := tmux.StaticSource{"/s/b": {{PID: 2}}, "/s/a": {{PID: 1}}}
	if sockets, err := source.Sockets(context.Background()); err != nil || !reflect.DeepEqual(sockets, []string{"/s/a", "/s/b"}) {
		t.Errorf("sockets = %v, %v", sockets, err)
	}
	if panes, err := source.ListPanes(context.Background(), "/s/a"); err != nil || len(panes) != 1 {
		t.Errorf("a known socket: %v, %v", panes, err)
	}
	if _, err := source.ListPanes(context.Background(), "/s/none"); !errors.Is(err, tmux.ErrNoServer) {
		t.Errorf("an unknown socket: %v", err)
	}
}

// startServer starts a tmux server on a disposable socket in its own directory, with one session that runs
// `sleep`, and returns the directory and the socket path. It kills the server when the test ends.
func startServer(t *testing.T) (dir, socket string) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed: these tests run against real tmux")
	}
	var random [6]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	// A short path: a socket path is limited to about 100 bytes.
	dir, err := os.MkdirTemp("/tmp", "lt-"+hex.EncodeToString(random[:2]))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket = filepath.Join(dir, "sock")
	run := func(args ...string) {
		t.Helper()
		out, err := exec.Command("tmux", append([]string{"-u", "-f", "/dev/null", "-S", socket}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	tmuxtest.Own(t, socket)
	run("new-session", "-d", "-s", "disc", "sleep", "300")
	run("set-option", "-t", "=disc:", "@lab_lane", "01JF2AAAAAAAAAAAAAAAAAAAAA")
	run("new-window", "-t", "=disc:", "sleep", "300")

	return dir, socket
}

func TestListerAndSocketsOnRealTmux(t *testing.T) {
	dir, socket := startServer(t)
	source := tmux.NewSource(dir, labtmux.Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	panes, err := source.ListPanes(ctx, socket)
	if err != nil {
		t.Fatal(err)
	}
	if len(panes) != 2 {
		t.Fatalf("panes = %+v", panes)
	}
	for _, p := range panes {
		if p.SocketPath != socket || p.Session != "disc" || p.PID == 0 || p.Lane != "01JF2AAAAAAAAAAAAAAAAAAAAA" || p.Dead {
			t.Errorf("pane = %+v", p)
		}
		if !strings.HasPrefix(p.Target(), "disc:@") || !strings.Contains(p.Target(), ".%") {
			t.Errorf("target = %s", p.Target())
		}
		if p.Console() {
			t.Errorf("a pane on socket %q is not the console's", socket)
		}
	}

	sockets, err := source.Sockets(ctx)
	if err != nil || !reflect.DeepEqual(sockets, []string{socket}) {
		t.Errorf("sockets = %v, %v", sockets, err)
	}

	// A regular file and a stale socket are skipped or answer "no server".
	if err := os.WriteFile(filepath.Join(dir, "notasocket"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if sockets, _ := tmux.Sockets(dir); len(sockets) != 1 {
		t.Errorf("a regular file counted as a socket: %v", sockets)
	}
	if _, err := source.ListPanes(ctx, filepath.Join(dir, "missing")); !errors.Is(err, tmux.ErrNoServer) {
		t.Errorf("a socket with no server: %v", err)
	}
}

func TestSocketsOfAMissingDirectory(t *testing.T) {
	sockets, err := tmux.Sockets(filepath.Join(t.TempDir(), "absent"))
	if err != nil || sockets != nil {
		t.Errorf("sockets = %v, %v", sockets, err)
	}
}

func TestDeadSocketSkipsTmuxAndRetainsFile(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "socket-probe-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "server")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	source := tmux.NewSource(dir, labtmux.Options{Binary: filepath.Join(dir, "must-not-execute")})
	for range 2 {
		if _, err := source.ListPanes(context.Background(), socket); !errors.Is(err, tmux.ErrNoServer) {
			t.Fatalf("dead socket: %v", err)
		}
	}
	if _, err := os.Lstat(socket); err != nil {
		t.Fatalf("discovery removed socket: %v", err)
	}
}
