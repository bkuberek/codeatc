package store_test

import (
	"context"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// Two overlapping progress calls of one lane both apply: ReportProgress reads the row inside its transaction, so
// the second call starts from the first call's result (work.md, "Progress").
func TestReportProgressOverlappingCallsBothApply(t *testing.T) {
	storetest.RequirePostgres(t, "the overlap is forced with the events lock, which is a Postgres advisory lock")
	f := newFixture(t)
	p := f.project(t, "demo")
	m := f.machine(t, "alpha")
	s := f.started(t, m.ID, p.ID, 4242)
	n := func(v int) *int { return &v }

	held, release, holderDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		holderDone <- f.InTx(f.ctx, func(_ context.Context, _ *store.Tx) error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	results := make(chan error, 2)
	go func() {
		_, _, err := f.ReportProgress(f.ctx, s.LaneID, store.Progress{Item: "tst-1", Done: n(1), Total: n(5)})
		results <- err
	}()
	go func() {
		_, _, err := f.ReportProgress(f.ctx, s.LaneID, store.Progress{State: "blocked"})
		results <- err
	}()
	// Both calls wait: one on the events lock, the other on the lane's row lock (or the events lock before the fix).
	for {
		var waiting int
		if err := f.RawQueryRow(f.ctx, `SELECT count(*) FROM pg_locks WHERE NOT granted`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= 2 {
			break
		}
	}
	close(release)
	if err := <-holderDone; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.GetSession(f.ctx, s.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	item, state := "", ""
	if got.IssueRef != nil {
		item = *got.IssueRef
	}
	if got.WorkState != nil {
		state = *got.WorkState
	}
	if item != "tst-1" || state != "blocked" || got.WorkDone == nil || *got.WorkDone != 1 {
		t.Fatalf("after both calls: item %q, state %q, done %v: one call's change was lost", item, state, got.WorkDone)
	}
}
