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

// Own must be called before starting a server. Register daemon shutdown after
// Own so that producers stop before this cleanup runs.
func Own(t *testing.T, socket string) {
	t.Helper()
	t.Cleanup(func() { Stop(t, socket) })
}

// Stop kills the exact test socket and any pane descendants that ignore hangup.
// Re-captured process identities prevent PID reuse from targeting another process.
func Stop(t *testing.T, socket string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "tmux", "-S", socket, "list-panes", "-a", "-F", "#{pane_pid}").Output()
	source := proc.System()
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
			_ = os.Remove(socket)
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
