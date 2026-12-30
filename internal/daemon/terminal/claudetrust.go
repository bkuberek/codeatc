package terminal

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// claudeDialogTries bounds the keys atcd presses on a trust dialog: Down to move the selection to "Yes", and Enter to
// confirm it, each at most this many times.
const claudeDialogTries = 3

// claudeDialogSettle is how long a trust dialog must stay after a key before atcd presses one again: the TUI redraws in
// a moment, and a key pressed into the next screen could answer a dialog atcd did not read.
const claudeDialogSettle = 2 * time.Second

// claudePromptShown says the screen shows Claude Code past its first-run dialogs: its prompt's footer, idle or busy.
func claudePromptShown(screen string) bool {
	return strings.Contains(screen, "? for shortcuts") || strings.Contains(screen, "shift+tab to cycle") ||
		strings.Contains(screen, "esc to interrupt") || tmux.EmptyCommandPrompt(screen)
}

// watchClaudeDialogs watches the screen of a Claude Code launch from its start until deadline, or until its prompt has
// shown for quiet with no dialog (terminal.md, "First-run dialogs"). Claude Code stops at "Trust this folder?" or
// "Trust this repository?" in a directory it has not opened, and no one answers it in an unattended worker. When the
// launch carries the project's "Trust the project's own worktrees automatically" and the dialog names exactly the
// launch's own worktree or checkout, atcd answers it: Down, then, once a new capture shows the same dialog with "Yes"
// selected, Enter. Any other first-run dialog, a trust dialog it may not answer, and one that stays after its answer
// are reported once, as session.dialog_waiting, and left to the owner or the coordinator; the watch then ends. A
// launch whose prompt never showed by the deadline, with its pane still there, waits on a dialog atcd does not know
// (added directories, an MCP server of the repository, a later Claude Code's new dialog): it is reported as unknown,
// and no key is pressed.
func (h *Handler) watchClaudeDialogs(ctx context.Context, item protocol.LaunchItem, ws workspace, session string, deadline time.Time) {
	quiet := h.cfg.Timing.ClaudeDialogQuiet
	downs, enters := 0, 0
	var promptSince, keyAt time.Time
	var answered tmux.FirstRun // the dialog as it was when atcd last pressed Enter on it
	lastKey, sawPrompt, atTrust := "", false, false
	for now := h.cfg.Now(); now.Before(deadline); now = h.cfg.Now() {
		screen, err := h.console.Capture(ctx, session)
		if err != nil {
			return // the pane is gone or unreadable: the start watch reports a process that died
		}
		d, ok := tmux.ReadFirstRun(screen)
		atTrust = ok && d.Kind == tmux.DialogTrust
		switch {
		case !ok && claudePromptShown(screen):
			sawPrompt = true
			if promptSince.IsZero() {
				promptSince = now
			}
			if now.Sub(promptSince) >= quiet {
				return
			}
		case !ok:
			promptSince = time.Time{}
		case d.Kind != tmux.DialogTrust:
			h.reportDialog(item, d.Kind, protocol.DialogNotAnswered)
			return
		case !item.TrustOwnDirs:
			h.reportDialog(item, protocol.DialogTrust, protocol.DialogTrustOff)
			return
		case !namesOwnDirectory(item, ws, d):
			h.reportDialog(item, protocol.DialogTrust, protocol.DialogOutsideProject)
			return
		case now.Sub(keyAt) < claudeDialogSettle && (d.Yes == (lastKey == "Enter")):
			// The last key may not show yet: Down that has not moved the selection, or Enter on a dialog still drawn.
		case !d.Yes && downs < claudeDialogTries:
			if err := h.console.Keys(ctx, session, "Down"); err != nil {
				h.cfg.Logger.Warn("the trust dialog of a Claude Code launch could not be answered", "lane", item.LaneID, "error", err)
			}
			downs, keyAt, lastKey = downs+1, now, "Down"
		case d.Yes && enters < claudeDialogTries:
			if enters > 0 && !h.stillShows(ctx, session, answered) {
				break // the screen moved on since this capture: read it again before any key
			}
			if err := h.console.Keys(ctx, session, "Enter"); err != nil {
				h.cfg.Logger.Warn("the trust dialog of a Claude Code launch could not be answered", "lane", item.LaneID, "error", err)
			}
			if enters == 0 {
				h.cfg.Logger.Info("answered Claude Code's trust dialog for the launch's own directory", "lane", item.LaneID, "dir", ws.dir)
			}
			enters, keyAt, lastKey, answered = enters+1, now, "Enter", d
		default:
			h.reportDialog(item, protocol.DialogTrust, protocol.DialogUnanswered)
			return
		}
		if !h.sleep(ctx, hookReviewPoll) {
			return
		}
	}
	switch {
	case sawPrompt:
	case atTrust:
		h.reportDialog(item, protocol.DialogTrust, protocol.DialogUnanswered) // still at the trust dialog atcd answered
	default:
		h.reportDialog(item, protocol.DialogUnknown, protocol.DialogNotRecognized)
	}
}

// stillShows says a fresh capture, taken after the settle since the last Enter, still shows the very dialog that Enter
// was pressed on: the same title, paths and selection. Only then may atcd press Enter again, so a second Enter never
// lands on the screen that follows a slow redraw.
func (h *Handler) stillShows(ctx context.Context, session string, answered tmux.FirstRun) bool {
	screen, err := h.console.Capture(ctx, session)
	if err != nil {
		return false
	}
	d, ok := tmux.ReadFirstRun(screen)
	return ok && d == answered
}

// reportDialog reports a first-run dialog that atcd leaves to the owner or the coordinator.
func (h *Handler) reportDialog(item protocol.LaunchItem, dialog, cause string) {
	h.cfg.Logger.Warn("a Claude Code launch waits on a dialog", "lane", item.LaneID, "dialog", dialog, "cause", cause)
	h.emit(protocol.EventSessionDialogWaiting, item.LaneID, item.Generation, protocol.DialogWaiting{
		LaunchID: item.LaunchID, Generation: item.Generation, Dialog: dialog, Cause: cause,
	})
}

// namesOwnDirectory says a trust dialog names the launch's own directory, as atcd made or registered it: a checkout
// launch's checkout as a folder, or a worktree launch's worktree, as a folder or as opened from the checkout it was
// added to. A directory launch has no directory of the project's own. Each path counts as given and with its
// symbolic links resolved, the form Claude Code shows.
func namesOwnDirectory(item protocol.LaunchItem, ws workspace, d tmux.FirstRun) bool {
	if item.Mode != protocol.ModeCheckout && item.Mode != protocol.ModeWorktree || ws.dir == "" {
		return false
	}
	if item.Mode == protocol.ModeCheckout && ws.dir != ws.checkout {
		return false
	}
	for _, dir := range pathForms(ws.dir) {
		if !d.Repository && d.Names("", dir) {
			return true
		}
		if d.Repository && item.Mode == protocol.ModeWorktree {
			for _, checkout := range pathForms(ws.checkout) {
				if d.Names(checkout, dir) {
					return true
				}
			}
		}
	}
	return false
}

// pathForms is a path as given and with its symbolic links resolved, when that differs.
func pathForms(path string) []string {
	if path == "" {
		return nil
	}
	forms := []string{filepath.Clean(path)}
	if resolved, err := filepath.EvalSymlinks(path); err == nil && resolved != forms[0] {
		forms = append(forms, resolved)
	}
	return forms
}
