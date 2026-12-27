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

// selfCommand is a slash command a coordinator asked for itself (coordinators.md, "How the console applies this"):
// it cannot be typed while the coordinator's turn runs, which it does while it calls the tool, so the console types
// it once the coordinator is idle at its prompt.
type selfCommand struct {
	command, text     string
	instructionsBytes int
	generation        int
	at                time.Time
	by                store.Actor
}

// queueSelfCommand accepts atc_command aimed at the coordinator itself: /compact, or /rename on Claude Code. /clear
// and /new are refused, since they would drop the coordinator's brief and its work. A later request replaces an
// earlier one that is still waiting, and the answer names it; a repeat of the same command keeps the time it was
// first asked for, so a coordinator that asks again and again while it never reaches its prompt is still told,
// SelfCommandTTL after the first request, that it was not typed.
func (m *Module) queueSelfCommand(w http.ResponseWriter, c caller, p store.Project, in protocol.LabCommand) error {
	command, text, err := protocol.CommandText(c.session.Provider, in)
	if err != nil {
		return protocol.Invalid("%s", err)
	}
	if command != protocol.CommandCompact && command != protocol.CommandRename {
		return protocol.NewError(protocol.CodeForbidden,
			"a coordinator compacts or renames itself; %s would drop its brief and its work: the owner can type it", command)
	}
	next := selfCommand{
		command: command, text: text, instructionsBytes: len(strings.TrimSpace(in.Instructions)),
		generation: c.session.Generation, at: time.UnixMilli(m.nowMs()), by: c.actor(m.owner),
	}
	m.mu.Lock()
	waiting, replaced := m.selfCommands[c.session.LaneID]
	replaced = replaced && waiting.generation == next.generation
	if replaced && waiting.text == next.text {
		next.at = waiting.at
	}
	m.selfCommands[c.session.LaneID] = next
	m.mu.Unlock()
	reply := protocol.LabCommandReply{
		LaneID: c.session.LaneID, Handle: c.session.Handle, Command: command, Generation: c.session.Generation, Queued: true,
	}
	if replaced {
		reply.ReplacedCommand = waiting.command
	}
	m.log.Info("coordinator queued a command for itself", "project", p.Slug, "lane", c.session.LaneID, "command", command,
		"replaced", reply.ReplacedCommand, "waiting_since", next.at.UTC().Format(time.RFC3339))
	protocol.WriteJSON(w, http.StatusAccepted, reply)
	return nil
}

// typeSelfCommands types each coordinator's command for itself once the coordinator is at its prompt, and drops one
// whose coordinator ended, moved to another generation, or did not become idle within SelfCommandTTL. A coordinator
// whose command was dropped for that last reason is told, with the state it stayed in, so it does not wait for a
// command that will never be typed.
func (m *Module) typeSelfCommands(ctx context.Context) {
	m.mu.Lock()
	pending := make(map[string]selfCommand, len(m.selfCommands))
	for lane, sc := range m.selfCommands {
		pending[lane] = sc
	}
	m.mu.Unlock()
	now := time.UnixMilli(m.nowMs())
	for lane, sc := range pending {
		s, err := m.st.GetSession(ctx, lane)
		switch {
		case err != nil && ctx.Err() != nil:
			return
		case err != nil || !s.Live() || s.Generation != sc.generation:
			m.dropSelfCommand(lane, sc)
			continue
		case atPrompt(s) != nil:
			if now.Sub(sc.at) > SelfCommandTTL && m.dropSelfCommand(lane, sc) {
				m.log.Info("a coordinator's command for itself was not typed in time", "lane", lane, "command", sc.command, "state", s.State)
				m.notifyLane(ctx, s, selfCommandExpired(sc, s))
			}
			continue
		}
		if err := m.term.Type(ctx, lane, protocol.PaneInput{Command: true, Text: sc.text, Enter: true}, false); err != nil {
			if errors.Is(err, terminal.ErrCommandDispatched) && m.dropSelfCommand(lane, sc) {
				toCoordinator, toOwner := console.UnconfirmedCommandNotices(sc.command, "", s, s)
				m.notifyLane(ctx, s, toCoordinator)
				m.notifyOwner(ctx, s.LaneID, toOwner)
			}
			m.log.Warn("a coordinator's command for itself could not be typed yet", "lane", lane, "command", sc.command, "error", err)
			continue
		}
		m.dropSelfCommand(lane, sc)
		if sc.command == protocol.CommandRename {
			name := strings.TrimSpace(strings.TrimPrefix(sc.text, protocol.CommandRename))
			if _, err := m.st.UpdateSession(ctx, lane, store.SessionUpdate{Title: &name, Actor: sc.by}); err != nil {
				m.log.Warn("the coordinator's new name was not stored", "lane", lane, "error", err)
			}
		}
		if err := m.st.RecordCommandSent(ctx, lane, s.Generation, sc.command, sc.instructionsBytes, sc.by); err != nil {
			m.log.Warn("session.command_sent was not written", "lane", lane, "error", err)
		}
		m.hub.Poke()
		m.log.Info("typed a coordinator's command for itself", "lane", lane, "command", sc.command)
	}
}

// dropSelfCommand forgets a command, unless a newer one replaced it meanwhile, and says whether it did.
func (m *Module) dropSelfCommand(lane string, sc selfCommand) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.selfCommands[lane]; ok && cur.at.Equal(sc.at) && cur.text == sc.text {
		delete(m.selfCommands, lane)
		return true
	}
	return false
}

// selfCommandExpired is the notice of a coordinator's command for itself that was never typed.
func selfCommandExpired(sc selfCommand, s store.Session) string {
	state := s.State
	if reason := deref(s.StateReason); reason != "" {
		state += " (" + reason + ")"
	}
	return fmt.Sprintf("Your %s was not typed, and is dropped: the console types it at your prompt once you are idle, "+
		"and in the %d minutes since you first asked for it you never were (your machine reports you %s). Ask again "+
		"once your turn ends; work that goes on after your turn (a background agent or task) can keep you from it.",
		sc.command, int(SelfCommandTTL.Minutes()), state)
}
