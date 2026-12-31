package store_test

import (
	"context"
	"testing"
	"time"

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
	// Both calls wait on the events advisory lock of this database, held by the open transaction above. Only this
	// database's advisory waits count: other packages' tests share the server. A call that returns while the lock is
	// still held failed early: fail at once instead of waiting for a second waiter that never comes.
	const waitingOnEvents = `SELECT count(*) FROM pg_locks WHERE NOT granted AND locktype = 'advisory'
		AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`
	for waiting := 0; waiting < 2; {
		if err := f.RawQueryRow(f.ctx, waitingOnEvents).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= 2 {
			break
		}
		select {
		case err := <-results:
			t.Fatalf("a progress call returned before it waited on the events lock: %v", err)
		case <-f.ctx.Done():
			t.Fatalf("waiting for both calls to block: %v", f.ctx.Err())
		case <-time.After(10 * time.Millisecond):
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
