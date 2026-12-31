package coordinators_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/store"
)

// A project's economy settings read with their defaults; the owner's patch merges key by key, null returns a key to
// its default, and an unknown key or a value out of range is refused and changes nothing (messaging.md, "Digest").
func TestTheEconomySettings(t *testing.T) {
	r := newRig(t)
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta"})
	defaults := store.Economy{DigestMaxItems: 10, DigestClasses: store.AllDigestClasses}
	if p.Economy.DigestHoldMinutes != 0 || p.Economy.DigestMaxItems != 10 || !slices.Equal(p.Economy.DigestClasses, store.AllDigestClasses) {
		t.Fatalf("a new project's economy = %+v", p.Economy)
	}
	if p.EconomyDefaults.DigestMaxItems != defaults.DigestMaxItems || !slices.Equal(p.EconomyDefaults.DigestClasses, defaults.DigestClasses) {
		t.Fatalf("defaults = %+v", p.EconomyDefaults)
	}
	read := func() coordinators.ProjectView {
		t.Helper()
		var one struct {
			Project coordinators.ProjectView `json:"project"`
		}
		r.do(http.MethodGet, "/v1/projects/zeta", nil).json(t, &one)
		return one.Project
	}
	patch := func(economy any) answer {
		return r.do(http.MethodPatch, "/v1/projects/zeta", map[string]any{"economy": economy})
	}
	if got := patch(map[string]any{"digest_hold_minutes": 30, "digest_classes": []string{"peer_notice"}}); got.status != http.StatusOK {
		t.Fatalf("patch: %d %s", got.status, got.body)
	}
	if got := patch(map[string]any{"digest_max_items": 5}); got.status != http.StatusOK {
		t.Fatalf("second patch: %d %s", got.status, got.body)
	}
	if v := read().Economy; v.DigestHoldMinutes != 30 || v.DigestMaxItems != 5 || !slices.Equal(v.DigestClasses, []string{"peer_notice"}) {
		t.Fatalf("after the patches = %+v", v)
	}
	if got := patch(map[string]any{"digest_classes": nil}); got.status != http.StatusOK {
		t.Fatalf("null patch: %d %s", got.status, got.body)
	}
	if v := read().Economy; !slices.Equal(v.DigestClasses, store.AllDigestClasses) {
		t.Fatalf("null did not restore the default: %+v", v)
	}
	for _, bad := range []any{map[string]any{"digest_hold_minutes": -1}, map[string]any{"digest_max_items": 0},
		map[string]any{"digest_classes": []string{"owner"}}, map[string]any{"nope": true}, []int{1}} {
		if got := patch(bad); got.status != http.StatusBadRequest {
			t.Errorf("patch %v: %d, want 400", bad, got.status)
		}
	}
	if v := read().Economy; v.DigestHoldMinutes != 30 || v.DigestMaxItems != 5 {
		t.Errorf("a refused patch changed the settings: %+v", v)
	}
}
