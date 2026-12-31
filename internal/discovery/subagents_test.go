package discovery_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

const claudeSubagent = "claude/2.1.332/darwin/subagent"

// fixtureSub is the subagent of the captured case, still at work at the case's clock.
const fixtureSub = "9bcf9ef5-83c3-4a25-8b06-f0a8da807b61"

// addSubagent writes a subagent transcript whose first record is at started and which was last written at mod, with
// its sidecar when meta is not nil.
func addSubagent(t *testing.T, dir, hex string, started, mod time.Time, meta map[string]any) {
	t.Helper()
	path := filepath.Join(dir, "agent-"+hex+".jsonl")
	first, _ := json.Marshal(map[string]any{"type": "user", "timestamp": started.UTC().Format(time.RFC3339Nano),
		"message": map[string]any{"role": "user", "content": "a prompt atcd never reports"}})
	mustWrite(t, path, string(first)+"\n")
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
	if meta != nil {
		data, _ := json.Marshal(meta)
		mustWrite(t, filepath.Join(dir, "agent-"+hex+".meta.json"), string(data))
	}
}

func TestClaudeSubagentsAreListedFromTheirSidecars(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeSubagent))
	dirs, _ := filepath.Glob(filepath.Join(r.home, ".claude", "projects", "*", "*", "subagents"))
	if len(dirs) != 1 {
		t.Fatalf("subagent folders = %v", dirs)
	}
	dir, now := dirs[0], r.now
	long := strings.Repeat("ünïcode ", 30)
	addSubagent(t, dir, "a1", now.Add(-2*time.Minute), now.Add(-time.Minute),
		map[string]any{"agentType": "Explore", "description": "Find the radar\ntests", "finished": false, "toolUseId": "x"})
	addSubagent(t, dir, "b2", now.Add(-6*time.Minute), now.Add(-3*time.Minute),
		map[string]any{"agentType": "general-purpose", "description": long, "finished": true})
	addSubagent(t, dir, "c3", now.Add(-40*time.Minute), now.Add(-20*time.Minute),
		map[string]any{"agentType": "general-purpose", "description": "long gone", "finished": true})
	addSubagent(t, dir, "d4", now.Add(-5*time.Minute), now.Add(-4*time.Minute), nil)
	addSubagent(t, dir, "e5", now.Add(-30*time.Minute), now.Add(-9*time.Minute),
		map[string]any{"agentType": "Plan", "description": "quiet too long", "finished": false})
	r.step(0)
	r.step(2 * time.Second)
	rows := r.engine.Snapshot().Rows
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	list := rows[0].SubagentList
	ids := make([]string, len(list))
	for i, s := range list {
		ids[i] = s.ID
	}
	// c3 finished past the 10 minutes a finished one stays listed. Active ones first (the fixture's own subagent,
	// written last), then the most recent.
	if got := strings.Join(ids, ","); got != fixtureSub+",a1,d4,e5,b2" {
		t.Fatalf("subagent_list ids = %s (%+v)", got, list)
	}
	a1 := list[1]
	if a1.Type != "Explore" || a1.Task != "Find the radar tests" || !a1.Active ||
		a1.StartedAt != now.Add(-2*time.Minute).UnixMilli() || a1.LastActivityAt != now.Add(-time.Minute).UnixMilli() {
		t.Errorf("a1 = %+v", a1)
	}
	if d4 := list[2]; d4.Type != "" || d4.Task != "" || !d4.Active {
		t.Errorf("a subagent without a sidecar is active while it is written: %+v", d4)
	}
	if e5 := list[3]; !e5.Active || e5.Type != "Plan" {
		t.Errorf("e5 = %+v", e5)
	}
	b2 := list[4]
	if b2.Active || len(b2.Task) > protocol.MaxSubagentTask || !strings.HasSuffix(b2.Task, "…") || !strings.HasPrefix(b2.Task, "ünïcode ünïcode") {
		t.Errorf("b2 = %+v (len %d)", b2, len(b2.Task))
	}
	for _, s := range list {
		if strings.Contains(s.Task, "prompt") {
			t.Errorf("a subagent's prompt was reported: %+v", s)
		}
	}
	if err := rows[0].Validate(); err != nil {
		t.Errorf("row: %v", err)
	}

	// Two minutes on, e5 has been quiet for more than 10 minutes: it is finished, and has been for too long to stay.
	r.step(2 * time.Minute)
	list = r.engine.Snapshot().Rows[0].SubagentList
	ids = ids[:0]
	for _, s := range list {
		ids = append(ids, s.ID)
	}
	if got := strings.Join(ids, ","); got != fixtureSub+",a1,d4,b2" {
		t.Errorf("after 2 minutes: %s", got)
	}

	// The sidecar is read again when it changes: a1 finished.
	mustWrite(t, filepath.Join(dir, "agent-a1.meta.json"), `{"agentType":"Explore","description":"Find the radar tests","finished":true,"extra":1}`)
	r.step(time.Minute)
	if list := r.engine.Snapshot().Rows[0].SubagentList; len(list) == 0 || len(list) < 2 || list[0].ID != fixtureSub || list[1].ID == "a1" || !slices.ContainsFunc(list, func(s protocol.Subagent) bool { return s.ID == "a1" && !s.Active }) {
		t.Errorf("after a1 finished: %+v", list)
	}
}

func TestCodexSubagentThreadIsListed(t *testing.T) {
	r := newRig(t, caseNamed(t, codexSubagent))
	r.step(0)
	r.step(2 * time.Second)
	rows := r.engine.Snapshot().Rows
	if len(rows) != 1 || len(rows[0].SubagentList) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	s := rows[0].SubagentList[0]
	if s.ID != "c0de0002-971d-415e-86b6-ee04eadb9c61" || s.Type != "explorer" || s.Task == "" || s.StartedAt == 0 || s.LastActivityAt < s.StartedAt || s.Active {
		t.Errorf("subagent = %+v", s)
	}
}
