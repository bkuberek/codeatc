package proc

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Production excludes test providers without changing the process source used by
// launch management or explicitly supplied integration fixtures.
func Production() Source { return &testFiltered{Source: System()} }

type testProcessIdentity struct {
	pid                 int
	start               time.Time
	startKey, exe, comm string
}

// environmentObservation contains no raw environment or command arguments.
type environmentObservation struct {
	test      bool
	lane      LaneEnvironment
	laneKnown bool
}

type environmentSource interface {
	environment(context.Context, int) (environmentObservation, error)
}

type testFiltered struct {
	Source
	mu        sync.Mutex
	decisions map[testProcessIdentity]environmentObservation
	// tempRoots are the temporary directories (nil: TempRoots()).
	tempRoots []string
}

// TempRoots are the directories where tests build fake agents and copy tmux: atcd's os.TempDir() and the system
// temporary directories of Linux and macOS. No real Claude Code, Codex or tmux runs from them.
func TempRoots() []string {
	roots := []string{"/tmp", "/var/tmp", "/private/tmp", "/var/folders", "/private/var/folders"}
	if dir := filepath.Clean(os.TempDir()); filepath.IsAbs(dir) && !slices.Contains(roots, dir) {
		roots = append(roots, dir)
	}
	return roots
}

// underTemp says an executable path lies in one of the temporary directories. Linux names a deleted executable
// with the suffix " (deleted)".
func underTemp(exe string, roots []string) bool {
	exe = strings.TrimSuffix(exe, " (deleted)")
	if !filepath.IsAbs(exe) {
		return false
	}
	exe = filepath.Clean(exe)
	for _, root := range roots {
		if exe == root || strings.HasPrefix(exe, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// temporaryProvider says a provider process is a test's by its executables: its own lies in a temporary directory,
// or that of its tmux server, the nearest ancestor that is tmux, does (session-discovery.md, "Test process
// isolation"). No other ancestor counts: an IDE run from an AppImage mounts under /tmp/.mount_*, and the agents of
// its terminal are real.
func temporaryProvider(table *Table, p Proc, roots []string) bool {
	if underTemp(p.Exe, roots) {
		return true
	}
	pid := p.PPID
	for range maxAncestors {
		parent, ok := table.Get(pid)
		if !ok || parent.PID == parent.PPID {
			return false
		}
		if strings.HasPrefix(filepath.Base(parent.Comm), "tmux") || filepath.Base(strings.TrimSuffix(parent.Exe, " (deleted)")) == "tmux" {
			return underTemp(parent.Exe, roots)
		}
		pid = parent.PPID
	}
	return false
}

// maxAncestors is how far up a provider's tmux server is looked for, as discovery keeps 8 ancestors of a session.
const maxAncestors = 8

func (s *testFiltered) Table(ctx context.Context) (*Table, error) {
	table, err := s.Source.Table(ctx)
	if err != nil {
		return nil, err
	}
	reader, ok := s.Source.(interface {
		TestProcess(context.Context, int) (bool, error)
	})
	if !ok {
		return table, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	roots := s.tempRoots
	if roots == nil {
		roots = TempRoots()
	}
	next := map[testProcessIdentity]environmentObservation{}
	excluded := map[int]bool{}
	exclude := func(pid int) {
		excluded[pid] = true
		for _, child := range table.Descendants(pid) {
			excluded[child] = true
		}
	}
	for _, p := range table.All() {
		if p.Comm != "claude" && p.Comm != "codex" && p.Comm != "node" {
			continue
		}
		if temporaryProvider(table, p, roots) {
			exclude(p.PID)
			continue
		}
		key := testProcessIdentity{pid: p.PID, start: p.Start, startKey: p.StartKey, exe: p.Exe, comm: p.Comm}
		observation, known := s.decisions[key]
		if !known {
			var err error
			if combined, ok := s.Source.(environmentSource); ok {
				observation, err = combined.environment(ctx, p.PID)
			} else {
				observation.test, err = reader.TestProcess(ctx, p.PID)
			}
			if err != nil {
				continue
			}
		}
		next[key] = observation
		if observation.test {
			exclude(p.PID)
		}
	}
	s.decisions = next
	var kept []Proc
	for _, p := range table.All() {
		if !excluded[p.PID] {
			kept = append(kept, p)
		}
	}
	return NewTable(kept), nil
}

// TestEnvironment inspects only marker names and the socket field, never values
// of other environment variables. Entries must be NUL-delimited, as procfs and
// KERN_PROCARGS2 provide them; spaces and newlines belong to values.
func TestEnvironment(environment string) bool {
	for _, entry := range strings.Split(environment, "\x00") {
		if strings.HasPrefix(entry, "ATC_FAKE_AGENT=") {
			return true
		}
		if tmux, ok := strings.CutPrefix(entry, "TMUX="); ok {
			socket, _, _ := strings.Cut(tmux, ",")
			name := filepath.Base(socket)
			if name == "labtest" || name == "queue-launch" || strings.HasPrefix(name, "lab-test-") {
				return true
			}
		}
	}
	return false
}
