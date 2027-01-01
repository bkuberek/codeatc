package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/setup"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestPurgeKeepsOtherDatabaseBackups(t *testing.T) {
	for _, source := range []string{"alpha.db", "atc-tower.db", "lab-console.db"} {
		t.Run(source, func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(home, "data")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			paths := make(map[string]string)
			for _, name := range []string{source, "beta.db"} {
				path := filepath.Join(dir, name)
				s, err := store.Open(t.Context(), store.SQLiteURL(path))
				if err != nil {
					t.Fatal(err)
				}
				backup, err := s.Backup(t.Context(), "2026-12-31")
				s.Close()
				if err != nil {
					t.Fatal(err)
				}
				paths[name] = backup
			}
			unrelated := filepath.Join(dir, "backups", "notes.txt")
			if err := os.WriteFile(unrelated, []byte("kept"), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, errs bytes.Buffer
			report := setup.NewReport(&out, &errs, "test")
			purgeData(&setup.Host{Home: home}, map[string]string{console.EnvDataDir: dir, console.EnvDatabaseURL: store.SQLiteURL(filepath.Join(dir, source))}, report)
			if status := report.Finish("nothing"); status != 0 {
				t.Fatalf("purge: status %d, %s", status, &errs)
			}
			if _, err := os.Stat(paths[source]); !os.IsNotExist(err) {
				t.Fatalf("source backup remains: %v", err)
			}
			for _, path := range []string{paths["beta.db"], unrelated} {
				if _, err := os.Stat(path); err != nil {
					t.Fatalf("purge removed unrelated backup or file: %v", err)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, "beta.db")); err != nil {
				t.Fatal(fmt.Errorf("other database: %w", err))
			}
		})
	}
}
