package store_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMigration0030PreservesSessionsAndParentDeletion(t *testing.T) {
	s := storetest.OpenUnmigrated(t)
	migrations, err := store.EmbeddedMigrations()
	if s.Backend() == "sqlite" {
		migrations, err = store.EmbeddedSQLiteMigrations()
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MigrateWith(t.Context(), migrations[:len(migrations)-1]); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO machines (id, name, created_at, updated_at) VALUES ('machine', 'alpha', 1, 1)`,
		`INSERT INTO sessions (lane_id, machine_id, provider, kind, role, state, state_at, created_at, updated_at, handle, handle_set_at) VALUES ('parent', 'machine', 'claude', 'managed', 'worker', 'idle', 1, 1, 1, 'example-worker-1', 1)`,
	} {
		if err := s.RawExec(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	parent, err := s.GetSession(t.Context(), "parent")
	if err != nil || parent.Handle != "example-worker-1" || parent.ParentLaneID != nil {
		t.Fatal("existing session changed during migration")
	}
	child, _, err := s.DiscoverSession(t.Context(), store.Discovered{MachineID: "machine", ParentLaneID: parent.LaneID, Provider: store.ProviderClaude, State: store.StateIdle})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RawExec(t.Context(), `UPDATE sessions SET parent_lane_id = lane_id WHERE lane_id = $1`, child.LaneID); err == nil {
		t.Fatal("self parent accepted")
	}
	if err := s.RawExec(t.Context(), `DELETE FROM sessions WHERE lane_id = 'parent'`); err != nil {
		t.Fatal(err)
	}
	child, err = s.GetSession(t.Context(), child.LaneID)
	if err != nil || child.ParentLaneID != nil {
		t.Fatal("parent retention did not clear the reference")
	}
}
