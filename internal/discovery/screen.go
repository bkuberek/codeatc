package discovery

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/discovery/merge"
	dtmux "github.com/bkuberek/codeatc/internal/discovery/tmux"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// ReasonIdleByScreen is the reason of an idle state that the visible prompt fallback inferred.
const ReasonIdleByScreen = "idle_by_screen"

type screenObservation struct {
	readAt, idleSince time.Time
	// activity is last_activity_at when the idle evidence began; an advance restarts the debounce.
	activity   time.Time
	evidence   screenEvidence
	generation int
	pane       string
	idle       bool
	dialog     bool
	// firstRun says the screen shows a dialog Claude Code shows before its first prompt (terminal.md, "First-run
	// dialogs"), recognized or not (tmux.StartDialog). It counts only while the provider has said nothing: the same
	// menu typed with /login in a running session, or quoted in a permission menu, is not one.
	firstRun bool
	// compacting says the screen shows Claude Code compacting its context (tmux.Compacting).
	compacting bool
}

type screenEvidence struct {
	recordAt                        time.Time
	registryUpdated, registryStatus int64
	fileSize                        int64
	fileInode                       uint64
	state, reason                   string
}

// screenEvidence follows provider records of the main conversation. Descendant CPU and subagent
// transcripts reach the fallback through last_activity_at instead (screenState).
func (e *Engine) screenEvidence(r *record, s merge.Session) screenEvidence {
	evidence := screenEvidence{recordAt: s.LastRecordAt, state: s.State.State, reason: s.State.Reason}
	if reg := s.Registry; reg != nil {
		evidence.registryUpdated, evidence.registryStatus = reg.UpdatedAt, reg.StatusUpdatedAt
	}
	if t := e.transcripts[r.psid]; t != nil {
		evidence.fileSize, evidence.fileInode = t.tail.size, t.tail.inode
	}
	if t := e.threads[s.ThreadID]; t != nil {
		evidence.fileSize, evidence.fileInode = t.tail.size, t.tail.inode
	}
	return evidence
}

// backgroundWork says a Claude Code session works only in the background: the registry says busy or
// waiting while the main conversation has finished its turn (Claude Code derivation, rule 2). Its main
// prompt is free and looks idle, but the lane is working, so the screen cannot correct it.
func (e *Engine) backgroundWork(r *record, s merge.Session) bool {
	if s.Provider != protocol.ProviderClaude || s.Registry == nil {
		return false
	}
	if s.Registry.Status != claude.StatusBusy && s.Registry.Status != claude.StatusWaiting {
		return false
	}
	t := e.transcripts[r.psid]
	return t != nil && t.state.State() == claude.StateIdle
}

func (e *Engine) screenState(ctx context.Context, r *record, s merge.Session) merge.Derived {
	reader, ok := e.cfg.Tmux.(dtmux.ScreenSource)
	if !ok || s.Pane == nil || s.Headless || s.Pane.Dead {
		r.screen = screenObservation{}
		return s.State
	}
	o := &r.screen
	evidence := e.screenEvidence(r, s)
	pane := s.Pane.SocketPath + ":" + s.Pane.PaneID
	if o.generation != r.generation || o.pane != pane {
		*o = screenObservation{evidence: evidence, generation: r.generation, pane: pane}
	} else if o.evidence != evidence {
		// Provider activity clears idle conclusions immediately without
		// turning every appended record into another capture-pane subprocess.
		// A dialog remains authoritative until a new capture shows it dismissed.
		*o = screenObservation{evidence: evidence, generation: r.generation, pane: pane, readAt: o.readAt, dialog: o.dialog, firstRun: o.firstRun, compacting: o.compacting}
	}
	if (o.readAt.IsZero() || e.now.Sub(o.readAt) >= e.iv.Panes) && e.screenSkip[s.Pane.SocketPath] != e.stats.Steps {
		view, err := e.captureScreen(ctx, reader, s.Pane.SocketPath, s.Pane.PaneID)
		o.readAt = e.now
		if err != nil {
			o.idle, o.dialog, o.firstRun, o.compacting, o.idleSince = false, false, false, false, time.Time{}
			return s.State
		}
		o.firstRun = tmux.StartDialog(view)
		o.dialog = !o.firstRun && permissionDialog(view)
		o.idle = !o.dialog && !o.firstRun && idleScreen(view)
		o.compacting = s.Provider == protocol.ProviderClaude && !o.dialog && !o.firstRun && tmux.Compacting(view)
		if !o.idle {
			o.idleSince = time.Time{}
		} else if o.idleSince.IsZero() {
			o.idleSince, o.activity = e.now, r.activity
		}
	}
	if o.firstRun && !s.State.Decided() {
		return merge.Derived{State: protocol.StateWaitingForInput, Reason: protocol.StateReasonAwaitingDialog, Source: protocol.SourceProcess, At: o.readAt}
	}
	if o.dialog {
		return merge.Derived{State: protocol.StateWaitingForInput, Reason: protocol.StateReasonAwaitingPermission, Source: protocol.SourceProcess, At: o.readAt}
	}
	if o.compacting && s.State.State == protocol.StateWorking {
		// Compaction is work the provider reports as a turn (the registry says busy): the reason tells it apart.
		return merge.Derived{State: protocol.StateWorking, Reason: protocol.StateReasonCompacting, Source: protocol.SourceProcess, At: o.readAt}
	}
	if !o.idleSince.IsZero() && (r.activity.After(o.activity) || e.backgroundWork(r, s)) {
		// Work the screen does not show (a long command's CPU, a subagent's appends, a background agent)
		// restarts the debounce: a busy lane read as idle could be stopped or handed another task.
		o.idleSince, o.activity = e.now, r.activity
	}
	debounce := ScreenIdleDebounce
	if e.cfg.Scale > 0 {
		debounce = time.Duration(float64(debounce) * e.cfg.Scale)
	}
	if s.State.State == protocol.StateWorking && o.idle && o.readAt.After(o.idleSince) && o.readAt.Sub(o.idleSince) >= debounce {
		return merge.Derived{State: protocol.StateIdle, Reason: ReasonIdleByScreen, Source: protocol.SourceProcess, At: o.readAt}
	}
	return s.State
}

// captureScreen reads one visible pane under ScreenCaptureTimeout. A capture that times out marks its
// socket for the rest of the cycle, so a wedged server costs one timeout per cycle, not one per pane.
func (e *Engine) captureScreen(ctx context.Context, reader dtmux.ScreenSource, socket, pane string) (string, error) {
	capture, cancel := context.WithTimeout(ctx, ScreenCaptureTimeout)
	defer cancel()
	view, err := reader.Screen(capture, socket, pane)
	if err != nil && ctx.Err() == nil && (capture.Err() != nil || errors.Is(err, context.DeadlineExceeded)) {
		if e.screenSkip == nil {
			e.screenSkip = map[string]int{}
		}
		e.screenSkip[socket] = e.stats.Steps
	}
	return view, err
}

var screenANSI = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

func idleScreen(view string) bool {
	// The shared composer parser rejects busy status rows and spinners, queued messages, search
	// overlays, and nonempty drafts. Require the idle footer as additional evidence.
	if !tmux.EmptyCommandPrompt(view) {
		return false
	}
	plain := screenANSI.ReplaceAllString(view, "")
	lines := strings.Split(plain, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "❯") || strings.HasPrefix(strings.TrimSpace(lines[i]), "›") {
			footer := strings.Join(lines[i+1:], "\n")
			return strings.Contains(footer, "? for shortcuts") || strings.Contains(footer, "shift+tab to cycle")
		}
	}
	return false
}

// dialogQuestion is the question of a permission or confirmation menu: Claude Code's "Do you want to
// proceed?", "Do you want to make this edit to main.go?" and "Do you want to create notes.md?", Codex's
// "Would you like to run the following command?" and "Would you like to make the following edits?",
// an "Allow …?" question, and a folder trust question.
var dialogQuestion = regexp.MustCompile(`(?i)^(?:(?:do you want to|would you like to) .*\?|allow .*\?|(?:do you )?trust this (?:folder|directory|workspace)\b.*)$`)

// dialogChoice is a numbered menu choice, with an optional selection marker.
var dialogChoice = regexp.MustCompile(`^(?:([❯›>])\s*)?([1-9][0-9]?)\.\s+\S`)

// dialogHint is a row of key hints below a menu, such as "tab to amend · esc to cancel" or
// "Press enter to confirm or esc to cancel". Each part separated by · is a known hint.
var dialogHint = regexp.MustCompile(`(?i)^(?:esc to (?:cancel|decline|go back|exit)|tab to amend|ctrl\+x ctrl\+k twice to stop background agents|ctrl\+e to explain|(?:press )?enter to (?:confirm|continue|select)(?: or esc to cancel)?|enter continue|esc back|↑/?↓ to (?:navigate|select|move))$`)

// dialogQuestionRows bounds the rows between a question and its first choice: Codex lists the
// environment, reason and command there, and Claude Code a description. dialogWrapRows bounds the
// rows one wrapped choice continues on.
const (
	dialogQuestionRows = 12
	dialogWrapRows     = 4
)

// dialogLine is one screen row without styles or the side borders of a boxed dialog. col is the column
// of its text after the border and spaces, or for a choice the column of its number.
type dialogLine struct {
	text   string
	col    int
	number int
	marked bool
}

func readDialogLine(raw string) dialogLine {
	plain := screenANSI.ReplaceAllString(raw, "")
	plain = strings.TrimRight(strings.TrimRightFunc(plain, unicode.IsSpace), "│┃|")
	body := strings.TrimLeft(plain, " ")
	if b := strings.TrimLeft(body, "│┃|"); b != body {
		body = strings.TrimLeft(b, " ")
	}
	l := dialogLine{text: strings.TrimSpace(body), col: utf8.RuneCountInString(plain) - utf8.RuneCountInString(body)}
	if m := dialogChoice.FindStringSubmatchIndex(l.text); m != nil {
		l.marked = m[2] >= 0
		l.col += utf8.RuneCountInString(l.text[:m[4]])
		l.number, _ = strconv.Atoi(l.text[m[4]:m[5]])
	}
	return l
}

func dialogBorder(line string) bool {
	return line != "" && strings.Trim(line, "─━╌┄╭╮╰╯┌┐└┘═ ") == ""
}

func isDialogHint(line string) bool {
	for _, part := range strings.Split(line, "·") {
		if !dialogHint.MatchString(strings.TrimSpace(part)) {
			return false
		}
	}
	return true
}

func promptRow(line string) bool {
	return strings.HasPrefix(line, "❯") || strings.HasPrefix(line, "›")
}

var labeledDialogRule = regexp.MustCompile(`^─{3,} [^─\r\n]+ ─+$`)

// permissionDialog recognizes an open menu in the active input region. From the bottom of the screen,
// only blank rows, borders and key hints may follow the last choice. The choices above it count down to
// 1 with no gap and at most one selection marker; a wrapped choice continues on rows indented past its
// number. A dialog question stands within a few rows above choice 1, with no prompt row between. A
// dialog quoted in the conversation, a transcript view, or a numbered list followed by the input or
// its footer is not an open menu.
func permissionDialog(view string) bool {
	raw := strings.Split(view, "\n")
	lines := make([]dialogLine, len(raw))
	for i, r := range raw {
		lines[i] = readDialogLine(r)
	}
	i := len(lines) - 1
	// Only the final pane rule may carry a session label.
	for i >= 0 && lines[i].text == "" {
		i--
	}
	if i >= 0 && labeledDialogRule.MatchString(lines[i].text) {
		i--
	}
	for i >= 0 && (lines[i].text == "" || dialogBorder(lines[i].text) || isDialogHint(lines[i].text)) {
		i--
	}
	want, markers, wrapped, wrapCol := 0, 0, 0, -1
	for ; ; i-- {
		if i < 0 {
			return false
		}
		l := lines[i]
		if l.number == 0 {
			// A row continuing the choice above it, read before that choice.
			if l.text == "" || promptRow(l.text) || wrapped == dialogWrapRows {
				return false
			}
			if wrapCol < 0 || l.col < wrapCol {
				wrapCol = l.col
			}
			wrapped++
			continue
		}
		if (want == 0 && l.number < 2) || (want != 0 && l.number != want) || (wrapped > 0 && wrapCol <= l.col) {
			return false
		}
		if l.marked {
			markers++
			// Claude Code's input sits directly under a rule: a numbered draft there is not a choice.
			if markers > 1 || (i > 0 && dialogBorder(lines[i-1].text)) {
				return false
			}
		}
		if l.number == 1 {
			break
		}
		want, wrapped, wrapCol = l.number-1, 0, -1
	}
	for seen := 0; i > 0 && seen < dialogQuestionRows; {
		i--
		line := lines[i].text
		if line == "" || dialogBorder(line) {
			continue
		}
		if promptRow(line) {
			return false
		}
		if dialogQuestion.MatchString(line) {
			return true
		}
		seen++
	}
	return false
}
