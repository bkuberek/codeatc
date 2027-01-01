package coordinators

import (
	"maps"
	"slices"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// briefTiers is what the brief says of the project's tiers and order of work (coordinators.md, "Tiers" and "The
// order of work").
type briefTiers struct {
	// Fixed is tier_choice fixed: every launch runs at Default, and the brief carries no rubric.
	Fixed   bool
	Default string
	// Table is each tier's model and effort per provider, one line.
	Table string
	// DeepLabels and StandardLabels are the risk labels whose items are deep, and never light.
	DeepLabels, StandardLabels string
	BugsFirst                  bool
	BugLabels                  string
	// Planner is the address of the on-demand role the coordinator asks for judgment (a planner or an advisor),
	// and PlannerSlug its slug; empty without one.
	Planner, PlannerSlug string
	// PlannerTier says the planner lets the coordinator choose its model, so the launch names the deep tier; a bound
	// planner runs at its own binding, and a tier that differs from it would be refused (roles.md, "Tiers").
	PlannerTier bool
}

// plannerSlugs are the roles the brief names for escalation, in order of preference.
var plannerSlugs = []string{"planner", "advisor"}

func briefTiersOf(p store.Project, roles []store.Role) briefTiers {
	t := p.EconomySettings().Tiering
	out := briefTiers{Fixed: t.TierChoice == store.TierChoiceFixed, Default: t.DefaultTier, BugsFirst: t.BugsFirst,
		BugLabels: strings.Join(t.BugLabels, ", ")}
	var rows []string
	for _, tier := range protocol.Tiers {
		var cells []string
		for _, provider := range store.TierProviders {
			e := t.Entry(tier, provider)
			cells = append(cells, provider+" "+cmpOr(e.Model, "default model")+", "+cmpOr(e.Effort, "default effort"))
		}
		rows = append(rows, tier+" ("+strings.Join(cells, "; ")+")")
	}
	out.Table = strings.Join(rows, ", ")
	var deep, standard []string
	for _, label := range slices.Sorted(maps.Keys(t.RiskLabels)) {
		if t.RiskLabels[label] == protocol.TierDeep {
			deep = append(deep, label)
		} else {
			standard = append(standard, label)
		}
	}
	out.DeepLabels, out.StandardLabels = strings.Join(deep, ", "), strings.Join(standard, ", ")
	for _, slug := range plannerSlugs {
		i := slices.IndexFunc(roles, func(r store.Role) bool { return r.Slug == slug && !r.Standing() && r.CoordinatorMayStart })
		if i >= 0 {
			out.Planner, out.PlannerSlug = protocol.RoleAddress(slug, p.Slug), slug
			out.PlannerTier = roles[i].CoordinatorChooses
			break
		}
	}
	return out
}
