package coordinators_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
)

type streamAnswer struct {
	Stream coordinators.StreamView `json:"stream"`
}

// The tracker project of the tests: an invented Linear project UUID.
const billingProject = "0b6f3c1e-1111-4a2b-9c3d-000000000001"

func TestStreamRoutes(t *testing.T) {
	r := newRig(t)
	r.machine("alpha")
	roleProject(r, "shop", "supervised", map[string]any{
		"tracker_kind": "linear", "tracker_config": map[string]any{"scope": "mine", "token_file": "/home/user/.config/atcd/trackers/linear.toml"},
	})

	got := r.do(http.MethodPost, "/v1/projects/shop/streams", map[string]any{
		"name": "Billing", "scope": map[string]any{"kind": "tracker_project", "ref": billingProject},
		"paths": []string{"services/api/billing/"}, "notes": map[string]any{"root": "shop", "path": "docs/streams/billing.md"}, "max_workers": 2,
	})
	if got.status != http.StatusCreated {
		t.Fatalf("create = %d %s", got.status, got.body)
	}
	var created streamAnswer
	got.json(t, &created)
	billing := created.Stream
	if billing.Slug != "billing" || billing.Scope.Kind != "tracker_project" || billing.Scope.Ref != billingProject || billing.Lead != "none" ||
		billing.Notes == nil || billing.Notes.Path != "docs/streams/billing.md" || billing.MaxWorkers == nil || *billing.MaxWorkers != 2 {
		t.Fatalf("billing = %+v", billing)
	}
	got = r.do(http.MethodPost, "/v1/projects/shop/streams", map[string]any{"name": "Web", "paths": []string{"services/web/"}, "position": 0})
	if got.status != http.StatusCreated {
		t.Fatalf("create web = %d %s", got.status, got.body)
	}

	for name, body := range map[string]map[string]any{
		"no scope or paths": {"name": "x"},
		"no name":           {"paths": []string{"a/"}},
		"an unknown lead":   {"name": "x", "paths": []string{"a/"}, "lead": "sometimes"},
		"a coordinator":     {"name": "x", "paths": []string{"a/"}, "coordinator_lane_id": "01JE0000000000000000LANE01"},
		"bad notes":         {"name": "x", "paths": []string{"a/"}, "notes": map[string]any{"root": "shop", "path": "../x.md"}},
		"a label scope ref": {"name": "x", "scope": map[string]any{"kind": "label"}},
	} {
		if got := r.do(http.MethodPost, "/v1/projects/shop/streams", body); got.status != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, got.status, got.body)
		}
	}

	var list struct {
		Streams []coordinators.StreamView `json:"streams"`
	}
	r.do(http.MethodGet, "/v1/projects/shop/streams", nil).json(t, &list)
	if len(list.Streams) != 2 || list.Streams[0].Slug != "web" || list.Streams[1].Slug != "billing" {
		t.Fatalf("list = %+v", list.Streams)
	}
	project := r.getProject("shop")
	if len(project.Streams) != 2 || project.Streams[0].Slug != "web" || project.StreamsFromTracker != "propose" || !project.LeadsAllowed ||
		project.LeadDepth != 2 || project.MaxLeads != 3 || project.MaxLeadsPerStream != 1 || !project.StandingLeadsAllowed {
		t.Fatalf("project = %+v", project)
	}

	if got := r.do(http.MethodPatch, "/v1/projects/shop/streams/billing", map[string]any{"slug": "other"}); got.status != http.StatusBadRequest {
		t.Fatalf("a slug change = %d %s", got.status, got.body)
	}
	got = r.do(http.MethodPatch, "/v1/projects/shop/streams/billing", map[string]any{"max_workers": nil, "notes": nil, "position": 0})
	var patched streamAnswer
	got.json(t, &patched)
	if got.status != http.StatusOK || patched.Stream.MaxWorkers != nil || patched.Stream.Notes != nil || patched.Stream.Position != 0 {
		t.Fatalf("patch = %d %+v", got.status, patched.Stream)
	}
	if got := r.do(http.MethodGet, "/v1/projects/shop/streams/nope", nil); got.status != http.StatusNotFound {
		t.Fatalf("an unknown stream = %d", got.status)
	}
	if got := r.do(http.MethodDelete, "/v1/projects/shop/streams/billing", nil); got.status != http.StatusOK {
		t.Fatalf("delete = %d %s", got.status, got.body)
	}
	project = r.getProject("shop")
	if len(project.Streams) != 1 || len(project.StreamSkip) != 1 || project.StreamSkip[0] != billingProject {
		t.Fatalf("after the delete: streams %+v, skip %v", project.Streams, project.StreamSkip)
	}

	if got := r.do(http.MethodPatch, "/v1/projects/shop", map[string]any{"streams_from_tracker": "always"}); got.status != http.StatusBadRequest {
		t.Fatalf("a bad setting = %d %s", got.status, got.body)
	}
	got = r.do(http.MethodPatch, "/v1/projects/shop", map[string]any{"streams_from_tracker": "create", "stream_skip": []string{}, "lead_depth": 3})
	if got.status != http.StatusOK {
		t.Fatalf("settings = %d %s", got.status, got.body)
	}
	project = r.getProject("shop")
	if project.StreamsFromTracker != protocol.StreamsCreate || len(project.StreamSkip) != 0 || project.LeadDepth != 3 {
		t.Fatalf("settings = %+v", project)
	}

	// Dismiss: a Linear project joins stream_skip once; a full list is 409 stream_skip_full.
	const searchProject = "0b6f3c1e-2222-4a2b-9c3d-000000000002"
	got = r.do(http.MethodPost, "/v1/projects/shop/stream-skip", map[string]any{"id": searchProject})
	var skipped struct {
		StreamSkip []string `json:"stream_skip"`
	}
	got.json(t, &skipped)
	if got.status != http.StatusOK || len(skipped.StreamSkip) != 1 || skipped.StreamSkip[0] != searchProject {
		t.Fatalf("dismiss = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodPost, "/v1/projects/shop/stream-skip", map[string]any{"id": "search"}); got.status != http.StatusBadRequest {
		t.Fatalf("dismiss of a bad ID = %d %s", got.status, got.body)
	}
	full := make([]string, 0, protocol.MaxStreamSkip)
	for i := range protocol.MaxStreamSkip {
		full = append(full, fmt.Sprintf("0b6f3c1e-9999-4a2b-9c3d-%012d", i))
	}
	if got := r.do(http.MethodPatch, "/v1/projects/shop", map[string]any{"stream_skip": full}); got.status != http.StatusOK {
		t.Fatalf("a full list = %d %s", got.status, got.body)
	}
	got = r.do(http.MethodPost, "/v1/projects/shop/stream-skip", map[string]any{"id": searchProject})
	if got.status != http.StatusConflict || !strings.Contains(string(got.body), protocol.CodeStreamSkipFull) {
		t.Fatalf("dismiss with a full list = %d %s", got.status, got.body)
	}
}

// getProject reads a project through the owner's route.
func (r *rig) getProject(slug string) coordinators.ProjectView {
	r.t.Helper()
	got := r.do(http.MethodGet, "/v1/projects/"+slug, nil)
	if got.status != http.StatusOK {
		r.t.Fatalf("get project = %d %s", got.status, got.body)
	}
	var out struct {
		Project coordinators.ProjectView `json:"project"`
	}
	got.json(r.t, &out)
	return out.Project
}
