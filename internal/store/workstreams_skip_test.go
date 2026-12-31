package store_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// fullSkip is a stream_skip of protocol.MaxStreamSkip invented Linear project UUIDs, none of them the tests' own.
func fullSkip() []string {
	out := make([]string, 0, protocol.MaxStreamSkip)
	for i := range protocol.MaxStreamSkip {
		out = append(out, fmt.Sprintf("0b6f3c1e-9999-4a2b-9c3d-%012d", i))
	}
	return out
}

func skipFullErr(t *testing.T, err error, what string) {
	t.Helper()
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code() != protocol.CodeStreamSkipFull {
		t.Fatalf("%s: err = %v, want stream_skip_full", what, err)
	}
}

// Moving a tracker project stream's scope off its Linear project skips that project, as deleting the stream does, so
// create does not make it again; moving the scope onto a Linear project takes it off the list (data-model.md,
// "Workstreams").
func TestMovingATrackerStreamOffItsProjectSkipsIt(t *testing.T) {
	f := newFixture(t)
	p := f.linearProject(t, "demo")
	create := protocol.StreamsCreate
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{StreamsFromTracker: &create, StreamSkip: &[]string{searchUUID}}, owner); err != nil {
		t.Fatal(err)
	}
	s, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Billing", ScopeKind: protocol.StreamScopeTrackerProject, ScopeRef: billingUUID}, store.OwnerActor(owner))
	if err != nil {
		t.Fatal(err)
	}
	// Billing to Search: Billing joins the list, Search leaves it.
	if _, err := f.UpdateStream(f.ctx, s.ID, store.StreamUpdate{ScopeKind: ptr(protocol.StreamScopeTrackerProject), ScopeRef: ptr(searchUUID)}, owner); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetProject(f.ctx, p.ID); !slices.Equal(got.StreamSkip, []string{billingUUID}) {
		t.Fatalf("stream_skip after Billing to Search = %v", got.StreamSkip)
	}
	// Search to a label: Search joins the list too.
	if _, err := f.UpdateStream(f.ctx, s.ID, store.StreamUpdate{ScopeKind: ptr(protocol.StreamScopeLabel), ScopeRef: ptr("billing")}, owner); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetProject(f.ctx, p.ID); !slices.Equal(got.StreamSkip, []string{billingUUID, searchUUID}) {
		t.Fatalf("stream_skip after Search to a label = %v", got.StreamSkip)
	}
	evs, err := f.EventsOfType(f.ctx, protocol.EventStreamUpdated, 0, 10)
	if err != nil || len(evs) != 2 || !jsonHas(t, evs[1].Data, "skipped", searchUUID) {
		t.Fatalf("stream.updated = %+v, %v", evs, err)
	}
	// The next snapshot makes neither again.
	made, err := f.CreateTrackerStreams(f.ctx, p.ID, []store.TrackerProject{{ID: billingUUID, Name: "Billing"}, {ID: searchUUID, Name: "Search"}})
	if err != nil || len(made) != 0 {
		t.Fatalf("create remade %+v, %v", made, err)
	}
}

// A full stream_skip refuses what would add to it, with 409 stream_skip_full and nothing written: deleting a tracker
// project stream, moving its scope off the project, and dismissing a proposal. The owner clears the list first.
func TestAFullSkipListRefusesWhatWouldAddToIt(t *testing.T) {
	f := newFixture(t)
	p := f.linearProject(t, "demo")
	full := fullSkip()
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{StreamSkip: &full}, owner); err != nil {
		t.Fatal(err)
	}
	s, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Billing", ScopeKind: protocol.StreamScopeTrackerProject, ScopeRef: billingUUID}, store.OwnerActor(owner))
	if err != nil {
		t.Fatal(err)
	}
	skipFullErr(t, f.DeleteStream(f.ctx, s.ID, owner), "delete")
	_, err = f.UpdateStream(f.ctx, s.ID, store.StreamUpdate{ScopeKind: ptr(protocol.StreamScopeLabel), ScopeRef: ptr("billing")}, owner)
	skipFullErr(t, err, "a scope moved off the project")
	_, err = f.SkipTrackerProject(f.ctx, p.ID, searchUUID, owner)
	skipFullErr(t, err, "dismiss")
	if got := f.streams(t, p.ID); len(got) != 1 || got[0].ScopeKind != protocol.StreamScopeTrackerProject {
		t.Fatalf("a refused change wrote: %+v", got)
	}
	if got, _ := f.GetProject(f.ctx, p.ID); !slices.Equal(got.StreamSkip, full) {
		t.Fatalf("stream_skip changed: %d entries", len(got.StreamSkip))
	}
	// A project already on the list adds nothing, so a full list takes it; clearing the list lets the delete through.
	if _, err := f.SkipTrackerProject(f.ctx, p.ID, full[0], owner); err != nil {
		t.Fatal(err)
	}
	none := []string{}
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{StreamSkip: &none}, owner); err != nil {
		t.Fatal(err)
	}
	if err := f.DeleteStream(f.ctx, s.ID, owner); err != nil {
		t.Fatal(err)
	}
}

// Dismiss adds a Linear project to stream_skip once, with project.updated; one a stream claims, or one that is not a
// Linear project UUID, is invalid.
func TestDismissingAProposalSkipsItsProject(t *testing.T) {
	f := newFixture(t)
	p := f.linearProject(t, "demo")
	got, err := f.SkipTrackerProject(f.ctx, p.ID, "0B6F3C1E-2222-4A2B-9C3D-000000000002", owner)
	if err != nil || !slices.Equal(got.StreamSkip, []string{searchUUID}) {
		t.Fatalf("dismiss = %v, %v", got.StreamSkip, err)
	}
	if _, err := f.SkipTrackerProject(f.ctx, p.ID, searchUUID, owner); err != nil {
		t.Fatal(err)
	}
	evs, err := f.EventsOfType(f.ctx, protocol.EventProjectUpdated, 0, 50)
	n := 0
	for _, e := range evs {
		if jsonHas(t, e.Data, "stream_skip", nil) {
			n++
		}
	}
	if err != nil || n != 1 {
		t.Fatalf("project.updated with stream_skip: %d, %v", n, err)
	}
	if _, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Billing", ScopeKind: protocol.StreamScopeTrackerProject, ScopeRef: billingUUID}, store.OwnerActor(owner)); err != nil {
		t.Fatal(err)
	}
	_, err = f.SkipTrackerProject(f.ctx, p.ID, billingUUID, owner)
	invalidErr(t, err, "a claimed project")
	_, err = f.SkipTrackerProject(f.ctx, p.ID, "billing", owner)
	invalidErr(t, err, "not a UUID")
}

// Two snapshots that make streams at once, and the owner's Make a stream beside them, end with one stream per Linear
// project: the store takes the project's lock and reads the streams again under it.
func TestConcurrentTrackerStreamsMakeOneStreamPerProject(t *testing.T) {
	f := newFixture(t)
	p := f.linearProject(t, "demo")
	create := protocol.StreamsCreate
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{StreamsFromTracker: &create}, owner); err != nil {
		t.Fatal(err)
	}
	projects := []store.TrackerProject{{ID: billingUUID, Name: "Billing"}, {ID: searchUUID, Name: "Search"}}
	start := make(chan struct{})
	errs := make(chan error, 3)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			<-start
			_, err := f.CreateTrackerStreams(f.ctx, p.ID, projects)
			errs <- err
		})
	}
	wg.Go(func() {
		<-start
		_, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Billing by hand", ScopeKind: protocol.StreamScopeTrackerProject, ScopeRef: billingUUID}, store.OwnerActor(owner))
		var pe *protocol.Error
		if errors.As(err, &pe) && pe.Code() == protocol.CodeInvalid {
			err = nil // a snapshot made Billing's stream first
		}
		errs <- err
	})
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	count := map[string]int{}
	for _, s := range f.streams(t, p.ID) {
		count[deref(s.ScopeRef)]++
	}
	if count[billingUUID] != 1 || count[searchUUID] != 1 || len(count) != 2 {
		t.Fatalf("streams per Linear project = %v", count)
	}
}

// jsonHas says whether an event's data has the key, and, when want is not nil, with that value.
func jsonHas(t *testing.T, data json.RawMessage, key string, want any) bool {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	v, ok := m[key]
	return ok && (want == nil || v == want)
}
