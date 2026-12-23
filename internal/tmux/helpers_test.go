package tmux_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/tmux"
)

// requireTmux skips a test, with a clear reason, when tmux is not installed. CI installs it.
func requireTmux(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed: these tests run against real tmux")
	}
}

// newConsole returns an adapter for a disposable server on a socket named `lab-test-<random>`, and kills that
// server when the test ends. It never touches the default socket, `codeatc` or `lab-console-pilot`.
func newConsole(t *testing.T) *tmux.Console {
	t.Helper()
	requireTmux(t)
	var random [6]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	name := "lab-test-" + hex.EncodeToString(random[:])
	console, err := tmux.NewConsole(tmux.Options{SocketName: name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := console.KillServer(ctx); err != nil {
			t.Errorf("kill the test server %s: %v", name, err)
		}
		// A server that ends leaves its socket file behind, and a test must leave nothing.
		_ = os.Remove(socketFile(name))
	})
	return console
}

// socketFile is where tmux puts the socket of `-L name`: the socket directory of this user, which is
// $TMUX_TMPDIR (or /tmp) and tmux-<uid>.
func socketFile(name string) string {
	dir := os.Getenv("TMUX_TMPDIR")
	if dir == "" {
		dir = "/tmp"
	}
	return filepath.Join(dir, fmt.Sprintf("tmux-%d", os.Getuid()), name)
}

// shell is a command that runs a script with sh, as a pane's command of two or more words.
func shell(script string) []string { return []string{"/bin/sh", "-c", script} }

// waitFor polls until the condition holds or five seconds pass.
func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// screenHas says whether a session's screen holds a substring.
func screenHas(ctx context.Context, console *tmux.Console, name, want string) bool {
	screen, err := console.Capture(ctx, name)
	return err == nil && strings.Contains(screen, want)
}
