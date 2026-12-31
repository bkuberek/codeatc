package store_test

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestSubscriptionKeysCannotPrecedeTheConsoleSecret(t *testing.T) {
	for _, mode := range []string{"detection", "usage", "uploaded_detection", "uploaded_usage"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			alpha := f.machine(t, "alpha")
			record := func(q *store.Queries) error {
				if strings.HasSuffix(mode, "usage") {
					_, err := q.ResolveSubscription(f.ctx, alpha.ID, "codex", strings.Repeat("ab", 32), "pro")
					return err
				}
				return q.DetectSubscription(f.ctx, alpha.ID, "codex", strings.Repeat("ab", 32), "pro", "")
			}
			var err error
			if strings.HasPrefix(mode, "uploaded_") {
				err = f.InTx(f.ctx, func(_ context.Context, tx *store.Tx) error { return record(tx.Queries) })
			} else {
				err = record(f.Queries)
			}
			if err != nil {
				t.Fatal(err)
			}
			var secrets int
			if err := f.RawQueryRow(f.ctx, `SELECT count(*) FROM subscription_secrets`).Scan(&secrets); err != nil {
				t.Fatal(err)
			}
			if secrets != 1 {
				t.Fatal("a subscription key committed before the console secret")
			}
			if _, err := f.SubscriptionSecret(f.ctx); err != nil {
				t.Fatalf("desired state cannot read the secret: %v", err)
			}
		})
	}
}

func TestADesiredReadSeesAConcurrentFirstSubscriptionReport(t *testing.T) {
	held, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	var hold atomic.Bool
	hold.Store(true)
	st := storetest.New(t, store.WithClock(func() time.Time { return t0 }), store.WithQueryHook(func(ctx context.Context, query string, _ []any) {
		if query == `SELECT EXISTS(SELECT 1 FROM subscription_keys)` && hold.CompareAndSwap(true, false) {
			close(held)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	}))
	f := &fixture{Store: st, clock: storetest.NewClock(t0), ctx: t.Context()}
	alpha := f.machine(t, "alpha")
	done := make(chan struct{})
	var readErr error
	go func() { defer close(done); _, readErr = st.SubscriptionSecret(t.Context()) }()
	defer func() { unblock(); <-done }()
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("desired read did not reach the missing-secret check")
	}
	if err := st.DetectSubscription(t.Context(), alpha.ID, "codex", strings.Repeat("ab", 32), "pro", ""); err != nil {
		t.Fatal(err)
	}
	unblock()
	select {
	case <-done:
		if readErr != nil {
			t.Fatalf("desired read rejected the concurrently created secret: %v", readErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("desired read did not finish")
	}
}

func TestMissingSubscriptionSecretRefusesNewKeys(t *testing.T) {
	for _, mode := range []string{"detection", "usage", "uploaded_detection", "uploaded_usage"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			alpha := f.machine(t, "alpha")
			if err := f.DetectSubscription(f.ctx, alpha.ID, "codex", strings.Repeat("ab", 32), "pro", ""); err != nil {
				t.Fatal(err)
			}
			if err := f.RawExec(f.ctx, `DELETE FROM subscription_secrets`); err != nil {
				t.Fatal(err)
			}
			record := func(q *store.Queries) error {
				if strings.HasSuffix(mode, "usage") {
					_, err := q.ResolveSubscription(f.ctx, alpha.ID, "codex", strings.Repeat("cd", 32), "pro")
					return err
				}
				return q.DetectSubscription(f.ctx, alpha.ID, "codex", strings.Repeat("cd", 32), "pro", "")
			}
			var err error
			if strings.HasPrefix(mode, "uploaded_") {
				err = f.InTx(f.ctx, func(_ context.Context, tx *store.Tx) error { return record(tx.Queries) })
			} else {
				err = record(f.Queries)
			}
			if err == nil {
				t.Fatal("a new key was accepted after losing the console secret")
			}
			var secrets, keys int
			if err := f.RawQueryRow(f.ctx, `SELECT count(*) FROM subscription_secrets`).Scan(&secrets); err != nil {
				t.Fatal(err)
			}
			if err := f.RawQueryRow(f.ctx, `SELECT count(*) FROM subscription_keys`).Scan(&keys); err != nil {
				t.Fatal(err)
			}
			if secrets != 0 || keys != 1 {
				t.Fatalf("recovery guard changed stored rows: secrets=%d, keys=%d", secrets, keys)
			}
		})
	}
}
