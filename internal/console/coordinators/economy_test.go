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

	// Short contexts (coordinators.md, "Compaction", "Rules in the coordinator brief"): both 0, off, by default.
	if p.Economy.CoordinatorCompactAboveTokens != 0 || p.Economy.ReuseBelowTokens != 0 || p.EconomyDefaults.CoordinatorCompactAboveTokens != 0 || p.EconomyDefaults.ReuseBelowTokens != 0 {
		t.Fatalf("short contexts are not off by default: %+v, %+v", p.Economy, p.EconomyDefaults)
	}
	if got := patch(map[string]any{"coordinator_compact_above_tokens": 150000, "reuse_below_tokens": 100000}); got.status != http.StatusOK {
		t.Fatalf("short contexts patch: %d %s", got.status, got.body)
	}
	if v := read().Economy; v.CoordinatorCompactAboveTokens != 150000 || v.ReuseBelowTokens != 100000 || v.DigestHoldMinutes != 30 {
		t.Fatalf("after the short contexts patch = %+v", v)
	}
	for _, bad := range []map[string]any{{"coordinator_compact_above_tokens": -1}, {"reuse_below_tokens": 10000001}, {"reuse_below_tokens": "100000"}} {
		if got := patch(bad); got.status != http.StatusBadRequest {
			t.Errorf("patch %v: %d, want 400", bad, got.status)
		}
	}
	if got := patch(map[string]any{"reuse_below_tokens": nil}); got.status != http.StatusOK {
		t.Fatalf("null patch: %d %s", got.status, got.body)
	}
	if v := read().Economy; v.ReuseBelowTokens != 0 || v.CoordinatorCompactAboveTokens != 150000 {
		t.Fatalf("after null = %+v", v)
	}
}
