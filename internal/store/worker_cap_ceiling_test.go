package store_test

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// X166: the ceiling of a project's and a stream's max_workers is the project_worker_cap_max runtime setting, 20 with no
// row, from 1 to 1000 (data-model.md, "Settings").

// capRefused fails unless err is the ceiling's refusal: 400 invalid naming max_workers and the setting.
func capRefused(t *testing.T, err error, what string) {
	t.Helper()
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code() != protocol.CodeInvalid || !strings.Contains(pe.Error(), "max_workers") ||
		!strings.Contains(pe.Error(), store.SettingProjectWorkerCapMax) {
		t.Fatalf("%s: err = %v, want invalid naming max_workers and %s", what, err, store.SettingProjectWorkerCapMax)
	}
}

func setCapMax(t *testing.T, f *fixture, v any) {
	t.Helper()
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingProjectWorkerCapMax: v}, owner, nil); err != nil {
		t.Fatalf("project_worker_cap_max %v: %v", v, err)
	}
}

// The setting takes 1 to 1000, survives a fresh read of the table, and a reset gives 20 again.
func TestProjectWorkerCapMaxSetting(t *testing.T) {
	f := newFixture(t)
	if s, _ := f.GetSettings(f.ctx); s.ProjectWorkerCapMax != 20 {
		t.Fatalf("default = %d, want 20", s.ProjectWorkerCapMax)
	}
	for _, bad := range []any{0, 1001, -1, "50", int64(50)} {
		if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingProjectWorkerCapMax: bad}, owner, nil); !errors.Is(err, store.ErrInvalid) ||
			!strings.Contains(err.Error(), "project_worker_cap_max is an integer from 1 to 1000") {
			t.Errorf("%#v = %v, want invalid naming the range", bad, err)
		}
	}
	for _, n := range []int{1, 1000, 50} {
		setCapMax(t, f, n)
	}
	if _, err := f.LoadSettings(f.ctx, false); err != nil {
		t.Fatal(err)
	}
	if s, set, _ := f.SettingsState(f.ctx); s.ProjectWorkerCapMax != 50 || !slices.Contains(set, store.SettingProjectWorkerCapMax) {
		t.Fatalf("after a fresh read = %d, set %v", s.ProjectWorkerCapMax, set)
	}
	setCapMax(t, f, nil)
	if s, set, _ := f.SettingsState(f.ctx); s.ProjectWorkerCapMax != 20 || slices.Contains(set, store.SettingProjectWorkerCapMax) {
		t.Fatalf("after a reset = %d, set %v", s.ProjectWorkerCapMax, set)
	}
}

// A project's cap of 50 is refused under the default ceiling, stored once the setting allows it, and stays when the
// setting is lowered below it: a write that keeps it saves, a write of another value above the ceiling does not.
func TestAProjectCapFollowsTheCeilingSetting(t *testing.T) {
	f := newFixture(t)
	_, err := f.CreateProject(f.ctx, store.NewProject{Slug: "alpha", Name: "Alpha", MaxWorkers: ptr(50)}, owner)
	capRefused(t, err, "50 under the default ceiling")
	if _, err := f.CreateProject(f.ctx, store.NewProject{Slug: "alpha", Name: "Alpha", MaxWorkers: ptr(-1)}, owner); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("-1 = %v, want invalid", err)
	}

	setCapMax(t, f, 60)
	p, err := f.CreateProject(f.ctx, store.NewProject{Slug: "alpha", Name: "Alpha", MaxWorkers: ptr(50)}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.GetProject(f.ctx, p.ID); err != nil || got.MaxWorkers != 50 {
		t.Fatalf("stored = %d, %v, want 50", got.MaxWorkers, err)
	}
	other := f.project(t, "beta")
	_, err = f.UpdateProject(f.ctx, other.ID, store.ProjectUpdate{MaxWorkers: ptr(61)}, owner)
	capRefused(t, err, "61 under a ceiling of 60")
	if _, err := f.UpdateProject(f.ctx, other.ID, store.ProjectUpdate{MaxWorkers: ptr(-1)}, owner); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("-1 = %v, want invalid", err)
	}
	if got, err := f.UpdateProject(f.ctx, other.ID, store.ProjectUpdate{MaxWorkers: ptr(60)}, owner); err != nil || got.MaxWorkers != 60 {
		t.Fatalf("60 = %d, %v", got.MaxWorkers, err)
	}

	// Lowering the setting changes no project.
	setCapMax(t, f, 10)
	if got, _ := f.GetProject(f.ctx, p.ID); got.MaxWorkers != 50 {
		t.Fatalf("after lowering the setting = %d, want 50 kept", got.MaxWorkers)
	}
	events := f.countEvents(t, "project.updated")
	got, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{Name: ptr("Alpha 2"), MaxWorkers: ptr(50)}, owner)
	if err != nil || got.Name != "Alpha 2" || got.MaxWorkers != 50 {
		t.Fatalf("an unchanged cap above the ceiling = %+v, %v; want saved with the name", got, err)
	}
	if n := f.countEvents(t, "project.updated"); n != events+1 {
		t.Fatalf("project.updated = %d, want one more", n-events)
	}
	_, err = f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{MaxWorkers: ptr(40)}, owner)
	capRefused(t, err, "40 under a ceiling of 10")
	if got, _ := f.GetProject(f.ctx, p.ID); got.MaxWorkers != 50 || got.Name != "Alpha 2" {
		t.Fatalf("a refused write changed the project: %+v", got)
	}
	if got, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{MaxWorkers: ptr(10)}, owner); err != nil || got.MaxWorkers != 10 {
		t.Fatalf("10 = %d, %v", got.MaxWorkers, err)
	}

	// A new project that names no cap takes 3, or a lower ceiling.
	setCapMax(t, f, 2)
	if q := f.project(t, "gamma"); q.MaxWorkers != 2 {
		t.Fatalf("default under a ceiling of 2 = %d", q.MaxWorkers)
	}
	setCapMax(t, f, nil)
	if q := f.project(t, "delta"); q.MaxWorkers != store.DefaultMaxWorkers {
		t.Fatalf("default = %d", q.MaxWorkers)
	}
}

// A stream's cap follows the same ceiling: refused above it, stored once the setting allows it, kept when the setting
// is lowered, where a write that keeps it saves and a new value above the ceiling is refused.
func TestAStreamCapFollowsTheCeilingSetting(t *testing.T) {
	f := newFixture(t)
	by := store.OwnerActor(owner)
	p := f.project(t, "alpha")
	_, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Web", Paths: []string{"a/"}, MaxWorkers: ptr(50)}, by)
	capRefused(t, err, "a stream of 50 under the default ceiling")
	_, err = f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Web", Paths: []string{"a/"}, MaxWorkers: ptr(-1)}, by)
	invalidErr(t, err, "a stream of -1")

	setCapMax(t, f, 60)
	s, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Web", Paths: []string{"a/"}, MaxWorkers: ptr(50)}, by)
	if err != nil || s.MaxWorkers == nil || *s.MaxWorkers != 50 {
		t.Fatalf("a stream of 50 = %+v, %v", s, err)
	}
	setCapMax(t, f, 10)
	s, err = f.UpdateStream(f.ctx, s.ID, store.StreamUpdate{Name: ptr("Web 2"), MaxWorkers: ptr(50)}, owner)
	if err != nil || s.Name != "Web 2" || s.MaxWorkers == nil || *s.MaxWorkers != 50 {
		t.Fatalf("an unchanged cap above the ceiling = %+v, %v; want saved with the name", s, err)
	}
	s, err = f.UpdateStream(f.ctx, s.ID, store.StreamUpdate{Paths: ptr([]string{"b/"})}, owner)
	if err != nil || *s.MaxWorkers != 50 {
		t.Fatalf("another field of a stream above the ceiling = %+v, %v", s, err)
	}
	_, err = f.UpdateStream(f.ctx, s.ID, store.StreamUpdate{MaxWorkers: ptr(40)}, owner)
	capRefused(t, err, "a stream cap of 40 under a ceiling of 10")
	if s, err = f.UpdateStream(f.ctx, s.ID, store.StreamUpdate{ClearMaxWorkers: true}, owner); err != nil || s.MaxWorkers != nil {
		t.Fatalf("clear = %+v, %v", s, err)
	}
}

// A cap is checked against the setting's row as the write's own transaction reads it, not against the memory copy,
// which changes only after a settings write commits: a row the copy has not seen yet, as a concurrent lowering or
// raising leaves it, decides.
func TestACapIsCheckedAgainstTheSettingsRowNotTheMemoryCopy(t *testing.T) {
	f := newFixture(t)
	by := store.OwnerActor(owner)
	p := f.project(t, "alpha")
	s, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Web", Paths: []string{"a/"}}, by)
	if err != nil {
		t.Fatal(err)
	}
	// setRow writes the setting's row as a committed settings write does, and leaves the memory copy as it was.
	setRow := func(n int) {
		t.Helper()
		err := f.RawExec(f.ctx, `INSERT INTO console_settings (key, value, updated_at, updated_by) VALUES ($1, $2, $3, $4)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, store.SettingProjectWorkerCapMax, strconv.Itoa(n), f.ms(), owner)
		if err != nil {
			t.Fatal(err)
		}
	}

	// The memory copy says 60; the row, lowered meanwhile, says 10.
	setCapMax(t, f, 60)
	setRow(10)
	if s, _ := f.GetSettings(f.ctx); s.ProjectWorkerCapMax != 60 {
		t.Fatalf("the memory copy = %d, want the stale 60", s.ProjectWorkerCapMax)
	}
	_, err = f.CreateProject(f.ctx, store.NewProject{Slug: "beta", Name: "Beta", MaxWorkers: ptr(50)}, owner)
	capRefused(t, err, "a new project of 50 under a row of 10")
	_, err = f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{MaxWorkers: ptr(50)}, owner)
	capRefused(t, err, "a project of 50 under a row of 10")
	_, err = f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Api", Paths: []string{"b/"}, MaxWorkers: ptr(50)}, by)
	capRefused(t, err, "a new stream of 50 under a row of 10")
	_, err = f.UpdateStream(f.ctx, s.ID, store.StreamUpdate{MaxWorkers: ptr(50)}, owner)
	capRefused(t, err, "a stream of 50 under a row of 10")
	if got, _ := f.GetProject(f.ctx, p.ID); got.MaxWorkers != store.DefaultMaxWorkers {
		t.Fatalf("a refused write changed the project cap to %d", got.MaxWorkers)
	}
	if q := f.project(t, "gamma"); q.MaxWorkers != store.DefaultMaxWorkers {
		t.Fatalf("a new project under a row of 10 = %d, want the default %d", q.MaxWorkers, store.DefaultMaxWorkers)
	}

	// The copy says 20 (no stored row there); the row, raised meanwhile, says 60.
	if _, err := f.LoadSettings(f.ctx, false); err != nil {
		t.Fatal(err)
	}
	setCapMax(t, f, nil)
	setRow(60)
	if s, _ := f.GetSettings(f.ctx); s.ProjectWorkerCapMax != 20 {
		t.Fatalf("the memory copy = %d, want the stale 20", s.ProjectWorkerCapMax)
	}
	if got, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{MaxWorkers: ptr(50)}, owner); err != nil || got.MaxWorkers != 50 {
		t.Fatalf("a project of 50 under a row of 60 = %d, %v", got.MaxWorkers, err)
	}
	if got, err := f.UpdateStream(f.ctx, s.ID, store.StreamUpdate{MaxWorkers: ptr(50)}, owner); err != nil || got.MaxWorkers == nil || *got.MaxWorkers != 50 {
		t.Fatalf("a stream of 50 under a row of 60 = %+v, %v", got, err)
	}
}
