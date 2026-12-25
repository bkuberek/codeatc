package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// role adds a role to the project with its home repository, standing unless lifecycle says.
func (f *fixture) role(t *testing.T, p store.Project, slug, lifecycle string) store.Role {
	t.Helper()
	if lifecycle == "" {
		lifecycle = protocol.LifecycleStanding
	}
	r, err := f.CreateRole(f.ctx, p.ID, store.NewRole{
		Slug: slug, Name: slug, Lifecycle: lifecycle, HomeKind: protocol.HomeRepository, HomeID: *p.HomeRepositoryID,
	}, owner)
	if err != nil {
		t.Fatalf("create role %s: %v", slug, err)
	}
	return r
}

// launchRole accepts a managed launch of a session of a role.
func (f *fixture) launchRole(t *testing.T, machineID, projectID, role string) store.Session {
	t.Helper()
	s, created, err := f.CreateLaunch(f.ctx, store.LaunchRequest{
		LaunchID: f.NewID(), MachineID: machineID, ProjectID: projectID, Provider: store.ProviderCodex,
		Role: role, Spec: json.RawMessage(`{"prompt":"hi"}`), RequestedBy: store.OwnerActor(owner),
	})
	if err != nil || !created {
		t.Fatalf("create launch of %s: created=%v err=%v", role, created, err)
	}
	return s
}

func TestARoleIsWrittenOnlyOnAChange(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	p := f.project(t, "demo")
	rev := f.rev(t, alpha.ID)

	r, err := f.CreateRole(f.ctx, p.ID, store.NewRole{
		Slug: "planner", Name: " Planner ", Description: "Plans tasks.", Lifecycle: protocol.LifecycleStanding,
		HomeKind: protocol.HomeRepository, HomeID: *p.HomeRepositoryID,
	}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if r.Name != "Planner" || r.Mode != protocol.ModeCheckout || r.Provider != protocol.ProviderClaude || r.MaxSessions != 1 ||
		!r.CoordinatorMayStart || r.Reviews || r.LaneID != nil || len(r.FolderIDs) != 0 {
		t.Fatalf("role = %+v", r)
	}
	if f.countEvents(t, protocol.EventRoleCreated) != 1 {
		t.Fatal("no role.created")
	}
	// The registry carries no role: no machine moves.
	if f.rev(t, alpha.ID) != rev {
		t.Fatal("a role moved a desired revision")
	}

	// The same values are no change.
	same, standing := "Planner", protocol.LifecycleStanding
	if _, err := f.UpdateRole(f.ctx, r.ID, store.RoleUpdate{Name: &same, Lifecycle: &standing}, owner); err != nil {
		t.Fatal(err)
	}
	if f.countEvents(t, protocol.EventRoleUpdated) != 0 {
		t.Fatal("an unchanged role was written")
	}
	instructions, two := "Plan every task as a markdown file under plans/.", 2
	updated, err := f.UpdateRole(f.ctx, r.ID, store.RoleUpdate{Instructions: &instructions, MaxSessions: &two}, owner)
	if err != nil || updated.Instructions != instructions || updated.MaxSessions != 2 {
		t.Fatalf("update = %+v, %v", updated, err)
	}
	if f.countEvents(t, protocol.EventRoleUpdated) != 1 {
		t.Fatal("one change wrote no role.updated, or more than one")
	}
	evs, err := f.EventsOfType(f.ctx, protocol.EventRoleUpdated, 0, 10)
	if err != nil || len(evs) != 1 {
		t.Fatal(evs, err)
	}
	if jsonField(t, evs[0].Data, "instructions_bytes") != float64(len(instructions)) || jsonField(t, evs[0].Data, "instructions") != nil {
		t.Errorf("the event records the instructions' size only: %s", evs[0].Data)
	}

	// The lane: written once, and naming it again writes nothing.
	lane := f.launchRole(t, alpha.ID, p.ID, "planner")
	if err := f.SetRoleLane(f.ctx, r.ID, lane.LaneID, false, store.OwnerActor(owner)); err != nil {
		t.Fatal(err)
	}
	if err := f.SetRoleLane(f.ctx, r.ID, lane.LaneID, false, store.OwnerActor(owner)); err != nil {
		t.Fatal(err)
	}
	if f.countEvents(t, protocol.EventRoleUpdated) != 2 {
		t.Fatal("the lane was written twice, or not at all")
	}
	if got, _ := f.GetRole(f.ctx, r.ID); derefS(got.LaneID) != lane.LaneID || got.Adopted {
		t.Fatalf("role lane = %+v", got)
	}

	// A live session keeps the role from being deleted, and its lifecycle from changing.
	onDemand := protocol.LifecycleOnDemand
	if _, err := f.UpdateRole(f.ctx, r.ID, store.RoleUpdate{Lifecycle: &onDemand}, owner); !protocol.IsCode(err, protocol.CodeRoleInUse) {
		t.Fatalf("lifecycle with a live session: %v", err)
	}
	if err := f.DeleteRole(f.ctx, r.ID, owner); !protocol.IsCode(err, protocol.CodeRoleInUse) {
		t.Fatalf("delete with a live session: %v", err)
	}
	if _, _, err := f.RequestStop(f.ctx, lane.LaneID, store.StopRequest{Mode: store.StopGraceful, By: store.OwnerActor(owner)}); err != nil {
		t.Fatal(err)
	}
	if err := f.DeleteRole(f.ctx, r.ID, owner); err != nil {
		t.Fatal(err)
	}
	if f.countEvents(t, protocol.EventRoleDeleted) != 1 {
		t.Fatal("no role.deleted")
	}
	// The ended session keeps its slug, as history.
	if s, _ := f.GetSession(f.ctx, lane.LaneID); s.Role != "planner" {
		t.Errorf("the ended session's role = %q", s.Role)
	}
}

func TestRoleRules(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "demo")
	home := *p.HomeRepositoryID
	add := func(n store.NewRole) error {
		if n.Lifecycle == "" {
			n.Lifecycle = protocol.LifecycleOnDemand
		}
		if n.HomeKind == "" {
			n.HomeKind, n.HomeID = protocol.HomeRepository, home
		}
		if n.Name == "" {
			n.Name = n.Slug
		}
		_, err := f.CreateRole(f.ctx, p.ID, n, owner)
		return err
	}
	for _, slug := range append([]string{"", "1x", "Planner", "a-very-long-slug-that-goes-past-32"}, protocol.ReservedRoleSlugs...) {
		if err := add(store.NewRole{Slug: slug}); !protocol.IsCode(err, protocol.CodeInvalid) {
			t.Errorf("slug %q: %v", slug, err)
		}
	}
	bad := []store.NewRole{
		{Slug: "x", Mode: protocol.ModeDirectory},
		{Slug: "x", HomeKind: protocol.HomeFolder, HomeID: home, Mode: protocol.ModeCheckout},
		{Slug: "x", Provider: "gpt"},
		{Slug: "x", MaxSessions: 6},
		{Slug: "x", Lifecycle: "sometimes"},
		{Slug: "x", Description: "two\nlines"},
	}
	for _, n := range bad {
		if err := add(n); !protocol.IsCode(err, protocol.CodeInvalid) {
			t.Errorf("%+v: %v", n, err)
		}
	}
	if err := add(store.NewRole{Slug: "x", HomeKind: protocol.HomeRepository, HomeID: "01JE0000000000000000000NOP"}); !protocol.IsCode(err, protocol.CodeNotFound) {
		t.Errorf("a home the project lacks: %v", err)
	}
	if err := add(store.NewRole{Slug: "reviewer", Reviews: true, Provider: protocol.ProviderOther, Mode: protocol.ModeWorktree}); err != nil {
		t.Fatal(err)
	}
	if err := add(store.NewRole{Slug: "second-reviewer", Reviews: true}); !protocol.IsCode(err, protocol.CodeInvalid) {
		t.Errorf("a second reviewer: %v", err)
	}
	if err := add(store.NewRole{Slug: "reviewer"}); !protocol.IsCode(err, protocol.CodeInvalid) {
		t.Errorf("a slug taken: %v", err)
	}
	for _, slug := range []string{"r2", "r3", "r4", "r5", "r6", "r7", "r8"} {
		if err := add(store.NewRole{Slug: slug}); err != nil {
			t.Fatal(slug, err)
		}
	}
	if err := add(store.NewRole{Slug: "r9"}); !protocol.IsCode(err, protocol.CodeInvalid) {
		t.Errorf("a ninth role: %v", err)
	}
	// The role's home cannot be deleted under it.
	if err := f.DeleteRepository(f.ctx, home, owner); !protocol.IsCode(err, protocol.CodeRoleInUse) {
		t.Errorf("deleting the home of a role: %v", err)
	}
}

// The role of a session is a built-in or a role of its project at the time of writing (roles.md, "Data").
func TestTheRoleOfASession(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	p, other := f.project(t, "demo"), f.project(t, "other")
	f.role(t, p, "planner", "")
	_, _, err := f.CreateLaunch(f.ctx, store.LaunchRequest{
		LaunchID: f.NewID(), MachineID: alpha.ID, ProjectID: other.ID, Provider: store.ProviderClaude, Role: "planner",
		Spec: json.RawMessage(`{}`), RequestedBy: store.OwnerActor(owner),
	})
	if !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("a role of another project: %v", err)
	}
	s := f.launchRole(t, alpha.ID, p.ID, "planner")
	if s.Role != "planner" || s.Handle != "demo-planner-1" {
		t.Errorf("session = %s %s", s.Role, s.Handle)
	}
	w := f.launch(t, alpha.ID, p.ID)
	if _, err := f.SetSessionRole(f.ctx, w.LaneID, "reviewer", p.ID, store.OwnerActor(owner)); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("a role the project lacks: %v", err)
	}
	if got, err := f.SetSessionRole(f.ctx, w.LaneID, "planner", p.ID, store.OwnerActor(owner)); err != nil || got.Role != "planner" {
		t.Fatalf("set role = %+v, %v", got, err)
	}
	// The machine cap counts workers and role sessions, never a coordinator.
	f.startedAs(t, alpha.ID, p.ID, store.RoleCoordinator, "", 4242)
	if n, err := f.CountSessions(f.ctx, store.SessionFilter{MachineID: alpha.ID, CapCounted: true, Kind: store.KindManaged, Live: true}); err != nil || n != 2 {
		t.Errorf("cap counted = %d, %v", n, err)
	}
	// The launch rate counts them too.
	if n, err := f.CountWorkerLaunchesSince(f.ctx, p.ID, 0); err != nil || n != 2 {
		t.Errorf("launches = %d, %v", n, err)
	}
}

// Stop project workers stops the on-demand role sessions with the workers, and leaves a standing role running.
func TestStopWorkersStopsOnDemandRoles(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	p := f.project(t, "demo")
	f.role(t, p, "planner", protocol.LifecycleStanding)
	f.role(t, p, "reviewer", protocol.LifecycleOnDemand)
	worker, planner, reviewer := f.launch(t, alpha.ID, p.ID), f.launchRole(t, alpha.ID, p.ID, "planner"), f.launchRole(t, alpha.ID, p.ID, "reviewer")
	lanes, err := f.StopProjectWorkers(f.ctx, p.ID, owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(lanes) != 2 || lanes[0] != worker.LaneID || lanes[1] != reviewer.LaneID {
		t.Errorf("stopped %v, want the worker and the reviewer, not %s", lanes, planner.LaneID)
	}
}

// A managed write folder is writable only by its manager's sessions; deleting the role clears the manager.
func TestAFolderManager(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	p := f.project(t, "demo")
	folder, err := f.CreateFolder(f.ctx, p.ID, store.NewFolder{Slug: "notes", Name: "Notes", Access: "write",
		Paths: map[string]string{alpha.ID: "/home/user/notes"}}, owner)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := f.CreateRole(f.ctx, p.ID, store.NewRole{
		Slug: "notes-manager", Name: "Notes manager", Lifecycle: protocol.LifecycleStanding, HomeKind: protocol.HomeFolder, HomeID: folder.ID,
	}, owner)
	if err != nil || manager.Mode != protocol.ModeDirectory {
		t.Fatalf("manager = %+v, %v", manager, err)
	}
	planner, err := f.CreateRole(f.ctx, p.ID, store.NewRole{
		Slug: "planner", Name: "Planner", Lifecycle: protocol.LifecycleStanding, HomeKind: protocol.HomeRepository,
		HomeID: *p.HomeRepositoryID, FolderIDs: []string{folder.ID},
	}, owner)
	if err != nil {
		t.Fatal(err)
	}
	set := manager.ID
	updated, err := f.UpdateFolder(f.ctx, folder.ID, store.FolderUpdate{ManagerRoleID: &set}, owner)
	if err != nil || derefS(updated.ManagerRoleID) != manager.ID {
		t.Fatalf("folder = %+v, %v", updated, err)
	}
	if updated.Writable() || !updated.WritableBy(manager.ID) || updated.WritableBy(planner.ID) {
		t.Error("only the manager's sessions write a managed folder")
	}
	other := f.project(t, "other")
	foreign, err := f.CreateRole(f.ctx, other.ID, store.NewRole{Slug: "m", Name: "m", Lifecycle: protocol.LifecycleStanding,
		HomeKind: protocol.HomeRepository, HomeID: *other.HomeRepositoryID}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.UpdateFolder(f.ctx, folder.ID, store.FolderUpdate{ManagerRoleID: &foreign.ID}, owner); !protocol.IsCode(err, protocol.CodeNotFound) {
		t.Errorf("another project's role as manager: %v", err)
	}
	// Its home folder cannot be deleted under the manager.
	if err := f.DeleteFolder(f.ctx, folder.ID, owner); !protocol.IsCode(err, protocol.CodeRoleInUse) {
		t.Errorf("deleting the manager's home: %v", err)
	}
	if err := f.DeleteRole(f.ctx, manager.ID, owner); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetFolder(f.ctx, folder.ID); got.ManagerRoleID != nil || !got.Writable() {
		t.Errorf("after the manager's deletion: %+v", got)
	}
	// Deleting a folder drops it from the roles that add it.
	if err := f.DeleteFolder(f.ctx, folder.ID, owner); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetRole(f.ctx, planner.ID); len(got.FolderIDs) != 0 {
		t.Errorf("planner folders = %v", got.FolderIDs)
	}
}

// Migration 0020 creates project_roles, drops the CHECK on sessions.role and gives folders.manager_role_id its key.
func TestMigrate0020Roles(t *testing.T) {
	storetest.RequirePostgres(t, "it checks Postgres migration 0020 on data")
	s := storetest.OpenUnmigrated(t)
	ctx := context.Background()
	migrateTo(t, s, 19, "folders")
	url := s.DatabaseURL()
	rawExec(t, url, `INSERT INTO projects (id, slug, name, created_at, updated_at) VALUES ('01JE000000000000000000000A', 'codeatc', 'CodeATC', 1, 1)`)
	rawExec(t, url, `INSERT INTO folders (id, project_id, slug, name, created_at, updated_at) VALUES ('01JE00000000000000000FOLD1', '01JE000000000000000000000A', 'notes', 'Notes', 1, 1)`)
	migrateTo(t, s, 20, "roles")
	c := connect(t, url)
	rawExec(t, url, `INSERT INTO machines (id, name, created_at, updated_at) VALUES ('01JE0000000000000000000ALF', 'alpha', 1, 1)`)
	if _, err := c.Exec(ctx, `INSERT INTO sessions (lane_id, handle, handle_set_at, machine_id, provider, kind, role, state, state_at, created_at, updated_at)
		VALUES ('01JE0000000000000000LANE01', 'x-planner-1', 1, '01JE0000000000000000000ALF', 'claude', 'managed', 'planner', 'pending', 1, 1, 1)`); err != nil {
		t.Errorf("a role slug in sessions.role: %v", err)
	}
	if _, err := c.Exec(ctx, `UPDATE folders SET manager_role_id = 'nope'`); err == nil {
		t.Error("a manager that is no role was accepted")
	}
	if _, err := c.Exec(ctx, `INSERT INTO project_roles (id, project_id, slug, name, lifecycle, home_kind, home_id, created_at, updated_at)
		VALUES ('01JE00000000000000000ROLE1', '01JE000000000000000000000A', 'notes-manager', 'Notes', 'standing', 'folder', '01JE00000000000000000FOLD1', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(ctx, `UPDATE folders SET manager_role_id = '01JE00000000000000000ROLE1'`); err != nil {
		t.Errorf("a role as manager: %v", err)
	}
	if _, err := c.Exec(ctx, `DELETE FROM project_roles`); err != nil {
		t.Fatal(err)
	}
	var manager *string
	if err := c.QueryRow(ctx, `SELECT manager_role_id FROM folders`).Scan(&manager); err != nil || manager != nil {
		t.Errorf("manager after its role's deletion = %v, %v", manager, err)
	}
}

func derefS(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// A paused project holds its role sessions' messages; hands-off holds a standing role's, not an on-demand one's
// (roles.md, "Autonomy and kill switches").
func TestTheSwitchesHoldRoleMessages(t *testing.T) {
	f := newMsgFixture(t)
	p, _ := f.GetProjectBySlug(f.ctx, "ropeshift")
	f.role(t, p, "planner", protocol.LifecycleStanding)
	f.role(t, p, "reviewer", protocol.LifecycleOnDemand)
	planner, reviewer := f.launchRole(t, f.host.ID, p.ID, "planner"), f.launchRole(t, f.host.ID, p.ID, "reviewer")
	free := f.started(t, f.host.ID, "", 41)
	desired := func() []string {
		got, err := f.DesiredMessages(f.ctx, f.host.ID)
		if err != nil {
			t.Fatal(err)
		}
		return ids(got)
	}
	to := func(from store.Session, seq int64) store.Message {
		return f.send(t, seq, func(m *store.NewMessage) {
			m.FromID, m.ToLaneID, m.Address = from.LaneID, free.LaneID, "lane:"+free.LaneID
		})
	}
	fromPlanner, fromReviewer := to(planner, 1), to(reviewer, 1)
	if _, err := f.SetPaused(f.ctx, p.ID, true, owner); err != nil {
		t.Fatal(err)
	}
	if got := desired(); len(got) != 0 {
		t.Fatalf("desired while paused = %v", got)
	}
	if _, err := f.SetPaused(f.ctx, p.ID, false, owner); err != nil {
		t.Fatal(err)
	}
	if err := f.SetHandsOff(f.ctx, true, owner); err != nil {
		t.Fatal(err)
	}
	if got := desired(); !slices.Equal(got, []string{fromReviewer.ID}) {
		t.Fatalf("desired while hands-off = %v, want the reviewer's and not the planner's (%s)", got, fromPlanner.ID)
	}
}

func TestRoleProviderChoiceFields(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "example")
	n := store.NewRole{Slug: "planner", Name: "Planner", Lifecycle: protocol.LifecycleStanding, HomeKind: protocol.HomeRepository, HomeID: *p.HomeRepositoryID, Provider: protocol.ProviderRandom, CoordinatorChooses: true}
	if _, err := f.CreateRole(f.ctx, p.ID, n, owner); codeOf(err) != protocol.CodeInvalid {
		t.Fatalf("standing choice = %v", err)
	}
	n.Lifecycle = protocol.LifecycleOnDemand
	r, err := f.CreateRole(f.ctx, p.ID, n, owner)
	if err != nil || !r.CoordinatorChooses || r.Provider != "random" {
		t.Fatalf("created = %+v %v", r, err)
	}
	evs, err := f.EventsOfType(f.ctx, protocol.EventRoleCreated, 0, 10)
	if err != nil || len(evs) != 1 || jsonField(t, evs[0].Data, "coordinator_chooses") != true {
		t.Fatalf("created event = %+v %v", evs, err)
	}
	standing := protocol.LifecycleStanding
	if _, err := f.UpdateRole(f.ctx, r.ID, store.RoleUpdate{Lifecycle: &standing}, owner); codeOf(err) != protocol.CodeInvalid {
		t.Fatalf("standing lifecycle = %v", err)
	}
	off := false
	updated, err := f.UpdateRole(f.ctx, r.ID, store.RoleUpdate{Lifecycle: &standing, CoordinatorChooses: &off}, owner)
	if err != nil || updated.CoordinatorChooses || !updated.Standing() {
		t.Fatalf("cleared = %+v %v", updated, err)
	}
	evs, err = f.EventsOfType(f.ctx, protocol.EventRoleUpdated, 0, 10)
	if err != nil || len(evs) != 1 || jsonField(t, evs[0].Data, "coordinator_chooses") != false {
		t.Fatalf("updated event = %+v %v", evs, err)
	}
	if _, err := f.UpdateRole(f.ctx, r.ID, store.RoleUpdate{CoordinatorChooses: &off}, owner); err != nil {
		t.Fatal(err)
	}
	if f.countEvents(t, protocol.EventRoleUpdated) != 1 {
		t.Fatal("no-op changed role")
	}
}

func TestRoleMachineChoice(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "example")
	alpha := f.machine(t, "alpha")
	role := f.role(t, p, "planner", protocol.LifecycleStanding)
	if role.MachineChoice != "configured" {
		t.Fatalf("default choice = %q", role.MachineChoice)
	}
	choose, configured, empty := "choose", "configured", ""
	named, err := f.UpdateRole(f.ctx, role.ID, store.RoleUpdate{MachineID: &alpha.ID}, owner)
	if err != nil || named.MachineID == nil {
		t.Fatalf("named = %+v, %v", named, err)
	}
	if _, err := f.UpdateRole(f.ctx, role.ID, store.RoleUpdate{MachineChoice: &choose}, owner); !protocol.IsCode(err, protocol.CodeInvalid) {
		t.Fatalf("choose with machine = %v", err)
	}
	selected, err := f.UpdateRole(f.ctx, role.ID, store.RoleUpdate{MachineChoice: &choose, MachineID: &empty}, owner)
	if err != nil || selected.MachineChoice != choose || selected.MachineID != nil {
		t.Fatalf("choose = %+v, %v", selected, err)
	}
	read, err := f.GetRole(f.ctx, role.ID)
	if err != nil || read.MachineChoice != choose {
		t.Fatalf("read = %+v, %v", read, err)
	}
	reset, err := f.UpdateRole(f.ctx, role.ID, store.RoleUpdate{MachineChoice: &configured}, owner)
	if err != nil || reset.MachineChoice != configured {
		t.Fatalf("reset = %+v, %v", reset, err)
	}
	if _, _, err := f.CreateLaunch(f.ctx, store.LaunchRequest{LaunchID: f.NewID(), MachineID: alpha.ID, ProjectID: p.ID, Provider: "claude", Role: "planner", StartReason: store.StartRelaunch, RequestedBy: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	if n, err := f.RoleRestartsSince(f.ctx, p.ID, "planner", 0); err != nil || n != 1 {
		t.Fatalf("failover restart count = %d, %v", n, err)
	}
	invalid := "invalid"
	if _, err := f.UpdateRole(f.ctx, role.ID, store.RoleUpdate{MachineChoice: &invalid}, owner); !protocol.IsCode(err, protocol.CodeInvalid) {
		t.Fatalf("invalid choice = %v", err)
	}
}
