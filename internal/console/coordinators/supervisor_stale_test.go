package coordinators_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// liveCoordinators lists the project's live sessions whose role is coordinator: every one of them may launch, stop and
// command the project's workers (coordinatorProject reads the role).
func (r *rig) liveCoordinators(projectID string) []string {
	r.t.Helper()
	sessions, err := r.st.ListSessions(r.t.Context(), store.SessionFilter{ProjectID: projectID, Live: true, Limit: 100})
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, s := range sessions {
		if s.Role == store.RoleCoordinator {
			out = append(out, fmt.Sprintf("lane:%s (generation %d, %s)", s.LaneID, s.Generation, s.State))
		}
	}
	return out
}

func (r *rig) projectRow(id string) store.Project {
	r.t.Helper()
	p, err := r.st.GetProject(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return p
}

// endedCoordinator starts the project's coordinator through the owner's route, runs it, and ends it on its own,
// with the module's loop stopped so that only the test drives the supervisor.
func (r *rig) endedCoordinator(slug string, alpha *machine) store.Session {
	r.t.Helper()
	s := r.startCoordinator(slug, nil)
	r.runCoordinator(alpha, s, "c-1", nil)
	return r.end(s.LaneID)
}

// superviseAll lists the projects, then looks after each. The owner adopts another session as the coordinator in
// between (allowed: the launched coordinator has ended). The step relaunches the old lane anyway, as a coordinator,
// because nothing in the relaunch's transaction checks that the project still names it: the project now has two live
// coordinators, both allowed atc_launch and atc_stop.
func TestSupervisorRestartsACoordinatorTheOwnerReplaced(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	gamma := r.machine("gamma")
	p := r.project(map[string]any{
		"slug": "eps", "name": "Epsilon", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eps"}},
		"autonomy": "autonomous", "coordinator_provider": "claude",
	})
	coordinators.StopSupervisor(r.coord)
	adoptee := gamma.beat(r.observedRow(100, p.ID))[100]
	old := r.endedCoordinator("eps", alpha)

	read := r.projectRow(p.ID) // superviseAll's ListProjects
	if got := r.do(http.MethodPut, "/v1/projects/eps/coordinator", map[string]string{"lane_id": adoptee}); got.status != http.StatusOK {
		t.Fatalf("adopt = %d %s", got.status, got.body)
	}
	if err := coordinators.SuperviseRead(t.Context(), r.coord, read, nil, false); err != nil {
		t.Fatal(err)
	}
	if got := r.liveCoordinators(p.ID); len(got) != 1 {
		t.Fatalf("the project names lane:%s, and has %d live coordinators: %v", adoptee, len(got), got)
	}
	if s, _ := r.st.GetSession(t.Context(), old.LaneID); s.Live() {
		t.Fatalf("the replaced coordinator was restarted: generation %d, %s, role %s", s.Generation, s.State, s.Role)
	}
}

// The owner releases the ended coordinator between superviseAll's read and the step: the project has none after it,
// and the console starts none a project lacks. The step relaunches the released lane.
func TestSupervisorRestartsACoordinatorTheOwnerReleased(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{
		"slug": "eps", "name": "Epsilon", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eps"}},
		"autonomy": "autonomous", "coordinator_provider": "claude",
	})
	coordinators.StopSupervisor(r.coord)
	old := r.endedCoordinator("eps", alpha)

	read := r.projectRow(p.ID)
	if got := r.do(http.MethodDelete, "/v1/projects/eps/coordinator", nil); got.status != http.StatusOK {
		t.Fatalf("release = %d %s", got.status, got.body)
	}
	if err := coordinators.SuperviseRead(t.Context(), r.coord, read, nil, false); err != nil {
		t.Fatal(err)
	}
	if s, _ := r.st.GetSession(t.Context(), old.LaneID); s.Live() {
		t.Fatalf("the released coordinator was restarted: generation %d, %s, role %s; project coordinator %v",
			s.Generation, s.State, s.Role, r.projectRow(p.ID).CoordinatorLaneID)
	}
}

// The owner pauses the project between superviseAll's read and the step: a paused project restarts no coordinator.
func TestSupervisorRestartsTheCoordinatorOfAProjectPausedMeanwhile(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{
		"slug": "eps", "name": "Epsilon", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eps"}},
		"autonomy": "autonomous", "coordinator_provider": "claude",
	})
	coordinators.StopSupervisor(r.coord)
	old := r.endedCoordinator("eps", alpha)

	read := r.projectRow(p.ID)
	if got := r.do(http.MethodPost, "/v1/projects/eps/pause", nil); got.status != http.StatusOK {
		t.Fatalf("pause = %d %s", got.status, got.body)
	}
	if err := coordinators.SuperviseRead(t.Context(), r.coord, read, nil, false); err != nil {
		t.Fatal(err)
	}
	if s, _ := r.st.GetSession(t.Context(), old.LaneID); s.Live() {
		t.Fatalf("the coordinator of the paused project was restarted: generation %d, %s", s.Generation, s.State)
	}
}

// The owner turns hands-off on between superviseAll's read and the step: hands-off restarts no coordinator.
func TestSupervisorRestartsACoordinatorUnderHandsOffTurnedOnMeanwhile(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{
		"slug": "eps", "name": "Epsilon", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eps"}},
		"autonomy": "autonomous", "coordinator_provider": "claude",
	})
	coordinators.StopSupervisor(r.coord)
	old := r.endedCoordinator("eps", alpha)

	read := r.projectRow(p.ID)
	if got := r.do(http.MethodPost, "/v1/hands-off", map[string]bool{"on": true}); got.status != http.StatusOK {
		t.Fatalf("hands-off = %d %s", got.status, got.body)
	}
	if err := coordinators.SuperviseRead(t.Context(), r.coord, read, nil, false); err != nil {
		t.Fatal(err)
	}
	if s, _ := r.st.GetSession(t.Context(), old.LaneID); s.Live() {
		t.Fatalf("the coordinator was restarted under hands-off: generation %d, %s", s.Generation, s.State)
	}
}

// A standing role goes through the same step: the owner releases its ended session between superviseAll's read of
// the roles and the step, and the step must not relaunch the released lane.
func TestSupervisorRestartsAStandingRoleTheOwnerReleased(t *testing.T) {
	r := newRig(t)
	r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "lyra", "autonomous", nil)
	r.role("lyra", map[string]any{"slug": "planner", "name": "Planner", "lifecycle": "standing", "home": "lyra"})
	coordinators.StopSupervisor(r.coord)
	started := r.do(http.MethodPost, "/v1/projects/lyra/roles/planner/start", map[string]any{})
	if started.status != http.StatusCreated {
		t.Fatalf("start = %d %s", started.status, started.body)
	}
	var lane struct {
		LaneID string `json:"lane_id"`
	}
	started.json(t, &lane)
	if _, _, err := r.st.EndSession(t.Context(), lane.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}

	read := r.projectRow(p.ID)
	roles, err := r.st.ListLiveRoles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := r.do(http.MethodDelete, "/v1/projects/lyra/roles/planner/session", nil); got.status != http.StatusOK {
		t.Fatalf("release = %d %s", got.status, got.body)
	}
	if err := coordinators.SuperviseRead(t.Context(), r.coord, read, roles, false); err != nil {
		t.Fatal(err)
	}
	if s, _ := r.st.GetSession(t.Context(), lane.LaneID); s.Live() {
		t.Fatalf("the released planner was restarted: generation %d, %s, role %s", s.Generation, s.State, s.Role)
	}
}

// The supervisor's step still restarts an ended coordinator when nothing changed after superviseAll's read.
func TestSupervisorRestartsAnUnchangedCoordinator(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{
		"slug": "eps", "name": "Epsilon", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eps"}},
		"autonomy": "autonomous", "coordinator_provider": "claude",
	})
	coordinators.StopSupervisor(r.coord)
	old := r.endedCoordinator("eps", alpha)
	if err := coordinators.SuperviseRead(t.Context(), r.coord, r.projectRow(p.ID), nil, false); err != nil {
		t.Fatal(err)
	}
	if s, _ := r.st.GetSession(t.Context(), old.LaneID); s.Generation != 2 || s.State != store.StatePending || s.Role != store.RoleCoordinator {
		t.Fatalf("not restarted: generation %d, %s, role %s", s.Generation, s.State, s.Role)
	}
}
