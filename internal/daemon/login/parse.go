package login

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Reading a provider CLI's sign-in output (terminal.md, "Provider sign-in"). The raw output never leaves this
// package: only the link, the device code and one sanitized status line do.

var (
	// osc8 is an OSC 8 hyperlink's opening, whose target is kept: ESC ] 8 ; params ; URI then BEL or ST.
	osc8 = regexp.MustCompile("\x1b\\]8;[^;\x07\x1b]*;([^\x07\x1b]*)(?:\x07|\x1b\\\\)")
	// oscOther is any other OSC sequence, dropped.
	oscOther = regexp.MustCompile("\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)")
	// csi is a control sequence (colours, cursor moves), dropped.
	csi = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]")
	// escOther is any other two-byte escape, dropped.
	escOther = regexp.MustCompile("\x1b[@-Z\\\\-_]")

	urlPattern    = regexp.MustCompile(`https://[^\s<>"'\x00-\x1f]+`)
	devicePattern = regexp.MustCompile(`\b[A-Z0-9]{4}-[A-Z0-9]{4,6}\b`)

	emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	anyURL       = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.\-]*://\S+`)
	longToken    = regexp.MustCompile(`[A-Za-z0-9_\-+/=.#]{24,}`)

	// versionPattern is the first version number of `<cli> --version`.
	versionPattern = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?`)

	// codePrompt is Claude Code's prompt for the code.
	codePrompt = regexp.MustCompile(`(?i)paste code here`)
	// refusal is a line in which the CLI says something went wrong with the code: the evidence a new, empty code
	// prompt needs before it counts as asking for the code again.
	refusal = regexp.MustCompile(`(?i)wasn'?t accepted|not accepted|doesn'?t look like|invalid|incorrect|expired|couldn'?t log in|try again|failed|error`)
	// refused says the CLI did not accept a code.
	refused = regexp.MustCompile(`(?i)wasn'?t accepted|not accepted|doesn'?t look like|invalid (authorization )?code|incorrect code`)
)

// clean turns raw terminal output into plain text: OSC 8 hyperlinks keep their target on a line of its own, every
// other escape sequence is dropped, carriage returns end lines, and other control characters are dropped.
func clean(raw string) string {
	s := osc8.ReplaceAllStringFunc(raw, func(m string) string {
		target := osc8.FindStringSubmatch(m)[1]
		if target == "" {
			return ""
		}
		return "\n" + target + "\n"
	})
	s = oscOther.ReplaceAllString(s, "")
	s = csi.ReplaceAllString(s, "")
	s = escOther.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r == utf8.RuneError || unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// findURL returns the first https link of text whose host belongs to the provider's sign-in pages, and the
// offset just past it; "" when there is none.
func findURL(provider, text string) (string, int) {
	for _, loc := range urlPattern.FindAllStringIndex(text, -1) {
		u := strings.TrimRight(text[loc[0]:loc[1]], ".,;:!?)]}")
		if protocol.ValidLoginURL(provider, u) {
			return u, loc[0] + len(u)
		}
	}
	return "", 0
}

// findDeviceCode returns the first device code of text, "" when there is none.
func findDeviceCode(text string) string {
	for _, m := range devicePattern.FindAllString(text, -1) {
		if protocol.ValidDeviceCode(m) {
			return m
		}
	}
	return ""
}

// statusLine returns the last line of text that is not the code prompt and is not empty once sanitized.
func statusLine(text, code string) string {
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || codePrompt.MatchString(line) {
			continue
		}
		if line = sanitize(line, code); line != "" {
			return line
		}
	}
	return ""
}

// sanitize keeps a status line safe to show: no code, link, email address or token-looking run, no control
// characters, at most MaxLoginMessageRunes characters.
func sanitize(line, code string) string {
	if code != "" {
		line = strings.ReplaceAll(line, code, "")
	}
	line = anyURL.ReplaceAllString(line, "[link]")
	line = emailPattern.ReplaceAllString(line, "[email]")
	line = longToken.ReplaceAllStringFunc(line, func(m string) string {
		if m == "[link]" || m == "[email]" {
			return m
		}
		return "[redacted]"
	})
	line = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, line)
	line = strings.Join(strings.Fields(line), " ")
	if utf8.RuneCountInString(line) > protocol.MaxLoginMessageRunes {
		runes := []rune(line)
		line = string(runes[:protocol.MaxLoginMessageRunes-1]) + "…"
	}
	return line
}
