package store_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A launch stores its stream when the stream is its project's, records it in session.launch_requested, and the
// sessions filter by it; a stream of another project, or one deleted since, is not_found and stores nothing
// (data-model.md, "Workstreams").
func TestALaunchCarriesItsStream(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	shop, docs := f.project(t, "shop"), f.project(t, "docs")
	billing, err := f.CreateStream(f.ctx, shop.ID, store.NewStream{Name: "Billing", Paths: []string{"services/api/billing/"}}, store.OwnerActor(owner))
	if err != nil {
		t.Fatal(err)
	}
	guides, err := f.CreateStream(f.ctx, docs.ID, store.NewStream{Name: "Guides", Paths: []string{"guides/"}}, store.OwnerActor(owner))
	if err != nil {
		t.Fatal(err)
	}
	launch := func(projectID, streamID string) (store.Session, error) {
		s, _, err := f.CreateLaunch(f.ctx, store.LaunchRequest{
			LaunchID: f.NewID(), MachineID: alpha.ID, ProjectID: projectID, Provider: store.ProviderCodex, Role: store.RoleWorker,
			Spec: json.RawMessage(`{"prompt":"hi"}`), RequestedBy: store.OwnerActor(owner), StreamID: streamID,
		})
		return s, err
	}

	s, err := launch(shop.ID, billing.ID)
	if err != nil || deref(s.StreamID) != billing.ID {
		t.Fatalf("launch into billing = %v, %v", s.StreamID, err)
	}
	evs, err := f.EventsForSubject(f.ctx, store.Subject{Kind: store.SubjectSession, ID: s.LaneID}, 0, 10)
	if err != nil || len(evs) != 1 || jsonField(t, evs[0].Data, "stream_id") != billing.ID {
		t.Fatalf("session.launch_requested = %+v, %v", evs, err)
	}
	var pe *protocol.Error
	if _, err := launch(shop.ID, guides.ID); !errors.As(err, &pe) || pe.Code() != protocol.CodeNotFound {
		t.Fatalf("a stream of another project = %v", err)
	}
	plain, err := launch(shop.ID, "")
	if err != nil || plain.StreamID != nil {
		t.Fatalf("a launch without a stream = %v, %v", plain.StreamID, err)
	}

	got, err := f.ListSessions(f.ctx, store.SessionFilter{StreamID: billing.ID, Live: true})
	if err != nil || len(got) != 1 || got[0].LaneID != s.LaneID {
		t.Fatalf("sessions of billing = %d, %v", len(got), err)
	}
	if err := f.DeleteStream(f.ctx, billing.ID, owner); !errors.As(err, &pe) || pe.Code() != protocol.CodeStreamInUse {
		t.Fatalf("delete a stream with a pending launch = %v", err)
	}
	if err := f.DeleteStream(f.ctx, guides.ID, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := launch(docs.ID, guides.ID); !errors.As(err, &pe) || pe.Code() != protocol.CodeNotFound {
		t.Fatalf("a deleted stream = %v", err)
	}
	byID, err := f.StreamsByID(f.ctx, []string{billing.ID, guides.ID})
	if err != nil || len(byID) != 1 || byID[billing.ID].Slug != "billing" {
		t.Fatalf("streams by ID = %+v, %v", byID, err)
	}
}

// A session that moves to another project loses the stream it had, unless the update names the new project's; an
// update that keeps the project keeps the stream (data-model.md, "Workstreams").
func TestAProjectChangeClearsTheSessionsStream(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	shop, docs := f.project(t, "shop"), f.project(t, "docs")
	billing, err := f.CreateStream(f.ctx, shop.ID, store.NewStream{Name: "Billing", Paths: []string{"services/api/billing/"}}, store.OwnerActor(owner))
	if err != nil {
		t.Fatal(err)
	}
	guides, err := f.CreateStream(f.ctx, docs.ID, store.NewStream{Name: "Guides", Paths: []string{"guides/"}}, store.OwnerActor(owner))
	if err != nil {
		t.Fatal(err)
	}
	launch := func() store.Session {
		s, _, err := f.CreateLaunch(f.ctx, store.LaunchRequest{
			LaunchID: f.NewID(), MachineID: alpha.ID, ProjectID: shop.ID, Provider: store.ProviderCodex, Role: store.RoleWorker,
			Spec: json.RawMessage(`{"prompt":"hi"}`), RequestedBy: store.OwnerActor(owner), StreamID: billing.ID,
		})
		if err != nil || deref(s.StreamID) != billing.ID {
			t.Fatalf("launch into billing = %v, %v", s.StreamID, err)
		}
		return s
	}

	s := launch()
	title := "renamed"
	if got, err := f.UpdateSession(f.ctx, s.LaneID, store.SessionUpdate{ProjectID: &shop.ID, Title: &title}); err != nil || deref(got.StreamID) != billing.ID {
		t.Fatalf("an update in the same project = stream %v, %v", got.StreamID, err)
	}
	if got, err := f.UpdateSession(f.ctx, s.LaneID, store.SessionUpdate{ProjectID: &docs.ID}); err != nil || got.StreamID != nil || deref(got.ProjectID) != docs.ID {
		t.Fatalf("a move to another project = stream %v project %v, %v", got.StreamID, got.ProjectID, err)
	}
	moved := launch()
	if got, err := f.UpdateSession(f.ctx, moved.LaneID, store.SessionUpdate{ProjectID: &docs.ID, StreamID: &guides.ID}); err != nil || deref(got.StreamID) != guides.ID {
		t.Fatalf("a move that names the new project's stream = %v, %v", got.StreamID, err)
	}
}
