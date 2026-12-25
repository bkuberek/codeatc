// Package tmuxtest owns disposable tmux servers and their pane processes.
package tmuxtest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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
// Own so that producers stop before this cleanup runs.
func Own(t testing.TB, socket string) {
	t.Helper()
	CheckRemoved(t, socket)
	t.Cleanup(func() { Stop(t, socket) })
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
	// Use a fresh deadline: process inspection may already have exhausted its own.
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, "tmux", "-S", socket, "kill-server").Run()
		if err := os.Remove(socket); err != nil && !os.IsNotExist(err) {
			t.Errorf("remove test tmux socket %s: %v", socket, err)
		}
		checkRemoved(t, socket)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "tmux", "-S", socket, "list-panes", "-a", "-F", "#{pane_pid}").Output()
	table, err := source.Table(ctx)
	if err != nil {
		t.Errorf("read test process table: %v", err)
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
			t.Errorf("verify test processes: %v", err)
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
			t.Errorf("test tmux server or pane process survived cleanup on %s", socket)
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
}
