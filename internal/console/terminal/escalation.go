package terminal

import (
	"context"
	"errors"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// errEscalationOff refuses a launch that names escalates when the project's escalation setting is off.
var errEscalationOff = protocol.Invalid("escalates is refused: escalation is off for this project")

// withEscalation checks a launch that escalates a failed attempt (coordinators.md, "Escalation") once its tier is
// resolved: the escalated lane, by lane ID or handle, is a session of the same project, and the launch's tier is above
// the tier that lane ran at. It links the launch to that lane, gives it the lane's issue when it names none, and puts
// the findings at the end of its opening prompt. A launch that escalates nothing, and a relaunch, are unchanged.
func (m *Module) withEscalation(ctx context.Context, req LaunchRequest, project store.Project) (LaunchRequest, error) {
	if err := protocol.CheckEscalation(req.Escalates, req.Findings, req.Role); err != nil {
		return req, err
	}
	if req.Escalates == "" || req.keepTier || req.resumedFrom != "" {
		return req, nil
	}
	if project.EconomySettings().Escalation == store.EscalationOff {
		return req, errEscalationOff
	}
	failed, err := m.escalatedLane(ctx, req.Escalates)
	if err != nil {
		return req, err
	}
	name := cmpOr(failed.Handle, failed.LaneID)
	switch {
	case failed.ProjectID == nil || *failed.ProjectID != project.ID:
		return req, protocol.Invalid("escalates names %s, a session of another project", name)
	case failed.Role == protocol.RoleCoordinator:
		return req, protocol.Invalid("escalates names %s, a coordinator, not an attempt", name)
	case failed.Live():
		return req, protocol.Invalid("escalates names %s, which is still live; stop it first", name)
	case req.IssueRef != "" && failed.IssueRef != nil && *failed.IssueRef != "" && req.IssueRef != *failed.IssueRef:
		return req, protocol.Invalid("escalates names %s, an attempt at %s, not %s", name, *failed.IssueRef, req.IssueRef)
	case protocol.TierRank(req.Tier) <= protocol.TierRank(failed.Tier):
		return req, protocol.Invalid("an escalation raises the tier; %s ran at %s", name, failed.Tier)
	}
	req.escalatedFrom = failed.LaneID
	if req.IssueRef == "" {
		req.IssueRef = deref(failed.IssueRef)
	}
	req.Prompt = withFindings(req.Prompt, name, failed.Tier, req.Findings)
	return req, nil
}

// escalatedLane reads the lane an escalation names, by lane ID or handle (lane:<id> and handle:<h> too): 404 when neither finds one.
func (m *Module) escalatedLane(ctx context.Context, ref string) (store.Session, error) {
	s, err := m.routes.Store().ResolveSession(ctx, ref)
	if errors.Is(err, store.ErrNotFound) {
		return s, protocol.NewError(protocol.CodeNotFound, "escalates names %s, which is no session", ref)
	}
	return s, err
}

// withFindings puts an escalation's findings at the end of the opening prompt, as the last section of its card.
func withFindings(prompt, name, tier, findings string) string {
	findings = strings.TrimSpace(findings)
	ran := name
	if tier != "" {
		ran += ", at " + tier
	}
	section := "Findings: this task escalates the failed attempt " + ran + "."
	if findings != "" {
		section += "\n\n" + findings
	}
	if strings.TrimSpace(prompt) == "" {
		return section
	}
	return strings.TrimRight(prompt, "\n") + "\n\n" + section
}
