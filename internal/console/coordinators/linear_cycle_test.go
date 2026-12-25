package coordinators_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	linearreader "github.com/bkuberek/codeatc/internal/daemon/work/linear"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// A fake Linear team feeds the real reader. The coordinator claims through its own tools; a supervised launch
// must stay pending until the owner's approval. Completing the fake item after merge changes the next read.
func TestLinearSupervisedCoordinatorCycle(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "example", "name": "Example", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}},
		"autonomy": "supervised", "tracker_kind": "linear", "tracker_ref": "ENG", "tracker_config": map[string]any{"token_file": "/srv/credentials/linear.toml"}})
	coord := r.coordinator(alpha, p.ID)
	stateType, stateName := "unstarted", "Todo"
	reader, err := linearreader.New(func(_ context.Context, _ string, v map[string]any, out any) error {
		f := v["filter"].(map[string]any)
		filter := f["state"].(map[string]any)["type"].(map[string]any)
		_, closed := filter["in"]
		nodes := []any{}
		if closed == (stateType == "completed") {
			nodes = append(nodes, map[string]any{"identifier": "ENG-1", "title": "Example work", "team": map[string]any{"key": "ENG"}, "state": map[string]any{"type": stateType, "name": stateName}})
		}
		data, _ := json.Marshal(map[string]any{"issues": map[string]any{"nodes": nodes, "pageInfo": map[string]any{"hasNextPage": false}}})
		return json.Unmarshal(data, out)
	}, linearreader.Config{Team: "ENG", Now: r.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	first, err := reader.Snapshot(t.Context())
	if err != nil || len(first.Items) != 1 || !first.Items[0].Ready {
		t.Fatalf("ready snapshot: %+v %v", first, err)
	}
	// Stand-in for the coordinator's own Linear tools, never the daemon reader.
	stateType, stateName = "started", "In Progress"
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Mode: "worktree", IssueRef: "ENG-1", Prompt: "Work on ENG-1; report milestones with atc_progress."})
	if err != nil || reply.Status != protocol.LabAwaitingApproval {
		t.Fatalf("launch = %+v %v", reply, err)
	}
	if reply.LaneID != "" {
		t.Fatal("worker launched before owner approval")
	}
	approval, err := r.st.GetApproval(t.Context(), reply.ApprovalID)
	if err != nil {
		t.Fatal(err)
	}
	var request protocol.LabLaunch
	if err := json.Unmarshal(approval.Request, &request); err != nil || request.IssueRef != "ENG-1" {
		t.Fatalf("approval did not preserve issue: %+v %v", request, err)
	}
	got := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", nil)
	if got.status != http.StatusOK {
		t.Fatalf("approve = %d %s", got.status, got.body)
	}
	var approved struct {
		LaneID string `json:"lane_id"`
	}
	got.json(t, &approved)
	worker, err := r.st.GetSession(t.Context(), approved.LaneID)
	if err != nil || deref(worker.IssueRef) != "ENG-1" {
		t.Fatalf("worker = %+v %v", worker, err)
	}
	if item := itemOf(t, worker); item.Worktree.Branch != "lab/eng-1" {
		t.Fatalf("branch = %q", item.Worktree.Branch)
	}
	// The fake team's merge and completion happen through the coordinator's tools.
	stateType, stateName = "completed", "Done"
	last, err := reader.Snapshot(t.Context())
	if err != nil || len(last.Items) != 1 || last.Items[0].State != protocol.WorkDone || last.Items[0].Ready {
		t.Fatalf("completed snapshot: %+v %v", last, err)
	}
}
