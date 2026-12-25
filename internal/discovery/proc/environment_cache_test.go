package proc

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type countedEnvironmentSource struct {
	*Static
	reads, markerReads, laneReads atomic.Int64
	marked                        bool
	fail                          bool
	project                       string
}

func (s *countedEnvironmentSource) environment(context.Context, int) (environmentObservation, error) {
	s.reads.Add(1)
	if s.fail {
		return environmentObservation{}, errors.New("unreadable")
	}
	return environmentObservation{test: s.marked, lane: LaneEnvironment{Project: s.project}, laneKnown: true}, nil
}

func (s *countedEnvironmentSource) TestProcess(context.Context, int) (bool, error) {
	s.markerReads.Add(1)
	return false, nil
}
func (s *countedEnvironmentSource) LaneEnvironment(ctx context.Context, pid int) (LaneEnvironment, error) {
	s.laneReads.Add(1)
	observation, err := s.environment(ctx, pid)
	return observation.lane, err
}

func TestEnvironmentCacheSharesLaneAndMarkerRead(t *testing.T) {
	provider := Proc{PID: 42, Start: time.Unix(1, 0), StartKey: "1", Comm: "claude", Exe: "/opt/bin/claude"}
	source := &countedEnvironmentSource{Static: &Static{Procs: NewTable([]Proc{provider})}, project: "example"}
	filtered := &testFiltered{Source: source}
	check := func() {
		t.Helper()
		if _, err := filtered.Table(t.Context()); err != nil {
			t.Error(err)
		}
		lane, err := filtered.LaneEnvironment(t.Context(), 42)
		if err != nil || lane.Project != source.project {
			t.Error("shared cache lost lane metadata")
		}
	}
	check()
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			for range 20 {
				check()
			}
		})
	}
	workers.Wait()
	if source.reads.Load() != 1 || source.markerReads.Load() != 0 || source.laneReads.Load() != 0 {
		t.Fatal("filtering and lane attribution did not share one read")
	}
	provider.Start, provider.StartKey = time.Unix(2, 0), "2"
	source.Procs = NewTable([]Proc{provider})
	source.project = "beta"
	check()
	if source.reads.Load() != 2 {
		t.Fatal("PID reuse kept cached lane metadata")
	}
	provider.Exe = "/opt/example/claude"
	source.Procs = NewTable([]Proc{provider})
	check()
	if source.reads.Load() != 3 {
		t.Fatal("executable change kept cached lane metadata")
	}
	source.Procs = NewTable(nil)
	if _, err := filtered.Table(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(filtered.decisions) != 0 {
		t.Fatal("exited process retained lane metadata")
	}
	source.Procs = NewTable([]Proc{provider})
	source.fail = true
	if _, err := filtered.Table(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(filtered.decisions) != 0 {
		t.Fatal("failed read cached")
	}
	source.fail = false
	check()
	if source.reads.Load() != 5 {
		t.Fatal("failed environment read was not retried")
	}
	provider.Exe = "/opt/marked/claude"
	source.marked = true
	source.Procs = NewTable([]Proc{provider, {PID: 43, PPID: 42, Comm: "sh"}})
	table, err := filtered.Table(t.Context())
	if err != nil || table.Len() != 0 || source.reads.Load() != 6 {
		t.Fatal("shared environment read lost test-provider or descendant exclusion")
	}
}
