package coordinators

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// SelfCommandTTL is how long a coordinator's command for itself waits for the coordinator to become idle.
const SelfCommandTTL = time.Hour

// queueSelfCommand accepts atc_command aimed at the coordinator itself: /compact, or /rename on Claude Code. /clear
// and /new are refused, since they would drop the coordinator's brief and its work. A later request replaces an
// earlier one that is still waiting, and the answer names it; a repeat of the same command keeps the time it was
// first asked for, so a coordinator that asks again and again while it never reaches its prompt is still told,
// SelfCommandTTL after the first request, that it was not typed.
func (m *Module) queueSelfCommand(ctx context.Context, w http.ResponseWriter, c caller, p store.Project, in protocol.LabCommand) error {
	command, text, err := protocol.CommandText(c.session.Provider, in)
	if err != nil {
		return protocol.Invalid("%s", err)
	}
	if command != protocol.CommandCompact && command != protocol.CommandRename {
		return protocol.NewError(protocol.CodeForbidden,
			"a coordinator compacts or renames itself; %s would drop its brief and its work: the owner can type it", command)
	}
	by := c.actor(m.owner)
	next, waiting, err := m.st.QueueSelfCommand(ctx, store.SelfCommand{
		LaneID: c.session.LaneID, Command: command, Text: text, InstructionsBytes: len(strings.TrimSpace(in.Instructions)),
		Generation: c.session.Generation, ActorKind: by.Kind, ActorID: by.ID,
	})
	if err != nil {
		return err
	}
	reply := protocol.LabCommandReply{
		LaneID: c.session.LaneID, Handle: c.session.Handle, Command: command, Generation: c.session.Generation, Queued: true,
	}
	if waiting != nil {
		reply.ReplacedCommand = waiting.Command
	}
	m.log.Info("coordinator queued a command for itself", "project", p.Slug, "lane", c.session.LaneID, "command", command,
		"replaced", reply.ReplacedCommand, "waiting_since", time.UnixMilli(next.RequestedAt).UTC().Format(time.RFC3339))
	protocol.WriteJSON(w, http.StatusAccepted, reply)
	return nil
}

// typeSelfCommands types each coordinator's command for itself once the coordinator is at its prompt, and drops one
// whose coordinator ended, moved to another generation, or did not become idle within SelfCommandTTL. A coordinator
// whose command was dropped for that last reason is told, with the state it stayed in, so it does not wait for a
// command that will never be typed.
func (m *Module) typeSelfCommands(ctx context.Context) {
	pending, err := m.st.ListSelfCommands(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("coordinator self commands could not be read", "error", err)
		}
		return
	}
	m.dispatchSelfCommands(ctx, pending, m.term.Type, m.term.CheckCommand)
}

// checkSelfCommand reads a coordinator's screen after a command attempt that was not confirmed: terminal.CheckCommand.
type checkSelfCommand func(ctx context.Context, laneID, text string) (terminal.CommandScreen, error)

func (m *Module) dispatchSelfCommands(ctx context.Context, pending []store.SelfCommand, typeCommand func(context.Context, string, protocol.PaneInput, bool) error, checkCommand checkSelfCommand) {
	now := time.UnixMilli(m.nowMs())
	for _, sc := range pending {
		lane := sc.LaneID
		s, err := m.st.GetSession(ctx, lane)
		switch {
		case err != nil && ctx.Err() != nil:
			return
		case err != nil:
			continue
		case !s.Live() || s.Generation != sc.Generation:
			m.dropSelfCommand(ctx, sc)
			continue
		case atPrompt(s) != nil:
			if now.Sub(time.UnixMilli(sc.RequestedAt)) > SelfCommandTTL && m.dropSelfCommand(ctx, sc) {
				m.log.Info("a coordinator's command for itself was not typed in time", "lane", lane, "command", sc.Command, "state", s.State)
				m.notifyLane(ctx, s, selfCommandExpired(sc, s))
			}
			continue
		}
		if ctx.Err() != nil {
			// Shutting down: leave the row for the next start rather than claim a command that cannot be typed.
			return
		}
		if !m.dropSelfCommand(ctx, sc) {
			continue
		}
		if err := typeCommand(ctx, lane, protocol.PaneInput{Command: true, Text: sc.Text, Enter: true}, false); err != nil {
			if !m.settleSelfCommand(ctx, s, sc, err, checkCommand, now) {
				continue
			}
			m.log.Info("a coordinator's command for itself was confirmed by its screen", "lane", lane, "command", sc.Command, "error", err)
		}
		if sc.Command == protocol.CommandRename {
			name := strings.TrimSpace(strings.TrimPrefix(sc.Text, protocol.CommandRename))
			if _, err := m.st.UpdateSession(ctx, lane, store.SessionUpdate{Title: &name, Actor: store.Actor{Kind: sc.ActorKind, ID: sc.ActorID}}); err != nil {
				m.log.Warn("the coordinator's new name was not stored", "lane", lane, "error", err)
			}
		}
		if err := m.st.RecordCommandSent(ctx, lane, s.Generation, sc.Command, sc.InstructionsBytes, store.Actor{Kind: sc.ActorKind, ID: sc.ActorID}); err != nil {
			m.log.Warn("session.command_sent was not written", "lane", lane, "error", err)
		}
		m.hub.Poke()
		m.log.Info("typed a coordinator's command for itself", "lane", lane, "command", sc.Command)
	}
}

// settleSelfCommand decides what a failed attempt at a coordinator's command for itself leaves, and says whether
// the command was submitted after all. A refusal before anything reached the pane (busy, nothing typed, no pane,
// machine unreachable) waits for the next tick, unless the command is past SelfCommandTTL. Any other failure may
// have left the command typed: the coordinator's screen decides. A running turn or an empty prompt after an Enter
// that may have been sent is a submitted command; the exact command unsent in the input gets one Enter. An empty
// prompt after a refusal that sent no Enter is a command never submitted, tried again. Anything else is unknown,
// and the coordinator and the owner are told.
func (m *Module) settleSelfCommand(ctx context.Context, s store.Session, sc store.SelfCommand, err error, check checkSelfCommand, now time.Time) bool {
	expired := now.Sub(time.UnixMilli(sc.RequestedAt)) > SelfCommandTTL
	if preDispatchFailure(err) {
		if expired {
			m.log.Info("a coordinator's command for itself was not typed in time", "lane", sc.LaneID, "command", sc.Command, "error", err)
			m.notifyLane(context.WithoutCancel(ctx), s, selfCommandRefused(sc))
			return false
		}
		m.log.Info("a coordinator's command for itself was not typed yet; it is tried again", "lane", sc.LaneID, "command", sc.Command, "error", err)
		m.restoreSelfCommand(ctx, s, sc)
		return false
	}
	checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	screen, checkErr := check(checkCtx, sc.LaneID, sc.Text)
	cancel()
	notSubmitted := errors.Is(err, terminal.ErrCommandNotSubmitted)
	switch {
	case screen == terminal.CommandScreenEntered:
		return true
	case !notSubmitted && (screen == terminal.CommandScreenRunning || screen == terminal.CommandScreenEmpty):
		return true
	case notSubmitted && screen == terminal.CommandScreenEmpty && !expired:
		m.log.Info("a coordinator's command for itself was refused before its Enter and its prompt is empty; it is tried again",
			"lane", sc.LaneID, "command", sc.Command, "error", err)
		m.restoreSelfCommand(ctx, s, sc)
		return false
	}
	toCoordinator, toOwner := console.UnconfirmedCommandNotices(sc.Command, "", s, s)
	noticeCtx, cancelNotice := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	m.notifyLane(noticeCtx, s, toCoordinator)
	m.notifyOwner(noticeCtx, s.LaneID, toOwner)
	cancelNotice()
	m.log.Warn("a coordinator's command for itself could not be confirmed", "lane", sc.LaneID, "command", sc.Command,
		"error", err, "screen_check_error", checkErr)
	return false
}

// preDispatchFailure says a failed attempt is known to have left nothing in the pane.
func preDispatchFailure(err error) bool {
	var failure *protocol.Error
	if errors.Is(err, terminal.ErrCommandDispatched) || !errors.As(err, &failure) {
		return false
	}
	switch failure.Code() {
	case protocol.CodeBusy, protocol.CodeNoPane, protocol.CodeMachineUnreachable:
		return true
	}
	return false
}

// restoreSelfCommand puts back a claimed command with its original request time, unless a newer one replaced it.
func (m *Module) restoreSelfCommand(ctx context.Context, s store.Session, sc store.SelfCommand) {
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	restoreErr := m.st.RestoreSelfCommand(restoreCtx, sc)
	cancel()
	if restoreErr != nil {
		m.log.Warn("coordinator self command could not be restored", "error", restoreErr)
		m.notifyLane(context.WithoutCancel(ctx), s, "Your "+sc.Command+" was dropped because its retry could not be stored.")
	}
}

// selfCommandRefused is the notice of a coordinator's command for itself that its machine kept refusing to type,
// before typing anything, until SelfCommandTTL had passed.
func selfCommandRefused(sc store.SelfCommand) string {
	return fmt.Sprintf("Your %s was not typed, and is dropped: in the %d minutes since you first asked for it, your "+
		"machine never found your prompt empty and ready for it, so nothing was typed. Ask again once your turn ends "+
		"and your input is empty.", sc.Command, int(SelfCommandTTL.Minutes()))
}

// dropSelfCommand forgets a command, unless a newer one replaced it meanwhile, and says whether it did.
func (m *Module) dropSelfCommand(ctx context.Context, sc store.SelfCommand) bool {
	claimCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	dropped, err := m.st.DropSelfCommand(claimCtx, sc)
	if err != nil {
		m.log.Warn("coordinator self command could not be dropped", "lane", sc.LaneID, "error", err)
	}
	return dropped
}

// selfCommandExpired is the notice of a coordinator's command for itself that was never typed.
func selfCommandExpired(sc store.SelfCommand, s store.Session) string {
	state := s.State
	if reason := deref(s.StateReason); reason != "" {
		state += " (" + reason + ")"
	}
	return fmt.Sprintf("Your %s was not typed, and is dropped: the console types it at your prompt once you are idle, "+
		"and in the %d minutes since you first asked for it you never were (your machine reports you %s). Ask again "+
		"once your turn ends; work that goes on after your turn (a background agent or task) can keep you from it.",
		sc.Command, int(SelfCommandTTL.Minutes()), state)
}
