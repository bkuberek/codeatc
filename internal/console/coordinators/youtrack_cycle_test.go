package coordinators_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Exercise a supervised test project through real owner and daemon routes. The
// tracker is never written by CodeATC; the coordinator uses its own tools to claim.
func TestYouTrackSupervisedCycle(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	beta := r.machine("beta")
	p := r.project(map[string]any{"slug": "example", "name": "Example", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "supervised", "tracker_kind": "youtrack", "tracker_ref": "PRJ", "tracker_config": map[string]any{"url": "https://tracker.example.com", "token_file": "/config/youtrack.toml"}})
	coord := r.coordinator(alpha, p.ID)
	requested := protocol.LabLaunch{Machine: "beta", Provider: "codex", IssueRef: "PRJ-12", Prompt: "Implement PRJ-12; report milestones using atc_progress."}
	reply, err := alpha.launch(coord.LaneID, requested)
	if err != nil || reply.Status != protocol.LabAwaitingApproval || reply.ApprovalID == "" {
		t.Fatalf("launch=%+v err=%v", reply, err)
	}
	workers, err := r.st.ListSessions(t.Context(), store.SessionFilter{ProjectID: p.ID, Role: store.RoleWorker})
	if err != nil || len(workers) != 0 {
		t.Fatalf("worker started before owner approval: %d, %v", len(workers), err)
	}
	decided := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", map[string]string{"note": "Implement the test issue"})
	if decided.status != http.StatusOK {
		t.Fatalf("approve=%d %s", decided.status, decided.body)
	}
	var out struct {
		LaneID string `json:"lane_id"`
	}
	decided.json(t, &out)
	worker, err := r.st.GetSession(t.Context(), out.LaneID)
	if err != nil || worker.MachineID != beta.id || deref(worker.IssueRef) != "PRJ-12" || deref(worker.Branch) != "lab/prj-12" {
		t.Fatalf("worker=%+v err=%v", worker, err)
	}
	var spec protocol.LaunchItem
	if err := json.Unmarshal(worker.LaunchSpec, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.IssueRef != "PRJ-12" {
		t.Fatalf("launch spec=%+v", spec)
	}
	for _, state := range []string{protocol.WorkInProgress, protocol.WorkInReview, protocol.WorkDone} {
		if _, _, err := r.st.ReportProgress(t.Context(), worker.LaneID, store.Progress{Item: "PRJ-12", State: state, Note: "Test project milestone"}); err != nil {
			t.Fatal(err)
		}
	}
	messages, err := r.st.ListOpenMessages(t.Context(), coord.LaneID)
	if err != nil || len(messages) == 0 || !strings.Contains(messages[len(messages)-1].Body, "approved") {
		t.Fatal("coordinator did not receive approval")
	}
	requested.LaunchID = reply.LaunchID
	again, err := alpha.launch(coord.LaneID, requested)
	if err != nil || again.LaneID != worker.LaneID || again.Created {
		t.Fatalf("retry=%+v err=%v", again, err)
	}
}
