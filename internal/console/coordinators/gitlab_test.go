package coordinators_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gitlabreader "github.com/bkuberek/codeatc/internal/daemon/work/gitlab"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// This cycle uses a disposable console project and recorded GitLab data. No GitLab
// account, repository mutation, provider CLI, or production daemon is involved.
func TestGitLabSupervisedCoordinatorCycle(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	project := r.project(map[string]any{"slug": "example", "name": "Example", "repositories": []map[string]any{{"repo_url": "https://gitlab.example.com/example/repo"}}, "autonomy": "supervised", "tracker_kind": "gitlab", "tracker_ref": "example/repo"})
	coordinator := r.coordinator(alpha, project.ID)
	var brief struct {
		Brief string `json:"brief"`
	}
	r.do(http.MethodGet, "/v1/projects/example/brief", nil).json(t, &brief)
	if !strings.Contains(brief.Brief, "Read open issues in example/repo") || !strings.Contains(brief.Brief, "Taken by <handle>") {
		t.Fatal("GitLab work cycle missing from brief")
	}
	opened, err := os.ReadFile("../../daemon/work/gitlab/testdata/opened.json")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "GET" {
			t.Error("reader attempted a write")
		}
		if req.URL.Query().Get("state") == "closed" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		_, _ = w.Write(opened)
	}))
	t.Cleanup(server.Close)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(dir, "gitlab.toml")
	base := server.URL + "/api/v4"
	if err := os.WriteFile(filename, []byte(fmt.Sprintf("kind = %q\nurl = %q\ntoken = %q\n", "gitlab", base, "fixture-token")), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	reader, err := gitlabreader.New("example/repo", protocol.TrackerConfig{URL: base, TokenFile: filename}, gitlabreader.Env{HTTP: server.Client(), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := reader.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	item := snapshot.Items[0]
	if item.ID != "#1" || !item.Ready {
		t.Fatal("no ready GitLab issue")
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
			if launch.Worktree == nil || launch.Worktree.Branch != "lab/issue-1" || launch.TrackerKind != "gitlab" {
				t.Fatalf("GitLab launch: %+v", launch)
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
