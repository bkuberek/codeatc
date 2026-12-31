package coordinators_test

import (
	"net/http"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
)

// A project keeps done items on the Work board for 7 days and shows at most 20 by default (work.md, "The Work page",
// Archived done items); the owner changes both, 0 included, and a value out of range is refused and changes nothing.
func TestTheDoneArchiveSettings(t *testing.T) {
	r := newRig(t)
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta"})
	if p.DoneKeepDays != 7 || p.DoneMaxItems != 20 {
		t.Fatalf("a new project keeps %d days and %d items, want 7 and 20", p.DoneKeepDays, p.DoneMaxItems)
	}
	read := func() coordinators.ProjectView {
		t.Helper()
		var one struct {
			Project coordinators.ProjectView `json:"project"`
		}
		r.do(http.MethodGet, "/v1/projects/zeta", nil).json(t, &one)
		return one.Project
	}
	for _, c := range []struct{ days, items int }{{0, 5}, {3650, 1000}, {30, 0}} {
		if got := r.do(http.MethodPatch, "/v1/projects/zeta", map[string]any{"done_keep_days": c.days, "done_max_items": c.items}); got.status != http.StatusOK {
			t.Fatalf("patch %+v: %d %s", c, got.status, got.body)
		}
		if v := read(); v.DoneKeepDays != c.days || v.DoneMaxItems != c.items {
			t.Errorf("after %+v the project reads %d days and %d items", c, v.DoneKeepDays, v.DoneMaxItems)
		}
	}
	for _, bad := range []map[string]any{{"done_keep_days": -1}, {"done_keep_days": 3651}, {"done_max_items": -1}, {"done_max_items": 1001}} {
		if got := r.do(http.MethodPatch, "/v1/projects/zeta", bad); got.status != http.StatusBadRequest {
			t.Errorf("patch %v: %d, want 400", bad, got.status)
		}
	}
	if v := read(); v.DoneKeepDays != 30 || v.DoneMaxItems != 0 {
		t.Errorf("a refused patch changed the project: %d days, %d items", v.DoneKeepDays, v.DoneMaxItems)
	}
	stored, err := r.st.GetProject(t.Context(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.DoneKeepDays != 30 || stored.DoneMaxItems != 0 {
		t.Errorf("the store holds %d days and %d items", stored.DoneKeepDays, stored.DoneMaxItems)
	}
}
