package coordinators

import (
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// checkTierChoice refuses a coordinator's launch that names a tier other than the project's default_tier while
// tier_choice is fixed (coordinators.md, "Tiers"): the owner fixed every launch's tier. The owner's own launches may
// name any tier, and so may an escalation, which must raise the tier and is refused when escalation is off
// (coordinators.md, "Escalation").
func checkTierChoice(p store.Project, tier, escalates string) error {
	if escalates != "" && p.EconomySettings().Escalation == store.EscalationOff {
		return protocol.Invalid("escalates is refused: escalation is off for this project")
	}
	t := p.EconomySettings().Tiering
	if t.TierChoice != store.TierChoiceFixed || tier == "" || tier == t.DefaultTier || escalates != "" {
		return nil
	}
	return protocol.Invalid("tier_choice is fixed: every launch runs at the default tier, %s; name no tier, or %s", t.DefaultTier, t.DefaultTier)
}

// coordinatorTier is the model and effort a new coordinator of the project starts with (coordinators.md, "The
// coordinator's tier"): the project's coordinator_model and coordinator_effort when set, field by field, then the
// coordinator tier's entry for the provider.
func coordinatorTier(p store.Project, provider string) (model, effort string) {
	entry := p.EconomySettings().Entry(protocol.TierCoordinator, provider)
	return cmpOr(deref(p.CoordinatorModel), entry.Model), cmpOr(deref(p.CoordinatorEffort), entry.Effort)
}

// checkFixedOptions refuses a coordinator's launch that names a model or effort other than the default tier's entry
// for the provider while tier_choice is fixed (coordinators.md, "Tiers"): the owner fixed what every launch runs, so
// a model or effort the coordinator names cannot leave the tier, as a bound role's cannot leave its binding. A bound
// role's own checks apply instead; the owner's launches are not bound.
func checkFixedOptions(p store.Project, provider, model, effort string) error {
	t := p.EconomySettings().Tiering
	if t.TierChoice != store.TierChoiceFixed {
		return nil
	}
	entry := t.Entry(t.DefaultTier, provider)
	if model != "" && model != entry.Model {
		return protocol.Invalid("tier_choice is fixed: every launch runs at the default tier, %s, whose %s model is %s; name no model",
			t.DefaultTier, provider, orCLIDefault(entry.Model))
	}
	if effort != "" && effort != entry.Effort {
		return protocol.Invalid("tier_choice is fixed: every launch runs at the default tier, %s, whose %s effort is %s; name no effort",
			t.DefaultTier, provider, orCLIDefault(entry.Effort))
	}
	return nil
}
