package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// BackupsKept is how many nightly copies of a SQLite database stay in its backups directory (data-model.md,
// SQLite file).
const BackupsKept = 7

// backupName is a nightly copy's name; lab-console- is the prefix from before the rename to CodeATC, which a
// database still in lab-console.db keeps (deployment.md, "Old directories").
var backupName = regexp.MustCompile(`^(atc-tower|lab-console)-(\d{4}-\d{2}-\d{2})\.db$`)

// Backup writes a consistent copy of a SQLite database with VACUUM INTO to backups/atc-tower-<day>.db beside the
// file, or lab-console-<day>.db beside a file named lab-console.db (the file mode 0600, the directory 0700),
// replacing a copy of the same day, and then deletes all but the newest BackupsKept copies of either name. day is the day of the console's time zone, YYYY-MM-DD. On Postgres it does nothing and
// returns "": backups there are the owner's. It returns the copy's path.
func (s *Store) Backup(ctx context.Context, day string) (string, error) {
	if s.sqlitePath == "" {
		return "", nil
	}
	dir := filepath.Join(filepath.Dir(s.sqlitePath), "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("store: backup: %w", err)
	}
	prefix := "atc-tower-"
	if filepath.Base(s.sqlitePath) == "lab-console.db" {
		prefix = "lab-console-"
	}
	name := prefix + day + ".db"
	if !backupName.MatchString(name) {
		return "", invalid("backup day %q is not YYYY-MM-DD", day)
	}
	path := filepath.Join(dir, name)
	// VACUUM INTO refuses a file that exists; an earlier run of the same day made it.
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("store: backup: %w", err)
	}
	if _, err := s.pool.ExecContext(ctx, "VACUUM INTO ?1", path); err != nil {
		return "", fmt.Errorf("store: backup: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return "", fmt.Errorf("store: backup: %w", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("store: backup: %w", err)
	}
	var copies []string
	for _, e := range entries {
		if backupName.MatchString(e.Name()) {
			copies = append(copies, e.Name())
		}
	}
	// By day, oldest first, whatever the prefix.
	slices.SortFunc(copies, func(a, b string) int {
		return strings.Compare(backupName.FindStringSubmatch(a)[2], backupName.FindStringSubmatch(b)[2])
	})
	for len(copies) > BackupsKept {
		if err := os.Remove(filepath.Join(dir, copies[0])); err != nil {
			return "", fmt.Errorf("store: backup: remove an old copy: %w", err)
		}
		copies = copies[1:]
	}
	return path, nil
}
