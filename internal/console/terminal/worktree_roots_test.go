package terminal_test

import (
	"encoding/json"
	"path"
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
