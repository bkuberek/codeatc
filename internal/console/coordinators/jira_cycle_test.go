package coordinators_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The test project uses fake machines and the real supervised approval routes; no Jira writes or external calls.
func TestJiraSupervisedCoordinatorCycle(t *testing.T) {
	r := newRig(t)
	alpha, _ := r.machine("alpha"), r.machine("beta")
	p := r.project(map[string]any{"slug": "example", "name": "Example", "autonomy": "supervised",
		"tracker_kind": "jira", "tracker_ref": "PRJ", "tracker_config": map[string]any{"url": "https://api.atlassian.com/ex/jira/example-cloud-id", "token_file": "/home/user/.config/atcd/trackers/jira.toml", "deployment": "cloud"},
		"repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}})
	coord := r.coordinator(alpha, p.ID)
	var brief struct {
		Brief string `json:"brief"`
	}
	r.do(http.MethodGet, "/v1/projects/example/brief", nil).json(t, &brief)
	if !strings.Contains(brief.Brief, "Jira project: PRJ") || !strings.Contains(brief.Brief, "only writer") {
		t.Fatal("Jira cycle missing from coordinator brief")
	}
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "codex", IssueRef: "PRJ-123", Prompt: "Implement the example issue"})
	if err != nil || reply.Status != protocol.LabAwaitingApproval || reply.ApprovalID == "" {
		t.Fatalf("launch %+v %v", reply, err)
	}
	got := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", map[string]string{"note": "Proceed"})
	if got.status != http.StatusOK {
		t.Fatalf("approve %d %s", got.status, got.body)
	}
	var decided struct {
		LaneID string `json:"lane_id"`
	}
	got.json(t, &decided)
	worker, err := r.st.GetSession(t.Context(), decided.LaneID)
	if err != nil || deref(worker.IssueRef) != "PRJ-123" || deref(worker.Branch) != "lab/prj-123" {
		t.Fatalf("worker %+v %v", worker, err)
	}
	for _, state := range []string{protocol.WorkInProgress, protocol.WorkInReview, protocol.WorkDone} {
		if _, _, err := r.st.ReportProgress(t.Context(), worker.LaneID, store.Progress{Item: "PRJ-123", State: state, Note: "Test cycle milestone"}); err != nil {
			t.Fatal(err)
		}
	}
	completed, err := r.st.GetSession(t.Context(), worker.LaneID)
	if err != nil || deref(completed.WorkState) != protocol.WorkDone {
		t.Fatalf("worker did not finish its reported cycle: %v", err)
	}
	approval, err := r.st.GetApproval(t.Context(), reply.ApprovalID)
	if err != nil || approval.State != store.ApprovalApproved {
		t.Fatalf("approval %+v %v", approval, err)
	}
}
