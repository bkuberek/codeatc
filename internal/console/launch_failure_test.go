package console_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestLaunchFailureNotifiesLaunchingCoordinatorOnce(t *testing.T) {
	for _, code := range []string{protocol.LaunchCheckoutMissing, protocol.LaunchCLIMissing, protocol.LaunchExitedAtStart} {
		t.Run(code, func(t *testing.T) {
			h := newHarness(t)
			d := h.joined("beta")
			d.mustBeat(report(), nil)
			coordinator := h.launch(d, "codex")
			p := h.project("atc-tower")
			raw, err := json.Marshal(h.launchItem(p, "codex"))
			if err != nil {
				t.Fatal(err)
			}
			worker, _, err := h.st.CreateLaunch(h.ctx(), store.LaunchRequest{
				LaunchID: h.st.NewID(), MachineID: d.machineID, ProjectID: p.ID, Provider: "codex", Role: store.RoleWorker,
				Spec: raw, RequestedBy: store.SessionActor(coordinator.LaneID), CoordinatorLaneID: coordinator.LaneID,
			})
			if err != nil {
				t.Fatal(err)
			}
			if code == protocol.LaunchExitedAtStart {
				d.upload(d.event(protocol.EventSessionLaunchStarted, worker.LaneID, 1, protocol.LaunchStarted{
					LaunchID: *worker.LaunchID, PID: 4343, ProcessStartedAt: h.nowMs(), TmuxSocket: "/s", TmuxTarget: "t:@1.%1", CWD: "/x",
				}))
			}
			secret := "ghp_" + strings.Repeat("A1b2C3d4", 5)
			failure := protocol.LaunchFailed{LaunchID: *worker.LaunchID, Code: code, Detail: "the checkout directory cannot be read " + secret}
			event := d.event(protocol.EventSessionLaunchFailed, worker.LaneID, 1, failure)
			for _, ev := range []protocol.Event{event, event, d.event(protocol.EventSessionLaunchFailed, worker.LaneID, 1, failure)} {
				if reply := d.upload(ev); len(reply.Rejected) != 0 {
					t.Fatal(reply.Rejected)
				}
			}
			messages, err := h.st.ListOpenMessages(h.ctx(), coordinator.LaneID)
			if err != nil || len(messages) != 1 {
				t.Fatalf("notices = %d, %v", len(messages), err)
			}
			for _, want := range []string{worker.LaneID, code, "the checkout directory cannot be read"} {
				if !strings.Contains(messages[0].Body, want) {
					t.Errorf("notice %q missing %q", messages[0].Body, want)
				}
			}
			if strings.Contains(messages[0].Body, secret) {
				t.Error("notice contains an unredacted credential")
			}
			ended, err := h.st.GetSession(h.ctx(), worker.LaneID)
			if err != nil || deref(ended.EndReason) != store.EndLaunchFailed {
				t.Fatalf("ended worker = %+v, %v", ended, err)
			}
		})
	}
}

// A stop requested for a worker whose CLI then dies in its start watch settles with the launch failure: the lane ends
// once, as launch_failed, its coordinator gets one notice, the stop leaves desired state, and a session.stopped that
// an older atcd still sends after the failure changes nothing (terminal.md, "Exit reports").
func TestAStopOfALaunchThatFailedAtStartSettlesWithOneEnd(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	coordinator := h.launch(d, "codex")
	p := h.project("atc-tower")
	raw, err := json.Marshal(h.launchItem(p, "codex"))
	if err != nil {
		t.Fatal(err)
	}
	worker, _, err := h.st.CreateLaunch(h.ctx(), store.LaunchRequest{
		LaunchID: h.st.NewID(), MachineID: d.machineID, ProjectID: p.ID, Provider: "codex", Role: store.RoleWorker,
		Spec: raw, RequestedBy: store.SessionActor(coordinator.LaneID), CoordinatorLaneID: coordinator.LaneID,
	})
	if err != nil {
		t.Fatal(err)
	}
	d.upload(d.event(protocol.EventSessionLaunchStarted, worker.LaneID, 1, protocol.LaunchStarted{
		LaunchID: *worker.LaunchID, PID: 4343, ProcessStartedAt: h.nowMs(), TmuxSocket: "/s", TmuxTarget: "t:@1.%1", CWD: "/x",
	}))
	if _, _, err := h.st.RequestStop(h.ctx(), worker.LaneID, store.StopRequest{Mode: store.StopGraceful, By: store.OwnerActor(ownerLogin)}); err != nil {
		t.Fatal(err)
	}
	if stops := d.desired().Stops; len(stops) != 1 || stops[0].LaneID != worker.LaneID {
		t.Fatalf("stops = %+v, want the worker's", stops)
	}
	code := 3
	failed := protocol.LaunchFailed{LaunchID: *worker.LaunchID, Code: protocol.LaunchExitedAtStart, ExitCode: &code, Detail: "the codex process exited with status 3"}
	stopped := protocol.SessionStopped{Mode: protocol.StopGraceful, EndReason: protocol.EndExited, ExitCode: &code}
	for _, ev := range []protocol.Event{
		d.event(protocol.EventSessionLaunchFailed, worker.LaneID, 1, failed),
		d.event(protocol.EventSessionStopped, worker.LaneID, 1, stopped),
	} {
		if reply := d.upload(ev); len(reply.Rejected) != 0 {
			t.Fatal(reply.Rejected)
		}
	}
	ended, err := h.st.GetSession(h.ctx(), worker.LaneID)
	if err != nil || ended.State != store.StateEnded || deref(ended.EndReason) != store.EndLaunchFailed {
		t.Fatalf("ended worker = %+v, %v", ended, err)
	}
	messages, err := h.st.ListOpenMessages(h.ctx(), coordinator.LaneID)
	if err != nil || len(messages) != 1 || !strings.Contains(messages[0].Body, protocol.LaunchExitedAtStart) {
		t.Fatalf("notices = %+v, %v; want one launch failure", messages, err)
	}
	if stops := d.desired().Stops; len(stops) != 0 {
		t.Errorf("the stop of a failed launch stayed in desired state: %+v", stops)
	}
}
