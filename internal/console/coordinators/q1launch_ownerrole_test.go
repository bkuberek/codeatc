package coordinators_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// Role max_sessions is a temporary block that queues (coordinators.md, "Launch queue": "Only temporary blocks queue:
// ... and role max_sessions"), queueing applies to the owner's launches "including on-demand roles", and the owner's
// role start is bound by max_sessions (roles.md, "Limits"). So an owner's queued start of an on-demand role whose
// sessions are at max_sessions must answer 202 queued, not refuse; the runner holds it while the role is full and
// starts it once a session of the role ends.
func TestQ1OwnerQueuedRoleAtMaxSessionsQueues(t *testing.T) {
	for _, path := range []string{"browser", "atc"} {
		t.Run(path, func(t *testing.T) {
			r := newRig(t, coordinators.WithTick(time.Hour))
			alpha := r.machine("alpha", protocol.FeatureRoles)
			roleProject(r, "lyra", "autonomous", nil)
			r.role("lyra", map[string]any{"slug": "auditor", "name": "Auditor", "lifecycle": "on_demand", "home": "lyra", "max_sessions": 1})
			first := r.do(http.MethodPost, "/v1/projects/lyra/roles/auditor/start", map[string]any{"prompt": "Audit one change"})
			if first.status != http.StatusCreated {
				t.Fatalf("first start = %d %s", first.status, first.body)
			}
			var started struct {
				LaneID string `json:"lane_id"`
			}
			first.json(t, &started)
			var queueID string
			if path == "browser" {
				got := r.do(http.MethodPost, "/v1/projects/lyra/roles/auditor/start", map[string]any{"prompt": "Audit another change", "queue": true, "ttl": "5m"})
				if got.status != http.StatusAccepted {
					t.Fatalf("owner's queued role start at max_sessions = %d %s, want 202 queued", got.status, got.body)
				}
				var reply protocol.LabLaunchReply
				got.json(t, &reply)
				queueID = reply.QueueID
			} else {
				reply, err := alpha.client.LabLaunch(t.Context(), protocol.LabLaunchRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner},
					LabLaunch: protocol.LabLaunch{LaunchID: protocol.NewULID(), Project: "lyra", Role: "auditor", Prompt: "Audit another change", Queue: true, TTL: "5m"}})
				if err != nil || !reply.Queued {
					t.Fatalf("owner's atc launch --queue of a role at max_sessions = %+v %v, want queued", reply, err)
				}
				queueID = reply.QueueID
			}
			coordinators.RunLaunchQueue(t.Context(), r.coord)
			entry, err := r.st.GetQueuedLaunch(t.Context(), queueID)
			if err != nil || entry.State != "queued" || len(entry.LastReasons) == 0 {
				t.Fatalf("while the role is full the entry = %+v %v, want queued with its reasons", entry, err)
			}
			r.end(started.LaneID)
			coordinators.RunLaunchQueue(t.Context(), r.coord)
			if entry, err = r.st.GetQueuedLaunch(t.Context(), queueID); err != nil || entry.State != "started" {
				t.Fatalf("after the role's session ended the entry = %+v %v, want started", entry, err)
			}
		})
	}
}
