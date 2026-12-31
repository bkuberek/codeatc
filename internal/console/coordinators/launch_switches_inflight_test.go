package coordinators_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A kill switch flipped while an autonomous coordinator's atc_launch or atc_relaunch is between its switch check and
// the transaction that stores the pending session must still stop that launch (coordinators.md, "Kill switches":
// "Each takes effect when its request returns"; Pause "ends at once the launches its coordinators asked for that no
// machine has started yet"). The query hook parks the coordinator's request on its first read of a checkout path,
// which happens after gate() and before CreateLaunch/RelaunchSession; the owner flips the switch to completion; then
// the request continues.
func TestSwitchStopsCoordinatorLaunchInFlight(t *testing.T) {
	for _, tc := range []struct{ path, sw string }{
		{"launch", "pause"}, {"launch", "hands_off"}, {"relaunch", "pause"}, {"role", "pause"}, {"role", "hands_off"},
	} {
		t.Run(tc.path+"_"+tc.sw, func(t *testing.T) {
			var armed atomic.Bool
			reached, release := make(chan struct{}), make(chan struct{})
			r := newRigWithStore(t, []store.Option{store.WithQueryHook(func(_ context.Context, sql string, _ []any) {
				if strings.Contains(sql, "FROM repository_checkouts WHERE repository_id") && armed.Swap(false) {
					reached <- struct{}{}
					<-release
				}
			})}, coordinators.WithTick(time.Hour))
			alpha := r.machine("alpha", protocol.FeatureRoles)
			p := roleProject(r, "lyra", "autonomous", map[string]any{"max_workers": 5, "launches_per_hour": 0})
			if tc.path == "role" {
				r.role(p.ID, map[string]any{"slug": "reviewer", "name": "Reviewer", "home": p.HomeRepository, "lifecycle": "on_demand"})
			}
			coord := r.coordinator(alpha, p.ID)
			var lane string
			if tc.path == "relaunch" {
				first, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "First task"})
				if err != nil {
					t.Fatal(err)
				}
				lane = r.end(first.LaneID).LaneID
			}

			type result struct {
				reply protocol.LabLaunchReply
				err   error
			}
			done := make(chan result, 1)
			armed.Store(true)
			go func() {
				var res result
				switch tc.path {
				case "relaunch":
					res.reply, res.err = alpha.relaunch(coord.LaneID, protocol.LabRelaunch{LaneID: lane})
				case "role":
					res.reply, res.err = alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "reviewer", Prompt: "Review it"})
				default:
					res.reply, res.err = alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "Second task"})
				}
				done <- res
			}()
			// The coordinator's request passed gate() and is preparing its launch. A request that finishes without
			// reaching the hook, or a test that ends first, fails here at once: the hooked query is gone or moved.
			select {
			case <-reached:
			case res := <-done:
				t.Fatalf("the request finished (%+v, %v) without reaching the hooked query: update the hook", res.reply, res.err)
			case <-t.Context().Done():
				t.Fatal("the hooked query never ran")
			}
			var flipped answer
			if tc.sw == "pause" {
				flipped = r.do(http.MethodPost, "/v1/projects/lyra/pause", nil)
			} else {
				flipped = r.do(http.MethodPost, "/v1/hands-off", map[string]bool{"on": true})
			}
			if flipped.status != http.StatusOK {
				t.Fatalf("switch = %d %s", flipped.status, flipped.body)
			}
			close(release)
			res := <-done

			// The switch returned before the launch was stored, so the launch is refused: nothing is stored to end.
			if res.err == nil {
				t.Fatalf("%s %s after the owner's %s returned: lane %s was stored", tc.path, res.reply.Status, tc.sw, res.reply.LaneID)
			}
			if codeOf(res.err) != protocol.CodePaused {
				t.Fatalf("refusal = %v, want paused", res.err)
			}
			if live := r.liveWorkers(p.ID); len(live) != 0 {
				t.Fatalf("live sessions besides the coordinator after the refusal: %v", live)
			}
		})
	}
}

// liveWorkers lists the project's live sessions that are not coordinators.
func (r *rig) liveWorkers(projectID string) []string {
	r.t.Helper()
	sessions, err := r.st.ListSessions(r.t.Context(), store.SessionFilter{ProjectID: projectID, Live: true, Limit: 100})
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, s := range sessions {
		if s.Role != store.RoleCoordinator {
			out = append(out, fmt.Sprintf("lane:%s (generation %d, %s)", s.LaneID, s.Generation, s.State))
		}
	}
	return out
}

// A switch flipped while the owner's approval of a coordinator's launch is between reading the project and deciding
// the approval must still stop that launch (coordinators.md, "Kill switches": Pause and hands-off cancel the pending
// approvals). The hook parks the approve on its first read of a checkout path; the owner flips the switch to
// completion; then the approve continues and finds the approval canceled, so no session is stored.
func TestSwitchStopsApprovalInFlight(t *testing.T) {
	for _, tc := range []struct {
		name, sw string
		in       protocol.LabLaunch
	}{
		{"worker_pause", "pause", protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "Second task"}},
		{"worker_hands_off", "hands_off", protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "Second task"}},
		{"role_pause", "pause", protocol.LabLaunch{Role: "reviewer", Prompt: "Review it"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var armed atomic.Bool
			reached, release := make(chan struct{}), make(chan struct{})
			r := newRigWithStore(t, []store.Option{store.WithQueryHook(func(_ context.Context, sql string, _ []any) {
				if strings.Contains(sql, "FROM repository_checkouts WHERE repository_id") && armed.Swap(false) {
					reached <- struct{}{}
					<-release
				}
			})}, coordinators.WithTick(time.Hour))
			alpha := r.machine("alpha", protocol.FeatureRoles)
			p := roleProject(r, "lyra", "supervised", map[string]any{"max_workers": 5, "launches_per_hour": 0})
			r.role(p.ID, map[string]any{"slug": "reviewer", "name": "Reviewer", "home": p.HomeRepository, "lifecycle": "on_demand"})
			coord := r.coordinator(alpha, p.ID)
			reply, err := alpha.launch(coord.LaneID, tc.in)
			if err != nil || reply.Status != protocol.LabAwaitingApproval || reply.ApprovalID == "" {
				t.Fatalf("supervised launch = %+v, %v; want a pending approval", reply, err)
			}

			done := make(chan answer, 1)
			armed.Store(true)
			go func() {
				done <- r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", map[string]string{"note": "go"})
			}()
			select {
			case <-reached:
			case got := <-done:
				t.Fatalf("the approve finished (%d %s) without reaching the hooked query: update the hook", got.status, got.body)
			case <-t.Context().Done():
				t.Fatal("the hooked query never ran")
			}
			var flipped answer
			if tc.sw == "pause" {
				flipped = r.do(http.MethodPost, "/v1/projects/lyra/pause", nil)
			} else {
				flipped = r.do(http.MethodPost, "/v1/hands-off", map[string]bool{"on": true})
			}
			if flipped.status != http.StatusOK {
				t.Fatalf("switch = %d %s", flipped.status, flipped.body)
			}
			close(release)
			if got := <-done; got.status < 400 {
				t.Fatalf("approve after the owner's %s returned = %d %s, want a refusal", tc.sw, got.status, got.body)
			}
			if live := r.liveWorkers(p.ID); len(live) != 0 {
				t.Fatalf("live sessions besides the coordinator after the refusal: %v", live)
			}
		})
	}
}
