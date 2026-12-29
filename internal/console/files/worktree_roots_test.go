package files_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Two projects list one repository. When discovery reports a lane of other as example's, the resolver still finds the
// lane's worktree among other's directories only.
func TestTheResolverFindsAPersistedLaneInItsLaunchProject(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha", protocol.FeatureFolders, protocol.FeatureFiles)
	var projects []store.Project
	for _, slug := range []string{"example", "other"} {
		p, err := r.st.CreateProject(t.Context(), store.NewProject{Slug: slug, Name: slug, Repositories: []store.NewRepository{{Slug: "repo", RepoURL: "https://github.com/example/repo"}}}, ownerLogin)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.st.SetRepositoryCheckout(t.Context(), *p.HomeRepositoryID, m.id, "/srv/src/repo", ownerLogin); err != nil {
			t.Fatal(err)
		}
		projects = append(projects, p)
	}
	example, other := projects[0], projects[1]
	root := "/srv/new"
	if _, err := r.st.SetWorktreeRoot(t.Context(), m.id, &root, ownerLogin); err != nil {
		t.Fatal(err)
	}
	worktree := "/srv/old/other/repo/01LANE"
	spec, err := json.Marshal(map[string]any{"project": map[string]any{"id": other.ID, "slug": other.Slug, "repository": "repo"}, "worktree": map[string]any{"path": worktree}})
	if err != nil {
		t.Fatal(err)
	}
	s, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{LaunchID: protocol.NewULID(), MachineID: m.id, ProjectID: other.ID,
		Provider: store.ProviderCodex, Role: store.RoleWorker, Spec: spec, RequestedBy: store.OwnerActor(ownerLogin)})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.st.ApplyLaunchStarted(t.Context(), store.LaunchStarted{LaunchID: *s.LaunchID, PID: 8300, ProcessStartedAt: 1,
		TmuxSocket: "/tmp/tmux-1000/example", TmuxConsole: true, TmuxTarget: "example:@1.%1", WorktreePath: worktree, CWD: worktree}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.UpdateSession(t.Context(), s.LaneID, store.SessionUpdate{ProjectID: &example.ID}); err != nil {
		t.Fatal(err)
	}
	resolve := func(project string) (int, string) {
		status, body, _ := r.do(http.MethodGet, "/v1/files/resolve?"+q(map[string]string{"machine": "alpha", "project": project, "path": worktree + "/notes.md"}), nil)
		return status, body
	}
	if status, body := resolve("example"); status != http.StatusNotFound {
		t.Errorf("other's lane among example's files = %d %s", status, body)
	}
	status, body := resolve("other")
	var got struct {
		Project, Root, Worktree, Path string
	}
	if status != http.StatusOK || json.Unmarshal([]byte(body), &got) != nil || got.Project != "other" || got.Root != "repo" || got.Worktree != "01LANE" || got.Path != "notes.md" {
		t.Errorf("other's lane among its files = %d %s", status, body)
	}
}
