package coordinators_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// The owner is bound by no project limit, and a coordinator's worker is not limited by the owner's role: an owner's
// queued start of a full role must not hold the project's younger coordinator entries, which wait only on their own
// blocks (coordinators.md, "Launch queue").
func TestOwnerRoleFullEntryDoesNotHoldCoordinatorEntries(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "lyra", "autonomous", map[string]any{"max_workers": 1, "launches_per_hour": 0})
	coord := r.coordinator(alpha, p.ID)
	r.role("lyra", map[string]any{"slug": "auditor", "name": "Auditor", "lifecycle": "on_demand", "home": "lyra", "provider": "claude", "max_sessions": 1})
	first, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "Write the change"})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.do(http.MethodPost, "/v1/projects/lyra/roles/auditor/start", map[string]any{"prompt": "Audit one change"}); got.status != http.StatusCreated {
		t.Fatalf("first auditor = %d %s", got.status, got.body)
	}
	owner := r.do(http.MethodPost, "/v1/projects/lyra/roles/auditor/start", map[string]any{"prompt": "Audit another change", "queue": true, "ttl": "10m"})
	if owner.status != http.StatusAccepted {
		t.Fatalf("owner's queued auditor = %d %s, want 202", owner.status, owner.body)
	}
	r.clock.Advance(time.Millisecond)
	worker, err := alpha.launch(coord.LaneID, protocol.LabLaunch{LaunchID: protocol.NewULID(), Machine: "alpha", Provider: "claude", Prompt: "Write another change", Queue: true, TTL: "10m"})
	if err != nil || !worker.Queued {
		t.Fatalf("coordinator's worker = %+v %v, want queued on max_workers", worker, err)
	}
	r.end(first.LaneID)
	coordinators.RunLaunchQueue(t.Context(), r.coord)
	entry, err := r.st.GetQueuedLaunch(t.Context(), worker.QueueID)
	if err != nil || entry.State != "started" {
		t.Fatalf("after the first worker ended the coordinator's entry is %q (err %v), want started", entry.State, err)
	}
}
