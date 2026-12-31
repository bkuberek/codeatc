package store_test

import (
	"context"
	"errors"
	"fmt"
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
			go func() {
				writer <- st.InTx(ctx, func(context.Context, *store.Tx) error { close(held); <-release; return nil })
			}()
			<-held
			defer func() {
				releaseWriter()
				if err := <-writer; err != nil {
					t.Error(err)
				}
			}()
			// The transaction holds one connection; the only other connection is used
			// for this pragma and the concurrent call below.
			if err := st.DisableSQLiteBusyWait(ctx); err != nil {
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
// the writer queue (SQLite) or issues its guarded update (Postgres).
func TestOwnerSessionRefreshRechecksAfterWriter(t *testing.T) {
	for _, name := range []string{"expiry", "elapsed expiry", "deletion", "competing refresh", "cancellation"} {
		t.Run(name, func(t *testing.T) {
			clock := storetest.NewClock(t0)
			st := storetest.New(t, store.WithClock(clock.Now), store.WithMaxConns(3))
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
				writer <- st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
					// Hold the session row on Postgres as well as SQLite's writer slot.
					if err := tx.RawExec(ctx, "UPDATE owner_sessions SET last_seen_at = last_seen_at WHERE token_digest = $1", "digest"); err != nil {
						return err
					}
					close(held)
					select {
					case <-mutate:
					case <-release:
						return nil
					}
					var err error
					switch name {
					case "expiry":
						err = tx.RawExec(ctx, "UPDATE owner_sessions SET expires_at = $2 WHERE token_digest = $1", "digest", clock.Now().UnixMilli())
					case "elapsed expiry":
						// The row is unchanged; the session expires while the refresh waits.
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
			if storetest.Backend() != "sqlite" {
				waitForOwnerRefreshLockWait(t, st)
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
				if storetest.Backend() != "sqlite" {
					// Postgres may still finish the statement that was already waiting on the
					// row; a late last_seen_at stamp grants nothing.
					return
				}
				// A subsequent transaction is a barrier before inspecting persisted state.
				if err := st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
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
				if n, err := st.RawCount(ctx, "owner_sessions", fmt.Sprintf("last_seen_at = %d", want)); err != nil || n != 1 {
					t.Fatalf("persisted competing stamps = %d, %v; want 1", n, err)
				}
			} else {
				if !errors.Is(got.err, store.ErrNotFound) {
					t.Fatalf("refresh = %v, want ErrNotFound", got.err)
				}
				// After elapsed expiry Postgres may stamp the expired row with its pre-wait
				// bound; the session is refused all the same.
				if name != "elapsed expiry" {
					if n, err := st.RawCount(ctx, "owner_sessions", fmt.Sprintf("last_seen_at <> %d", created.LastSeenAt)); err != nil || n != 0 {
						t.Fatalf("invalid session changed %d stamps, %v", n, err)
					}
				}
			}
		})
	}
}

// waitForOwnerRefreshLockWait waits until the refresh's guarded update is blocked
// on the held session row, so the writer's change commits while it waits.
func waitForOwnerRefreshLockWait(t *testing.T, st *store.Store) {
	t.Helper()
	where := "datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%UPDATE owner_sessions SET last_seen_at = $2%'"
	deadline := time.Now().Add(5 * time.Second)
	for {
		n, err := st.RawCount(t.Context(), "pg_stat_activity", where)
		if err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the refresh never waited on the session row lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
