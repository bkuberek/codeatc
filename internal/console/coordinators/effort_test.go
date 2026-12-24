package coordinators_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestLaunchEffortRoutesAndCoordinatorSettings(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha", protocol.FeatureLaunchEffort)
	r.machine("beta")
	p := r.project(map[string]any{"slug": "example", "name": "Example", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous", "coordinator_provider": "claude", "coordinator_model": "opus", "coordinator_effort": "high", "coordinator_machine_id": alpha.id})
	if p.CoordinatorEffort == nil || *p.CoordinatorEffort != "high" {
		t.Fatalf("project effort: %+v", p.CoordinatorEffort)
	}
	for _, body := range []map[string]any{
		{"coordinator_effort": "wrong"},
		{"coordinator_effort": "ultra"},
	} {
		got := r.do(http.MethodPatch, "/v1/projects/example", body)
		if got.status != 400 {
			t.Fatalf("invalid effort: %d %s", got.status, got.body)
		}
	}
	gate := r.do(http.MethodPost, "/v1/launches", map[string]any{"machine": "beta", "project": "example", "provider": "codex", "mode": "checkout", "effort": "high"})
	if gate.status != 409 {
		t.Fatalf("feature gate: %d %s", gate.status, gate.body)
	}
	var reply protocol.LabLaunchReply
	start := func(body map[string]any) store.Session {
		t.Helper()
		got := r.do(http.MethodPost, "/v1/projects/example/coordinator", body)
		if got.status != 201 && got.status != 200 {
			t.Fatalf("start: %d %s", got.status, got.body)
		}
		got.json(t, &reply)
		s, err := r.st.GetSession(t.Context(), reply.LaneID)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := start(map[string]any{"model": "sonnet", "effort": "max"})
	item := itemOf(t, first)
	if item.Model != "sonnet" || item.Effort != "max" {
		t.Fatalf("overrides: %+v", item)
	}
	saved, err := r.st.GetProject(t.Context(), p.ID)
	if err != nil || *saved.CoordinatorEffort != "high" || *saved.CoordinatorModel != "opus" {
		t.Fatalf("override persisted: %+v %v", saved, err)
	}
	r.end(first.LaneID)
	second := start(map[string]any{})
	item = itemOf(t, second)
	if second.Generation != 2 || item.Model != "sonnet" || item.Effort != "max" {
		t.Fatalf("restart lost settings: %+v", item)
	}
	r.end(second.LaneID)
	third := start(map[string]any{"model": "", "effort": ""})
	if item := itemOf(t, third); item.Model != "" || item.Effort != "" {
		t.Fatalf("clear settings: %+v", item)
	}
	r.end(third.LaneID)
	if _, err := r.st.BindProviderSession(t.Context(), third.LaneID, third.Generation, "11111111-1111-4111-8111-111111111111"); err != nil {
		t.Fatal(err)
	}
	bad := r.do(http.MethodPost, "/v1/projects/example/coordinator", map[string]any{"resume": true, "provider": "codex"})
	if bad.status != 400 {
		t.Fatalf("resume changed provider: %d %s", bad.status, bad.body)
	}
	// Defaults remain provider-validated after a provider-only patch.
	if got := r.do(http.MethodPatch, "/v1/projects/example", map[string]any{"coordinator_provider": "codex", "coordinator_effort": "future-effort"}); got.status != 200 {
		t.Fatalf("codex setting: %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodPatch, "/v1/projects/example", map[string]any{"coordinator_provider": "claude"}); got.status != 400 {
		t.Fatalf("provider-only patch: %d %s", got.status, got.body)
	}
}

func TestRoleEffortSettingsAndLaunch(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha", protocol.FeatureRoles, protocol.FeatureLaunchEffort)
	p := roleProject(r, "example", "autonomous", nil)
	role := r.role(p.ID, map[string]any{"slug": "reviewer", "name": "Reviewer", "home": p.HomeRepository, "lifecycle": "on_demand", "provider": "codex", "effort": "ultra", "coordinator_chooses": true})
	if role.Effort != "ultra" {
		t.Fatalf("role settings: %+v", role)
	}
	got := r.do(http.MethodPatch, "/v1/projects/example/roles/reviewer", map[string]any{"effort": "future-effort"})
	if got.status != 200 {
		t.Fatalf("patch role: %d %s", got.status, got.body)
	}
	coord := r.coordinator(alpha, p.ID)
	launched, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "reviewer", Effort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	worker, err := r.st.GetSession(t.Context(), launched.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	if item := itemOf(t, worker); item.Effort != "high" || item.Provider != "codex" {
		t.Fatalf("role effort: %+v", item)
	}
	got = r.do(http.MethodPatch, "/v1/projects/example/roles/reviewer", map[string]any{"coordinator_chooses": false})
	if got.status != 200 {
		t.Fatalf("bind role: %d %s", got.status, got.body)
	}
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "reviewer", Effort: "high"}); codeOf(err) != protocol.CodeInvalid {
		t.Fatalf("bound effort override: %v", err)
	}
	settings, err := alpha.client.LabProject(t.Context(), protocol.LabProjectRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: coord.LaneID}})
	if err != nil || len(settings.Roles) != 1 || settings.Roles[0].Effort != "future-effort" {
		t.Fatalf("atc_project role effort: %+v %v", settings.Roles, err)
	}
}

func TestCoordinatorUsesFirstCheckoutWithoutMachineSettings(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	r.machine("alpha")
	beta := r.machine("beta")
	p := r.project(map[string]any{"slug": "example", "name": "Example", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous", "coordinator_provider": "claude"})
	if got := r.do(http.MethodPatch, "/v1/settings", map[string]any{"default_coordinator_machine": nil}); got.status != 200 {
		t.Fatalf("clear default: %d %s", got.status, got.body)
	}
	if err := r.st.SetRepositoryCheckout(t.Context(), *p.HomeRepositoryID, beta.id, "/srv/example", "owner"); err != nil {
		t.Fatal(err)
	}
	got := r.do(http.MethodPost, "/v1/projects/example/coordinator", map[string]any{})
	if got.status != 201 {
		t.Fatalf("start from checkout fallback: %d %s", got.status, got.body)
	}
	var reply protocol.LabLaunchReply
	got.json(t, &reply)
	lane, err := r.st.GetSession(t.Context(), reply.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	if lane.MachineID != beta.id || itemOf(t, lane).Project.CheckoutPath != "/srv/example" {
		t.Fatalf("checkout fallback: %+v", lane)
	}
}

func TestSupervisedLaunchChecksEffortBeforeApproval(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha", protocol.FeatureRoles, protocol.FeatureLaunchEffort)
	r.machine("beta", protocol.FeatureRoles)
	p := roleProject(r, "example", "supervised", nil)
	coord := r.coordinator(alpha, p.ID)
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Effort: "high", Mode: "checkout"}); codeOf(err) != protocol.CodeLaunchEffortUnsupported {
		t.Fatalf("unsupported supervised worker: %v", err)
	}
	r.role(p.ID, map[string]any{"slug": "reviewer", "name": "Reviewer", "home": p.HomeRepository, "lifecycle": "on_demand", "provider": "claude", "effort": "high", "machine": "beta"})
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "reviewer"}); codeOf(err) != protocol.CodeLaunchEffortUnsupported {
		t.Fatalf("unsupported supervised role: %v", err)
	}
}
