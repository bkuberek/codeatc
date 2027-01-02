package coordinators

import "github.com/bkuberek/codeatc/internal/store"

// briefEscalation is what the brief says of a failed attempt (coordinators.md, "Escalation" and "Task cards").
type briefEscalation struct {
	// Rule is who picks the higher tier, coordinator or owner; empty when escalation is off, and the brief then
	// carries neither the escalation rule nor the card's shape.
	Rule string
	// Rounds is escalate_after_review_rounds.
	Rounds int
}

func briefEscalationOf(p store.Project) briefEscalation {
	e := p.EconomySettings().Escalating
	if e.Escalation == store.EscalationOff {
		return briefEscalation{}
	}
	return briefEscalation{Rule: e.Escalation, Rounds: e.EscalateAfterReviewRounds}
}
