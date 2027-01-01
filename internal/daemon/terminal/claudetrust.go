package terminal

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// claudeDialogTries bounds the keys atcd presses on a dialog it answers with the selection (trust, the bypass warning):
// Down to move the selection to its answer, and Enter to confirm it, each at most this many times. The auto mode offer
// gets one Escape and no other key.
const claudeDialogTries = 3

// claudeDialogSettle is how long a dialog atcd answers must stay after a key before atcd presses one again: the TUI
// redraws in a moment, and a key pressed into the next screen could answer a dialog atcd did not read.
const claudeDialogSettle = 2 * time.Second

// claudeAutoModeShown is the footer of a Claude Code 2.1.353 prompt in auto mode (internal/tmux/testdata/command-prompts).
const claudeAutoModeShown = "⏵⏵ auto mode on"

// claudeBypass is the Claude permission mode whose launch atcd accepts the Bypass Permissions warning for.
const claudeBypass = "bypassPermissions"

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
// selected, Enter. A signed-in account that has not seen it yet gets "Make auto mode your default permission mode?",
// with "Yes" selected, and a configuration that has not accepted Bypass Permissions mode its warning. When the launch
// carries the console's "atcd answers Claude's first-run dialogs to match the console's permission mode", atcd answers
// both: the offer with one Escape ("esc to decline"), which keeps the launch's own mode and needs no selection, so no
// queued key can move it onto "Yes"; atcd then watches for the offer to go and, for a launch in a mode of its own,
// for the prompt to show that mode and not auto mode. The warning gets Down, then Enter once the answer is selected:
// "Yes, I accept" for a launch in bypassPermissions, else "No, exit". Any other
// first-run dialog, one it may not answer, and one that stays after its answer are reported once, as
// session.dialog_waiting, and left to the owner or the coordinator; the watch then ends. A launch whose prompt never
// showed by the deadline, with its pane still there, waits on a dialog atcd does not know (added directories, an MCP
// server of the repository, a later Claude Code's new dialog): it is reported as unknown, and no key is pressed.
func (h *Handler) watchClaudeDialogs(ctx context.Context, item protocol.LaunchItem, ws workspace, session string, deadline time.Time) {
	quiet := h.cfg.Timing.ClaudeDialogQuiet
	downs, enters := 0, 0
	var promptSince, keyAt time.Time
	var answered tmux.FirstRun // the dialog as it was when atcd last pressed Enter on it
	lastKey, sawPrompt, answering, at := "", false, "", ""
	declined := false // atcd pressed Escape on the auto mode offer
	for now := h.cfg.Now(); now.Before(deadline); now = h.cfg.Now() {
		screen, err := h.console.Capture(ctx, session)
		if err != nil {
			return // the pane is gone or unreadable: the start watch reports a process that died
		}
		d, ok := tmux.ReadFirstRun(screen)
		at = ""
		if ok {
			at = d.Kind
		}
		if ok && d.Kind != answering && answers(d.Kind) {
			// A dialog atcd answers that follows another (trust, then the auto mode offer) gets its own keys.
			downs, enters, keyAt, lastKey, answering = 0, 0, time.Time{}, "", d.Kind
		}
		selected := onAnswer(item, d)
		switch {
		case !ok && claudePromptShown(screen):
			if declined && autoModeTaken(item, screen) {
				h.reportDialog(item, protocol.DialogAutoMode, protocol.DialogModeChanged)
				return
			}
			sawPrompt = true
			if promptSince.IsZero() {
				promptSince = now
			}
			if now.Sub(promptSince) >= quiet {
				return
			}
		case !ok:
			promptSince = time.Time{}
		case (d.Kind == tmux.DialogAutoMode || d.Kind == tmux.DialogBypass) && !item.AnswerFirstRunDialogs:
			h.reportDialog(item, d.Kind, protocol.DialogAnswersOff)
			return
		case !answers(d.Kind):
			h.reportDialog(item, d.Kind, protocol.DialogNotAnswered)
			return
		case d.Kind == tmux.DialogTrust && !item.TrustOwnDirs:
			h.reportDialog(item, protocol.DialogTrust, protocol.DialogTrustOff)
			return
		case d.Kind == tmux.DialogTrust && !namesOwnDirectory(ctx, item, ws, d):
			h.reportDialog(item, protocol.DialogTrust, protocol.DialogOutsideProject)
			return
		case d.Kind == tmux.DialogAutoMode && declined:
			// Escape was pressed once: the offer may take a moment to go. One still there at the deadline is reported
			// unanswered below; no other key is pressed on it.
		case d.Kind == tmux.DialogAutoMode:
			if err := h.console.Keys(ctx, session, "Escape"); err != nil {
				h.cfg.Logger.Warn("a first-run dialog of a Claude Code launch could not be answered", "lane", item.LaneID, "dialog", d.Kind, "error", err)
			}
			h.logAnswer(item, ws, d)
			declined = true
		case now.Sub(keyAt) < claudeDialogSettle && (selected == (lastKey == "Enter")):
			// The last key may not show yet: Down that has not moved the selection, or Enter on a dialog still drawn.
		case !selected && downs < claudeDialogTries:
			if err := h.console.Keys(ctx, session, "Down"); err != nil {
				h.cfg.Logger.Warn("a first-run dialog of a Claude Code launch could not be answered", "lane", item.LaneID, "dialog", d.Kind, "error", err)
			}
			downs, keyAt, lastKey = downs+1, now, "Down"
		case selected && enters < claudeDialogTries:
			if enters > 0 && !h.stillShows(ctx, session, answered) {
				break // the screen moved on since this capture: read it again before any key
			}
			if err := h.console.Keys(ctx, session, "Enter"); err != nil {
				h.cfg.Logger.Warn("a first-run dialog of a Claude Code launch could not be answered", "lane", item.LaneID, "dialog", d.Kind, "error", err)
			}
			if enters == 0 {
				h.logAnswer(item, ws, d)
			}
			enters, keyAt, lastKey, answered = enters+1, now, "Enter", d
		default:
			h.reportDialog(item, d.Kind, protocol.DialogUnanswered)
			return
		}
		if !h.sleep(ctx, hookReviewPoll) {
			return
		}
	}
	switch {
	case sawPrompt:
	case answers(at):
		h.reportDialog(item, at, protocol.DialogUnanswered) // still at a dialog atcd answered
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
// symbolic links resolved, the form Claude Code shows. The rows must read as that path, blank for blank except where a
// row breaks (tmux.FirstRun.Names), and then, since a break may hide a blank, no other directory on the machine may
// read as those rows too (onlyDirectory): any doubt is no.
func namesOwnDirectory(ctx context.Context, item protocol.LaunchItem, ws workspace, d tmux.FirstRun) bool {
	if item.Mode != protocol.ModeCheckout && item.Mode != protocol.ModeWorktree || ws.dir == "" {
		return false
	}
	if item.Mode == protocol.ModeCheckout && ws.dir != ws.checkout {
		return false
	}
	if d.Repository && item.Mode != protocol.ModeWorktree {
		return false
	}
	named := false
	for _, dir := range pathForms(ws.dir) {
		if !d.Repository && d.Names("", dir) {
			named = true
		}
		if d.Repository {
			for _, checkout := range pathForms(ws.checkout) {
				if d.Names(checkout, dir) {
					named = true
				}
			}
		}
	}
	if !named {
		return false
	}
	repository, folder, ok := d.PathRows()
	if !ok || !onlyDirectory(ctx, folder, ws.dir, defaultEntryLimit) {
		return false
	}
	return !d.Repository || onlyDirectory(ctx, repository, ws.checkout, defaultEntryLimit)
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

// answers says atcd answers a first-run dialog of this kind when the launch allows it: the trust dialog, the auto mode
// offer and the Bypass Permissions warning.
func answers(kind string) bool {
	return kind == tmux.DialogTrust || kind == tmux.DialogAutoMode || kind == tmux.DialogBypass
}

// onAnswer says the dialog's selection is on the choice atcd answers it with: "Yes" of the trust dialog, and of the
// Bypass Permissions warning "Yes, I accept" for a launch the console runs in bypassPermissions and "No, exit" for any
// other. The auto mode offer is answered with Escape, whatever its selection.
func onAnswer(item protocol.LaunchItem, d tmux.FirstRun) bool {
	if d.Kind == tmux.DialogBypass {
		return d.Yes == (item.PermissionMode == claudeBypass)
	}
	return d.Yes
}

// autoModeTaken says the prompt of a launch atcd declined the auto mode offer for shows auto mode, in its footer (the
// last rows with text), though the console gave the launch another mode of its own: the offer's "Yes" was taken
// after all. A launch in "default" or with no mode is not judged, because Claude Code's own default can be auto mode.
func autoModeTaken(item protocol.LaunchItem, screen string) bool {
	switch item.PermissionMode {
	case "acceptEdits", "plan", claudeBypass:
	default:
		return false
	}
	lines := strings.Split(strings.TrimRight(screen, " \n"), "\n")
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-3; i-- {
		if strings.Contains(lines[i], claudeAutoModeShown) {
			return true
		}
	}
	return false
}

// logAnswer logs the first Enter atcd presses on a dialog, and its Escape on the auto mode offer.
func (h *Handler) logAnswer(item protocol.LaunchItem, ws workspace, d tmux.FirstRun) {
	switch {
	case d.Kind == tmux.DialogTrust:
		h.cfg.Logger.Info("answered Claude Code's trust dialog for the launch's own directory", "lane", item.LaneID, "dir", ws.dir)
	case d.Kind == tmux.DialogAutoMode:
		h.cfg.Logger.Info("declined Claude Code's offer to make auto mode the default", "lane", item.LaneID, "key", "Escape", "keeps", d.Keep)
	case d.Yes:
		h.cfg.Logger.Info("accepted Claude Code's Bypass Permissions warning: the console runs the launch in bypassPermissions", "lane", item.LaneID)
	default:
		h.cfg.Logger.Info("declined Claude Code's Bypass Permissions warning: the console does not run the launch in bypassPermissions", "lane", item.LaneID, "mode", item.PermissionMode)
	}
}

// spellingLimit bounds the directories onlyDirectory follows at each element of a path: more is a doubt.
const spellingLimit = 16

// lostBlanks marks where a dialog's rows break, in a spelling pattern: any run of blanks, or none, may stand there.
// NUL is in no path, so no name has it.
const lostBlanks = "\x00"

// onlyDirectory says that dir is the one directory a dialog's path rows can name. A row break, and the end of the last
// row, may hide any run of blanks, and a case-insensitive or normalization-insensitive file system (APFS) takes other
// spellings for one name, so every directory whose path reads as the rows that way could be the one Claude Code shows
// (spellingPattern). Walking from the root, it lists each directory on the way and follows every entry that matches
// the next element. At least one directory must match, and each that does must be dir itself, by identity
// (os.SameFile, which takes a link to dir for dir). A directory it cannot list or that holds more than limit entries
// (read a batch at a time, with ctx checked between batches), a path that is not absolute, more than spellingLimit
// matches at one element, or a cancelled ctx is a doubt, and a doubt is no.
// limit is taken per directory so a test can measure one directory against a small cap; production passes
// defaultEntryLimit, the same cap for every directory.
func onlyDirectory(ctx context.Context, rows []string, dir string, limit func(dir string) int) bool {
	own, err := os.Stat(dir)
	if err != nil || !own.IsDir() || len(rows) == 0 {
		return false
	}
	pattern := spellingPattern(rows)
	if !strings.HasPrefix(pattern, "/") {
		return false
	}
	dirs := []string{"/"}
	for _, element := range strings.Split(pattern[1:], "/") {
		var next []string
		for _, parent := range dirs {
			err := eachName(ctx, parent, limit(parent), func(name string) error {
				if !spelledAs(element, foldSpelling(name)) {
					return nil
				}
				p := filepath.Join(parent, name)
				info, err := os.Stat(p)
				switch {
				case errors.Is(err, fs.ErrNotExist):
					return nil // a link that leads nowhere is no directory
				case err != nil:
					return err
				case !info.IsDir():
					return nil
				}
				if next = append(next, p); len(next) > spellingLimit {
					return errDoubt
				}
				return nil
			})
			if err != nil {
				return false
			}
		}
		dirs = next
	}
	for _, p := range dirs {
		info, err := os.Stat(p)
		if err != nil || !os.SameFile(info, own) {
			return false
		}
	}
	return len(dirs) > 0
}

// spellingPattern is the path a dialog's rows show, folded (foldSpelling), with lostBlanks after each row: between
// two rows, where a narrow pane breaks a path at any character and the blanks at the break are lost, and after the
// last, whose trailing blanks the screen does not keep.
func spellingPattern(rows []string) string {
	var b strings.Builder
	for _, row := range rows {
		b.WriteString(foldSpelling(row))
		b.WriteString(lostBlanks)
	}
	return b.String()
}

// spelledAs says a folded name reads as one element of a spelling pattern: rune for rune, with any run of blanks, or
// none, where the pattern has lostBlanks.
func spelledAs(pattern, name string) bool {
	before, after, broken := strings.Cut(pattern, lostBlanks)
	if !broken {
		return name == pattern
	}
	if !strings.HasPrefix(name, before) {
		return false
	}
	rest := name[len(before):]
	for {
		if spelledAs(after, rest) {
			return true
		}
		if !strings.HasPrefix(rest, " ") {
			return false
		}
		rest = rest[1:]
	}
}

// foldSpelling is a name or a path as every spelling a file system could take for it compares: without invisible
// format characters (a terminal shows no zero-width character), with each blank a space, compatibility decomposed
// (APFS takes composed and decomposed accents for one name), and case folded in full, as APFS folds it ("ß" is "ss",
// U+017F LATIN SMALL LETTER LONG S is "s", U+212A KELVIN SIGN is "k"), each rune then replaced by one member of its
// simple case-folding orbit, the same for every member. It folds more than any one file system does, which can only
// make onlyDirectory refuse more.
func foldSpelling(s string) string {
	if folded, ok := foldASCII(s); ok {
		return folded
	}
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Cf, r):
			return -1
		case unicode.IsSpace(r):
			return ' '
		}
		return r
	}, s)
	s = norm.NFKD.String(cases.Fold().String(norm.NFKD.String(s)))
	return strings.Map(func(r rune) rune {
		lowest := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			lowest = min(lowest, f)
		}
		return unicode.ToLower(lowest)
	}, s)
}

// foldASCII is foldSpelling for a name that is all ASCII, as most are: each blank a space and each letter lower case,
// which is what the full fold makes of ASCII. It saves the guard folding every name of a large directory (/tmp) in
// full on each capture. ok is false for a name with any other rune.
func foldASCII(s string) (string, bool) {
	var b []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= utf8.RuneSelf:
			return "", false
		case c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r':
			c = ' '
		case 'A' <= c && c <= 'Z':
			c += 'a' - 'A'
		default:
			if b != nil {
				b = append(b, c)
			}
			continue
		}
		if b == nil {
			b = append(make([]byte, 0, len(s)), s[:i]...)
		}
		b = append(b, c)
	}
	if b == nil {
		return s, true
	}
	return string(b), true
}

// entryLimit bounds the entries onlyDirectory reads in one directory on its way: a directory with more is a doubt,
// so a launch under a huge directory (a busy shared /tmp) costs at most this many names per capture.
const entryLimit = 100_000

// defaultEntryLimit is the limit onlyDirectory takes in production: entryLimit for every directory on the walk.
func defaultEntryLimit(string) int { return entryLimit }

// nameBatch is how many entries eachName reads at a time, between checks of its context.
const nameBatch = 1024

// errDoubt stops a walk that cannot tell: past entryLimit entries in one directory, or past spellingLimit matches.
var errDoubt = errors.New("trust guard: too many entries to tell")

// eachName calls visit with the name of each entry of dir, in the order the directory gives them (onlyDirectory needs
// no order, and sorting a large directory on each capture is what it would cost). It reads nameBatch entries at a
// time and holds no more than one batch, checks ctx between batches, and stops with errDoubt past limit entries. An
// error from visit stops it and is returned.
func eachName(ctx context.Context, dir string, limit int, visit func(name string) error) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	seen := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		names, err := f.Readdirnames(nameBatch)
		if seen += len(names); seen > limit {
			return errDoubt
		}
		for _, name := range names {
			if err := visit(name); err != nil {
				return err
			}
		}
		switch {
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return err
		}
	}
}
