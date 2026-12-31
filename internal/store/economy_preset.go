package store

import "encoding/json"

// The preset key of proposal 0011, slice E6 (console-api.md, "Economy presets"), kept in projects.economy beside the
// other economy settings: the preset of the Models and tiers panel the owner applied last. It changes no behaviour.
const (
	PresetDefaults = "defaults"
	PresetEconomy  = "economy"
)

func init() { economyKeys["preset"] = oneOf("preset", PresetDefaults, PresetEconomy) }

// parsePreset reads preset of a stored economy object: "" when the owner applied none.
func parsePreset(doc map[string]json.RawMessage) string {
	var preset string
	if v, ok := doc["preset"]; ok {
		_ = json.Unmarshal(v, &preset)
	}
	return preset
}
