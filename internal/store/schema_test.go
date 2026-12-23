package store_test

import (
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// The Postgres and the SQLite migrations end with the same tables, columns with their type class and nullability,
// keys, foreign keys with their ON DELETE, and indexes (data-model.md, Tests). CHECK constraints are not compared:
// the regex checks differ by design.
func TestTheSchemasOfBothBackendsMatch(t *testing.T) {
	storetest.RequirePostgres(t, "it compares the Postgres schema with SQLite's, and the SQLite one always runs")
	ctx := t.Context()
	pg, err := storetest.New(t).SchemaFacts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lite, err := storetest.NewSQLite(t).SchemaFacts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pg) < 300 {
		t.Fatalf("only %d facts read from Postgres", len(pg))
	}
	for _, f := range pg {
		if !slices.Contains(lite, f) {
			t.Errorf("Postgres has, SQLite lacks: %s", f)
		}
	}
	for _, f := range lite {
		if !slices.Contains(pg, f) {
			t.Errorf("SQLite has, Postgres lacks: %s", f)
		}
	}
}
