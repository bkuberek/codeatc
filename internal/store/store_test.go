package store_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestStoreOptions(t *testing.T) {
	ctx := context.Background()
	n := 0
	s := storetest.New(t, store.WithClock(func() time.Time { return t0 }), store.WithIDGenerator(func() string {
		n++
		return fmt.Sprintf("ID%024d", n)
	}))
	if err := s.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if !s.Now().Equal(t0) {
		t.Fatalf("Now = %s, want the injected clock", s.Now())
	}
	if id := s.NewID(); id != "ID000000000000000000000001" {
		t.Fatalf("NewID = %s, want the injected generator", id)
	}
	ev, err := s.AppendEvent(ctx, consoleEvent("console.test"))
	if err != nil || ev.ID != "ID000000000000000000000002" || ev.RecordedAt != t0.UnixMilli() {
		t.Fatalf("event = %+v, %v", ev, err)
	}
}

func TestSessionLive(t *testing.T) {
	if !(store.Session{State: store.StateIdle}).Live() || (store.Session{State: store.StateEnded}).Live() {
		t.Fatal("Live disagrees with the ended state")
	}
}

func TestCancelPendingApprovals(t *testing.T) {
	f := newFixture(t)
	one, two := f.project(t, "one"), f.project(t, "two")
	a1 := newApproval(t, f, one, "l1", "")
	a2 := newApproval(t, f, two, "l2", "")
	a3 := newApproval(t, f, two, "l3", "")

	if n, err := f.CancelPendingApprovals(f.ctx, one.ID, "paused"); err != nil || n != 1 {
		t.Fatalf("cancel one project = %d, %v", n, err)
	}
	if got, _ := f.GetApproval(f.ctx, a2.ID); got.State != store.ApprovalPending {
		t.Fatalf("another project's approval = %s", got.State)
	}
	if n, err := f.CancelPendingApprovals(f.ctx, "", "hands_off"); err != nil || n != 2 {
		t.Fatalf("cancel all = %d, %v", n, err)
	}
	for _, id := range []string{a1.ID, a2.ID, a3.ID} {
		if got, _ := f.GetApproval(f.ctx, id); got.State != store.ApprovalCanceled || got.DecidedAt != nil {
			t.Fatalf("approval %s = %+v", id, got)
		}
	}
	evs, _ := f.EventsOfType(f.ctx, "approval.canceled", 0, 10)
	if len(evs) != 3 || jsonField(t, evs[0].Data, "reason") != "paused" || jsonField(t, evs[2].Data, "reason") != "hands_off" {
		t.Fatalf("events = %+v", evs)
	}
}
