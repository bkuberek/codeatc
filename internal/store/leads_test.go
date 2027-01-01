package store_test

import (
	"encoding/json"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// An on-demand lead holds the coordinator role, yet counts on its machine's cap and in its project's launch rate,
// and never as one of the project's workers; the project's coordinator counts in neither (coordinators.md, "Leads").
func TestALeadCountsOnTheMachineCapAndTheLaunchRate(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	p := f.project(t, "demo")
	billing, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Billing", Paths: []string{"services/billing/"}, Lead: protocol.StreamLeadOnDemand},
		store.OwnerActor(owner))
	if err != nil {
		t.Fatal(err)
	}
	coordinator := f.startedAs(t, alpha.ID, p.ID, store.RoleCoordinator, "", 4242)
	lead, _, err := f.CreateLaunch(f.ctx, store.LaunchRequest{
		LaunchID: f.NewID(), MachineID: alpha.ID, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleCoordinator,
		Spec: json.RawMessage(`{}`), RequestedBy: store.SessionActor(coordinator.LaneID), CoordinatorLaneID: coordinator.LaneID,
		StreamID: billing.ID, Lead: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if lead.Lead != 1 || lead.Role != store.RoleCoordinator || deref(lead.StreamID) != billing.ID {
		t.Fatalf("lead = lead %d role %s stream %v", lead.Lead, lead.Role, lead.StreamID)
	}
	if n, err := f.CountSessions(f.ctx, store.SessionFilter{MachineID: alpha.ID, CapCounted: true, Kind: store.KindManaged, Live: true}); err != nil || n != 1 {
		t.Errorf("cap counted = %d, %v; want the lead alone", n, err)
	}
	if n, err := f.CountWorkerLaunchesSince(f.ctx, p.ID, 0); err != nil || n != 1 {
		t.Errorf("launches = %d, %v; want the lead's", n, err)
	}
	if n, err := f.CountSessions(f.ctx, store.SessionFilter{ProjectID: p.ID, Role: store.RoleWorker, Kind: store.KindManaged, Live: true}); err != nil || n != 0 {
		t.Errorf("workers = %d, %v; a lead is none", n, err)
	}
	if n, err := f.CountSessions(f.ctx, store.SessionFilter{ProjectID: p.ID, StreamID: billing.ID, Leads: true, Kind: store.KindManaged, Live: true}); err != nil || n != 1 {
		t.Errorf("live leads of the stream = %d, %v", n, err)
	}
	if _, _, err := f.CreateLaunch(f.ctx, store.LaunchRequest{
		LaunchID: f.NewID(), MachineID: alpha.ID, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleCoordinator,
		Spec: json.RawMessage(`{}`), RequestedBy: store.OwnerActor(owner), Lead: 3,
	}); err == nil {
		t.Error("a lead level of 3 was stored")
	}
}
