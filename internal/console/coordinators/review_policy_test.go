package coordinators_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestProjectReviewPolicy(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "example", "name": "Example"})
	if p.ReviewPolicy != store.ReviewReviewerRole {
		t.Fatalf("new project review = %q", p.ReviewPolicy)
	}
	for _, policy := range []string{store.ReviewReviewerRole, store.ReviewCoordinatorChooses, store.ReviewOtherProvider} {
		t.Run(policy, func(t *testing.T) {
			created := r.project(map[string]any{"slug": "new-" + strings.ReplaceAll(policy, "_", "-"), "name": "Example", "review_policy": policy})
			if created.ReviewPolicy != policy {
				t.Fatalf("explicit create = %q", created.ReviewPolicy)
			}
			patched := r.do(http.MethodPatch, "/v1/projects/"+p.ID, map[string]any{"review_policy": policy})
			if patched.status != http.StatusOK {
				t.Fatalf("patch = %d %s", patched.status, patched.body)
			}
			var response struct {
				Project coordinators.ProjectView `json:"project"`
			}
			r.do(http.MethodGet, "/v1/projects/"+p.ID, nil).json(t, &response)
			if response.Project.ReviewPolicy != policy {
				t.Fatalf("owner view = %q", response.Project.ReviewPolicy)
			}
			events, _ := r.st.EventsOfType(t.Context(), "project.updated", 0, 100)
			before := len(events)
			r.do(http.MethodPatch, "/v1/projects/"+p.ID, map[string]any{"review_policy": policy})
			events, _ = r.st.EventsOfType(t.Context(), "project.updated", 0, 100)
			if len(events) != before {
				t.Fatal("no-op policy wrote an event")
			}
			view, err := alpha.client.LabProject(t.Context(), protocol.LabProjectRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner}, Project: p.ID})
			if err != nil || view.ReviewPolicy != policy {
				t.Fatalf("agent project view = %q, %v", view.ReviewPolicy, err)
			}
		})
	}
	for _, invalid := range []string{"", "invalid"} {
		if got := r.do(http.MethodPatch, "/v1/projects/"+p.ID, map[string]any{"review_policy": invalid}); got.status != http.StatusBadRequest {
			t.Fatalf("invalid patch = %d", got.status)
		}
		if got := r.do(http.MethodPost, "/v1/projects", map[string]any{"slug": "bad", "name": "Example", "review_policy": invalid}); got.status != http.StatusBadRequest {
			t.Fatalf("invalid create = %d", got.status)
		}
	}
}
