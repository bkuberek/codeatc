package coordinators_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestReviewIdleWorkersAreCheckedOnPeriodicTick(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := roleProject(r, "example", "autonomous", nil)
	c := r.coordinator(alpha, p.ID)
	r.inPane(c.LaneID, 1)
	if err := r.st.SetCoordinatorLane(t.Context(), p.ID, c.LaneID); err != nil {
		t.Fatal(err)
	}
	w, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{LaunchID: r.st.NewID(), MachineID: alpha.id, ProjectID: p.ID, Provider: "codex", Role: "worker", CoordinatorLaneID: c.LaneID, Spec: json.RawMessage(`{}`), RequestedBy: store.SessionActor(c.LaneID)})
	if err != nil {
		t.Fatal(err)
	}
	r.inPane(w.LaneID, 2)
	if _, _, err := r.st.SetSessionState(t.Context(), w.LaneID, store.StateChange{To: store.StateIdle}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.SuperviseIdleWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Drain setup notifications before crossing the idle deadline. Periodic ticks
	// continue every 50ms, but no user or daemon state changes during the wait.
	time.Sleep(250 * time.Millisecond)
	r.clock.Advance(31 * time.Minute)
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-poll.C:
			messages, err := r.st.ListOpenMessages(t.Context(), c.LaneID)
			if err != nil {
				t.Fatal(err)
			}
			if len(messages) > 0 {
				return
			}
		case <-deadline.C:
			t.Fatal("periodic supervisor ticks never warned about the overdue idle worker")
		}
	}
}
