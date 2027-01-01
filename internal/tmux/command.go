package tmux

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ErrCommandInput refuses to append a command to unsent input, or to guess where a prompt is.
var ErrCommandInput = errors.New("the command input is not empty or its prompt is unrecognized: clear the input and try again")

// ErrCommandSubmit means Enter was sent but submission could not be confirmed.
// Callers must report failure rather than retype a potentially submitted command.
var ErrCommandSubmit = errors.New("the command was typed but not confirmed submitted: check with atc screen and press Enter deliberately with atc answer -key Enter")

var commandANSI = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

// EmptyCommandPrompt recognizes the providers' input markers, searching from the bottom so a
// previous prompt in the conversation cannot hide the current input. Unknown layouts fail closed.
func EmptyCommandPrompt(screen string) bool {
	input, ok := commandInput(screen)
	return ok && input == ""
}

// InputHasText says the screen shows a recognized Claude Code or Codex input holding unsent text: a message typed
// into it would join that text, and Enter would submit both. An unrecognized screen says nothing either way.
func InputHasText(screen string) bool {
	if input, ok := commandInput(screen); ok {
		return input != ""
	}
	// A composer scrolled past its frame cannot be read whole, but it is recognized and holds text.
	return commandScrolledFrame(screen)
}

// commandScrolledFrame recognizes a Claude Code composer taller than its frame, whichever way it scrolled: rows
// between two rules, the first of them possibly the ❯ row and the others indented, with "↑ N more" on the upper
// rule or "↓ N more" on the lower one, which is the last rule, above an idle footer.
func commandScrolledFrame(view string) bool {
	if commandRunning(view) || commandHistorySearch(view) || !commandIdleFooter(view) {
		return false
	}
	lines := strings.Split(view, "\n")
	lower := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if commandRule(lines[i]) {
			lower = i
			break
		}
	}
	upper := lower - 1
	for upper >= 0 && !commandRule(lines[upper]) {
		plain := commandANSI.ReplaceAllString(lines[upper], "")
		marker := strings.HasPrefix(plain, "❯") && (upper == 0 || commandRule(lines[upper-1]))
		if !marker && !strings.HasPrefix(commandPromptText(lines[upper]), commandIndent) && strings.TrimSpace(plain) != "" {
			return false
		}
		upper--
	}
	if upper < 0 || upper == lower-1 {
		return false
	}
	return commandScrollRule(lines[upper]) || commandScrollRule(lines[lower])
}

// commandFinished is Claude Code's line after a finished turn: a glyph, a past-tense verb chosen at random, and the
// turn's duration ("✻ Baked for 0s"). The verb's letters are any letters, accents and combining marks included:
// 2.1.353 draws "✻ Sautéed for 40s", and an ASCII-only verb read that line as a live spinner (X165).
var commandFinished = regexp.MustCompile(`^[^ ]+ [\p{L}\p{M}]+ed for [0-9]+(?:\.[0-9]+)?(?:[m]s|s|m|h)(?:[[:space:]]|$)`)

var commandNormalMode = regexp.MustCompile(`(?m)(?:^|[[:space:]])(?:-- NORMAL --|\[NORMAL\]|NORMAL)(?:$|[[:space:]])`)

func commandRule(line string) bool {
	line = strings.TrimSpace(commandANSI.ReplaceAllString(line, ""))
	return strings.HasPrefix(line, "─") || strings.HasPrefix(line, "━") || strings.HasPrefix(line, "╰") || strings.HasPrefix(line, "└")
}

// commandInput retains spaces in drafts, but removes the one separator after the
// prompt and terminal padding. Wrapped rows are joined; truncated input fails closed.
// lines holds the input rows as captured: the first after the prompt's separator,
// the rest with the composer's continuation indent.
type commandDraft struct {
	text   string
	rows   int
	lines  []string
	marker string
}

// commandIndent is the continuation indent of a wrapped Claude Code or Codex input
// row: the composer lines its rows up under the text after the two-column prompt.
const commandIndent = "  "

// commandScrollMark is how Claude Code marks a composer taller than its frame: the
// upper rule reads "↑ N more" while rows are scrolled out above it, and a lower rule
// reads "↓ N more" while rows are below the visible ones.
var commandScrollMark = regexp.MustCompile(`([↑↓]) ([0-9]+) more`)

func commandScrollRule(line string) bool {
	line = commandANSI.ReplaceAllString(line, "")
	return commandRule(line) && commandScrollMark.MatchString(line)
}

func commandInput(screen string) (string, bool) {
	draft, ok := commandReadComposer(screen, false)
	return draft.text, ok
}

func commandComposer(screen string) (commandDraft, bool) {
	return commandReadComposer(screen, true)
}

var commandOption = regexp.MustCompile(`^[0-9]+\. `)

func commandReadComposer(screen string, framed bool) (commandDraft, bool) {
	if commandRunning(screen) || commandHistorySearch(screen) {
		return commandDraft{}, false
	}
	return commandReadRows(screen, framed)
}

// commandReadRows reads the lowest composer of a screen, whatever its footer says: commandReadComposer for a screen
// known to be neither a running turn nor history search, and CommandRunningEmpty for a running turn.
func commandReadRows(screen string, framed bool) (commandDraft, bool) {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		// A scrolled composer hides part of its input, and any prompt above it is
		// conversation: the input cannot be read.
		if commandScrollRule(lines[i]) {
			return commandDraft{}, false
		}
		line := commandANSI.ReplaceAllString(lines[i], "")
		for _, marker := range []string{"❯", "›"} {
			if !strings.HasPrefix(line, marker) {
				continue
			}
			end := commandInputEnd(lines, i, marker)
			if marker == "›" {
				for j := i + 1; j < end; j++ {
					if commandRule(lines[j]) {
						end = j
						break
					}
				}
			}
			if marker == "❯" {
				if commandNormalMode.MatchString(commandANSI.ReplaceAllString(strings.Join(lines[i:], "\n"), "")) {
					return commandDraft{}, false
				}
				for j := i + 1; j < len(lines); j++ {
					if commandRule(lines[j]) {
						end = j
						break
					}
				}
				// A status line beginning with ❯ below a boxed prompt is not input.
				if end == len(lines) {
					border := false
					for _, previous := range lines[:i] {
						border = border || commandRule(previous)
					}
					if border {
						continue
					}
				}
			}
			_, first, _ := strings.Cut(lines[i], marker)
			first = commandPromptText(first)
			if strings.HasPrefix(first, " ") || strings.HasPrefix(first, "\u00a0") {
				_, n := utf8.DecodeRuneInString(first)
				first = first[n:]
			}
			if framed {
				boxed := i > 0 && commandRule(lines[i-1]) && end < len(lines) && commandRule(lines[end])
				codexFooter := marker == "›" && end < len(lines) && commandInputEnd(lines, i, marker) < len(lines)
				idleFooter := commandIdleFooter(screen) || codexFooter
				if (!boxed && !codexFooter) || !idleFooter || commandOption.MatchString(first) {
					return commandDraft{}, false
				}
			}
			var input strings.Builder
			input.WriteString(first)
			rows := []string{first}
			for _, following := range lines[i+1 : end] {
				if commandRule(following) {
					break
				}
				if framed {
					input.WriteByte('\n')
				}
				row := commandPromptText(following)
				input.WriteString(row)
				rows = append(rows, row)
			}
			return commandDraft{text: strings.TrimRight(input.String(), "\n"), rows: end - i, lines: rows, marker: marker}, true
		}
	}
	return commandDraft{}, false
}

// commandInputEnd recognizes the unboxed footer in the captured Codex composer.
// Keep the blank separator inside the checked input, so multiline drafts before
// the metadata/footer pair cannot be mistaken for status text.
func commandInputEnd(lines []string, prompt int, marker string) int {
	if marker != "›" {
		return len(lines)
	}
	end := len(lines)
	for end > prompt+1 && strings.TrimSpace(commandANSI.ReplaceAllString(lines[end-1], "")) == "" {
		end--
	}
	// While a slash command is typed, Codex 0.172.0 lists matching commands above the composer and drops the
	// footer: the metadata line, after its blank separator, ends the input.
	if end >= prompt+3 {
		last := strings.TrimSpace(commandANSI.ReplaceAllString(lines[end-1], ""))
		above := strings.TrimSpace(commandANSI.ReplaceAllString(lines[end-2], ""))
		if _, popup := codexSlashChoice(lines, prompt); popup && strings.Count(last, " · ") >= 1 && above == "" {
			return end - 1
		}
	}
	if end < prompt+4 {
		return len(lines)
	}
	footer := strings.TrimSpace(commandANSI.ReplaceAllString(lines[end-1], ""))
	metadata := strings.TrimSpace(commandANSI.ReplaceAllString(lines[end-2], ""))
	separator := strings.TrimSpace(commandANSI.ReplaceAllString(lines[end-3], ""))
	if codexIdleFooter(footer) && strings.Count(metadata, " · ") >= 1 && separator == "" {
		return end - 2
	}
	return len(lines)
}

// commandPromptRow is the row of the lowest Codex prompt marker, where the composer is, or -1.
func commandPromptRow(screen string) int {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(commandANSI.ReplaceAllString(lines[i], ""), "›") {
			return i
		}
	}
	return -1
}

// codexPopupConfirms says the screen shows Codex's complete slash-command layout: the popup with one highlighted
// row naming the command typed, the composer, and the metadata line that ends the input.
func codexPopupConfirms(screen, name string) bool {
	lines := strings.Split(screen, "\n")
	prompt := commandPromptRow(screen)
	choice, popup := codexSlashChoice(lines, prompt)
	return popup && choice == name && commandInputEnd(lines, prompt, "›") < len(lines)
}

// codexSlashChoice reads the slash-command popup Codex draws above its composer while a slash command is typed:
// rows of `/name  description`, the highlighted one starting with `›` in inverse video, over exactly one blank row
// above the composer. Codex draws the popup's top row right under the conversation's last line, with no blank row
// between, so the popup is read up from that blank row and ends at the first row that is not a popup row.
// Enter runs the highlighted command, not the composer's text, so it returns that command's name.
func codexSlashChoice(lines []string, prompt int) (string, bool) {
	blank := func(line string) bool { return strings.TrimSpace(commandANSI.ReplaceAllString(line, "")) == "" }
	if prompt < 2 || !blank(lines[prompt-1]) {
		return "", false
	}
	choice := ""
	for row := prompt - 2; row >= 0; row-- {
		plain := commandANSI.ReplaceAllString(lines[row], "")
		if strings.HasPrefix(plain, "› /") && commandStartsInverse(lines[row]) {
			if choice != "" {
				return "", false
			}
			choice, _, _ = strings.Cut(strings.TrimPrefix(plain, "› "), " ")
			continue
		}
		if !strings.HasPrefix(plain, "  /") {
			break
		}
	}
	return choice, choice != ""
}

// SendCommand checks the live input and sends literal bounded chunks followed by a separate Enter.
// Keeping every chunk below PasteThreshold also prevents a console adapter from choosing paste-buffer.
func SendCommand(ctx context.Context, screen func(context.Context) (string, error), typing func(context.Context, string) error,
	keys func(context.Context, ...string) error, text string, delay time.Duration) error {
	if !utf8.ValidString(text) || !strings.HasPrefix(text, "/") || strings.ContainsFunc(text, unicode.IsControl) {
		return errors.New("a command must be one slash-command line")
	}
	expected := text
	idleSeen := false
	view, err := screen(ctx)
	if err != nil {
		return err
	}
	if !EmptyCommandPrompt(view) {
		return CommandNotReady{Code: CommandPromptCode(view)}
	}
	idleSeen = commandIdleFooter(view)
	// Give the CLI individual keystrokes for the command name. Some CLIs classify a
	// burst as pasted text even when the terminal did not send bracketed-paste markers.
	name, rest, hasInstructions := strings.Cut(text, " ")
	for _, r := range name {
		if err := typing(ctx, string(r)); err != nil {
			return err
		}
		if err := commandPause(ctx, 20*time.Millisecond); err != nil {
			return err
		}
	}
	text = ""
	if hasInstructions {
		text = " " + rest
	}
	for len(text) > 0 {
		n := min(len(text), 256)
		for n < len(text) && !utf8.RuneStart(text[n]) {
			n--
		}
		if err := typing(ctx, text[:n]); err != nil {
			return err
		}
		text = text[n:]
	}
	if err := commandPause(ctx, delay); err != nil {
		return err
	}
	deadline := time.Now().Add(2 * time.Second)
	matched := false
	for {
		view, err = screen(ctx)
		if err != nil {
			return errors.Join(ErrCommandInput, err)
		}
		typed := commandMismatch
		draft, readable := commandReadComposer(view, false)
		if readable {
			typed = commandCompare(draft.lines, expected)
			// Enter runs what a Codex popup highlights: the typed text counts only in a complete popup layout
			// that highlights the command typed. Anything less is not confirmed, and is looked at again.
			if typed == commandExact && draft.marker == "›" && !codexPopupConfirms(view, name) {
				typed = commandPartial
			}
		} else if !commandRunning(view) && !commandHistorySearch(view) && time.Now().Before(deadline) {
			// The capture may have caught the CLI between the rows of a redraw. Looking
			// again sends nothing, so it waits within the bound; a running turn or a
			// search does not go away by waiting.
			matched = false
			if err := commandPause(ctx, 50*time.Millisecond); err != nil {
				return err
			}
			continue
		}
		if typed == commandMismatch {
			return errors.Join(ErrCommandInput, clearCommandInput(ctx, screen, keys, view, idleSeen))
		}
		if typed == commandExact && matched {
			break
		}
		matched = typed == commandExact
		if !time.Now().Before(deadline) {
			return errors.Join(ErrCommandInput, clearCommandInput(ctx, screen, keys, view, idleSeen))
		}
		if err := commandPause(ctx, 50*time.Millisecond); err != nil {
			return err
		}
	}
	return submitCommand(ctx, screen, keys)
}

// commandTyped is how the captured input compares with the command typed into it.
type commandTyped int

const (
	commandMismatch commandTyped = iota
	commandPartial               // a prefix of the command: typing may still be settling
	commandExact
)

// commandCompare reads the composer's rows against the command typed. Claude Code and Codex word-wrap a long
// command onto rows that start with commandIndent; the wrap drops the space at the break, and the capture trims
// trailing blanks, so a row boundary stands for exactly one typed space. A command whose own text has more than one
// space, or none, at a place the composer broke cannot be told from another one, so it does not compare: it fails
// closed. Blank rows after the text (the cursor's row, or the empty screen below an unframed prompt) are no input;
// a blank row with text after it is a line break, which no command has.
func commandCompare(rows []string, expected string) commandTyped {
	for len(rows) > 1 && strings.TrimSpace(rows[len(rows)-1]) == "" {
		rows = rows[:len(rows)-1]
	}
	rest := expected
	for i, row := range rows {
		if i > 0 {
			var ok bool
			row, ok = strings.CutPrefix(row, commandIndent)
			if !ok || row == "" || strings.HasPrefix(row, " ") || !strings.HasPrefix(rest, " ") || strings.HasPrefix(rest, "  ") {
				return commandMismatch
			}
			rest = rest[1:]
		}
		if !strings.HasPrefix(rest, row) {
			return commandMismatch
		}
		rest = rest[len(row):]
	}
	if rest == "" {
		return commandExact
	}
	return commandPartial
}

// Once Enter is sent, observation must remain read-only: a stale composer is
// compatible with an accepted command whose next screen is a permission dialog.
func submitCommand(ctx context.Context, screen func(context.Context) (string, error), keys func(context.Context, ...string) error) error {
	if err := keys(ctx, "Enter"); err != nil {
		return errors.Join(ErrCommandSubmit, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if err := commandPause(ctx, 50*time.Millisecond); err != nil {
			return errors.Join(ErrCommandSubmit, err)
		}
		view, err := screen(ctx)
		if err != nil {
			return errors.Join(ErrCommandSubmit, err)
		}
		if commandRunning(view) || EmptyCommandPrompt(view) {
			return nil
		}
		if !time.Now().Before(deadline) {
			return ErrCommandSubmit
		}
	}
}

// CommandPromptState says, without the input's text, why a screen is not an empty prompt a command can be typed
// at: a running turn, an open history search, unsent input, or a layout that is not recognized. A refusal carries
// it, so a log says which it was.
func CommandPromptState(screen string) string {
	return commandPromptStates[CommandPromptCode(screen)]
}

// The codes of CommandPromptCode: what a screen shows where a command would be typed. They are the reasons of
// session.command_waiting that come from the screen (protocol.CommandWaiting).
const (
	CommandPromptTurnRunning   = "turn_running"
	CommandPromptHistorySearch = "history_search"
	CommandPromptEmpty         = "prompt_empty"
	CommandPromptInputNotEmpty = "input_not_empty"
	CommandPromptUnrecognized  = "prompt_unrecognized"
)

var commandPromptStates = map[string]string{
	CommandPromptTurnRunning:   "a turn is running",
	CommandPromptHistorySearch: "history search is open",
	CommandPromptEmpty:         "the prompt is empty",
	CommandPromptInputNotEmpty: "the input holds text",
	CommandPromptUnrecognized:  "the prompt is not recognized",
}

// CommandPromptCode is CommandPromptState as a code, for a report rather than a log.
func CommandPromptCode(screen string) string {
	switch {
	case commandRunning(screen):
		return CommandPromptTurnRunning
	case commandHistorySearch(screen):
		return CommandPromptHistorySearch
	case EmptyCommandPrompt(screen):
		return CommandPromptEmpty
	case commandScrolledFrame(screen):
		return CommandPromptInputNotEmpty
	}
	if draft, ok := commandComposer(screen); ok && draft.text != "" {
		return CommandPromptInputNotEmpty
	}
	return CommandPromptUnrecognized
}

// CommandNotReady is SendCommand's refusal before its first key: the screen was not an empty prompt, for the reason
// its Code names (CommandPromptCode). It is an ErrCommandInput, and its text says the reason without quoting the
// input.
type CommandNotReady struct {
	Code string
}

func (e CommandNotReady) Error() string {
	return fmt.Sprintf("%v (%s)", ErrCommandInput, commandPromptStates[e.Code])
}

func (e CommandNotReady) Unwrap() error { return ErrCommandInput }

// CommandScreenSubmitted says a screen shows what follows a submitted command: a running turn (compaction
// included) or an empty recognized prompt. It is the check the daemon makes after its Enter.
func CommandScreenSubmitted(screen string) bool {
	return commandRunning(screen) || EmptyCommandPrompt(screen)
}

// CommandAwaitsEnter says a screen shows exactly the command text, unsent, in a recognized composer above an idle
// footer, where one Enter submits it and nothing else: the same exact match the daemon requires before its own
// Enter, Codex's complete slash-command popup included. Anything less, a cut-short command or other text among
// it, says no.
func CommandAwaitsEnter(screen, text string) bool {
	draft, ok := commandComposer(screen)
	if !ok || commandCompare(draft.lines, text) != commandExact {
		return false
	}
	if draft.marker == "›" {
		name, _, _ := strings.Cut(text, " ")
		return codexPopupConfirms(screen, name)
	}
	return commandIdleFooter(screen)
}

// CommandRunningEmpty says a screen shows a running turn (compaction included) above a composer that reads empty. A
// running turn with anything in its composer, or one whose composer cannot be read, says no: a command still in the
// input while another turn runs was not submitted.
func CommandRunningEmpty(screen string) bool {
	if !commandRunning(screen) || commandHistorySearch(screen) {
		return false
	}
	draft, ok := commandReadRows(screen, false)
	return ok && draft.text == ""
}

// ErrCommandNoEnter refuses a guarded Enter (EnterCommand): the screen did not show exactly the command, unsent,
// above an idle prompt, in two captures in a row, so no key was sent.
var ErrCommandNoEnter = errors.New("the input does not hold exactly the command above an idle prompt: no key was sent")

// EnterCommand presses Enter on a command left unsent in the input, only while the screen still shows it: it
// captures the pane twice, 50 milliseconds apart, and needs both captures to be the same and to hold exactly the
// command in a recognized composer above an idle footer (CommandAwaitsEnter). It then sends one Enter and observes
// the screen read-only, as SendCommand does after its own: nil once a running turn or an empty prompt shows,
// ErrCommandSubmit otherwise. Anything short of that sends no key and answers ErrCommandNoEnter.
func EnterCommand(ctx context.Context, screen func(context.Context) (string, error), keys func(context.Context, ...string) error, text string) error {
	if !utf8.ValidString(text) || !strings.HasPrefix(text, "/") || strings.ContainsFunc(text, unicode.IsControl) {
		return errors.New("a command must be one slash-command line")
	}
	first, err := screen(ctx)
	if err != nil {
		return errors.Join(ErrCommandNoEnter, err)
	}
	if !CommandAwaitsEnter(first, text) {
		return ErrCommandNoEnter
	}
	if err := commandPause(ctx, 50*time.Millisecond); err != nil {
		return errors.Join(ErrCommandNoEnter, err)
	}
	second, err := screen(ctx)
	if err != nil {
		return errors.Join(ErrCommandNoEnter, err)
	}
	if second != first || !CommandAwaitsEnter(second, text) {
		return ErrCommandNoEnter
	}
	return submitCommand(ctx, screen, keys)
}

// A working turn must never receive Escape: it would cancel the agent's work.
func commandRunning(screen string) bool {
	plain := commandANSI.ReplaceAllString(screen, "")
	footer := strings.ToLower(commandFooter(plain))
	if strings.Contains(footer, "esc to interrupt") {
		return true
	}
	lines := strings.Split(plain, "\n")
	if commandStatusBusy(lines) {
		return true
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "›") {
			for _, line := range lines[i+1:] {
				if strings.Contains(strings.ToLower(line), "tab to queue message") {
					return true
				}
			}
			break
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if !strings.HasPrefix(strings.TrimSpace(lines[i]), "❯") {
			continue
		}
		top := i - 1
		if top < 0 || !commandRule(lines[top]) {
			continue
		}
		top--
		for top >= 0 && (strings.TrimSpace(lines[top]) == "" || strings.Contains(lines[top], "Update installed · Restart to update")) {
			top--
		}
		if top >= 0 {
			status := strings.TrimSpace(lines[top])
			first, _ := utf8.DecodeRuneInString(status)
			if strings.ContainsRune("✻✽✢✳✶✷✹✺✼✵·", first) && !commandFinished.MatchString(status) {
				return true
			}
		}
	}
	return false
}

// commandStatusRows bounds how far above the input the status rows are read. Claude Code puts a tip or a
// wrapped tip between its spinner and the input's upper rule; Codex puts queued messages under its status.
const commandStatusRows = 8

// commandCodexStatus is Codex's working status row: a bullet, a header, and the elapsed time, as in
// "• Working (6s • esc to interrupt)". A narrow pane truncates the interrupt hint but keeps the timer.
var commandCodexStatus = regexp.MustCompile(`^[•◦]\s+(?:Working\b|.*esc to interrupt|\S.*\(\s*(?:[0-9]+h\s*)?(?:[0-9]+m\s*)?[0-9]+s\b)`)

// commandStatusBusy reads the status rows directly above the lowest input marker, up to the previous
// prompt row: Codex's working status or a Claude Code spinner that has not finished says a turn runs,
// whatever the footer shows. A busy screen read as idle could receive input meant for an idle agent, so
// any one of these rows is enough. Conversation text quoting a hint is not a status row.
func commandStatusBusy(lines []string) bool {
	_, busy := commandStatusRow(lines)
	return busy
}

// commandCompacting is Claude Code's spinner while it compacts the conversation, after its glyph, as in
// "✻ Compacting conversation… (4s · ↓ 641 tokens)" (Claude Code 2.1.353, a /compact typed at the prompt).
var commandCompacting = regexp.MustCompile(`^\S\s+Compacting conversation\b`)

// Compacting says the screen's busy status row, the one directly above the lowest input (commandStatusBusy), is
// Claude Code's compaction spinner: the session works on compacting its context, not on a turn of its own.
// Conversation text that quotes the words is not a status row.
func Compacting(screen string) bool {
	row, busy := commandStatusRow(strings.Split(commandANSI.ReplaceAllString(screen, ""), "\n"))
	return busy && commandCompacting.MatchString(row)
}

// commandStatusRow is the busy status row commandStatusBusy finds, without its styles and spaces.
func commandStatusRow(lines []string) (string, bool) {
	input := -1
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "❯") || strings.HasPrefix(line, "›") {
			input = i
			break
		}
	}
	seen := 0
	for i := input - 1; i >= 0 && seen < commandStatusRows; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || commandRule(line) {
			continue
		}
		if strings.HasPrefix(line, "❯") || strings.HasPrefix(line, "›") {
			return "", false
		}
		seen++
		if commandCodexStatus.MatchString(line) {
			return line, true
		}
		first, _ := utf8.DecodeRuneInString(line)
		spinner := strings.ContainsRune("✻✽✢✳✶✷✹✺✼✵", first) || (strings.ContainsRune("·*", first) && strings.Contains(line, "…"))
		if spinner && !commandFinished.MatchString(line) {
			return line, true
		}
	}
	return "", false
}

func commandIdleFooter(view string) bool {
	if commandRunning(view) {
		return false
	}
	footer := commandFooter(view)
	return strings.Contains(footer, "shift+tab to cycle") || strings.Contains(footer, "? for shortcuts")
}

// commandFooter excludes conversation and input text above the lower rule.
func commandFooter(screen string) string {
	lines := strings.Split(commandANSI.ReplaceAllString(screen, ""), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if commandRule(lines[i]) {
			return strings.Join(lines[i+1:], "\n")
		}
	}
	return ""
}

func commandHistorySearch(screen string) bool {
	for _, line := range strings.Split(commandFooter(screen), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "search prompts:") || strings.HasPrefix(line, "no matching prompt:") {
			return true
		}
	}
	plain := commandANSI.ReplaceAllString(screen, "")
	lines := strings.Split(strings.TrimSpace(plain), "\n")
	if len(lines) == 0 || !strings.Contains(lines[len(lines)-1], "esc to cancel") {
		return false
	}
	heading, search := false, false
	for _, line := range lines {
		line = strings.TrimSpace(line)
		heading = heading || strings.HasPrefix(line, "Search prompts")
		search = search || strings.HasPrefix(line, "⌕ ")
	}
	return heading && search
}

func clearCommandInput(ctx context.Context, screen func(context.Context) (string, error), keys func(context.Context, ...string) error, view string, idleSeen bool) error {
	if commandRunning(view) {
		return errors.New("the agent started working; input was not cleared")
	}
	if commandHistorySearch(view) {
		if !idleSeen && !commandIdleFooter(view) {
			return errors.New("search hides the idle footer; input was not cleared")
		}
		return dismissCommandSearch(ctx, screen, keys)
	}
	size, ok := commandTypedSize(view, idleSeen)
	if !ok {
		return errors.New("the input cannot safely be cleared; clear it manually")
	}
	// measure captures the input again after a pause, refusing a running turn or an
	// unrecognized screen. The pause after a key also keeps separate terminal reads,
	// so Claude never takes ESC + Ctrl-U as Meta-Ctrl-U.
	measure := func() (commandSize, error) {
		if err := commandPause(ctx, 50*time.Millisecond); err != nil {
			return commandSize{}, err
		}
		var err error
		if view, err = screen(ctx); err != nil {
			return commandSize{}, err
		}
		if commandRunning(view) {
			return commandSize{}, errors.New("the agent started working; input was not cleared")
		}
		next, ok := commandTypedSize(view, idleSeen)
		if !ok {
			return commandSize{}, errors.New("the command input became unrecognized; clear it manually")
		}
		return next, nil
	}
	// A mismatch can show while the CLI still draws the rest of the command: wait
	// for the input to measure the same twice, so each Ctrl-U is judged against
	// an input that no longer grows.
	for settle := time.Now().Add(time.Second); ; {
		next, err := measure()
		if err != nil {
			return err
		}
		if next == size {
			break
		}
		size = next
		if !time.Now().Before(settle) {
			return errors.New("the command input did not settle; clear it manually")
		}
	}
	// Claude Code's Ctrl-U removes about one wrapped row of a long input at a time,
	// at times leaving the emptied row for the next key, so a single key would leave
	// the command's first rows in the input. Each Ctrl-U is sent alone and must make
	// the input smaller within half a second.
	for range min(commandClearLimit, 2*size.rows+2) {
		if size.empty() {
			return nil
		}
		if err := keys(ctx, "C-u"); err != nil {
			return err
		}
		for wait := time.Now().Add(500 * time.Millisecond); ; {
			next, err := measure()
			if err != nil {
				return err
			}
			if next.empty() || next.smaller(size) {
				size = next
				break
			}
			if !time.Now().Before(wait) {
				return errors.New("the command input remains nonempty; clearing made no progress; clear it manually")
			}
		}
	}
	if size.empty() {
		return nil
	}
	return errors.New("the input exceeded the cleanup limit; clear it manually")
}

// commandClearLimit bounds the Ctrl-U keys that remove a command that was typed but
// not confirmed: two per wrapped row of the longest command.
const commandClearLimit = 256

// commandSize is how much input a command left: its rows, those scrolled out of
// view included, and the runes of the rows in view.
type commandSize struct{ rows, runes int }

func (c commandSize) empty() bool { return c.rows == 0 }

// smaller says a cleanup key made progress: fewer rows, or as many with less text.
func (c commandSize) smaller(than commandSize) bool {
	return c.rows < than.rows || (c.rows == than.rows && c.runes < than.runes)
}

// commandTypedSize measures the input a command was typed into, zero rows when it
// is empty. A composer taller than its frame counts the rows scrolled above it too.
func commandTypedSize(view string, idleSeen bool) (commandSize, bool) {
	if draft, ok := commandReadComposer(view, false); ok {
		if draft.text == "" {
			return commandSize{}, true
		}
		return commandSize{rows: draft.rows, runes: utf8.RuneCountInString(draft.text)}, true
	}
	return commandScrolledSize(view, idleSeen)
}

// commandScrolledSize reads a Claude Code composer whose first rows scrolled out
// above its frame: the upper rule reads "↑ N more", the visible rows carry the
// continuation indent, and its lower rule, which marks nothing hidden below, is the
// last rule above an idle footer. Its rows are the visible ones plus N.
func commandScrolledSize(view string, idleSeen bool) (commandSize, bool) {
	if commandRunning(view) || commandHistorySearch(view) || (!idleSeen && !commandIdleFooter(view)) {
		return commandSize{}, false
	}
	lines := strings.Split(view, "\n")
	lower := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if commandRule(lines[i]) {
			lower = i
			break
		}
	}
	if lower < 1 || commandScrollRule(lines[lower]) {
		return commandSize{}, false
	}
	runes := 0
	upper := lower - 1
	for upper >= 0 && !commandRule(lines[upper]) {
		row := commandPromptText(lines[upper])
		if !strings.HasPrefix(row, commandIndent) && row != "" {
			return commandSize{}, false
		}
		runes += utf8.RuneCountInString(strings.TrimPrefix(row, commandIndent))
		upper--
	}
	if upper < 0 || upper == lower-1 {
		return commandSize{}, false
	}
	mark := commandScrollMark.FindStringSubmatch(commandANSI.ReplaceAllString(lines[upper], ""))
	if mark == nil || mark[1] != "↑" {
		return commandSize{}, false
	}
	hidden, err := strconv.Atoi(mark[2])
	if err != nil {
		return commandSize{}, false
	}
	return commandSize{rows: hidden + lower - upper - 1, runes: runes}, true
}

// Search cancellation may redraw asynchronously. Never clear a search query with
// Ctrl-U: it can leave search active with an apparently empty prompt.
func dismissCommandSearch(ctx context.Context, screen func(context.Context) (string, error), keys func(context.Context, ...string) error) error {
	if err := keys(ctx, "Escape"); err != nil {
		return err
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		if err := commandPause(ctx, min(50*time.Millisecond, time.Until(deadline))); err != nil {
			return err
		}
		view, err := screen(ctx)
		if err != nil {
			return err
		}
		if commandRunning(view) {
			return errors.New("the agent started working; input was not cleared")
		}
		if input, ok := commandInput(view); ok {
			if input != "" {
				return errors.New("the command input remains nonempty after search; clear it manually")
			}
			return nil
		}
		if !time.Now().Before(deadline) {
			return errors.New("the input cannot safely be cleared; clear it manually")
		}
	}
}

func commandPause(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// commandSGR applies one escape sequence to the dim and inverse attributes; any sequence but SGR changes neither.
func commandSGR(sequence string, dim, inverse *bool) {
	if !strings.HasPrefix(sequence, "\x1b[") || !strings.HasSuffix(sequence, "m") {
		return
	}
	codes := strings.Split(sequence[2:len(sequence)-1], ";")
	for i := 0; i < len(codes); i++ {
		switch codes[i] {
		case "38", "48", "58":
			// Extended colors consume their mode and color values. In
			// particular, 38;2;r;g;b does not enable SGR 2 (dim).
			if i+1 < len(codes) {
				switch codes[i+1] {
				case "2":
					i += 4
				case "5":
					i += 2
				}
			}
		case "", "0", "22":
			*dim = false
			if codes[i] != "22" {
				*inverse = false
			}
		case "7":
			*inverse = true
		case "27":
			*inverse = false
		case "2":
			*dim = true
		}
	}
}

// commandStartsInverse says the first visible character of a line is drawn in inverse video.
func commandStartsInverse(line string) bool {
	dim, inverse := false, false
	for len(line) > 0 {
		loc := commandANSI.FindStringIndex(line)
		if loc == nil || loc[0] != 0 {
			return inverse
		}
		commandSGR(line[:loc[1]], &dim, &inverse)
		line = line[loc[1]:]
	}
	return false
}

// commandPromptText ignores dim ghost text used for provider input placeholders.
func commandPromptText(input string) string {
	var out strings.Builder
	dim, inverse := false, false
	cursorOnly := false
	hintAfterCursor := false
	cursorSpaceIgnored := false
	for len(input) > 0 {
		if loc := commandANSI.FindStringIndex(input); loc != nil && loc[0] == 0 {
			commandSGR(input[:loc[1]], &dim, &inverse)
			input = input[loc[1]:]
			continue
		}
		r, n := utf8.DecodeRuneInString(input)
		if inverse && r == ' ' && !cursorSpaceIgnored {
			cursorSpaceIgnored = true
			input = input[n:]
			continue
		}
		if !dim {
			if !unicode.IsSpace(r) {
				cursorOnly = inverse && strings.TrimSpace(out.String()) == ""
			}
			out.WriteRune(r)
		} else if cursorOnly && !unicode.IsSpace(r) {
			hintAfterCursor = true
		}
		input = input[n:]
	}
	if cursorOnly && hintAfterCursor {
		// Keep whitespace before the hint: it can include a space-only draft.
		visible := out.String()
		_, n := utf8.DecodeLastRuneInString(visible)
		return visible[:len(visible)-n]
	}
	return out.String()
}

// ClearInput clears only a recognized idle composer and returns a bounded preview.
// Each cleanup key is sent alone, and success requires a fresh empty capture.
func ClearInput(ctx context.Context, screen func(context.Context) (string, error), keys func(context.Context, ...string) error) (string, error) {
	view, err := screen(ctx)
	if err != nil {
		return "", err
	}
	if commandRunning(view) {
		return "", ErrCommandInput
	}
	if commandHistorySearch(view) {
		if !commandIdleFooter(view) {
			return "", errors.Join(ErrCommandInput, errors.New("search hides the idle footer; input was not cleared"))
		}
		err := dismissCommandSearch(ctx, screen, keys)
		if err != nil {
			err = errors.Join(ErrCommandInput, err)
		}
		return "", err
	}
	draft, ok := commandComposer(view)
	if !ok {
		return "", ErrCommandInput
	}
	original := draft.text
	result := func(err error) (string, error) {
		removed := commandRemoved(original, draft.text)
		preview := []rune(removed)
		if len(preview) > 200 {
			removed = string(preview[:200]) + "…"
		}
		if err != nil {
			err = errors.Join(ErrCommandInput, err)
		}
		return removed, err
	}
	if original == "" {
		return "", nil
	}
	capture := func(key string) error {
		if err := keys(ctx, key); err != nil {
			return err
		}
		if err := commandPause(ctx, 50*time.Millisecond); err != nil {
			return err
		}
		next, err := screen(ctx)
		if err != nil {
			return err
		}
		value, ok := commandComposer(next)
		if !ok {
			return errors.New("the input became busy or unrecognized; clear it manually")
		}
		if !commandSubsequence(draft.text, value.text) {
			return errors.New("the input changed during clearing; clear it manually")
		}
		draft = value
		return nil
	}
	if err := capture("End"); err != nil {
		return result(err)
	}
	if draft.text != original {
		return result(errors.New("moving the cursor changed the input; clear it manually"))
	}
	limit := min(64, 2*draft.rows+1)
	recovered := false
	for range limit {
		before := draft
		if err := capture("C-u"); err != nil {
			return result(err)
		}
		if draft.text == "" {
			return result(nil)
		}
		if draft.text == before.text && draft.rows >= before.rows {
			if recovered || draft.rows <= 1 {
				return result(errors.New("the command input remains nonempty; clearing made no progress"))
			}
			recovered = true
			for _, key := range []string{"Down", "End"} {
				if err := capture(key); err != nil {
					return result(err)
				}
				if draft.text != before.text {
					return result(errors.New("moving the cursor changed the input; clear it manually"))
				}
			}
		} else {
			recovered = false
		}
	}
	return result(errors.New("the input exceeded the cleanup limit; clear it manually"))
}

func commandSubsequence(before, after string) bool {
	remaining := []rune(after)
	for _, r := range before {
		if len(remaining) > 0 && r == remaining[0] {
			remaining = remaining[1:]
		}
	}
	return len(remaining) == 0
}

func commandRemoved(original, remaining string) string {
	if remaining == "" {
		return original
	}
	before, after := []rune(original), []rune(remaining)
	prefix := 0
	for prefix < len(before) && prefix < len(after) && before[prefix] == after[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(before)-prefix && suffix < len(after)-prefix && before[len(before)-1-suffix] == after[len(after)-1-suffix] {
		suffix++
	}
	return string(before[prefix : len(before)-suffix])
}

// codexIdleFooter is Codex's idle footer, with or without the notices it aligns to the right, such as
// "⚠ 1 warning · f2 to view".
func codexIdleFooter(footer string) bool {
	rest, ok := strings.CutPrefix(footer, "← for agents · ? for shortcuts")
	return ok && (rest == "" || strings.HasPrefix(rest, "  "))
}
