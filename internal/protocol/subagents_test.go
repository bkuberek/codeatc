package protocol_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestSubagentTaskIsOneShortLine(t *testing.T) {
	if got := protocol.SubagentTask("  Find\nthe\t tests \r\n"); got != "Find the tests" {
		t.Errorf("task = %q", got)
	}
	long := protocol.SubagentTask(strings.Repeat("é", 200))
	if len(long) > protocol.MaxSubagentTask || !utf8.ValidString(long) || !strings.HasSuffix(long, "…") {
		t.Errorf("long task = %q (%d bytes)", long, len(long))
	}
	if got := protocol.SubagentTask(strings.Repeat("a", protocol.MaxSubagentTask)); len(got) != protocol.MaxSubagentTask || strings.HasSuffix(got, "…") {
		t.Errorf("a task of exactly the limit is kept: %q", got)
	}
}

func TestRowValidatesItsSubagents(t *testing.T) {
	row := protocol.SessionRow{Generation: 1, Provider: protocol.ProviderClaude, Kind: protocol.KindObserved, PID: 7,
		ProcessStartedAt: 1, State: protocol.StateWorking, StateAt: 1}
	if err := row.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, list := range map[string][]protocol.Subagent{
		"no id":     {{Task: "x"}},
		"two lines": {{ID: "a", Task: "x\ny"}},
		"long task": {{ID: "a", Task: strings.Repeat("x", protocol.MaxSubagentTask+1)}},
		"negative":  {{ID: "a", StartedAt: -1}},
		"too many":  make([]protocol.Subagent, protocol.MaxSubagents+1),
	} {
		if name == "too many" {
			for i := range list {
				list[i].ID = "s"
			}
		}
		bad := row
		bad.SubagentList = list
		if bad.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	good := row
	good.SubagentList = []protocol.Subagent{{ID: "a1", Type: "Explore", Task: "Find the tests", StartedAt: 1, LastActivityAt: 2, Active: true}}
	if err := good.Validate(); err != nil {
		t.Errorf("good: %v", err)
	}
}
