package terminal

import (
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// withTier resolves a worker launch's tier (coordinators.md, "Tiers"): a launch that names none takes the project's
// default_tier, and the tier's entry for the launch's provider fills the model and the effort the launch leaves
// empty, field by field; what the launch names wins and is recorded as an override. A relaunch keeps the lane's
// tier, model and effort, and every other role's launch was resolved by its caller: both are only checked.
func withTier(req LaunchRequest, machine store.Machine, project store.Project) (LaunchRequest, error) {
	if err := protocol.CheckTier(req.Tier, req.TierReason); err != nil {
		return req, err
	}
	worker := cmpOr(req.Role, protocol.RoleWorker) == protocol.RoleWorker && req.resumedFrom == ""
	if !worker || req.keepTier {
		return req, nil
	}
	tiers := project.EconomySettings().Tiering
	named := req.Tier != ""
	if !named {
		req.Tier = tiers.DefaultTier
	}
	entry := tiers.Entry(req.Tier, req.Provider)
	entry.Effort = TierEffort(machine, entry.Effort)
	req.Model, req.Effort, req.TierOverride = ResolveTier(entry, req.Model, req.Effort, named)
	return req, nil
}

// ResolveTier fills a launch's empty model and effort from a tier's entry. With named, the launch named the tier, and
// a model or effort it also named that differs from the entry is an override, returned for the record.
func ResolveTier(entry store.TierEntry, model, effort string, named bool) (string, string, []string) {
	var override []string
	if named && model != "" && model != entry.Model {
		override = append(override, "model")
	}
	if named && effort != "" && effort != entry.Effort {
		override = append(override, "effort")
	}
	return cmpOr(model, entry.Model), cmpOr(effort, entry.Effort), override
}

// TierEffort is the effort a tier gives a launch on the machine: none when its atcd cannot apply a launch's effort,
// so a tier's default never refuses a launch an older atcd took before tiers (the CLI's default effort runs instead).
// An effort the launch names itself is still refused there (terminal.md, "Launch options").
func TierEffort(machine store.Machine, effort string) string {
	if !protocol.HasFeature(protocol.ManifestFeatures(machine.Manifest), protocol.FeatureLaunchEffort) {
		return ""
	}
	return effort
}
