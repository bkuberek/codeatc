package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

func consoleEvent(typ string) store.NewEvent {
	return store.NewEvent{Type: typ, Actor: store.SystemActor,
		Subject: store.Subject{Kind: store.SubjectConsole, ID: store.ConsoleSubjectID}}
}

func TestAppendEventAssignsIncreasingRevs(t *testing.T) {
	f := newFixture(t)
	a, err := f.AppendEvent(f.ctx, store.NewEvent{
		Type: "console.hands_off_changed", Actor: store.OwnerActor(owner),
		Subject: store.Subject{Kind: store.SubjectConsole, ID: store.ConsoleSubjectID},
		Data:    map[string]any{"on": true}, Traceparent: "00-abc-def-01",
	})
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.AppendEvent(f.ctx, consoleEvent("console.test"))
	if err != nil {
		t.Fatal(err)
	}
	if b.Rev <= a.Rev || len(a.ID) != 26 || a.RecordedAt != f.ms() {
		t.Fatalf("events = %+v, %+v", a, b)
	}
	if a.ActorKind != store.ActorOwner || a.ActorID != owner || *a.Traceparent != "00-abc-def-01" {
		t.Fatalf("event = %+v", a)
	}
	if jsonField(t, a.Data, "on") != true || string(b.Data) != "{}" {
		t.Fatalf("data = %s, %s", a.Data, b.Data)
	}
	if got, err := f.GetEvent(f.ctx, a.Rev); err != nil || got.ID != a.ID {
		t.Fatalf("GetEvent = %+v, %v", got, err)
	}
	if got, err := f.GetEventByID(f.ctx, b.ID); err != nil || got.Rev != b.Rev {
		t.Fatalf("GetEventByID = %+v, %v", got, err)
	}
	if rev, _ := f.LatestEventRev(f.ctx); rev != b.Rev {
		t.Fatalf("LatestEventRev = %d, want %d", rev, b.Rev)
	}
}

func TestAppendEventRejectsBadInput(t *testing.T) {
	f := newFixture(t)
	if _, err := f.AppendEvent(f.ctx, store.NewEvent{Actor: store.SystemActor}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("no type: %v", err)
	}
	bad := consoleEvent("console.test")
	bad.Actor = store.Actor{Kind: "robot", ID: "x"}
	if _, err := f.AppendEvent(f.ctx, bad); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("unknown actor kind: %v, want the CHECK constraint to refuse it", err)
	}
}

func TestUploadedEventsAreIdempotentBySenderSequence(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	up := func(id string, seq int64) (store.Event, bool) {
		t.Helper()
		ev, inserted, err := f.AppendUploadedEvent(f.ctx, store.NewEvent{
			ID: id, Type: "machine.availability_changed", Actor: store.MachineActor(m.ID),
			Subject: store.Subject{Kind: store.SubjectMachine, ID: m.ID}, Data: map[string]any{"available": true},
			OccurredAt: ptr(int64(1234)), SourceMachineID: m.ID, SourceSeq: seq,
		})
		if err != nil {
			t.Fatal(err)
		}
		return ev, inserted
	}
	first, inserted := up("01EVENT0000000000000000001", 1)
	if !inserted || *first.SourceSeq != 1 || *first.OccurredAt != 1234 {
		t.Fatalf("first = %+v inserted=%v", first, inserted)
	}
	// A retry of the same batch stores nothing.
	if _, inserted := up("01EVENT0000000000000000001", 1); inserted {
		t.Fatal("retry with the same ID and sequence was stored twice")
	}
	// The same sequence under a new ID is still the same event.
	if _, inserted := up("01EVENT0000000000000000009", 1); inserted {
		t.Fatal("same sequence under a new ID was stored")
	}
	// The same ID under a new sequence is the same event too.
	if _, inserted := up("01EVENT0000000000000000001", 2); inserted {
		t.Fatal("same ID under a new sequence was stored")
	}
	if _, inserted := up("01EVENT0000000000000000002", 2); !inserted {
		t.Fatal("the next sequence was not stored")
	}
	evs, err := f.EventsOfType(f.ctx, "machine.availability_changed", 0, 10)
	if err != nil || len(evs) != 2 {
		t.Fatalf("stored events = %d, %v, want 2", len(evs), err)
	}
}

func TestUploadedEventNeedsSourceAndID(t *testing.T) {
	f := newFixture(t)
	ev := consoleEvent("session.stopped")
	if _, _, err := f.AppendUploadedEvent(f.ctx, ev); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("no source: %v", err)
	}
	ev.SourceMachineID, ev.SourceSeq = "m", 1
	if _, _, err := f.AppendUploadedEvent(f.ctx, ev); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("no ID: %v", err)
	}
}

func TestEventQueries(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < 5; i++ {
		ev := consoleEvent("console.a")
		if i%2 == 1 {
			ev.Type = "console.b"
		}
		if _, err := f.AppendEvent(f.ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	all, err := f.EventsAfter(f.ctx, 0, 100)
	if err != nil || len(all) != 5 {
		t.Fatalf("EventsAfter = %d, %v", len(all), err)
	}
	for i := 1; i < len(all); i++ {
		if all[i].Rev <= all[i-1].Rev {
			t.Fatal("events are not in rev order")
		}
	}
	page, _ := f.EventsAfter(f.ctx, all[1].Rev, 2)
	if len(page) != 2 || page[0].Rev != all[2].Rev {
		t.Fatalf("page after rev %d = %+v", all[1].Rev, page)
	}
	if b, _ := f.EventsOfType(f.ctx, "console.b", 0, 100); len(b) != 2 {
		t.Fatalf("console.b events = %d, want 2", len(b))
	}
	if s, _ := f.EventsForSubject(f.ctx, store.Subject{Kind: store.SubjectConsole, ID: store.ConsoleSubjectID}, all[3].Rev, 100); len(s) != 1 {
		t.Fatalf("events for subject after rev = %d, want 1", len(s))
	}
}

// A tailing reader keeps the last rev it saw, so a lower rev must never commit
// after a higher one. The events lock makes a second appender wait for the
// first transaction to commit.
func TestEventsCommitInRevOrder(t *testing.T) {
	f := newFixture(t)
	firstAppended := make(chan struct{})
	releaseFirst := make(chan struct{})
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- f.InTx(f.ctx, func(ctx context.Context, tx *store.Tx) error {
			if _, err := tx.AppendEvent(ctx, consoleEvent("console.first")); err != nil {
				return err
			}
			close(firstAppended)
			<-releaseFirst
			return nil
		})
	}()
	<-firstAppended

	secondDone := make(chan store.Event, 1)
	go func() {
		ev, err := f.AppendEvent(f.ctx, consoleEvent("console.second"))
		if err != nil {
			t.Error(err)
		}
		secondDone <- ev
	}()
	select {
	case <-secondDone:
		t.Fatal("the second append finished while the first transaction was still open")
	case <-time.After(300 * time.Millisecond):
	}
	close(releaseFirst)
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	second := <-secondDone
	first, err := f.EventsOfType(f.ctx, "console.first", 0, 1)
	if err != nil || len(first) != 1 {
		t.Fatalf("first event: %v, %v", first, err)
	}
	if first[0].Rev >= second.Rev {
		t.Fatalf("first rev %d, second rev %d: the later commit got the lower rev", first[0].Rev, second.Rev)
	}
}

func TestConcurrentAppendsLeaveNoGapsOrDuplicates(t *testing.T) {
	f := newFixture(t)
	const n = 40
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() {
			_, err := f.AppendEvent(context.Background(), consoleEvent("console.load"))
			errs <- err
		}()
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	evs, err := f.EventsAfter(f.ctx, 0, 1000)
	if err != nil || len(evs) != n {
		t.Fatalf("events = %d, %v, want %d", len(evs), err, n)
	}
	for i, e := range evs {
		if e.Rev != int64(i+1) {
			t.Fatalf("event %d has rev %d: revs have a gap", i, e.Rev)
		}
	}
}

func TestTxRollsBackWritesAndEventsTogether(t *testing.T) {
	f := newFixture(t)
	boom := errors.New("boom")
	err := f.InTx(f.ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.CreateProject(ctx, store.NewProject{Slug: "p", Name: "p", Repositories: []store.NewRepository{{RepoURL: "git@github.com:a/b.git"}}}, owner); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("InTx = %v, want boom", err)
	}
	if ps, _ := f.ListProjects(f.ctx, true); len(ps) != 0 {
		t.Fatalf("projects after rollback = %d", len(ps))
	}
	if evs, _ := f.EventsAfter(f.ctx, 0, 10); len(evs) != 0 {
		t.Fatalf("events after rollback = %d, want 0: the event must roll back with the write", len(evs))
	}
}

func TestDataIsStoredAsJSON(t *testing.T) {
	f := newFixture(t)
	ev, err := f.AppendEvent(f.ctx, store.NewEvent{
		Type: "console.test", Actor: store.SystemActor, Subject: store.Subject{Kind: store.SubjectConsole, ID: "console"},
		Data: json.RawMessage(`{"nested":{"a":[1,2]}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Nested struct{ A []int } }
	if err := json.Unmarshal(ev.Data, &got); err != nil || len(got.Nested.A) != 2 {
		t.Fatalf("data = %s, %v", ev.Data, err)
	}
}
