package store_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestEconomyDefaultsAreTodaysBehaviour(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "example")
	if !sameJSON(p.Economy, `{}`) {
		t.Fatalf("a new project's economy = %s, want {}", p.Economy)
	}
	e := p.EconomySettings()
	if e.DigestHoldMinutes != 0 || e.DigestMaxItems != store.DefaultDigestMaxItems ||
		!slices.Equal(e.DigestClasses, store.AllDigestClasses) {
		t.Fatalf("defaults = %+v", e)
	}
	if e.Holds(store.DigestPeerNotice) {
		t.Fatal("a hold of 0 holds a message: the digest is off by default")
	}
}

func TestEconomyPatchMergesChecksAndRemoves(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "example")
	patch := func(doc string) (store.Project, error) {
		raw := json.RawMessage(doc)
		return f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{Economy: &raw}, owner)
	}
	got, err := patch(`{"digest_hold_minutes": 30, "digest_classes": ["peer_notice", "launch_started"]}`)
	if err != nil {
		t.Fatal(err)
	}
	e := got.EconomySettings()
	if e.DigestHoldMinutes != 30 || e.DigestMaxItems != 10 || !slices.Equal(e.DigestClasses, []string{"peer_notice", "launch_started"}) {
		t.Fatalf("after the patch = %+v", e)
	}
	if !e.Holds(store.DigestPeerNotice) || e.Holds(store.DigestConsoleNotice) {
		t.Fatalf("Holds disagrees with the classes: %+v", e)
	}
	f.hasEvents(t, store.SubjectProject, p.ID, "project.created", "project.updated")

	// A second patch keeps the keys it does not name; null removes a key, back to its default.
	if got, err = patch(`{"digest_max_items": 5, "digest_classes": null}`); err != nil {
		t.Fatal(err)
	}
	e = got.EconomySettings()
	if e.DigestHoldMinutes != 30 || e.DigestMaxItems != 5 || !slices.Equal(e.DigestClasses, store.AllDigestClasses) {
		t.Fatalf("after the second patch = %+v (%s)", e, got.Economy)
	}
	// The same values again write nothing.
	if _, err = patch(`{"digest_max_items": 5}`); err != nil {
		t.Fatal(err)
	}
	f.hasEvents(t, store.SubjectProject, p.ID, "project.created", "project.updated", "project.updated")

	for _, bad := range []string{
		`{"digest_hold_minutes": -1}`, `{"digest_hold_minutes": 1441}`, `{"digest_hold_minutes": "30"}`,
		`{"digest_max_items": 0}`, `{"digest_classes": ["owner"]}`, `{"digest_classes": "peer_notice"}`,
		`{"no_such_setting": 1}`, `[1]`,
	} {
		if _, err := patch(bad); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("patch %s = %v, want invalid", bad, err)
		}
	}
	// An empty list is a valid choice: every class wakes.
	if got, err = patch(`{"digest_classes": []}`); err != nil || got.EconomySettings().Holds(store.DigestPeerNotice) {
		t.Fatalf("an empty class list = %+v, %v", got.EconomySettings(), err)
	}

	// A new project can start with settings, checked the same way.
	q, err := f.CreateProject(f.ctx, store.NewProject{Slug: "lean", Name: "Lean", Economy: json.RawMessage(`{"digest_hold_minutes": 15}`)}, owner)
	if err != nil || q.EconomySettings().DigestHoldMinutes != 15 {
		t.Fatalf("created with settings = %+v, %v", q.EconomySettings(), err)
	}
	if _, err := f.CreateProject(f.ctx, store.NewProject{Slug: "bad", Name: "Bad", Economy: json.RawMessage(`{"x": 1}`)}, owner); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("created with an unknown setting = %v, want invalid", err)
	}
}

// The escalation settings: the coordinator picks the higher tier after 2 review rounds by default; owner and off are
// the other choices, and the rounds run from 1 to 10 (coordinators.md, "Escalation").
func TestEscalationSettings(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "example")
	if e := p.EconomySettings(); e.Escalation != store.EscalationCoordinator || e.EscalateAfterReviewRounds != 2 {
		t.Fatalf("defaults = %+v", e.Escalating)
	}
	patch := func(doc string) (store.Project, error) {
		raw := json.RawMessage(doc)
		return f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{Economy: &raw}, owner)
	}
	got, err := patch(`{"escalation": "owner", "escalate_after_review_rounds": 3}`)
	if err != nil {
		t.Fatal(err)
	}
	if e := got.EconomySettings(); e.Escalation != store.EscalationOwner || e.EscalateAfterReviewRounds != 3 {
		t.Fatalf("after the patch = %+v", e.Escalating)
	}
	for _, bad := range []string{`{"escalation": "always"}`, `{"escalation": 1}`, `{"escalate_after_review_rounds": 0}`, `{"escalate_after_review_rounds": 11}`} {
		if _, err := patch(bad); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("patch %s: %v, want ErrInvalid", bad, err)
		}
	}
	if got, err = patch(`{"escalation": null}`); err != nil || got.EconomySettings().Escalation != store.EscalationCoordinator {
		t.Fatalf("null takes the default back: %v", err)
	}
}

func TestReviewSizingIsOffUntilTheOwnerTurnsItOn(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "example")
	if p.EconomySettings().ReviewSizing || store.ParseEconomy(nil).ReviewSizing {
		t.Fatal("review_sizing is on by default")
	}
	patch := func(doc string) (store.Project, error) {
		raw := json.RawMessage(doc)
		return f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{Economy: &raw}, owner)
	}
	got, err := patch(`{"review_sizing": true}`)
	if err != nil || !got.EconomySettings().ReviewSizing {
		t.Fatalf("turned on: %v, %s", err, got.Economy)
	}
	if _, err := patch(`{"review_sizing": "yes"}`); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("a review_sizing that is not a boolean: %v", err)
	}
	if got, err = patch(`{"review_sizing": null}`); err != nil || got.EconomySettings().ReviewSizing {
		t.Fatalf("back to its default: %v, %s", err, got.Economy)
	}
}

// preset names the preset the owner applied last (console-api.md, "Economy presets"): defaults or economy, "" for none.
func TestTheEconomyPresetKey(t *testing.T) {
	if e := store.ParseEconomy(nil); e.Preset != "" {
		t.Fatalf("default preset = %q", e.Preset)
	}
	merged, err := store.MergeEconomy(nil, json.RawMessage(`{"preset":"economy"}`))
	if err != nil || store.ParseEconomy(merged).Preset != store.PresetEconomy {
		t.Fatalf("preset economy = %s, %v", merged, err)
	}
	if _, err := store.MergeEconomy(nil, json.RawMessage(`{"preset":"turbo"}`)); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("an unknown preset = %v, want invalid", err)
	}
}
