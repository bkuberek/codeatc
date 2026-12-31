package discovery_test

import (
	"encoding/json"
	"fmt"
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

// subagentRig is the captured Claude subagent case and its session's subagents folder.
func subagentRig(t *testing.T) (*rig, string) {
	t.Helper()
	r := newRig(t, caseNamed(t, claudeSubagent))
	dirs, _ := filepath.Glob(filepath.Join(r.home, ".claude", "projects", "*", "*", "subagents"))
	if len(dirs) != 1 {
		t.Fatalf("subagent folders = %v", dirs)
	}
	return r, dirs[0]
}

// subagentRow is the one row of the subagent case, which must pass Validate.
func subagentRow(t *testing.T, r *rig) protocol.SessionRow {
	t.Helper()
	rows := r.engine.Snapshot().Rows
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	if err := rows[0].Validate(); err != nil {
		t.Fatalf("row refused: %v (%+v)", err, rows[0].SubagentList)
	}
	return rows[0]
}

func subagentIDs(list []protocol.Subagent) string {
	ids := make([]string, len(list))
	for i, s := range list {
		ids[i] = s.ID
	}
	return strings.Join(ids, ",")
}

// A subagent file whose name gives no ID, or one longer than a row accepts, and a type longer than a row accepts never
// make the row invalid, which would cost the machine its whole snapshot: the files still count, and are not listed.
func TestClaudeSubagentWithABadNameOrTypeKeepsTheRowValid(t *testing.T) {
	r, dir := subagentRig(t)
	now := r.now
	addSubagent(t, dir, "", now.Add(-2*time.Minute), now.Add(-time.Minute), map[string]any{"agentType": "Explore"})
	addSubagent(t, dir, strings.Repeat("a", 200), now.Add(-2*time.Minute), now.Add(-time.Minute), nil)
	mustWrite(t, filepath.Join(dir, ".jsonl"), "{}\n")
	addSubagent(t, dir, "t1", now.Add(-2*time.Minute), now.Add(-time.Minute),
		map[string]any{"agentType": strings.Repeat("plugin:agent\n", 30), "description": "a task"})
	r.step(0)
	r.step(2 * time.Second)
	row := subagentRow(t, r)
	if got := subagentIDs(row.SubagentList); got != fixtureSub+",t1" {
		t.Errorf("subagent_list = %s", got)
	}
	if row.Subagents != 5 {
		t.Errorf("subagents = %d, want every file counted", row.Subagents)
	}
	if typ := row.SubagentList[1].Type; len(typ) > protocol.MaxSubagentTask || strings.Contains(typ, "\n") || !strings.HasPrefix(typ, "plugin:agent plugin:agent") {
		t.Errorf("type = %q", typ)
	}
}

// A sidecar that is not an object, one over 4 KiB, and a folder in a sidecar's place leave the entry without (or with
// its last) type and task, are counted as rejects once, and are not read again until they change.
func TestClaudeSubagentSidecarsThatCannotBeRead(t *testing.T) {
	r, dir := subagentRig(t)
	now := r.now
	addSubagent(t, dir, "n1", now.Add(-2*time.Minute), now.Add(-time.Minute), nil)
	mustWrite(t, filepath.Join(dir, "agent-n1.meta.json"), `[1, 2]`)
	addSubagent(t, dir, "g7", now.Add(-2*time.Minute), now.Add(-time.Minute), nil)
	mustMkdir(t, filepath.Join(dir, "agent-g7.meta.json"))
	addSubagent(t, dir, "k1", now.Add(-2*time.Minute), now.Add(-time.Minute), map[string]any{"agentType": "Explore", "description": "first"})
	r.step(0)
	r.step(2 * time.Second)
	byID := func() map[string]protocol.Subagent {
		out := map[string]protocol.Subagent{}
		for _, s := range subagentRow(t, r).SubagentList {
			out[s.ID] = s
		}
		return out
	}
	got := byID()
	for _, id := range []string{"n1", "g7"} {
		if s, ok := got[id]; !ok || s.Type != "" || s.Task != "" || !s.Active {
			t.Errorf("%s = %+v (listed %v)", id, s, ok)
		}
	}
	if s := got["k1"]; s.Type != "Explore" || s.Task != "first" {
		t.Errorf("k1 = %+v", s)
	}

	// k1's sidecar grows past 4 KiB: the cut read does not parse, and the last type and task stay.
	big, _ := json.Marshal(map[string]any{"agentType": "Plan", "description": strings.Repeat("x", 5000)})
	mustWrite(t, filepath.Join(dir, "agent-k1.meta.json"), string(big))
	metaReads := func() int {
		n := 0
		for _, id := range []string{"n1", "g7", "k1"} {
			n += r.fs.paths[filepath.Join(dir, "agent-"+id+".meta.json")]
		}
		return n
	}
	r.step(30 * time.Second) // past the poll interval of a session at rest
	if s := byID()["k1"]; s.Type != "Explore" || s.Task != "first" {
		t.Errorf("k1 after an oversized sidecar = %+v", s)
	}
	reads := metaReads()
	if reads != 4 {
		t.Errorf("sidecar reads = %d, want n1, g7 and k1 twice", reads)
	}
	for range 3 {
		r.step(30 * time.Second)
	}
	if metaReads() != reads {
		t.Errorf("unchanged sidecars were read again: %d reads, then %d", reads, metaReads())
	}
	if got := r.engine.ParseRejects()["subagent_meta"]["unreadable"]; got != 2 {
		t.Errorf("rejects = %v, want the two bad sidecars once each", r.engine.ParseRejects())
	}
}

// More subagents than a row holds: the 16 most recent active ones are listed, newest first.
func TestClaudeSubagentListHoldsSixteen(t *testing.T) {
	r, dir := subagentRig(t)
	now := r.now
	for i := range 20 {
		mod := now.Add(-time.Duration(10+i) * time.Second)
		addSubagent(t, dir, fmt.Sprintf("s%02d", i), mod.Add(-time.Minute), mod, map[string]any{"agentType": "Explore"})
	}
	r.step(0)
	r.step(2 * time.Second)
	list := subagentRow(t, r).SubagentList
	if len(list) != protocol.MaxSubagents {
		t.Fatalf("subagent_list holds %d: %s", len(list), subagentIDs(list))
	}
	var want []string
	for i := 0; len(want) < protocol.MaxSubagents-1; i++ {
		want = append(want, fmt.Sprintf("s%02d", i))
	}
	got := slices.DeleteFunc(strings.Split(subagentIDs(list), ","), func(id string) bool { return id == fixtureSub })
	if len(got) < protocol.MaxSubagents-1 || strings.Join(got[:protocol.MaxSubagents-1], ",") != strings.Join(want, ",") {
		t.Errorf("subagent_list = %s", subagentIDs(list))
	}
	for i, s := range list {
		if !s.Active || (i > 0 && s.LastActivityAt > list[i-1].LastActivityAt) {
			t.Errorf("entry %d out of order: %+v", i, s)
		}
	}
}

// A finished subagent whose transcript does not change is not looked at again, sidecar included; a new write is.
func TestFinishedClaudeSubagentIsNotLookedAtAgain(t *testing.T) {
	r, dir := subagentRig(t)
	now := r.now
	addSubagent(t, dir, "f1", now.Add(-2*time.Minute), now.Add(-time.Minute), map[string]any{"agentType": "Explore", "finished": true})
	meta, listed := filepath.Join(dir, "agent-f1.meta.json"), filepath.Join(dir, "agent-f1.jsonl#listed")
	var metaLooks, polls int
	r.fs.onAccess = func(path string) {
		switch path {
		case meta:
			metaLooks++
		case listed:
			polls++
		}
	}
	r.step(0)
	r.step(2 * time.Second)
	if metaLooks == 0 {
		t.Fatal("the sidecar was never read")
	}
	if s := subagentRow(t, r).SubagentList; !slices.ContainsFunc(s, func(s protocol.Subagent) bool { return s.ID == "f1" && !s.Active && s.Type == "Explore" }) {
		t.Fatalf("subagent_list = %+v", s)
	}
	metaLooks, polls = 0, 0
	for range 4 {
		r.step(30 * time.Second)
	}
	if polls == 0 || metaLooks != 0 {
		t.Errorf("%d polls looked at the finished sidecar %d times", polls, metaLooks)
	}
	if err := os.Chtimes(filepath.Join(dir, "agent-f1.jsonl"), r.now, r.now); err != nil {
		t.Fatal(err)
	}
	r.step(30 * time.Second)
	if metaLooks == 0 {
		t.Error("a new write of a finished subagent did not look at its sidecar again")
	}
}

// The first record's timestamp is looked for once the record is whole: a whole first record without one is not read
// again as the transcript grows, and one still being written is read again until it is whole.
func TestSubagentHeadIsReadOnceItsFirstRecordIsWhole(t *testing.T) {
	r, dir := subagentRig(t)
	now := r.now
	noTime, partial := filepath.Join(dir, "agent-h1.jsonl"), filepath.Join(dir, "agent-h2.jsonl")
	started := now.Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	mustWrite(t, noTime, `{"type":"user"}`+"\n")
	mustWrite(t, partial, `{"type":"user","timestamp":"`)
	heads := map[string]int{}
	r.fs.onRead = func(path string, off int64, n int) {
		if off == 0 && n == 64<<10 {
			heads[path]++
		}
	}
	appendTo := func(path, s string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(s); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	r.step(0)
	r.step(2 * time.Second)
	appendTo(partial, started+`"}`+"\n")
	for i := range 3 {
		appendTo(noTime, fmt.Sprintf(`{"type":"assistant","n":%d}`+"\n", i))
		r.step(2 * time.Second)
	}
	if heads[noTime] != 1 {
		t.Errorf("a whole first record without a timestamp was read %d times", heads[noTime])
	}
	if heads[partial] != 2 {
		t.Errorf("a first record written in two parts was read %d times", heads[partial])
	}
	for _, s := range subagentRow(t, r).SubagentList {
		if s.ID == "h2" && s.StartedAt != now.Add(-time.Minute).UnixMilli() {
			t.Errorf("h2 = %+v", s)
		}
	}
}
