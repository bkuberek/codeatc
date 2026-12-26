package console_test

import (
	"encoding/json"
	"testing"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A session's repository is the one its launch ran in. A directory launch that named no repository is in the
// project's repository whose checkout on its machine holds its directory, the deepest one, or in none; a launch that
// named a repository, and every worktree and checkout launch, keep the one of their launch.
func TestTheRepositoryOfASessionLaunchedInADirectory(t *testing.T) {
	h := newHarness(t)
	o := h.owner()
	alpha, beta := h.joined("alpha"), h.joined("beta")
	alpha.mustBeat(report(), nil) // home /home/user
	beta.mustBeat(report(), nil)
	p, err := h.st.CreateProject(h.ctx(), store.NewProject{Slug: "widget", Name: "Widget", Repositories: []store.NewRepository{
		{Slug: "widget-workspace", RepoURL: "git@github.com:example/widget-workspace.git"},
		{Slug: "widget", RepoURL: "git@github.com:example/widget.git"},
		{Slug: "api", RepoURL: "git@github.com:example/widget-api.git"},
	}}, ownerLogin)
	if err != nil {
		t.Fatal(err)
	}
	// beta is the coordinator machine, with no row of its own: the layout every other machine follows is the URL's
	// default, whatever alpha's first launches pin (data-model.md, "Checkout paths").
	if _, err := h.st.UpdateProject(h.ctx(), p.ID, store.ProjectUpdate{CoordinatorMachineID: &beta.machineID}, ownerLogin); err != nil {
		t.Fatal(err)
	}
	const workspace = "/home/user/development/example/widget-workspace"
	nested := workspace + "/development/widget"
	repos, err := h.st.ListRepositories(h.ctx(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range repos {
		if r.Slug == "widget" {
			if err := h.st.SetRepositoryCheckout(h.ctx(), r.ID, alpha.machineID, nested, ownerLogin); err != nil {
				t.Fatal(err)
			}
		}
	}

	launch := func(d *daemon, item protocol.LaunchItem) string {
		t.Helper()
		item.Provider, item.Role, item.PermissionMode, item.RequestedAt, item.ExpiresAt = "claude", protocol.RoleWorker, "default", h.nowMs(), h.nowMs()+600_000
		item.Project.ID, item.Project.Slug, item.Project.DefaultBranch = p.ID, p.Slug, "main"
		if item.Project.CheckoutPath == "" {
			item.Project.CheckoutPath = workspace
		}
		raw, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		s, _, err := h.st.CreateLaunch(h.ctx(), store.LaunchRequest{
			LaunchID: h.st.NewID(), MachineID: d.machineID, ProjectID: p.ID, Provider: "claude", Role: store.RoleWorker,
			Spec: raw, RequestedBy: store.OwnerActor(ownerLogin), Mode: item.Mode,
		})
		if err != nil {
			t.Fatal(err)
		}
		return s.LaneID
	}
	directory := func(d *daemon, repository, dir string) string {
		return launch(d, protocol.LaunchItem{Mode: protocol.ModeDirectory, Directory: dir, Project: protocol.ProjectRef{Repository: repository}})
	}
	want := map[string]string{
		// A directory launch that named none took the home repository.
		directory(alpha, "widget-workspace", nested+"/src"):            "widget",
		directory(alpha, "widget-workspace", nested):                   "widget",
		directory(alpha, "widget-workspace", workspace+"/docs"):        "widget-workspace",
		directory(alpha, "widget-workspace", workspace):                "widget-workspace",
		directory(alpha, "widget-workspace", workspace+"-old/scratch"): "",
		directory(alpha, "widget-workspace", "/srv/elsewhere/scratch"): "",
		// The checkout of widget on beta is the default path, beside the workspace, so the workspace holds the
		// directory there.
		directory(beta, "widget-workspace", nested+"/src"):                           "widget-workspace",
		directory(beta, "widget-workspace", "/home/user/development/example/widget"): "widget",
		// A launch that named another repository keeps it, wherever its directory is.
		directory(alpha, "api", nested+"/src"):            "api",
		directory(alpha, "api", "/srv/elsewhere/scratch"): "api",
		// Worktree and checkout launches keep the repository of their launch.
		launch(alpha, protocol.LaunchItem{Mode: protocol.ModeWorktree, Project: protocol.ProjectRef{Repository: "widget-workspace"},
			Worktree: &protocol.WorktreeSpec{Path: nested + "/wt", Branch: "lab/x", BaseRef: "origin/main"}}): "widget-workspace",
		launch(alpha, protocol.LaunchItem{Mode: protocol.ModeCheckout, Project: protocol.ProjectRef{Repository: "api"}}): "api",
		launch(alpha, protocol.LaunchItem{Mode: protocol.ModeCheckout}):                                                  "widget",
	}

	var list struct {
		Sessions []console.SessionView `json:"sessions"`
	}
	o.get("/v1/sessions?limit=1000").json(t, &list)
	if len(list.Sessions) != len(want) {
		t.Fatalf("%d sessions, want %d", len(list.Sessions), len(want))
	}
	for _, s := range list.Sessions {
		if s.Repository != want[s.LaneID] {
			t.Errorf("lane %s in %s: repository %q, want %q", s.LaneID, deref(s.CWD), s.Repository, want[s.LaneID])
		}
		var one struct {
			Session json.RawMessage `json:"session"`
		}
		o.get("/v1/sessions/"+s.LaneID).json(t, &one)
		got, named := jsonFieldOK(t, one.Session, "repository")
		if wantRepo := want[s.LaneID]; (wantRepo == "" && named) || (wantRepo != "" && got != wantRepo) {
			t.Errorf("detail of lane %s: repository %v, want %q", s.LaneID, got, wantRepo)
		}
	}
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
