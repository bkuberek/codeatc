package coordinators

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The brief carries the tier rubric, the project's tiers and the order of work, with the planner for escalation;
// with tier_choice fixed, no rubric; with bugs_first off, priority then age (coordinators.md, "Tiers").
func TestBriefTiersGolden(t *testing.T) {
	roles := []store.Role{{Slug: "planner", Lifecycle: protocol.LifecycleOnDemand, CoordinatorMayStart: true, CoordinatorChooses: true}}
	for _, tc := range []struct {
		name    string
		economy string
	}{
		{"tiers_default", `{}`},
		{"tiers_fixed", `{"tier_choice": "fixed", "default_tier": "light", "bugs_first": false, "risk_labels": {}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := rolesData()
			d.Tiers = briefTiersOf(store.Project{Slug: "example", Economy: json.RawMessage(tc.economy)}, roles)
			got, err := executeBrief("", d)
			if err != nil {
				t.Fatal(err)
			}
			golden(t, tc.name, got)
		})
	}
	d := rolesData()
	d.Tiers = briefTiersOf(store.Project{Slug: "example"}, []store.Role{{Slug: "advisor", Lifecycle: protocol.LifecycleOnDemand, CoordinatorMayStart: true}})
	if got, err := executeBrief("", d); err != nil || !strings.Contains(got, "launch advisor:example (atc_launch with role advisor) with the question") {
		t.Errorf("a bound advisor is launched at its own binding: %v\n%s", err, got)
	}
	d.Tiers = briefTiersOf(store.Project{Slug: "example"}, nil)
	got, err := executeBrief("", d)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "launch a worker at the tier deep with the question") || strings.Contains(got, "planner:example (atc_launch with role planner") {
		t.Errorf("without a planner the brief escalates to a deep worker:\n%s", got)
	}
}

// With tier_choice fixed at a tier below deep, the brief asks for no launch the console refuses: no "tier deep" in
// either escalation sentence, and no model or effort that wins over the tier (checkTierChoice, checkFixedOptions).
func TestTheFixedBriefNamesOnlyWhatTheConsoleTakes(t *testing.T) {
	p := store.Project{Slug: "example", Economy: json.RawMessage(`{"tier_choice": "fixed", "default_tier": "light"}`)}
	chooses := []store.Role{{Slug: "planner", Lifecycle: protocol.LifecycleOnDemand, CoordinatorMayStart: true, CoordinatorChooses: true}}
	for name, roles := range map[string][]store.Role{"planner": chooses, "no planner": nil} {
		d := rolesData()
		d.Tiers = briefTiersOf(p, roles)
		got, err := executeBrief("", d)
		if err != nil {
			t.Fatal(err)
		}
		for _, refused := range []string{"tier deep", "wins over the tier"} {
			if strings.Contains(got, refused) {
				t.Errorf("%s: the fixed brief says %q, which the console refuses:\n%s", name, refused, got)
			}
		}
		if !strings.Contains(got, "Name no model or effort that differs from the tier light's") {
			t.Errorf("%s: the fixed brief says a model or effort cannot leave the tier:\n%s", name, got)
		}
	}
}
