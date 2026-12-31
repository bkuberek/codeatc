package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

//go:embed migrations/postgres/*.sql migrations/sqlite/*.sql
var migrationFiles embed.FS

// The directories of the migrations in migrationFiles, one per backend, and the version each starts at: SQLite
// starts at its baseline, the schema Postgres has after 0020 (data-model.md, Migrations).
const (
	postgresMigrations = "migrations/postgres"
	sqliteMigrations   = "migrations/sqlite"
	sqliteBaseline     = 20
)

// migrationsLock is the advisory lock key text from deployment.md and
// data-model.md.
const migrationsLock = "atc_tower.migrations"

const createMigrationsTable = `
CREATE TABLE IF NOT EXISTS schema_migrations (
  version    INT    PRIMARY KEY,
  name       TEXT   NOT NULL,
  checksum   TEXT   NOT NULL,
  applied_at BIGINT NOT NULL
)`

var migrationName = regexp.MustCompile(`^(\d{4})_([a-z0-9_]+)\.sql$`)

// migration is one embedded SQL file.
type migration struct {
	version  int
	name     string
	sql      string
	checksum string
}

// loadMigrations reads NNNN_name.sql files from dir in fsys. The versions must
// run from first without gaps.
func loadMigrations(fsys fs.FS, dir string, first int) ([]migration, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("store: read migrations: %w", err)
	}
	var out []migration
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := migrationName.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("store: migration file %q does not match NNNN_name.sql", e.Name())
		}
		body, err := fs.ReadFile(fsys, dir+"/"+e.Name())
		if err != nil {
			return nil, fmt.Errorf("store: read migration %s: %w", e.Name(), err)
		}
		version, _ := strconv.Atoi(m[1])
		sum := sha256.Sum256(body)
		out = append(out, migration{
			version: version, name: m[2], sql: string(body), checksum: hex.EncodeToString(sum[:]),
		})
	}
	slices.SortFunc(out, func(a, b migration) int { return a.version - b.version })
	for i, m := range out {
		if m.version != first+i {
			return nil, fmt.Errorf("store: migration versions must run from %d without gaps; found %04d at position %d", first, m.version, i+1)
		}
	}
	return out, nil
}

// Migrate applies the embedded migrations that the database lacks. Each file
// runs in its own transaction, in version order, under an advisory lock. It
// fails with ErrChecksumMismatch when an applied migration's checksum differs
// from the embedded file, and with ErrSchemaTooNew when the database holds a
// version this binary does not know.
func (s *Store) Migrate(ctx context.Context) error {
	migs, err := s.embeddedMigrations()
	if err != nil {
		return err
	}
	return s.migrate(ctx, migs)
}

// MigrateBefore applies the embedded migrations of the store's backend that come before version, which must be one
// of them. It is for tests only, which start from an older schema to check a migration on data (storetest.OpenAt);
// no product code calls it.
func (s *Store) MigrateBefore(ctx context.Context, version int) error {
	migs, err := s.embeddedMigrations()
	if err != nil {
		return err
	}
	for i, m := range migs {
		if m.version == version {
			return s.migrate(ctx, migs[:i])
		}
	}
	return fmt.Errorf("store: no %s migration %04d", s.dialect.name, version)
}

// SchemaVersion is the newest migration the database holds, which the console logs at start.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	err := s.db.QueryRow(ctx, "SELECT coalesce(max(version), 0) FROM schema_migrations").Scan(&v)
	return v, err
}

// embeddedMigrations are the migrations of the store's backend compiled into the binary.
func (s *Store) embeddedMigrations() ([]migration, error) {
	if s.dialect.name == "sqlite" {
		return loadMigrations(migrationFiles, sqliteMigrations, sqliteBaseline)
	}
	return loadMigrations(migrationFiles, postgresMigrations, 1)
}

func (s *Store) migrate(ctx context.Context, migs []migration) error {
	admitted := false
	err := s.serialized(ctx, func() error {
		admitted = true
		return s.migrateAdmitted(ctx, migs)
	})
	if err != nil && !admitted {
		return fmt.Errorf("store: migrate: acquire connection: %w", err)
	}
	return err
}

func (s *Store) migrateAdmitted(ctx context.Context, migs []migration) error {
	raw, err := s.pool.Conn(ctx)
	if err != nil {
		return fmt.Errorf("store: migrate: acquire connection: %w", err)
	}
	defer func() { _ = raw.Close() }()
	conn := conn{r: raw, d: s.dialect, hook: s.begin.hook}
	// On SQLite the console's lock file keeps every other process out, and nothing times a statement out.
	if s.dialect.advisoryLocks {
		// A migration may take longer than the pool's statement timeout; the connection gets it back when done.
		if _, err := conn.Exec(ctx, "SET statement_timeout = 0"); err != nil {
			return fmt.Errorf("store: migrate: lift statement timeout: %w", err)
		}
		defer func() { _, _ = conn.Exec(context.WithoutCancel(ctx), "RESET statement_timeout") }()

		if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock(hashtextextended($1, 0))", migrationsLock); err != nil {
			return fmt.Errorf("store: migrate: take lock: %w", err)
		}
		defer func() {
			// The lock belongs to the session; unlock on a context that survives a
			// canceled ctx so the pooled connection does not keep it.
			_, _ = conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock(hashtextextended($1, 0))", migrationsLock)
		}()
	}

	if _, err := conn.Exec(ctx, createMigrationsTable); err != nil {
		return fmt.Errorf("store: migrate: create schema_migrations: %w", err)
	}
	applied, err := appliedMigrations(ctx, conn)
	if err != nil {
		return err
	}
	known := make(map[int]migration, len(migs))
	for _, m := range migs {
		known[m.version] = m
	}
	for v, a := range applied {
		m, ok := known[v]
		if !ok {
			return fmt.Errorf("store: migrate: database has migration %04d_%s: %w", v, a.name, ErrSchemaTooNew)
		}
		if m.checksum != a.checksum {
			return fmt.Errorf("store: migrate: %04d_%s: %w", v, a.name, ErrChecksumMismatch)
		}
	}
	for _, m := range migs {
		if _, done := applied[m.version]; done {
			continue
		}
		if err := s.applyMigration(ctx, raw, m); err != nil {
			return err
		}
	}
	return nil
}

type appliedMigration struct{ name, checksum string }

func appliedMigrations(ctx context.Context, db dbtx) (map[int]appliedMigration, error) {
	rows, err := db.Query(ctx, "SELECT version, name, checksum FROM schema_migrations")
	if err != nil {
		return nil, fmt.Errorf("store: migrate: read schema_migrations: %w", err)
	}
	defer rows.Close()
	out := map[int]appliedMigration{}
	for rows.Next() {
		var v int
		var a appliedMigration
		if err := rows.Scan(&v, &a.name, &a.checksum); err != nil {
			return nil, fmt.Errorf("store: migrate: scan schema_migrations: %w", err)
		}
		out[v] = a
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: migrate: read schema_migrations: %w", err)
	}
	return out, nil
}

// applyMigration runs one file and records it in a single transaction. Exec
// without arguments uses the simple protocol, so a file may hold many
// statements, including function bodies.
func (s *Store) applyMigration(ctx context.Context, raw *sql.Conn, m migration) (result error) {
	// SQLite cannot change a CHECK in place. Rebuild migrations disable foreign keys outside
	// their transaction so dropping the parent cannot clear incoming references.
	rebuild := s.dialect.name == "sqlite" && strings.HasPrefix(m.sql, "-- sqlite-rebuild:")
	if rebuild {
		if _, err := raw.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
			return err
		}
		defer func() {
			if _, err := raw.ExecContext(context.WithoutCancel(ctx), "PRAGMA foreign_keys = ON"); err != nil {
				result = errors.Join(result, fmt.Errorf("store: restore SQLite foreign keys: %w", err))
			}
		}()
	}
	err := func() error {
		tx, err := raw.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		// The file goes to the driver as written: the dialect rewrites the store's statements, not a migration.
		if _, err := tx.ExecContext(ctx, m.sql); err != nil {
			return err
		}
		c := conn{r: tx, d: s.dialect, hook: s.begin.hook}
		if m.version == 43 {
			q := *s.Queries
			q.db, q.inScope = c, true
			if err := q.backfillUsageSlots(ctx); err != nil {
				return fmt.Errorf("backfill UTC usage slots: %w", err)
			}
		}
		if _, err := c.Exec(ctx,
			"INSERT INTO schema_migrations (version, name, checksum, applied_at) VALUES ($1, $2, $3, $4)",
			m.version, m.name, m.checksum, s.nowMs()); err != nil {
			return err
		}
		if rebuild {
			rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
			if err != nil {
				return err
			}
			invalid := rows.Next()
			checkErr := rows.Err()
			if err := rows.Close(); err != nil {
				return err
			}
			if checkErr != nil {
				return checkErr
			}
			if invalid {
				return fmt.Errorf("foreign key violation after SQLite table rebuild")
			}
		}
		return tx.Commit()
	}()
	if err != nil {
		return fmt.Errorf("store: migrate: apply %04d_%s: %w", m.version, m.name, err)
	}
	return nil
}
