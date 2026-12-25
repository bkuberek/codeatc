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

var commandANSI = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

// EmptyCommandPrompt recognizes the providers' input markers, searching from the bottom so a
// previous prompt in the conversation cannot hide the current input. Unknown layouts fail closed.
func EmptyCommandPrompt(screen string) bool {
	input, ok := commandInput(screen)
	return ok && input == ""
}

var commandNormalMode = regexp.MustCompile(`(?m)(?:^|[[:space:]])(?:-- NORMAL --|\[NORMAL\]|NORMAL)(?:$|[[:space:]])`)

func commandRule(line string) bool {
	line = strings.TrimSpace(commandANSI.ReplaceAllString(line, ""))
	return strings.HasPrefix(line, "─") || strings.HasPrefix(line, "━") || strings.HasPrefix(line, "╰") || strings.HasPrefix(line, "└")
}

// commandInput retains spaces in drafts, but removes the one separator after the
// prompt and terminal padding. Wrapped rows are joined; truncated input fails closed.
func commandInput(screen string) (string, bool) {
	if commandRunning(screen) || commandHistorySearch(screen) {
		return "", false
	}
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(commandANSI.ReplaceAllString(lines[i], ""))
		for _, marker := range []string{"❯", "›"} {
			if !strings.HasPrefix(line, marker) {
				continue
			}
			end := commandInputEnd(lines, i, marker)
			if marker == "❯" {
				if commandNormalMode.MatchString(commandANSI.ReplaceAllString(strings.Join(lines[i:], "\n"), "")) {
					return "", false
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
			var input strings.Builder
			input.WriteString(first)
			for _, following := range lines[i+1 : end] {
				if commandRule(following) {
					break
				}
				input.WriteString(commandPromptText(following))
			}
			return input.String(), true
		}
	}
	return "", false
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
	if footer == "← for agents · ? for shortcuts" && strings.Count(metadata, " · ") >= 2 && separator == "" {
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
	view, err := screen(ctx)
	if err != nil {
		return err
	}
	if !EmptyCommandPrompt(view) {
		return ErrCommandInput
	}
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
	view, err = screen(ctx)
	if err != nil {
		return errors.Join(ErrCommandInput, err)
	}
	if input, ok := commandInput(view); !ok || input != expected {
		return errors.Join(ErrCommandInput, clearCommandInput(ctx, screen, keys, view))
	}
	return keys(ctx, "Enter")
}

// A working turn must never receive Escape: it would cancel the agent's work.
func commandRunning(screen string) bool {
	return strings.Contains(strings.ToLower(commandFooter(screen)), "esc to interrupt")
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

func clearCommandInput(ctx context.Context, screen func(context.Context) (string, error), keys func(context.Context, ...string) error, view string) error {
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
	input, ok := commandInput(view)
	if commandRunning(view) || (!ok && !commandHistorySearch(view)) {
		return "", ErrCommandInput
	}
	if err := clearCommandInput(ctx, screen, keys, view); err != nil {
		return "", errors.Join(ErrCommandInput, err)
	}
	preview := []rune(input)
	if len(preview) > 200 {
		return string(preview[:200]) + "…", nil
	}
	return input, nil
}
