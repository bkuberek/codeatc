package coordinators_test

import (
	"strings"
	"sync"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/store"
)

// Two starts of a project's coordinator overlap: the owner's request (restartCoordinator) reads the project, which
// has no coordinator; another start (a second click, or a schedule's coordinator action through StartTx) commits a
// coordinator; the first request goes on with what it read. "The start is refused while the project has a
// coordinator that runs", but nothing in launchCoordinator's transaction reads the project again: it launches a second
// lane and overwrites coordinator_lane_id, so the first coordinator runs on, orphaned yet still of role coordinator.
func TestOverlappingStartsLaunchTwoCoordinators(t *testing.T) {
	r := newRig(t)
	r.machine("alpha")
	p := r.project(map[string]any{
		"slug": "eps", "name": "Epsilon", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eps"}},
		"autonomy": "autonomous", "coordinator_provider": "claude",
	})
	coordinators.StopSupervisor(r.coord)

	read := r.projectRow(p.ID) // the first request's liveProject
	first := r.startCoordinator("eps", nil)
	second, err := r.coord.Start(t.Context(), read, coordinators.StartRequest{}, store.OwnerActor(ownerLogin))
	if err == nil {
		t.Errorf("a second start went through while lane:%s runs: lane:%s", first.LaneID, second.LaneID)
	}
	if got := r.liveCoordinators(p.ID); len(got) != 1 {
		t.Fatalf("the project names %s and has %d live coordinators: %v", deref(r.projectRow(p.ID).CoordinatorLaneID), len(got), got)
	}
}

// Several starts of a project's coordinator run at once, each from the project as it read it before any committed:
// exactly one launches, and every other is refused because the coordinator it launched runs.
func TestConcurrentStartsLaunchOneCoordinator(t *testing.T) {
	r := newRig(t)
	r.machine("alpha")
	p := r.project(map[string]any{
		"slug": "eps", "name": "Epsilon", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eps"}},
		"autonomy": "autonomous", "coordinator_provider": "claude",
	})
	coordinators.StopSupervisor(r.coord)

	read := r.projectRow(p.ID)
	const starts = 6
	errs := make(chan error, starts)
	var ready sync.WaitGroup
	ready.Add(starts)
	gate := make(chan struct{})
	for range starts {
		go func() {
			ready.Done()
			<-gate
			_, err := r.coord.Start(t.Context(), read, coordinators.StartRequest{}, store.OwnerActor(ownerLogin))
			errs <- err
		}()
	}
	ready.Wait()
	close(gate)
	launched := 0
	for range starts {
		err := <-errs
		switch {
		case err == nil:
			launched++
		case !strings.Contains(err.Error(), "is running"):
			t.Errorf("a start failed with %v, want a refusal because the coordinator runs", err)
		}
	}
	if launched != 1 {
		t.Errorf("%d starts launched a coordinator, want 1", launched)
	}
	if got := r.liveCoordinators(p.ID); len(got) != 1 {
		t.Fatalf("the project names %s and has %d live coordinators: %v", deref(r.projectRow(p.ID).CoordinatorLaneID), len(got), got)
	}
}

// A project names a lane whose session is gone (retention deletes ended sessions after 400 days, and
// projects.coordinator_lane_id has no foreign key). The owner's start reads that row and launches, as it did
// before the recheck: the recheck compares with what the start read on the project, not with the session it found.
func TestStartLaunchesWhenTheProjectNamesADeletedLane(t *testing.T) {
	r := newRig(t)
	r.machine("alpha")
	p := r.project(map[string]any{
		"slug": "eps", "name": "Epsilon", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eps"}},
		"autonomy": "autonomous", "coordinator_provider": "claude",
	})
	coordinators.StopSupervisor(r.coord)
	if err := r.st.RawExec(t.Context(), "UPDATE projects SET coordinator_lane_id = 'gone-lane' WHERE id = $1", p.ID); err != nil {
		t.Fatal(err)
	}

	s, err := r.coord.Start(t.Context(), r.projectRow(p.ID), coordinators.StartRequest{}, store.OwnerActor(ownerLogin))
	if err != nil {
		t.Fatalf("a start was refused for a project that names a deleted lane: %v", err)
	}
	if got := deref(r.projectRow(p.ID).CoordinatorLaneID); got != s.LaneID {
		t.Errorf("the project names %q, want the new lane %s", got, s.LaneID)
	}
}
