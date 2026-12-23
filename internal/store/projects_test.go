package store_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestCreateProjectDefaults(t *testing.T) {
	f := newFixture(t)
	alpha, beta := f.machine(t, "alpha"), f.machine(t, "beta")
	f.machine(t, "gamma")
	for _, m := range []store.Machine{alpha, beta} {
		if err := f.SetAllowWorkers(f.ctx, m.ID, true, owner); err != nil {
			t.Fatal(err)
		}
	}
	p, err := f.CreateProject(f.ctx, store.NewProject{Slug: "ropeshift", Name: "RopeShift"}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if p.HomeRepositoryID != nil || p.Autonomy != store.AutonomyManual || p.MergePolicy != store.MergeOwner || p.Paused ||
		p.MaxWorkers != 3 || p.SubscriptionCeilingPct != 80 || p.ClaudePermissionMode != "default" || p.CoordinatorBrief != "" ||
		p.TrackerKind != "none" || p.TrackerRef != nil || p.MemoryKind != "none" || p.MemoryRef != nil || p.BriefTemplate != "" {
		t.Fatalf("project = %+v", p)
	}
	want := []string{alpha.ID, beta.ID} // the live machines marked for workers, by name
	if !slices.Equal(p.AllowedMachineIDs, want) {
		t.Fatalf("allowed machines = %v, want the machines marked for workers %v", p.AllowedMachineIDs, want)
	}
	f.hasEvents(t, store.SubjectProject, p.ID, "project.created")
	if got, err := f.GetProjectBySlug(f.ctx, "ropeshift"); err != nil || got.ID != p.ID {
		t.Fatalf("GetProjectBySlug = %v, %v", got.ID, err)
	}

	// An explicit empty list is kept as given.
	q, err := f.CreateProject(f.ctx, store.NewProject{Slug: "solo", Name: "Solo",
		AllowedMachineIDs: []string{}, MaxWorkers: ptr(0), Autonomy: store.AutonomySupervised, SubscriptionCeilingPct: 50}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.AllowedMachineIDs) != 0 || q.MaxWorkers != 0 || q.Autonomy != store.AutonomySupervised || q.SubscriptionCeilingPct != 50 {
		t.Fatalf("project = %+v", q)
	}
}

func TestCreateProjectConstraints(t *testing.T) {
	f := newFixture(t)
	f.project(t, "dup")
	tests := map[string]struct {
		p    store.NewProject
		want error
	}{
		"duplicate slug":   {store.NewProject{Slug: "dup", Name: "x"}, store.ErrConflict},
		"bad slug":         {store.NewProject{Slug: "Bad Slug", Name: "x"}, store.ErrInvalid},
		"too many workers": {store.NewProject{Slug: "w", Name: "x", MaxWorkers: ptr(21)}, store.ErrInvalid},
		"bad autonomy":     {store.NewProject{Slug: "a", Name: "x", Autonomy: "reckless"}, store.ErrInvalid},
		"bad ceiling":      {store.NewProject{Slug: "c", Name: "x", SubscriptionCeilingPct: 101}, store.ErrInvalid},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := f.CreateProject(f.ctx, tt.p, owner); !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestUpdateProjectWritesChangedColumns(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "ropeshift")
	f.clock.Advance(1000)
	got, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{
		Name: ptr("RopeShift 2"), TrackerKind: ptr("beads"), TrackerRef: ptr("ropeshift"), MaxWorkers: ptr(5),
		AllowedMachineIDs: ptr([]string{"a", "b"}), CoordinatorProvider: ptr("claude"),
	}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "RopeShift 2" || got.TrackerKind != "beads" || *got.TrackerRef != "ropeshift" || got.MaxWorkers != 5 || len(got.AllowedMachineIDs) != 2 ||
		*got.CoordinatorProvider != "claude" || got.HomeRepositoryID == nil || got.UpdatedAt != f.ms() {
		t.Fatalf("project = %+v", got)
	}
	evs, _ := f.EventsOfType(f.ctx, "project.updated", 0, 10)
	if len(evs) != 1 || jsonField(t, evs[0].Data, "name") != "RopeShift 2" || jsonField(t, evs[0].Data, "home_repository_id") != nil {
		t.Fatalf("project.updated = %+v", evs)
	}
	// An empty patch writes nothing.
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{}, owner); err != nil {
		t.Fatal(err)
	}
	if n := f.countEvents(t, "project.updated"); n != 1 {
		t.Fatalf("project.updated events = %d, want 1", n)
	}
	if _, err := f.UpdateProject(f.ctx, "missing", store.ProjectUpdate{Name: ptr("x")}, owner); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing project: %v", err)
	}
}

// A project's colour is stored in lowercase. Naming the colour it has writes nothing, and a change of the colour
// alone moves no machine's desired state.
func TestProjectColor(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p, err := f.CreateProject(f.ctx, store.NewProject{Slug: "tinted", Name: "Tinted", Color: " #ABCDEF "}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if p.Color == nil || *p.Color != "#abcdef" {
		t.Fatalf("created color = %v, want #abcdef", p.Color)
	}
	created, _ := f.EventsOfType(f.ctx, "project.created", 0, 10)
	if len(created) != 1 || jsonField(t, created[0].Data, "color") != "#abcdef" {
		t.Fatalf("project.created = %+v", created)
	}
	if plain := f.project(t, "plain"); plain.Color != nil {
		t.Fatalf("a project made without a colour has %q", *plain.Color)
	}
	for _, bad := range []string{"red", "#abc", "#12345g", "abcdef", "#1234567"} {
		if _, err := f.CreateProject(f.ctx, store.NewProject{Slug: "bad", Name: "Bad", Color: bad}, owner); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("create with color %q: %v, want ErrInvalid", bad, err)
		}
		if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{Color: ptr(bad)}, owner); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("update with color %q: %v, want ErrInvalid", bad, err)
		}
	}

	rev := func() int64 {
		t.Helper()
		got, err := f.GetMachine(f.ctx, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.DesiredRev
	}
	before := rev()
	f.clock.Advance(1000)
	got, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{Color: ptr("#D97757")}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if got.Color == nil || *got.Color != "#d97757" || got.UpdatedAt != f.ms() {
		t.Fatalf("after the change: color %v, updated_at %d", got.Color, got.UpdatedAt)
	}
	if rev() != before {
		t.Error("a change of the colour alone moved the machine's desired revision")
	}
	evs, _ := f.EventsOfType(f.ctx, "project.updated", 0, 10)
	if len(evs) != 1 || jsonField(t, evs[0].Data, "color") != "#d97757" {
		t.Fatalf("project.updated = %+v", evs)
	}

	// The colour it has, in either case, writes nothing; with another field, only that field is written.
	f.clock.Advance(1000)
	updatedAt := got.UpdatedAt
	got, err = f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{Color: ptr("#d97757")}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{Color: ptr("#D97757")}, owner); err != nil {
		t.Fatal(err)
	}
	if n := f.countEvents(t, "project.updated"); n != 1 || got.UpdatedAt != updatedAt {
		t.Fatalf("an unchanged colour wrote: %d project.updated, updated_at %d (was %d)", n, got.UpdatedAt, updatedAt)
	}
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{Color: ptr("#d97757"), Name: ptr("Tinted 2")}, owner); err != nil {
		t.Fatal(err)
	}
	evs, _ = f.EventsOfType(f.ctx, "project.updated", 0, 10)
	if _, named := jsonFieldOK(t, evs[len(evs)-1].Data, "color"); len(evs) != 2 || named {
		t.Fatalf("project.updated with an unchanged colour = %s", evs[len(evs)-1].Data)
	}
	if rev() == before {
		t.Error("a change of the name did not move the machine's desired revision")
	}

	// An empty string clears it, once.
	got, err = f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{Color: ptr("")}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if got.Color != nil {
		t.Fatalf("cleared color = %q", *got.Color)
	}
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{Color: ptr("")}, owner); err != nil {
		t.Fatal(err)
	}
	evs, _ = f.EventsOfType(f.ctx, "project.updated", 0, 10)
	if value, named := jsonFieldOK(t, evs[len(evs)-1].Data, "color"); len(evs) != 3 || !named || value != nil {
		t.Fatalf("clearing the colour: %d events, the last %s", len(evs), evs[len(evs)-1].Data)
	}
}

func TestSetAutonomyAndPauseCancelPendingApprovals(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "ropeshift")
	pending := func(launchID string) store.Approval {
		t.Helper()
		a, _, err := f.CreateApproval(f.ctx, store.NewApproval{ProjectID: p.ID, LaunchID: launchID, Request: []byte(`{"machine":"` + m.ID + `"}`)})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}

	a1 := pending("l1")
	got, err := f.SetAutonomy(f.ctx, p.ID, store.AutonomySupervised, owner)
	if err != nil || got.Autonomy != store.AutonomySupervised {
		t.Fatalf("SetAutonomy = %v, %v", got.Autonomy, err)
	}
	if a, _ := f.GetApproval(f.ctx, a1.ID); a.State != store.ApprovalPending {
		t.Fatalf("approval = %s: supervised must keep pending approvals", a.State)
	}
	if _, err := f.SetAutonomy(f.ctx, p.ID, store.AutonomySupervised, owner); err != nil {
		t.Fatal(err)
	}
	if n := f.countEvents(t, "project.autonomy_changed"); n != 1 {
		t.Fatalf("autonomy events = %d, want 1 (setting the same level is a no-op)", n)
	}
	if _, err := f.SetAutonomy(f.ctx, p.ID, "reckless", owner); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("bad level: %v", err)
	}

	// Pausing cancels.
	if _, err := f.SetPaused(f.ctx, p.ID, true, owner); err != nil {
		t.Fatal(err)
	}
	if a, _ := f.GetApproval(f.ctx, a1.ID); a.State != store.ApprovalCanceled {
		t.Fatalf("approval after pause = %s, want canceled", a.State)
	}
	if got, _ := f.SetPaused(f.ctx, p.ID, true, owner); !got.Paused {
		t.Fatal("pause was undone")
	}
	if _, err := f.SetPaused(f.ctx, p.ID, false, owner); err != nil {
		t.Fatal(err)
	}
	f.hasEvents(t, store.SubjectProject, p.ID, "project.created", "project.autonomy_changed", "project.paused", "project.resumed")
	if n := f.countEvents(t, "project.paused"); n != 1 {
		t.Fatalf("paused events = %d, want 1", n)
	}

	// Setting manual cancels too.
	a2 := pending("l2")
	if _, err := f.SetAutonomy(f.ctx, p.ID, store.AutonomyManual, owner); err != nil {
		t.Fatal(err)
	}
	if a, _ := f.GetApproval(f.ctx, a2.ID); a.State != store.ApprovalCanceled {
		t.Fatalf("approval after manual = %s, want canceled", a.State)
	}
	evs, _ := f.EventsOfType(f.ctx, "approval.canceled", 0, 10)
	if len(evs) != 2 || evs[0].ActorKind != store.ActorSystem {
		t.Fatalf("approval.canceled events = %+v", evs)
	}
}

func TestStopProjectWorkers(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p, other := f.project(t, "ropeshift"), f.project(t, "other")
	w1 := f.started(t, m.ID, p.ID, 1)
	w2 := f.launch(t, m.ID, p.ID) // not started yet: ends at once
	foreign := f.started(t, m.ID, other.ID, 2)
	obs := f.observed(t, m.ID, 3)
	if _, err := f.UpdateSession(f.ctx, obs.LaneID, store.SessionUpdate{ProjectID: &p.ID}); err != nil {
		t.Fatal(err)
	}

	lanes, err := f.StopProjectWorkers(f.ctx, p.ID, owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(lanes) != 2 || !slices.Contains(lanes, w1.LaneID) || !slices.Contains(lanes, w2.LaneID) {
		t.Fatalf("stopped lanes = %v", lanes)
	}
	if s, _ := f.GetSession(f.ctx, w1.LaneID); s.StopRequestedAt == nil || *s.StopMode != store.StopGraceful {
		t.Fatalf("worker 1 = %+v", s)
	}
	if s, _ := f.GetSession(f.ctx, w2.LaneID); s.State != store.StateEnded {
		t.Fatalf("worker 2 = %s", s.State)
	}
	for _, id := range []string{foreign.LaneID, obs.LaneID} {
		if s, _ := f.GetSession(f.ctx, id); s.StopRequestedAt != nil {
			t.Fatalf("session %s was asked to stop", id)
		}
	}
	evs, _ := f.EventsOfType(f.ctx, "project.workers_stopped", 0, 10)
	if len(evs) != 1 || evs[0].ActorID != owner {
		t.Fatalf("workers_stopped = %+v", evs)
	}
	if _, err := f.StopProjectWorkers(f.ctx, "missing", owner); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing project: %v", err)
	}
}

func TestRepositoriesAndTheirCheckouts(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "widget")
	home, err := f.HomeRepository(f.ctx, p)
	if err != nil || p.HomeRepositoryID == nil || *p.HomeRepositoryID != home.ID || home.Slug != "widget" || home.DefaultBranch != "main" {
		t.Fatalf("home = %+v, %v; project home %v", home, err, p.HomeRepositoryID)
	}
	site, err := f.CreateRepository(f.ctx, p.ID, store.NewRepository{RepoURL: "git@github.com:example/Widget_Website.git"}, owner)
	if err != nil || site.Slug != "widget-website" || site.Name != "widget-website" {
		t.Fatalf("second repository = %+v, %v", site, err)
	}
	if _, err := f.CreateRepository(f.ctx, p.ID, store.NewRepository{Slug: "widget-website", RepoURL: "x/y"}, owner); !protocol.IsCode(err, protocol.CodeInvalid) {
		t.Fatalf("duplicate slug: %v", err)
	}
	if list, _ := f.ListRepositories(f.ctx, p.ID); len(list) != 2 || list[0].ID != home.ID || list[1].ID != site.ID {
		t.Fatalf("repositories = %+v", list)
	}
	if got, err := f.FindRepository(f.ctx, p.ID, "widget-website"); err != nil || got.ID != site.ID {
		t.Fatalf("by slug = %+v, %v", got, err)
	}

	if path, ok, err := f.RepositoryCheckoutPath(f.ctx, site, m.ID, "/home/user"); err != nil || !ok || path != "/home/user/development/example/Widget_Website" {
		t.Fatalf("default path = %q ok=%v err=%v", path, ok, err)
	}
	if _, ok, _ := f.RepositoryCheckoutPath(f.ctx, site, m.ID, ""); ok {
		t.Fatal("a default path without a home")
	}
	if err := f.SetRepositoryCheckout(f.ctx, site.ID, m.ID, "/srv/site", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.SetRepositoryCheckout(f.ctx, site.ID, m.ID, "/srv/site2", ""); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if path, ok, err := f.RepositoryCheckoutPath(f.ctx, site, m.ID, "/home/user"); err != nil || !ok || path != "/srv/site2" {
		t.Fatalf("path = %q ok=%v err=%v", path, ok, err)
	}
	if list, _ := f.ListRepositoryCheckouts(f.ctx, site.ID); len(list) != 1 {
		t.Fatalf("checkouts = %+v", list)
	}
	if err := f.SetRepositoryCheckout(f.ctx, site.ID, m.ID, "relative/path", ""); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("relative path: %v", err)
	}
	if err := f.SetRepositoryCheckout(f.ctx, site.ID, "missing", "/x", ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown machine: %v", err)
	}
	if err := f.DeleteRepositoryCheckout(f.ctx, site.ID, m.ID, ""); err != nil {
		t.Fatal(err)
	}

	// The home moves when asked, and to the oldest one left when the home goes.
	if p, err = f.SetHomeRepository(f.ctx, p.ID, site.ID, owner); err != nil || *p.HomeRepositoryID != site.ID {
		t.Fatalf("set home = %v, %v", p.HomeRepositoryID, err)
	}
	if err := f.DeleteRepository(f.ctx, site.ID, owner); err != nil {
		t.Fatal(err)
	}
	if p, _ = f.GetProject(f.ctx, p.ID); p.HomeRepositoryID == nil || *p.HomeRepositoryID != home.ID {
		t.Fatalf("home after removal = %v", p.HomeRepositoryID)
	}
	updated, err := f.UpdateRepository(f.ctx, home.ID, store.RepositoryUpdate{DefaultBranch: ptr("develop")}, owner)
	if err != nil || updated.DefaultBranch != "develop" {
		t.Fatalf("update = %+v, %v", updated, err)
	}
}

func TestArchiveAndCoordinatorLane(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "ropeshift")
	keep := f.project(t, "keep")
	s := f.started(t, m.ID, p.ID, 1)
	if err := f.SetCoordinatorLane(f.ctx, p.ID, s.LaneID); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetProject(f.ctx, p.ID); got.CoordinatorLaneID == nil || *got.CoordinatorLaneID != s.LaneID {
		t.Fatalf("coordinator lane = %v", got.CoordinatorLaneID)
	}
	if err := f.SetCoordinatorLane(f.ctx, p.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetProject(f.ctx, p.ID); got.CoordinatorLaneID != nil {
		t.Fatalf("coordinator lane = %v, want cleared", got.CoordinatorLaneID)
	}
	if err := f.SetCoordinatorLane(f.ctx, "missing", "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing project: %v", err)
	}
	if err := f.ArchiveProject(f.ctx, p.ID, owner); err != nil {
		t.Fatal(err)
	}
	if err := f.ArchiveProject(f.ctx, p.ID, owner); err != nil {
		t.Fatalf("second archive: %v", err)
	}
	if live, _ := f.ListProjects(f.ctx, false); len(live) != 1 || live[0].ID != keep.ID {
		t.Fatalf("live projects = %+v", live)
	}
	if all, _ := f.ListProjects(f.ctx, true); len(all) != 2 {
		t.Fatalf("all projects = %d", len(all))
	}
	if err := f.ArchiveProject(f.ctx, "missing", owner); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("archive of a missing project: %v", err)
	}
}

func TestHandsOffSwitchAndSettings(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "ropeshift")
	if on, err := f.HandsOff(f.ctx); err != nil || on {
		t.Fatalf("default hands-off = %v, %v", on, err)
	}
	a, _, err := f.CreateApproval(f.ctx, store.NewApproval{ProjectID: p.ID, LaunchID: "l1", Request: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetHandsOff(f.ctx, true, owner); err != nil {
		t.Fatal(err)
	}
	if on, _ := f.HandsOff(f.ctx); !on {
		t.Fatal("hands-off is not on")
	}
	if got, _ := f.GetApproval(f.ctx, a.ID); got.State != store.ApprovalCanceled {
		t.Fatalf("approval under hands-off = %s", got.State)
	}
	if err := f.SetHandsOff(f.ctx, true, owner); err != nil {
		t.Fatal(err)
	}
	if err := f.SetHandsOff(f.ctx, false, owner); err != nil {
		t.Fatal(err)
	}
	f.hasEvents(t, store.SubjectConsole, store.ConsoleSubjectID, "console.hands_off_changed", "console.hands_off_changed")
	if n := len(f.eventTypes(t, store.SubjectConsole, store.ConsoleSubjectID)); n != 2 {
		t.Fatalf("hands-off events = %d, want 2 (the repeat is a no-op)", n)
	}

	if _, err := f.GetSetting(f.ctx, store.SettingTestedVersions); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing setting: %v", err)
	}
	if err := f.SetSetting(f.ctx, store.SettingTestedVersions, map[string]string{"claude": "2.1.346"}, owner); err != nil {
		t.Fatal(err)
	}
	if err := f.SetSetting(f.ctx, store.SettingTestedVersions, map[string]string{"claude": "2.1.400"}, owner); err != nil {
		t.Fatal(err)
	}
	raw, err := f.GetSetting(f.ctx, store.SettingTestedVersions)
	if err != nil || jsonField(t, raw, "claude") != "2.1.400" {
		t.Fatalf("setting = %s, %v", raw, err)
	}
}

// A patch is compared with the stored row: a field equal to its stored value is no change, a patch that changes
// nothing writes nothing (no update, no event, no new revision), and the event names only the changed columns.
func TestUpdateProjectWritesOnlyWhatChanged(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "ropeshift")
	f.clock.Advance(1000)
	p, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{
		TrackerKind: ptr("beads"), TrackerRef: ptr("ropeshift"), MemoryKind: ptr("engram"), MemoryRef: ptr("rs"),
		CoordinatorProvider: ptr("claude"), WorkerPrompt: ptr("Be brief."), MaxWorkers: ptr(4),
		AllowedMachineIDs: ptr([]string{"a", "b"}),
	}, owner)
	if err != nil {
		t.Fatal(err)
	}
	updatedAt := p.UpdatedAt

	// The whole project again, as the Settings dialog sends it on a save that changed nothing.
	same := store.ProjectUpdate{
		Name: ptr(p.Name), TrackerKind: ptr(p.TrackerKind), TrackerRef: p.TrackerRef, MemoryKind: ptr(p.MemoryKind),
		MemoryRef: p.MemoryRef, BriefTemplate: ptr(p.BriefTemplate), MergePolicy: ptr(p.MergePolicy),
		CoordinatorProvider: p.CoordinatorProvider, CoordinatorModel: ptr(""), CoordinatorMachineID: ptr(""),
		CoordinatorBrief: ptr(p.CoordinatorBrief), CoordinatorPrompt: ptr(p.CoordinatorPrompt), WorkerPrompt: ptr(p.WorkerPrompt),
		MaxWorkers: ptr(p.MaxWorkers), LaunchesPerHour: ptr(p.LaunchesPerHour), AllowedMachineIDs: ptr([]string{"a", "b"}),
		SubscriptionCeilingPct: ptr(p.SubscriptionCeilingPct), ClaudePermissionMode: ptr(p.ClaudePermissionMode),
		CodexPermissionMode: ptr(p.CodexPermissionMode),
	}
	f.clock.Advance(1000)
	got, err := f.UpdateProject(f.ctx, p.ID, same, owner)
	if err != nil {
		t.Fatal(err)
	}
	if got.UpdatedAt != updatedAt || got.Name != p.Name || *got.TrackerRef != "ropeshift" || got.WorkerPrompt != "Be brief." {
		t.Fatalf("a patch that changes nothing changed the project: %+v", got)
	}
	if n := f.countEvents(t, "project.updated"); n != 1 {
		t.Fatalf("project.updated events = %d, want 1: a patch that changes nothing writes no event", n)
	}

	// One field differs among equal ones: only it is written and named.
	same.Name = ptr("RopeShift 2")
	if got, err = f.UpdateProject(f.ctx, p.ID, same, owner); err != nil {
		t.Fatal(err)
	}
	if got.Name != "RopeShift 2" || got.UpdatedAt != f.ms() {
		t.Fatalf("project = %+v", got)
	}
	evs, err := f.EventsOfType(f.ctx, "project.updated", 0, 10)
	if err != nil || len(evs) != 2 {
		t.Fatalf("project.updated = %+v, %v", evs, err)
	}
	var changed map[string]any
	for _, ev := range evs {
		var data map[string]any
		if err := json.Unmarshal(ev.Data, &data); err != nil {
			t.Fatal(err)
		}
		if data["name"] != nil {
			changed = data
		}
	}
	if len(changed) != 1 || changed["name"] != "RopeShift 2" {
		t.Fatalf("project.updated names %v, want only name", changed)
	}
}
