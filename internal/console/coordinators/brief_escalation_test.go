package coordinators

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The brief carries the task card's shape and the escalation rule by the project's escalation setting: the
// coordinator picks the higher tier by default, the owner is asked with owner, and off renders the brief byte for byte
// as before (coordinators.md, "Escalation" and "Task cards").
func TestBriefEscalationGolden(t *testing.T) {
	roles := []store.Role{{Slug: "planner", Lifecycle: protocol.LifecycleOnDemand, CoordinatorMayStart: true, CoordinatorChooses: true}}
	render := func(t *testing.T, economy string) string {
		t.Helper()
		p := store.Project{Slug: "example", Economy: json.RawMessage(economy)}
		d := rolesData()
		d.Tiers, d.Escalation = briefTiersOf(p, roles), briefEscalationOf(p)
		got, err := executeBrief("", d)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, tc := range []struct{ name, economy string }{
		{"escalation_coordinator", `{}`},
		{"escalation_owner", `{"escalation": "owner", "escalate_after_review_rounds": 3}`},
	} {
		t.Run(tc.name, func(t *testing.T) { golden(t, tc.name, render(t, tc.economy)) })
	}
	t.Run("off", func(t *testing.T) {
		// tiers_default is the brief from before escalation, with the same tiers.
		want, err := os.ReadFile("testdata/tiers_default.golden")
		if err != nil {
			t.Fatal(err)
		}
		if got := render(t, `{"escalation": "off"}`); got != string(want) {
			t.Errorf("escalation off changed the brief:\n%s", got)
		}
	})
	if got := render(t, `{}`); !strings.Contains(got, "after 2 review rounds") || !strings.Contains(got, "launch it again at a higher tier of your choice") {
		t.Errorf("a project with the default renders the coordinator's rule:\n%s", got)
	}
}
