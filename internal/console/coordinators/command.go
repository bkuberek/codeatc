package coordinators

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// postLabCommand is the route atcd forwards atc_command to (coordinators.md, "How the console applies this"). A
// coordinator types a slash command of the list (/compact, /clear, /new) at the prompt of a worker of its own
// project, through the owner's pane input: the text, then Enter. Only a worker at its prompt takes one, never one
// that waits on a permission prompt, which typed keys could answer.
func (m *Module) postLabCommand(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	var req protocol.LabCommandRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	if err := req.Validate(); err != nil {
		return protocol.Invalid("%s", err)
	}
	ctx := r.Context()
	laneID, err := console.ResolveLane(ctx, m.st, req.LaneID)
	if err != nil {
		return err
	}
	req.LaneID = laneID
	if c, p, err := m.coordinatorOf(ctx, machine, req.Epoch, req.From, "atc command"); err == nil && req.LaneID == c.session.LaneID && !req.Clear {
		return m.queueSelfCommand(ctx, w, c, p, req.LabCommand)
	}
	c, p, target, err := m.typingTarget(ctx, machine, req.Epoch, req.From, req.LaneID, "atc command", "send no command")
	if err != nil {
		return err
	}
	if req.Clear {
		// commandTarget let the caller clear it: an adopted worker's launch stands for the owner's confirmation.
		cleared, err := m.term.ClearInput(ctx, target.LaneID, target.Kind == store.KindObserved)
		if err != nil {
			return err
		}
		protocol.WriteJSON(w, http.StatusOK, protocol.LabCommandReply{LaneID: target.LaneID, Handle: target.Handle, Generation: target.Generation, Clear: true, Cleared: cleared})
		return nil
	}
	command, text, err := protocol.CommandText(target.Provider, req.LabCommand)
	if err != nil {
		return protocol.Invalid("%s", err)
	}
	if req.WhenIdle {
		return m.queueWorkerCommand(ctx, w, c, p, target, command, text, req.LabCommand)
	}
	ready := atPrompt
	if command == protocol.CommandRename {
		ready = renameReady
	}
	if err := ready(target); err != nil {
		return err
	}
	if err := m.st.InvalidateIdleWorker(ctx, target.LaneID); err != nil {
		return err
	}
	if err := m.term.Type(ctx, target.LaneID, protocol.PaneInput{Command: true, Text: text, Enter: true}, target.Kind == store.KindObserved); err != nil {
		return err
	}
	if command == protocol.CommandRename {
		name := strings.TrimSpace(req.Instructions)
		if _, err := m.st.UpdateSession(ctx, target.LaneID, store.SessionUpdate{Title: &name, Actor: c.actor(m.owner)}); err != nil {
			return err
		}
	}
	instructions := len(strings.TrimSpace(req.Instructions))
	if err := m.st.RecordCommandSent(ctx, target.LaneID, target.Generation, command, instructions, c.actor(m.owner)); err != nil {
		return err
	}
	m.hub.Poke()
	m.log.Info("coordinator sent a command", "project", p.Slug, "coordinator", c.session.LaneID, "lane", target.LaneID, "command", command)
	protocol.WriteJSON(w, http.StatusOK, protocol.LabCommandReply{LaneID: target.LaneID, Handle: target.Handle, Command: command, Generation: target.Generation})
	return nil
}

// queueWorkerCommand accepts atc_command with when_idle (coordinators.md, "Commands when idle"): every check of
// atc_command passed but the worker's being at its prompt, which only ended and paneless workers fail here. The
// command becomes the worker's pending command, in place of the one it had, and the worker's atcd types it the
// moment the worker is at its prompt.
func (m *Module) queueWorkerCommand(ctx context.Context, w http.ResponseWriter, c caller, p store.Project, target store.Session,
	command, text string, in protocol.LabCommand) error {
	switch {
	case target.State == store.StateEnded:
		return protocol.NewError(protocol.CodeLaneEnded, "lane:%s has ended", target.LaneID)
	case deref(target.TmuxTarget) == "" || deref(target.TmuxSocket) == "":
		return protocol.NewError(protocol.CodeNoPane, "lane:%s is in no tmux pane, so nothing can be typed at its prompt", target.LaneID)
	}
	queued, replaced, err := m.st.QueueCommand(ctx, store.NewPendingCommand{
		LaneID: target.LaneID, Generation: target.Generation, Command: command, Text: text,
		InstructionsBytes: len(strings.TrimSpace(in.Instructions)), By: c.session.LaneID, Role: target.Role, Timeout: in.Timeout(),
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			// Adopted into a role since commandTarget read it: no longer a session the coordinator may command (X113).
			return protocol.NewError(protocol.CodeForbidden, "lane:%s changed role while the command was checked; a coordinator commands only its workers", target.LaneID)
		}
		return err
	}
	m.scheduleCommand(queued)
	m.hub.Poke()
	reply := protocol.LabCommandReply{
		LaneID: target.LaneID, Handle: target.Handle, Command: command, Generation: target.Generation, Queued: true,
		CommandID: queued.ID, ExpiresAt: queued.ExpiresAt,
	}
	if replaced != nil {
		reply.ReplacedCommandID, reply.ReplacedCommand = replaced.ID, replaced.Command
	}
	m.log.Info("coordinator queued a command for its worker's prompt", "project", p.Slug, "coordinator", c.session.LaneID,
		"lane", target.LaneID, "command", command, "command_id", queued.ID, "replaced", reply.ReplacedCommandID)
	protocol.WriteJSON(w, http.StatusAccepted, reply)
	return nil
}

// coordinatorOf is the shared prelude of the tools that act on a worker (atc_command, atc_answer, atc_screen): the
// request's epoch is the machine's, the caller is a live session of it, and that session is a project's coordinator
// (the owner is refused: it works from a session's terminal or the pane view). It returns the caller and the project.
func (m *Module) coordinatorOf(ctx context.Context, machine store.Machine, epoch int64, from protocol.SendFrom, tool string) (caller, store.Project, error) {
	if epoch != machine.Epoch {
		return caller{}, store.Project{}, store.ErrStaleEpoch
	}
	c, err := m.callerOf(ctx, machine, from)
	if err != nil {
		return c, store.Project{}, err
	}
	if c.owner {
		return c, store.Project{}, protocol.NewError(protocol.CodeForbidden,
			"%s is a coordinator's: the owner works from a session's terminal or the console's pane view", tool)
	}
	p, err := m.coordinatorProject(ctx, c, "")
	return c, p, err
}

// typingTarget is coordinatorOf for the tools that type into a worker (atc_command, atc_answer): the project must
// not be at the manual level, paused or under hands-off (idle says what the coordinator should not do meanwhile),
// and the worker must be one commandTarget allows.
func (m *Module) typingTarget(ctx context.Context, machine store.Machine, epoch int64, from protocol.SendFrom, laneID, tool, idle string) (caller, store.Project, store.Session, error) {
	c, p, err := m.coordinatorOf(ctx, machine, epoch, from, tool)
	if err != nil {
		return c, p, store.Session{}, err
	}
	if p.Autonomy == store.AutonomyManual {
		return c, p, store.Session{}, protocol.NewError(protocol.CodeForbidden, "%s is at the manual level: only the owner types into its sessions", p.Slug)
	}
	if err := m.switchedOff(ctx, p, idle); err != nil {
		return c, p, store.Session{}, err
	}
	target, err := m.commandTarget(ctx, c.session, p, laneID)
	return c, p, target, err
}

// commandTarget is the session a coordinator's command goes to, when it may: a live worker the console launched for
// a coordinator of the same project, or the observed session its process became when the console ended its lane. The coordinator itself, the owner's sessions (observed ones, and those the
// owner launched) and other projects' sessions are refused.
func (m *Module) commandTarget(ctx context.Context, coordinator store.Session, p store.Project, laneID string) (store.Session, error) {
	target, err := m.st.GetSession(ctx, laneID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return target, protocol.NewError(protocol.CodeNotFound, "no session lane:%s", laneID)
	case err != nil:
		return target, err
	case target.LaneID == coordinator.LaneID:
		return target, protocol.NewError(protocol.CodeForbidden, "a coordinator sends commands to its workers, not to itself")
	}
	// A worker the console adopted after it ended the worker's managed lane while the process ran is still the
	// launch's: the rule reads the launch (launchOf).
	launch, err := m.launchOf(ctx, target)
	if err != nil {
		return target, err
	}
	launchedRole, err := m.launchedRoleSession(ctx, coordinator, p, launch)
	if err != nil {
		return target, err
	}
	if deref(target.ProjectID) != p.ID || deref(launch.ProjectID) != p.ID || launch.Kind != store.KindManaged ||
		launch.CoordinatorLaneID == nil || launch.Role != store.RoleWorker && !launchedRole {
		return target, protocol.NewError(protocol.CodeForbidden,
			"a coordinator sends commands only to the workers coordinators launched for its project, %s, and the on-demand role sessions it launched", p.Slug)
	}
	return target, inReach(coordinator, p, launch, "commands, reads and answers")
}

// renameReady refuses a worker that cannot take /rename now: as atPrompt, except that a worker at work takes it,
// because Claude Code runs /rename at once.
func renameReady(s store.Session) error {
	if err := atPrompt(s); err == nil || s.State == store.StateEnded || deref(s.TmuxTarget) == "" || deref(s.TmuxSocket) == "" {
		return err
	}
	return terminal.RenameReady(s)
}

// atPrompt refuses a worker that cannot take a command now: one that ended, one in no tmux pane, and one that is
// not waiting at its prompt, which works, starts, or waits on a permission prompt that the typed keys could answer.
// The state is the console's reading of discovery's.
func atPrompt(s store.Session) error {
	reason := deref(s.StateReason)
	switch {
	case s.State == store.StateEnded:
		return protocol.NewError(protocol.CodeLaneEnded, "lane:%s has ended", s.LaneID)
	case deref(s.TmuxTarget) == "" || deref(s.TmuxSocket) == "":
		return protocol.NewError(protocol.CodeNoPane, "lane:%s is in no tmux pane, so nothing can be typed at its prompt", s.LaneID)
	case s.State == store.StateIdle:
		return nil
	case s.State == store.StateWaitingForInput && reason == protocol.StateReasonAwaitingInput:
		return nil
	case s.State == store.StateWaitingForInput && reason == protocol.StateReasonAwaitingPermission:
		return protocol.NewError(protocol.CodeBusy,
			"lane:%s waits on a permission prompt, which typed keys could answer: try once the worker is idle", s.LaneID)
	}
	return protocol.NewError(protocol.CodeBusy, "lane:%s is %s, not at its prompt: try once the worker is idle", s.LaneID, s.State)
}
