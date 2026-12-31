package store

import (
	"encoding/json"
	"maps"
)

// The escalation settings of proposal 0011, slice E3 (coordinators.md, "Escalation"), kept in projects.economy beside
// the other economy settings.
const (
	EscalationCoordinator = "coordinator" // the coordinator picks a higher tier for a failed attempt
	EscalationOwner       = "owner"       // the coordinator asks the owner, offering each higher tier
	EscalationOff         = "off"         // the brief carries no escalation rule

	DefaultEscalateAfterReviewRounds = 2
	MaxEscalateAfterReviewRounds     = 10
)

// Escalating is the part of the economy settings that says what follows a failed attempt.
type Escalating struct {
	// Escalation is who chooses the higher tier of a failed attempt: coordinator, owner, or off.
	Escalation string `json:"escalation"`
	// EscalateAfterReviewRounds is how many review rounds asking for changes on the same point fail an attempt.
	EscalateAfterReviewRounds int `json:"escalate_after_review_rounds"`
}

func defaultEscalating() Escalating {
	return Escalating{Escalation: EscalationCoordinator, EscalateAfterReviewRounds: DefaultEscalateAfterReviewRounds}
}

// parseEscalating reads the escalation settings of a stored economy object with their defaults.
func parseEscalating(doc map[string]json.RawMessage) Escalating {
	e := defaultEscalating()
	if v, ok := doc["escalation"]; ok {
		_ = json.Unmarshal(v, &e.Escalation)
	}
	if v, ok := doc["escalate_after_review_rounds"]; ok {
		_ = json.Unmarshal(v, &e.EscalateAfterReviewRounds)
	}
	return e
}

// escalatingKeys are slice E3's keys of projects.economy, each with its check; init adds them to economyKeys.
var escalatingKeys = map[string]func(json.RawMessage) error{
	"escalation":                   oneOf("escalation", EscalationCoordinator, EscalationOwner, EscalationOff),
	"escalate_after_review_rounds": intIn("escalate_after_review_rounds", 1, MaxEscalateAfterReviewRounds),
}

func init() { maps.Copy(economyKeys, escalatingKeys) }
