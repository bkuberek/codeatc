package terminal_test

import (
	"encoding/json"
	"net/http"
	"path"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestConfiguredWorktreeRootKeepsOnlyPersistedOldLaneScope(t *testing.T) {
	e := newEnv(t)
	m := e.join("alpha", "/home/user")
	m.openSession([]string{protocol.FeatureLaunchOptions})
	m.heartbeat()
	p, err := e.st.CreateProject(e.ctx(), store.NewProject{Slug: "demo", Name: "Demo", Repositories: []store.NewRepository{{Slug: "demo", RepoURL: "https://github.com/example/repo"}}}, ownerLogin)
	if err != nil {
		t.Fatal(err)
	}
	root := "/srv/old"
	_, err = e.st.SetWorktreeRoot(e.ctx(), m.id, &root, ownerLogin)
	if err != nil {
		t.Fatal(err)
	}
	request, err := e.mod.Prepare(e.ctx(), terminal.LaunchRequest{LaunchID: protocol.NewULID(), Machine: m.id, Project: p.ID, Provider: protocol.ProviderCodex, Mode: protocol.ModeWorktree}, store.OwnerActor(ownerLogin))
	if err != nil {
		t.Fatal(err)
	}
	var item protocol.LaunchItem
	if err := json.Unmarshal(request.Spec, &item); err != nil {
		t.Fatal(err)
	}
	if item.Worktree == nil || !protocol.Holds(root+"/demo/demo", item.Worktree.Path) {
		t.Fatalf("worktree = %+v", item.Worktree)
	}
	session, _, err := e.st.CreateLaunch(e.ctx(), request)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = e.st.ApplyLaunchStarted(e.ctx(), store.LaunchStarted{LaunchID: *session.LaunchID, PID: 8100, ProcessStartedAt: 1, TmuxSocket: "/tmp/tmux-1000/example", TmuxConsole: true, TmuxTarget: "example:@1.%1", WorktreePath: item.Worktree.Path, CWD: item.Worktree.Path})
	if err != nil {
		t.Fatal(err)
	}
	root = "/srv/new"
	machine, err := e.st.SetWorktreeRoot(e.ctx(), m.id, &root, ownerLogin)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{item.Worktree.Path, root + "/demo/new-lane"} {
		if err := e.mod.CheckOptions(e.ctx(), protocol.LaunchOptions{AddDirs: []string{dir}}, protocol.ProviderCodex, machine, p, true); err != nil {
			t.Fatalf("refused %s: %v", dir, err)
		}
	}
	for _, dir := range []string{path.Dir(item.Worktree.Path), path.Join(path.Dir(item.Worktree.Path), "sibling")} {
		if err := e.mod.CheckOptions(e.ctx(), protocol.LaunchOptions{AddDirs: []string{dir}}, protocol.ProviderCodex, machine, p, true); err == nil {
			t.Fatalf("accepted %s", dir)
		}
	}
}

// A worktree root that holds checkouts, or lies inside one, is refused through the owner's routes, so a coordinator
// never reaches another project's checkout below its project's directory and no worktree lands inside a checkout.
func TestWorktreeRootThatOverlapsACheckoutIsRefused(t *testing.T) {
	e := newEnv(t)
	m := e.join("alpha", "/home/user")
	for _, slug := range []string{"repo", "other"} {
		if _, err := e.st.CreateProject(e.ctx(), store.NewProject{Slug: map[string]string{"repo": "example", "other": "other"}[slug], Name: slug,
			Repositories: []store.NewRepository{{Slug: slug, RepoURL: "https://github.com/example/" + slug}}}, ownerLogin); err != nil {
			t.Fatal(err)
		}
	}
	owner := e.owner()
	r := owner.do(http.MethodPatch, "/v1/settings", map[string]any{"default_worktree_root": "~/development"})
	if r.StatusCode != http.StatusBadRequest || !strings.Contains(string(r.Body), "/home/user/development/example/") {
		t.Fatalf("a default root that holds the checkouts = %d %s", r.StatusCode, r.Body)
	}
	r = owner.do(http.MethodPut, "/v1/machines/"+m.id+"/worktree-root", map[string]any{"worktree_root": "~/development/example/repo/.worktrees"})
	if r.StatusCode != http.StatusBadRequest || !strings.Contains(string(r.Body), "the checkout /home/user/development/example/repo of example/repo") {
		t.Fatalf("a root inside a checkout = %d %s", r.StatusCode, r.Body)
	}
	if got := m.desired().WorktreeRoot; got != "/home/user/development/.worktrees" {
		t.Fatalf("worktree root of desired state = %v", got)
	}
}
