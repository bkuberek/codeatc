package store_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// wantTables is every table data-model.md defines, plus the bookkeeping table.
var wantTables = []string{
	"annotations",
	"approvals",
	"attachments",
	"console_settings",
	"events",
	"file_deliveries",
	"folder_paths",
	"folders",
	"handle_counters",
	"idle_worker_watches",
	"join_grants",
	"launch_queue",
	"machine_subscriptions",
	"machines",
	"messages",
	"notification_attention",
	"notification_destinations",
	"notification_devices",
	"notification_jobs",
	"notification_log",
	"notification_rules",
	"notification_secrets",
	"owner_requests",
	"owner_sessions",
	"pending_commands",
	"project_roles",
	"project_work",
	"projects",
	"provider_windows",
	"repositories",
	"repository_checkouts",
	"schedule_runs",
	"schedules",
	"schema_migrations",
	"self_commands",
	"session_generations",
	"session_usage",
	"sessions",
	"subscription_keys",
	"subscription_secrets",
	"subscriptions",
	"terminals",
	"usage_daily",
	"usage_daily_project",
	"usage_legacy_day",
	"usage_minute",
	"usage_session",
	"usage_slot",
	"usage_slot_cutover",
	"usage_subscription_daily",
	"workstreams",
}

func tableNames(t *testing.T, s *store.Store) []string {
	t.Helper()
	var names []string
	err := s.InTx(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		var err error
		names, err = tx.PublicTables(ctx)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// rawExec runs a statement on the database at url, on a connection of its own.
func rawExec(t *testing.T, url, sql string, args ...any) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, url, store.WithMaxConns(1), store.WithoutFileLock())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.RawExec(ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateFreshDatabase(t *testing.T) {
	s := storetest.OpenUnmigrated(t)
	ctx := context.Background()
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	got := tableNames(t, s)
	if len(got) != len(wantTables) {
		t.Fatalf("tables = %v, want %v", got, wantTables)
	}
	for i, name := range wantTables {
		if got[i] != name {
			t.Fatalf("tables = %v, want %v", got, wantTables)
		}
	}
	versions, err := s.AppliedMigrationVersions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := embeddedVersions(t, s); !slices.Equal(versions, want) {
		t.Fatalf("applied versions = %v, want every embedded one %v", versions, want)
	}
}

// embeddedVersions lists the versions of the store's backend compiled into the binary.
func embeddedVersions(t *testing.T, s *store.Store) []int {
	t.Helper()
	versions, err := s.EmbeddedVersions()
	if err != nil {
		t.Fatal(err)
	}
	return versions
}

// TestMigrateMovesProjectsToRepositories applies 0001 alone, seeds the rows a v0.1.0 console wrote, then the rest:
// each project gets one repository with its URL, branch and slug, which is its home, and its checkout paths.
func TestMigrateMovesProjectsToRepositories(t *testing.T) {
	storetest.RequirePostgres(t, "it checks what Postgres migration 0002 makes of v0.1.0 rows")
	s := storetest.OpenUnmigrated(t)
	ctx := context.Background()
	migs, err := store.EmbeddedMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MigrateWith(ctx, migs[:1]); err != nil {
		t.Fatal(err)
	}
	url := s.DatabaseURL()
	rawExec(t, url, `INSERT INTO machines (id, name, created_at, updated_at) VALUES ('01JE00000000000000000000MS', 'alpha', 1, 1), ('01JE0000000000000000000MNT', 'beta', 1, 1)`)
	rawExec(t, url, `INSERT INTO projects (id, slug, name, repo_url, default_branch, created_at, updated_at) VALUES
		('01JE000000000000000000000A', 'widget', 'Widget', 'git@github.com:example/widget-workspace.git', 'develop', 10, 20),
		('01JE000000000000000000000B', 'atc-tower', 'CodeATC', 'https://github.com/bkuberek/codeatc', 'main', 30, 40)`)
	rawExec(t, url, `INSERT INTO project_checkouts (project_id, machine_id, path) VALUES
		('01JE000000000000000000000A', '01JE00000000000000000000MS', '/srv/widget-workspace'),
		('01JE000000000000000000000A', '01JE0000000000000000000MNT', '/home/user/vw')`)
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate onto 0001: %v", err)
	}

	p, err := s.GetProjectBySlug(ctx, "widget")
	if err != nil || p.HomeRepositoryID == nil {
		t.Fatalf("project = %+v, %v", p, err)
	}
	repos, err := s.ListRepositories(ctx, p.ID)
	if err != nil || len(repos) != 1 {
		t.Fatalf("repositories = %+v, %v", repos, err)
	}
	r := repos[0]
	if r.ID != *p.HomeRepositoryID || r.Slug != "widget" || r.RepoURL != "git@github.com:example/widget-workspace.git" ||
		r.DefaultBranch != "develop" || r.CreatedAt != 10 {
		t.Fatalf("repository = %+v", r)
	}
	checkouts, err := s.ListRepositoryCheckouts(ctx, r.ID)
	if err != nil || len(checkouts) != 2 {
		t.Fatalf("checkouts = %+v, %v", checkouts, err)
	}
	if path, ok, err := s.RepositoryCheckoutPath(ctx, r, "01JE00000000000000000000MS", "/home/user"); err != nil || !ok || path != "/srv/widget-workspace" {
		t.Fatalf("path on alpha = %q, %v, %v", path, ok, err)
	}
	other, _ := s.GetProjectBySlug(ctx, "atc-tower")
	if home, err := s.HomeRepository(ctx, other); err != nil || home.Slug != "atc-tower" || home.DefaultBranch != "main" {
		t.Fatalf("home of atc-tower = %+v, %v", home, err)
	}
	got := tableNames(t, s)
	if slices.Contains(got, "project_checkouts") {
		t.Fatalf("project_checkouts survived: %v", got)
	}
}

// TestMigrateAddsSessionContextOnTopOfRepositories applies 0001 and 0002, then the rest: 0003 adds the context
// columns to session_usage and nothing else changes.
func TestMigrateAddsSessionContextOnTopOfRepositories(t *testing.T) {
	storetest.RequirePostgres(t, "it checks Postgres migration 0003")
	s := storetest.OpenUnmigrated(t)
	ctx := context.Background()
	migs, err := store.EmbeddedMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if len(migs) < 3 {
		t.Fatalf("embedded migrations = %d, want at least 3", len(migs))
	}
	if err := s.MigrateWith(ctx, migs[:2]); err != nil {
		t.Fatal(err)
	}
	columns := func() []string {
		c, err := pgx.Connect(ctx, s.DatabaseURL())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close(ctx)
		rows, err := c.Query(ctx, `SELECT column_name FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = 'session_usage' AND column_name LIKE 'context\_%' ORDER BY column_name`)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := columns(); !slices.Equal(got, []string{"context_tokens"}) {
		t.Fatalf("session_usage context columns after 0002 = %v", got)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate onto 0002: %v", err)
	}
	want := []string{"context_pct", "context_tokens", "context_used_tokens", "context_window_tokens"}
	if got := columns(); !slices.Equal(got, want) {
		t.Fatalf("session_usage context columns after 0003 = %v, want %v", got, want)
	}
	versions, err := s.AppliedMigrationVersions(ctx)
	if want := embeddedVersions(t, s); err != nil || !slices.Equal(versions, want) {
		t.Fatalf("applied versions = %v, %v, want every embedded one %v", versions, err, want)
	}
}

// TestProjectColorIsLowercaseHex checks the CHECK of 0010: a colour is '#rrggbb' in lowercase, or NULL.
func TestProjectColorIsLowercaseHex(t *testing.T) {
	storetest.RequirePostgres(t, "it checks a Postgres regex CHECK; SQLite's store validates the color in Go")
	s := storetest.New(t)
	ctx := context.Background()
	rawExec(t, s.DatabaseURL(), "INSERT INTO projects (id, slug, name, created_at, updated_at) VALUES ('p1', 'p', 'P', 1, 1)")
	c, err := pgx.Connect(ctx, s.DatabaseURL())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	for color, ok := range map[string]bool{"#a1b2c3": true, "#A1B2C3": false, "a1b2c3": false, "#a1b2c": false, "": false} {
		_, err := c.Exec(ctx, "UPDATE projects SET color = $1 WHERE id = 'p1'", color)
		if (err == nil) != ok {
			t.Errorf("color %q: err = %v, want accepted %v", color, err, ok)
		}
	}
	if _, err := c.Exec(ctx, "UPDATE projects SET color = NULL WHERE id = 'p1'"); err != nil {
		t.Errorf("no colour: %v", err)
	}
}

func TestMigrateIsIdempotent(t *testing.T) {
	url := storetest.DatabaseURL(t)
	ctx := context.Background()
	s, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	v := embeddedVersions(t, s)[0]
	first, err := s.MigrationAppliedAt(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	// A second binary start, on a fresh pool, applies nothing.
	s2, err := store.Open(ctx, url, store.WithoutFileLock()) // the first store stays open in this process
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if err := s2.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	second, err := s2.MigrationAppliedAt(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("applied_at changed from %d to %d: the migration ran again", first, second)
	}
}

func TestMigrateConcurrentStartsApplyOnce(t *testing.T) {
	storetest.RequirePostgres(t, "concurrent consoles on one database; a SQLite file has one console, held by its lock file")
	url := storetest.DatabaseURL(t)
	ctx := context.Background()
	const starts = 4
	var wg sync.WaitGroup
	errs := make([]error, starts)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := store.Open(ctx, url, store.WithMaxConns(2))
			if err != nil {
				errs[i] = err
				return
			}
			defer s.Close()
			errs[i] = s.Migrate(ctx)
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
	}
}

func TestMigrateRefusesNewerSchema(t *testing.T) {
	s := storetest.New(t)
	url := s.DatabaseURL()
	rawExec(t, url, "INSERT INTO schema_migrations (version, name, checksum, applied_at) VALUES (9999, 'from_the_future', 'x', 1)")
	err := s.Migrate(context.Background())
	if !errors.Is(err, store.ErrSchemaTooNew) {
		t.Fatalf("Migrate = %v, want ErrSchemaTooNew", err)
	}
}

func TestMigrateRefusesChangedChecksum(t *testing.T) {
	s := storetest.New(t)
	rawExec(t, s.DatabaseURL(), "UPDATE schema_migrations SET checksum = 'edited' WHERE version = (SELECT min(version) FROM schema_migrations)")
	err := s.Migrate(context.Background())
	if !errors.Is(err, store.ErrChecksumMismatch) {
		t.Fatalf("Migrate = %v, want ErrChecksumMismatch", err)
	}
}

func TestMigrateRollsBackAFailingFile(t *testing.T) {
	s := storetest.OpenUnmigrated(t)
	ctx := context.Background()
	migs, err := store.LoadMigrations(fstest.MapFS{
		"m/0001_a.sql": {Data: []byte("CREATE TABLE a (id INT);")},
		"m/0002_b.sql": {Data: []byte("CREATE TABLE b (id INT); INSERT INTO no_such_table VALUES (1);")},
	}, "m")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MigrateWith(ctx, migs); err == nil {
		t.Fatal("MigrateWith succeeded, want the failing second file to fail it")
	}
	got := tableNames(t, s)
	want := []string{"a", "schema_migrations"}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("tables = %v, want %v: file 1 stays applied, file 2 rolls back entirely", got, want)
	}
	versions, err := s.AppliedMigrationVersions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 1 || versions[0] != 1 {
		t.Fatalf("applied versions = %v, want [1]", versions)
	}
}

func TestMigrateAppliesOnlyMissingFiles(t *testing.T) {
	s := storetest.OpenUnmigrated(t)
	ctx := context.Background()
	fsys := fstest.MapFS{"m/0001_a.sql": {Data: []byte("CREATE TABLE a (id INT);")}}
	migs, err := store.LoadMigrations(fsys, "m")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MigrateWith(ctx, migs); err != nil {
		t.Fatal(err)
	}
	fsys["m/0002_b.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE b (id INT);")}
	migs, err = store.LoadMigrations(fsys, "m")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MigrateWith(ctx, migs); err != nil {
		t.Fatalf("second run with a new file: %v", err)
	}
	versions, _ := s.AppliedMigrationVersions(ctx)
	if len(versions) != 2 {
		t.Fatalf("applied versions = %v, want [1 2]", versions)
	}
}

func TestLoadMigrationsValidatesNumbering(t *testing.T) {
	tests := []struct {
		name  string
		files fstest.MapFS
	}{
		{"gap", fstest.MapFS{"m/0001_a.sql": {Data: []byte("x")}, "m/0003_c.sql": {Data: []byte("x")}}},
		{"starts at two", fstest.MapFS{"m/0002_b.sql": {Data: []byte("x")}}},
		{"one number twice", fstest.MapFS{"m/0001_a.sql": {Data: []byte("x")}, "m/0002_b.sql": {Data: []byte("x")}, "m/0002_c.sql": {Data: []byte("x")}}},
		{"bad name", fstest.MapFS{"m/init.sql": {Data: []byte("x")}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := store.LoadMigrations(tt.files, "m"); err == nil {
				t.Fatal("LoadMigrations succeeded, want an error")
			}
		})
	}
}

// CodeATC's migrations 0009 and 0010 (v0.2.27) are applied on the databases that move to CodeATC, and the runner
// refuses one whose checksum differs from the file: the two files stay byte for byte CodeATC's, under the same
// numbers and names (data-model.md, "Migrations").
func TestLabConsoleMigrationsKeepTheirChecksums(t *testing.T) {
	migs, err := store.EmbeddedMigrations()
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		version  int
		name     string
		checksum string
	}{
		{9, "pending_commands", "adc9035ff7e9ba2a2fc99f38ac8536e492aef778a54280f15274640bc91f334e"},
		{10, "project_color", "e35257408949d436a58e5cef5d35fe343acf95301478da5251d2f183f72690c5"},
	}
	for _, w := range want {
		if len(migs) < w.version {
			t.Fatalf("%d migrations, want at least %d", len(migs), w.version)
		}
		m := migs[w.version-1]
		if m.Version() != w.version || m.Name() != w.name || m.Checksum() != w.checksum {
			t.Errorf("migration %04d_%s.sql checksum %s, want %04d_%s.sql with %s", m.Version(), m.Name(), m.Checksum(),
				w.version, w.name, w.checksum)
		}
	}
}

func TestEmbeddedMigrationsLoad(t *testing.T) {
	migs, err := store.EmbeddedMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if len(migs) == 0 || migs[0].Name() != "init" {
		t.Fatalf("embedded migrations = %v, want 0001_init first", migs)
	}
}

func TestEventsTableIsAppendOnly(t *testing.T) {
	s := storetest.New(t)
	ctx := context.Background()
	ev, err := s.AppendEvent(ctx, store.NewEvent{Type: "console.test", Actor: store.SystemActor,
		Subject: store.Subject{Kind: store.SubjectConsole, ID: store.ConsoleSubjectID}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RawExec(ctx, "UPDATE events SET type = 'edited' WHERE rev = $1", ev.Rev); err == nil {
		t.Fatal("UPDATE events succeeded, want the append-only trigger to refuse it")
	}
	if err := s.RawExec(ctx, "DELETE FROM events WHERE rev = $1", ev.Rev); err != nil {
		t.Fatalf("DELETE events: %v (retention needs delete)", err)
	}
}
