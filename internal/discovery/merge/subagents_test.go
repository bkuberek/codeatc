package merge_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/merge"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestListSubagentsKeepsActiveAndRecentlyFinished(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	before := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	all := []protocol.Subagent{
		{ID: "old", LastActivityAt: before(11 * time.Minute)},
		{ID: "quiet-active", LastActivityAt: before(30 * time.Minute), Active: true},
		{ID: "recent", LastActivityAt: before(time.Minute)},
		{ID: "b", LastActivityAt: before(2 * time.Minute), Active: true},
		{ID: "a", LastActivityAt: before(2 * time.Minute), Active: true},
	}
	got := merge.ListSubagents(now, all)
	var ids []string
	for _, s := range got {
		ids = append(ids, s.ID)
	}
	if fmt.Sprint(ids) != "[a b quiet-active recent]" {
		t.Errorf("list = %v", ids)
	}
	var many []protocol.Subagent
	for i := range 40 {
		many = append(many, protocol.Subagent{ID: fmt.Sprintf("s%02d", i), LastActivityAt: before(time.Duration(i) * time.Second), Active: i%2 == 0})
	}
	if got := merge.ListSubagents(now, many); len(got) != protocol.MaxSubagents || !got[protocol.MaxSubagents-1].Active {
		t.Errorf("a long list keeps the %d first, active ones first: %+v", protocol.MaxSubagents, got)
	}
}

func TestFinishedAndQuietSubagentsCopy(t *testing.T) {
	list := []protocol.Subagent{{ID: "a", Active: true, LastActivityAt: 5}}
	done := merge.FinishedSubagents(list)
	quiet := merge.SubagentsQuiet(list)
	if done[0].Active || quiet[0].LastActivityAt != 0 || !list[0].Active || list[0].LastActivityAt != 5 {
		t.Errorf("done = %+v, quiet = %+v, list = %+v", done, quiet, list)
	}
	if merge.FinishedSubagents(nil) != nil || merge.SubagentsQuiet(nil) != nil {
		t.Error("an empty list stays empty")
	}
}

func TestListSubagentsLeavesOutWhatARowRefuses(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	all := []protocol.Subagent{
		{ID: "", Active: true},
		{ID: strings.Repeat("x", protocol.MaxSubagentID+1), Active: true},
		{ID: strings.Repeat("y", protocol.MaxSubagentID), Active: true, Type: strings.Repeat("t", 300), Task: "two\nlines", StartedAt: -5, LastActivityAt: -1},
	}
	got := merge.ListSubagents(now, all)
	if len(got) != 1 || got[0].ID != all[2].ID {
		t.Fatalf("list = %+v", got)
	}
	if s := got[0]; s.Validate() != nil || len(s.Type) > protocol.MaxSubagentTask || s.Task != "two lines" || s.StartedAt != 0 || s.LastActivityAt != 0 {
		t.Errorf("entry = %+v (%v)", s, s.Validate())
	}
	if all[2].Type != strings.Repeat("t", 300) {
		t.Error("the caller's list was changed")
	}
}
