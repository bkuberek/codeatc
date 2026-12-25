package store_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// Migration 0011 moves a project's Beads database to the beads tracker and its Engram project, or else its slug,
// to the engram memory; renames a session's beads_issue to issue_ref; adds machines.worker_cap and
// projects.brief_template; and seeds no setting (data-model.md, "Migrations").
func TestMigrate0011MovesProjectsToTrackersAndMemories(t *testing.T) {
	storetest.RequirePostgres(t, "it checks Postgres migration 0011 on data")
	s := storetest.OpenUnmigrated(t)
	ctx := context.Background()
	migs, err := store.EmbeddedMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if len(migs) < 11 || migs[10].Name() != "settings_access" {
		t.Fatalf("migration 11 is not settings_access: %d migrations", len(migs))
	}
	if err := s.MigrateWith(ctx, migs[:10]); err != nil {
		t.Fatal(err)
	}
	url := s.DatabaseURL()
	rawExec(t, url, `INSERT INTO machines (id, name, created_at, updated_at) VALUES ('01JE0000000000000000000ALF', 'alpha', 1, 1)`)
	rawExec(t, url, `INSERT INTO projects (id, slug, name, beads_database, engram_project, created_at, updated_at) VALUES
		('01JE000000000000000000000A', 'both', 'Both', ' beads_db ', 'mem-project', 1, 1),
		('01JE000000000000000000000B', 'neither', 'Neither', NULL, NULL, 1, 1),
		('01JE000000000000000000000C', 'blank', 'Blank', '  ', '', 1, 1)`)
	rawExec(t, url, `INSERT INTO sessions (lane_id, machine_id, project_id, provider, kind, role, state, state_at, beads_issue, created_at, updated_at)
		VALUES ('01JE00000000000000000LANE1', '01JE0000000000000000000ALF', '01JE000000000000000000000A', 'claude', 'managed', 'worker', 'ended', 1, 'bd-42', 1, 1)`)
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate onto 0010: %v", err)
	}

	tests := []struct {
		slug                string
		tracker, trackerRef string
		memory, memoryRef   string
	}{
		{"both", "beads", "beads_db", "engram", "mem-project"},
		{"neither", "none", "", "engram", "neither"},
		{"blank", "none", "", "engram", "blank"},
	}
	for _, tt := range tests {
		p, err := s.GetProjectBySlug(ctx, tt.slug)
		if err != nil {
			t.Fatal(err)
		}
		if p.TrackerKind != tt.tracker || deref(p.TrackerRef) != tt.trackerRef || p.MemoryKind != tt.memory ||
			deref(p.MemoryRef) != tt.memoryRef || p.BriefTemplate != "" {
			t.Errorf("%s: tracker %s %q, memory %s %q, template %q", tt.slug, p.TrackerKind, deref(p.TrackerRef),
				p.MemoryKind, deref(p.MemoryRef), p.BriefTemplate)
		}
	}
	sess, err := s.GetSession(ctx, "01JE00000000000000000LANE1")
	if err != nil || deref(sess.IssueRef) != "bd-42" {
		t.Fatalf("session issue_ref = %v, %v", sess.IssueRef, err)
	}
	m, err := s.GetMachine(ctx, "01JE0000000000000000000ALF")
	if err != nil || m.WorkerCap != nil || m.AllowWorkers {
		t.Fatalf("machine = %+v, %v", m, err)
	}

	c, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	var settings int
	if err := c.QueryRow(ctx, "SELECT count(*) FROM console_settings").Scan(&settings); err != nil || settings != 0 {
		t.Fatalf("console_settings rows = %d, %v, want none seeded", settings, err)
	}
	var dropped int
	if err := c.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_schema = 'public'
		AND ((table_name = 'projects' AND column_name IN ('beads_database', 'engram_project'))
		  OR (table_name = 'sessions' AND column_name = 'beads_issue'))`).Scan(&dropped); err != nil || dropped != 0 {
		t.Fatalf("old columns left = %d, %v", dropped, err)
	}
	// The constraints hold: a kind needs its reference, and none has none.
	for _, sql := range []string{
		`UPDATE projects SET tracker_kind = 'beads', tracker_ref = NULL WHERE slug = 'neither'`,
		`UPDATE projects SET memory_kind = 'none' WHERE slug = 'neither'`,
		`UPDATE projects SET tracker_kind = 'unsupported', tracker_ref = 'x' WHERE slug = 'neither'`,
		`UPDATE machines SET worker_cap = 101`,
	} {
		if _, err := c.Exec(ctx, sql); err == nil {
			t.Errorf("%s was accepted", sql)
		}
	}
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
