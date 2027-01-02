package store_test

import (
	"errors"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A stream's lead is standing only while the project's standing_leads_allowed is on, checked when the lead becomes
// standing; a stream that has it keeps it, and its other fields change, after the setting turns off (coordinators.md,
// "Streams").
func TestAStandingLeadNeedsTheSetting(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "demo")
	by := store.OwnerActor(owner)
	off := false
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{StandingLeadsAllowed: &off}, owner); err != nil {
		t.Fatal(err)
	}
	_, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Billing", Paths: []string{"a/"}, Lead: protocol.StreamLeadStanding}, by)
	invalidErr(t, err, "a standing lead with the setting off")
	s, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Billing", Paths: []string{"a/"}}, by)
	if err != nil {
		t.Fatal(err)
	}
	standing := protocol.StreamLeadStanding
	_, err = f.UpdateStream(f.ctx, s.ID, store.StreamUpdate{Lead: &standing}, owner)
	invalidErr(t, err, "a change to standing with the setting off")

	on := true
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{StandingLeadsAllowed: &on}, owner); err != nil {
		t.Fatal(err)
	}
	if s, err = f.UpdateStream(f.ctx, s.ID, store.StreamUpdate{Lead: &standing}, owner); err != nil || s.Lead != protocol.StreamLeadStanding {
		t.Fatalf("a change to standing with the setting on = %+v, %v", s, err)
	}
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{StandingLeadsAllowed: &off}, owner); err != nil {
		t.Fatal(err)
	}
	name := "Billing and invoices"
	if s, err = f.UpdateStream(f.ctx, s.ID, store.StreamUpdate{Name: &name}, owner); err != nil || s.Lead != protocol.StreamLeadStanding {
		t.Fatalf("a standing stream's other change after the setting turned off = %+v, %v", s, err)
	}
}

// A stream that names a coordinator, live or ended, is stream_in_use for a delete and a change of its lead, so an ended
// stream coordinator never loses its stream; once released, both go through.
func TestAStreamThatNamesACoordinatorIsInUse(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	p := f.project(t, "demo")
	s, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Billing", Paths: []string{"a/"}, Lead: protocol.StreamLeadStanding}, store.OwnerActor(owner))
	if err != nil {
		t.Fatal(err)
	}
	c := f.startedAs(t, alpha.ID, p.ID, store.RoleCoordinator, "", 100)
	if err := f.SetStreamCoordinator(f.ctx, s.ID, c.LaneID, false, store.OwnerActor(owner)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.EndSession(f.ctx, c.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	none := protocol.StreamLeadNone
	var pe *protocol.Error
	if _, err := f.UpdateStream(f.ctx, s.ID, store.StreamUpdate{Lead: &none}, owner); !errors.As(err, &pe) || pe.Code() != protocol.CodeStreamInUse {
		t.Fatalf("a lead change while the stream names an ended coordinator = %v", err)
	}
	if err := f.DeleteStream(f.ctx, s.ID, owner); !errors.As(err, &pe) || pe.Code() != protocol.CodeStreamInUse {
		t.Fatalf("a delete while the stream names an ended coordinator = %v", err)
	}
	if err := f.SetStreamCoordinator(f.ctx, s.ID, "", false, store.OwnerActor(owner)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.UpdateStream(f.ctx, s.ID, store.StreamUpdate{Lead: &none}, owner); err != nil {
		t.Fatalf("a lead change once released = %v", err)
	}
	if err := f.DeleteStream(f.ctx, s.ID, owner); err != nil {
		t.Fatalf("a delete once released = %v", err)
	}
}

// A change of the project's coordinator leaves the requests that wait on a stream's coordinator with it; releasing the
// stream's coordinator sends them to the owner (owner-requests.md, "Escalation").
func TestAStreamCoordinatorKeepsItsRequests(t *testing.T) {
	f := newFixture(t)
	rig := newRequestRig(t, f)
	s, err := f.CreateStream(f.ctx, rig.p.ID, store.NewStream{Name: "Billing", Paths: []string{"a/"}, Lead: protocol.StreamLeadStanding}, store.OwnerActor(owner))
	if err != nil {
		t.Fatal(err)
	}
	// The rig's coordinator coordinates the stream; another session becomes the project's.
	if err := f.SetStreamCoordinator(f.ctx, s.ID, rig.coordinator.LaneID, true, store.OwnerActor(owner)); err != nil {
		t.Fatal(err)
	}
	asked := rig.ask(t, f, true)
	project := f.startedAs(t, rig.m.ID, rig.p.ID, store.RoleCoordinator, "", 102)
	for _, lane := range []string{project.LaneID, ""} {
		if err := f.SetProjectCoordinator(f.ctx, rig.p.ID, lane, false, store.OwnerActor(owner)); err != nil {
			t.Fatal(err)
		}
		if got, _ := f.GetRequest(f.ctx, asked.ID); got.State != store.RequestAtCoordinator {
			t.Fatalf("the project's coordinator set to %q escalated the stream coordinator's request: %+v", lane, got)
		}
	}
	if err := f.SetStreamCoordinator(f.ctx, s.ID, "", false, store.OwnerActor(owner)); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetRequest(f.ctx, asked.ID); got.State != store.RequestAtOwner || deref(got.EscalationReason) != protocol.EscalatedCoordinatorGone {
		t.Fatalf("after the stream's coordinator was released: %+v", got)
	}
	got, err := f.GetStream(f.ctx, s.ID)
	if err != nil || got.CoordinatorLaneID != nil || got.CoordinatorAdopted {
		t.Fatalf("stream after release = %+v, %v", got, err)
	}
}

// Adopting a session into a stream's coordinator sets its role and stream in one write with session.role_changed;
// setting what it holds already writes nothing.
func TestSetSessionStreamCoordinator(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	p := f.project(t, "demo")
	s, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Billing", Paths: []string{"a/"}, Lead: protocol.StreamLeadStanding}, store.OwnerActor(owner))
	if err != nil {
		t.Fatal(err)
	}
	w := f.startedAs(t, alpha.ID, p.ID, store.RoleWorker, "", 100)
	before := f.countEvents(t, protocol.EventSessionRoleChanged)
	got, err := f.SetSessionStreamCoordinator(f.ctx, w.LaneID, p.ID, s.ID, store.OwnerActor(owner))
	if err != nil || got.Role != store.RoleCoordinator || deref(got.StreamID) != s.ID {
		t.Fatalf("adopted = %+v, %v", got, err)
	}
	if _, err := f.SetSessionStreamCoordinator(f.ctx, w.LaneID, p.ID, s.ID, store.OwnerActor(owner)); err != nil {
		t.Fatal(err)
	}
	if n := f.countEvents(t, protocol.EventSessionRoleChanged) - before; n != 1 {
		t.Fatalf("session.role_changed written %d times, want 1", n)
	}
}
