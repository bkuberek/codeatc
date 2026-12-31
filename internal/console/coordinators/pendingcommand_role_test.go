package coordinators_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// X113: a coordinator's when_idle command is authorized when it is queued. The owner then makes the worker a standing
// role's session, which the coordinator may no longer command (roles.md, "Who may do what"): the role change drops the
// command, so desired state no longer hands the coordinator's /clear to the session's atcd.
func TestPendingCommandIsDroppedWhenItsWorkerIsAdoptedIntoAStandingRole(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}},
		"autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateIdle, "turn_finished")
	launched, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Name: "example-fix", Prompt: "fix it"})
	if err != nil {
		t.Fatal(err)
	}
	worker := r.started(launched, store.StateWorking, "")

	queued, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: worker.LaneID, Command: "/clear", WhenIdle: true})
	if err != nil || queued.CommandID == "" {
		t.Fatalf("queued /clear = %+v, %v", queued, err)
	}

	r.role("lyra", map[string]any{"slug": "planner", "name": "Planner", "lifecycle": "standing", "home": "lyra"})
	if got := r.do(http.MethodPut, "/v1/projects/lyra/roles/planner/session", map[string]string{"lane_id": worker.LaneID, "brief": "You plan."}); got.status != http.StatusOK {
		t.Fatalf("adopt into the planner role = %d %s", got.status, got.body)
	}
	if s, _ := r.st.GetSession(t.Context(), worker.LaneID); s.Role != "planner" || s.State == store.StateEnded {
		t.Fatalf("the adopted session = role %s state %s", s.Role, s.State)
	}
	// The console's own rule now refuses the coordinator this session.
	if _, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: worker.LaneID, Command: "/clear", WhenIdle: true}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("a new atc_command to the planner = %v, want forbidden", err)
	}
	for _, c := range alpha.commandsOf() {
		if c.LaneID == worker.LaneID {
			t.Errorf("desired state still carries the coordinator's %s (command %s) for lane %s, now the planner's session: "+
				"its atcd types it when the planner is idle", c.Text, c.ID, c.LaneID)
		}
	}
	assertCommandDropped(t, r, worker.LaneID, queued.CommandID)
}

// X113: the same with the owner making the worker the project's coordinator after the old coordinator stops: the old
// coordinator's queued /clear must not be typed into the new coordinator, which atc_command never allows (`/clear` to a
// coordinator is refused 403 even by itself).
func TestPendingCommandIsDroppedWhenItsWorkerIsAdoptedAsCoordinator(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}},
		"autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateIdle, "turn_finished")
	launched, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Name: "example-fix", Prompt: "fix it"})
	if err != nil {
		t.Fatal(err)
	}
	worker := r.started(launched, store.StateWorking, "")
	queued, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: worker.LaneID, Command: "/clear", WhenIdle: true})
	if err != nil || queued.CommandID == "" {
		t.Fatalf("queued /clear = %+v, %v", queued, err)
	}

	// The old coordinator ends; the owner makes the worker the coordinator.
	if _, _, err := r.st.EndSession(t.Context(), coord.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	if got := r.do(http.MethodPut, "/v1/projects/lyra/coordinator", map[string]string{"lane_id": worker.LaneID}); got.status != http.StatusOK {
		t.Fatalf("adopt as coordinator = %d %s", got.status, got.body)
	}
	if s, _ := r.st.GetSession(t.Context(), worker.LaneID); s.Role != store.RoleCoordinator {
		t.Fatalf("the adopted session = role %s", s.Role)
	}
	for _, c := range alpha.commandsOf() {
		if c.LaneID == worker.LaneID {
			t.Errorf("desired state carries the ended coordinator's %s (command %s) for the project's new coordinator lane %s",
				c.Text, c.ID, c.LaneID)
		}
	}
	assertCommandDropped(t, r, worker.LaneID, queued.CommandID)
}

// assertCommandDropped checks that a lane's pending command is gone from the table and that session.command_expired
// says why: its session's role changed.
func assertCommandDropped(t *testing.T, r *rig, laneID, commandID string) {
	t.Helper()
	if pc, err := r.st.GetPendingCommand(t.Context(), laneID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the lane's pending command = %+v, %v; want none", pc, err)
	}
	events, err := r.st.EventsOfType(t.Context(), protocol.EventSessionCommandExpired, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		var d protocol.CommandExpired
		if err := json.Unmarshal(e.Data, &d); err != nil {
			t.Fatal(err)
		}
		if e.SubjectID == laneID && d.CommandID == commandID {
			if d.Reason != protocol.CommandExpiredRoleChanged || d.Command != "/clear" {
				t.Errorf("session.command_expired = %+v, want /clear with reason %s", d, protocol.CommandExpiredRoleChanged)
			}
			return
		}
	}
	t.Errorf("no session.command_expired for command %s of lane %s", commandID, laneID)
}
