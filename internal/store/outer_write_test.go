package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// newProject is a project the test creates through the outer store, an atomic write.
func newProject(slug string) store.NewProject {
	return store.NewProject{Slug: slug, Name: slug, Repositories: []store.NewRepository{{Slug: slug, RepoURL: "git@github.com:example/" + slug + ".git"}}}
}

// A write through the outer Store with the context a transaction callback received fails fast on SQLite: the callback
// holds the writer admission the write would wait for (data-model.md, Storage). Before the marked context, both
// writes below waited for that admission forever.
func TestOuterWriteInsideCallbackFailsFast(t *testing.T) {
	if storetest.Backend() != "sqlite" {
		t.Skip("SQLite writer admission")
	}
	st := storetest.New(t)
	for _, tc := range []struct {
		name  string
		write func(ctx context.Context) error
	}{
		// DeleteOwnerSession is one admitted statement (serialized).
		{"statement", func(ctx context.Context) error { return st.DeleteOwnerSession(ctx, "digest") }},
		// CreateProject opens its own transaction (atomic).
		{"transaction", func(ctx context.Context) error {
			_, err := st.CreateProject(ctx, newProject("outer"), owner)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var outer error
			err := st.InTx(t.Context(), func(ctx context.Context, tx *store.Tx) error {
				if _, err := tx.CreateProject(ctx, newProject("inner-"+tc.name), owner); err != nil {
					return err
				}
				outer = tc.write(ctx)
				return nil
			})
			if err != nil {
				t.Fatalf("transaction: %v", err)
			}
			if !errors.Is(outer, store.ErrOuterWrite) {
				t.Fatalf("outer write inside the callback = %v, want ErrOuterWrite", outer)
			}
			if _, err := st.GetProjectBySlug(t.Context(), "inner-"+tc.name); err != nil {
				t.Fatalf("the transaction's own write: %v", err)
			}
		})
	}
	t.Run("InTx", func(t *testing.T) {
		// An outer InTx with the callback's context would wait for the same admission.
		var outer error
		err := st.InTx(t.Context(), func(ctx context.Context, _ *store.Tx) error {
			outer = st.InTx(ctx, func(context.Context, *store.Tx) error { return nil })
			return nil
		})
		if err != nil {
			t.Fatalf("transaction: %v", err)
		}
		if !errors.Is(outer, store.ErrOuterWrite) {
			t.Fatalf("outer transaction inside the callback = %v, want ErrOuterWrite", outer)
		}
	})
}

// The mark ends with its transaction, and it names one store: a context kept past the callback, or used on another
// store, writes as usual.
func TestCallbackContextOutsideItsTransaction(t *testing.T) {
	if storetest.Backend() != "sqlite" {
		t.Skip("SQLite writer admission")
	}
	st, other := storetest.New(t), storetest.New(t)
	var kept context.Context
	err := st.InTx(t.Context(), func(ctx context.Context, _ *store.Tx) error {
		kept = ctx
		_, err := other.CreateProject(ctx, newProject("other"), owner)
		return err
	})
	if err != nil {
		t.Fatalf("write to another store inside the callback: %v", err)
	}
	if _, err := st.CreateProject(kept, newProject("after"), owner); err != nil {
		t.Fatalf("write with the callback's context after its transaction: %v", err)
	}
}
