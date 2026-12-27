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
