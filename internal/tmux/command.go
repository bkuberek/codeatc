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
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(commandANSI.ReplaceAllString(lines[i], ""))
		for _, marker := range []string{"❯", "›"} {
			if strings.HasPrefix(line, marker) {
				_, input, _ := strings.Cut(lines[i], marker)
				if strings.TrimSpace(commandPromptText(input)) != "" {
					return false
				}
				// A multiline draft can start with an empty first line. Check the
				// remaining input region up to its border; dim footer text is harmless.
				for _, following := range lines[i+1 : commandInputEnd(lines, i, marker)] {
					plain := strings.TrimSpace(commandANSI.ReplaceAllString(following, ""))
					if strings.HasPrefix(plain, "─") || strings.HasPrefix(plain, "━") || strings.HasPrefix(plain, "╰") || strings.HasPrefix(plain, "└") {
						break
					}
					if strings.TrimSpace(commandPromptText(following)) != "" {
						return false
					}
				}
				return true
			}
		}
	}
	return false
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
	return keys(ctx, "Enter")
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
	dim := false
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
					case "2":
						dim = true
					}
				}
			}
			input = input[loc[1]:]
			continue
		}
		r, n := utf8.DecodeRuneInString(input)
		if !dim {
			out.WriteRune(r)
		}
		input = input[n:]
	}
	return out.String()
}
