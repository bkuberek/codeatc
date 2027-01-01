package coordinators_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// X166: a project's and a stream's max_workers have no fixed bound of 20: their ceiling is the project_worker_cap_max
// setting, which a new value must fit and a stored one may exceed once the setting is lowered (console-api.md,
// "Projects, approvals and switches"; data-model.md, "Projects").

// refusedNamingTheCeiling fails unless an answer is 400 invalid naming max_workers and the setting.
func refusedNamingTheCeiling(t *testing.T, got answer, what string) {
	t.Helper()
	if got.status != http.StatusBadRequest || !strings.Contains(string(got.body), `"invalid"`) ||
		!strings.Contains(string(got.body), "max_workers") || !strings.Contains(string(got.body), store.SettingProjectWorkerCapMax) {
		t.Fatalf("%s = %d %s, want 400 invalid naming max_workers and %s", what, got.status, got.body, store.SettingProjectWorkerCapMax)
	}
}

func (r *rig) setCapMax(v any) {
	r.t.Helper()
	if got := r.do(http.MethodPatch, "/v1/settings", map[string]any{store.SettingProjectWorkerCapMax: v}); got.status != http.StatusOK {
		r.t.Fatalf("project_worker_cap_max %v = %d %s", v, got.status, got.body)
	}
}

// stream adds a stream to a project and returns it.
func (r *rig) stream(project string, body map[string]any) coordinators.StreamView {
	r.t.Helper()
	got := r.do(http.MethodPost, "/v1/projects/"+project+"/streams", body)
	if got.status != http.StatusCreated {
		r.t.Fatalf("add stream %v = %d %s", body, got.status, got.body)
	}
	var out streamAnswer
	got.json(r.t, &out)
	return out.Stream
}

type projectAnswer struct {
	Project             coordinators.ProjectView `json:"project"`
	ProjectWorkerCapMax int                      `json:"project_worker_cap_max"`
}

func TestAProjectsCapFollowsTheCeilingSetting(t *testing.T) {
	r := newRig(t)
	body := func(slug string, workers int) map[string]any {
		return map[string]any{"slug": slug, "name": slug, "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "max_workers": workers}
	}
	refusedNamingTheCeiling(t, r.do(http.MethodPost, coordinators.PathProjects, body("lyra", 50)), "a cap of 50 under the default ceiling")
	if got := r.do(http.MethodPost, coordinators.PathProjects, body("lyra", -1)); got.status != http.StatusBadRequest {
		t.Fatalf("a cap of -1 = %d %s", got.status, got.body)
	}

	r.setCapMax(60)
	p := r.project(body("lyra", 50))
	var got projectAnswer
	r.do(http.MethodGet, "/v1/projects/lyra", nil).json(t, &got)
	if p.MaxWorkers != 50 || got.Project.MaxWorkers != 50 || got.ProjectWorkerCapMax != 60 {
		t.Fatalf("created %d, read %+v", p.MaxWorkers, got)
	}
	refusedNamingTheCeiling(t, r.do(http.MethodPatch, "/v1/projects/lyra", map[string]any{"max_workers": 61}), "61 under a ceiling of 60")
	if got := r.do(http.MethodPatch, "/v1/projects/lyra", map[string]any{"max_workers": -1}); got.status != http.StatusBadRequest {
		t.Fatalf("a patch to -1 = %d %s", got.status, got.body)
	}

	// Lowering the setting changes no project; a save that keeps the cap goes through with the other fields.
	r.setCapMax(10)
	r.do(http.MethodGet, "/v1/projects/lyra", nil).json(t, &got)
	if got.Project.MaxWorkers != 50 || got.ProjectWorkerCapMax != 10 {
		t.Fatalf("after lowering the setting = %+v", got)
	}
	patched := r.do(http.MethodPatch, "/v1/projects/lyra", map[string]any{"max_workers": 50, "name": "Lyra 2"})
	patched.json(t, &got)
	if patched.status != http.StatusOK || got.Project.MaxWorkers != 50 || got.Project.Name != "Lyra 2" {
		t.Fatalf("an unchanged cap above the ceiling = %d %s", patched.status, patched.body)
	}
	refusedNamingTheCeiling(t, r.do(http.MethodPatch, "/v1/projects/lyra", map[string]any{"max_workers": 40}), "40 under a ceiling of 10")
	if patched := r.do(http.MethodPatch, "/v1/projects/lyra", map[string]any{"max_workers": 10}); patched.status != http.StatusOK {
		t.Fatalf("10 = %d %s", patched.status, patched.body)
	}
}

func TestAStreamsCapFollowsTheCeilingSetting(t *testing.T) {
	r := newRig(t)
	roleProject(r, "shop", "autonomous", nil)
	refusedNamingTheCeiling(t, r.do(http.MethodPost, "/v1/projects/shop/streams", map[string]any{"name": "Web", "paths": []string{"a/"}, "max_workers": 50}),
		"a stream cap of 50 under the default ceiling")
	if got := r.do(http.MethodPost, "/v1/projects/shop/streams", map[string]any{"name": "Web", "paths": []string{"a/"}, "max_workers": "many"}); got.status != http.StatusBadRequest ||
		!strings.Contains(string(got.body), store.SettingProjectWorkerCapMax) {
		t.Fatalf("a stream cap that is no number = %d %s", got.status, got.body)
	}
	r.setCapMax(60)
	s := r.stream("shop", map[string]any{"name": "Web", "paths": []string{"a/"}, "max_workers": 50})
	if s.MaxWorkers == nil || *s.MaxWorkers != 50 {
		t.Fatalf("stream = %+v", s)
	}
	r.setCapMax(10)
	var got streamAnswer
	patched := r.do(http.MethodPatch, "/v1/projects/shop/streams/web", map[string]any{"name": "Web 2", "max_workers": 50})
	patched.json(t, &got)
	if patched.status != http.StatusOK || got.Stream.Name != "Web 2" || got.Stream.MaxWorkers == nil || *got.Stream.MaxWorkers != 50 {
		t.Fatalf("an unchanged stream cap above the ceiling = %d %s", patched.status, patched.body)
	}
	refusedNamingTheCeiling(t, r.do(http.MethodPatch, "/v1/projects/shop/streams/web", map[string]any{"max_workers": 40}), "a stream cap of 40 under a ceiling of 10")
	if patched := r.do(http.MethodPatch, "/v1/projects/shop/streams/web", map[string]any{"max_workers": nil}); patched.status != http.StatusOK {
		t.Fatalf("clearing the cap = %d %s", patched.status, patched.body)
	}
}

// A cap of 50 binds the project's launches at 50, not at 20; a lower ceiling set afterwards does not lower it.
func TestAProjectCapOfFiftyBindsItsLaunches(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	if got := r.do(http.MethodPut, "/v1/machines/"+alpha.id+"/worker-cap", map[string]int{"worker_cap": 100}); got.status != http.StatusOK {
		t.Fatalf("machine cap = %d %s", got.status, got.body)
	}
	r.setCapMax(60)
	p := roleProject(r, "shop", "autonomous", map[string]any{"max_workers": 50, "launches_per_hour": 0})
	coord := r.coordinator(alpha, p.ID)
	for range 48 {
		if _, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{
			LaunchID: r.st.NewID(), MachineID: alpha.id, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleWorker,
			Spec: json.RawMessage(`{}`), RequestedBy: store.SystemActor,
		}); err != nil {
			t.Fatal(err)
		}
	}
	launch := func() (protocol.LabLaunchReply, error) {
		return alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "Fix it."})
	}
	for n := 49; n <= 50; n++ {
		if _, err := launch(); err != nil {
			t.Fatalf("worker %d of 50 = %v", n, err)
		}
	}
	_, err := launch()
	if codeOf(err) != protocol.CodeLimitReached || !strings.Contains(err.Error(), "50 workers of the project are live, its limit is 50") {
		t.Fatalf("worker 51 = %v, want the project's limit of 50", err)
	}

	// The owner lowers the ceiling: the project's cap stays 50, so a worker that ends makes room for one more.
	r.setCapMax(10)
	workers, err := r.st.ListSessions(t.Context(), store.SessionFilter{ProjectID: p.ID, Role: store.RoleWorker, Live: true})
	if err != nil || len(workers) != 50 {
		t.Fatalf("live workers = %d, %v", len(workers), err)
	}
	r.end(workers[0].LaneID)
	if _, err := launch(); err != nil {
		t.Fatalf("worker 50 again under a lower ceiling = %v", err)
	}
	if _, err := launch(); codeOf(err) != protocol.CodeLimitReached {
		t.Fatalf("worker 51 under a lower ceiling = %v, want limit_reached", err)
	}
}
