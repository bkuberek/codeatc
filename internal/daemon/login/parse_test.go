package login

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// claudeOutput is the shape of Claude Code 2.1.353's `auth login` output, with an invented link and code.
const claudeOutput = "Opening browser to sign in\u2026\r\nIf the browser didn't open, visit:\r\n" +
	"\x1b]8;;https://claude.ai/oauth/authorize?code=true&state=example\x07\x1b[94mhttps://claude.ai/oauth/authorize?code=true&state=example\x1b[39m\x1b]8;;\x07\r\n" +
	"Paste code here if prompted > "

// codexOutput is the shape of Codex 0.172.0's `login --device-auth` output, with an invented code.
const codexOutput = "\r\nWelcome to Codex [v\x1b[90m0.172.0\x1b[0m]\r\n\x1b[90mOpenAI's command-line coding agent\x1b[0m\r\n\r\n" +
	"Follow these steps to sign in with ChatGPT using device code authorization:\r\n\r\n" +
	"1. Open this link in your browser and sign in to your account\r\n   \x1b[94mhttps://auth.openai.com/codex/device\x1b[0m\r\n\r\n" +
	"2. Enter this one-time code \x1b[90m(expires in 15 minutes)\x1b[0m\r\n   \x1b[94mABCD-12345\x1b[0m\r\n"

func TestTheLinkIsReadFromClaudeCodesOutput(t *testing.T) {
	text := clean(claudeOutput)
	link, _ := findURL(protocol.ProviderClaude, text)
	if link != "https://claude.ai/oauth/authorize?code=true&state=example" {
		t.Errorf("link = %q", link)
	}
	if strings.ContainsRune(text, '\x1b') {
		t.Errorf("escape sequences survived: %q", text)
	}
}

func TestTheLinkAndDeviceCodeAreReadFromCodexsOutput(t *testing.T) {
	text := clean(codexOutput)
	link, end := findURL(protocol.ProviderCodex, text)
	if link != "https://auth.openai.com/codex/device" {
		t.Fatalf("link = %q", link)
	}
	if code := findDeviceCode(text[end:]); code != "ABCD-12345" {
		t.Errorf("device code = %q", code)
	}
}

func TestALinkOfAnotherHostIsNotTheSignInLink(t *testing.T) {
	for _, text := range []string{
		"visit https://claude.ai.example.com/oauth",
		"visit http://claude.ai/oauth",
		"visit https://user:pw@claude.ai/oauth",
		"visit https://example.com/?next=https%3A%2F%2Fclaude.ai",
	} {
		if link, _ := findURL(protocol.ProviderClaude, text); link != "" {
			t.Errorf("%q: link %q", text, link)
		}
	}
	if link, _ := findURL(protocol.ProviderCodex, "https://claude.ai/oauth"); link != "" {
		t.Errorf("a Claude link signs Codex in: %q", link)
	}
}

func TestTheStatusLineHoldsNoCodeLinkEmailOrToken(t *testing.T) {
	code := "abcdefghijklmnopqrstuvwxyz0123456789#state0123456789abcdef"
	text := clean("Paste code here if prompted > " + code + "\r\r\nFinishing sign-in\u2026\r\n" +
		"Couldn't log in as owner@example.com: " + code + " see https://claude.ai/x sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123\r\n")
	line := statusLine(text, code)
	for _, banned := range []string{code, "owner@example.com", "https://", "sk-ant", "abcdefghijklmnopqrstuvwxyz"} {
		if strings.Contains(line, banned) {
			t.Errorf("status line %q holds %q", line, banned)
		}
	}
	if !strings.HasPrefix(line, "Couldn't log in as [email]:") {
		t.Errorf("status line = %q", line)
	}
	long := sanitize(strings.Repeat("word ", 100), "")
	if n := len([]rune(long)); n > protocol.MaxLoginMessageRunes {
		t.Errorf("status line of %d characters", n)
	}
}

func TestAPromptWithNothingInItIsARepromptAndOneWithTheCodeIsNot(t *testing.T) {
	code := "short-code"
	if reprompted(clean(code + "\r\r\nPaste code here if prompted > " + code + "\r\n")) {
		t.Error("the echo of the code read as a new prompt")
	}
	if !reprompted(clean(code + "\r\r\nThat doesn't look like the full code.\r\nPaste code here if prompted > ")) {
		t.Error("an empty prompt after the code did not read as a new prompt")
	}
	// The prompt's input is compared, not the whole line: a code that is ">" neither hides a new prompt nor passes
	// for one.
	if !reprompted(clean(">\r\r\nThat doesn't look like the full code.\r\nPaste code here if prompted > ")) {
		t.Error("a new prompt after the code > was missed")
	}
	if reprompted(clean("Paste code here if prompted > >\r\n")) {
		t.Error("the echo of the code > read as a new prompt")
	}
	// A redraw is no new prompt: without a refusal before it, an empty prompt after the code (label and input on lines
	// of their own, or the prompt drawn again after Enter) lets the sign-in go on.
	if reprompted(clean("\x1b[2J\x1b[HPaste code here if prompted >\r\n\r\nFinishing sign-in\u2026\r\n")) {
		t.Error("a redrawn empty prompt read as a new prompt")
	}
	if reprompted(clean("Paste code here if prompted >\r\n" + code + "\r\n")) {
		t.Error("a label on its own line read as a new prompt")
	}
	// The refusal must come before the prompt: a prompt then an error is not asking again.
	if reprompted(clean("Paste code here if prompted >\r\nCouldn't log in: That code wasn't accepted.\r\n")) {
		t.Error("a refusal after an empty prompt read as a new prompt")
	}
	if !reprompted(clean("Paste code here if prompted >\r\nThat code wasn't accepted. Try again.\r\nPaste code here if prompted >\r\n")) {
		t.Error("a refusal then a new prompt was missed")
	}
	if !hasPrompt(clean(claudeOutput)) || hasPrompt(clean(codexOutput)) {
		t.Error("the first prompt is not recognized")
	}
}
