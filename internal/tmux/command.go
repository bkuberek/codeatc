package tmux

import (
	"context"
	"errors"
	"regexp"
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

var commandFinished = regexp.MustCompile(`^[^ ]+ [[:alpha:]]+ed for [0-9]+(?:\.[0-9]+)?(?:[m]s|s|m|h)(?:[[:space:]]|$)`)

var commandNormalMode = regexp.MustCompile(`(?m)(?:^|[[:space:]])(?:-- NORMAL --|\[NORMAL\]|NORMAL)(?:$|[[:space:]])`)

func commandRule(line string) bool {
	line = strings.TrimSpace(commandANSI.ReplaceAllString(line, ""))
	return strings.HasPrefix(line, "─") || strings.HasPrefix(line, "━") || strings.HasPrefix(line, "╰") || strings.HasPrefix(line, "└")
}

// commandInput retains spaces in drafts, but removes the one separator after the
// prompt and terminal padding. Wrapped rows are joined; truncated input fails closed.
type commandDraft struct {
	text string
	rows int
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
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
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
			for _, following := range lines[i+1 : end] {
				if commandRule(following) {
					break
				}
				if framed {
					input.WriteByte('\n')
				}
				input.WriteString(commandPromptText(following))
			}
			return commandDraft{text: strings.TrimRight(input.String(), "\n"), rows: end - i}, true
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
	if end < prompt+4 {
		return len(lines)
	}
	footer := strings.TrimSpace(commandANSI.ReplaceAllString(lines[end-1], ""))
	metadata := strings.TrimSpace(commandANSI.ReplaceAllString(lines[end-2], ""))
	separator := strings.TrimSpace(commandANSI.ReplaceAllString(lines[end-3], ""))
	if footer == "← for agents · ? for shortcuts" && strings.Count(metadata, " · ") >= 1 && separator == "" {
		return end - 2
	}
	return len(lines)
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
		return ErrCommandInput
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
		input, ok := commandInput(view)
		if !ok || !strings.HasPrefix(expected, input) {
			return errors.Join(ErrCommandInput, clearCommandInput(ctx, screen, keys, view, idleSeen))
		}
		if input == expected && matched {
			break
		}
		matched = input == expected
		if !time.Now().Before(deadline) {
			return errors.Join(ErrCommandInput, clearCommandInput(ctx, screen, keys, view, idleSeen))
		}
		if err := commandPause(ctx, 50*time.Millisecond); err != nil {
			return err
		}
	}
	return submitCommand(ctx, screen, keys)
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

// A working turn must never receive Escape: it would cancel the agent's work.
func commandRunning(screen string) bool {
	plain := commandANSI.ReplaceAllString(screen, "")
	footer := strings.ToLower(commandFooter(plain))
	if strings.Contains(footer, "esc to interrupt") {
		return true
	}
	lines := strings.Split(plain, "\n")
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
	captureAfterKey := func(key string) error {
		if err := keys(ctx, key); err != nil {
			return err
		}
		// Separate terminal reads avoid Claude treating ESC + Ctrl-U as Meta-Ctrl-U.
		if err := commandPause(ctx, 50*time.Millisecond); err != nil {
			return err
		}
		var err error
		view, err = screen(ctx)
		return err
	}
	if commandRunning(view) {
		return errors.New("the agent started working; input was not cleared")
	}
	if commandHistorySearch(view) {
		if !idleSeen && !commandIdleFooter(view) {
			return errors.New("search hides the idle footer; input was not cleared")
		}
		return dismissCommandSearch(ctx, screen, keys)
	}
	input, ok := commandInput(view)
	if !ok {
		return errors.New("the input cannot safely be cleared; clear it manually")
	}
	if input == "" {
		return nil
	}
	if err := captureAfterKey("C-u"); err != nil {
		return err
	}
	if !EmptyCommandPrompt(view) {
		return errors.New("the command input remains nonempty or unrecognized; clear it manually")
	}
	return nil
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

// commandPromptText ignores dim ghost text used for provider input placeholders.
func commandPromptText(input string) string {
	var out strings.Builder
	dim, inverse := false, false
	cursorOnly := false
	hintAfterCursor := false
	cursorSpaceIgnored := false
	for len(input) > 0 {
		if loc := commandANSI.FindStringIndex(input); loc != nil && loc[0] == 0 {
			sequence := input[:loc[1]]
			if strings.HasSuffix(sequence, "m") {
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
						dim = false
						if codes[i] != "22" {
							inverse = false
						}
					case "7":
						inverse = true
					case "27":
						inverse = false
					case "2":
						dim = true
					}
				}
			}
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
