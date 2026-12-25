package store_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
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

// The admission context signals after the initial read, when the refresh reaches
// the writer queue (SQLite) or begins its lock-taking transaction (Postgres).
func TestOwnerSessionRefreshRechecksAfterWriter(t *testing.T) {
	for _, name := range []string{"expiry", "deletion", "competing refresh", "cancellation"} {
		t.Run(name, func(t *testing.T) {
			clock := storetest.NewClock(t0)
			var updates atomic.Int32
			st := storetest.New(t, store.WithClock(clock.Now), store.WithMaxConns(3),
				store.WithQueryHook(func(_ context.Context, query string, _ []any) {
					if strings.Contains(query, "UPDATE owner_sessions SET last_seen_at") {
						updates.Add(1)
					}
				}))
			ctx := t.Context()
			created, err := st.CreateOwnerSession(ctx, "digest", owner, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			clock.Advance(store.OwnerSeenEvery)
			base, cancel := context.WithCancel(ctx)
			defer cancel()
			refreshCtx, admitted := st.OwnerRefreshAdmission(base)
			held := make(chan struct{})
			mutate := make(chan struct{})
			changed := make(chan error, 1)
			release := make(chan struct{})
			writer := make(chan error, 1)
			var once sync.Once
			releaseWriter := func() { once.Do(func() { close(release) }) }
			go func() {
				writer <- st.InTx(ctx, func(tx *store.Tx) error {
					close(held)
					select {
					case <-mutate:
					case <-release:
						return nil
					}
					var err error
					switch name {
					case "expiry":
						clock.Advance(time.Hour - store.OwnerSeenEvery)
					case "deletion":
						err = tx.DeleteOwnerSession(ctx, "digest")
					case "competing refresh":
						clock.Advance(time.Second)
						_, err = tx.TouchOwnerSession(ctx, "digest")
						// The waiter must return the competing stamp rather than either its
						// stale pre-queue time or its newer post-queue time.
						clock.Advance(time.Second)
					}
					changed <- err
					<-release
					return err
				})
			}()
			<-held
			defer func() {
				releaseWriter()
				if err := <-writer; err != nil {
					t.Error(err)
				}
			}()
			type outcome struct {
				session store.OwnerSession
				err     error
			}
			result := make(chan outcome, 1)
			go func() {
				session, err := st.TouchOwnerSession(refreshCtx, "digest")
				result <- outcome{session, err}
			}()
			select {
			case <-admitted:
			case got := <-result:
				t.Fatalf("refresh returned before admission: %v", got.err)
			case <-time.After(5 * time.Second):
				t.Fatal("refresh did not reach writer admission")
			}
			close(mutate)
			if err := <-changed; err != nil {
				t.Fatal(err)
			}
			if name == "cancellation" {
				cancel()
				// Keep the other writer active until the cancellation has returned.
				select {
				case got := <-result:
					if !errors.Is(got.err, context.Canceled) {
						t.Fatalf("refresh = %v, want context.Canceled", got.err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("cancellation waited for the active writer")
				}
				releaseWriter()
				// A subsequent transaction is a barrier before inspecting persisted state.
				if err := st.InTx(ctx, func(tx *store.Tx) error {
					n, err := tx.RawCount(ctx, "owner_sessions", fmt.Sprintf("last_seen_at <> %d", created.LastSeenAt))
					if err != nil {
						return err
					}
					if n != 0 {
						return fmt.Errorf("canceled refresh changed %d stamps", n)
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				if got := updates.Load(); got != 0 {
					t.Fatalf("canceled refresh issued %d updates", got)
				}
				return
			}
			releaseWriter()
			var got outcome
			select {
			case got = <-result:
			case <-time.After(5 * time.Second):
				t.Fatal("refresh did not finish after writer release")
			}
			if name == "competing refresh" {
				want := t0.Add(store.OwnerSeenEvery + time.Second).UnixMilli()
				if got.err != nil || got.session.LastSeenAt != want {
					t.Fatalf("refresh = %+v, %v; want stamp %d", got.session, got.err, want)
				}
				if n := updates.Load(); n != 1 {
					t.Fatalf("refreshes issued %d updates, want only the competing update", n)
				}
				if n, err := st.RawCount(ctx, "owner_sessions", fmt.Sprintf("last_seen_at = %d", want)); err != nil || n != 1 {
					t.Fatalf("persisted competing stamps = %d, %v; want 1", n, err)
				}
			} else {
				if !errors.Is(got.err, store.ErrNotFound) {
					t.Fatalf("refresh = %v, want ErrNotFound", got.err)
				}
				if n := updates.Load(); n != 0 {
					t.Fatalf("invalid session issued %d updates", n)
				}
			}
		})
	}
}
