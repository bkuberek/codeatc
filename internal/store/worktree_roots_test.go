package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMachineWorktreeRootsLoadsPathsOncePerList(t *testing.T) {
	count := 0
	clock := storetest.NewClock(t0)
	f := &fixture{Store: storetest.New(t, store.WithClock(clock.Now), store.WithQueryHook(func(context.Context, string, []any) { count++ })), clock: clock, ctx: context.Background()}
	alpha, example, _ := rootMachine(t, f)
	beta := f.reportHome(t, f.machine(t, "beta"), "/home/user")
	if err := f.SetRepositoryCheckout(f.ctx, *example.HomeRepositoryID, beta.ID, "/srv/src/repo", owner); err != nil {
		t.Fatal(err)
	}
	if _, err := f.CreateFolder(f.ctx, example.ID, store.NewFolder{Slug: "notes", Name: "Notes", Paths: map[string]string{alpha.ID: "/srv/notes"}}, owner); err != nil {
		t.Fatal(err)
	}
	settings, err := f.GetSettings(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	check := func(machines []store.Machine) int {
		t.Helper()
		count = 0
		roots, err := f.MachineWorktreeRoots(f.ctx, machines, settings)
		if err != nil {
			t.Fatal(err)
		}
		reads := count
		for _, m := range machines {
			want, err := f.MachineWorktreeRoot(f.ctx, m)
			if err != nil || roots[m.ID] != want {
				t.Fatalf("root of %s = %q, want %q (%v)", m.Name, roots[m.ID], want, err)
			}
		}
		return reads
	}
	one := check([]store.Machine{alpha})
	if two := check([]store.Machine{alpha, beta}); two != one {
		t.Fatalf("root reads: one machine %d, two machines %d", one, two)
	}
	for _, root := range []string{"/srv/notes", "/srv/src/repo/trees", "/home/user/development/example/repo/trees", "/srv/trees"} {
		alpha.WorktreeRoot, beta.WorktreeRoot = &root, &root
		check([]store.Machine{alpha, beta})
	}
}

func TestWorktreeRootSettings(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	home := "/home/user"
	m.HomeDir = &home
	s := store.DefaultSettings(false)
	if got := store.EffectiveWorktreeRoot(m, s); got != home+"/development/.worktrees" {
		t.Fatal(got)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingDefaultWorktreeRoot: "~/trees"}, owner, nil); err != nil {
		t.Fatal(err)
	}
	s, err := f.GetSettings(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := store.EffectiveWorktreeRoot(m, s); got != home+"/trees" {
		t.Fatal(got)
	}
	root := "/srv/worktrees"
	updated, err := f.SetWorktreeRoot(f.ctx, m.ID, &root, owner)
	if err != nil {
		t.Fatal(err)
	}
	if updated.DesiredRev <= m.DesiredRev {
		t.Fatal("desired revision did not advance")
	}
	if got := store.EffectiveWorktreeRoot(updated, s); got != root {
		t.Fatal(got)
	}
	updated, err = f.SetWorktreeRoot(f.ctx, m.ID, nil, owner)
	if err != nil || updated.WorktreeRoot != nil {
		t.Fatalf("reset: %+v %v", updated, err)
	}
	for _, bad := range []string{"/", "~/../trees", "/srv//trees"} {
		if _, err := f.SetWorktreeRoot(f.ctx, m.ID, &bad, owner); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// rootMachine is alpha with the home /home/user, where the project example has the repository example/repo at its
// default checkout /home/user/development/example/repo, and the project other example/other beside it.
func rootMachine(t *testing.T, f *fixture) (store.Machine, store.Project, store.Project) {
	t.Helper()
	m := f.reportHome(t, f.machine(t, "alpha"), "/home/user")
	projects := make([]store.Project, 0, 2)
	for _, repo := range []string{"repo", "other"} {
		slug := map[string]string{"repo": "example", "other": "other"}[repo]
		p, err := f.CreateProject(f.ctx, store.NewProject{Slug: slug, Name: slug, Repositories: []store.NewRepository{
			{Slug: repo, RepoURL: "https://github.com/example/" + repo},
		}}, owner)
		if err != nil {
			t.Fatal(err)
		}
		projects = append(projects, p)
	}
	if got := f.checkoutOn(t, f.homeRepository(t, projects[0]), m); got != "/home/user/development/example/repo" {
		t.Fatalf("checkout of example = %s", got)
	}
	return m, projects[0], projects[1]
}

func (f *fixture) homeRepository(t *testing.T, p store.Project) store.Repository {
	t.Helper()
	r, err := f.HomeRepository(f.ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// refusesRoot checks that an override of root is refused on m with the rule, and that the machine keeps its root.
func (f *fixture) refusesRoot(t *testing.T, m store.Machine, root, rule string) {
	t.Helper()
	before, err := f.MachineWorktreeRoot(f.ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.SetWorktreeRoot(f.ctx, m.ID, &root, owner)
	if !errors.Is(err, store.ErrInvalid) || !strings.Contains(err.Error(), rule) {
		t.Fatalf("worktree root %s = %v, want ErrInvalid naming %q", root, err, rule)
	}
	m, err = f.GetMachine(f.ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after, err := f.MachineWorktreeRoot(f.ctx, m); err != nil || after != before {
		t.Fatalf("root after the refusal = %q, %v, want %q", after, err, before)
	}
}

func TestWorktreeRootIsNotACheckout(t *testing.T) {
	f := newFixture(t)
	m, _, _ := rootMachine(t, f)
	f.refusesRoot(t, m, "~/development/example/repo", "the checkout /home/user/development/example/repo of example/repo")
	f.refusesRoot(t, m, "/home/user/development/example/other", "the checkout /home/user/development/example/other of other/other")
}

func TestWorktreeRootHoldsNoCheckout(t *testing.T) {
	f := newFixture(t)
	m, _, _ := rootMachine(t, f)
	for _, root := range []string{"~/development", "~/development/example", "/home/user/development"} {
		f.refusesRoot(t, m, root, "the checkout /home/user/development/example/")
	}
	for _, root := range []string{"~/development/.worktrees", "~/development/examples", "/srv/trees"} {
		if _, err := f.SetWorktreeRoot(f.ctx, m.ID, &root, owner); err != nil {
			t.Errorf("%s refused: %v", root, err)
		}
	}
}

func TestWorktreeRootLiesInsideNoCheckout(t *testing.T) {
	f := newFixture(t)
	m, example, _ := rootMachine(t, f)
	f.refusesRoot(t, m, "~/development/example/repo/.worktrees", "the checkout /home/user/development/example/repo of example/repo")
	// A machine's own checkout path counts as the project path does.
	if err := f.SetRepositoryCheckout(f.ctx, f.homeRepository(t, example).ID, m.ID, "/srv/src/repo", owner); err != nil {
		t.Fatal(err)
	}
	f.refusesRoot(t, m, "/srv/src/repo/trees", "the checkout /srv/src/repo of example/repo")
	root := "/home/user/development/example/repo/.worktrees"
	if _, err := f.SetWorktreeRoot(f.ctx, m.ID, &root, owner); err != nil {
		t.Errorf("the project path no longer applies on alpha, yet %s is refused: %v", root, err)
	}
}

func TestWorktreeRootOverlapsNoFolder(t *testing.T) {
	f := newFixture(t)
	m, example, _ := rootMachine(t, f)
	if _, err := f.CreateFolder(f.ctx, example.ID, store.NewFolder{Slug: "notes", Name: "Notes", Paths: map[string]string{m.ID: "/srv/notes"}}, owner); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{"/srv/notes", "/srv/notes/trees", "/srv"} {
		f.refusesRoot(t, m, root, "the folder path /srv/notes of example/notes")
	}
	// A folder saved after the root holds it: the root stops applying, and says why.
	root := "/data/trees"
	if _, err := f.SetWorktreeRoot(f.ctx, m.ID, &root, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := f.CreateFolder(f.ctx, example.ID, store.NewFolder{Slug: "data", Name: "Data", Paths: map[string]string{m.ID: "/data"}}, owner); err != nil {
		t.Fatal(err)
	}
	m, err := f.GetMachine(f.ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, why, err := f.ResolveWorktreeRoot(f.ctx, m)
	if err != nil || got != "" || !strings.Contains(why, "the folder path /data of example/data") {
		t.Fatalf("root under a later folder = %q (%s), %v", got, why, err)
	}
}

func TestWorktreeRootIsNotTheHomeOrAboveIt(t *testing.T) {
	f := newFixture(t)
	m, _, _ := rootMachine(t, f)
	f.refusesRoot(t, m, "/home", "the home directory or a directory that holds it")
	f.refusesRoot(t, m, "/home/user", "the home directory")
	f.refusesRoot(t, m, "~/.ssh/trees", "~/.ssh")
	if got := store.EffectiveWorktreeRoot(store.Machine{HomeDir: ptr("/home/user"), WorktreeRoot: ptr("/home")}, store.DefaultSettings(false)); got != "" {
		t.Errorf("the effective root of a machine below its root = %q", got)
	}
}

func TestDefaultWorktreeRootIsCheckedOnEveryMachineThatInheritsIt(t *testing.T) {
	f := newFixture(t)
	alpha, example, other := rootMachine(t, f)
	// alpha keeps both repositories below its home, and beta away from its own.
	beta := f.reportHome(t, f.machine(t, "beta"), "/home/user")
	for _, p := range []store.Project{example, other} {
		r := f.homeRepository(t, p)
		if err := f.SetRepositoryCheckout(f.ctx, r.ID, alpha.ID, "/home/user/development/example/"+r.Slug, owner); err != nil {
			t.Fatal(err)
		}
		if err := f.SetRepositoryCheckout(f.ctx, r.ID, beta.ID, "/srv/beta/"+r.Slug, owner); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingDefaultWorktreeRoot: "~/development"}, owner, nil); !errors.Is(err, store.ErrInvalid) ||
		!strings.Contains(err.Error(), "default_worktree_root /home/user/development on alpha") {
		t.Fatalf("a default that holds alpha's checkouts = %v", err)
	}
	// A machine with its own root does not inherit the default, so the default is not checked there.
	own := "/srv/alpha"
	if _, err := f.SetWorktreeRoot(f.ctx, alpha.ID, &own, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingDefaultWorktreeRoot: "~/development"}, owner, nil); err != nil {
		t.Fatalf("a default that only beta inherits = %v", err)
	}
	if root, err := f.MachineWorktreeRoot(f.ctx, beta); err != nil || root != "/home/user/development" {
		t.Fatalf("beta's root = %q, %v", root, err)
	}
	// Making alpha inherit it again is refused, and alpha keeps its own root.
	if _, err := f.SetWorktreeRoot(f.ctx, alpha.ID, nil, owner); !errors.Is(err, store.ErrInvalid) ||
		!strings.Contains(err.Error(), "default_worktree_root /home/user/development on alpha") {
		t.Fatalf("alpha inheriting a refused default = %v", err)
	}
	if m, err := f.GetMachine(f.ctx, alpha.ID); err != nil || m.WorktreeRoot == nil || *m.WorktreeRoot != own {
		t.Fatalf("alpha's override = %+v, %v", m.WorktreeRoot, err)
	}
}

func TestWorktreeRootThatAHomeChangeRefusesStopsApplying(t *testing.T) {
	f := newFixture(t)
	m, _, _ := rootMachine(t, f)
	root := "/srv/work"
	m, err := f.SetWorktreeRoot(f.ctx, m.ID, &root, owner)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.MachineWorktreeRoot(f.ctx, m); err != nil || got != root {
		t.Fatalf("root = %q, %v", got, err)
	}
	rev := f.rev(t, m.ID)
	m = f.reportHome(t, m, "/srv/work/user")
	got, why, err := f.ResolveWorktreeRoot(f.ctx, m)
	if err != nil || got != "" || why != "the home directory or a directory that holds it" {
		t.Fatalf("root after the home moved below it = %q (%s), %v", got, why, err)
	}
	if f.rev(t, m.ID) <= rev {
		t.Error("the home change left the machine's desired revision where it was")
	}
	// A home-relative default refused by a checkout the new home places below it stops applying too.
	if _, err := f.SetWorktreeRoot(f.ctx, m.ID, nil, owner); err != nil {
		t.Fatal(err)
	}
	m, err = f.GetMachine(f.ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.MachineWorktreeRoot(f.ctx, m); err != nil || got != "/srv/work/user/development/.worktrees" {
		t.Fatalf("default root = %q, %v", got, err)
	}
	example, err := f.GetProjectBySlug(f.ctx, "example")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.SetRepositoryCheckoutPath(f.ctx, f.homeRepository(t, example).ID, "/data/user/development", owner); err != nil {
		t.Fatal(err)
	}
	m = f.reportHome(t, m, "/data/user")
	got, why, err = f.ResolveWorktreeRoot(f.ctx, m)
	if err != nil || got != "" || !strings.Contains(why, "the checkout /data/user/development of example/repo") {
		t.Fatalf("default root below a checkout after the home moved = %q (%s), %v", got, why, err)
	}
}

// Two projects list the repository example/repo. A lane of other keeps its worktree path when discovery reports it
// as example's: the path belongs to the project its launch item names.
func TestPersistedWorktreePathsFollowTheLaunchProject(t *testing.T) {
	f := newFixture(t)
	m := f.reportHome(t, f.machine(t, "alpha"), "/home/user")
	var projects []store.Project
	for _, slug := range []string{"example", "other"} {
		p, err := f.CreateProject(f.ctx, store.NewProject{Slug: slug, Name: slug, Repositories: []store.NewRepository{
			{Slug: "repo", RepoURL: "https://github.com/example/repo"},
		}}, owner)
		if err != nil {
			t.Fatal(err)
		}
		projects = append(projects, p)
	}
	example, other := projects[0], projects[1]
	path := "/home/user/development/.worktrees/other/repo/01LANE"
	spec, err := json.Marshal(map[string]any{"project": map[string]any{"id": other.ID, "slug": other.Slug}, "worktree": map[string]any{"path": path}})
	if err != nil {
		t.Fatal(err)
	}
	s, created, err := f.CreateLaunch(f.ctx, store.LaunchRequest{
		LaunchID: f.NewID(), MachineID: m.ID, ProjectID: other.ID, Provider: store.ProviderCodex, Role: store.RoleWorker,
		Spec: spec, RequestedBy: store.OwnerActor(owner),
	})
	if err != nil || !created {
		t.Fatalf("launch: %v %v", created, err)
	}
	if got, err := f.PersistedWorktreePaths(f.ctx, other.ID, m.ID); err != nil || len(got) != 0 {
		t.Fatalf("paths before atcd reported the worktree = %v, %v", got, err)
	}
	if _, _, err := f.ApplyLaunchStarted(f.ctx, store.LaunchStarted{LaunchID: *s.LaunchID, PID: 4100, ProcessStartedAt: f.ms(),
		TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxConsole: true, TmuxTarget: "atc-x:@1.%1", WorktreePath: path, CWD: path}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.UpdateSession(f.ctx, s.LaneID, store.SessionUpdate{ProjectID: &example.ID}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		project store.Project
		want    []string
	}{{example, []string{}}, {other, []string{path}}} {
		got, err := f.PersistedWorktreePaths(f.ctx, c.project.ID, m.ID)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("paths of %s = %v, %v, want %v", c.project.Slug, got, err, c.want)
		}
	}
}
