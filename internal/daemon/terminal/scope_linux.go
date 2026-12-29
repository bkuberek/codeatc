package terminal

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
)

type systemScopes struct{}

func (systemScopes) Pane(pid int) string {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return ""
	}
	stat, err := proc.ParseStat(string(data))
	if err != nil {
		return ""
	}
	return dedicatedScope(launchScope(pid), launchScope(stat.PPID), launchScope(os.Getpid()))
}

func dedicatedScope(pane, parent, caller string) string {
	if !validScope(pane) || pane == parent || pane == caller {
		return ""
	}
	return pane
}

func (systemScopes) Alive(scope string) bool { return scopeAlive(scope) }

func (systemScopes) Stop(ctx context.Context, scope string) error {
	if scope != "" && scope == launchScope(os.Getpid()) {
		return fmt.Errorf("refusing to stop the daemon's own scope")
	}
	return stopScope(ctx, scope)
}

// launchScope accepts only a dedicated tmux pane scope, never a shared user service.
func launchScope(pid int) string {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cgroup"))
	if err != nil {
		return ""
	}
	return paneScope(string(data))
}

func paneScope(data string) string {
	for line := range strings.SplitSeq(data, "\n") {
		_, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		_, path, ok := strings.Cut(rest, ":")
		if ok && validScope(path) {
			return path
		}
	}
	return ""
}

func validScope(path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsAny(path, "\n\r\x00") {
		return false
	}
	name := filepath.Base(path)
	return strings.HasPrefix(name, "tmux-spawn-") && strings.HasSuffix(name, ".scope") && len(name) > len("tmux-spawn-.scope")
}

func scopeAlive(scope string) bool {
	if !validScope(scope) {
		return false
	}
	data, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", scope, "cgroup.events"))
	return err == nil && strings.Contains(string(data), "populated 1")
}

func stopScope(ctx context.Context, scope string) error {
	return stopScopeUsing(ctx, scope, scopeAlive, execRun)
}

func stopScopeUsing(ctx context.Context, scope string, alive func(string) bool, run RunFunc) error {
	if !validScope(scope) || !alive(scope) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Killing the entire unit covers children that changed session, parent or process group.
	unit := filepath.Base(scope)
	if _, err := run(ctx, "systemctl", "--user", "kill", "--kill-whom=all", "--signal=KILL", unit); err != nil && alive(scope) {
		return fmt.Errorf("kill the launch scope: %w", err)
	}
	if _, err := run(ctx, "systemctl", "--user", "stop", unit); err != nil && alive(scope) {
		return fmt.Errorf("stop the launch scope: %w", err)
	}
	return nil
}
