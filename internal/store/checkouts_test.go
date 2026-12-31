package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestValidateCheckoutPath(t *testing.T) {
	for _, ok := range []string{"~/development/example/acme", "~/src/acme", "/srv/src/acme", "/home/user/development/acme"} {
		if err := store.ValidateCheckoutPath(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", "/", "~", "~/", "relative/acme", "~user/acme", "~/development//acme", "~/development/acme/", "~/./acme",
		"/srv/../etc", "~/development/.worktrees", "~/development/.worktrees/acme/docs/01J", "/srv/a\nb",
		"/home/user/development/.worktrees", "/Users/user/development/.worktrees/acme/docs",
		"/" + strings.Repeat("a", store.MaxCheckoutPathBytes),
	} {
		if err := store.ValidateCheckoutPath(bad); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("%q = %v, want ErrInvalid", bad, err)
		}
	}
}

func TestHomeRelativeAndExpand(t *testing.T) {
	for _, c := range []struct{ path, home, want string }{
		{"/home/user/development/acme", "/home/user", "~/development/acme"},
		{"/Users/user/development/acme/docs", "/Users/user", "~/development/acme/docs"},
		{"/srv/src/acme", "/home/user", "/srv/src/acme"},
		{"/srv/username/acme", "/srv/user", "/srv/username/acme"}, // not below /srv/user
		{"/home/user", "/home/user", "/home/user"},                // the home itself
		{"/home/user/development/acme", "", "/home/user/development/acme"},
	} {
		if got := store.HomeRelative(c.path, c.home); got != c.want {
			t.Errorf("HomeRelative(%q, %q) = %q, want %q", c.path, c.home, got, c.want)
		}
	}
	for _, c := range []struct {
		path, home, want string
		ok               bool
	}{
		{"~/development/acme", "/home/user", "/home/user/development/acme", true},
		{"~/development/acme", "/Users/user", "/Users/user/development/acme", true},
		{"/srv/src/acme", "/Users/user", "/srv/src/acme", true},
		{"/srv/src/acme", "", "/srv/src/acme", true},
		{"~/development/acme", "", "", false},
		{"", "/home/user", "", false},
	} {
		got, ok := store.ExpandCheckoutPath(c.path, c.home)
		if got != c.want || ok != c.ok {
			t.Errorf("ExpandCheckoutPath(%q, %q) = %q, %v, want %q, %v", c.path, c.home, got, ok, c.want, c.ok)
		}
	}
}

// reportHome gives the machine a report whose home volume is home.
func (f *fixture) reportHome(t *testing.T, m store.Machine, home string) store.Machine {
	t.Helper()
	open, err := f.OpenMachineSession(f.ctx, m.ID, store.SessionOpen{Protocol: 1, LabdVersion: "0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	report, _ := json.Marshal(map[string]any{"machine": map[string]any{"volumes": []map[string]any{
		{"path": home, "roles": []string{"home", "worktrees"}, "free_bytes": 1, "total_bytes": 2},
	}}})
	res, err := f.RecordHeartbeat(f.ctx, m.ID, store.Heartbeat{Epoch: open.Epoch, Report: report, CapacityAvailable: ptr(true)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Machine.Home() != home {
		t.Fatalf("home of %s = %q, want %q", m.Name, res.Machine.Home(), home)
	}
	return res.Machine
}

// checkoutOn resolves a repository's path on a machine.
func (f *fixture) checkoutOn(t *testing.T, r store.Repository, m store.Machine) string {
	t.Helper()
	m, err := f.GetMachine(f.ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, ok, err := f.RepositoryCheckoutPath(f.ctx, r, m.ID, m.Home())
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		return "<none>"
	}
	return got
}

// A workspace project: its home repository at ~/development/acme on the coordinator machine, a part of it checked
// out inside the workspace, and a third repository with no row anywhere.
func workspaceProject(t *testing.T, f *fixture) (store.Project, store.Repository, store.Repository, store.Repository) {
	t.Helper()
	p, err := f.CreateProject(f.ctx, store.NewProject{Slug: "acme", Name: "acme", Repositories: []store.NewRepository{
		{Slug: "acme", RepoURL: "git@github.com:example/acme-workspace.git"},
		{Slug: "docs", RepoURL: "https://github.com/example/acme-docs.git"},
		{Slug: "tools", RepoURL: "git@github.com:example/tools.git"},
	}}, owner)
	if err != nil {
		t.Fatal(err)
	}
	repo := func(slug string) store.Repository {
		r, err := f.FindRepository(f.ctx, p.ID, slug)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	return p, repo("acme"), repo("docs"), repo("tools")
}

func TestCheckoutResolution(t *testing.T) {
	f := newFixture(t)
	alpha := f.reportHome(t, f.machine(t, "alpha"), "/home/user")
	beta := f.reportHome(t, f.machine(t, "beta"), "/Users/user")
	gamma := f.machine(t, "gamma") // no home reported yet
	p, home, docs, tools := workspaceProject(t, f)

	// No row anywhere: every machine takes the URL's default below its own home.
	if got := f.checkoutOn(t, docs, beta); got != "/Users/user/development/example/acme-docs" {
		t.Fatalf("url default on beta = %q", got)
	}
	if got := f.checkoutOn(t, docs, gamma); got != "<none>" {
		t.Fatalf("a machine with no home = %q", got)
	}

	// The coordinator machine's own rows give the layout, made home-relative for the others.
	for r, path := range map[string]string{home.ID: "/home/user/development/acme", docs.ID: "/home/user/development/acme/docs"} {
		if err := f.SetRepositoryCheckout(f.ctx, r, alpha.ID, path, owner); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{CoordinatorMachineID: &alpha.ID}, owner); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		r    store.Repository
		m    store.Machine
		want string
	}{
		{home, alpha, "/home/user/development/acme"},
		{home, beta, "/Users/user/development/acme"},
		{docs, beta, "/Users/user/development/acme/docs"},
		{tools, beta, "/Users/user/development/example/tools"}, // no row on the coordinator machine: the URL's default
		{home, gamma, "<none>"},
	} {
		if got := f.checkoutOn(t, c.r, c.m); got != c.want {
			t.Errorf("%s on %s = %q, want %q", c.r.Slug, c.m.Name, got, c.want)
		}
	}
	paths, err := f.ProjectCheckoutPaths(f.ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := paths[docs.ID]; got != (store.ProjectPath{Path: "~/development/acme/docs", Source: store.CheckoutSourceCoordinator}) {
		t.Fatalf("project path of docs = %+v", got)
	}
	if got := paths[tools.ID]; got != (store.ProjectPath{Path: "~/development/example/tools", Source: store.CheckoutSourceURL}) {
		t.Fatalf("project path of tools = %+v", got)
	}

	// An absolute row outside the coordinator's home stays absolute on every machine.
	if err := f.SetRepositoryCheckout(f.ctx, tools.ID, alpha.ID, "/srv/src/tools", owner); err != nil {
		t.Fatal(err)
	}
	if got := f.checkoutOn(t, tools, beta); got != "/srv/src/tools" {
		t.Fatalf("absolute layout on beta = %q", got)
	}

	// The owner's path for every machine wins over the layout; a machine's own row wins over both.
	if _, err := f.SetRepositoryCheckoutPath(f.ctx, docs.ID, "~/src/docs", owner); err != nil {
		t.Fatal(err)
	}
	if got := f.checkoutOn(t, docs, beta); got != "/Users/user/src/docs" {
		t.Fatalf("owner path on beta = %q", got)
	}
	if got := f.checkoutOn(t, docs, alpha); got != "/home/user/development/acme/docs" {
		t.Fatalf("alpha's own row = %q", got)
	}
	if err := f.SetRepositoryCheckout(f.ctx, docs.ID, beta.ID, "/Volumes/work/docs", owner); err != nil {
		t.Fatal(err)
	}
	if got := f.checkoutOn(t, docs, beta); got != "/Volumes/work/docs" {
		t.Fatalf("beta's own row = %q", got)
	}
	// Clearing the owner's path brings the layout back.
	if _, err := f.SetRepositoryCheckoutPath(f.ctx, docs.ID, "", owner); err != nil {
		t.Fatal(err)
	}
	if got := f.checkoutOn(t, docs, gamma); got != "<none>" {
		t.Fatalf("gamma without a home = %q", got)
	}
	gamma = f.reportHome(t, gamma, "/var/home/user")
	if got := f.checkoutOn(t, docs, gamma); got != "/var/home/user/development/acme/docs" {
		t.Fatalf("gamma after its report = %q", got)
	}
	if _, err := f.SetRepositoryCheckoutPath(f.ctx, docs.ID, "docs", owner); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("a relative path = %v", err)
	}
}

// Without a coordinator machine, the default_coordinator_machine setting gives the layout, else the first machine
// by name with a row for the home repository.
func TestCheckoutLayoutMachine(t *testing.T) {
	f := newFixture(t)
	alpha := f.reportHome(t, f.machine(t, "alpha"), "/home/user")
	beta := f.reportHome(t, f.machine(t, "beta"), "/Users/user")
	gamma := f.reportHome(t, f.machine(t, "gamma"), "/data/home/user")
	_, home, _, _ := workspaceProject(t, f)
	if err := f.SetRepositoryCheckout(f.ctx, home.ID, beta.ID, "/Users/user/work/acme", owner); err != nil {
		t.Fatal(err)
	}
	if err := f.SetRepositoryCheckout(f.ctx, home.ID, gamma.ID, "/data/home/user/elsewhere/acme", owner); err != nil {
		t.Fatal(err)
	}
	// beta is the first by name with a row for the home repository.
	if got := f.checkoutOn(t, home, alpha); got != "/home/user/work/acme" {
		t.Fatalf("first machine's layout on alpha = %q", got)
	}
	// The setting names gamma, whose layout wins; changing it moves every machine's desired revision.
	before, err := f.GetMachine(f.ctx, alpha.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingDefaultCoordinatorMachine: gamma.ID}, owner, nil); err != nil {
		t.Fatal(err)
	}
	after, err := f.GetMachine(f.ctx, alpha.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.DesiredRev <= before.DesiredRev {
		t.Fatalf("desired_rev %d -> %d after the setting changed", before.DesiredRev, after.DesiredRev)
	}
	if got := f.checkoutOn(t, home, alpha); got != "/home/user/elsewhere/acme" {
		t.Fatalf("the setting's layout on alpha = %q", got)
	}
	// A revoked layout machine gives nothing: beta's row is the first left.
	if err := f.RevokeMachine(f.ctx, gamma.ID, owner); err != nil {
		t.Fatal(err)
	}
	if got := f.checkoutOn(t, home, alpha); got != "/home/user/work/acme" {
		t.Fatalf("after gamma was revoked, alpha = %q", got)
	}
}

// A report that names another home is written at once and moves every machine's desired revision.
func TestAHomeChangeMovesEveryMachine(t *testing.T) {
	f := newFixture(t)
	alpha := f.reportHome(t, f.machine(t, "alpha"), "/home/user")
	beta := f.reportHome(t, f.machine(t, "beta"), "/Users/user")
	before, err := f.GetMachine(f.ctx, beta.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The same home again moves nothing.
	f.reportHome(t, alpha, "/home/user")
	same, err := f.GetMachine(f.ctx, beta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if same.DesiredRev != before.DesiredRev {
		t.Fatalf("an unchanged home moved beta: %d -> %d", before.DesiredRev, same.DesiredRev)
	}
	f.reportHome(t, alpha, "/srv/home/user")
	after, err := f.GetMachine(f.ctx, beta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.DesiredRev <= before.DesiredRev {
		t.Fatalf("a new home did not move beta: %d -> %d", before.DesiredRev, after.DesiredRev)
	}
	stored, err := f.GetMachine(f.ctx, alpha.ID)
	if err != nil || stored.Home() != "/srv/home/user" {
		t.Fatalf("alpha's home = %q, %v", stored.Home(), err)
	}
}

// Migration 0041 adds the owner's path with no value, keeps every machine's own row, and pins the path of every pair
// of a machine and a repository that was used: a launch item, a session's working directory or a projects volume of
// the report shows the repository's URL default below the machine's home. A pair never used follows the coordinator's
// layout after it.
func TestMigration0041PinsTheCheckoutsInUse(t *testing.T) {
	clock := storetest.NewClock(t0)
	st := storetest.OpenUnmigrated(t, store.WithClock(clock.Now))
	migrations, err := store.EmbeddedMigrations()
	if strings.HasPrefix(st.DatabaseURL(), "sqlite:") {
		migrations, err = store.EmbeddedSQLiteMigrations()
	}
	if err != nil {
		t.Fatal(err)
	}
	split := -1
	for i, m := range migrations {
		if m.Version() == 41 {
			split = i
		}
	}
	if split < 0 {
		t.Fatal("migration 0041 missing")
	}
	if err := st.MigrateWith(t.Context(), migrations[:split]); err != nil {
		t.Fatal(err)
	}
	// The fixtures are written by this release's store, which reads the column 0041 adds: it is added for them and
	// dropped again before the migration runs.
	if err := st.RawExec(t.Context(), "ALTER TABLE repositories ADD COLUMN checkout_path TEXT"); err != nil {
		t.Fatal(err)
	}
	if err := st.RawExec(t.Context(), "ALTER TABLE machines ADD COLUMN worktree_root TEXT"); err != nil {
		t.Fatal(err)
	}
	// The columns later migrations add, which the project queries read (0049, 0051).
	addLaterProjectColumns(t, st)
	if err := st.RawExec(t.Context(), "ALTER TABLE machines ADD COLUMN home TEXT"); err != nil {
		t.Fatal(err)
	}
	f := &fixture{Store: st, clock: clock, ctx: t.Context()}
	alpha := f.machine(t, "alpha")
	open, err := f.OpenMachineSession(f.ctx, alpha.ID, store.SessionOpen{Protocol: 1, LabdVersion: "0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	report, _ := json.Marshal(map[string]any{"machine": map[string]any{"volumes": []map[string]any{
		{"path": "/home/user", "roles": []string{"home", "worktrees"}, "free_bytes": 1, "total_bytes": 2},
		{"path": "/home/user/development/example/vol", "roles": []string{"projects"}, "free_bytes": 1, "total_bytes": 2},
	}}})
	if _, err := f.RecordHeartbeat(f.ctx, alpha.ID, store.Heartbeat{Epoch: open.Epoch, Report: report, CapacityAvailable: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	beta := f.machine(t, "beta") // reported no home: nothing can be pinned on it
	gamma := f.machine(t, "gamma")
	p, err := f.CreateProject(f.ctx, store.NewProject{Slug: "acme", Name: "acme", Repositories: []store.NewRepository{
		{Slug: "acme", RepoURL: "git@github.com:example/acme.git"},
		{Slug: "docs", RepoURL: "https://github.com/example/acme-docs.git/"},
		{Slug: "vol", RepoURL: "ssh://git@github.com/example/vol"},
		{Slug: "tools", RepoURL: "git@github.com:example/tools.git"},
		{Slug: "old", RepoURL: "git@github.com:example/old.git"},
		{Slug: "pinned", RepoURL: "git@github.com:example/pinned.git"},
	}}, owner)
	if err != nil {
		t.Fatal(err)
	}
	repo := func(slug string) store.Repository {
		r, err := f.FindRepository(f.ctx, p.ID, slug)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	launch := func(machineID, slug, path string) {
		spec, _ := json.Marshal(map[string]any{"prompt": "hi", "project": map[string]any{
			"id": p.ID, "slug": "acme", "repository": slug, "checkout_path": path}})
		if _, _, err := f.CreateLaunch(f.ctx, store.LaunchRequest{LaunchID: f.NewID(), MachineID: machineID, ProjectID: p.ID,
			Provider: store.ProviderCodex, Role: store.RoleWorker, Spec: spec, RequestedBy: store.OwnerActor(owner)}); err != nil {
			t.Fatal(err)
		}
	}
	launch(alpha.ID, "acme", "/home/user/development/example/acme")
	launch(alpha.ID, "old", "/srv/old") // the path of a row removed since: today it resolves elsewhere, so it is no evidence
	launch(beta.ID, "acme", "/home/user/development/example/acme")
	pid, started := 7100, f.ms()
	if _, _, err := f.DiscoverSession(f.ctx, store.Discovered{MachineID: alpha.ID, ProjectID: p.ID, Provider: store.ProviderClaude,
		State: store.StateIdle, PID: &pid, ProcessStartedAt: &started, CWD: "/home/user/development/example/acme-docs/sub"}); err != nil {
		t.Fatal(err)
	}
	// An older console pinned nothing at launch: this release's store did, so its rows go before the migration runs.
	if err := st.RawExec(t.Context(), "DELETE FROM repository_checkouts"); err != nil {
		t.Fatal(err)
	}
	if err := f.SetRepositoryCheckout(f.ctx, repo("pinned").ID, alpha.ID, "/srv/pinned", owner); err != nil {
		t.Fatal(err)
	}
	// gamma is the coordinator machine, with its checkouts below ~/work.
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{CoordinatorMachineID: &gamma.ID}, owner); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"acme", "docs", "vol", "tools", "old"} {
		if err := f.SetRepositoryCheckout(f.ctx, repo(slug).ID, gamma.ID, "/home/user/work/"+slug, owner); err != nil {
			t.Fatal(err)
		}
	}
	gammaOpen, err := f.OpenMachineSession(f.ctx, gamma.ID, store.SessionOpen{Protocol: 1, LabdVersion: "0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	homeOnly, _ := json.Marshal(map[string]any{"machine": map[string]any{"volumes": []map[string]any{
		{"path": "/home/user", "roles": []string{"home"}, "free_bytes": 1, "total_bytes": 2}}}})
	if _, err := f.RecordHeartbeat(f.ctx, gamma.ID, store.Heartbeat{Epoch: gammaOpen.Epoch, Report: homeOnly, CapacityAvailable: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if err := st.RawExec(t.Context(), "ALTER TABLE repositories DROP COLUMN checkout_path"); err != nil {
		t.Fatal(err)
	}
	if err := st.RawExec(t.Context(), "ALTER TABLE machines DROP COLUMN worktree_root"); err != nil {
		t.Fatal(err)
	}
	dropLaterProjectColumns(t, st)
	if err := st.RawExec(t.Context(), "ALTER TABLE machines DROP COLUMN home"); err != nil {
		t.Fatal(err)
	}

	if err := st.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows := func(machineID string) map[string]string {
		t.Helper()
		got, err := st.MachineCheckoutRows(t.Context(), machineID)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, slug := range []string{"acme", "docs", "vol", "tools", "old", "pinned"} {
			if path, ok := got[repo(slug).ID]; ok {
				out[slug] = path
			}
		}
		return out
	}
	want := map[string]string{
		"acme":   "/home/user/development/example/acme",      // a launch
		"docs":   "/home/user/development/example/acme-docs", // a session's working directory below it
		"vol":    "/home/user/development/example/vol",       // a projects volume of the report
		"pinned": "/srv/pinned",                              // the machine's own row, as it was
	}
	if got := rows(alpha.ID); len(got) != len(want) || got["acme"] != want["acme"] || got["docs"] != want["docs"] ||
		got["vol"] != want["vol"] || got["pinned"] != want["pinned"] {
		t.Fatalf("alpha's rows after 0041 = %v, want %v", got, want)
	}
	if got := rows(beta.ID); len(got) != 0 {
		t.Fatalf("beta, with no home reported, got rows %v", got)
	}
	r, err := st.GetRepository(t.Context(), repo("acme").ID)
	if err != nil || r.CheckoutPath != nil {
		t.Fatalf("checkout_path after 0041 = %v, %v", r.CheckoutPath, err)
	}
	// Used pairs keep their path; a pair never used follows the coordinator's layout.
	for slug, path := range map[string]string{
		"acme": "/home/user/development/example/acme", "docs": "/home/user/development/example/acme-docs",
		"tools": "/home/user/work/tools", "old": "/home/user/work/old",
	} {
		got, ok, err := st.RepositoryCheckoutPath(t.Context(), repo(slug), alpha.ID, "/home/user")
		if err != nil || !ok || got != path {
			t.Errorf("%s on alpha after 0041 = %q, %v, %v; want %q", slug, got, ok, err, path)
		}
	}
	// The table refuses a path that is neither home-relative nor absolute.
	if err := st.RawExec(t.Context(), "UPDATE repositories SET checkout_path = 'relative/acme'"); err == nil {
		t.Fatal("the CHECK took a relative path")
	}
}

// A report whose disk part did not finish names no home: the machine keeps its last one, so neither its own paths
// nor the layout it gives others fall back to the URL default, and no machine's revision moves.
func TestAReportWithoutAHomeKeepsTheLastOne(t *testing.T) {
	f := newFixture(t)
	alpha := f.reportHome(t, f.machine(t, "alpha"), "/home/user")
	beta := f.reportHome(t, f.machine(t, "beta"), "/Users/user")
	p, home, _, _ := workspaceProject(t, f)
	if err := f.SetRepositoryCheckout(f.ctx, home.ID, alpha.ID, "/home/user/development/acme", owner); err != nil {
		t.Fatal(err)
	}
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{CoordinatorMachineID: &alpha.ID}, owner); err != nil {
		t.Fatal(err)
	}
	before, err := f.GetMachine(f.ctx, beta.ID)
	if err != nil {
		t.Fatal(err)
	}
	// alpha's next session opens and reports no volume at all.
	open, err := f.OpenMachineSession(f.ctx, alpha.ID, store.SessionOpen{Protocol: 1, LabdVersion: "0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	bare, _ := json.Marshal(map[string]any{"machine": map[string]any{"volumes": []any{}}})
	res, err := f.RecordHeartbeat(f.ctx, alpha.ID, store.Heartbeat{Epoch: open.Epoch, Report: bare, CapacityAvailable: ptr(true)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Machine.Home() != "/home/user" {
		t.Fatalf("alpha's home after a report with none = %q", res.Machine.Home())
	}
	stored, err := f.GetMachine(f.ctx, alpha.ID)
	if err != nil || stored.Home() != "/home/user" {
		t.Fatalf("alpha's stored home = %q, %v", stored.Home(), err)
	}
	after, err := f.GetMachine(f.ctx, beta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.DesiredRev != before.DesiredRev {
		t.Fatalf("a report with no home moved beta: %d -> %d", before.DesiredRev, after.DesiredRev)
	}
	if got := f.checkoutOn(t, home, beta); got != "/Users/user/development/acme" {
		t.Fatalf("beta follows alpha's layout = %q", got)
	}
}

// reportCheckouts gives the machine a report with its home and the checkouts, as atcd sends it.
func (f *fixture) reportCheckouts(t *testing.T, m store.Machine, home string, checked ...protocol.CheckoutStatus) store.Machine {
	t.Helper()
	open, err := f.OpenMachineSession(f.ctx, m.ID, store.SessionOpen{Protocol: 1, LabdVersion: "0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	report, _ := json.Marshal(map[string]any{
		"machine":   map[string]any{"volumes": []map[string]any{{"path": home, "roles": []string{"home"}, "free_bytes": 1, "total_bytes": 2}}},
		"checkouts": checked,
	})
	res, err := f.RecordHeartbeat(f.ctx, m.ID, store.Heartbeat{Epoch: open.Epoch, Report: report, CapacityAvailable: ptr(true)})
	if err != nil {
		t.Fatal(err)
	}
	return res.Machine
}

// The first use of a checkout pins it to the machine: a launch into it, or a report that says it is ready there. A
// later change of the coordinator's layout moves only the machines that never used it.
func TestTheFirstUseOfACheckoutPinsIt(t *testing.T) {
	f := newFixture(t)
	alpha := f.reportHome(t, f.machine(t, "alpha"), "/home/user")
	beta := f.reportHome(t, f.machine(t, "beta"), "/Users/user")
	gamma := f.reportHome(t, f.machine(t, "gamma"), "/home/user")
	delta := f.reportHome(t, f.machine(t, "delta"), "/var/home/user")
	p, home, docs, _ := workspaceProject(t, f)
	for r, path := range map[string]string{home.ID: "/home/user/development/acme", docs.ID: "/home/user/development/acme/docs"} {
		if err := f.SetRepositoryCheckout(f.ctx, r, alpha.ID, path, owner); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{CoordinatorMachineID: &alpha.ID}, owner); err != nil {
		t.Fatal(err)
	}
	launch := func(m store.Machine, item map[string]any) {
		t.Helper()
		spec, _ := json.Marshal(item)
		if _, _, err := f.CreateLaunch(f.ctx, store.LaunchRequest{LaunchID: f.NewID(), MachineID: m.ID, ProjectID: p.ID,
			Provider: store.ProviderCodex, Role: store.RoleWorker, Spec: spec, RequestedBy: store.OwnerActor(owner)}); err != nil {
			t.Fatal(err)
		}
	}
	// beta launches into the workspace: pinned. A directory launch on gamma pins nothing.
	launch(beta, map[string]any{"mode": "checkout", "project": map[string]any{"id": p.ID, "repository": "acme", "checkout_path": "/Users/user/development/acme"}})
	launch(gamma, map[string]any{"mode": "directory", "directory": "/srv/elsewhere", "project": map[string]any{"id": p.ID, "repository": "acme", "checkout_path": "/home/user/development/acme"}})
	// gamma reports docs ready where it resolves now: pinned. delta reports docs ready at a path it no longer
	// resolves to (an older registry): not pinned.
	gamma = f.reportCheckouts(t, gamma, "/home/user", protocol.CheckoutStatus{ProjectID: p.ID, RepositoryID: docs.ID,
		Path: "/home/user/development/acme/docs", State: protocol.CheckoutReady})
	if err := f.PinReadyCheckouts(f.ctx, gamma); err != nil {
		t.Fatal(err)
	}
	delta = f.reportCheckouts(t, delta, "/var/home/user", protocol.CheckoutStatus{ProjectID: p.ID, RepositoryID: docs.ID,
		Path: "/var/home/user/development/example/acme-docs", State: protocol.CheckoutReady})
	if err := f.PinReadyCheckouts(f.ctx, delta); err != nil {
		t.Fatal(err)
	}
	// A second report of the same pair reads nothing more and changes nothing.
	if err := f.PinReadyCheckouts(f.ctx, gamma); err != nil {
		t.Fatal(err)
	}

	rowsOf := func(m store.Machine) map[string]string {
		t.Helper()
		rows, err := f.MachineCheckoutRows(f.ctx, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if got := rowsOf(beta); len(got) != 1 || got[home.ID] != "/Users/user/development/acme" {
		t.Fatalf("beta's rows = %v", got)
	}
	if got := rowsOf(gamma); len(got) != 1 || got[docs.ID] != "/home/user/development/acme/docs" {
		t.Fatalf("gamma's rows = %v", got)
	}
	if got := rowsOf(delta); len(got) != 0 {
		t.Fatalf("delta's rows = %v", got)
	}
	pins, err := f.EventsOfType(f.ctx, "project.updated", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	pinned := 0
	for _, e := range pins {
		var data struct {
			Checkout struct {
				Pinned bool `json:"pinned"`
			} `json:"checkout"`
		}
		if json.Unmarshal(e.Data, &data) == nil && data.Checkout.Pinned {
			pinned++
		}
	}
	if pinned != 2 {
		t.Fatalf("%d pin events, want 2", pinned)
	}

	// The coordinator moves to delta, whose layout is elsewhere: beta and gamma keep what they use; alpha keeps its rows.
	if err := f.SetRepositoryCheckout(f.ctx, home.ID, delta.ID, "/var/home/user/work/acme", owner); err != nil {
		t.Fatal(err)
	}
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{CoordinatorMachineID: &delta.ID}, owner); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		r    store.Repository
		m    store.Machine
		want string
	}{
		{home, beta, "/Users/user/development/acme"},
		{docs, gamma, "/home/user/development/acme/docs"},
		{home, gamma, "/home/user/work/acme"}, // never used on gamma: the new layout
	} {
		if got := f.checkoutOn(t, c.r, c.m); got != c.want {
			t.Errorf("%s on %s = %q, want %q", c.r.Slug, c.m.Name, got, c.want)
		}
	}
}

// before0041 is a store migrated up to the migration before 0041, with the columns 0041 adds made for a moment so
// this release's store can write the fixtures; after0041 drops them and runs the rest.
func before0041(t *testing.T) *fixture {
	t.Helper()
	clock := storetest.NewClock(t0)
	st := storetest.OpenUnmigrated(t, store.WithClock(clock.Now))
	migrations, err := store.EmbeddedMigrations()
	if strings.HasPrefix(st.DatabaseURL(), "sqlite:") {
		migrations, err = store.EmbeddedSQLiteMigrations()
	}
	if err != nil {
		t.Fatal(err)
	}
	split := -1
	for i, m := range migrations {
		if m.Version() == 41 {
			split = i
		}
	}
	if split < 0 {
		t.Fatal("migration 0041 missing")
	}
	if err := st.MigrateWith(t.Context(), migrations[:split]); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"ALTER TABLE machines ADD COLUMN worktree_root TEXT", "ALTER TABLE repositories ADD COLUMN checkout_path TEXT", "ALTER TABLE machines ADD COLUMN home TEXT"} {
		if err := st.RawExec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	addLaterProjectColumns(t, st)
	return &fixture{Store: st, clock: clock, ctx: t.Context()}
}

func (f *fixture) after0041(t *testing.T) {
	t.Helper()
	// An older console pinned nothing at launch and had no home column: this release's store did, so both go.
	for _, q := range []string{"ALTER TABLE machines DROP COLUMN worktree_root", "DELETE FROM repository_checkouts", "ALTER TABLE repositories DROP COLUMN checkout_path", "ALTER TABLE machines DROP COLUMN home"} {
		if err := f.RawExec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	dropLaterProjectColumns(t, f)
	if err := f.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// Migration 0041 on a macOS home, with one repository in two projects, a revoked machine and a session in a worktree.
func TestMigration0041AcrossHomesProjectsAndWorktrees(t *testing.T) {
	f := before0041(t)
	report := func(m store.Machine, volumes ...map[string]any) {
		t.Helper()
		open, err := f.OpenMachineSession(f.ctx, m.ID, store.SessionOpen{Protocol: 1, LabdVersion: "0.1.0"})
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(map[string]any{"machine": map[string]any{"volumes": volumes}})
		if _, err := f.RecordHeartbeat(f.ctx, m.ID, store.Heartbeat{Epoch: open.Epoch, Report: raw, CapacityAvailable: ptr(true)}); err != nil {
			t.Fatal(err)
		}
	}
	vol := func(path string, roles ...string) map[string]any {
		return map[string]any{"path": path, "roles": roles, "free_bytes": 1, "total_bytes": 2}
	}
	alpha, mac, gone, delta := f.machine(t, "alpha"), f.machine(t, "beta"), f.machine(t, "gamma"), f.machine(t, "delta")
	report(alpha, vol("/home/user", "home"), vol("/home/user/development/example/acme", "projects"))
	report(mac, vol("/Users/user", "home"))
	report(gone, vol("/home/user", "home"))
	report(delta, vol("/var/home/user", "home"))
	project := func(slug string) (store.Project, store.Repository) {
		p, err := f.CreateProject(f.ctx, store.NewProject{Slug: slug, Name: slug,
			Repositories: []store.NewRepository{{Slug: "acme", RepoURL: "git@github.com:example/acme.git"}}}, owner)
		if err != nil {
			t.Fatal(err)
		}
		r, err := f.FindRepository(f.ctx, p.ID, "acme")
		if err != nil {
			t.Fatal(err)
		}
		return p, r
	}
	first, firstRepo := project("first")
	_, secondRepo := project("second")
	launch := func(m store.Machine, path string) {
		t.Helper()
		spec, _ := json.Marshal(map[string]any{"project": map[string]any{"id": first.ID, "repository": "acme", "checkout_path": path}})
		if _, _, err := f.CreateLaunch(f.ctx, store.LaunchRequest{LaunchID: f.NewID(), MachineID: m.ID, ProjectID: first.ID,
			Provider: store.ProviderCodex, Role: store.RoleWorker, Spec: spec, RequestedBy: store.OwnerActor(owner)}); err != nil {
			t.Fatal(err)
		}
	}
	launch(mac, "/Users/user/development/example/acme")
	launch(gone, "/home/user/development/example/acme")
	if err := f.RevokeMachine(f.ctx, gone.ID, owner); err != nil {
		t.Fatal(err)
	}
	pid, started := 7200, f.ms()
	if _, _, err := f.DiscoverSession(f.ctx, store.Discovered{MachineID: delta.ID, ProjectID: first.ID, Provider: store.ProviderClaude,
		State: store.StateIdle, PID: &pid, ProcessStartedAt: &started, CWD: "/var/home/user/development/.worktrees/first/acme/01JTEST"}); err != nil {
		t.Fatal(err)
	}
	f.after0041(t)

	rows := map[string]map[string]string{}
	for _, m := range []store.Machine{alpha, mac, gone, delta} {
		got, err := f.MachineCheckoutRows(t.Context(), m.ID)
		if err != nil {
			t.Fatal(err)
		}
		rows[m.Name] = got
	}
	// A report's projects volume names no project: the repository of each project at that path is pinned.
	if got := rows["alpha"]; len(got) != 2 || got[firstRepo.ID] != "/home/user/development/example/acme" || got[secondRepo.ID] != "/home/user/development/example/acme" {
		t.Errorf("alpha's rows = %v", got)
	}
	// A launch on a macOS home; the session's project names one repository.
	if got := rows["beta"]; len(got) != 1 || got[firstRepo.ID] != "/Users/user/development/example/acme" {
		t.Errorf("beta's rows = %v", got)
	}
	// A revoked machine, and a session in a worktree, are no evidence.
	if len(rows["gamma"]) != 0 || len(rows["delta"]) != 0 {
		t.Errorf("gamma's rows = %v, delta's = %v", rows["gamma"], rows["delta"])
	}
	// The home column is filled from each machine's report.
	m, err := f.GetMachine(t.Context(), mac.ID)
	if err != nil || m.HomeDir == nil || *m.HomeDir != "/Users/user" {
		t.Errorf("beta's home after 0041 = %v, %v", m.HomeDir, err)
	}
}

// laterProjectColumns are the project, session and role columns that migrations after the ones these tests stop at add, and that this
// release's project queries read: a fixture written by this store before such a migration needs them, and drops them
// again before the migrations run.
var laterProjectColumns = []struct{ table, name, def string }{
	{"projects", "trust_own_worktrees", "BOOLEAN NOT NULL DEFAULT TRUE"}, // 0049
	{"projects", "done_keep_days", "INTEGER NOT NULL DEFAULT 7"},         // 0051
	{"projects", "done_max_items", "INTEGER NOT NULL DEFAULT 20"},        // 0051
	{"projects", "economy", "JSONB NOT NULL DEFAULT '{}'"},               // 0056: JSONB on Postgres, NUMERIC affinity on SQLite, which keeps text as text
	{"sessions", "tier", "TEXT NOT NULL DEFAULT ''"},                     // 0054
	{"sessions", "tier_reason", "TEXT NOT NULL DEFAULT ''"},              // 0058
	{"project_roles", "tier", "TEXT NOT NULL DEFAULT ''"},                // 0058
	{"sessions", "escalated_from_lane_id", "TEXT"},                       // 0060: no foreign key, so it drops on SQLite
}

type rawExecer interface {
	RawExec(ctx context.Context, query string, args ...any) error
}

func addLaterProjectColumns(t *testing.T, st rawExecer) {
	t.Helper()
	for _, c := range laterProjectColumns {
		if err := st.RawExec(t.Context(), "ALTER TABLE "+c.table+" ADD COLUMN "+c.name+" "+c.def); err != nil {
			t.Fatal(err)
		}
	}
}

func dropLaterProjectColumns(t *testing.T, st rawExecer) {
	t.Helper()
	for _, c := range laterProjectColumns {
		if err := st.RawExec(t.Context(), "ALTER TABLE "+c.table+" DROP COLUMN "+c.name); err != nil {
			t.Fatal(err)
		}
	}
}
