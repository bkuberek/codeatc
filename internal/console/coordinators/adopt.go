package coordinators

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The notices of letting a coordinator go (coordinators.md, "Coordinator sessions").
const (
	releasedNotice = "The owner released you as the coordinator of %s. You are no longer its coordinator: coordinator:%s " +
		"no longer reaches you, and atc_launch and atc_stop refuse you. Keep running as before; the workers you started keep running."
	releasedManualNotice = "The owner set the project %s to the manual level, which has no coordinator, so you are no longer " +
		"its coordinator: coordinator:%[1]s no longer reaches you, and atc_launch and atc_stop refuse you. Keep running as before."
	releasedRemovedNotice = "The owner removed the project %s, so you are no longer its coordinator. Keep running as before."
	adoptedEndedNotice    = "The coordinator of %s, lane:%s (%s), ended. You made that session the coordinator and the console " +
		"did not launch it, so the console does not restart it: %s has no coordinator now. Make another of its sessions the " +
		"coordinator, or start a new one, from the project's page."
)

// briefPartBytes is the most of the brief one message carries: a message body is at most 8 KiB, and each part
// starts with a line that numbers it.
const briefPartBytes = store.MaxBodyBytes - 64

// priorRole is the role a session goes back to when it stops being a coordinator: a session the owner drives, as an
// observed session is when discovery finds it, or a worker, as a managed session the owner launches is.
func priorRole(s store.Session) string {
	// A managed lane resumed here from an observed session is the owner's own, driven, as the observed one was.
	if s.Kind == store.KindManaged && s.ResumedFromLaneID == nil {
		return store.RoleWorker
	}
	return store.RoleDriven
}

// adoptable refuses a session the owner may not make the project's coordinator: one that has ended or not started,
// one of another project, one holding another role, one that cannot take messages (a coordinator gets
// its brief and its workers' answers as messages), and any while the project is manual or has a coordinator that runs.
func adoptable(ctx context.Context, q *store.Queries, p store.Project, s store.Session) error {
	switch {
	case p.Autonomy == store.AutonomyManual:
		return protocol.Invalid("%s is at the manual level, which has no coordinator: set it to supervised or autonomous first", p.Slug)
	case s.State == store.StateEnded:
		return protocol.NewError(protocol.CodeLaneEnded, "lane:%s has ended", s.LaneID)
	case s.State == store.StatePending:
		return protocol.Invalid("lane:%s has not started yet", s.LaneID)
	case s.ProjectID == nil || *s.ProjectID != p.ID:
		return protocol.Invalid("lane:%s is not a session of %s: only a session of the project can be its coordinator", s.LaneID, p.Slug)
	case s.CoordinatedStream(p) != "":
		return protocol.Invalid("lane:%s is the coordinator of a stream of %s: release it there first", s.LaneID, p.Slug)
	case s.Role != store.RoleWorker && s.Role != store.RoleDriven:
		return protocol.Invalid("lane:%s is the %s of %s: release it first", s.LaneID, s.Role, p.Slug)
	}
	others, err := q.ProjectsCoordinatedBy(ctx, s.LaneID)
	if err != nil {
		return err
	}
	for _, o := range others {
		if o.ID != p.ID {
			return protocol.Invalid("lane:%s is the coordinator of %s: release it there first", s.LaneID, o.Slug)
		}
	}
	if p.CoordinatorLaneID != nil && *p.CoordinatorLaneID != s.LaneID {
		current, err := q.GetSession(ctx, *p.CoordinatorLaneID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err == nil && current.Live() {
			return protocol.Invalid("the coordinator of %s is running (lane:%s): release or stop it first", p.Slug, current.LaneID)
		}
	}
	if ok, why := messaging.CanReceive(s); !ok {
		return protocol.NewError(protocol.CodeUndeliverable, "lane:%s cannot take messages, which is how a coordinator gets its brief and its workers' answers: %s", s.LaneID, why)
	}
	return nil
}

// adoptCoordinator is `PUT /v1/projects/{project}/coordinator` with {"lane_id": "...", "brief": "..."}: the owner
// makes a live session of the project its coordinator. The session's role becomes coordinator and the project names
// it, in one transaction. A brief is sent only when the owner gives one: the text of "brief", which the UI fills from
// GET .../brief?lane= for the owner to edit, goes as the owner's instruction in the same transaction; without it the
// console sends nothing. The console never restarts an adopted coordinator. Naming the coordinator the project has
// changes nothing.
func (m *Module) adoptCoordinator(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in struct {
		LaneID string `json:"lane_id"`
		Brief  string `json:"brief"`
	}
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if in.LaneID == "" {
		return protocol.Invalid("lane_id names the session to make the coordinator")
	}
	brief, err := checkAdoptBrief(in.Brief)
	if err != nil {
		return err
	}
	ctx := r.Context()
	p, err := m.liveProject(ctx, r.PathValue("project"))
	if err != nil {
		return err
	}
	if p.Autonomy == store.AutonomyManual {
		return protocol.Invalid("%s is at the manual level, which has no coordinator: set it to supervised or autonomous first", p.Slug)
	}
	s, err := m.st.GetSession(ctx, in.LaneID)
	if errors.Is(err, store.ErrNotFound) {
		return protocol.NewError(protocol.CodeNotFound, "no session lane:%s", in.LaneID)
	}
	if err != nil {
		return err
	}
	if deref(p.CoordinatorLaneID) == s.LaneID && s.Live() {
		return m.writeAdopted(w, r, p, nil)
	}
	if err := adoptable(ctx, m.st.Queries, p, s); err != nil {
		return err
	}
	by := store.OwnerActor(owner.Login)
	var sent []string
	err = m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		// What was read above is read again under the transaction, which every writer of the store takes in turn.
		project, err := tx.GetProject(ctx, p.ID)
		if err != nil {
			return err
		}
		session, err := tx.GetSession(ctx, s.LaneID)
		if err != nil {
			return err
		}
		if project.Autonomy != store.AutonomyManual && deref(project.CoordinatorLaneID) == session.LaneID && session.Live() {
			return nil
		}
		if err := adoptable(ctx, tx.Queries, project, session); err != nil {
			return err
		}
		if project.CoordinatorAdopted && project.CoordinatorLaneID != nil {
			// The adopted coordinator it replaces has ended; it goes back to its role.
			if err := m.restoreRole(ctx, tx, project, *project.CoordinatorLaneID, by); err != nil {
				return err
			}
		}
		if err := tx.SetProjectCoordinator(ctx, project.ID, session.LaneID, true, by); err != nil {
			return err
		}
		if _, err := tx.SetSessionRole(ctx, session.LaneID, store.RoleCoordinator, project.ID, by); err != nil {
			return err
		}
		if brief == "" {
			return nil
		}
		sent, err = sendBrief(ctx, tx, session, brief, owner.Login)
		return err
	})
	if err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.gaveUp, s.LaneID)
	m.mu.Unlock()
	m.hub.Poke()
	m.log.Info("session adopted as coordinator", "project", p.Slug, "lane", s.LaneID)
	if p, err = m.st.GetProject(ctx, p.ID); err != nil {
		return err
	}
	return m.writeAdopted(w, r, p, sent)
}

// maxAdoptBriefParts bounds the brief an owner sends with an adoption: it goes in at most eight messages.
const maxAdoptBriefParts = 8

// maxAdoptBriefBytes is the most bytes a brief can have and still be worth splitting. A cut at a section leaves a
// part short, so a brief of this size can need more than maxAdoptBriefParts parts: checkAdoptBrief counts them.
const maxAdoptBriefBytes = maxAdoptBriefParts * briefPartBytes

// checkAdoptBrief trims the brief an adoption (of a coordinator or of a standing role) carries and refuses one that
// would go in more than maxAdoptBriefParts parts, counted on the split sendBrief makes.
func checkAdoptBrief(raw string) (string, error) {
	brief := strings.TrimSpace(raw)
	if len(brief) > maxAdoptBriefBytes {
		return "", protocol.Invalid("the brief is %d bytes, more than the %d parts of at most %d bytes an adoption takes", len(brief), maxAdoptBriefParts, briefPartBytes)
	}
	if n := len(splitBrief(brief, briefPartBytes)); n > maxAdoptBriefParts {
		return "", protocol.Invalid("the brief is %d bytes and goes in %d parts; at most %d parts of at most %d bytes: shorten it", len(brief), n, maxAdoptBriefParts, briefPartBytes)
	}
	return brief, nil
}

// writeAdopted answers an adoption: the project, and the IDs of the messages that carry the brief.
func (m *Module) writeAdopted(w http.ResponseWriter, r *http.Request, p store.Project, sent []string) error {
	names, err := m.machineNames(r.Context())
	if err != nil {
		return err
	}
	v, err := m.projectView(r.Context(), p, names)
	if err != nil {
		return err
	}
	if sent == nil {
		sent = []string{}
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"project": v, "message_ids": sent})
	return nil
}

// sendBrief writes the brief as the owner's instruction to the session, in as many messages as its length needs.
func sendBrief(ctx context.Context, tx *store.Tx, s store.Session, brief, owner string) ([]string, error) {
	parts := splitBrief(brief, briefPartBytes)
	ids := make([]string, 0, len(parts))
	generation := s.Generation
	for i, part := range parts {
		if len(parts) > 1 {
			part = fmt.Sprintf("(Coordinator brief, part %d of %d.)\n\n%s", i+1, len(parts), part)
		}
		seq, err := tx.NextSenderSeq(ctx, store.FromOwner, owner)
		if err != nil {
			return nil, err
		}
		msg, _, err := tx.CreateMessage(ctx, store.NewMessage{
			Address: protocol.AddressLane + s.LaneID, ToLaneID: s.LaneID, ToGeneration: &generation,
			FromKind: store.FromOwner, FromID: owner, SenderSeq: seq, Kind: store.MsgInstruction, Body: part,
			Actor: store.OwnerActor(owner),
		})
		if err != nil {
			return nil, err
		}
		ids = append(ids, msg.ID)
	}
	return ids, nil
}

// splitBrief cuts a brief into parts of at most limit bytes, at the start of a section where one fits, else at the
// end of a line.
func splitBrief(brief string, limit int) []string {
	var parts []string
	for len(brief) > limit {
		cut := strings.LastIndex(brief[:limit], "\n## ")
		if cut <= 0 {
			cut = strings.LastIndex(brief[:limit], "\n")
		}
		if cut <= 0 {
			cut = limit
		}
		parts = append(parts, strings.TrimRight(brief[:cut], "\n"))
		brief = strings.TrimLeft(brief[cut:], "\n")
	}
	return append(parts, brief)
}

// releaseCoordinator is `DELETE /v1/projects/{project}/coordinator`: the owner lets the project's coordinator go
// without stopping it. The project has no coordinator after it, and the session goes back to its role and is told.
// A project with no coordinator answers the same.
func (m *Module) releaseCoordinator(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	ctx := r.Context()
	p, err := m.liveProject(ctx, r.PathValue("project"))
	if err != nil {
		return err
	}
	if p, err = m.release(ctx, p, store.OwnerActor(owner.Login), fmt.Sprintf(releasedNotice, p.Slug, p.Slug)); err != nil {
		return err
	}
	return m.writeProject(w, r, http.StatusOK, p)
}

// release clears the project's coordinator and gives the session that was it back its role, in one transaction, and
// tells the session with text when it runs and text is not empty. It answers the project as it is after.
func (m *Module) release(ctx context.Context, p store.Project, by store.Actor, text string) (store.Project, error) {
	var released *store.Session
	err := m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		cur, err := tx.GetProject(ctx, p.ID)
		if err != nil || cur.CoordinatorLaneID == nil {
			return err
		}
		lane := *cur.CoordinatorLaneID
		if err := tx.SetProjectCoordinator(ctx, p.ID, "", false, by); err != nil {
			return err
		}
		s, err := tx.GetSession(ctx, lane)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := m.restoreRole(ctx, tx, cur, lane, by); err != nil {
			return err
		}
		released = &s
		return nil
	})
	if err != nil {
		return p, err
	}
	m.hub.Poke()
	if released != nil {
		m.log.Info("coordinator released", "project", p.Slug, "lane", released.LaneID)
		if text != "" && released.Live() && released.State != store.StatePending {
			m.notifyLaneAs(ctx, *released, store.DigestConfirmation, text)
		}
	}
	return m.st.GetProject(ctx, p.ID)
}

// restoreRole gives a session that coordinated the project back the role it had before.
func (m *Module) restoreRole(ctx context.Context, tx *store.Tx, p store.Project, lane string, by store.Actor) error {
	return m.restoreRoleFrom(ctx, tx, p, lane, store.RoleCoordinator, by)
}

// restoreRoleFrom gives a session that held the role (coordinator, or a standing role's slug) back the role it had
// before: worker or driven (priorRole). A session that holds another role by now is left as it is.
func (m *Module) restoreRoleFrom(ctx context.Context, tx *store.Tx, p store.Project, lane, role string, by store.Actor) error {
	s, err := tx.GetSession(ctx, lane)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil || s.Role != role {
		return err
	}
	_, err = tx.SetSessionRole(ctx, lane, priorRole(s), p.ID, by)
	return err
}

// adoptedEnded lets an adopted standing session that ended go: the console did not launch it and cannot launch it
// again, so the project has none after it, and the owner is told once, unless the owner stopped it.
func (m *Module) adoptedEnded(ctx context.Context, p store.Project, spec standing, s store.Session) error {
	cleared := false
	err := m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		cur, err := spec.reread(ctx, tx.Queries)
		if err != nil || !cur.adopted() || deref(cur.lane()) != s.LaneID {
			return err
		}
		if err := cur.setLane(ctx, tx, "", false, store.SystemActor); err != nil {
			return err
		}
		cleared = true
		return m.restoreRoleFrom(ctx, tx, p, s.LaneID, spec.slug(), store.SystemActor)
	})
	if err != nil || !cleared {
		return err
	}
	m.hub.Poke()
	m.log.Info("adopted standing session ended; not restarted", "project", p.Slug, "role", spec.slug(), "lane", s.LaneID)
	if !stoppedByOwner(s) {
		m.notifyOwner(ctx, s.LaneID, spec.endedNotice(s))
	}
	return nil
}

// sessionLabel names a session for the owner: its title, else its provider.
func sessionLabel(s store.Session) string {
	if t := deref(s.Title); t != "" {
		return t
	}
	return s.Provider
}
