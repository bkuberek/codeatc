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
