package console_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func handoffWorker(h *harness, d *daemon, provider string) (store.Session, protocol.SessionRow) {
	h.t.Helper()
	d.mustBeat(report(), nil)
	worker := h.launch(d, provider)
	row := h.row(100)
	row.Kind, row.Provider, row.LaneID, row.LaunchID = protocol.KindManaged, provider, protocol.NullString(worker.LaneID), *worker.LaunchID
	row.TmuxSocket, row.TmuxConsole, row.TmuxTarget = "/tmp/tmux-1000/codeatc", true, "lab-example-worker:@1.%1"
	row.State, row.StateSource, row.StateAt = protocol.StateWorking, protocol.SourceRegistry, h.nowMs()+1
	started := protocol.LaunchStarted{LaunchID: row.LaunchID, PID: row.PID, ProcessStartedAt: row.ProcessStartedAt, TmuxSocket: row.TmuxSocket, TmuxConsole: true, TmuxTarget: row.TmuxTarget, CWD: row.CWD}
	if reply := d.upload(d.event(protocol.EventSessionLaunchStarted, worker.LaneID, 1, started), d.event(protocol.EventSessionUpdated, worker.LaneID, 1, row)); len(reply.Rejected) != 0 {
		h.t.Fatal(reply.Rejected)
	}
	worker, err := h.st.GetSession(h.ctx(), worker.LaneID)
	if err != nil {
		h.t.Fatal(err)
	}
	return worker, row
}

func TestManagedProcessHandoffPreservesLaneAndRejectsLateOldEnd(t *testing.T) {
	for _, provider := range []string{protocol.ProviderClaude, protocol.ProviderCodex} {
		for _, snapshot := range []bool{false, true} {
			name := provider + "/upload"
			if snapshot {
				name = provider + "/snapshot"
			}
			t.Run(name, func(t *testing.T) {
				h := newHarness(t)
				d := h.joined("alpha")
				worker, old := handoffWorker(h, d, provider)
				next := old
				previous := old.ProcessKey()
				next.ReplacesProcess = &previous
				next.PID, next.ProcessStartedAt = 200, old.ProcessStartedAt+1000
				next.TmuxTarget = "renamed-worker:@1.%1"
				next.StateAt++
				apply := func() {
					t.Helper()
					if snapshot {
						d.mustBeat(nil, []protocol.SessionRow{next})
					} else if reply := d.upload(d.event(protocol.EventSessionUpdated, worker.LaneID, 1, next)); len(reply.Rejected) != 0 {
						t.Fatal(reply.Rejected)
					}
				}
				apply()
				apply()
				got, err := h.st.GetSession(h.ctx(), worker.LaneID)
				if err != nil {
					t.Fatal(err)
				}
				if *got.PID != next.PID || *got.ProcessStartedAt != next.ProcessStartedAt || got.Role != worker.Role || got.Generation != worker.Generation || deref(got.LaunchID) != deref(worker.LaunchID) || deref(got.CoordinatorLaneID) != deref(worker.CoordinatorLaneID) || len(h.sessions(d.machineID)) != 1 {
					t.Fatalf("handoff changed lane identity: %+v", got)
				}
				old.State = protocol.StateEnded
				reply := d.upload(d.event(protocol.EventSessionEnded, worker.LaneID, 1, protocol.SessionEnded{SessionRow: old, SessionEndInfo: protocol.SessionEndInfo{EndReason: protocol.EndProcessGone}}))
				if len(reply.Rejected) != 1 {
					t.Fatalf("old owner ended the replacement: %+v", reply)
				}
				got, err = h.st.GetSession(h.ctx(), worker.LaneID)
				if err != nil || !got.Live() {
					t.Fatalf("replacement ended: %s %v", got.State, err)
				}
			})
		}
	}
}

func TestManagedHandoffRequiresExactLaunchEvidence(t *testing.T) {
	cases := map[string]func(*protocol.SessionRow){
		"no-attestation": func(r *protocol.SessionRow) { r.ReplacesProcess = nil },
		"wrong-old-key": func(r *protocol.SessionRow) {
			r.ReplacesProcess = &protocol.ProcessKey{PID: 99, ProcessStartedAt: r.ProcessStartedAt}
		},
		"wrong-launch":     func(r *protocol.SessionRow) { r.LaunchID = protocol.NewULID() },
		"wrong-pane":       func(r *protocol.SessionRow) { r.TmuxTarget = "lab-example-worker:@2.%2" },
		"wrong-socket":     func(r *protocol.SessionRow) { r.TmuxSocket = "/tmp/tmux-1000/other" },
		"wrong-generation": func(r *protocol.SessionRow) { r.Generation++ },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			d := h.joined("alpha")
			worker, old := handoffWorker(h, d, protocol.ProviderCodex)
			next := old
			previous := old.ProcessKey()
			next.ReplacesProcess = &previous
			next.PID++
			next.ProcessStartedAt++
			change(&next)
			reply := d.upload(d.event(protocol.EventSessionUpdated, worker.LaneID, next.Generation, next))
			if len(reply.Rejected) != 1 {
				t.Fatalf("unproved handoff accepted: %+v", reply)
			}
			got, err := h.st.GetSession(h.ctx(), worker.LaneID)
			if err != nil || *got.PID != old.PID || *got.ProcessStartedAt != old.ProcessStartedAt {
				t.Fatalf("owner changed: %+v %v", got, err)
			}
		})
	}
}

func TestNewLaunchGenerationClearsProcessBeforeRediscovery(t *testing.T) {
	for _, reason := range []string{store.StartResume, store.StartRelaunch} {
		t.Run(reason, func(t *testing.T) {
			h := newHarness(t)
			d := h.joined("alpha")
			worker, old := handoffWorker(h, d, protocol.ProviderCodex)
			if _, _, err := h.st.EndSession(h.ctx(), worker.LaneID, store.EndParams{Reason: protocol.EndExited}); err != nil {
				t.Fatal(err)
			}
			pending, err := h.st.RelaunchSession(h.ctx(), store.Relaunch{LaneID: worker.LaneID, LaunchID: protocol.NewULID(), Reason: reason, RequestedBy: store.OwnerActor(ownerLogin)})
			if err != nil {
				t.Fatal(err)
			}
			if pending.PID != nil || pending.ProcessStartedAt != nil || pending.Generation != 2 {
				t.Fatalf("old process survived into generation: %+v", pending)
			}
			next := old
			next.PID++
			next.ProcessStartedAt++
			next.LaunchID = *pending.LaunchID
			next.Generation = 2
			started := protocol.LaunchStarted{LaunchID: next.LaunchID, PID: next.PID, ProcessStartedAt: next.ProcessStartedAt, TmuxSocket: next.TmuxSocket, TmuxConsole: true, TmuxTarget: next.TmuxTarget, CWD: next.CWD}
			reply := d.upload(d.event(protocol.EventSessionLaunchStarted, worker.LaneID, 2, started), d.event(protocol.EventSessionUpdated, worker.LaneID, 2, next))
			if len(reply.Rejected) != 0 {
				t.Fatal(reply.Rejected)
			}
			got, err := h.st.GetSession(h.ctx(), worker.LaneID)
			if err != nil || *got.PID != next.PID || got.Generation != 2 || got.State != store.StateWorking || len(h.sessions(d.machineID)) != 1 {
				t.Fatalf("relaunch split lane: %+v %v", got, err)
			}
		})
	}
}

func TestManagedHandoffCanStartANewConversation(t *testing.T) {
	h := newHarness(t)
	d := h.joined("alpha")
	worker, old := handoffWorker(h, d, protocol.ProviderCodex)
	next := old
	previous := old.ProcessKey()
	next.ReplacesProcess = &previous
	next.PID++
	next.ProcessStartedAt++
	next.Generation++
	next.ProviderSessionID = "new-provider-conversation"
	d.mustBeat(nil, []protocol.SessionRow{next})
	got, err := h.st.GetSession(h.ctx(), worker.LaneID)
	if err != nil || *got.PID != next.PID || got.Generation != 1 {
		t.Fatalf("snapshot lost handoff or advanced generation: %v %v", got.Generation, err)
	}
	reply := d.upload(d.event(protocol.EventSessionUpdated, worker.LaneID, 2, next))
	if len(reply.Rejected) != 0 {
		t.Fatal(reply.Rejected)
	}
	got, err = h.st.GetSession(h.ctx(), worker.LaneID)
	if err != nil || got.Generation != 2 || deref(got.ProviderSessionID) != next.ProviderSessionID || len(h.sessions(d.machineID)) != 1 {
		t.Fatalf("new conversation split the handoff: generation %d %v", got.Generation, err)
	}
}
