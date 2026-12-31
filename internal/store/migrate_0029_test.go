package store_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMigration0029KeepsExistingReviewPolicy(t *testing.T) {
	s := storetest.OpenAt(t, 29)
	if err := s.RawExec(t.Context(), `INSERT INTO projects (id, slug, name, merge_policy, created_at, updated_at) VALUES ('existing', 'example', 'Example', 'coordinator_after_review', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	existing, err := s.GetProject(t.Context(), "existing")
	if err != nil || existing.ReviewPolicy != store.ReviewOtherProvider {
		t.Fatalf("existing policy = %q, %v", existing.ReviewPolicy, err)
	}
	fresh, err := s.CreateProject(t.Context(), store.NewProject{Slug: "new-project", Name: "New project"}, "owner")
	if err != nil || fresh.ReviewPolicy != store.ReviewReviewerRole {
		t.Fatalf("new policy = %q, %v", fresh.ReviewPolicy, err)
	}
	for _, policy := range []string{store.ReviewReviewerRole, store.ReviewCoordinatorChooses, store.ReviewOtherProvider} {
		if err := s.RawExec(t.Context(), `UPDATE projects SET review_policy = '`+policy+`' WHERE id = 'existing'`); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RawExec(t.Context(), `UPDATE projects SET review_policy = 'invalid' WHERE id = 'existing'`); err == nil {
		t.Fatal("review policy CHECK accepted invalid policy")
	}
	if err := s.RawExec(t.Context(), `UPDATE projects SET review_policy = NULL WHERE id = 'existing'`); err == nil {
		t.Fatal("review policy accepted NULL")
	}
}
