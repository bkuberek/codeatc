package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func waitingSample() []localapi.WaitingMessage {
	return []localapi.WaitingMessage{
		{ID: "01JF4AAAA", From: "coordinator:demo (Claude Code on alpha)", Kind: protocol.MessageInstruction, HandedOff: true, Body: "Merge the branch before pushing."},
		{ID: "01JF4BBBB", From: "owner", Kind: protocol.MessageAnswer},
	}
}

func TestInboxListsCountsAndPrintsTheWaitingMessages(t *testing.T) {
	f := startFakeLabd(t)
	f.waiting = waitingSample()
	status, stdout, stderr := labIn("", "inbox")
	if status != exitOK || stderr != "" {
		t.Fatalf("status %d, stderr %q", status, stderr)
	}
	for _, want := range []string{
		"01JF4AAAA from coordinator:demo (Claude Code on alpha) · kind instruction (handed off: it arrives when the current turn ends)",
		"01JF4BBBB from owner · kind answer\n", "Merge the branch before pushing.",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the list lacks %q:\n%s", want, stdout)
		}
	}
	if status, stdout, _ := labIn("", "inbox", "--count"); status != exitOK || stdout != "2\n" {
		t.Errorf("--count: %d %q", status, stdout)
	}
	var got localapi.Waiting
	if status, stdout, _ := labIn("", "inbox", "--json"); status != exitOK || json.Unmarshal([]byte(stdout), &got) != nil || len(got.Messages) != 2 {
		t.Errorf("--json: %d %q", status, stdout)
	}
	if status, _, stderr := labIn("", "inbox", "--count", "--json"); status != exitUsage || !strings.Contains(stderr, "one of") {
		t.Errorf("two modes: %d %q", status, stderr)
	}
	f.waiting = nil
	if _, stdout, _ := labIn("", "inbox"); stdout != "No message waits for this session.\n" {
		t.Errorf("none: %q", stdout)
	}
}

// The hook prints Codex's PostToolUse output with a notice that names each waiting message, once: the next tool
// call prints nothing. It reads and ignores the tool call on its standard input.
func TestInboxCodexHookNoticesEachMessageOnce(t *testing.T) {
	f := startFakeLabd(t)
	f.waiting = waitingSample()
	toolCall := `{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"ls"}}`
	status, stdout, stderr := labIn(toolCall, "inbox", "--codex-hook")
	if status != exitOK || stderr != "" {
		t.Fatalf("status %d, stderr %q", status, stderr)
	}
	var out struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil || out.HookSpecificOutput.HookEventName != "PostToolUse" {
		t.Fatalf("the output is not PostToolUse's: %v\n%s", err, stdout)
	}
	text := out.HookSpecificOutput.AdditionalContext
	for _, want := range []string{"[atc] 2 atc messages wait for this session: 01JF4AAAA from coordinator:demo", "01JF4BBBB from owner",
		"only when the current turn ends", "atc inbox"} {
		if !strings.Contains(text, want) {
			t.Errorf("the notice lacks %q: %s", want, text)
		}
	}
	if status, stdout, stderr := labIn(toolCall, "inbox", "--codex-hook"); status != exitOK || stdout != "" || stderr != "" {
		t.Errorf("a second tool call: %d %q %q", status, stdout, stderr)
	}
}

// With no atcd the hook prints nothing and succeeds: it never fails a tool call.
func TestInboxCodexHookWithNoDaemonIsSilent(t *testing.T) {
	stateDir(t)
	if status, stdout, stderr := labIn("{}", "inbox", "--codex-hook"); status != exitOK || stdout != "" || stderr != "" {
		t.Errorf("no atcd: %d %q %q", status, stdout, stderr)
	}
	if status, _, stderr := labIn("", "inbox"); status != exitFailure || stderr == "" {
		t.Errorf("atc inbox with no atcd: %d %q", status, stderr)
	}
}
