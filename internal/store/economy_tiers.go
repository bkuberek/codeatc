package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The tier settings of proposal 0011, slice E1 (coordinators.md, "Tiers" and "The order of work"), kept in
// projects.economy beside the other economy settings.
const (
	TierChoiceCoordinator = "coordinator" // the coordinator picks each launch's tier by the brief's rubric
	TierChoiceFixed       = "fixed"       // every coordinator launch runs at default_tier

	maxTierModel  = 200
	maxRiskLabels = 50
	maxBugLabels  = 50
	maxLabelBytes = 100
)

// TierProviders are the providers a tier has an entry for.
var TierProviders = []string{protocol.ProviderClaude, protocol.ProviderCodex}

// TierEntry is one tier's model and effort for one provider: an empty model is the CLI's default model, an empty
// effort the CLI's default effort.
type TierEntry = protocol.TierEntry

// Tiering is the part of the economy settings that picks a launch's model and effort, and the order of work.
type Tiering struct {
	// Tiers maps each tier to each provider's entry. Every tier and provider is present once parsed.
	Tiers map[string]map[string]TierEntry `json:"tiers"`
	// TierChoice is coordinator (the brief's rubric picks each launch's tier) or fixed (default_tier for every launch
	// of the coordinator).
	TierChoice string `json:"tier_choice"`
	// DefaultTier is the tier of a worker launch that names none.
	DefaultTier string `json:"default_tier"`
	// RiskLabels maps a tracker label to the lowest tier its items take: deep, or standard (never light).
	RiskLabels map[string]string `json:"risk_labels"`
	// BugsFirst orders bugs before features in the brief's order of work; BugLabels are the labels that make an item
	// a bug, beside its tracker type.
	BugsFirst bool     `json:"bugs_first"`
	BugLabels []string `json:"bug_labels"`
}

// DefaultTiers are the tiers before the owner edits them: light, standard and deep are the CLI's defaults, as before
// tiers; the coordinator runs at a mid tier (the owner's decision on proposal 0011).
func DefaultTiers() map[string]map[string]TierEntry {
	out := map[string]map[string]TierEntry{}
	for _, t := range protocol.Tiers {
		out[t] = map[string]TierEntry{protocol.ProviderClaude: {}, protocol.ProviderCodex: {}}
	}
	out[protocol.TierCoordinator] = map[string]TierEntry{
		protocol.ProviderClaude: {Model: "sonnet", Effort: "medium"},
		protocol.ProviderCodex:  {Effort: "low"},
	}
	return out
}

// DefaultRiskLabels are the labels that set a tier floor by default.
func DefaultRiskLabels() map[string]string {
	return map[string]string{
		"security": protocol.TierDeep, "migration": protocol.TierDeep, "design": protocol.TierDeep,
		"ui": protocol.TierStandard, "breaking": protocol.TierStandard, "flaky": protocol.TierStandard,
	}
}

func defaultTiering() Tiering {
	return Tiering{
		Tiers: DefaultTiers(), TierChoice: TierChoiceCoordinator, DefaultTier: protocol.TierStandard,
		RiskLabels: DefaultRiskLabels(), BugsFirst: true, BugLabels: []string{"bug", "regression"},
	}
}

// Entry is the tier's entry for the provider; an unknown tier or provider is the CLI's defaults.
func (t Tiering) Entry(tier, provider string) TierEntry { return t.Tiers[tier][provider] }

// parseTiering reads the tier settings of a stored economy object with their defaults. A stored tiers object names
// the tiers and providers it changes; the rest keep their defaults.
func parseTiering(doc map[string]json.RawMessage) Tiering {
	t := defaultTiering()
	if v, ok := doc["tiers"]; ok {
		var stored map[string]map[string]TierEntry
		if json.Unmarshal(v, &stored) == nil {
			for tier, byProvider := range stored {
				if _, known := t.Tiers[tier]; !known {
					continue
				}
				for provider, entry := range byProvider {
					if slices.Contains(TierProviders, provider) {
						t.Tiers[tier][provider] = entry
					}
				}
			}
		}
	}
	if v, ok := doc["tier_choice"]; ok {
		_ = json.Unmarshal(v, &t.TierChoice)
	}
	if v, ok := doc["default_tier"]; ok {
		_ = json.Unmarshal(v, &t.DefaultTier)
	}
	if v, ok := doc["risk_labels"]; ok {
		var labels map[string]string
		if json.Unmarshal(v, &labels) == nil && labels != nil {
			t.RiskLabels = labels
		}
	}
	if v, ok := doc["bugs_first"]; ok {
		_ = json.Unmarshal(v, &t.BugsFirst)
	}
	if v, ok := doc["bug_labels"]; ok {
		var labels []string
		if json.Unmarshal(v, &labels) == nil && labels != nil {
			t.BugLabels = labels
		}
	}
	return t
}

// tieringKeys are slice E1's keys of projects.economy, each with its check; init adds them to economyKeys.
var tieringKeys = map[string]func(json.RawMessage) error{
	"tiers":        checkTiers,
	"tier_choice":  oneOf("tier_choice", TierChoiceCoordinator, TierChoiceFixed),
	"default_tier": oneOf("default_tier", protocol.LaunchTiers...),
	"risk_labels": func(raw json.RawMessage) error {
		var labels map[string]string
		if err := json.Unmarshal(raw, &labels); err != nil || labels == nil {
			return invalid("risk_labels maps a label to deep or standard")
		}
		if len(labels) > maxRiskLabels {
			return invalid("risk_labels names at most %d labels", maxRiskLabels)
		}
		for _, label := range slices.Sorted(maps.Keys(labels)) {
			if err := checkLabel("risk_labels", label); err != nil {
				return err
			}
			if floor := labels[label]; floor != protocol.TierDeep && floor != protocol.TierStandard {
				return invalid("risk_labels: the floor of %q is deep or standard, not %q", label, floor)
			}
		}
		return nil
	},
	"bugs_first": func(raw json.RawMessage) error {
		var b bool
		if json.Unmarshal(raw, &b) != nil {
			return invalid("bugs_first is true or false")
		}
		return nil
	},
	"bug_labels": func(raw json.RawMessage) error {
		var labels []string
		if err := json.Unmarshal(raw, &labels); err != nil || labels == nil {
			return invalid("bug_labels is a list of labels")
		}
		if len(labels) > maxBugLabels {
			return invalid("bug_labels names at most %d labels", maxBugLabels)
		}
		for _, label := range labels {
			if err := checkLabel("bug_labels", label); err != nil {
				return err
			}
		}
		return nil
	},
}

func init() { maps.Copy(economyKeys, tieringKeys) }

func oneOf(key string, values ...string) func(json.RawMessage) error {
	return func(raw json.RawMessage) error {
		var s string
		if json.Unmarshal(raw, &s) != nil || !slices.Contains(values, s) {
			return invalid("%s is one of %s", key, strings.Join(values, ", "))
		}
		return nil
	}
}

func checkLabel(key, label string) error {
	if strings.TrimSpace(label) == "" || len(label) > maxLabelBytes || strings.ContainsFunc(label, unicode.IsControl) {
		return invalid("%s: a label is 1 to %d bytes on one line", key, maxLabelBytes)
	}
	return nil
}

// checkTiers checks a tiers object: known tiers and providers, a model name or empty, and an effort the provider
// takes or empty.
func checkTiers(raw json.RawMessage) error {
	var tiers map[string]map[string]json.RawMessage
	if err := json.Unmarshal(raw, &tiers); err != nil || tiers == nil {
		return invalid("tiers maps a tier to a provider to {model, effort}")
	}
	for _, tier := range slices.Sorted(maps.Keys(tiers)) {
		if !slices.Contains(protocol.Tiers, tier) {
			return invalid("tiers: unknown tier %q (one of %s)", tier, strings.Join(protocol.Tiers, ", "))
		}
		for _, provider := range slices.Sorted(maps.Keys(tiers[tier])) {
			if !slices.Contains(TierProviders, provider) {
				return invalid("tiers.%s: unknown provider %q (claude or codex)", tier, provider)
			}
			e, err := tierEntry(tiers[tier][provider])
			if err != nil {
				return invalid("tiers.%s.%s: %s", tier, provider, err)
			}
			if len(e.Model) > maxTierModel || strings.ContainsFunc(e.Model, unicode.IsSpace) || strings.HasPrefix(e.Model, "-") {
				return invalid("tiers.%s.%s: the model is a model name or empty", tier, provider)
			}
			if err := protocol.ValidateEffort(provider, e.Effort); err != nil {
				return invalid("tiers.%s.%s: %s", tier, provider, err)
			}
		}
	}
	return nil
}

// Project is the tier settings as atc_project shows them, without the review settings.
func (t Tiering) Project() protocol.ProjectTiers {
	return protocol.ProjectTiers{
		Tiers: t.Tiers, TierChoice: t.TierChoice, DefaultTier: t.DefaultTier, RiskLabels: t.RiskLabels, BugsFirst: t.BugsFirst,
		BugLabels: t.BugLabels,
	}
}

// tierEntry reads one entry of a tiers object: an object of model and effort, both strings; any other key is refused
// by name, so a misspelt key never stores a setting that changes nothing.
func tierEntry(raw json.RawMessage) (TierEntry, error) {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil || keys == nil {
		return TierEntry{}, errors.New("an entry is {model, effort}")
	}
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		if key != "model" && key != "effort" {
			return TierEntry{}, fmt.Errorf("unknown key %q (model or effort)", key)
		}
	}
	var e TierEntry
	if err := json.Unmarshal(raw, &e); err != nil {
		return TierEntry{}, errors.New("model and effort are strings")
	}
	return e, nil
}
