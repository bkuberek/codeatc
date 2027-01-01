package coordinators_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// waitRig is a coordinator that queued a --when-idle /clear for its working worker, an hour before it expires.
type waitRig struct {
	*rig
	alpha  *machine
	lead   store.Session
	worker store.Session
}

func newWaitRig(t *testing.T, opts ...coordinators.Option) waitRig {
	t.Helper()
	r := newRig(t, opts...)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}},
		"autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	coord = r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateIdle, "turn_finished")
	launched, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Name: "example-fix", Prompt: "fix it"})
	if err != nil {
		t.Fatal(err)
	}
	worker := r.started(launched, store.StateWorking, "")
	if queued, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: worker.LaneID, Command: "/clear", WhenIdle: true, TimeoutMs: time.Hour.Milliseconds()}); err != nil || queued.CommandID == "" {
		t.Fatalf("queued /clear = %+v, %v", queued, err)
	}
	return waitRig{rig: r, alpha: alpha, lead: coord, worker: worker}
}

// notices is how many wait notices the coordinator holds.
func (w waitRig) notices() int {
	w.t.Helper()
	open, err := w.st.ListOpenMessages(w.t.Context(), w.lead.LaneID)
	if err != nil {
		w.t.Fatal(err)
	}
	n := 0
	for _, m := range open {
		if strings.Contains(m.Body, "has waited") {
			n++
		}
	}
	return n
}

// A command whose worker, at the bound, has left the worker role, ended or moved to another generation tells its
// coordinator nothing: the role change dropped it, and the others wait for nothing (X165 review).
func TestAWaitNoticeNeedsItsWorkerLiveInItsGeneration(t *testing.T) {
	cases := []struct {
		name   string
		moveOn func(w waitRig)
	}{
		{"adopted into a standing role", func(w waitRig) {
			w.role("lyra", map[string]any{"slug": "planner", "name": "Planner", "lifecycle": "standing", "home": "lyra"})
			if got := w.do(http.MethodPut, "/v1/projects/lyra/roles/planner/session", map[string]string{"lane_id": w.worker.LaneID, "brief": "You plan."}); got.status != http.StatusOK {
				w.t.Fatalf("adopt into the planner role = %d %s", got.status, got.body)
			}
		}},
		{"ended", func(w waitRig) { w.end(w.worker.LaneID) }},
		{"a new generation", func(w waitRig) {
			if _, err := w.st.StartGeneration(w.t.Context(), w.worker.LaneID, store.GenerationStart{Reason: store.StartClear, ProviderSessionID: "next-conversation"}); err != nil {
				w.t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWaitRig(t)
			tc.moveOn(w)
			w.clock.Advance(11 * time.Minute)
			w.sweeps(3)
			if n := w.notices(); n != 0 {
				open, _ := w.st.ListOpenMessages(t.Context(), w.lead.LaneID)
				t.Fatalf("the coordinator got %d wait notices for a worker %s: %+v", n, tc.name, open)
			}
		})
	}
}

// A coordinator that is not live when the bound passes is told nothing, and the module goes on: the command still
// expires at its time.
func TestAWaitNoticeSkipsACoordinatorThatIsNotLive(t *testing.T) {
	w := newWaitRig(t)
	w.end(w.lead.LaneID)
	w.clock.Advance(11 * time.Minute)
	w.sweeps(3)
	if n := w.notices(); n != 0 {
		t.Fatalf("an ended coordinator got %d wait notices", n)
	}
	if pc, err := w.st.GetPendingCommand(t.Context(), w.worker.LaneID); err != nil || pc.Command != "/clear" {
		t.Fatalf("the command after the skipped notice = %+v, %v", pc, err)
	}
	w.clock.Advance(50 * time.Minute)
	coordinators.FireCommandTimer(w.coord)
	eventually(t, "the command's expiry", func() bool { return coordinators.CommandsHeld(w.coord) == 0 })
}

// The notice goes at most once across a console restart: a command whose bound passed before the module started may
// have been told already, so the new module does not tell it again (X165 review).
func TestAWaitNoticeIsNotRepeatedAfterARestart(t *testing.T) {
	w := newWaitRig(t, coordinators.WithTick(time.Hour))
	eventually(t, "the initial module tick", func() bool { return coordinators.CommandReads(w.coord) > 0 })
	coordinators.StopSupervisor(w.coord)
	w.clock.Advance(11 * time.Minute)
	fresh := coordinators.RestartSelfCommands(w.coord)
	for range 3 {
		coordinators.SuperviseAll(t.Context(), fresh)
	}
	if coordinators.CommandsHeld(fresh) != 1 {
		t.Fatalf("the restarted module holds %d commands, want the /clear", coordinators.CommandsHeld(fresh))
	}
	if n := w.notices(); n != 0 {
		t.Fatalf("the restarted module told the coordinator %d times of a command past its bound at start", n)
	}
}
