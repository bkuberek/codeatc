package coordinators

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The owner's routes of a standing stream's coordinator (coordinators.md, "Streams"), as the project coordinator's
// and a standing role's.
const (
	PathStreamStart   = PathStream + "/start"
	PathStreamSession = PathStream + "/session"
	PathStreamBrief   = PathStream + "/brief"
)

// The notices of a stream's coordinator.
const (
	streamReleasedNotice = "The owner released you as the coordinator of the stream %s of %s. You are no longer its coordinator: %s " +
		"no longer reaches you, and atc_launch and atc_stop refuse you. Keep running as before; the workers you started keep running."
	streamReleasedManualNotice = "The owner set the project %s to the manual level, which has no coordinator, so you are no longer the " +
		"coordinator of its stream %s: %s no longer reaches you, and atc_launch and atc_stop refuse you. Keep running as before."
	streamAdoptedEndedNotice = "The coordinator of the stream %s of %s, lane:%s (%s), ended. You made that session the stream's coordinator " +
		"and the console did not launch it, so the console does not restart it: the stream has no coordinator now. Adopt another " +
		"session, or start a new one, from the project's page."
)

// streamSpec is a standing stream's coordinator as a standing session the supervisor looks after: its session is the
// one the stream's row names (workstreams.coordinator_lane_id).
type streamSpec struct {
	p store.Project
	s store.Stream
}

func (c streamSpec) slug() string { return store.RoleCoordinator }
func (c streamSpec) title() string {
	return fmt.Sprintf("The coordinator of the stream %s of %s", c.s.Slug, c.p.Slug)
}
func (c streamSpec) lane() *string { return c.s.CoordinatorLaneID }
func (c streamSpec) adopted() bool { return c.s.CoordinatorAdopted }

func (c streamSpec) setLane(ctx context.Context, tx *store.Tx, lane string, adopted bool, by store.Actor) error {
	return tx.SetStreamCoordinator(ctx, c.s.ID, lane, adopted, by)
}

func (c streamSpec) reread(ctx context.Context, q *store.Queries) (standing, error) {
	s, err := q.GetStream(ctx, c.s.ID)
	return streamSpec{p: c.p, s: s}, err
}

func (c streamSpec) endedNotice(s store.Session) string {
	return fmt.Sprintf(streamAdoptedEndedNotice, c.s.Slug, c.p.Slug, s.LaneID, sessionLabel(s))
}

// atManual stops a stream coordinator the console launched, and lets an adopted one go, as the project's.
func (c streamSpec) atManual(ctx context.Context, m *Module, current store.Session) error {
	if c.s.CoordinatorAdopted {
		address := protocol.StreamCoordinatorAddress(c.p.Slug, c.s.Slug)
		return m.releaseStreamCoordinator(ctx, c.p, c.s, store.SystemActor, fmt.Sprintf(streamReleasedManualNotice, c.p.Slug, c.s.Slug, address))
	}
	if current.Live() && current.StopRequestedAt == nil {
		_, _, err := m.term.Stop(ctx, current.LaneID, terminal.StopRequest{Mode: protocol.StopGraceful}, store.SystemActor)
		return err
	}
	return nil
}

// restart is the console's own restart of a stream coordinator it launched that ended, resumed or fresh by the
// project's coordinator_restart_resume. With standing_leads_allowed off it starts none.
func (c streamSpec) restart(ctx context.Context, m *Module, current store.Session) error {
	if !c.p.StandingLeadsAllowed {
		return nil
	}
	return m.restartEndedCoordinator(ctx, streamProject(c.p), c, current)
}

// streamProject is the project as a stream coordinator's start and restart read it: the project's coordinator_prompt
// is its own coordinator's, so a stream coordinator's fresh restart repeats its last opening prompt instead.
func streamProject(p store.Project) store.Project {
	p.CoordinatorPrompt = ""
	return p
}

// checkStreamLead refuses a stream coordinator the stream may not get now: the project at manual, a lead other than
// standing, or standing_leads_allowed off.
func checkStreamLead(p store.Project, s store.Stream) error {
	switch {
	case p.Autonomy == store.AutonomyManual:
		return protocol.Invalid("%s is at the manual level, which has no coordinator", p.Slug)
	case s.Lead != protocol.StreamLeadStanding:
		return protocol.Invalid("the stream %s has the lead %s: set it to standing to give it a coordinator of its own", s.Slug, s.Lead)
	case !p.StandingLeadsAllowed:
		return protocol.Invalid("the project %s has standing_leads_allowed off: its streams get no new coordinator", p.Slug)
	}
	return nil
}

// startStream is `POST /v1/projects/{project}/streams/{stream}/start`: the owner starts the stream's coordinator, or
// restarts the ended one the console launched, with the body of the project coordinator's start.
func (m *Module) startStream(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var body StartRequest
	if r.ContentLength != 0 {
		if err := protocol.DecodeBody(w, r, &body); err != nil {
			return err
		}
	}
	p, s, err := m.streamOf(r)
	if err != nil {
		return err
	}
	body.safety = terminal.OwnerSafety(body.Override)
	started, err := m.StartStream(r.Context(), p, s, body, store.OwnerActor(owner.Login))
	if err != nil {
		return err
	}
	answer := laneAnswer(started)
	answer["handle"] = started.Handle
	protocol.WriteJSON(w, http.StatusCreated, answer)
	return nil
}

// StartStream starts a standing stream's coordinator (coordinators.md, "Streams", Start): a new lane with the role
// coordinator and the stream, or the next generation of the ended lane the console launched when the settings still
// name its provider and machine, resumed when the body asks.
func (m *Module) StartStream(ctx context.Context, p store.Project, s store.Stream, body StartRequest, by store.Actor) (store.Session, error) {
	if err := body.check(); err != nil {
		return store.Session{}, err
	}
	if err := checkStreamLead(p, s); err != nil {
		return store.Session{}, err
	}
	current, err := m.sessionOf(ctx, s.CoordinatorLaneID)
	if err != nil {
		return store.Session{}, err
	}
	if current != nil && current.Live() {
		return store.Session{}, protocol.Invalid("the coordinator of the stream %s runs (lane:%s): release or stop it first", s.Slug, current.LaneID)
	}
	if body.Provider != nil {
		if !protocol.ValidProvider(*body.Provider) {
			return store.Session{}, protocol.Invalid("provider is claude or codex")
		}
		if body.Resume && current != nil && *body.Provider != current.Provider {
			return store.Session{}, protocol.Invalid("a resumed coordinator keeps provider %s", current.Provider)
		}
		p.CoordinatorProvider = body.Provider
	}
	sp := streamProject(p)
	var started store.Session
	if body.Resume {
		switch {
		case current == nil || s.CoordinatorAdopted || current.Kind != store.KindManaged:
			return store.Session{}, protocol.Invalid("the stream %s has no coordinator the console launched to resume: start a new one", s.Slug)
		case deref(current.ProviderSessionID) == "":
			return store.Session{}, protocol.Invalid("the last generation of the stream %s's coordinator has no provider session ID, so there is no conversation to resume", s.Slug)
		}
		if err := m.term.CheckConversation(ctx, current.Provider, *current.ProviderSessionID); err != nil {
			return store.Session{}, err
		}
		if body.Prompt == nil {
			notice := ResumeNotice(current.Generation+1, deref(current.EndReason))
			body.Prompt, body.notice = &notice, true
		}
		started, err = m.restart(ctx, nil, sp, *current, body, resumeVerdict{}, by)
	} else {
		started, err = m.startStreamFresh(ctx, sp, s, current, body, by)
	}
	if err != nil {
		return started, err
	}
	m.forgetGaveUp(started.LaneID)
	return started, nil
}

// startStreamFresh starts a new stream coordinator, or the next generation of the ended one the console launched when
// the settings still name its provider and machine. An adopted one that ended is let go first.
func (m *Module) startStreamFresh(ctx context.Context, p store.Project, s store.Stream, current *store.Session, body StartRequest, by store.Actor) (store.Session, error) {
	if p.CoordinatorProvider == nil {
		return store.Session{}, protocol.Invalid("%s names no provider for a new coordinator: set its coordinator_provider first", p.Slug)
	}
	machine, err := coordinatorMachine(ctx, m.st.Queries, p)
	if err != nil {
		return store.Session{}, err
	}
	if current != nil && s.CoordinatorAdopted {
		if err := m.releaseStreamCoordinator(ctx, p, s, by, ""); err != nil {
			return store.Session{}, err
		}
		current = nil
	}
	if current == nil || current.Kind != store.KindManaged || current.Provider != *p.CoordinatorProvider || current.MachineID != machine.ID {
		return m.launchStreamCoordinator(ctx, p, s, machine, body, by)
	}
	return m.restart(ctx, nil, p, *current, body, resumeVerdict{}, by)
}

// launchStreamCoordinator starts a new lane with the role coordinator and the stream, in the checkout of the project's
// home repository on the project's coordinator machine, and records it as the stream's coordinator in the same
// transaction. Its opening prompt is the owner's, or the stream coordinator's brief; its handle is
// <project>-<stream>-coordinator-<n> unless the body names it.
func (m *Module) launchStreamCoordinator(ctx context.Context, p store.Project, s store.Stream, machine store.Machine, body StartRequest, by store.Actor) (store.Session, error) {
	var brief string
	if body.Prompt != nil {
		brief = *body.Prompt
	} else {
		var err error
		if brief, err = m.renderStreamBrief(ctx, p, s, briefPlace{generation: 1}); err != nil {
			return store.Session{}, err
		}
	}
	opts := body.options(protocol.LaunchOptions{})
	// A stream's coordinator starts as the project's does, at the coordinator tier (coordinators.md, "The coordinator's
	// tier").
	model, effort := coordinatorTier(p, *p.CoordinatorProvider)
	var dropped bool
	if deref(p.CoordinatorEffort) == "" && body.Effort == nil {
		effort, dropped = terminal.TierEffort(machine, effort, "")
	}
	if body.Model != nil {
		model = *body.Model
	}
	if body.Effort != nil {
		effort = *body.Effort
	}
	prepared, err := m.term.Prepare(ctx, terminal.LaunchRequest{
		LaunchID: protocol.NewULID(), Machine: machine.ID, Project: p.ID, Provider: *p.CoordinatorProvider, Stream: s.ID,
		Role: protocol.RoleCoordinator, Mode: cmpOr(directoryMode(body.Directory), protocol.ModeCheckout), Directory: body.Directory, Name: body.Name, Prompt: brief, Model: model, Effort: effort,
		AddDirs: opts.AddDirs, CodexConfig: opts.CodexConfig, Safety: body.safety,
	}, by)
	if err != nil {
		return store.Session{}, err
	}
	prepared.Tier = protocol.TierCoordinator
	prepared.TierEffortDropped = dropped
	if prepared.Handle.Name == "" {
		prepared.Handle.Prefix = protocol.HandlePrefix(p.Slug+"-"+s.Slug, machine.Name)
	}
	var launched store.Session
	err = m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		cur, err := tx.GetStream(ctx, s.ID)
		if err != nil {
			return err
		}
		if cur.CoordinatorLaneID != nil && deref(cur.CoordinatorLaneID) != deref(s.CoordinatorLaneID) {
			return protocol.Invalid("the stream %s got another coordinator meanwhile (lane:%s)", s.Slug, *cur.CoordinatorLaneID)
		}
		if launched, _, err = tx.CreateLaunch(ctx, prepared); err != nil {
			return err
		}
		return tx.SetStreamCoordinator(ctx, s.ID, launched.LaneID, false, by)
	})
	if err != nil {
		return launched, err
	}
	m.hub.Poke()
	m.log.Info("stream coordinator launched", "project", p.Slug, "stream", s.Slug, "machine", machine.Name, "lane", launched.LaneID)
	return launched, nil
}

// adoptableIntoStream refuses a session the owner may not make the stream's coordinator: as for a standing role, one
// that has ended or not started, one of another project, one that cannot take messages, and one that is a coordinator
// or a role's session; and one of another stream, and any while the stream has a coordinator that runs.
func adoptableIntoStream(ctx context.Context, q *store.Queries, p store.Project, s store.Stream, session store.Session) error {
	switch {
	case session.State == store.StateEnded:
		return protocol.NewError(protocol.CodeLaneEnded, "lane:%s has ended", session.LaneID)
	case session.State == store.StatePending:
		return protocol.Invalid("lane:%s has not started yet", session.LaneID)
	case session.ProjectID == nil || *session.ProjectID != p.ID:
		return protocol.Invalid("lane:%s is not a session of %s: only a session of the project can coordinate its stream", session.LaneID, p.Slug)
	case session.Role != store.RoleWorker && session.Role != store.RoleDriven:
		return protocol.Invalid("lane:%s is the %s of %s: release it first", session.LaneID, session.Role, p.Slug)
	case session.StreamID != nil && *session.StreamID != s.ID:
		return protocol.Invalid("lane:%s works for another stream of %s: only a session of the stream %s, or of none, can coordinate it", session.LaneID, p.Slug, s.Slug)
	}
	if s.CoordinatorLaneID != nil && *s.CoordinatorLaneID != session.LaneID {
		current, err := q.GetSession(ctx, *s.CoordinatorLaneID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err == nil && current.Live() {
			return protocol.Invalid("the coordinator of the stream %s runs (lane:%s): release or stop it first", s.Slug, current.LaneID)
		}
	}
	if ok, why := messaging.CanReceive(session); !ok {
		return protocol.NewError(protocol.CodeUndeliverable, "lane:%s cannot take messages, which is how a coordinator gets its brief and its workers' answers: %s", session.LaneID, why)
	}
	return nil
}

// adoptStream is `PUT /v1/projects/{project}/streams/{stream}/session` with {"lane_id", "brief"}: the owner makes a
// live session of the project the stream's coordinator, as adoptCoordinator does for the project's. Its role becomes
// coordinator and its stream the stream, in one transaction with the stream's row.
func (m *Module) adoptStream(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in struct {
		LaneID string `json:"lane_id"`
		Brief  string `json:"brief"`
	}
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if in.LaneID == "" {
		return protocol.Invalid("lane_id names the session to make the stream's coordinator")
	}
	brief := strings.TrimSpace(in.Brief)
	if len(brief) > maxAdoptBriefBytes {
		return protocol.Invalid("the brief is %d bytes; at most %d", len(brief), maxAdoptBriefBytes)
	}
	ctx := r.Context()
	p, s, err := m.streamOf(r)
	if err != nil {
		return err
	}
	lane, err := console.ResolveLane(ctx, m.st, in.LaneID)
	if err != nil {
		return err
	}
	session, err := m.st.GetSession(ctx, lane)
	if err != nil {
		return err
	}
	if deref(s.CoordinatorLaneID) == session.LaneID && session.Live() {
		return m.writeStreamWith(w, r, p, s.ID, map[string]any{"message_ids": []string{}})
	}
	if err := checkStreamLead(p, s); err != nil {
		return err
	}
	by := store.OwnerActor(owner.Login)
	sent := []string{}
	err = m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		// What was read above is read again under the transaction, which every writer of the store takes in turn.
		project, err := tx.GetProject(ctx, p.ID)
		if err != nil {
			return err
		}
		cur, err := tx.GetStream(ctx, s.ID)
		if err != nil {
			return err
		}
		if err := checkStreamLead(project, cur); err != nil {
			return err
		}
		target, err := tx.GetSession(ctx, session.LaneID)
		if err != nil {
			return err
		}
		if err := adoptableIntoStream(ctx, tx.Queries, project, cur, target); err != nil {
			return err
		}
		if cur.CoordinatorAdopted && cur.CoordinatorLaneID != nil {
			// The adopted coordinator it replaces has ended; it goes back to its role.
			if err := m.restoreRoleFrom(ctx, tx, project, *cur.CoordinatorLaneID, store.RoleCoordinator, by); err != nil {
				return err
			}
		}
		if err := tx.SetStreamCoordinator(ctx, cur.ID, target.LaneID, true, by); err != nil {
			return err
		}
		if _, err := tx.SetSessionStreamCoordinator(ctx, target.LaneID, project.ID, cur.ID, by); err != nil {
			return err
		}
		if brief == "" {
			return nil
		}
		sent, err = sendBrief(ctx, tx, target, brief, owner.Login)
		return err
	})
	if err != nil {
		return err
	}
	m.forgetGaveUp(session.LaneID)
	m.hub.Poke()
	m.log.Info("session adopted as a stream's coordinator", "project", p.Slug, "stream", s.Slug, "lane", session.LaneID)
	return m.writeStreamWith(w, r, p, s.ID, map[string]any{"message_ids": sent})
}

// releaseStream is `DELETE /v1/projects/{project}/streams/{stream}/session`: the owner lets the stream's coordinator
// go without stopping it. It goes back to its earlier role, keeps its stream, and is told. A stream without one
// answers the same.
func (m *Module) releaseStream(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	p, s, err := m.streamOf(r)
	if err != nil {
		return err
	}
	address := protocol.StreamCoordinatorAddress(p.Slug, s.Slug)
	if err := m.releaseStreamCoordinator(r.Context(), p, s, store.OwnerActor(owner.Login), fmt.Sprintf(streamReleasedNotice, s.Slug, p.Slug, address)); err != nil {
		return err
	}
	return m.writeStreamWith(w, r, p, s.ID, nil)
}

// releaseStreamCoordinator clears the stream's coordinator and gives the session that was it back its role, in one
// transaction, and tells the session with text when it runs and text is not empty.
func (m *Module) releaseStreamCoordinator(ctx context.Context, p store.Project, s store.Stream, by store.Actor, text string) error {
	var released *store.Session
	err := m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		cur, err := tx.GetStream(ctx, s.ID)
		if err != nil || cur.CoordinatorLaneID == nil {
			return err
		}
		lane := *cur.CoordinatorLaneID
		if err := tx.SetStreamCoordinator(ctx, cur.ID, "", false, by); err != nil {
			return err
		}
		session, err := tx.GetSession(ctx, lane)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := m.restoreRoleFrom(ctx, tx, p, lane, store.RoleCoordinator, by); err != nil {
			return err
		}
		released = &session
		return nil
	})
	if err != nil {
		return err
	}
	m.hub.Poke()
	if released != nil {
		m.log.Info("stream coordinator released", "project", p.Slug, "stream", s.Slug, "lane", released.LaneID)
		if text != "" && released.Live() && released.State != store.StatePending {
			m.notifyLaneAs(ctx, *released, store.DigestConfirmation, text)
		}
	}
	return nil
}

// getStreamBrief is `GET /v1/projects/{project}/streams/{stream}/brief?lane=`: the stream coordinator's brief, for
// the session the owner is about to adopt when lane names one, else for a coordinator the console starts.
func (m *Module) getStreamBrief(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	ctx := r.Context()
	p, s, err := m.streamOf(r)
	if err != nil {
		return err
	}
	place := briefPlace{generation: 1}
	if lane := r.URL.Query().Get("lane"); lane != "" {
		resolved, err := console.ResolveLane(ctx, m.st, lane)
		if err != nil {
			return err
		}
		session, err := m.st.GetSession(ctx, resolved)
		if err != nil {
			return err
		}
		if place, err = m.sessionPlace(ctx, session); err != nil {
			return err
		}
	}
	brief, err := m.renderStreamBrief(ctx, p, s, place)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"brief": brief})
	return nil
}

// renderStreamBrief renders the brief of a stream's coordinator that runs at place: the project's core, or its
// brief_template, with .Stream set and .Address the stream's (coordinators.md, "The brief").
func (m *Module) renderStreamBrief(ctx context.Context, p store.Project, s store.Stream, place briefPlace) (string, error) {
	if !place.adopted {
		var err error
		if place, err = launchPlace(ctx, m.st.Queries, p, place.generation); err != nil {
			return "", err
		}
	}
	d, err := briefDataFor(ctx, m.st.Queries, p, place, "")
	if err != nil {
		return "", err
	}
	m.nameLinearProjects(p, &d.Tracker)
	m.nameStreamScopes(p, d.Streams)
	if err := forStream(&d, s.Slug); err != nil {
		return "", err
	}
	return executeBrief(p.BriefTemplate, d)
}

// forStream makes a brief's data a stream coordinator's: .Stream, with the labels of the label streams before it, and
// .Address the stream's, with the review step that names it.
func forStream(d *briefData, slug string) error {
	var earlier []string
	for i := range d.Streams {
		entry := d.Streams[i]
		if entry.Slug == slug {
			entry.Earlier = strings.Join(earlier, ", ")
			d.Stream = &entry
			d.Address = entry.Address
			setReviewPolicy(d)
			return nil
		}
		if entry.ScopeKind == protocol.StreamScopeLabel {
			earlier = append(earlier, entry.ScopeRef)
		}
	}
	return protocol.NewError(protocol.CodeNotFound, "the project has no stream %s", slug)
}

// writeStreamWith answers {"stream": ...}, read again, with the extra fields given.
func (m *Module) writeStreamWith(w http.ResponseWriter, r *http.Request, p store.Project, id string, extra map[string]any) error {
	s, err := m.st.FindStream(r.Context(), p.ID, id)
	if err != nil {
		return err
	}
	live, err := m.st.ListSessions(r.Context(), store.SessionFilter{Live: true, ProjectID: p.ID, Limit: 1000})
	if err != nil {
		return err
	}
	out := map[string]any{"stream": streamView(p, s, live)}
	for k, v := range extra {
		out[k] = v
	}
	protocol.WriteJSON(w, http.StatusOK, out)
	return nil
}

// endStreamCoordinators lets the coordinators of a removed project's streams go, as the project's: an adopted one is
// released, and one the console launched is stopped.
func (m *Module) endStreamCoordinators(ctx context.Context, p store.Project, by store.Actor) error {
	streams, err := m.st.ListStreams(ctx, p.ID)
	if err != nil {
		return err
	}
	for _, s := range streams {
		if s.CoordinatorLaneID == nil {
			continue
		}
		if s.CoordinatorAdopted {
			if err := m.releaseStreamCoordinator(ctx, p, s, by, fmt.Sprintf(releasedRemovedNotice, p.Slug)); err != nil {
				return err
			}
			continue
		}
		current, err := m.sessionOf(ctx, s.CoordinatorLaneID)
		if err != nil {
			return err
		}
		if current != nil && current.Live() {
			if _, _, err := m.term.Stop(ctx, current.LaneID, terminal.StopRequest{Mode: protocol.StopGraceful}, by); err != nil {
				return err
			}
		}
	}
	return nil
}
