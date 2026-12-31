package store_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// openMigratedTo is a fresh store holding the embedded migrations up to and including version n, after checking
// that version n has the name the test expects.
func openMigratedTo(t *testing.T, n int, name string, opts ...store.Option) *store.Store {
	t.Helper()
	migs, err := store.EmbeddedMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if len(migs) < n || migs[n-1].Name() != name {
		t.Fatalf("migration %d is not %s: %d migrations", n, name, len(migs))
	}
	return storetest.OpenAt(t, n+1, opts...)
}

// migrateTo applies the embedded migrations up to and including version n, after checking that version n has the
// name the test expects.
func migrateTo(t *testing.T, s *store.Store, n int, name string) {
	t.Helper()
	migs, err := store.EmbeddedMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if len(migs) < n || migs[n-1].Name() != name {
		t.Fatalf("migration %d is not %s: %d migrations", n, name, len(migs))
	}
	if err := s.MigrateWith(context.Background(), migs[:n]); err != nil {
		t.Fatal(err)
	}
}

func connect(t *testing.T, url string) *pgx.Conn {
	t.Helper()
	c, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

// Migration 0012 gives every session a handle in the default form, numbered by prefix and role in the order the
// sessions were created, cuts a long prefix, falls back to the lane's last six characters where two cut prefixes
// meet, and seeds each counter with its highest number (data-model.md, "Migrations").
func TestMigrate0012GivesEverySessionAHandle(t *testing.T) {
	storetest.RequirePostgres(t, "it checks Postgres migration 0012 on data")
	s := openMigratedTo(t, 11, "settings_access")
	ctx := context.Background()
	url := s.DatabaseURL()
	long := strings.Repeat("platform-", 6) + "xx" // 56 characters; with "one" and "two", cut alike for a worker's handle
	rawExec(t, url, `INSERT INTO machines (id, name, created_at, updated_at) VALUES
		('01JE0000000000000000000ALF', 'beta', 1, 1), ('01JE0000000000000000000BET', 'alpha', 1, 1)`)
	rawExec(t, url, `INSERT INTO projects (id, slug, name, created_at, updated_at) VALUES
		('01JE000000000000000000000A', 'codeatc', 'CodeATC', 1, 1),
		('01JE000000000000000000000B', 'lab', 'Lab', 1, 1),
		('01JE000000000000000000000C', $1 || 'one', 'Long one', 1, 1),
		('01JE000000000000000000000D', $1 || 'two', 'Long two', 1, 1)`, long)
	insert := func(lane, machine, project, role string, created int64) {
		t.Helper()
		var p any
		if project != "" {
			p = project
		}
		rawExec(t, url, `INSERT INTO sessions (lane_id, machine_id, project_id, provider, kind, role, state, state_at, created_at, updated_at)
			VALUES ($1, $2, $3, 'claude', 'managed', $4, 'ended', 1, $5, $5)`, lane, machine, p, role, created)
	}
	insert("01JE00000000000000000LANE3", "01JE0000000000000000000ALF", "01JE000000000000000000000A", "worker", 30)
	insert("01JE00000000000000000LANE1", "01JE0000000000000000000ALF", "01JE000000000000000000000A", "worker", 10)
	insert("01JE00000000000000000LANE2", "01JE0000000000000000000BET", "01JE000000000000000000000A", "worker", 10)
	insert("01JE00000000000000000LANE4", "01JE0000000000000000000ALF", "01JE000000000000000000000A", "coordinator", 5)
	insert("01JE00000000000000000LANE5", "01JE0000000000000000000BET", "01JE000000000000000000000B", "driven", 1)
	insert("01JE00000000000000000LANE6", "01JE0000000000000000000ALF", "", "driven", 2)
	insert("01JE00000000000000000LANE7", "01JE0000000000000000000ALF", "", "driven", 3)
	insert("01JE00000000000000000LANE8", "01JE0000000000000000000BET", "01JE000000000000000000000C", "worker", 1)
	insert("01JE00000000000000000LANE9", "01JE0000000000000000000BET", "01JE000000000000000000000D", "worker", 2)
	migrateTo(t, s, 12, "session_handles")
	// The store reads every column of a session, those of the later migrations too, which leave the handles alone.
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	cut := strings.TrimRight((long + "one")[:64-len("-worker-1")], "-")
	want := map[string]string{
		"01JE00000000000000000LANE1": "codeatc-worker-1",
		"01JE00000000000000000LANE2": "codeatc-worker-2",
		"01JE00000000000000000LANE3": "codeatc-worker-3",
		"01JE00000000000000000LANE4": "codeatc-coordinator-1",
		"01JE00000000000000000LANE5": "lab-driven-1",
		"01JE00000000000000000LANE6": "beta-driven-1",
		"01JE00000000000000000LANE7": "beta-driven-2",
		"01JE00000000000000000LANE8": cut + "-worker-1",
		"01JE00000000000000000LANE9": strings.TrimRight((long + "two")[:64-len("-worker-")-6], "-") + "-worker-0lane9",
	}
	for lane, handle := range want {
		got, err := s.GetSession(ctx, lane)
		if err != nil {
			t.Fatal(err)
		}
		if got.Handle != handle {
			t.Errorf("%s: handle %q, want %q", lane, got.Handle, handle)
		}
		if got.HandleSetAt != got.CreatedAt {
			t.Errorf("%s: handle_set_at %d, want its created_at %d", lane, got.HandleSetAt, got.CreatedAt)
		}
		if err := protocol.ValidHandle(got.Handle); err != nil {
			t.Errorf("%s: %q is no handle: %v", lane, got.Handle, err)
		}
	}
	c := connect(t, url)
	counters := map[string]int64{}
	rows, err := c.Query(ctx, "SELECT prefix, last_n FROM handle_counters")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var prefix string
		var n int64
		if err := rows.Scan(&prefix, &n); err != nil {
			t.Fatal(err)
		}
		counters[prefix] = n
	}
	rows.Close()
	wantCounters := map[string]int64{
		"codeatc-worker": 3, "codeatc-coordinator": 1, "lab-driven": 1, "beta-driven": 2,
		long + "one-worker": 1, long + "two-worker": 1,
	}
	if len(counters) != len(wantCounters) {
		t.Errorf("counters = %v, want %v", counters, wantCounters)
	}
	for prefix, n := range wantCounters {
		if counters[prefix] != n {
			t.Errorf("counter %s = %d, want %d", prefix, counters[prefix], n)
		}
	}
	// The handle is required and unique.
	for _, sql := range []string{
		`UPDATE sessions SET handle = NULL WHERE lane_id = '01JE00000000000000000LANE1'`,
		`UPDATE sessions SET handle = 'codeatc-worker-2' WHERE lane_id = '01JE00000000000000000LANE1'`,
	} {
		if _, err := c.Exec(ctx, sql); err == nil {
			t.Errorf("%s was accepted", sql)
		}
	}
	// A new session of a prefix the backfill counted continues its count.
	sess, _, err := s.CreateLaunch(ctx, store.LaunchRequest{
		LaunchID: protocol.NewULID(), MachineID: "01JE0000000000000000000ALF", ProjectID: "01JE000000000000000000000A",
		Provider: "claude", Role: "worker", RequestedBy: store.SystemActor,
	})
	if err != nil || sess.Handle != "codeatc-worker-4" {
		t.Errorf("a launch after the backfill: %q, %v", sess.Handle, err)
	}
}
