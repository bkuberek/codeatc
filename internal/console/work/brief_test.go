package work

import (
	"encoding/json"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestBriefNamesUseOnlyMatchingOpenSnapshot(t *testing.T) {
	config := json.RawMessage(`{"scope":"mine"}`)
	snapshot := protocol.NewWorkSnapshot(1, []protocol.WorkItem{{ProjectID: "00000000-0000-4000-8000-000000000001", ProjectName: "Alpha service"}}, 0, nil)
	h := &hub{target: target{kind: "linear", config: config}, snapshot: &snapshot}
	m := New()
	m.hubs["project"] = h
	names := m.CachedLinearProjects("project", "", config)
	if len(names) != 1 || names["00000000-0000-4000-8000-000000000001"] != "Alpha service" {
		t.Fatal(names)
	}
	names["00000000-0000-4000-8000-000000000001"] = "changed"
	if m.CachedLinearProjects("project", "", config)["00000000-0000-4000-8000-000000000001"] != "Alpha service" {
		t.Fatal("caller changed cached names")
	}
	for _, tc := range []struct {
		name, project, ref string
		config             json.RawMessage
		closed             bool
		snapshot           *protocol.WorkSnapshot
	}{
		{name: "no hub", project: "absent", config: config, snapshot: &snapshot},
		{name: "different team", project: "project", ref: "ENG", config: config, snapshot: &snapshot},
		{name: "different scope", project: "project", config: json.RawMessage(`{}`), snapshot: &snapshot},
		{name: "closed hub", project: "project", config: config, closed: true, snapshot: &snapshot},
		{name: "no snapshot", project: "project", config: config},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.closed = tc.closed
			h.snapshot = tc.snapshot
			if names := m.CachedLinearProjects(tc.project, tc.ref, tc.config); names != nil {
				t.Fatal(names)
			}
		})
	}
	if len(m.hubs) != 1 || len(m.relays) != 0 {
		t.Fatal("name lookup opened a hub or relay")
	}
}

func TestCachedItemPriorityReadsOnlyAnOpenSnapshot(t *testing.T) {
	two, zero := 2, 0
	snapshot := protocol.NewWorkSnapshot(1, []protocol.WorkItem{{ID: "E-1", Priority: &two}, {ID: "E-2", Priority: &zero}, {ID: "E-3"}}, 0, nil)
	h := &hub{snapshot: &snapshot}
	m := New()
	m.hubs["project"] = h
	for _, tc := range []struct {
		project, item string
		want          int
		known         bool
	}{
		{"project", "E-1", 2, true}, {"project", "E-2", 0, true}, {"project", "E-3", 0, false},
		{"project", "E-9", 0, false}, {"project", "", 0, false}, {"absent", "E-1", 0, false},
	} {
		if got, known := m.CachedItemPriority(tc.project, tc.item); got != tc.want || known != tc.known {
			t.Errorf("%s/%s = %d, %v; want %d, %v", tc.project, tc.item, got, known, tc.want, tc.known)
		}
	}
	h.closed = true
	if _, known := m.CachedItemPriority("project", "E-1"); known {
		t.Fatal("a closed hub knows a priority")
	}
	if len(m.hubs) != 1 || len(m.relays) != 0 {
		t.Fatal("the lookup opened a hub or relay")
	}
}
