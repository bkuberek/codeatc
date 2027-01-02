//go:build browser

package browser

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/network"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A role launch that serves a worker inherits the worker's stream, and the console puts that stream in the approval it
// asks the owner for (coordinators.md, "Streams"): the Approvals page shows it among the facts of the launch, read from
// the console's own answer and not supplied by the test. A real supervised for_lane launch, on a desk and a phone.
func TestApprovalOfARoleLaunchNamesTheStreamItInherits(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	ctx := w.t.Context()
	cookie := w.signIn()

	// The machine can launch roles, and the project is supervised: every launch waits for the owner.
	if code, body := w.ownerCall(cookie, "POST", "/v1/machines/"+w.machine.ID+"/allow-workers", map[string]bool{"allow_workers": true}); code != 200 {
		t.Fatalf("allow workers: %d %s", code, body)
	}
	if code, body := w.ownerCall(cookie, "PUT", "/v1/machines/"+w.machine.ID+"/worker-cap", map[string]int{"worker_cap": 20}); code != 200 {
		t.Fatalf("worker cap: %d %s", code, body)
	}
	manifest := json.RawMessage(`{"hostname":"alpha","os":"linux","arch":"amd64","tmux":{"present":true},"providers":[],"features":["work","roles"]}`)
	m, err := w.st.OpenMachineSession(ctx, w.machine.ID, store.SessionOpen{Protocol: protocol.Version, LabdVersion: "0.3.0", Manifest: manifest})
	if err != nil {
		t.Fatal(err)
	}
	w.machine = m
	w.world.beat(m, 40<<30, true)
	if _, err := w.st.SetAutonomy(ctx, w.project.ID, store.AutonomySupervised, "owner"); err != nil {
		t.Fatal(err)
	}
	billing, err := w.st.CreateStream(ctx, w.project.ID, store.NewStream{Name: "Billing", Paths: []string{"services/billing/"}}, store.OwnerActor("owner"))
	if err != nil {
		t.Fatal(err)
	}
	if code, body := w.ownerCall(cookie, "POST", "/v1/projects/"+w.project.Slug+"/roles", map[string]any{
		"slug": "reviewer", "name": "Reviewer", "lifecycle": "on_demand", "home": w.project.Slug, "mode": "worktree", "provider": "other", "reviews": true}); code != 201 {
		t.Fatalf("create role = %d %s", code, body)
	}
	started := func(lane string, pid int) store.Session {
		t.Helper()
		s, err := w.st.GetSession(ctx, lane)
		if err != nil {
			t.Fatal(err)
		}
		out, _, err := w.st.ApplyLaunchStarted(ctx, store.LaunchStarted{LaunchID: *s.LaunchID, PID: pid, ProcessStartedAt: w.st.Now().UnixMilli(),
			TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxConsole: true, TmuxTarget: "lab-x:@1.%1"})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	launch := func(role, stream string, coordinator string) store.Session {
		t.Helper()
		s, _, err := w.st.CreateLaunch(ctx, store.LaunchRequest{LaunchID: w.st.NewID(), MachineID: m.ID, ProjectID: w.project.ID, Provider: store.ProviderClaude,
			Role: role, Spec: json.RawMessage(`{"prompt":"x"}`), StreamID: stream, CoordinatorLaneID: coordinator, RequestedBy: store.OwnerActor("owner")})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	coordinator := started(launch(store.RoleCoordinator, "", "").LaneID, 10)
	worker := started(launch(store.RoleWorker, billing.ID, coordinator.LaneID).LaneID, 11)

	reply, err := w.client.LabLaunch(ctx, protocol.LabLaunchRequest{Epoch: m.Epoch,
		From:      protocol.SendFrom{Kind: protocol.FromSession, LaneID: coordinator.LaneID, Generation: coordinator.Generation},
		LabLaunch: protocol.LabLaunch{Role: "reviewer", ForLane: worker.Handle, Prompt: "Review it."}})
	if err != nil || reply.Status != protocol.LabAwaitingApproval {
		t.Fatalf("supervised role launch = %+v, %v", reply, err)
	}

	for _, size := range []string{"desk", "phone"} {
		t.Run(size, func(t *testing.T) {
			p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, size, "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			p.prefix = "g53-s2-inherited-" + size
			if size == "desk" {
				p.navigate(w.base + "/#/approvals?approval=" + reply.ApprovalID)
				p.waitFor(`!!document.querySelector('.apv-decision[data-entry="` + reply.ApprovalID + `"] .apv-option')`)
			} else {
				p.navigate(w.base + "/#/approvals/" + reply.ApprovalID)
				p.waitFor(`!!document.querySelector('.apv-decision.page[data-entry="` + reply.ApprovalID + `"] .apv-option')`)
			}
			if got := p.read(`document.querySelector('.apv-decision').textContent`); !strings.Contains(got, "StreamBilling (inherited from the session it serves)") {
				t.Errorf("the approval does not name the stream its role inherits: %q", got)
			}
			p.shoot("approval")
			if errs := p.errs(); len(errs) > 0 {
				t.Errorf("the page threw: %q", errs)
			}
		})
	}
}
