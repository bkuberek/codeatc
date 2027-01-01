package store

import (
	"encoding/json"
	"maps"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The review setting of proposal 0011, slice E3 (coordinators.md, "Review sizing"), kept in projects.economy beside
// the other economy settings.

// parseReviewSizing reads review_sizing of a stored economy object: off unless it is true.
func parseReviewSizing(doc map[string]json.RawMessage) bool {
	var on bool
	if v, ok := doc["review_sizing"]; ok {
		_ = json.Unmarshal(v, &on)
	}
	return on
}

// reviewKeys are slice E3's review keys of projects.economy, each with its check; init adds them to economyKeys.
var reviewKeys = map[string]func(json.RawMessage) error{
	"review_sizing": func(raw json.RawMessage) error {
		var b bool
		if json.Unmarshal(raw, &b) != nil {
			return invalid("review_sizing is true or false")
		}
		return nil
	},
}

func init() { maps.Copy(economyKeys, reviewKeys) }

// Project is the tier settings and review sizing as atc_project shows them under tiers.
func (e Economy) Project() protocol.ProjectTiers {
	out := e.Tiering.Project()
	out.ReviewSizing = e.ReviewSizing
	return out
}
