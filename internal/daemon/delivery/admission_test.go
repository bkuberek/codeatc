package delivery_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon/delivery"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// fixtureFile reads a file of a captured case of testdata/fixtures for the system the test runs on, or for any
// system when this one has no such case: the lines are only read for their shape.
func fixtureFile(t *testing.T, provider, name, file string) []byte {
	t.Helper()
	root := filepath.Join("..", "..", "..", "testdata", "fixtures", provider)
	for _, system := range []string{runtime.GOOS, "darwin", "linux"} {
		matches, _ := filepath.Glob(filepath.Join(root, "*", system, name, file))
		if len(matches) > 0 {
			raw, err := os.ReadFile(matches[0])
			if err != nil {
				t.Fatal(err)
			}
			return raw
		}
	}
	t.Skipf("no fixture %s/%s/%s", provider, name, file)
	return nil
}

func lines(raw []byte) [][]byte { return bytes.Split(bytes.TrimRight(raw, "\n"), []byte("\n")) }

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// claudeUser is the record Claude Code writes for a message of the user, with the content as given: the shape of
// the user records of the captured transcripts, which the redaction left the content out of.
func claudeUser(t *testing.T, content any) []byte {
	t.Helper()
	return mustJSON(t, map[string]any{
		"parentUuid": "d85f8a27-d0b1-4382-88f2-8eb7d57c687b", "isSidechain": false, "type": "user",
		"message": map[string]any{"role": "user", "content": content}, "uuid": "d0b9b590-00a1-4ee7-8d56-e15cd232014f",
		"timestamp": "2025-11-08T16:45:34.365Z", "sessionId": "827c4ad6-ce54-4ea7-8d91-7715231a0439", "version": "2.1.332",
	})
}

// codexEvent is an event_msg record of a rollout.
func codexEvent(t *testing.T, payload map[string]any) []byte {
	t.Helper()
	return mustJSON(t, map[string]any{"timestamp": "2025-11-08T16:42:27.677Z", "ordinal": 47, "type": "event_msg", "payload": payload})
}

func codexUserMessage(t *testing.T, text string) []byte {
	return codexEvent(t, map[string]any{
		"type": "item_completed", "thread_id": "a8d7cd14-d0ad-4ed8-8116-0ec3ff612ca0", "turn_id": "b49d00d6-b41d-4cd4-83e4-a8a1314afd0d",
		"item": map[string]any{
			"type": "UserMessage", "id": "1c497d4e-65d3-4114-8642-b6ae17e8c721", "client_id": "205c03dd-9c3e-4fba-8950-71ae93869893",
			"content": []map[string]any{{"type": "text", "text": text}},
		},
		"started_at_ms": 1762620147677, "completed_at_ms": 1762620147677,
	})
}

func wrapped(id string) string {
	return delivery.Wrap(protocol.MessageItem{
		ID: id, Kind: protocol.MessageInstruction, Body: "please review",
		From: protocol.MessageSender{Kind: protocol.FromSession, ID: "lane", Address: "coordinator:ropeshift", Provider: "codex", Machine: "alpha"},
	})
}

// A Claude Code transcript shows the message where it writes the user's record of it.
func TestAdmitsClaudeUserRecords(t *testing.T) {
	id := protocol.NewULID()
	text := wrapped(id)
	for _, tc := range []struct {
		name string
		line []byte
		want bool
	}{
		{"a user record with the wrapped text", claudeUser(t, text), true},
		{"a user record with content blocks", claudeUser(t, []map[string]any{{"type": "text", "text": text}}), true},
		{"a user record of another message", claudeUser(t, wrapped(protocol.NewULID())), false},
		{"a user record with no ID", claudeUser(t, "please review"), false},
		{"an assistant record that quotes the ID", mustJSON(t, map[string]any{
			"type": "assistant", "message": map[string]any{"role": "assistant", "content": []map[string]any{{"type": "text", "text": "I got " + id}}},
		}), false},
		{"an attachment that holds the ID", mustJSON(t, map[string]any{"type": "attachment", "attachment": map[string]any{"content": text}}), false},
		{"a record of the request that holds the ID", mustJSON(t, map[string]any{"type": "api-request", "params": text}), false},
		{"a line that is no JSON", []byte("user " + id), false},
		{"a user record with no message", mustJSON(t, map[string]any{"type": "user", "note": id}), false},
		{"an empty line", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := delivery.Admits(protocol.ProviderClaude, tc.line, id); got != tc.want {
				t.Errorf("Admits = %v, want %v\n%s", got, tc.want, tc.line)
			}
		})
	}
	// Nothing in a captured transcript is the admission of a message that was never sent.
	for _, line := range lines(fixtureFile(t, "claude", "idle", "transcript.jsonl")) {
		if delivery.Admits(protocol.ProviderClaude, line, id) {
			t.Fatalf("a line of a captured transcript admits %s:\n%s", id, line)
		}
	}
}

// A Codex rollout shows the message where it writes the item of the user's turn.
func TestAdmitsCodexUserMessageItems(t *testing.T) {
	id := protocol.NewULID()
	text := wrapped(id)
	for _, tc := range []struct {
		name string
		line []byte
		want bool
	}{
		{"a UserMessage item with the wrapped text", codexUserMessage(t, text), true},
		{"a UserMessage item of another message", codexUserMessage(t, wrapped(protocol.NewULID())), false},
		{"a UserMessage item with no ID", codexUserMessage(t, "please review"), false},
		{"an agent message that quotes the ID", codexEvent(t, map[string]any{
			"type": "item_completed", "item": map[string]any{"type": "AgentMessage", "content": []map[string]any{{"type": "Text", "text": id}}},
		}), false},
		{"an item that started and did not complete", codexEvent(t, map[string]any{
			"type": "item_started", "item": map[string]any{"type": "UserMessage", "content": []map[string]any{{"type": "text", "text": text}}},
		}), false},
		{"a task that quotes the ID", codexEvent(t, map[string]any{"type": "task_started", "turn_id": id}), false},
		{"a response item of the model's input", mustJSON(t, map[string]any{
			"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": text}}},
		}), false},
		{"a line that is no JSON", []byte(text), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := delivery.Admits(protocol.ProviderCodex, tc.line, id); got != tc.want {
				t.Errorf("Admits = %v, want %v\n%s", got, tc.want, tc.line)
			}
		})
	}
	// The captured rollouts have UserMessage items of their own, none of which holds an ID that was never sent.
	for _, line := range lines(fixtureFile(t, "codex", "no-daemon-idle", "rollout.jsonl")) {
		if delivery.Admits(protocol.ProviderCodex, line, id) {
			t.Fatalf("a line of a captured rollout admits %s:\n%s", id, line)
		}
	}
	if !bytes.Contains(fixtureFile(t, "codex", "no-daemon-idle", "rollout.jsonl"), []byte(`"UserMessage"`)) {
		t.Error("the captured rollout has no UserMessage item: the shape this test pins is gone")
	}
}

func TestAdmitsAnUnknownProviderNever(t *testing.T) {
	id := protocol.NewULID()
	if delivery.Admits("gemini", claudeUser(t, id), id) {
		t.Error("a provider atcd does not deliver to admitted a message")
	}
	if strings.TrimSpace(id) == "" {
		t.Fatal("no ID")
	}
}
