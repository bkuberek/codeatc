package store_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMigration0047RestoresManagedProject(t *testing.T) {
	s := storetest.OpenAt(t, 47)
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
