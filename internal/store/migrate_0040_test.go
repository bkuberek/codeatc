package store_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// Migration 0040 marks the subscriptions whose name is not their provider's generated one as the owner's, so the
// account's email never replaces a name the owner chose.
func TestMigration0040MarksOwnerNamesAndKeepsGeneratedOnes(t *testing.T) {
	s := storetest.OpenUnmigrated(t)
	migrations, err := store.EmbeddedMigrations()
	if strings.HasPrefix(s.DatabaseURL(), "sqlite:") {
		migrations, err = store.EmbeddedSQLiteMigrations()
	}
	if err != nil {
		t.Fatal(err)
	}
	split := 0
	for i, m := range migrations {
		if m.Version() == 40 {
			split = i
			break
		}
	}
	if split == 0 {
		t.Fatal("migration 0040 missing")
	}
	if err := s.MigrateWith(t.Context(), migrations[:split]); err != nil {
		t.Fatal(err)
	}
	names := map[string][2]string{
		"s1": {"claude", "Claude subscription 1"},
		"s2": {"codex", "Codex subscription 12"},
		"s3": {"codex", "Team plan"},
		"s4": {"claude", "Claude subscription 1x"},
		"s5": {"codex", "Claude subscription 2"},
		"s6": {"claude", "Claude subscription 0"},
	}
	created := int64(0)
	for _, id := range []string{"s1", "s2", "s3", "s4", "s5", "s6"} {
		created++
		if err := s.RawExec(t.Context(), `INSERT INTO subscriptions(id,provider,name,created_at) VALUES('`+id+`','`+names[id][0]+`','`+names[id][1]+`',`+strconv.FormatInt(created, 10)+`)`); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	subs, err := s.ListSubscriptions(t.Context())
	if err != nil || len(subs) != len(names) {
		t.Fatalf("subscriptions = %+v, %v", subs, err)
	}
	owner := map[string]bool{"s1": false, "s2": false, "s3": true, "s4": true, "s5": true, "s6": true}
	for _, sub := range subs {
		if sub.OwnerNamed != owner[sub.ID] {
			t.Errorf("%s (%q): owner_named = %v, want %v", sub.ID, names[sub.ID][1], sub.OwnerNamed, owner[sub.ID])
		}
		if sub.Email != nil {
			t.Errorf("%s: email = %q, want none", sub.ID, *sub.Email)
		}
		if sub.Name != names[sub.ID][1] || sub.Provider != names[sub.ID][0] {
			t.Errorf("%s: name = %q, provider = %q, want %q, %q", sub.ID, sub.Name, sub.Provider, names[sub.ID][1], names[sub.ID][0])
		}
	}
}
