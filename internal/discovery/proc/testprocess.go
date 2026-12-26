package proc

import (
	"context"
	"errors"
	"path/filepath"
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
}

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
	next := map[testProcessIdentity]environmentObservation{}
	excluded := map[int]bool{}
	for _, p := range table.All() {
		if p.Comm != "claude" && p.Comm != "codex" && p.Comm != "node" {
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
			excluded[p.PID] = true
			for _, pid := range table.Descendants(p.PID) {
				excluded[pid] = true
			}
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

// Probe reads one process through the filtered source. A test process stays a process: the probe answers whether a
// PID runs, and a session of a test process is never one discovery reported.
func (s *testFiltered) Probe(ctx context.Context, pid int) (Proc, error) {
	prober, ok := s.Source.(Prober)
	if !ok {
		return Proc{}, errNoProbe
	}
	return prober.Probe(ctx, pid)
}

// errNoProbe says a source cannot read one process alone.
var errNoProbe = errors.New("the process source cannot probe one process")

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
