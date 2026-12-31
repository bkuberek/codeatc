package store_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bkuberek/codeatc/internal/store"
)

// A database that cannot answer is not a refused credential: a daemon told "bad credential" stops calling, and
// one told "unavailable" waits and tries again.
func TestAnOutageIsNotABadCredentialOrABadJoinToken(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	canceled, cancel := context.WithCancel(f.ctx)
	cancel()

	_, err := f.AuthenticateMachine(canceled, "credential-alpha")
	if err == nil || errors.Is(err, store.ErrBadCredential) {
		t.Fatalf("authenticate with a dead context = %v", err)
	}
	if got, err := f.AuthenticateMachine(f.ctx, "credential-alpha"); err != nil || got.ID != m.ID {
		t.Fatalf("authenticate = %v, %v", got.ID, err)
	}

	_, err = f.RegisterMachine(canceled, store.Registration{GrantID: "g", SecretDigest: "s", MachineID: f.NewID(), Name: "beta", CredentialDigest: "c"})
	if err == nil || errors.Is(err, store.ErrBadJoinToken) {
		t.Fatalf("register with a dead context = %v", err)
	}
}

func TestLockMachineRefusesARevokedMachine(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	err := f.InTx(f.ctx, func(ctx context.Context, tx *store.Tx) error {
		got, err := tx.LockMachine(ctx, m.ID)
		if err != nil || got.ID != m.ID {
			t.Errorf("lock = %v, %v", got.ID, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.RevokeMachine(f.ctx, m.ID, owner); err != nil {
		t.Fatal(err)
	}
	err = f.InTx(f.ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.LockMachine(ctx, m.ID)
		return err
	})
	if !errors.Is(err, store.ErrMachineRevoked) {
		t.Fatalf("lock of a revoked machine = %v", err)
	}
	err = f.InTx(f.ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.LockMachine(ctx, "nobody")
		return err
	})
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("lock of an unknown machine = %v", err)
	}
}

// A refused statement aborts a Postgres transaction. Try puts a savepoint around the change, so the writes before
// and after it stay.
func TestTryKeepsTheTransactionUsableAfterARefusal(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	if _, err := f.CreateJoinGrant(f.ctx, store.JoinGrant{ID: "taken", SecretDigest: "s", MachineName: "beta", CreatedBy: owner, ExpiresAt: f.ms() + 60_000}); err != nil {
		t.Fatal(err)
	}
	err := f.InTx(f.ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.AppendEvent(ctx, consoleEvent("console.before")); err != nil {
			return err
		}
		// A unique violation, which aborts the statement and so the transaction without a savepoint.
		refused := tx.Try(ctx, func(tx *store.Tx) error {
			if _, err := tx.AppendEvent(ctx, consoleEvent("console.rolled_back")); err != nil {
				return err
			}
			_, err := tx.CreateJoinGrant(ctx, store.JoinGrant{ID: "taken", SecretDigest: "s", MachineName: "beta", CreatedBy: owner, ExpiresAt: f.ms() + 60_000})
			return err
		})
		if !errors.Is(refused, store.ErrConflict) {
			t.Errorf("the refused change = %v, want ErrConflict", refused)
		}
		// A change the caller refuses itself rolls back too.
		own := errors.New("not today")
		if err := tx.Try(ctx, func(tx *store.Tx) error {
			if _, err := tx.AppendEvent(ctx, consoleEvent("console.also_rolled_back")); err != nil {
				return err
			}
			return own
		}); !errors.Is(err, own) {
			t.Errorf("Try returned %v", err)
		}
		if err := tx.Try(ctx, func(tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, consoleEvent("console.kept"))
			return err
		}); err != nil {
			t.Errorf("a good change after a refusal = %v", err)
		}
		_, err := tx.AdvanceEventsHighWater(ctx, m.ID, 7)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for typ, want := range map[string]int{"console.before": 1, "console.kept": 1, "console.rolled_back": 0, "console.also_rolled_back": 0} {
		if got := f.countEvents(t, typ); got != want {
			t.Errorf("%s events = %d, want %d", typ, got, want)
		}
	}
	if got, _ := f.GetMachine(f.ctx, m.ID); got.EventsHighWater != 7 {
		t.Errorf("high water = %d", got.EventsHighWater)
	}
}

// The savepoint must not let the transaction append events without the ordering lock: Try takes it first, so a
// rollback to the savepoint cannot release it.
func TestTryHoldsTheEventsLockThroughARollback(t *testing.T) {
	f := newFixture(t)
	inTx, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- f.InTx(f.ctx, func(ctx context.Context, tx *store.Tx) error {
			_ = tx.Try(ctx, func(tx *store.Tx) error {
				if _, err := tx.AppendEvent(ctx, consoleEvent("console.first")); err != nil {
					return err
				}
				return errors.New("roll back")
			})
			close(inTx)
			<-release
			return nil
		})
	}()
	<-inTx

	appended := make(chan error, 1)
	go func() {
		_, err := f.AppendEvent(f.ctx, consoleEvent("console.second"))
		appended <- err
	}()
	select {
	case err := <-appended:
		t.Fatalf("an appender passed the open transaction's lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-appended; err != nil {
		t.Fatal(err)
	}
}

func TestIsUnavailable(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"connection refused", &net.OpError{Op: "dial", Err: errors.New("connection refused")}, true},
		{"wrapped like the pool wraps it", fmt.Errorf("store: ping database: %w", &net.OpError{Op: "dial"}), true},
		{"deadline", context.DeadlineExceeded, true},
		{"dropped connection", io.ErrUnexpectedEOF, true},
		{"server starting up", &pgconn.PgError{Code: "57P03"}, true},
		{"too many connections", &pgconn.PgError{Code: "53300"}, true},
		{"connection exception", &pgconn.PgError{Code: "08006"}, true},
		{"wrong password", &pgconn.PgError{Code: "28P01"}, false},
		{"constraint", &pgconn.PgError{Code: "23505"}, false},
		{"canceled by the caller", context.Canceled, false},
		{"an answer of the store", store.ErrNotFound, false},
		{"a conflict", fmt.Errorf("x: %w", store.ErrConflict), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := store.IsUnavailable(tt.err); got != tt.want {
				t.Errorf("IsUnavailable(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

func TestOpenRefusesABadConnectionStringWithASentinel(t *testing.T) {
	_, err := store.Open(t.Context(), "postgres://user:hunter2@host:notaport/db")
	if !errors.Is(err, store.ErrBadConnString) {
		t.Fatalf("Open = %v, want ErrBadConnString", err)
	}
}
