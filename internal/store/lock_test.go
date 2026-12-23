package store_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

// One process at a time opens a SQLite file: a second store is refused while the first holds the lock file, and
// opens once it is closed (data-model.md, SQLite file).
func TestASQLiteFileHasOneStoreAtATime(t *testing.T) {
	url := store.SQLiteURL(filepath.Join(t.TempDir(), "atc-tower.db"))
	first, err := store.Open(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Open(t.Context(), url); !errors.Is(err, store.ErrDatabaseInUse) || store.IsUnavailable(err) {
		t.Fatalf("second open = %v, want ErrDatabaseInUse, final", err)
	}
	first.Close()
	again, err := store.Open(t.Context(), url)
	if err != nil {
		t.Fatalf("open after close: %v", err)
	}
	again.Close()
}
