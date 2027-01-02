package coordinators

import (
	"context"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// notifyOwner puts a notice of the console in the owner's inbox, naming the session it is about, which the owner's reply
// to it reaches (messaging.md, "Replies to notices of the console"). A notice that cannot be written is logged: what it
// reports has happened anyway.
func (m *Module) notifyOwner(ctx context.Context, about, text string) {
	m.notice(ctx, store.NewMessage{Address: protocol.AddressOwner, AboutLaneID: about}, text)
}

// notifyLaneAs sends a notice of the console to a live session. Its machine delivers it as any message; a kill switch
// never holds the console's own messages back. The class is the notice's for a coordinator's digest (messaging.md, "Digest"):
// store.ClassWake for one that needs a decision, a Digest class, or "" for any other notice.
func (m *Module) notifyLaneAs(ctx context.Context, s store.Session, class, text string) {
	generation := s.Generation
	m.notice(ctx, store.NewMessage{Address: protocol.AddressLane + s.LaneID, ToLaneID: s.LaneID, ToGeneration: &generation, Class: class}, text)
	m.hub.Poke()
}

// notifyProject sends a notice to every live session of a project in one of the roles. They are the switches' notices,
// the owner's action: they wake a coordinator.
func (m *Module) notifyProject(ctx context.Context, projectID string, roles []string, text string) {
	for _, role := range roles {
		sessions, err := m.st.ListSessions(ctx, store.SessionFilter{ProjectID: projectID, Role: role, Live: true, Limit: 1000})
		if err != nil {
			m.log.Warn("the sessions of a project could not be told", "project", projectID, "error", err)
			return
		}
		for _, s := range sessions {
			if s.State != store.StatePending {
				m.notifyLaneAs(ctx, s, store.ClassWake, text)
			}
		}
	}
}

// projectRoles is the built-ins given, then the slugs of the project's roles: whom a notice of a switch reaches
// (roles.md, "Autonomy and kill switches"). The roles that cannot be read are left out, and logged.
func (m *Module) projectRoles(ctx context.Context, projectID string, builtins ...string) []string {
	roles, err := m.st.ListRoles(ctx, projectID)
	if err != nil {
		m.log.Warn("the roles of a project could not be read", "project", projectID, "error", err)
		return builtins
	}
	for _, r := range roles {
		builtins = append(builtins, r.Slug)
	}
	return builtins
}

// notifyStandingRoles sends a notice to every live session of a standing role of every project, which hands-off
// pauses as it does the coordinators.
func (m *Module) notifyStandingRoles(ctx context.Context, text string) {
	roles, err := m.st.ListLiveRoles(ctx)
	if err != nil {
		m.log.Warn("the roles could not be told", "error", err)
		return
	}
	for _, r := range roles {
		if r.Standing() {
			m.notifyProject(ctx, r.ProjectID, []string{r.Slug}, text)
		}
	}
}

// notifyCoordinators sends a notice to every live coordinator of every project.
func (m *Module) notifyCoordinators(ctx context.Context, text string) {
	sessions, err := m.st.ListSessions(ctx, store.SessionFilter{Role: store.RoleCoordinator, Live: true, Limit: 1000})
	if err != nil {
		m.log.Warn("the coordinators could not be told", "error", err)
		return
	}
	for _, s := range sessions {
		if s.State != store.StatePending {
			m.notifyLaneAs(ctx, s, store.ClassWake, text)
		}
	}
}

// notice writes one message of the console, with the next sequence number of the console as a sender.
func (m *Module) notice(ctx context.Context, msg store.NewMessage, text string) {
	if len(text) > store.MaxBodyBytes {
		text = text[:store.MaxBodyBytes]
	}
	ctx = context.WithoutCancel(ctx)
	err := m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		return writeNotice(ctx, tx, msg, text)
	})
	if err != nil {
		m.log.Warn("a notice of the console could not be written", "address", msg.Address, "error", err)
	}
}

// notifyOwnerOperational keeps the restart notice and its optional alert in one transaction.
func (m *Module) notifyOwnerOperational(ctx context.Context, s store.Session, text string) {
	err := m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		seq, err := tx.NextSenderSeq(ctx, store.FromSystem, store.SystemActor.ID)
		if err != nil {
			return err
		}
		msg, _, err := tx.CreateMessage(ctx, store.NewMessage{Address: protocol.AddressOwner, FromKind: store.FromSystem, FromID: store.SystemActor.ID,
			SenderSeq: seq, Kind: store.MsgNotice, Body: text, AboutLaneID: s.LaneID})
		if err != nil {
			return err
		}
		if s.ProjectID == nil {
			return nil
		}
		return tx.OperationalNotification(ctx, *s.ProjectID, msg.ID, "restart_exhausted")
	})
	if err != nil {
		m.log.Warn("operational notice could not be stored")
	}
	m.hub.Poke()
}

// writeNotice uses the caller's transaction so a notice can commit with the fact it reports.
func writeNotice(ctx context.Context, tx *store.Tx, msg store.NewMessage, text string) error {
	if len(text) > store.MaxBodyBytes {
		text = text[:store.MaxBodyBytes]
	}
	seq, err := tx.NextSenderSeq(ctx, store.FromSystem, store.SystemActor.ID)
	if err != nil {
		return err
	}
	msg.FromKind, msg.FromID, msg.SenderSeq, msg.Kind, msg.Body = store.FromSystem, store.SystemActor.ID, seq, store.MsgNotice, text
	_, _, err = tx.CreateMessage(ctx, msg)
	return err
}
