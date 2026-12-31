package discovery_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestClearDuringBackscanKeepsFinalUsage(t *testing.T) {
	for _, scenario := range []string{"clear", "subagent", "restart", "exit", "exit-restart", "clear-exit", "previous-report"} {
		t.Run(scenario, func(t *testing.T) { testRetiredBackscan(t, scenario) })
	}
}

func testRetiredBackscan(t *testing.T, scenario string) {
	r := newRig(t, caseNamed(t, claudeIdle))
	regPath := filepath.Join(r.home, ".claude", "sessions", "207.json")
	raw, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	var reg map[string]any
	if err := json.Unmarshal(raw, &reg); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(r.home, ".claude", "projects", claude.EncodeProjectDir(reg["cwd"].(string)))
	path := filepath.Join(project, reg["sessionId"].(string)+".jsonl")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if scenario == "subagent" {
		path = filepath.Join(project, reg["sessionId"].(string), "subagents", "agent-alpha.jsonl")
		mustMkdir(t, filepath.Dir(path))
		body = []byte(`{"type":"assistant","timestamp":"2025-11-08T16:00:00Z","message":{"id":"msg_sub","model":"claude-haiku-5-5","usage":{"input_tokens":7,"output_tokens":11}}}` + "\n")
	}
	var previous []protocol.Event
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if scenario == "previous-report" {
		previous = append(r.step(0), r.step(2*time.Second)...)
		flags = os.O_WRONLY | os.O_APPEND
		body = []byte(`{"type":"assistant","timestamp":"2025-11-08T16:00:00Z","message":{"id":"msg_late","model":"claude-haiku-5-5","usage":{"input_tokens":7,"output_tokens":11}}}` + "\n")
	}
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	line := `{"type":"attachment","timestamp":"2025-11-08T16:00:00Z","padding":"` + strings.Repeat("x", 900) + `"}` + "\n"
	for range 40 << 10 {
		if _, err := file.WriteString(line); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := file.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	first := r.step(0)
	if len(ofType(first, protocol.EventUsageSession)) != 0 {
		t.Fatal("old scan unexpectedly finished")
	}
	events := append(previous, first...)
	exited := scenario == "exit" || scenario == "exit-restart"
	if exited {
		r.procs.Procs = nil
	}
	newID := "11111111-2222-4333-8444-555555555555"
	reg["sessionId"] = newID
	reg["updatedAt"] = r.now.Add(3 * time.Second).UnixMilli()
	raw, err = json.Marshal(reg)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, regPath, string(raw))
	mustWrite(t, filepath.Join(project, newID+".jsonl"), `{"type":"assistant","timestamp":"`+r.now.Format(time.RFC3339Nano)+`","message":{"id":"msg_new","model":"claude-haiku-5-5","stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":5}}}`+"\n")
	events = append(events, r.step(3*time.Second)...)
	if scenario == "clear-exit" {
		r.procs.Procs = nil
		events = append(events, r.step(3*time.Second)...)
	}
	if scenario == "restart" || scenario == "exit-restart" {
		r.engine.Flush()
		state := filepath.Join(r.home, ".local", "state", "atcd")
		info, err := os.Stat(filepath.Join(state, "lanes.json"))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("pending scan cache permissions: %v, %v", info, err)
		}
		r.engine = engineOver(t, r, r.procs, r.tmux, state)
	}
	for range 30 {
		events = append(events, r.step(time.Second)...)
	}
	var oldTotal, newTotal int64
	oldReports := 0
	for _, event := range ofType(events, protocol.EventUsageSession) {
		u := decode[protocol.UsageSession](t, event)
		if event.Generation == 1 {
			oldTotal = u.OutputTokens
			oldReports++
			if string(event.LaneID) != laneOf(207) || u.Generation != 1 {
				t.Errorf("final usage has wrong lane or generation: %+v", event)
			}
		}
		if event.Generation == 2 {
			newTotal = u.OutputTokens
		}
	}
	if !exited && newTotal != 5 {
		t.Fatalf("next generation not observed: %d", newTotal)
	}
	want := int64(140)
	if scenario == "subagent" || scenario == "previous-report" {
		want += 11
	}
	wantReports := 1
	if scenario == "previous-report" {
		wantReports++
	}
	if oldReports != wantReports {
		t.Errorf("usage reports=%d, want %d", oldReports, wantReports)
	}
	if oldTotal != want {
		t.Errorf("generation 1 final output=%d, want %d; its incomplete scan was discarded", oldTotal, want)
	}
}
