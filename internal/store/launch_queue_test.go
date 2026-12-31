package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestLaunchQueueBoundsOrderingAndTransitions(t *testing.T) {
	f := newFixture(t)
	machine := f.machine(t, "alpha")
	projects := []store.Project{f.project(t, "queue-one"), f.project(t, "queue-two"), f.project(t, "queue-three")}
	add := func(project int, id string) (store.QueuedLaunch, error) {
		return f.QueueLaunch(f.ctx, store.QueuedLaunch{ID: id, LaunchID: "launch-" + id, ProjectID: projects[project].ID, MachineID: &machine.ID,
			Request: json.RawMessage(`{"prompt":"Example task"}`), RequestedByKind: store.ActorOwner, RequestedByID: owner,
			ExpiresAt: f.Now().Add(time.Hour).UnixMilli(), LastReasons: json.RawMessage(`[{"code":"worker_cap","message":"alpha has no room"}]`)})
	}
	for n := range 20 {
		if _, err := add(0, fmt.Sprintf("entry-%02d", n)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := add(0, "project-overflow"); !errors.Is(err, store.ErrQueueFull) {
		t.Fatalf("project bound = %v", err)
	}
	for n := range 20 {
		if _, err := add(1, fmt.Sprintf("other-%02d", n)); err != nil {
			t.Fatal(err)
		}
	}
	for n := range 10 {
		if _, err := add(2, fmt.Sprintf("third-%02d", n)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := add(2, "global-overflow"); !errors.Is(err, store.ErrQueueFull) {
		t.Fatalf("global bound = %v", err)
	}
	// Idempotency remains available even when the queue is full.
	repeated, err := add(0, "entry-00")
	if err != nil || repeated.ID != "entry-00" {
		t.Fatalf("repeat=%+v %v", repeated, err)
	}
	entries, err := f.ListLaunchQueue(f.ctx, projects[0].ID, machine.ID)
	if err != nil || len(entries) != 20 || entries[0].ID != "entry-00" || entries[19].ID != "entry-19" {
		t.Fatalf("FIFO=%+v %v", entries, err)
	}
	// A failed containing transaction rolls the transition and event back together.
	rollback := errors.New("rollback")
	err = f.InTx(f.ctx, func(ctx context.Context, tx *store.Tx) error {
		changed, err := tx.FinishQueuedLaunch(ctx, "entry-00", "expired", "", []protocol.LaunchBlock{{Code: "worker_cap", Message: "alpha has no room"}}, store.SystemActor)
		if err != nil || !changed {
			t.Fatalf("finish=%v %v", changed, err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if entry, _ := f.GetQueuedLaunch(f.ctx, "entry-00"); entry.State != "queued" {
		t.Fatal("transition did not roll back")
	}
	for n := range 2 {
		changed, err := f.FinishQueuedLaunch(f.ctx, "entry-00", "canceled", "", []protocol.LaunchBlock{{Code: "worker_cap", Message: "alpha has no room"}}, store.OwnerActor(owner))
		if err != nil || changed != (n == 0) {
			t.Fatalf("finish %d=%v %v", n, changed, err)
		}
	}
	if f.countEvents(t, "launch.queued") != 50 || f.countEvents(t, "launch.dequeued") != 1 {
		t.Fatal("missing or duplicate events")
	}
	events, err := f.EventsOfType(f.ctx, protocol.EventLaunchDequeued, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var event protocol.LaunchQueueEvent
	if err := json.Unmarshal(events[0].Data, &event); err != nil {
		t.Fatal(err)
	}
	if len(event.Reasons) != 1 || event.Reasons[0].Code != "worker_cap" {
		t.Fatalf("event reasons = %+v", event.Reasons)
	}
	if _, err := add(2, "reclaimed-slot"); err != nil {
		t.Fatal(err)
	}
}
