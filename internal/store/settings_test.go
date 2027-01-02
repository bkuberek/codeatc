package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

// With no row, each setting has its default, and local mode turns new_machines_run_workers on.
func TestSettingsDefaults(t *testing.T) {
	f := newFixture(t)
	s, set, err := f.SettingsState(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := store.Settings{DefaultWorktreeRoot: "~/development/.worktrees", DefaultWorkerCap: 2, MemoryFloorBytes: 4 << 30, UnreadBadge: true, NoticesInInbox: true, WorkSummariesAutoRefresh: true, AutoPlacement: true, NewProjectStopIdleMinutes: 30,
		DialogOwnerGraceMinutes: 5, AnswerFirstRunDialogs: true, CommandWaitNoticeMinutes: 10, ProjectWorkerCapMax: 20, NotificationActions: true, ShowProjectSpend: true}
	if s != want || len(set) != 0 {
		t.Fatalf("settings = %+v, set %v, want %+v and none set", s, set, want)
	}
	if _, err := f.LoadSettings(f.ctx, true); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.GetSettings(f.ctx); !s.NewMachinesRunWorkers || !f.SettingsLocal() {
		t.Fatalf("local settings = %+v", s)
	}
}

// unread_badge is on with no row, turns off and on again, survives a fresh read of the table, and takes only a boolean
// (notifications.md, "The unread count outside the page").
func TestUnreadBadgeSetting(t *testing.T) {
	f := newFixture(t)
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingUnreadBadge: "no"}, owner, nil); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("a string = %v, want invalid", err)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingUnreadBadge: false}, owner, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.LoadSettings(f.ctx, false); err != nil {
		t.Fatal(err)
	}
	if s, set, _ := f.SettingsState(f.ctx); s.UnreadBadge || !slices.Contains(set, store.SettingUnreadBadge) {
		t.Fatalf("off = %+v, set %v", s, set)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingUnreadBadge: nil}, owner, nil); err != nil {
		t.Fatal(err)
	}
	if s, set, _ := f.SettingsState(f.ctx); !s.UnreadBadge || slices.Contains(set, store.SettingUnreadBadge) {
		t.Fatalf("after reset = %+v, set %v", s, set)
	}
}

// show_project_spend is on with no row, turns off, survives a fresh read of the table, resets to on, and takes only a
// boolean (console-api.md, "The Projects list").
func TestShowProjectSpendSetting(t *testing.T) {
	f := newFixture(t)
	if s, _ := f.GetSettings(f.ctx); !s.ShowProjectSpend {
		t.Fatalf("default = %+v, want on", s)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingShowProjectSpend: 1}, owner, nil); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("a number = %v, want invalid", err)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingShowProjectSpend: false}, owner, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.LoadSettings(f.ctx, false); err != nil {
		t.Fatal(err)
	}
	if s, set, _ := f.SettingsState(f.ctx); s.ShowProjectSpend || !slices.Contains(set, store.SettingShowProjectSpend) {
		t.Fatalf("off = %+v, set %v", s, set)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingShowProjectSpend: nil}, owner, nil); err != nil {
		t.Fatal(err)
	}
	if s, set, _ := f.SettingsState(f.ctx); !s.ShowProjectSpend || slices.Contains(set, store.SettingShowProjectSpend) {
		t.Fatalf("after reset = %+v, set %v", s, set)
	}
}

// A change writes only the keys whose value differs, one event with them, and the memory copy; a change that
// changes nothing writes nothing.
func TestChangeSettingsWritesOnlyWhatChanged(t *testing.T) {
	f := newFixture(t)
	changed, err := f.ChangeSettings(f.ctx, map[string]any{
		store.SettingDefaultWorkerCap: 4, store.SettingMemoryFloorBytes: int64(2 << 30),
		store.SettingNewMachinesRunWorkers: nil, // a reset of a key with no row changes nothing
	}, owner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(changed, []string{store.SettingDefaultWorkerCap, store.SettingMemoryFloorBytes}) {
		t.Fatalf("changed = %v", changed)
	}
	s, set, _ := f.SettingsState(f.ctx)
	if s.DefaultWorkerCap != 4 || s.MemoryFloorBytes != 2<<30 || !slices.Equal(set, []string{store.SettingDefaultWorkerCap, store.SettingMemoryFloorBytes}) {
		t.Fatalf("settings = %+v, set %v", s, set)
	}
	evs, _ := f.EventsOfType(f.ctx, "console.settings_changed", 0, 10)
	if len(evs) != 1 || evs[0].ActorKind != store.ActorOwner {
		t.Fatalf("events = %+v", evs)
	}
	got := jsonField(t, evs[0].Data, "changed").(map[string]any)
	if len(got) != 2 || got[store.SettingDefaultWorkerCap] != float64(4) {
		t.Fatalf("changed data = %v", got)
	}

	// The same values again: nothing is written, not even the event.
	if changed, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingDefaultWorkerCap: 4}, owner, nil); err != nil || len(changed) != 0 {
		t.Fatalf("unchanged = %v, %v", changed, err)
	}
	if n := f.countEvents(t, "console.settings_changed"); n != 1 {
		t.Fatalf("events = %d, want 1", n)
	}

	// A reset deletes the row and brings the default back, with null in the event.
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingDefaultWorkerCap: nil}, owner, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.GetSetting(f.ctx, store.SettingDefaultWorkerCap); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("row after reset: %v", err)
	}
	s, set, _ = f.SettingsState(f.ctx)
	if s.DefaultWorkerCap != store.DefaultWorkerCap || slices.Contains(set, store.SettingDefaultWorkerCap) {
		t.Fatalf("after reset = %+v, set %v", s, set)
	}

	// The memory copy agrees with a fresh read of the table.
	if _, err := f.LoadSettings(f.ctx, false); err != nil {
		t.Fatal(err)
	}
	if again, _ := f.GetSettings(f.ctx); again != s {
		t.Fatalf("reloaded %+v, memory had %+v", again, s)
	}
}

func TestChangeSettingsRefusesBadValues(t *testing.T) {
	f := newFixture(t)
	revoked := f.machine(t, "alpha")
	if err := f.RevokeMachine(f.ctx, revoked.ID, owner); err != nil {
		t.Fatal(err)
	}
	for name, patch := range map[string]map[string]any{
		"unknown key":             {"colour": "blue"},
		"cap out of range":        {store.SettingDefaultWorkerCap: 101},
		"cap of the wrong type":   {store.SettingDefaultWorkerCap: "4"},
		"floor above 1 TiB":       {store.SettingMemoryFloorBytes: int64(1<<40 + 1)},
		"wait notice above a day": {store.SettingCommandWaitNoticeMinutes: 1441},
		"wait notice below 0":     {store.SettingCommandWaitNoticeMinutes: -1},
		"zone reset":              {store.SettingTimeZone: nil},
		"zone Local":              {store.SettingTimeZone: "Local"},
		"zone unknown":            {store.SettingTimeZone: "Mars/Olympus"},
		"revoked machine":         {store.SettingDefaultCoordinatorMachine: revoked.ID},
		"unknown machine":         {store.SettingDefaultCoordinatorMachine: "01JE00000000000000000NOPE0"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := f.ChangeSettings(f.ctx, patch, owner, nil); !errors.Is(err, store.ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
	if n := f.countEvents(t, "console.settings_changed"); n != 0 {
		t.Fatalf("events = %d", n)
	}
}

// A hook runs inside the transaction with the old and new values; its error rolls the change back.
func TestChangeSettingsRunsTheHookInTheTransaction(t *testing.T) {
	f := newFixture(t)
	var seen []string
	hook := func(_ context.Context, _ *store.Tx, old, next store.Settings, changed []string) error {
		seen = changed
		if old.DefaultWorkerCap != 2 || next.DefaultWorkerCap != 5 {
			t.Errorf("old %+v, new %+v", old, next)
		}
		return errors.New("the hook refuses")
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingDefaultWorkerCap: 5}, owner, hook); err == nil {
		t.Fatal("the hook's error was not returned")
	}
	if !slices.Equal(seen, []string{store.SettingDefaultWorkerCap}) {
		t.Fatalf("hook saw %v", seen)
	}
	if _, err := f.GetSetting(f.ctx, store.SettingDefaultWorkerCap); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the row survived the rollback: %v", err)
	}
	if s, _ := f.GetSettings(f.ctx); s.DefaultWorkerCap != 2 {
		t.Fatalf("memory changed on rollback: %+v", s)
	}
	if n := f.countEvents(t, "console.settings_changed"); n != 0 {
		t.Fatalf("events = %d", n)
	}
}

// UTC usage storage allows display-zone changes before and after counting usage.
func TestTimeZoneChangesAfterUsageIsCounted(t *testing.T) {
	f := newFixture(t)
	zone, err := f.SettleTimeZone(f.ctx, "Europe/Berlin")
	if err != nil || zone != "Europe/Berlin" {
		t.Fatalf("settle = %q, %v", zone, err)
	}
	evs, _ := f.EventsOfType(f.ctx, "console.settings_changed", 0, 10)
	if len(evs) != 1 || evs[0].ActorKind != store.ActorSystem {
		t.Fatalf("settle events = %+v", evs)
	}
	// A second settle keeps the stored zone and writes nothing.
	if zone, err := f.SettleTimeZone(f.ctx, "UTC"); err != nil || zone != "Europe/Berlin" {
		t.Fatalf("second settle = %q, %v", zone, err)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingTimeZone: "Asia/Tokyo"}, owner, nil); err != nil {
		t.Fatalf("change before any rollup: %v", err)
	}
	m := f.machine(t, "alpha")
	if err := f.AddUsageMinute(f.ctx, store.UsageMinute{
		MachineID: m.ID, Provider: store.ProviderClaude, Model: "opus", MinuteAt: f.ms() / 60000 * 60000, InputTokens: 1,
	}); err != nil {
		t.Fatal(err)
	}
	// ccusage days are the machines' own and do not count.
	if counted, err := f.DaysCounted(f.ctx); err != nil || counted {
		t.Fatalf("counted before the rollup = %v, %v", counted, err)
	}
	if _, err := f.RollupUsageDaily(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.UpsertUsageDaily(f.ctx, store.UsageDaily{MachineID: m.ID, Provider: "claude", Day: "2026-12-12", Model: "opus", Source: store.SourceRollup, InputTokens: 1}); err != nil {
		t.Fatal(err)
	}
	if counted, _ := f.DaysCounted(f.ctx); !counted {
		t.Fatal("the legacy counted day is missing")
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingTimeZone: "Europe/Berlin"}, owner, nil); err != nil {
		t.Fatalf("change after the rollup: %v, want a display-zone change", err)
	}
	// Naming the zone it has is no change, and is not refused.
	if changed, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingTimeZone: "Europe/Berlin"}, owner, nil); err != nil || len(changed) != 0 {
		t.Fatalf("same zone = %v, %v", changed, err)
	}
	if s, _ := f.GetSettings(f.ctx); s.TimeZone != "Europe/Berlin" {
		t.Fatalf("zone = %q", s.TimeZone)
	}
}

func TestUTCSlotsDoNotSelectTheLegacyStartupZone(t *testing.T) {
	f := newFixture(t)
	if err := f.AddUsageMinute(f.ctx, store.UsageMinute{MachineID: "alpha", Provider: "claude", Model: "example", MinuteAt: f.ms() / 60000 * 60000, InputTokens: 1}); err != nil {
		t.Fatal(err)
	}
	zone, stored, counted, err := f.SettleTimeZoneByDefault(f.ctx, func(legacy bool) string {
		if legacy {
			return "America/New_York"
		}
		return "Asia/Tokyo"
	})
	if err != nil || !stored || counted || zone != "Asia/Tokyo" {
		t.Fatalf("slots selected a legacy default: %s %v %v, %v", zone, stored, counted, err)
	}
}

// The rollup groups days in the stored zone, and refuses to run with none.
func TestRollupNeedsAZone(t *testing.T) {
	f := newFixture(t)
	if _, err := f.RollupUsageDaily(f.ctx); !errors.Is(err, store.ErrNoTimeZone) {
		t.Fatalf("rollup with no zone = %v", err)
	}
	if err := f.CheckTimeZone(f.ctx, "Pacific/Chatham"); err != nil {
		t.Fatalf("a zone the binary loads: %v", err)
	}
	if err := f.CheckTimeZone(f.ctx, "Local"); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("Local = %v", err)
	}
}

// The default coordinator machine is the setting while it names a live machine, else the only live machine.
func TestDefaultCoordinatorMachine(t *testing.T) {
	f := newFixture(t)
	if _, err := f.DefaultCoordinatorMachine(f.ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("no machine: %v", err)
	}
	alpha := f.machine(t, "alpha")
	if m, err := f.DefaultCoordinatorMachine(f.ctx); err != nil || m.ID != alpha.ID {
		t.Fatalf("the only machine = %v, %v", m.ID, err)
	}
	beta := f.machine(t, "beta")
	if _, err := f.DefaultCoordinatorMachine(f.ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("two machines and no setting: %v", err)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingDefaultCoordinatorMachine: beta.ID}, owner, nil); err != nil {
		t.Fatal(err)
	}
	if m, err := f.DefaultCoordinatorMachine(f.ctx); err != nil || m.ID != beta.ID {
		t.Fatalf("the setting = %v, %v", m.ID, err)
	}
	// A revoked machine counts as no row.
	if err := f.RevokeMachine(f.ctx, beta.ID, owner); err != nil {
		t.Fatal(err)
	}
	if m, err := f.DefaultCoordinatorMachine(f.ctx); err != nil || m.ID != alpha.ID {
		t.Fatalf("after revoking the setting's machine = %v, %v", m.ID, err)
	}
}

func TestSetWorkerCap(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	if m.WorkerCap != nil {
		t.Fatalf("a new machine has a cap: %v", *m.WorkerCap)
	}
	s, _ := f.GetSettings(f.ctx)
	if store.EffectiveWorkerCap(m, s) != store.DefaultWorkerCap {
		t.Fatal("the effective cap is not the default")
	}
	got, err := f.SetWorkerCap(f.ctx, m.ID, ptr(6), owner)
	if err != nil || got.WorkerCap == nil || *got.WorkerCap != 6 || store.EffectiveWorkerCap(got, s) != 6 {
		t.Fatalf("set = %+v, %v", got.WorkerCap, err)
	}
	// The value it has: nothing written.
	if _, err := f.SetWorkerCap(f.ctx, m.ID, ptr(6), owner); err != nil {
		t.Fatal(err)
	}
	if _, err := f.SetWorkerCap(f.ctx, m.ID, nil, owner); err != nil {
		t.Fatal(err)
	}
	evs, _ := f.EventsOfType(f.ctx, "machine.worker_cap_changed", 0, 10)
	if len(evs) != 2 || jsonField(t, evs[0].Data, "worker_cap") != float64(6) || jsonField(t, evs[1].Data, "worker_cap") != nil {
		t.Fatalf("events = %+v", evs)
	}
	if _, err := f.SetWorkerCap(f.ctx, m.ID, ptr(101), owner); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("cap 101 = %v", err)
	}
	if _, err := f.SetWorkerCap(f.ctx, "01JE00000000000000000NOPE0", ptr(1), owner); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown machine = %v", err)
	}
	if err := f.RevokeMachine(f.ctx, m.ID, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := f.SetWorkerCap(f.ctx, m.ID, ptr(1), owner); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("revoked machine = %v", err)
	}
}

// A new machine takes new_machines_run_workers; in fleet mode registration changes no project.
func TestRegistrationTakesNewMachinesRunWorkers(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "empty")
	if m := f.machine(t, "alpha"); m.AllowWorkers {
		t.Fatal("fleet default: a new machine runs workers")
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingNewMachinesRunWorkers: true}, owner, nil); err != nil {
		t.Fatal(err)
	}
	if m := f.machine(t, "beta"); !m.AllowWorkers {
		t.Fatal("the setting is on: a new machine does not run workers")
	}
	if got, _ := f.GetProject(f.ctx, p.ID); len(got.AllowedMachineIDs) != 0 {
		t.Fatalf("fleet mode changed a project: %v", got.AllowedMachineIDs)
	}
}

// In local mode a machine that registers with allow_workers on joins every project whose list is empty or names
// only revoked machines, with project.updated by the system (data-model.md, "Projects").
func TestLocalRegistrationFillsAllowedMachines(t *testing.T) {
	f := newFixture(t)
	if _, err := f.LoadSettings(f.ctx, true); err != nil {
		t.Fatal(err)
	}
	empty := f.project(t, "empty") // created before atcd enrolled: no machine yet
	old := f.machine(t, "alpha")
	if !old.AllowWorkers {
		t.Fatal("local default: a new machine does not run workers")
	}
	if got, _ := f.GetProject(f.ctx, empty.ID); !slices.Equal(got.AllowedMachineIDs, []string{old.ID}) {
		t.Fatalf("after the first enrollment = %v", got.AllowedMachineIDs)
	}
	kept, err := f.CreateProject(f.ctx, store.NewProject{Slug: "kept", Name: "kept"}, owner)
	if err != nil || !slices.Equal(kept.AllowedMachineIDs, []string{old.ID}) {
		t.Fatalf("a project created after enrollment = %v, %v", kept.AllowedMachineIDs, err)
	}

	// A reinstall: the old machine is revoked and a new one enrolls.
	if err := f.RevokeMachine(f.ctx, old.ID, owner); err != nil {
		t.Fatal(err)
	}
	other, err := f.CreateProject(f.ctx, store.NewProject{Slug: "other", Name: "other", AllowedMachineIDs: []string{}}, owner)
	if err != nil {
		t.Fatal(err)
	}
	before := f.countEvents(t, "project.updated")
	fresh := f.machine(t, "beta")
	for _, id := range []string{empty.ID, kept.ID, other.ID} {
		got, _ := f.GetProject(f.ctx, id)
		if !slices.Contains(got.AllowedMachineIDs, fresh.ID) {
			t.Errorf("project %s = %v, want it to hold %s", got.Slug, got.AllowedMachineIDs, fresh.ID)
		}
	}
	if n := f.countEvents(t, "project.updated") - before; n != 3 {
		t.Fatalf("project.updated events = %d, want 3", n)
	}

	// A project that names a live machine is the owner's choice and is left alone.
	third := f.machine(t, "gamma")
	if got, _ := f.GetProject(f.ctx, other.ID); slices.Contains(got.AllowedMachineIDs, third.ID) {
		t.Fatalf("a project with a live machine was changed: %v", got.AllowedMachineIDs)
	}
	evs, _ := f.EventsOfType(f.ctx, "project.updated", 0, 100)
	if last := evs[len(evs)-1]; last.ActorKind != store.ActorSystem {
		t.Fatalf("actor = %s", last.ActorKind)
	}
}

// SettleTimeZoneByDefault picks the zone once, told whether days were counted, stores it with one event, and never
// changes a stored zone.
func TestSettleTimeZoneByDefault(t *testing.T) {
	f := newFixture(t)
	var told []bool
	pick := func(counted bool) string {
		told = append(told, counted)
		if counted {
			return "America/New_York"
		}
		return "Asia/Tokyo"
	}
	zone, stored, counted, err := f.SettleTimeZoneByDefault(f.ctx, pick)
	if err != nil || zone != "Asia/Tokyo" || !stored || counted || len(told) != 1 || told[0] {
		t.Fatalf("first settle = %q %v %v %v, told %v", zone, stored, counted, err, told)
	}
	if s, _ := f.GetSettings(f.ctx); s.TimeZone != "Asia/Tokyo" {
		t.Fatalf("the memory copy = %q", s.TimeZone)
	}
	zone, stored, _, err = f.SettleTimeZoneByDefault(f.ctx, pick)
	if err != nil || zone != "Asia/Tokyo" || stored || len(told) != 1 {
		t.Fatalf("second settle = %q %v %v, told %v", zone, stored, err, told)
	}
	if evs, _ := f.EventsOfType(f.ctx, "console.settings_changed", 0, 10); len(evs) != 1 {
		t.Fatalf("events = %d", len(evs))
	}
	// A zone the pick gets wrong stores nothing.
	g := newFixture(t)
	if _, _, _, err := g.SettleTimeZoneByDefault(g.ctx, func(bool) string { return "Local" }); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("Local = %v", err)
	}
	if s, _ := g.GetSettings(g.ctx); s.TimeZone != "" {
		t.Fatalf("stored %q", s.TimeZone)
	}
}

// The console's defaults for new projects (console-api.md, "Settings"): new_project_economy takes only an economy
// object the registry accepts, new_project_stop_idle_workers_after_minutes 0 to 10080, and both survive a fresh read.
func TestNewProjectDefaultsSettings(t *testing.T) {
	f := newFixture(t)
	for _, bad := range []map[string]any{
		{store.SettingNewProjectEconomy: json.RawMessage(`{"nope": 1}`)},
		{store.SettingNewProjectEconomy: json.RawMessage(`{"digest_hold_minutes": -1}`)},
		{store.SettingNewProjectEconomy: json.RawMessage(`[1]`)},
		{store.SettingNewProjectEconomy: "{}"},
		{store.SettingNewProjectStopIdle: 10081},
	} {
		if _, err := f.ChangeSettings(f.ctx, bad, owner, nil); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("%v = %v, want invalid", bad, err)
		}
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{
		store.SettingNewProjectEconomy:  json.RawMessage(`{"digest_hold_minutes":30,"preset":"economy"}`),
		store.SettingNewProjectStopIdle: 10,
	}, owner, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.LoadSettings(f.ctx, false); err != nil {
		t.Fatal(err)
	}
	s, set, _ := f.SettingsState(f.ctx)
	if e := store.ParseEconomy(json.RawMessage(s.NewProjectEconomy)); e.DigestHoldMinutes != 30 || e.Preset != store.PresetEconomy ||
		s.NewProjectStopIdleMinutes != 10 || !slices.Contains(set, store.SettingNewProjectEconomy) {
		t.Fatalf("settings = %+v, set %v", s, set)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingNewProjectEconomy: nil, store.SettingNewProjectStopIdle: nil}, owner, nil); err != nil {
		t.Fatal(err)
	}
	if s, _, _ := f.SettingsState(f.ctx); s.NewProjectEconomy != "" || s.NewProjectStopIdleMinutes != 30 {
		t.Fatalf("after reset = %+v", s)
	}
}

// A merge patch of new_project_economy merges with the stored object inside the transaction that writes it, so
// patches that race each lose no key (review of G30-E6).
func TestNewProjectEconomyMergePatchesDoNotLoseKeys(t *testing.T) {
	f := newFixture(t)
	patches := []string{`{"digest_hold_minutes":30}`, `{"digest_max_items":4}`, `{"reuse_below_tokens":50000}`, `{"coordinator_compact_above_tokens":150000}`}
	var wg sync.WaitGroup
	errs := make([]error, len(patches))
	for i, p := range patches {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = f.ChangeSettings(f.ctx, map[string]any{store.SettingNewProjectEconomy: store.EconomyMergePatch(p)}, owner, nil)
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("patch %s: %v", patches[i], err)
		}
	}
	s, _, _ := f.SettingsState(f.ctx)
	if e := store.ParseEconomy(json.RawMessage(s.NewProjectEconomy)); e.DigestHoldMinutes != 30 || e.DigestMaxItems != 4 || e.ReuseBelowTokens != 50000 || e.CoordinatorCompactAboveTokens != 150000 {
		t.Fatalf("after the merges = %s", s.NewProjectEconomy)
	}
	// Nulls return every key to its default, and an object left empty is no row.
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingNewProjectEconomy: store.EconomyMergePatch(`{"digest_hold_minutes":null,"digest_max_items":null,"reuse_below_tokens":null,"coordinator_compact_above_tokens":null}`)}, owner, nil); err != nil {
		t.Fatal(err)
	}
	if s, set, _ := f.SettingsState(f.ctx); s.NewProjectEconomy != "" || slices.Contains(set, store.SettingNewProjectEconomy) {
		t.Fatalf("after the nulls = %q, set %v", s.NewProjectEconomy, set)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingNewProjectEconomy: store.EconomyMergePatch(`{"nope":1}`)}, owner, nil); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("an unknown key = %v, want invalid", err)
	}
}

// dialog_owner_grace_minutes takes 0 to 1440 and answer_first_run_dialogs a boolean; both survive a fresh read of the
// table, and a reset gives their defaults back (terminal.md, "First-run dialogs").
func TestFirstRunDialogSettings(t *testing.T) {
	f := newFixture(t)
	for _, v := range []any{-1, 1441, "5"} {
		if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingDialogOwnerGraceMinutes: v}, owner, nil); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("grace %v = %v, want invalid", v, err)
		}
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingAnswerFirstRunDialogs: "off"}, owner, nil); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("a string = %v, want invalid", err)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingDialogOwnerGraceMinutes: 0, store.SettingAnswerFirstRunDialogs: false}, owner, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.LoadSettings(f.ctx, false); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.GetSettings(f.ctx); s.DialogOwnerGraceMinutes != 0 || s.AnswerFirstRunDialogs {
		t.Fatalf("changed = %+v", s)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingDialogOwnerGraceMinutes: nil, store.SettingAnswerFirstRunDialogs: nil}, owner, nil); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.GetSettings(f.ctx); s.DialogOwnerGraceMinutes != store.DefaultDialogOwnerGraceMinutes || !s.AnswerFirstRunDialogs {
		t.Fatalf("after reset = %+v", s)
	}
}
