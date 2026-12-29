package terminal_test

import (
	"context"
	"fmt"
	"os"
	"sync"
	"syscall"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

type isolatedScopes struct {
	mu      sync.Mutex
	units   map[int]string
	alive   map[string]bool
	stopped []string
}

func (s *isolatedScopes) Pane(pid int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	unit := fmt.Sprintf("atc-test-%d.scope", pid)
	s.units[pid], s.alive[unit] = unit, true
	return unit
}

func (s *isolatedScopes) Alive(unit string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alive[unit]
}

func (s *isolatedScopes) Members(string) ([]int, error) { return nil, nil }

func (s *isolatedScopes) Stop(_ context.Context, unit string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if unit == "" {
		return nil
	}
	if !s.alive[unit] {
		return fmt.Errorf("unexpected scope: %s", unit)
	}
	s.stopped = append(s.stopped, unit)
	s.alive[unit] = false
	return nil
}

func TestManagedStopOnlyStopsRecordedPaneScope(t *testing.T) {
	s := &isolatedScopes{units: map[int]string{}, alive: map[string]bool{}}
	r := newRig(t, func(o *rigOptions) { o.scopes = s })
	a := r.launchItem(r.newRepo("alpha"))
	startedA := r.launched(a)
	b := r.launchItem(r.newRepo("beta"))
	startedB := r.launched(b)
	r.applyStop(stopItem(a, startedA, protocol.StopKill))
	r.waitEvent(protocol.EventSessionStopped, 1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, found := s.units[os.Getpid()]; found {
		t.Fatal("scope resolution used the test process")
	}
	if len(s.units) != 2 || s.units[startedA.PID] == "" || s.units[startedB.PID] == "" {
		t.Fatalf("scope resolution did not use the launched pane PIDs: %v", s.units)
	}
	if len(s.stopped) != 1 || s.stopped[0] != s.units[startedA.PID] || !s.alive[s.units[startedB.PID]] {
		t.Fatalf("stop crossed lane scopes: %v", s.stopped)
	}
	if err := syscall.Kill(startedB.PID, 0); err != nil {
		t.Fatalf("lane B was stopped: %v", err)
	}
}
