package work

import (
	"encoding/json"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestBranchHintsReuseJoinAndNewestSession(t *testing.T) {
	ptr := func(s string) *string { return &s }
	at := func(n int64) *int64 { return &n }
	h := &hub{snapshot: &protocol.WorkSnapshot{Items: []protocol.WorkItem{
		{ID: "T10", Assignee: "claimed"}, {ID: "T11"}, {ID: "T12"},
	}}, sessions: []store.Session{
		{LaneID: "old", Handle: "claimed", Branch: ptr("old"), CreatedAt: 20},
		{LaneID: "new", IssueRef: ptr("T10"), Branch: ptr("feature"), WorkAt: at(40), LaunchSpec: json.RawMessage(`{"project":{"repository":"website"}}`)},
		{LaneID: "branch", Branch: ptr("lab/T11"), CreatedAt: 30},
		{LaneID: "first", IssueRef: ptr("T12"), Branch: ptr("first"), CreatedAt: 30},
		{LaneID: "second", IssueRef: ptr("T12"), Branch: ptr("second"), CreatedAt: 31},
	}}
	hints := h.branchHints()
	if len(hints) != 3 || hints[0].Branch != "feature" || hints[0].Repository != "website" || hints[1].Branch != "lab/T11" || hints[2].Branch != "second" {
		t.Fatalf("hints=%+v", hints)
	}
}
