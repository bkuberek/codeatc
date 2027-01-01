package coordinators_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// sections is a brief of n sections of about 5,000 bytes each: two never fit one 8 KiB part, so it goes in n parts.
func sections(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "## Section %d\n\n", i)
		for j := range 50 {
			fmt.Fprintf(&b, "Line %d: %s\n", j, strings.Repeat("w", 90))
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

// Both adoption routes refuse a brief that goes in nine parts with 400, naming the parts and the bytes, and take one
// of eight.
func TestAdoptRoutesRefuseNineParts(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "lyra", "supervised", nil)
	r.role("lyra", map[string]any{"slug": "planner", "name": "Planner", "lifecycle": "standing", "home": "lyra"})
	row := r.observedRow(100, p.ID)
	lane := alpha.beat(row)[100]
	other := alpha.beat(row, r.observedRow(101, p.ID))[101]
	nine, eight := sections(9), sections(8)

	for route, id := range map[string]string{"/v1/projects/lyra/coordinator": lane, "/v1/projects/lyra/roles/planner/session": other} {
		got := r.do(http.MethodPut, route, map[string]string{"lane_id": id, "brief": nine})
		if got.status != http.StatusBadRequest || !strings.Contains(string(got.body), "goes in 9 parts") ||
			!strings.Contains(string(got.body), fmt.Sprintf("%d bytes", len(nine))) {
			t.Errorf("PUT %s with nine parts = %d %s", route, got.status, got.body)
		}
	}
	got := r.do(http.MethodPut, "/v1/projects/lyra/coordinator", map[string]string{"lane_id": lane, "brief": eight})
	if got.status != http.StatusOK {
		t.Fatalf("PUT with eight parts = %d %s", got.status, got.body)
	}
	var out struct {
		MessageIDs []string `json:"message_ids"`
	}
	got.json(t, &out)
	if len(out.MessageIDs) != 8 {
		t.Errorf("message_ids = %d, want 8", len(out.MessageIDs))
	}
}
