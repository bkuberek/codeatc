package store_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// A SQLite database's nightly copy holds what the database held, readable as a database of its own; a second copy
// of a day replaces the first, and only the newest seven days stay (data-model.md, SQLite file).
func TestBackupsOfASQLiteDatabase(t *testing.T) {
	dir := t.TempDir()
	s, err := store.Open(t.Context(), store.SQLiteURL(filepath.Join(dir, "atc-tower.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(t.Context(), store.NewProject{Slug: "kept", Name: "Kept",
		Repositories: []store.NewRepository{{Slug: "kept", RepoURL: "git@github.com:example/kept.git"}}}, owner); err != nil {
		t.Fatal(err)
	}
	var last string
	for day := 1; day <= 9; day++ {
		for range 2 {
			if last, err = s.Backup(t.Context(), "2026-12-0"+string(rune('0'+day))); err != nil {
				t.Fatal(err)
			}
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, "backups"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != store.BackupsKept || entries[0].Name() != "atc-tower-2026-12-03.db" {
		t.Fatalf("backups = %v", entries)
	}
	info, err := os.Stat(last)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the copy's mode = %v, %v", info.Mode(), err)
	}
	restored, err := store.Open(t.Context(), store.SQLiteURL(last))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if err := restored.Migrate(t.Context()); err != nil {
		t.Fatalf("the copy is not at the binary's schema: %v", err)
	}
	if _, err := restored.GetProjectBySlug(t.Context(), "kept"); err != nil {
		t.Fatalf("the copy lacks the project: %v", err)
	}
}

// On Postgres the backups are the owner's: Backup writes nothing.
func TestBackupOnPostgresDoesNothing(t *testing.T) {
	storetest.RequirePostgres(t, "it checks the Postgres side")
	if path, err := storetest.New(t).Backup(t.Context(), "2026-12-01"); path != "" || err != nil {
		t.Fatalf("Backup = %q, %v", path, err)
	}
}

// A database still in lab-console.db, from before the rename to CodeATC, keeps the old name for its copies, and
// retention counts the copies of both names together (deployment.md, "Old directories").
func TestBackupsOfTheOldFileKeepTheOldName(t *testing.T) {
	dir := t.TempDir()
	s, err := store.Open(t.Context(), store.SQLiteURL(filepath.Join(dir, "lab-console.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "backups"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "backups", "atc-tower-2026-11-30.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for day := 1; day <= 7; day++ {
		if _, err := s.Backup(t.Context(), "2026-12-0"+string(rune('0'+day))); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, "backups"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != store.BackupsKept || entries[0].Name() != "lab-console-2026-12-01.db" {
		t.Fatalf("backups = %v", entries)
	}
}

func TestFailedBackupKeepsPreviousCopy(t *testing.T) {
	s := openBackupSource(t, filepath.Join(t.TempDir(), "atc-tower.db"), "alpha")
	path, err := s.Backup(t.Context(), "2026-12-31")
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Backup(ctx, "2026-12-31"); err == nil {
		t.Fatal("canceled backup succeeded")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("previous valid backup changed or disappeared: %v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Fatalf("failed backup left debris: %v, %v", entries, err)
	}
}

func TestBackupNamesAndRetentionDistinguishDatabaseFiles(t *testing.T) {
	dir := t.TempDir()
	sources := []string{"alpha.db", "beta.db", "alpha", "atc-tower.db", "lab-console.db"}
	paths := make(map[string]string)
	for i, name := range sources {
		s := openBackupSource(t, filepath.Join(dir, name), fmt.Sprintf("source-%d", i))
		path, err := s.Backup(t.Context(), "2026-12-01")
		if err != nil {
			t.Fatal(err)
		}
		if previous, ok := paths[path]; ok && previous != name {
			t.Fatalf("%s and %s overwrite the same backup", previous, name)
		}
		paths[path] = name
		if i == 0 {
			for day := 2; day <= 9; day++ {
				if _, err := s.Backup(t.Context(), fmt.Sprintf("2026-12-%02d", day)); err != nil {
					t.Fatal(err)
				}
			}
			delete(paths, path)
		}
	}
	s := openBackupSource(t, filepath.Join(dir, "gamma.db"), "gamma")
	for day := 1; day <= 9; day++ {
		if _, err := s.Backup(t.Context(), fmt.Sprintf("2026-12-%02d", day)); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, "backups"))
	if err != nil || len(entries) != 2*store.BackupsKept+len(paths) {
		t.Fatalf("independent retention: %d entries, %v", len(entries), err)
	}
	for path, name := range paths {
		restored, err := store.Open(t.Context(), store.SQLiteURL(path))
		if err != nil {
			t.Fatalf("restore %s: %v", name, err)
		}
		if err := restored.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
		index := slices.Index(sources, name)
		if _, err := restored.GetProjectBySlug(t.Context(), fmt.Sprintf("source-%d", index)); err != nil {
			t.Fatalf("wrong contents for %s: %v", name, err)
		}
		restored.Close()
	}
}

func openBackupSource(t *testing.T, path, slug string) *store.Store {
	t.Helper()
	s, err := store.Open(t.Context(), store.SQLiteURL(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(t.Context(), store.NewProject{Slug: slug, Name: slug, Repositories: []store.NewRepository{{Slug: "repo", RepoURL: "https://github.com/example/repo"}}}, owner); err != nil {
		t.Fatal(err)
	}
	return s
}
