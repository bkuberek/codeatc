package coordinators

import (
	"context"
	"errors"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The levels of store.Session.Lead (coordinators.md, "Leads").
const (
	notLead = 0
	// leadLevel is an on-demand lead, which the project's coordinator launches into a stream.
	leadLevel = 1
	// subLeadLevel is a sub-lead, which a lead launches into its own stream at lead_depth 3.
	subLeadLevel = 2
)

// leadLaunchLevel is the level of the lead a caller's atc_launch {lead: true} would start, or the refusal: only the
// project's coordinator launches a lead, and only a lead at lead_depth 3 a sub-lead into its own stream, while the
// project allows leads (403 forbidden otherwise). stream is the stream launchStream settled, "" for none.
func leadLaunchLevel(caller store.Session, p store.Project, stream string) (int, error) {
	forbid := func(format string, args ...any) (int, error) {
		return notLead, protocol.NewError(protocol.CodeForbidden, format, args...)
	}
	if !p.LeadsAllowed {
		return forbid("the owner does not allow leads in %s: handle the stream's items yourself", p.Slug)
	}
	switch {
	case caller.CoordinatedStream(p) == "":
		if stream == "" {
			return notLead, protocol.Invalid("a lead is launched into a stream: name it")
		}
		return leadLevel, nil
	case caller.Lead == leadLevel && p.LeadDepth >= 3:
		return subLeadLevel, nil
	case caller.Lead == leadLevel:
		return forbid("%s has lead_depth %d: a lead launches workers and on-demand role sessions, never a lead", p.Slug, p.LeadDepth)
	case caller.Lead == subLeadLevel:
		return forbid("a sub-lead launches workers only")
	}
	return forbid("only the project's coordinator launches a lead, and a lead a sub-lead at lead_depth 3")
}

// leadLimits refuses a lead's launch into a stream (its ID or slug) that the project's lead settings forbid, read on q
// so that the launch transaction reads them under its lock: leads turned off or a stream whose lead is not on_demand
// (403 forbidden), and max_leads or max_leads_per_stream reached (429 limit_reached). Every live lead counts, pending
// ones and sub-leads included.
func leadLimits(ctx context.Context, q *store.Queries, p store.Project, stream string) error {
	if !p.LeadsAllowed {
		return protocol.NewError(protocol.CodeForbidden, "the owner does not allow leads in %s", p.Slug)
	}
	s, err := q.FindStream(ctx, p.ID, stream)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return protocol.NewError(protocol.CodeNotFound, "the project %s has no stream %s", p.Slug, stream)
	case err != nil:
		return err
	case s.Lead != protocol.StreamLeadOnDemand:
		return protocol.NewError(protocol.CodeForbidden, "the stream %s has the lead %s, not on_demand: the owner sets it in Settings", s.Slug, s.Lead)
	}
	live := store.SessionFilter{ProjectID: p.ID, Leads: true, Kind: store.KindManaged, Live: true}
	leads, err := q.CountSessions(ctx, live)
	if err != nil {
		return err
	}
	if leads >= p.MaxLeads {
		return protocol.NewError(protocol.CodeLimitReached, "%s: %d leads of the project are live, its max_leads is %d; stop one whose batch is merged, or wait",
			p.Slug, leads, p.MaxLeads)
	}
	live.StreamID = s.ID
	inStream, err := q.CountSessions(ctx, live)
	if err != nil {
		return err
	}
	if inStream >= p.MaxLeadsPerStream {
		return protocol.NewError(protocol.CodeLimitReached, "%s: the stream %s has %d live leads, the project's max_leads_per_stream is %d",
			p.Slug, s.Slug, inStream, p.MaxLeadsPerStream)
	}
	return nil
}

// approvalLeadLevel is the level of the lead an approved launch starts: a sub-lead when the lane that asked is a lead.
func (m *Module) approvalLeadLevel(ctx context.Context, a store.Approval) (int, error) {
	requester, err := m.st.GetSession(ctx, deref(a.RequestedByLaneID))
	if err != nil {
		return notLead, err
	}
	if requester.Lead == leadLevel {
		return subLeadLevel, nil
	}
	return leadLevel, nil
}

// stopsLead says whether a coordinator may stop a lead (coordinators.md, "Leads"): the project's coordinator stops any
// lead of its project, and a lead the sub-leads it launched.
func stopsLead(coordinator store.Session, p store.Project, launch store.Session) bool {
	switch {
	case launch.Lead == notLead || launch.Role != store.RoleCoordinator:
		return false
	case coordinator.CoordinatedStream(p) == "":
		return true
	}
	return coordinator.Lead == leadLevel && launch.Lead == subLeadLevel && deref(launch.CoordinatorLaneID) == coordinator.LaneID
}
