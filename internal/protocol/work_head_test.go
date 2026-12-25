package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkHeadAndBranchBounds(t *testing.T) {
	for _, value := range []string{"abcdef0", "a" + strings.Repeat("b", 39), strings.Repeat("a", 64)} {
		if !WorkCommitID(value) {
			t.Fatal(value)
		}
	}
	for _, value := range []string{"abc", "HEAD~1", "--help", strings.Repeat("a", 65)} {
		if WorkCommitID(value) {
			t.Fatal(value)
		}
	}
	if err := (WorkHead{Commit: strings.Repeat("a", 40), Source: "ledger", Branch: "task", Stale: true, Reason: "Branch changed"}).Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (WorkHead{Commit: "HEAD", Source: "ledger"}).Validate(); err == nil {
		t.Fatal("revision accepted as commit")
	}
	if err := (WorkBranch{ItemID: "T1", Branch: "task\nother"}).Validate(); err == nil {
		t.Fatal("multiline branch accepted")
	}
	refresh := NewRefresh()
	refresh.Branches = []WorkBranch{}
	raw, err := json.Marshal(refresh)
	if err != nil || !strings.Contains(string(raw), `"branches":[]`) {
		t.Fatalf("clearing hints: %s %v", raw, err)
	}
	var round Refresh
	if err := json.Unmarshal(raw, &round); err != nil || round.Branches == nil {
		t.Fatal("empty list lost", err)
	}
	refresh.Branches = make([]WorkBranch, MaxWorkItems+1)
	if err := refresh.Validate(); err == nil {
		t.Fatal("unbounded hints")
	}
}
