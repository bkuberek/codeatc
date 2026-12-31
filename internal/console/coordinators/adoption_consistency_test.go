package coordinators_test

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestCoordinatorAdoptionMustReleaseStandingRoleFirst(t *testing.T) {
	r := newRig(t)
	coordinators.StopSupervisor(r.coord)
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "lyra", "supervised", nil)
	r.role("lyra", map[string]any{"slug": "planner", "name": "Planner", "lifecycle": "standing", "home": "lyra"})
	lane := alpha.beat(r.observedRow(100, p.ID))[100]
	got := r.do(http.MethodPut, "/v1/projects/lyra/roles/planner/session", map[string]string{"lane_id": lane})
	if got.status != http.StatusOK {
		t.Fatalf("planner adoption: %d %s", got.status, got.body)
	}
	got = r.do(http.MethodPut, "/v1/projects/lyra/coordinator", map[string]string{"lane_id": lane})
	role, err := r.st.FindRole(t.Context(), p.ID, "planner")
	if err != nil {
		t.Fatal(err)
	}
	s, err := r.st.GetSession(t.Context(), lane)
	if err != nil {
		t.Fatal(err)
	}
	if got.status != http.StatusBadRequest || !strings.Contains(string(got.body), "release it first") {
		t.Errorf("coordinator adoption accepted planner: status=%d session.role=%s planner.lane=%s", got.status, s.Role, deref(role.LaneID))
	}
	if got := r.do(http.MethodDelete, "/v1/projects/lyra/coordinator", nil); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	s, err = r.st.GetSession(t.Context(), lane)
	if err != nil {
		t.Fatal(err)
	}
	role, err = r.st.FindRole(t.Context(), p.ID, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if deref(role.LaneID) != lane || s.Role != "planner" {
		t.Errorf("after coordinator release planner still names lane whose role is %s", s.Role)
	}
}

func TestAdoptionMustRecheckManualInTransaction(t *testing.T) {
	var armed atomic.Bool
	var r *rig
	var callbackErr error
	r = newRigWithStore(t, []store.Option{store.WithQueryHook(func(_ context.Context, query string, _ []any) {
		// This is adoptable's last query before the adoption transaction.
		if strings.Contains(query, "WHERE coordinator_lane_id = $1") && armed.Swap(false) {
			got := r.do(http.MethodPatch, "/v1/projects/lyra", map[string]any{"autonomy": "manual"})
			if got.status != http.StatusOK {
				callbackErr = protocol.Invalid("manual change: %d", got.status)
			}
		}
	})})
	coordinators.StopSupervisor(r.coord)
	alpha := r.machine("alpha")
	p := roleProject(r, "lyra", "supervised", nil)
	lane := alpha.beat(r.observedRow(100, p.ID))[100]
	armed.Store(true)
	got := r.do(http.MethodPut, "/v1/projects/lyra/coordinator", map[string]string{"lane_id": lane})
	if armed.Load() {
		t.Fatal("query hook did not run")
	}
	if callbackErr != nil {
		t.Fatal(callbackErr)
	}
	cur, err := r.st.GetProject(t.Context(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.Autonomy != store.AutonomyManual {
		t.Fatalf("autonomy=%s", cur.Autonomy)
	}
	if got.status != http.StatusBadRequest || !strings.Contains(string(got.body), "manual level") || cur.CoordinatorLaneID != nil {
		t.Errorf("adoption after manual returned %d; manual project coordinator=%s", got.status, deref(cur.CoordinatorLaneID))
	}
}

func TestAdoptionMustRecheckStandingRoleInTransaction(t *testing.T) {
	var armed atomic.Bool
	var r *rig
	var callbackErr error
	var lane string
	r = newRigWithStore(t, []store.Option{store.WithQueryHook(func(_ context.Context, query string, _ []any) {
		// This is adoptable's last query before the adoption transaction.
		if strings.Contains(query, "WHERE coordinator_lane_id = $1") && armed.Swap(false) {
			got := r.do(http.MethodPut, "/v1/projects/lyra/roles/planner/session", map[string]string{"lane_id": lane})
			if got.status != http.StatusOK {
				callbackErr = protocol.Invalid("role adoption: %d", got.status)
			}
		}
	})})
	coordinators.StopSupervisor(r.coord)
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "lyra", "supervised", nil)
	r.role("lyra", map[string]any{"slug": "planner", "name": "Planner", "lifecycle": "standing", "home": "lyra"})
	lane = alpha.beat(r.observedRow(100, p.ID))[100]
	armed.Store(true)
	got := r.do(http.MethodPut, "/v1/projects/lyra/coordinator", map[string]string{"lane_id": lane})
	if armed.Load() {
		t.Fatal("query hook did not run")
	}
	if callbackErr != nil {
		t.Fatal(callbackErr)
	}
	cur, err := r.st.GetProject(t.Context(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	role, err := r.st.FindRole(t.Context(), p.ID, "planner")
	if err != nil {
		t.Fatal(err)
	}
	session, err := r.st.GetSession(t.Context(), lane)
	if err != nil {
		t.Fatal(err)
	}
	if got.status != http.StatusBadRequest || !strings.Contains(string(got.body), "release it first") || cur.CoordinatorLaneID != nil || deref(role.LaneID) != lane || session.Role != "planner" {
		t.Fatalf("adoption after role change returned %d; coordinator=%s role=%s planner=%s", got.status, deref(cur.CoordinatorLaneID), session.Role, deref(role.LaneID))
	}
}
