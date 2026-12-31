package coordinators_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/economy"
	"github.com/bkuberek/codeatc/internal/store"
)

// GET /v1/economy/presets answers the embedded presets file (console-api.md, "Economy presets").
func TestTheEconomyPresetsRoute(t *testing.T) {
	r := newRig(t)
	var f economy.File
	got := r.do(http.MethodGet, "/v1/economy/presets", nil)
	if got.status != http.StatusOK {
		t.Fatalf("presets: %d %s", got.status, got.body)
	}
	got.json(t, &f)
	if f.AsOf == "" || len(f.Presets) != 2 || f.Presets[1].Name != store.PresetEconomy || f.Presets[1].Project["stop_idle_workers_after_minutes"] != 10 {
		t.Fatalf("presets = %+v", f)
	}
	// The same presets ride along in the answers of a project and of the settings.
	p := r.project(map[string]any{"slug": "alpha", "name": "Alpha"})
	var one struct {
		Presets economy.File `json:"economy_presets"`
	}
	r.do(http.MethodGet, "/v1/projects/"+p.Slug, nil).json(t, &one)
	var settings console.SettingsResponse
	r.do(http.MethodGet, "/v1/settings", nil).json(t, &settings)
	if one.Presets.AsOf != f.AsOf || len(one.Presets.Presets) != 2 || settings.EconomyPresets == nil || settings.EconomyPresets.AsOf != f.AsOf {
		t.Fatalf("the answers carry %+v and %+v", one.Presets, settings.EconomyPresets)
	}
}

// The console's defaults for new projects (console-api.md, "Settings"): a new project's economy starts as
// new_project_economy, with the request's own economy on top, and its idle stop as
// new_project_stop_idle_workers_after_minutes unless the request names one. Existing projects keep theirs.
func TestANewProjectTakesTheConsoleDefaults(t *testing.T) {
	r := newRig(t)
	before := r.project(map[string]any{"slug": "alpha-before", "name": "Before"})
	settings := func(body any) console.SettingsResponse {
		t.Helper()
		got := r.do(http.MethodPatch, "/v1/settings", body)
		if got.status != http.StatusOK {
			t.Fatalf("settings %v: %d %s", body, got.status, got.body)
		}
		var s console.SettingsResponse
		got.json(t, &s)
		return s
	}
	f, _ := economy.Default()
	eco, _ := f.Find(store.PresetEconomy)
	s := settings(map[string]any{"new_project_economy": eco.EconomyPatch(), "new_project_stop_idle_workers_after_minutes": 10})
	if e := s.Settings.NewProjectEconomy; e.CoordinatorCompactAboveTokens != 150000 || e.Preset != store.PresetEconomy || s.Settings.NewProjectStopIdleMinutes != 10 {
		t.Fatalf("settings = %+v", s.Settings)
	}
	if s.Defaults.NewProjectEconomy.CoordinatorCompactAboveTokens != 0 || s.Defaults.NewProjectStopIdleMinutes != 30 {
		t.Fatalf("defaults = %+v", s.Defaults)
	}
	// A merge patch: one key changes, a null returns one to its default, the rest stay.
	s = settings(map[string]any{"new_project_economy": map[string]any{"reuse_below_tokens": 50000, "digest_hold_minutes": nil}})
	if e := s.Settings.NewProjectEconomy; e.ReuseBelowTokens != 50000 || e.DigestHoldMinutes != 0 || e.CoordinatorCompactAboveTokens != 150000 {
		t.Fatalf("after the merge = %+v", e)
	}
	for _, bad := range []map[string]any{
		{"new_project_economy": map[string]any{"nope": 1}}, {"new_project_economy": map[string]any{"soft_pct": 0}},
		{"new_project_economy": []int{1}}, {"new_project_stop_idle_workers_after_minutes": 10081},
	} {
		if got := r.do(http.MethodPatch, "/v1/settings", bad); got.status != http.StatusBadRequest {
			t.Errorf("settings %v: %d, want 400", bad, got.status)
		}
	}

	p := r.project(map[string]any{"slug": "alpha-new", "name": "New"})
	if p.Economy.CoordinatorCompactAboveTokens != 150000 || p.Economy.ReuseBelowTokens != 50000 || p.Economy.Preset != store.PresetEconomy ||
		p.Economy.Entry("deep", "claude").Model != "opus" || p.StopIdleWorkersAfterMinutes != 10 {
		t.Fatalf("a new project = %+v, idle %d", p.Economy, p.StopIdleWorkersAfterMinutes)
	}
	own := r.project(map[string]any{"slug": "alpha-own", "name": "Own", "stop_idle_workers_after_minutes": 45,
		"economy": json.RawMessage(`{"reuse_below_tokens": null, "digest_max_items": 4}`)})
	if own.Economy.ReuseBelowTokens != 0 || own.Economy.CoordinatorCompactAboveTokens != 150000 || own.Economy.DigestMaxItems != 4 || own.StopIdleWorkersAfterMinutes != 45 {
		t.Fatalf("a project with its own settings = %+v, idle %d", own.Economy, own.StopIdleWorkersAfterMinutes)
	}
	var one struct {
		Project struct {
			Economy                     store.Economy `json:"economy"`
			StopIdleWorkersAfterMinutes int           `json:"stop_idle_workers_after_minutes"`
		} `json:"project"`
	}
	r.do(http.MethodGet, "/v1/projects/"+before.Slug, nil).json(t, &one)
	if one.Project.Economy.CoordinatorCompactAboveTokens != 0 || one.Project.StopIdleWorkersAfterMinutes != 30 {
		t.Fatalf("an existing project changed: %+v", one.Project)
	}
	// A reset of the whole setting: new projects take the defaults again.
	s = settings(map[string]any{"new_project_economy": nil, "new_project_stop_idle_workers_after_minutes": nil})
	if s.Settings.NewProjectEconomy.CoordinatorCompactAboveTokens != 0 || s.Settings.NewProjectStopIdleMinutes != 30 {
		t.Fatalf("after the reset = %+v", s.Settings)
	}
	if p := r.project(map[string]any{"slug": "alpha-after", "name": "After"}); p.Economy.Preset != "" || p.StopIdleWorkersAfterMinutes != 30 {
		t.Fatalf("a project after the reset = %+v", p.Economy)
	}
}

// A project created with an economy the console refuses answers 400 and creates nothing (review of G30-E6).
func TestAnInvalidEconomyCreatesNoProject(t *testing.T) {
	r := newRig(t)
	for _, bad := range []json.RawMessage{json.RawMessage(`{"nope": 1}`), json.RawMessage(`{"soft_pct": 0}`), json.RawMessage(`[1]`)} {
		got := r.do(http.MethodPost, "/v1/projects", map[string]any{"slug": "alpha-bad", "name": "Bad", "economy": bad})
		if got.status != http.StatusBadRequest {
			t.Errorf("economy %s: %d %s, want 400", bad, got.status, got.body)
		}
	}
	list := r.do(http.MethodGet, "/v1/projects", nil)
	if list.status != http.StatusOK || strings.Contains(string(list.body), "alpha-bad") {
		t.Fatalf("projects after refusals: %d %s", list.status, list.body)
	}
}
