package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gitlabreader "github.com/bkuberek/codeatc/internal/daemon/work/gitlab"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestGitLabSupervisedCycleStartsAWorkerInRealTmux(t *testing.T) {
	s := newMessagingScene(t, sceneOptions{launchWorkers: true})
	coordinator, _, _ := s.lanes()
	checkout, origin := filepath.Join(s.home.root, "checkout"), filepath.Join(s.home.root, "origin.git")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	gitRun := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), git, args...)
		cmd.Dir = s.home.root
		cmd.Env = []string{"HOME=" + s.home.root, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_AUTHOR_NAME=Example", "GIT_AUTHOR_EMAIL=user@example.com", "GIT_COMMITTER_NAME=Example", "GIT_COMMITTER_EMAIL=user@example.com"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("fixture Git failed: %v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	gitRun("init", "-q", "-b", "main", checkout)
	gitRun("-C", checkout, "commit", "--allow-empty", "-qm", "test: initial fixture")
	gitRun("clone", "--bare", "--quiet", checkout, origin)
	gitRun("-C", checkout, "remote", "add", "origin", origin)
	st, ctx := s.console.st, t.Context()
	maxWorkers := 3
	project, err := st.CreateProject(ctx, store.NewProject{Slug: "example", Name: "Example", Autonomy: store.AutonomySupervised, TrackerKind: "gitlab", TrackerRef: "example/repo", AllowedMachineIDs: []string{s.id}, MaxWorkers: &maxWorkers,
		Repositories: []store.NewRepository{{Slug: "repo", RepoURL: "https://gitlab.example.com/example/repo"}}}, ownerLogin)
	if err != nil {
		t.Fatal(err)
	}
	s.owner.do(http.MethodPost, "/v1/machines/"+s.id+"/allow-workers", map[string]bool{"allow_workers": true}, nil)
	if err := st.SetRepositoryCheckout(ctx, *project.HomeRepositoryID, s.id, checkout, ownerLogin); err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, s.console.dbURL, "UPDATE sessions SET project_id=$2, role='coordinator' WHERE lane_id=$1", coordinator, project.ID)
	opened, err := os.ReadFile("../daemon/work/gitlab/testdata/opened.json")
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
	snapshot, err := reader.Snapshot(ctx)
	if err != nil || !snapshot.Items[0].Ready {
		t.Fatal("ready GitLab fixture issue missing:", err)
	}
	issue := snapshot.Items[0].ID
	result := s.alphaCtl.run(s.env(), s.atc, "launch", "--json", "--machine", "omega", "--provider", "claude", "--issue", issue, "Implement the test GitLab issue")
	if result.status != 0 {
		t.Fatalf("coordinator CLI launch: %d %s", result.status, result.output)
	}
	var reply protocol.LabLaunchReply
	if err := json.Unmarshal([]byte(strings.TrimSpace(result.output)), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Status != protocol.LabAwaitingApproval || reply.ApprovalID == "" {
		t.Fatalf("no supervised approval: %+v", reply)
	}
	var approved struct {
		LaneID string `json:"lane_id"`
	}
	s.owner.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", map[string]string{"note": "Approve the fixture worker"}, &approved)
	var worker store.Session
	eventually(t, "the GitLab worker to start in real tmux", func() bool {
		worker, err = st.GetSession(ctx, approved.LaneID)
		return err == nil && worker.PID != nil && worker.TmuxTarget != nil && worker.WorktreePath != nil && worker.State != store.StatePending && worker.State != store.StateEnded
	})
	if worker.IssueRef == nil || *worker.IssueRef != issue || worker.CoordinatorLaneID == nil || *worker.CoordinatorLaneID != coordinator {
		t.Fatalf("worker lost GitLab context: %+v", worker)
	}
	if branch := gitRun("-C", *worker.WorktreePath, "branch", "--show-current"); branch != "lab/issue-1" {
		t.Fatal("wrong GitLab worktree branch:", branch)
	}
	for _, state := range []string{"in_progress", "in_review", "done"} {
		progress := s.alphaCtl.run(s.env(), s.atc, "progress", "--json", "--item", issue, "--state", state, "Fixture cycle milestone")
		if progress.status != 0 {
			t.Fatalf("coordinator progress: %d %s", progress.status, progress.output)
		}
	}
	recorded, err := st.GetSession(ctx, coordinator)
	if err != nil || recorded.WorkState == nil || *recorded.WorkState != "done" || recorded.IssueRef == nil || *recorded.IssueRef != issue {
		t.Fatal("real CLI progress was not recorded:", err)
	}
}
