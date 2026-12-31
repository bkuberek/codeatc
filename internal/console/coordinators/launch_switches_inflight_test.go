package coordinators_test

import (
	"context"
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
		{"launch", "pause"}, {"launch", "hands_off"}, {"relaunch", "pause"},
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
			alpha := r.machine("alpha")
			p := roleProject(r, "lyra", "autonomous", map[string]any{"max_workers": 5, "launches_per_hour": 0})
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
				if tc.path == "relaunch" {
					res.reply, res.err = alpha.relaunch(coord.LaneID, protocol.LabRelaunch{LaneID: lane})
				} else {
					res.reply, res.err = alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "Second task"})
				}
				done <- res
			}()
			<-reached // the coordinator's request passed gate() and is preparing its launch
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

			// The switch returned before the launch was stored, so the launch must be refused (409 paused) or ended.
			if res.err != nil {
				if codeOf(res.err) != protocol.CodePaused {
					t.Fatalf("refusal = %v, want paused", res.err)
				}
				return
			}
			s, err := r.st.GetSession(t.Context(), res.reply.LaneID)
			if err != nil {
				t.Fatal(err)
			}
			d, err := alpha.client.Desired(t.Context(), alpha.epoch, 0)
			if err != nil {
				t.Fatal(err)
			}
			delivered := false
			for _, l := range d.Launches {
				if l.LaneID == s.LaneID {
					delivered = true
				}
			}
			if s.Live() {
				t.Fatalf("%s %s after the owner's %s returned: lane %s gen %d is %s, in alpha's desired launches: %v",
					tc.path, res.reply.Status, tc.sw, s.LaneID, s.Generation, s.State, delivered)
			}
		})
	}
}
