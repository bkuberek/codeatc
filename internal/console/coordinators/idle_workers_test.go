package coordinators_test

import (
	"net/http"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestProjectIdleWorkerSetting(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "example", "name": "Example"})
	if p.StopIdleWorkersAfterMinutes != 30 {
		t.Fatal("default is not 30")
	}
	for _, value := range []int{0, 45, 10080} {
		response := r.do(http.MethodPatch, "/v1/projects/"+p.ID, map[string]any{"stop_idle_workers_after_minutes": value})
		if response.status != http.StatusOK {
			t.Fatalf("patch: %d %s", response.status, response.body)
		}
		var result struct {
			Project coordinators.ProjectView `json:"project"`
		}
		r.do(http.MethodGet, "/v1/projects/"+p.ID, nil).json(t, &result)
		if result.Project.StopIdleWorkersAfterMinutes != value {
			t.Fatal("owner view lost setting")
		}
		agent, err := alpha.client.LabProject(t.Context(), protocol.LabProjectRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner}, Project: p.ID})
		if err != nil || agent.Limits.StopIdleWorkersAfterMinutes != value {
			t.Fatalf("agent view: %v", err)
		}
	}
	for _, value := range []int{-1, 10081} {
		if result := r.do(http.MethodPatch, "/v1/projects/"+p.ID, map[string]any{"stop_idle_workers_after_minutes": value}); result.status != http.StatusBadRequest {
			t.Fatalf("accepted %d", value)
		}
	}
	created := r.project(map[string]any{"slug": "disabled", "name": "Disabled", "stop_idle_workers_after_minutes": 0})
	if created.StopIdleWorkersAfterMinutes != 0 {
		t.Fatal("explicit off was lost at creation")
	}
}
