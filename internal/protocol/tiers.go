package protocol

import (
	"slices"
	"strings"
	"unicode"
)

// The tiers of proposal 0011 (coordinators.md, "Tiers"): named launch profiles of a project, each a model and an effort
// per provider. A launch names light, standard or deep; the coordinator itself runs at the coordinator tier.
const (
	TierLight       = "light"
	TierStandard    = "standard"
	TierDeep        = "deep"
	TierCoordinator = "coordinator"
)

// Tiers are every tier, in the order Settings shows them.
var Tiers = []string{TierLight, TierStandard, TierDeep, TierCoordinator}

// LaunchTiers are the tiers a launch may name.
var LaunchTiers = []string{TierLight, TierStandard, TierDeep}

// ValidLaunchTier reports whether a launch may name the tier.
func ValidLaunchTier(tier string) bool { return slices.Contains(LaunchTiers, tier) }

// MaxTierReason bounds the coordinator's one line on why it chose a launch's tier.
const MaxTierReason = 300

// CheckTier refuses a tier a launch may not name and a reason that is not one short line.
func CheckTier(tier, reason string) error {
	if tier != "" && !ValidLaunchTier(tier) {
		return Invalid("tier is light, standard or deep")
	}
	if len(reason) > MaxTierReason || strings.ContainsFunc(reason, unicode.IsControl) {
		return Invalid("tier_reason is one line of at most %d bytes", MaxTierReason)
	}
	return nil
}

// TierEntry is one tier's model and effort for one provider: empty is the CLI's default.
type TierEntry struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

// ProjectTiers is what atc_project shows of a project's tiers and order of work (coordinators.md, "Tiers").
type ProjectTiers struct {
	// Tiers maps each tier to each provider's entry.
	Tiers map[string]map[string]TierEntry `json:"tiers"`
	// TierChoice is coordinator (choose each launch's tier by the rubric) or fixed (every launch at DefaultTier).
	TierChoice  string `json:"tier_choice"`
	DefaultTier string `json:"default_tier"`
	// RiskLabels maps a label to the lowest tier its items take.
	RiskLabels map[string]string `json:"risk_labels"`
	BugsFirst  bool              `json:"bugs_first"`
	BugLabels  []string          `json:"bug_labels"`
	// ReviewSizing sizes reviews to the work they review (coordinators.md, "Review sizing").
	ReviewSizing bool `json:"review_sizing"`
}

// MaxFindings bounds the findings an escalation carries into its card (coordinators.md, "Escalation").
const MaxFindings = 3072

// TierRank orders the launch tiers: light 1, standard 2, deep 3; any other tier, such as none, is 0.
func TierRank(tier string) int { return slices.Index(LaunchTiers, tier) + 1 }

// CheckEscalation refuses findings without escalates, findings over MaxFindings, and an escalation of a role's launch:
// an escalation is a worker's attempt at a higher tier.
func CheckEscalation(escalates, findings, role string) error {
	switch {
	case escalates == "" && findings != "":
		return Invalid("findings go with escalates: name the lane of the failed attempt")
	case len(findings) > MaxFindings:
		return Invalid("findings are at most %d bytes", MaxFindings)
	case escalates != "" && role != "" && role != RoleWorker:
		return Invalid("escalates is for a worker's launch, not a role's")
	}
	return nil
}
