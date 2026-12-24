package store_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMigration0024PreservesRolesAndReferences(t *testing.T) {
	s := storetest.OpenUnmigrated(t)
	ctx := t.Context()
	migrations, err := store.EmbeddedMigrations()
	if strings.HasPrefix(s.DatabaseURL(), "sqlite:") {
		migrations, err = store.EmbeddedSQLiteMigrations()
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MigrateWith(ctx, migrations[:len(migrations)-1]); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`INSERT INTO projects (id, slug, name, created_at, updated_at) VALUES ('project', 'example', 'Example', 1, 1)`,
		`INSERT INTO machines (id, name, created_at, updated_at) VALUES ('machine', 'alpha', 1, 1)`,
		`INSERT INTO project_roles (id, project_id, slug, name, lifecycle, home_kind, home_id, machine_id, provider, reviews, created_at, updated_at) VALUES ('role', 'project', 'planner', 'Planner', 'standing', 'repository', 'home', 'machine', 'codex', true, 1, 1)`,
		`INSERT INTO folders (id, project_id, slug, name, manager_role_id, created_at, updated_at) VALUES ('folder', 'project', 'notes', 'Notes', 'role', 1, 1)`,
	} {
		if err := s.RawExec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	role, err := s.GetRole(ctx, "role")
	if err != nil || role.Provider != "codex" || role.CoordinatorChooses || !role.Reviews || role.MachineID == nil || *role.MachineID != "machine" {
		t.Fatalf("role = %+v %v", role, err)
	}
	folder, err := s.GetFolder(ctx, "folder")
	if err != nil || folder.ManagerRoleID == nil || *folder.ManagerRoleID != role.ID {
		t.Fatalf("folder = %+v %v", folder, err)
	}
	if err := s.RawExec(ctx, `UPDATE project_roles SET provider = 'random' WHERE id = 'role'`); err != nil {
		t.Fatal(err)
	}
	if err := s.RawExec(ctx, `UPDATE project_roles SET provider = 'invalid' WHERE id = 'role'`); err == nil {
		t.Fatal("provider check lost")
	}
	if err := s.RawExec(ctx, `INSERT INTO project_roles (id, project_id, slug, name, lifecycle, home_kind, home_id, reviews, created_at, updated_at) VALUES ('second', 'project', 'reviewer', 'Reviewer', 'on_demand', 'repository', 'home', true, 1, 1)`); err == nil {
		t.Fatal("reviewer index lost")
	}
	if err := s.RawExec(ctx, `DELETE FROM machines WHERE id = 'machine'`); err != nil {
		t.Fatal(err)
	}
	role, err = s.GetRole(ctx, "role")
	if err != nil || role.MachineID != nil {
		t.Fatalf("machine foreign key = %+v %v", role, err)
	}
	if err := s.RawExec(ctx, `DELETE FROM project_roles WHERE id = 'role'`); err != nil {
		t.Fatal(err)
	}
	folder, err = s.GetFolder(ctx, "folder")
	if err != nil || folder.ManagerRoleID != nil {
		t.Fatalf("manager foreign key = %+v %v", folder, err)
	}
	if err := s.RawExec(ctx, `INSERT INTO project_roles (id, project_id, slug, name, lifecycle, home_kind, home_id, created_at, updated_at) VALUES ('orphan', 'missing', 'planner', 'Planner', 'standing', 'repository', 'home', 1, 1)`); err == nil {
		t.Fatal("project foreign key lost")
	}
}
