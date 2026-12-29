package terminal_test

import (
	"encoding/json"
	"net/http"
	"path"
	"slices"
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

// sharedProjects are example and other, which both list example/repo, as the owner may set up two projects in one
// repository; with the default layout, each has the checkout /home/user/development/example/repo.
func sharedProjects(t *testing.T, e *env) (store.Project, store.Project) {
	t.Helper()
	var out []store.Project
	for _, slug := range []string{"example", "other"} {
		p, err := e.st.CreateProject(e.ctx(), store.NewProject{Slug: slug, Name: slug, Repositories: []store.NewRepository{{Slug: "repo", RepoURL: "https://github.com/example/repo"}}}, ownerLogin)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out[0], out[1]
}

// startedWorktreeLane launches a worker of the project in a worktree on the machine, as the console places it, and
// reports it started there; it returns the lane and its worktree path.
func startedWorktreeLane(t *testing.T, e *env, m *machine, p store.Project, pid int) (string, string) {
	t.Helper()
	request, err := e.mod.Prepare(e.ctx(), terminal.LaunchRequest{LaunchID: protocol.NewULID(), Machine: m.id, Project: p.ID, Provider: protocol.ProviderCodex, Mode: protocol.ModeWorktree}, store.OwnerActor(ownerLogin))
	if err != nil {
		t.Fatal(err)
	}
	var item protocol.LaunchItem
	if err := json.Unmarshal(request.Spec, &item); err != nil {
		t.Fatal(err)
	}
	session, _, err := e.st.CreateLaunch(e.ctx(), request)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.st.ApplyLaunchStarted(e.ctx(), store.LaunchStarted{LaunchID: *session.LaunchID, PID: pid, ProcessStartedAt: 1, TmuxSocket: "/tmp/tmux-1000/example", TmuxConsole: true, TmuxTarget: "example:@1.%1", WorktreePath: item.Worktree.Path, CWD: item.Worktree.Path}); err != nil {
		t.Fatal(err)
	}
	return session.LaneID, item.Worktree.Path
}

// worktreePathsOf is the worktree_paths desired state gives the project.
func worktreePathsOf(d protocol.DesiredState, projectID string) []string {
	for _, p := range d.Projects {
		if p.ID == projectID {
			return p.WorktreePaths
		}
	}
	return nil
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
	if got := m.desired().WorktreeRoot; got == nil || *got != "/home/user/development/.worktrees" {
		t.Fatalf("worktree root of desired state = %v", got)
	}
}

// A root that a home change makes refused stops applying: desired state names no root, a worktree launch is refused
// with the reason, and a coordinator may name nothing below the project's directory there.
func TestRefusedWorktreeRootIsSentAsNone(t *testing.T) {
	e := newEnv(t)
	m := e.join("alpha", "/home/user")
	m.openSession([]string{protocol.FeatureLaunchOptions})
	m.heartbeat()
	p, err := e.st.CreateProject(e.ctx(), store.NewProject{Slug: "demo", Name: "Demo", Repositories: []store.NewRepository{{Slug: "demo", RepoURL: "https://github.com/example/repo"}}}, ownerLogin)
	if err != nil {
		t.Fatal(err)
	}
	root := "/srv/work"
	if _, err := e.st.SetWorktreeRoot(e.ctx(), m.id, &root, ownerLogin); err != nil {
		t.Fatal(err)
	}
	if got := m.desired().WorktreeRoot; got == nil || *got != root {
		t.Fatalf("worktree root of desired state = %v", got)
	}
	m.home = "/srv/work/user"
	m.heartbeat()
	if got := m.desired().WorktreeRoot; got == nil || *got != "" {
		t.Fatalf("worktree root of desired state once the home lies below it = %v, want none", got)
	}
	_, err = e.mod.Prepare(e.ctx(), terminal.LaunchRequest{LaunchID: protocol.NewULID(), Machine: m.id, Project: p.ID, Provider: protocol.ProviderCodex, Mode: protocol.ModeWorktree}, store.OwnerActor(ownerLogin))
	if err == nil || !strings.Contains(err.Error(), "the home directory or a directory that holds it") {
		t.Fatalf("worktree launch below a refused root = %v", err)
	}
	machine, err := e.st.GetMachine(e.ctx(), m.id)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.mod.CheckOptions(e.ctx(), protocol.LaunchOptions{AddDirs: []string{root + "/demo/lane"}}, protocol.ProviderCodex, machine, p, true); err == nil {
		t.Fatal("a coordinator may name the project's directory below a refused root")
	}
}

// Two projects list one repository. When discovery reports a lane of other as example's, the lane's worktree stays
// other's: example's coordinator may not name it, and neither its registry nor its Files reach it.
func TestPersistedLanePathStaysWithItsLaunchProject(t *testing.T) {
	e := newEnv(t)
	m := e.join("alpha", "/home/user")
	m.openSession([]string{protocol.FeatureLaunchOptions})
	m.heartbeat()
	example, other := sharedProjects(t, e)
	lane, worktree := startedWorktreeLane(t, e, m, other, 8200)
	// The lane is outside both projects' directories once the root moves.
	root := "/srv/new"
	machine, err := e.st.SetWorktreeRoot(e.ctx(), m.id, &root, ownerLogin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.UpdateSession(e.ctx(), lane, store.SessionUpdate{ProjectID: &example.ID}); err != nil {
		t.Fatal(err)
	}
	options := protocol.LaunchOptions{AddDirs: []string{worktree}}
	if err := e.mod.CheckOptions(e.ctx(), options, protocol.ProviderCodex, machine, example, true); !protocol.IsCode(err, protocol.CodeForbidden) {
		t.Fatalf("example's coordinator naming other's lane = %v", err)
	}
	if err := e.mod.CheckOptions(e.ctx(), options, protocol.ProviderCodex, machine, other, true); err != nil {
		t.Fatalf("other's coordinator naming its own lane = %v", err)
	}
	d := m.desired()
	if got := worktreePathsOf(d, example.ID); slices.Contains(got, worktree) {
		t.Errorf("example's registry holds other's lane: %v", got)
	}
	if got := worktreePathsOf(d, other.ID); !slices.Equal(got, []string{worktree}) {
		t.Errorf("other's registry = %v, want its lane %s", got, worktree)
	}
}

func TestRelaunchUsesLaunchProjectAfterSessionProjectDrift(t *testing.T) {
	e := newEnv(t)
	m := e.join("alpha", "/home/user")
	m.openSession([]string{protocol.FeatureLaunchOptions})
	m.heartbeat()
	example, other := sharedProjects(t, e)
	lane, _ := startedWorktreeLane(t, e, m, other, 8300)
	if _, err := e.st.UpdateSession(e.ctx(), lane, store.SessionUpdate{ProjectID: &example.ID}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.st.EndSession(e.ctx(), lane, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	prepared, err := e.mod.PrepareRelaunch(e.ctx(), lane, terminal.RelaunchRequest{}, store.OwnerActor(ownerLogin))
	if err != nil {
		t.Fatal(err)
	}
	var item struct{ protocol.LaunchItem }
	if err := json.Unmarshal(prepared.Relaunch.Spec, &item); err != nil {
		t.Fatal(err)
	}
	if item.Project.ID != other.ID {
		t.Fatalf("relaunch project = %s, want %s", item.Project.ID, other.ID)
	}
	relaunched, err := e.st.RelaunchSession(e.ctx(), prepared.Relaunch)
	if err != nil {
		t.Fatal(err)
	}
	if relaunched.ProjectID == nil || *relaunched.ProjectID != other.ID {
		t.Fatalf("membership not restored: %+v", relaunched.ProjectID)
	}

}
