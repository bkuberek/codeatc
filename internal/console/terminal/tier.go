package terminal

import (
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// withTier resolves a worker launch's tier (coordinators.md, "Tiers"): a launch that names none takes the project's
// default_tier, and the tier's entry for the launch's provider fills the model and the effort the launch leaves
// empty, field by field; what the launch names wins and, when it differs from the entry, is recorded as an override,
// whether the launch named the tier or took the default. A relaunch keeps the lane's tier, model and effort, and
// every other role's launch was resolved by its caller: both are only checked.
func withTier(req LaunchRequest, machine store.Machine, project store.Project) (LaunchRequest, error) {
	if err := protocol.CheckTier(req.Tier, req.TierReason); err != nil {
		return req, err
	}
	worker := cmpOr(req.Role, protocol.RoleWorker) == protocol.RoleWorker && req.resumedFrom == ""
	if !worker || req.keepTier {
		return req, nil
	}
	tiers := project.EconomySettings().Tiering
	if req.Tier == "" {
		req.Tier = tiers.DefaultTier
	}
	entry := tiers.Entry(req.Tier, req.Provider)
	entry.Effort, req.TierEffortDropped = TierEffort(machine, entry.Effort, req.Effort)
	req.Model, req.Effort, req.TierOverride = ResolveTier(entry, req.Model, req.Effort)
	return req, nil
}

// ResolveTier fills a launch's empty model and effort from a tier's entry. A model or effort the launch named that
// differs from the entry is an override, returned for the record (the ledger reads what ran from the session).
func ResolveTier(entry store.TierEntry, model, effort string) (string, string, []string) {
	return cmpOr(model, entry.Model), cmpOr(effort, entry.Effort), TierOverride(entry, model, effort)
}

// TierOverride names the fields, model and effort, that a launch named and that differ from its tier's entry.
func TierOverride(entry store.TierEntry, model, effort string) []string {
	var override []string
	if model != "" && model != entry.Model {
		override = append(override, "model")
	}
	if effort != "" && effort != entry.Effort {
		override = append(override, "effort")
	}
	return override
}

// TierEffort is the effort a tier gives a launch on the machine: none when its atcd cannot apply a launch's effort,
// so a tier's default never refuses a launch an older atcd took before tiers (the CLI's default effort runs instead).
// dropped says the tier had an effort the launch would have taken (named is empty) and the machine dropped it, for
// session.launch_requested's tier_effort_dropped. An effort the launch names itself is still refused there
// (terminal.md, "Launch options").
func TierEffort(machine store.Machine, effort, named string) (string, bool) {
	if !protocol.HasFeature(protocol.ManifestFeatures(machine.Manifest), protocol.FeatureLaunchEffort) {
		return "", effort != "" && named == ""
	}
	return effort, false
}
