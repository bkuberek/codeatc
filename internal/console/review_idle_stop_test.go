package console_test

import (
	"encoding/json"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestIdleStopRequiresDaemonCapabilityAndCarriesRetention(t *testing.T) {
	h := newHarness(t)
	d := h.joined("alpha")
	p, err := h.st.CreateProject(h.ctx(), store.NewProject{Slug: "example", Name: "Example"}, ownerLogin)
	if err != nil {
		t.Fatal(err)
	}
	s, _, err := h.st.CreateLaunch(h.ctx(), store.LaunchRequest{LaunchID: h.st.NewID(), MachineID: d.machineID, ProjectID: p.ID, Provider: "codex", Role: "worker", Spec: json.RawMessage(`{}`), RequestedBy: store.OwnerActor(ownerLogin)})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.st.ApplyLaunchStarted(h.ctx(), store.LaunchStarted{LaunchID: *s.LaunchID, PID: 100, ProcessStartedAt: h.clock.Now().UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	s, _, err = h.st.SetSessionState(h.ctx(), s.LaneID, store.StateChange{To: store.StateIdle})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.st.RequestStop(h.ctx(), s.LaneID, store.StopRequest{Mode: store.StopGraceful, By: store.SystemActor, IdleStateAt: s.StateAt, KeepWorktree: true}); err != nil {
		t.Fatal(err)
	}
	if got := d.desired().Stops; len(got) != 0 {
		t.Fatal("old daemon received conditional stop")
	}
	d.open(protocol.FeatureIdleWorkerStops)
	stops := d.desired().Stops
	if len(stops) != 1 || !stops[0].KeepWorktree || stops[0].IdleStateAt != s.StateAt {
		t.Fatalf("conditional stop=%+v", stops)
	}
	if _, _, err := h.st.RequestStop(h.ctx(), s.LaneID, store.StopRequest{Mode: store.StopKill, By: store.OwnerActor(ownerLogin)}); err != nil {
		t.Fatal(err)
	}
	d.open()
	stops = d.desired().Stops
	if len(stops) != 1 || stops[0].IdleStateAt != 0 || stops[0].Mode != store.StopKill {
		t.Fatalf("owner stop=%+v", stops)
	}
}
