package coordinators

import (
	"context"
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
	m.dispatchSelfCommands(ctx, pending, m.term.Type, m.term)
}

func (m *Module) dispatchSelfCommands(ctx context.Context, pending []store.SelfCommand, typeCommand func(context.Context, string, protocol.PaneInput, bool) error, screens selfCommandScreen) {
	now := time.UnixMilli(m.nowMs())
	m.pruneSelfAttempts(pending)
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
				m.notifySelfCommand(ctx, s, sc, selfCommandExpired(sc, s))
			}
			continue
		}
		if !m.selfAttemptDue(sc, now) {
			continue
		}
		if ctx.Err() != nil {
			// Shutting down: leave the row for the next start rather than claim a command that cannot be typed.
			return
		}
		if sc.ActorKind == store.ActorSystem && !m.systemCommandClear(ctx, sc, now) {
			continue
		}
		if !m.dropSelfCommand(ctx, sc) {
			continue
		}
		if err := typeCommand(ctx, lane, protocol.PaneInput{Command: true, Text: sc.Text, Enter: true}, false); err != nil {
			if !m.settleSelfCommand(ctx, s, sc, err, screens, now) {
				continue
			}
			m.log.Info("a coordinator's command for itself was confirmed by its screen", "lane", lane, "command", sc.Command, "error", err)
		}
		m.forgetSelfAttempts(sc)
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

// selfCommandScreen reads a coordinator's screen after an attempt that was not confirmed, and presses the guarded
// Enter: the terminal module's ReadCommandScreen and EnterCommand.
type selfCommandScreen interface {
	ReadCommandScreen(ctx context.Context, laneID string, generation int, text string) (terminal.CommandScreen, error)
	EnterCommand(ctx context.Context, laneID string, generation int, text string) error
}

// selfCommandBackoff is the wait before each attempt at a coordinator's command for itself that typed nothing: the
// first at the next tick the coordinator is idle, the second a minute after the first, the third five minutes after
// the second. A third refusal drops the command with a notice.
var selfCommandBackoff = []time.Duration{0, time.Minute, 5 * time.Minute}

// selfAttempt counts the attempts at a stored command that typed nothing, and says when the next may be made. It
// lives in memory: a console restart starts the count again.
type selfAttempt struct {
	count int
	next  time.Time
}

// selfAttemptKey names a stored command: a newer request for the lane is another command, a repeat of the same one
// keeps its request time and its count.
func selfAttemptKey(sc store.SelfCommand) string {
	return fmt.Sprintf("%s\x00%s\x00%d", sc.LaneID, sc.Text, sc.RequestedAt)
}

// selfAttemptDue says the next attempt at a stored command may be made now.
func (m *Module) selfAttemptDue(sc store.SelfCommand, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.selfAttempts[selfAttemptKey(sc)]
	return !ok || !now.Before(a.next)
}

// pruneSelfAttempts forgets the counts of commands no longer stored.
func (m *Module) pruneSelfAttempts(pending []store.SelfCommand) {
	stored := make(map[string]bool, len(pending))
	for _, sc := range pending {
		stored[selfAttemptKey(sc)] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for key := range m.selfAttempts {
		if !stored[key] {
			delete(m.selfAttempts, key)
		}
	}
}

// forgetSelfAttempts forgets a command's count: it was typed, or it is dropped.
func (m *Module) forgetSelfAttempts(sc store.SelfCommand) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.selfAttempts, selfAttemptKey(sc))
}

// settleSelfCommand decides what a failed attempt at a coordinator's command for itself leaves, from how far the
// attempt is known to have got (terminal.CommandStage), and says whether the command was submitted after all.
//
//   - Nothing typed (a full queue, atcd's refusal before its first keystroke, no pane, a relay that never took the
//     request): tried again, at most three attempts in all (selfCommandBackoff), then dropped with a notice that
//     nothing was typed.
//   - Anything else is never typed again. The coordinator's screen decides, once it settled. After an Enter atcd sent
//     (command_submit), an empty prompt or a running turn above an empty input is a submitted command. Exactly the
//     command, unsent, above an idle prompt gets one guarded Enter (EnterCommand), which atcd presses only if its own
//     fresh read still shows it. A typed command that sent no Enter, with the input empty again, was not submitted:
//     the coordinator is told so. Any other screen, a running turn with the command still in its input included, tells
//     the coordinator and the owner that the command may have been typed.
func (m *Module) settleSelfCommand(ctx context.Context, s store.Session, sc store.SelfCommand, err error, screens selfCommandScreen, now time.Time) bool {
	stage := terminal.CommandStageOf(err)
	if stage == terminal.CommandNotTyped {
		m.retrySelfCommand(ctx, s, sc, err, now)
		return false
	}
	m.forgetSelfAttempts(sc)
	checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	screen, checkErr := screens.ReadCommandScreen(checkCtx, sc.LaneID, sc.Generation, sc.Text)
	inputEmpty := screen == terminal.CommandScreenEmpty || screen == terminal.CommandScreenRunning
	switch {
	case screen == terminal.CommandScreenGone:
		m.log.Info("a coordinator's command for itself is dropped: the coordinator ended or moved to another generation",
			"lane", sc.LaneID, "command", sc.Command, "error", err)
		return false
	case stage == terminal.CommandEntered && inputEmpty:
		return true
	case screen == terminal.CommandScreenAwaits:
		enterErr := screens.EnterCommand(checkCtx, sc.LaneID, sc.Generation, sc.Text)
		if enterErr == nil {
			return true
		}
		checkErr = enterErr
	case stage == terminal.CommandTyped && inputEmpty:
		m.log.Warn("a coordinator's command for itself was typed but not submitted, and its input is empty", "lane", sc.LaneID,
			"command", sc.Command, "error", err)
		m.notifySelfCommand(context.WithoutCancel(ctx), s, sc, selfCommandNotSubmitted(sc))
		return false
	case inputEmpty:
		m.log.Warn("a coordinator's command for itself may or may not have been submitted, and its input is empty", "lane", sc.LaneID,
			"command", sc.Command, "error", err)
		m.notifySelfCommand(context.WithoutCancel(ctx), s, sc, selfCommandUnknown(sc))
		return false
	}
	toCoordinator, toOwner := console.UnconfirmedCommandNotices(sc.Command, "", s, s)
	noticeCtx, cancelNotice := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	m.notifySelfCommand(noticeCtx, s, sc, toCoordinator)
	m.notifyOwner(noticeCtx, s.LaneID, toOwner)
	cancelNotice()
	m.log.Warn("a coordinator's command for itself could not be confirmed", "lane", sc.LaneID, "command", sc.Command,
		"error", err, "screen_check_error", checkErr)
	return false
}

// retrySelfCommand puts back a command that typed nothing for its next attempt, or drops it with a notice after its
// last attempt, or once it is past SelfCommandTTL.
func (m *Module) retrySelfCommand(ctx context.Context, s store.Session, sc store.SelfCommand, err error, now time.Time) {
	key := selfAttemptKey(sc)
	m.mu.Lock()
	a := m.selfAttempts[key]
	a.count++
	last := a.count >= len(selfCommandBackoff)
	if last {
		delete(m.selfAttempts, key)
	} else {
		a.next = now.Add(selfCommandBackoff[a.count])
		m.selfAttempts[key] = a
	}
	m.mu.Unlock()
	if last || now.Sub(time.UnixMilli(sc.RequestedAt)) > SelfCommandTTL {
		m.forgetSelfAttempts(sc)
		m.log.Info("a coordinator's command for itself was not typed, and is dropped", "lane", sc.LaneID, "command", sc.Command,
			"attempts", a.count, "error", err)
		m.notifySelfCommand(context.WithoutCancel(ctx), s, sc, selfCommandRefused(sc, a.count))
		return
	}
	m.log.Info("a coordinator's command for itself was not typed yet; it is tried again", "lane", sc.LaneID, "command", sc.Command,
		"attempts", a.count, "next", a.next.UTC().Format(time.RFC3339), "error", err)
	m.restoreSelfCommand(ctx, s, sc)
}

// restoreSelfCommand puts back a claimed command with its original request time, unless a newer one replaced it.
func (m *Module) restoreSelfCommand(ctx context.Context, s store.Session, sc store.SelfCommand) {
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	restoreErr := m.st.RestoreSelfCommand(restoreCtx, sc)
	cancel()
	if restoreErr != nil {
		m.log.Warn("coordinator self command could not be restored", "error", restoreErr)
		m.notifySelfCommand(context.WithoutCancel(ctx), s, sc, "Your "+sc.Command+" was dropped because its retry could not be stored.")
	}
}

// selfCommandRefused is the notice of a coordinator's command for itself that its machine refused before typing
// anything, attempts times: nothing of it reached the input.
func selfCommandRefused(sc store.SelfCommand, attempts int) string {
	times := "once"
	if attempts > 1 {
		times = fmt.Sprintf("%d times", attempts)
	}
	return fmt.Sprintf("Your %s was not typed, and is dropped: your machine refused it %s because your prompt was not "+
		"empty and ready for it, so nothing was typed and nothing of it is in your input. Ask again once your turn ends "+
		"and your input is empty.", sc.Command, times)
}

// selfCommandNotSubmitted is the notice of a coordinator's command for itself that was typed but not submitted
// (no Enter was sent), and whose input is empty again.
func selfCommandNotSubmitted(sc store.SelfCommand) string {
	return fmt.Sprintf("Your %s was typed at your prompt but not submitted, and is dropped: your machine could not confirm "+
		"its text and sent no Enter. Your input is empty again, so nothing of it waits there. Ask again once your turn "+
		"ends.", sc.Command)
}

// selfCommandUnknown is the notice of a coordinator's command for itself whose machine's answer was lost, with its
// input empty afterwards: it may or may not have been submitted.
func selfCommandUnknown(sc store.SelfCommand) string {
	return fmt.Sprintf("Your %s may or may not have been submitted: the console lost your machine's answer to it. Your "+
		"input is empty, so nothing of it waits there. It is dropped and will not be typed again; if it did not run, ask "+
		"again once your turn ends.", sc.Command)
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

// notifySelfCommand tells a coordinator what became of its command for itself. A command the console queued as the
// system (a compaction between tasks) was never the coordinator's request, so it is told nothing: a notice would wake
// it, and word an ask it never made (coordinators.md, "Compaction"). The log line already says what happened.
func (m *Module) notifySelfCommand(ctx context.Context, s store.Session, sc store.SelfCommand, body string) {
	if sc.ActorKind == store.ActorSystem {
		return
	}
	m.notifyLaneAs(ctx, s, store.ClassWake, body)
}

// systemCommandClear says a command the console queued itself (a compaction) may be typed now: what held a compaction
// back when it was queued (messages in flight, a pending command, hands-off, a paused project) still does not. A
// refused attempt can leave it waiting a minute or more, long enough for the owner to send the coordinator a task or
// turn hands-off on. A command that is held back stays queued, and is dropped silently once past SelfCommandTTL.
func (m *Module) systemCommandClear(ctx context.Context, sc store.SelfCommand, now time.Time) bool {
	free, err := m.st.CompactionGatesClear(ctx, sc.LaneID)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("a coordinator's compaction could not be checked before typing it", "lane", sc.LaneID, "error", err)
		}
		return false
	}
	if free {
		return true
	}
	if now.Sub(time.UnixMilli(sc.RequestedAt)) > SelfCommandTTL && m.dropSelfCommand(ctx, sc) {
		m.log.Info("a compaction was held back and is dropped", "lane", sc.LaneID, "command", sc.Command)
	} else {
		m.log.Debug("a compaction is held back: something is waiting for the coordinator, or the owner paused it", "lane", sc.LaneID)
	}
	return false
}
