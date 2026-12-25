package coordinators_test

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	githubreader "github.com/bkuberek/codeatc/internal/daemon/work/github"
	"github.com/bkuberek/codeatc/internal/daemon/work/remote"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// This cycle uses a disposable console project and recorded GitHub data. No GitHub
// account, repository mutation, provider CLI, or production daemon is involved.
func TestGitHubSupervisedCoordinatorCycle(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	project := r.project(map[string]any{"slug": "example", "name": "Example", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "supervised", "tracker_kind": "github", "tracker_ref": "example/repo"})
	coordinator := r.coordinator(alpha, project.ID)
	var brief struct {
		Brief string `json:"brief"`
	}
	r.do(http.MethodGet, "/v1/projects/example/brief", nil).json(t, &brief)
	if !strings.Contains(brief.Brief, "gh issue list --repo example/repo") || !strings.Contains(brief.Brief, "Taken by <handle>") {
		t.Fatal("GitHub work cycle missing from brief")
	}
	fixture, err := os.ReadFile("../../daemon/work/github/testdata/repository-open.json")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	reader, err := githubreader.New("example/repo", protocol.TrackerConfig{}, githubreader.Env{Now: func() time.Time { return now }, Query: func(_ context.Context, _ string, vars map[string]any, out any) error {
		if strings.Contains(vars["filter"].(string), "is:closed") {
			return remote.DecodeGraphQL([]byte(`{"data":{"search":{"nodes":[],"issueCount":0}}}`), nil, now, out)
		}
		return remote.DecodeGraphQL(fixture, nil, now, out)
	}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := reader.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	item := snapshot.Items[0]
	if item.ID != "#1" || !item.Ready {
		t.Fatal("no ready GitHub issue")
	}
	request := protocol.LabLaunch{Machine: "alpha", Provider: "claude", IssueRef: item.ID, Prompt: "Implement the issue in a worktree and report at milestones."}
	reply, err := alpha.launch(coordinator.LaneID, request)
	if err != nil || reply.Status != protocol.LabAwaitingApproval || reply.ApprovalID == "" {
		t.Fatalf("supervised launch: %+v %v", reply, err)
	}
	pending, err := r.st.ListWorkSessions(t.Context(), project.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, session := range pending {
		if session.Role == store.RoleWorker {
			t.Fatal("worker launched before owner approval")
		}
	}
	approved := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", map[string]string{"note": "Approved test issue"})
	if approved.status != http.StatusOK {
		t.Fatalf("approve: %d %s", approved.status, approved.body)
	}
	var result struct {
		LaneID string `json:"lane_id"`
	}
	approved.json(t, &result)
	worker, err := r.st.GetSession(t.Context(), result.LaneID)
	if err != nil || deref(worker.IssueRef) != "#1" || deref(worker.ApprovalID) != reply.ApprovalID {
		t.Fatalf("worker issue/approval lost: %+v %v", worker, err)
	}
	desired, err := alpha.client.Desired(t.Context(), alpha.epoch, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, launch := range desired.Launches {
		if launch.LaneID == worker.LaneID {
			found = true
			if launch.Worktree == nil || launch.Worktree.Branch != "lab/issue-1" || launch.TrackerKind != "github" {
				t.Fatalf("GitHub launch: %+v", launch)
			}
		}
	}
	if !found {
		t.Fatal("approved worker absent from desired state")
	}
	for _, state := range []string{protocol.WorkInProgress, protocol.WorkInReview, protocol.WorkDone} {
		if _, _, err := r.st.ReportProgress(t.Context(), worker.LaneID, store.Progress{Item: item.ID, State: state, Note: "Test cycle milestone"}); err != nil {
			t.Fatal(err)
		}
	}
	messages, err := r.st.ListOpenMessages(t.Context(), coordinator.LaneID)
	if err != nil || len(messages) == 0 || !strings.Contains(messages[len(messages)-1].Body, "approved") {
		t.Fatal("coordinator not told about approval")
	}
}
