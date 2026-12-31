package coordinators_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func servedLane(t *testing.T, r *rig, lane string) string {
	t.Helper()
	s, err := r.st.GetSession(t.Context(), lane)
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		ForLane string `json:"for_lane"`
	}
	if err := json.Unmarshal(s.LaunchSpec, &spec); err != nil {
		t.Fatal(err)
	}
	return spec.ForLane
}

// roles.md, atc_launch {role}: for_lane's "resolved lane ID is retained in console-only launch metadata and returned
// as optional for_lane in owner session views". A role launch that waits in the queue and starts later must keep it
// as one that starts at once does.
func TestQueuedRoleLaunchKeepsForLane(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "lyra", "autonomous", map[string]any{"max_workers": 5, "launches_per_hour": 0})
	coord := r.coordinator(alpha, p.ID)
	r.role("lyra", map[string]any{"slug": "auditor", "name": "Auditor", "lifecycle": "on_demand", "home": "lyra", "provider": "claude", "max_sessions": 1})
	worker, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "Write the change"})
	if err != nil {
		t.Fatal(err)
	}
	in := protocol.LabLaunch{LaunchID: protocol.NewULID(), Role: "auditor", ForLane: worker.LaneID, Queue: true, TTL: "10m", Prompt: "Audit the change"}
	first, err := alpha.launch(coord.LaneID, in)
	if err != nil || first.Queued {
		t.Fatalf("first = %+v %v", first, err)
	}
	if got := servedLane(t, r, first.LaneID); got != worker.LaneID {
		t.Fatalf("control: an immediate role launch keeps for_lane %q, got %q", worker.LaneID, got)
	}
	in.LaunchID = protocol.NewULID()
	second, err := alpha.launch(coord.LaneID, in)
	if err != nil || !second.Queued {
		t.Fatalf("second = %+v %v", second, err)
	}
	r.end(first.LaneID)
	coordinators.RunLaunchQueue(t.Context(), r.coord)
	entry, err := r.st.GetQueuedLaunch(t.Context(), second.QueueID)
	if err != nil || entry.State != "started" {
		t.Fatalf("queued role = %+v %v", entry, err)
	}
	if got := servedLane(t, r, deref(entry.LaneID)); got != worker.LaneID {
		t.Fatalf("queued role launch started with for_lane %q, want %q", got, worker.LaneID)
	}
}

// DecideApproval settles an approval past its expiry as expired (store/approvals.go). A supervised queued launch's
// approve runs it nested in submitQueue's transaction and returns its ErrApprovalExpired from that transaction, so the
// settlement is rolled back: the owner is told the approval expired while it stays pending.
func TestExpiredQueuedApprovalIsSettledOnApprove(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	_, alpha, coord := queueProject(r, 0)
	if got := r.do(http.MethodPatch, "/v1/projects/queue", map[string]any{"autonomy": "supervised"}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	reply, err := alpha.launch(coord.LaneID, queueInput())
	if err != nil || reply.ApprovalID == "" {
		t.Fatalf("approval = %+v %v", reply, err)
	}
	r.clock.Advance(2*time.Hour + time.Minute)
	got := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", nil)
	if got.status != http.StatusConflict {
		t.Fatalf("approve after expiry = %d %s", got.status, got.body)
	}
	a, err := r.st.GetApproval(t.Context(), reply.ApprovalID)
	if err != nil || a.State != store.ApprovalExpired {
		t.Fatalf("after the answer %s, the approval is %q (err %v), want expired", got.body, a.State, err)
	}
}

// The supervised path: the approval stores the queued role launch, and the approve starts it, at once or once the role
// has room, with the for_lane the coordinator gave.
func TestSupervisedApprovedRoleLaunchKeepsForLane(t *testing.T) {
	for _, full := range []bool{false, true} {
		name := "role has room"
		if full {
			name = "role full when approved"
		}
		t.Run(name, func(t *testing.T) {
			r := newRig(t, coordinators.WithTick(time.Hour))
			alpha := r.machine("alpha", protocol.FeatureRoles)
			p := roleProject(r, "lyra", "autonomous", map[string]any{"max_workers": 5, "launches_per_hour": 0})
			coord := r.coordinator(alpha, p.ID)
			r.role("lyra", map[string]any{"slug": "auditor", "name": "Auditor", "lifecycle": "on_demand", "home": "lyra", "provider": "claude", "max_sessions": 1})
			worker, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "Write the change"})
			if err != nil {
				t.Fatal(err)
			}
			var occupant protocol.LabLaunchReply
			if full {
				if occupant, err = alpha.launch(coord.LaneID, protocol.LabLaunch{LaunchID: protocol.NewULID(), Role: "auditor", ForLane: worker.LaneID, Prompt: "Audit another change"}); err != nil {
					t.Fatal(err)
				}
			}
			if got := r.do(http.MethodPatch, "/v1/projects/lyra", map[string]any{"autonomy": "supervised"}); got.status != http.StatusOK {
				t.Fatal(string(got.body))
			}
			reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{LaunchID: protocol.NewULID(), Role: "auditor", ForLane: worker.LaneID, Queue: true, TTL: "10m", Prompt: "Audit the change"})
			if err != nil || reply.ApprovalID == "" {
				t.Fatalf("approval = %+v %v", reply, err)
			}
			if got := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", nil); got.status != http.StatusOK && got.status != http.StatusAccepted {
				t.Fatalf("approve = %d %s", got.status, got.body)
			}
			if full {
				coordinators.RunLaunchQueue(t.Context(), r.coord)
				if a, err := r.st.GetApproval(t.Context(), reply.ApprovalID); err != nil || a.ResultingLaneID != nil {
					t.Fatalf("while the role is full the approval = %+v %v, want not started", a, err)
				}
				r.end(occupant.LaneID)
			}
			coordinators.RunLaunchQueue(t.Context(), r.coord)
			a, err := r.st.GetApproval(t.Context(), reply.ApprovalID)
			if err != nil || a.ResultingLaneID == nil {
				t.Fatalf("approval = %+v %v, want its launch started", a, err)
			}
			if got := servedLane(t, r, *a.ResultingLaneID); got != worker.LaneID {
				t.Fatalf("approved role launch started with for_lane %q, want %q", got, worker.LaneID)
			}
		})
	}
}
