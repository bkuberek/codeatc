package coordinators_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// shortOfMemory sends a report of the machine with 2 GiB free, which atcd reports as no capacity.
func (m *machine) shortOfMemory() {
	m.r.t.Helper()
	if _, err := m.client.Heartbeat(m.r.t.Context(), protocol.HeartbeatRequest{
		Epoch: m.epoch, Protocol: protocol.Version, Nonce: protocol.NewULID(),
		Report: &protocol.ResourceReport{
			IntervalMs: 10000,
			Machine: protocol.MachineReport{
				Cores:       8,
				MachineLoad: protocol.MachineLoad{Load1: 1, MemoryTotalBytes: 64 << 30, MemoryAvailableBytes: 2 << 30, MemoryPressure: protocol.PressureWarn},
				Volumes:     []protocol.Volume{{Path: "/home/" + m.name, Roles: []string{"home"}, FreeBytes: 1 << 40, TotalBytes: 2 << 40}},
			},
			Providers: []protocol.ProviderInfo{{Provider: "claude", Present: true, Version: "9.9.9", SignIn: protocol.SignedIn}},
			Capacity:  protocol.Capacity{Available: false, Reasons: []string{protocol.ReasonMemoryLow}},
		},
	}); err != nil {
		m.r.t.Fatal(err)
	}
}

// refusal reads an error answer.
func refusal(t *testing.T, a answer) protocol.ErrorDetail {
	t.Helper()
	var body protocol.ErrorBody
	a.json(t, &body)
	return body.Error
}

// lastLaunchRequested is the newest session.launch_requested of a lane.
func (r *rig) lastLaunchRequested(lane string) protocol.SessionLaunchRequested {
	r.t.Helper()
	events, err := r.st.EventsOfType(r.t.Context(), protocol.EventSessionLaunchRequested, 0, 100)
	if err != nil {
		r.t.Fatal(err)
	}
	var out protocol.SessionLaunchRequested
	for _, ev := range events {
		if ev.SubjectID == lane {
			out = protocol.SessionLaunchRequested{}
			if err := json.Unmarshal(ev.Data, &out); err != nil {
				r.t.Fatal(err)
			}
		}
	}
	return out
}

// item is the launch item stored with a lane's current generation.
func (r *rig) item(lane string) protocol.LaunchItem {
	r.t.Helper()
	s, err := r.st.GetSession(r.t.Context(), lane)
	if err != nil {
		r.t.Fatal(err)
	}
	var item protocol.LaunchItem
	if err := json.Unmarshal(s.LaunchSpec, &item); err != nil {
		r.t.Fatal(err)
	}
	return item
}

// The owner's relaunch of an ended lane, and the owner's start and restart of a coordinator, say which safety of the
// machine blocks them before trying, and go over it with override. The console's own restart of a coordinator never
// does.
func TestTheOwnerRelaunchesAndStartsCoordinatorsOverAMachinesSafeties(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{
		"slug": "ovr", "name": "Override", "repositories": []map[string]any{{"repo_url": "https://github.com/example/ovr"}},
		"autonomy": "autonomous", "coordinator_provider": "claude",
	})

	// An ended worker of the owner's.
	made := r.do(http.MethodPost, "/v1/launches", map[string]any{"machine": "alpha", "project": "ovr", "provider": "claude", "mode": "checkout"})
	if made.status != http.StatusCreated {
		t.Fatalf("launch = %d %s", made.status, made.body)
	}
	var worker struct {
		LaneID string `json:"lane_id"`
	}
	made.json(t, &worker)
	if _, _, err := r.st.EndSession(t.Context(), worker.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	alpha.shortOfMemory()

	relaunch := "/v1/sessions/" + worker.LaneID + "/relaunch"
	refused := r.do(http.MethodPost, relaunch, map[string]any{})
	detail := refusal(t, refused)
	if refused.status != http.StatusConflict || detail.Code != protocol.CodeLaunchBlocked || !detail.Overridable || len(detail.Blocks) != 2 ||
		detail.Blocks[0].Code != protocol.BlockMemoryLow || detail.Blocks[1].Code != protocol.BlockMemoryPressure {
		t.Fatalf("relaunch on a machine short of memory = %d %s", refused.status, refused.body)
	}
	if s, _ := r.st.GetSession(t.Context(), worker.LaneID); s.State != store.StateEnded || s.Generation != 1 {
		t.Fatalf("a refused relaunch changed the lane: %s generation %d", s.State, s.Generation)
	}
	if got := r.do(http.MethodPost, relaunch, map[string]any{"override": true}); got.status != http.StatusCreated {
		t.Fatalf("relaunch with override = %d %s", got.status, got.body)
	}
	if !r.item(worker.LaneID).OwnerOverride {
		t.Error("the relaunch over the safeties does not carry owner_override")
	}
	if ev := r.lastLaunchRequested(worker.LaneID); !ev.Override || len(ev.Overridden) != 2 {
		t.Errorf("the relaunch's launch_requested = %+v", ev)
	}

	// The coordinator: refused, then started over the safeties.
	start := "/v1/projects/ovr/coordinator"
	if got := r.do(http.MethodPost, start, map[string]any{}); got.status != http.StatusConflict || refusal(t, got).Code != protocol.CodeLaunchBlocked {
		t.Fatalf("coordinator start on a machine short of memory = %d %s", got.status, got.body)
	}
	if got, _ := r.st.GetProject(t.Context(), p.ID); got.CoordinatorLaneID != nil {
		t.Fatal("a refused start recorded a coordinator")
	}
	if got := r.do(http.MethodPost, start, map[string]any{"override": true}); got.status != http.StatusCreated {
		t.Fatalf("coordinator start with override = %d %s", got.status, got.body)
	}
	project, _ := r.st.GetProject(t.Context(), p.ID)
	lane := *project.CoordinatorLaneID
	if !r.item(lane).OwnerOverride || !r.lastLaunchRequested(lane).Override {
		t.Error("the coordinator started over the safeties carries no override")
	}

	// It ends: the console's own restart checks nothing and never goes over a safety, so atcd leaves it pending.
	if _, _, err := r.st.EndSession(t.Context(), lane, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the console to restart the coordinator", func() bool {
		s, err := r.st.GetSession(t.Context(), lane)
		return err == nil && s.Generation == 2 && s.State == store.StatePending
	})
	if r.item(lane).OwnerOverride || r.lastLaunchRequested(lane).Override {
		t.Error("the console's own restart went over the machine's safeties")
	}

	// The owner stops the pending restart, which ends it at once and keeps the console from restarting it, and then
	// restarts it over the safeties again.
	if got := r.do(http.MethodPost, "/v1/sessions/"+lane+"/stop", map[string]any{}); got.status != http.StatusOK {
		t.Fatalf("stop = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodPost, start, map[string]any{}); got.status != http.StatusConflict {
		t.Fatalf("owner's restart without override = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodPost, start, map[string]any{"override": true}); got.status != http.StatusCreated {
		t.Fatalf("owner's restart with override = %d %s", got.status, got.body)
	}
	if !r.item(lane).OwnerOverride {
		t.Error("the owner's restart over the safeties carries no owner_override")
	}
}

// Only the owner's browser goes over a machine's safeties: a coordinator's atc_launch, the owner's atc at a shell,
// and an approval are refused 403 when they ask to.
func TestNothingButTheOwnersBrowserMayOverride(t *testing.T) {
	r := newRig(t)
	alpha, _ := r.machine("alpha"), r.machine("beta")
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/zeta"}}, "autonomy": "supervised"})
	coord := r.coordinator(alpha, p.ID)

	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Override: true}); codeOf(err) != protocol.CodeForbidden {
		t.Errorf("a coordinator's atc_launch with override = %v", err)
	}
	if _, err := alpha.client.LabLaunch(t.Context(), protocol.LabLaunchRequest{
		Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner},
		LabLaunch: protocol.LabLaunch{Machine: "beta", Project: "zeta", Provider: "claude", Mode: protocol.ModeCheckout, Override: true},
	}); codeOf(err) != protocol.CodeForbidden {
		t.Errorf("the owner's atc launch with override = %v", err)
	}
	if sessions, _ := r.st.ListSessions(t.Context(), store.SessionFilter{ProjectID: p.ID, Role: store.RoleWorker}); len(sessions) != 0 {
		t.Errorf("a refused override launched: %+v", sessions)
	}

	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Prompt: "do it"})
	if err != nil || reply.ApprovalID == "" {
		t.Fatalf("launch = %+v, %v", reply, err)
	}
	got := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", map[string]any{"override": true})
	if got.status != http.StatusForbidden || !strings.Contains(refusal(t, got).Message, "approval") {
		t.Errorf("approve with override = %d %s", got.status, got.body)
	}
	if a, _ := r.st.GetApproval(t.Context(), reply.ApprovalID); a.State != store.ApprovalPending {
		t.Errorf("the refused approval is %s, want pending", a.State)
	}
}
