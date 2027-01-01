package store

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// BackupsKept is the number of nightly copies retained per SQLite source namespace.
const BackupsKept = 7

var backupDay = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
var legacyBackupName = regexp.MustCompile(`^(atc-tower|lab-console)-\d{4}-\d{2}-\d{2}\.db$`)

func sqliteBackupPrefix(path string) string {
	name := filepath.Base(path)
	switch name {
	case "atc-tower.db":
		return "atc-tower-"
	case "lab-console.db":
		return "lab-console-"
	default:
		return fmt.Sprintf("custom-%x-", sha256.Sum256([]byte(name)))
	}
}

// SQLiteBackupNameMatches reports whether name belongs to path's backup namespace.
// Default and pre-rename files retain their shared history; custom files are isolated.
// Both retention and teardown use this rule (data-model.md, "SQLite file").
func SQLiteBackupNameMatches(path, name string) bool {
	prefix := sqliteBackupPrefix(path)
	if prefix == "atc-tower-" || prefix == "lab-console-" {
		return legacyBackupName.MatchString(name)
	}
	day, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return false
	}
	day, ok = strings.CutSuffix(day, ".db")
	return ok && backupDay.MatchString(day)
}

// Backup publishes a consistent SQLite copy with VACUUM INTO and an atomic rename,
// then retains the newest BackupsKept copies in the source namespace. day is the
// console's local day, YYYY-MM-DD. On Postgres it does nothing and returns "".
func (s *Store) Backup(ctx context.Context, day string) (string, error) {
	if s.sqlitePath == "" {
		return "", nil
	}
	if !backupDay.MatchString(day) {
		return "", invalid("backup day %q is not YYYY-MM-DD", day)
	}
	dir := filepath.Join(filepath.Dir(s.sqlitePath), "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("store: backup: %w", err)
	}
	path := filepath.Join(dir, sqliteBackupPrefix(s.sqlitePath)+day+".db")
	// SQLite accepts an existing empty file. Reserve a private unique name, keeping
	// the known-good destination intact until the complete replacement is ready.
	temp, err := os.CreateTemp(dir, ".backup-*")
	if err != nil {
		return "", fmt.Errorf("store: backup: %w", err)
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if err := temp.Close(); err != nil {
		return "", fmt.Errorf("store: backup: %w", err)
	}
	if _, err := s.pool.ExecContext(ctx, "VACUUM INTO ?1", tempPath); err != nil {
		return "", fmt.Errorf("store: backup: %w", err)
	}
	if err := os.Chmod(tempPath, 0o600); err != nil {
		return "", fmt.Errorf("store: backup: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return "", fmt.Errorf("store: backup: %w", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("store: backup: %w", err)
	}
	var copies []string
	for _, e := range entries {
		if !e.IsDir() && SQLiteBackupNameMatches(s.sqlitePath, e.Name()) {
			copies = append(copies, e.Name())
		}
	}
	// All namespaces have the same date suffix; legacy prefixes may differ.
	slices.SortFunc(copies, func(a, b string) int { return strings.Compare(a[len(a)-13:], b[len(b)-13:]) })
	for len(copies) > BackupsKept {
		if err := os.Remove(filepath.Join(dir, copies[0])); err != nil {
			return "", fmt.Errorf("store: backup: remove an old copy: %w", err)
		}
		copies = copies[1:]
	}
	return path, nil
}
