package store_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMigration0046PreservesProjectsAndEnablesLinearScope(t *testing.T) {
	s := storetest.OpenUnmigrated(t)
	migrations, err := store.EmbeddedMigrations()
	if strings.HasPrefix(s.DatabaseURL(), "sqlite:") {
		migrations, err = store.EmbeddedSQLiteMigrations()
	}
	if err != nil {
		t.Fatal(err)
	}
	split := 0
	for i, m := range migrations {
		if m.Version() == 46 {
			split = i
			break
		}
	}
	if split == 0 {
		t.Fatal("migration 0046 missing")
	}
	if err := s.MigrateWith(t.Context(), migrations[:split]); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO projects (id, slug, name, coordinator_effort, review_policy, tracker_kind, tracker_ref, tracker_config, created_at, updated_at) VALUES ('project', 'example', 'Example', 'high', 'reviewer_role', 'files', 'tasks/*.md', '{"layout":"files"}', 1, 1)`,
		`INSERT INTO repositories (id, project_id, slug, name, repo_url, created_at, updated_at) VALUES ('repo', 'project', 'home', 'Home', 'https://github.com/example/repo', 1, 1)`,
		`UPDATE projects SET home_repository_id = 'repo' WHERE id = 'project'`,
		`INSERT INTO folders (id, project_id, slug, name, created_at, updated_at) VALUES ('folder', 'project', 'notes', 'Notes', 1, 1)`,
	} {
		if err := s.RawExec(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RawExec(t.Context(), "UPDATE projects SET stop_idle_workers_after_minutes = 45 WHERE id = 'project'"); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	p, err := s.GetProject(t.Context(), "project")
	if err != nil || p.TrackerKind != "files" || p.CoordinatorEffort == nil || *p.CoordinatorEffort != "high" || p.ReviewPolicy != "reviewer_role" || p.StopIdleWorkersAfterMinutes != 45 || p.HomeRepositoryID == nil || *p.HomeRepositoryID != "repo" {
		t.Fatalf("project lost fields: %+v, %v", p, err)
	}
	if _, err := s.GetFolder(t.Context(), "folder"); err != nil {
		t.Fatal("incoming folder reference lost:", err)
	}
	if repos, err := s.ListRepositories(t.Context(), "project"); err != nil || len(repos) != 1 {
		t.Fatalf("incoming repository reference lost: %v, %v", repos, err)
	}
	if err := s.RawExec(t.Context(), "UPDATE projects SET tracker_kind = 'linear', tracker_ref = NULL, tracker_config = '{\"scope\":\"mine\"}' WHERE id = 'project'"); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"github", "linear", "youtrack", "jira", "gitlab"} {
		if err := s.RawExec(t.Context(), `UPDATE projects SET tracker_kind = '`+kind+`', tracker_ref = 'ENG' WHERE id = 'project'`); err != nil {
			t.Fatal(kind, err)
		}
	}
	if err := s.RawExec(t.Context(), `UPDATE projects SET tracker_kind = 'invalid' WHERE id = 'project'`); err == nil {
		t.Fatal("tracker check lost")
	}
	if err := s.RawExec(t.Context(), `UPDATE projects SET review_policy = 'invalid' WHERE id = 'project'`); err == nil {
		t.Fatal("review policy check lost")
	}
}
