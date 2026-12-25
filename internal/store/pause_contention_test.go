package store_test

import (
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// Authentication refresh and the desired-state broadcast are writes on the pause path.
// They must wait in the same writer queue as daemon uploads rather than race them
// for SQLite's lock. A zero busy timeout makes that race fail deterministically.
func TestPauseWritesWaitForSQLiteWriter(t *testing.T) {
	if storetest.Backend() != "sqlite" {
		t.Skip("SQLite writer contention")
	}
	for _, name := range []string{"owner session refresh", "desired state broadcast"} {
		t.Run(name, func(t *testing.T) {
			clock := storetest.NewClock(t0)
			st := storetest.New(t, store.WithClock(clock.Now), store.WithMaxConns(2))
			ctx := t.Context()
			if _, err := st.CreateOwnerSession(ctx, "digest", owner, time.Hour); err != nil {
				t.Fatal(err)
			}
			clock.Advance(store.OwnerSeenEvery)
			held := make(chan struct{})
			release := make(chan struct{})
			writer := make(chan error, 1)
			var once sync.Once
			releaseWriter := func() { once.Do(func() { close(release) }) }
			go func() { writer <- st.InTx(ctx, func(_ *store.Tx) error { close(held); <-release; return nil }) }()
			<-held
			defer func() {
				releaseWriter()
				if err := <-writer; err != nil {
					t.Error(err)
				}
			}()
			// The transaction holds one connection; the only other connection is used
			// for this pragma and the concurrent call below.
			if err := st.RawExec(ctx, "PRAGMA busy_timeout=0"); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() {
				var err error
				if name == "owner session refresh" {
					_, err = st.TouchOwnerSession(ctx, "digest")
				} else {
					err = st.BumpAllDesiredRevs(ctx)
				}
				result <- err
			}()
			select {
			case err := <-result:
				t.Fatalf("pause write did not wait for the active writer: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			// Releasing the active writer lets the queued pause write complete.
			releaseWriter()
			select {
			case err := <-result:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("pause write did not complete after the writer committed")
			}
		})
	}
}
