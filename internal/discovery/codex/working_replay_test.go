package codex_test

import (
	"bufio"
	"os"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/discovery/codex"
)

func TestWorkingReplay(t *testing.T) {
	wants := []string{"", "working", "idle", "working", "working", "working", "working", "working", "idle", "idle", "idle", "idle", "working", "idle", "working", "idle"}
	testRolloutReplay(t, "testdata/working-replay.jsonl", wants)
}

func TestSameTurnCompactionReplay(t *testing.T) {
	wants := []string{"", "working", "idle", "working", "working"}
	for range 27 {
		wants = append(wants, "working")
	}
	wants = append(wants, "idle")
	testRolloutReplay(t, "testdata/compaction-replay.jsonl", wants)
}

func testRolloutReplay(t *testing.T, path string, wants []string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var tail codex.TailState
	scanner := bufio.NewScanner(f)
	n := 0
	for scanner.Scan() {
		line, err := codex.ParseLine(scanner.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		tail.Apply(line)
		if n >= len(wants) {
			t.Fatal("unexpected replay line")
		}
		if got, _ := tail.State(); got != wants[n] {
			t.Errorf("line %d: state = %q, want %q", n+1, got, wants[n])
		}
		n++
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if n != len(wants) {
		t.Fatalf("read %d lines, want %d", n, len(wants))
	}
}

func TestWorkEvidenceAfterCompletion(t *testing.T) {
	tests := []struct {
		name, kind, payload string
		working             bool
	}{
		{"tool call", "response_item", `{"type":"function_call"}`, true},
		{"custom call", "response_item", `{"type":"custom_tool_call"}`, true},
		{"reasoning", "response_item", `{"type":"reasoning"}`, true},
		{"commentary", "response_item", `{"type":"message","role":"assistant","phase":"commentary"}`, true},
		{"command", "event_msg", `{"type":"item_started","turn_id":"new","item":{"type":"CommandExecution"}}`, true},
		{"completed tool new turn", "event_msg", `{"type":"item_completed","turn_id":"new","item":{"type":"McpToolCall"}}`, true},
		{"completed commentary", "event_msg", `{"type":"item_completed","turn_id":"new","item":{"type":"AgentMessage","phase":"commentary"}}`, true},
		{"late command without turn", "event_msg", `{"type":"item_completed","item":{"type":"CommandExecution"}}`, false},
		{"late command old turn", "event_msg", `{"type":"item_completed","turn_id":"old","item":{"type":"CommandExecution"}}`, false},
		{"late reasoning old turn", "event_msg", `{"type":"item_completed","turn_id":"old","item":{"type":"Reasoning"}}`, false},
		{"final message", "response_item", `{"type":"message","role":"assistant","phase":"final_answer"}`, false},
		{"completed final message", "event_msg", `{"type":"item_completed","item":{"type":"AgentMessage","phase":"final_answer"}}`, false},
		{"user message", "response_item", `{"type":"message","role":"user"}`, false},
		{"tool output", "response_item", `{"type":"function_call_output"}`, false},
		{"usage", "event_msg", `{"type":"token_count"}`, false},
		{"unknown event", "event_msg", `{"type":"future_event"}`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tail := fold(t, `{"timestamp":"2025-11-08T16:48:00Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"old"}}`)
			line, err := codex.ParseLine([]byte(`{"timestamp":"2025-11-08T16:49:00Z","type":"` + tc.kind + `","payload":` + tc.payload + `}`))
			if err != nil {
				t.Fatal(err)
			}
			tail.Apply(line)
			want := codex.StateIdle
			if tc.working {
				want = codex.StateWorking
			}
			if got, _ := tail.State(); got != want {
				t.Fatalf("state=%s, want %s", got, want)
			}
			if tc.working && !tail.LastTaskAt.Equal(line.Timestamp) {
				t.Fatalf("work timestamp=%v, want %v", tail.LastTaskAt, line.Timestamp)
			}
		})
	}
}

func TestReasoningPreservesApprovalAndToolCallResolvesIt(t *testing.T) {
	tail := fold(t, ev("01", "task_started"), ev("02", "exec_approval_request"), ev("03", "agent_reasoning"))
	if state, _ := tail.State(); state != codex.StateWaiting {
		t.Fatalf("reasoning resolved approval: %s", state)
	}
	line, err := codex.ParseLine([]byte(`{"timestamp":"2025-11-08T16:48:04Z","type":"response_item","payload":{"type":"function_call"}}`))
	if err != nil {
		t.Fatal(err)
	}
	tail.Apply(line)
	if state, _ := tail.State(); state != codex.StateWorking {
		t.Fatalf("tool call did not resolve approval: %s", state)
	}
}

func TestCompactionTailEstablishesWorking(t *testing.T) {
	raw, err := os.ReadFile("testdata/compaction-replay.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	// The bounded first read can start mid-turn after task_started. Fold only
	// the compactions and work records, without the final task_complete.
	tail := fold(t, lines[5:len(lines)-1]...)
	if state, reason := tail.State(); state != codex.StateWorking || reason != "turn_started" {
		t.Fatalf("compacted active tail = %s (%s), want working", state, reason)
	}
}
