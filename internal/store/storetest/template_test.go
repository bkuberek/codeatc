package storetest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bkuberek/codeatc/internal/store"
)

func createProject(t *testing.T, s *store.Store) {
	t.Helper()
	if _, err := s.CreateProject(t.Context(), store.NewProject{Slug: "alpha", Name: "Alpha",
		Repositories: []store.NewRepository{{Slug: "alpha", RepoURL: "https://github.com/example/repo"}}}, "owner@example.com"); err != nil {
		t.Fatal(err)
	}
}

func TestFixtureTemplateSurvivesFirstTestCleanup(t *testing.T) {
	t.Run("first", func(t *testing.T) { createProject(t, New(t)) })
	t.Run("next", func(t *testing.T) {
		s := New(t)
		var count int
		if err := s.RawQueryRow(t.Context(), "SELECT count(*) FROM projects").Scan(&count); err != nil || count != 0 {
			t.Fatalf("copied test rows: %d, %v", count, err)
		}
		createProject(t, s)
		var revision int64
		if err := s.RawQueryRow(t.Context(), "SELECT min(rev) FROM events").Scan(&revision); err != nil || revision != 1 {
			t.Fatalf("copied sequence state: %d, %v", revision, err)
		}
		if err := s.Migrate(t.Context()); err != nil {
			t.Fatalf("copied schema is not at the embedded version: %v", err)
		}
	})
}

func TestFixtureTemplatesSupportIndependentParallelCopies(t *testing.T) {
	for _, name := range []string{"alpha", "beta", "gamma", "delta"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := New(t)
			createProject(t, s)
			if err := s.SetSetting(t.Context(), "test_copy", name, "owner@example.com"); err != nil {
				t.Fatal(err)
			}
			var count int
			if err := s.RawQueryRow(t.Context(), "SELECT count(*) FROM projects").Scan(&count); err != nil || count != 1 {
				t.Fatalf("test database is not independent: %d, %v", count, err)
			}
		})
	}
}

func TestFixtureOptionsAndMigrationClockStayLocal(t *testing.T) {
	at := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	var queries []string
	s := New(t, store.WithClock(func() time.Time { return at }),
		store.WithIDGenerator(func() string { return "fixture-id" }),
		store.WithQueryHook(func(_ context.Context, query string, _ []any) { queries = append(queries, query) }))
	if !s.Now().Equal(at) || s.NewID() != "fixture-id" {
		t.Fatal("fixture options were not applied")
	}
	var first, last int64
	if err := s.RawQueryRow(t.Context(), "SELECT min(applied_at), max(applied_at) FROM schema_migrations").Scan(&first, &last); err != nil || first != at.UnixMilli() || last != first {
		t.Fatalf("migration clock: %d..%d, %v", first, last, err)
	}
	if len(queries) == 0 {
		t.Fatal("query hook was not applied")
	}
	other := New(t)
	if other.Now().Equal(at) || other.NewID() == "fixture-id" {
		t.Fatal("options leaked into another fixture")
	}
}

func TestUnmigratedFixturesRemainEmptyAfterTemplateInitialization(t *testing.T) {
	New(t)
	for _, name := range []string{"helper", "url"} {
		t.Run(name, func(t *testing.T) {
			var s *store.Store
			if name == "helper" {
				s = OpenUnmigrated(t)
			} else {
				var err error
				s, err = store.Open(t.Context(), DatabaseURL(t))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(s.Close)
			}
			var count int
			if err := s.RawQueryRow(t.Context(), "SELECT count(*) FROM schema_migrations").Scan(&count); err == nil {
				t.Fatal("unmigrated database already contains the schema")
			}
			if err := s.Migrate(t.Context()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSQLiteCopiesKeepDurabilityLocksAndPersistedData(t *testing.T) {
	s := NewSQLite(t)
	var journal string
	var synchronous, foreignKeys int
	if err := s.RawQueryRow(t.Context(), "PRAGMA journal_mode").Scan(&journal); err != nil || journal != "wal" {
		t.Fatalf("journal mode: %s, %v", journal, err)
	}
	if err := s.RawQueryRow(t.Context(), "PRAGMA synchronous").Scan(&synchronous); err != nil || synchronous != 2 {
		t.Fatalf("synchronous: %d, %v", synchronous, err)
	}
	if err := s.RawQueryRow(t.Context(), "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil || foreignKeys != 1 {
		t.Fatalf("foreign keys: %d, %v", foreignKeys, err)
	}
	var sequence int
	var schema, path string
	if err := s.RawQueryRow(t.Context(), "PRAGMA database_list").Scan(&sequence, &schema, &path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("database mode: %v, %v", info, err)
	}
	if other, err := store.Open(t.Context(), store.SQLiteURL(path)); !errors.Is(err, store.ErrDatabaseInUse) {
		if other != nil {
			other.Close()
		}
		t.Fatalf("copied database lock: %v", err)
	}
	createProject(t, s)
	s.Close()
	reopened, err := store.Open(t.Context(), store.SQLiteURL(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reopened.Close)
	if _, err := reopened.GetProjectBySlug(t.Context(), "alpha"); err != nil {
		t.Fatalf("copied database lost persisted data: %v", err)
	}
}

func TestPostgresTemplateIsDroppedAfterRun(t *testing.T) {
	RequirePostgres(t, "it verifies PostgreSQL template cleanup")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "template-name")
	cmd := exec.Command(binary, "-test.run=^TestTemplateLifecycleHelper$")
	cmd.Env = append(os.Environ(), "ATC_TEST_TEMPLATE_OUTPUT="+output, EnvDatabaseURL+"="+acquire(t).adminURL)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("template child: %v\n%s", err, out)
	}
	recorded, err := os.ReadFile(output)
	names := strings.Fields(string(recorded))
	if err != nil || len(names) != 2 {
		t.Fatalf("template names not recorded: %q, %v", recorded, err)
	}
	admin, err := pgx.Connect(t.Context(), acquire(t).adminURL)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(t.Context())
	for _, name := range names {
		if !strings.HasPrefix(name, "lab_test_template_") {
			t.Fatalf("template name %q", name)
		}
		var exists bool
		if err := admin.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_database WHERE datname = $1)", name).Scan(&exists); err != nil || exists {
			t.Fatalf("template %s survived Run: %v, %v", name, exists, err)
		}
	}
}

func TestTemplateLifecycleHelper(t *testing.T) {
	output := os.Getenv("ATC_TEST_TEMPLATE_OUTPUT")
	if output == "" {
		return
	}
	New(t)
	OpenAt(t, openAtVersions[0])
	var names []string
	for _, version := range []int{latest, openAtVersions[0]} {
		name, err := acquire(t).template(version)
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := os.WriteFile(output, []byte(strings.Join(names, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestFixtureWorksWithoutPackageRun(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, "-test.run=^TestFixtureWithoutRunHelper$")
	cmd.Env = append(os.Environ(), "ATC_TEST_STORE_WITHOUT_RUN=1")
	if Backend() == "postgres" {
		cmd.Env = append(cmd.Env, EnvDatabaseURL+"="+acquire(t).adminURL)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture without Run: %v\n%s", err, out)
	}
}

func TestFixtureWithoutRunHelper(t *testing.T) {
	if os.Getenv("ATC_TEST_STORE_WITHOUT_RUN") != "1" {
		return
	}
	s := New(t)
	createProject(t, s)
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkOpenAt(t, OpenAt(t, openAtVersions[0]), openAtVersions[0])
}

// openAtVersions are two migrations both backends have, the SQLite files starting after their 0020 baseline.
var openAtVersions = []int{41, 43}

// checkOpenAt fails unless s holds every migration before version and none from it on, and then migrates to the
// embedded version.
func checkOpenAt(t *testing.T, s *store.Store, version int) {
	t.Helper()
	first := 1
	if Backend() == "sqlite" {
		first = 20
	}
	var low, high, count int
	if err := s.RawQueryRow(t.Context(), "SELECT min(version), max(version), count(*) FROM schema_migrations").Scan(&low, &high, &count); err != nil {
		t.Fatal(err)
	}
	if low != first || high != version-1 || count != version-first {
		t.Fatalf("copy at %04d holds migrations %04d..%04d (%d), want %04d..%04d", version, low, high, count, first, version-1)
	}
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatalf("copy at %04d does not migrate: %v", version, err)
	}
	if err := s.RawQueryRow(t.Context(), "SELECT max(version) FROM schema_migrations").Scan(&high); err != nil || high <= version {
		t.Fatalf("copy at %04d migrated to %d, %v", version, high, err)
	}
}

func TestOpenAtHoldsTheMigrationsBeforeItsVersion(t *testing.T) {
	for _, version := range openAtVersions {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			checkOpenAt(t, OpenAt(t, version), version)
			// The template stays at its version after a copy migrated.
			checkOpenAt(t, OpenAt(t, version), version)
		})
	}
}

func TestOpenAtCopiesAreIndependent(t *testing.T) {
	version := openAtVersions[1]
	for _, name := range []string{"alpha", "beta", "gamma", "delta"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := OpenAt(t, version)
			if err := s.RawExec(t.Context(), "INSERT INTO machines (id, name, created_at, updated_at) VALUES ($1, $1, 1, 1)", name); err != nil {
				t.Fatal(err)
			}
			var count int
			var only string
			if err := s.RawQueryRow(t.Context(), "SELECT count(*), max(name) FROM machines").Scan(&count, &only); err != nil || count != 1 || only != name {
				t.Fatalf("copy at %04d is not independent: %d rows, %q, %v", version, count, only, err)
			}
		})
	}
}

func TestOpenAtCopyKeepsTheFixtureClock(t *testing.T) {
	at := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	s := OpenAt(t, openAtVersions[0], store.WithClock(func() time.Time { return at }))
	var first, last int64
	if err := s.RawQueryRow(t.Context(), "SELECT min(applied_at), max(applied_at) FROM schema_migrations").Scan(&first, &last); err != nil || first != at.UnixMilli() || last != first {
		t.Fatalf("migration clock: %d..%d, %v", first, last, err)
	}
}
