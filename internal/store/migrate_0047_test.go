package store_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMigration0047RestoresManagedProject(t *testing.T) {
	s := storetest.OpenUnmigrated(t)
	migrations, err := store.EmbeddedMigrations()
	if strings.HasPrefix(s.DatabaseURL(), "sqlite:") {
		migrations, err = store.EmbeddedSQLiteMigrations()
	}
	if err != nil {
		t.Fatal(err)
	}
	split := -1
	for i, migration := range migrations {
		if migration.Version() == 47 {
			split = i
			break
		}
	}
	if split < 0 {
		t.Fatal("expected migration 47")
	}
	if err := s.MigrateWith(t.Context(), migrations[:split]); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`INSERT INTO projects (id, slug, name, created_at, updated_at) VALUES ('alpha', 'alpha', 'Alpha', 1, 1), ('beta', 'beta', 'Beta', 1, 1)`,
		`INSERT INTO machines (id, name, created_at, updated_at) VALUES ('machine', 'alpha', 1, 1)`,
		`INSERT INTO sessions (lane_id, machine_id, project_id, provider, kind, role, state, state_at, created_at, updated_at, handle, handle_set_at, launch_spec) VALUES ('lane', 'machine', 'beta', 'claude', 'managed', 'worker', 'idle', 1, 1, 1, 'example-worker-1', 1, '{"project":{"id":"alpha"}}')`,
	} {
		if err := s.RawExec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := s.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
		lane, err := s.GetSession(t.Context(), "lane")
		if err != nil {
			t.Fatal(err)
		}
		if lane.ProjectID == nil || *lane.ProjectID != "alpha" {
			t.Fatalf("project = %v", lane.ProjectID)
		}
	}
}
