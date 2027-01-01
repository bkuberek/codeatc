package work

import (
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

var fileStates = states{defaults: defaultStates}

func TestARecordsStateComesFromItsFirstSource(t *testing.T) {
	cases := []struct {
		name, text      string
		id, title       string
		state, label    string
		progress        *protocol.WorkProgress
		assignee, prior string
		deps            []dep
	}{
		{
			name: "YAML front matter",
			text: "---\nid: B4\nstatus: in progress\nowner: demo-worker-2\ndepends_on: [B1, \"B2\"]\npriority: P1\nlabels:\n  - ui\n  - api\n---\n# Build the board\n\n- [x] one\n- [ ] two\n",
			id:   "B4", title: "Build the board", state: protocol.WorkInProgress, label: "in progress",
			progress: &protocol.WorkProgress{Done: 1, Total: 2}, assignee: "demo-worker-2", prior: "1",
			deps: []dep{{id: "B1"}, {id: "B2"}},
		},
		{
			name: "TOML front matter of a plan",
			text: "+++\nkind = \"milestone\"\nid = \"M03\"\ntitle = \"Third milestone\"\npriority = 2\ndepends_on = [\"M1\", \"M2\"]\nstatus = \"planned\"\n\n[[exit_criteria]]\nstatus = \"done\"\n+++\nBody\n",
			id:   "M03", title: "Third milestone", state: protocol.WorkBacklog, label: "planned", prior: "2",
			deps: []dep{{id: "M1"}, {id: "M2"}},
		},
		{
			name: "a plain status line",
			text: "# T9 coordinators\n\nStatus: Proposed\n",
			id:   "T9-coordinators", title: "T9 coordinators", state: protocol.WorkBacklog, label: "Proposed",
		},
		{
			name: "a bold status line",
			text: "# Unit\n\n**Status:** in review\n",
			id:   "T9-coordinators", title: "Unit", state: protocol.WorkInReview, label: "in review",
		},
		{
			name: "a status line with a date",
			text: "# Unit\n\n**Status: Done November 17, 2026.**\n",
			id:   "T9-coordinators", title: "Unit", state: protocol.WorkDone, label: "Done",
		},
		{
			name: "checkboxes only",
			text: "# Chunks\n\n- [x] C4.1: one\n- [X] C4.2: two\n",
			id:   "T9-coordinators", title: "Chunks", state: protocol.WorkDone, label: "checklist", progress: &protocol.WorkProgress{Done: 2, Total: 2},
		},
		{
			name: "nothing",
			text: "# T9 coordinators\n\nBranch: impl/t9\n\n## Scope\n",
			id:   "T9-coordinators", title: "T9 coordinators", state: protocol.WorkUnknown, label: "no status",
		},
		{
			name: "an unknown word",
			text: "Status: simmering\n",
			id:   "T9-coordinators", title: "T9-coordinators", state: protocol.WorkUnknown, label: "simmering",
		},
		{
			name: "a status line past line 10 does not count",
			text: "# X\n\n\n\n\n\n\n\n\n\nStatus: done\n",
			id:   "T9-coordinators", title: "X", state: protocol.WorkUnknown, label: "no status",
		},
	}
	for _, c := range cases {
		r := parseRecord("odd/tasks/T9-coordinators.md", []byte(c.text), fileStates)
		it := r.item
		if it.ID != c.id || it.Title != c.title || it.State != c.state || it.StateLabel != c.label || it.Assignee != c.assignee {
			t.Errorf("%s: item = %+v", c.name, it)
		}
		if (c.progress == nil) != (it.Progress == nil) || (c.progress != nil && *c.progress != *it.Progress) {
			t.Errorf("%s: progress = %v, want %v", c.name, it.Progress, c.progress)
		}
		if c.prior != "" && (it.Priority == nil || string(rune('0'+*it.Priority)) != c.prior) {
			t.Errorf("%s: priority = %v, want %s", c.name, it.Priority, c.prior)
		}
		if !slices.Equal(r.deps, c.deps) {
			t.Errorf("%s: deps = %v, want %v", c.name, r.deps, c.deps)
		}
	}
	yaml := parseRecord("x.md", []byte(cases[0].text), fileStates)
	if !slices.Equal(yaml.item.Labels, []string{"ui", "api"}) || len(yaml.checklist) != 2 || !yaml.checklist[0].Done || yaml.checklist[1].Text != "two" {
		t.Errorf("labels %v, checklist %+v", yaml.item.Labels, yaml.checklist)
	}
	if yaml.body == "" || yaml.body[0] != '#' {
		t.Errorf("the body keeps the file without its front matter: %q", yaml.body)
	}
}

// Front matter never stays in the body: not behind a byte order mark, with Windows line ends, or with spaces after
// a fence.
func TestFrontMatterLeavesTheBody(t *testing.T) {
	for name, text := range map[string]string{
		"plain":           "---\nstatus: done\n---\n# Title\n",
		"byte order mark": "\ufeff---\nstatus: done\n---\n# Title\n",
		"CRLF":            "---\r\nstatus: done\r\n---\r\n# Title\r\n",
		"spaces":          "---  \nstatus: done\n--- \n# Title\n",
		"TOML":            "+++\nstatus = \"done\"\n+++\n# Title\n",
	} {
		r := parseRecord("x.md", []byte(text), fileStates)
		if r.body != "# Title\n" || r.item.State != protocol.WorkDone {
			t.Errorf("%s: body %q, state %s", name, r.body, r.item.State)
		}
	}
}

func TestTheOwnersStateMapWins(t *testing.T) {
	st := states{defaults: defaultStates, owner: map[string]string{"simmering": protocol.WorkInProgress, "proposed": protocol.WorkBacklog}}
	for text, want := range map[string]string{"Status: simmering\n": protocol.WorkInProgress, "Status: Proposed\n": protocol.WorkBacklog, "Status: fix_round\n": protocol.WorkInProgress} {
		if got := parseRecord("x.md", []byte(text), st).item.State; got != want {
			t.Errorf("%q = %s, want %s", text, got, want)
		}
	}
}

// Ready honours the tracker's own word (work.md, "Ready"): an item that declares a state is ready only when it says
// ready; one that declares none (a checklist's to-do) is ready when what it depends on is done, or approved with
// "(approved)", and it waits on nothing unresolved.
func TestReadyFollowsTheTrackersOwnWord(t *testing.T) {
	var snap snapshot
	explicit := func(id, state, label string, deps ...dep) record {
		return record{item: protocol.WorkItem{ID: id, State: state, StateLabel: label}, deps: deps, explicit: true}
	}
	implicit := func(id string, deps ...dep) record {
		return record{item: protocol.WorkItem{ID: id, State: protocol.WorkTodo, StateLabel: "checklist"}, deps: deps}
	}
	for _, r := range []record{
		explicit("A", protocol.WorkDone, "landed"),
		explicit("B", protocol.WorkInReview, "approved"),
		explicit("Q", protocol.WorkBacklog, "queued", dep{id: "A"}), // its deps landed, but the ledger says queued
		explicit("R", protocol.WorkTodo, "ready", dep{id: "B"}),     // the ledger says ready
		implicit("C", dep{id: "A"}, dep{id: "B", approved: true}),   // no status, deps met
		implicit("D", dep{id: "B"}),                                 // no status, B is not done
		implicit("E", dep{id: "missing"}),                           // no status, an unknown dependency
		{item: protocol.WorkItem{ID: "F", State: protocol.WorkTodo, StateLabel: "checklist"}, unresolved: []string{"the owner: signing"}},
		implicit("G"),
		{item: protocol.WorkItem{ID: "H", State: protocol.WorkDone, StateLabel: "no status"}, undeclared: true}, // a row under Landed
	} {
		snap.addRecord(r)
	}
	snap.blockers(true)
	got := map[string]protocol.WorkItem{}
	for _, it := range snap.items {
		got[it.ID] = it
	}
	for id, want := range map[string]bool{"A": false, "B": false, "Q": false, "R": true, "C": true, "D": false, "E": false, "F": false, "G": true} {
		if got[id].Ready != want {
			t.Errorf("%s ready = %v, want %v", id, got[id].Ready, want)
		}
	}
	// With no declared state, an item is to do once ready and backlog while it waits on something.
	for id, want := range map[string]string{"Q": protocol.WorkBacklog, "R": protocol.WorkTodo, "C": protocol.WorkTodo, "D": protocol.WorkBacklog,
		"E": protocol.WorkBacklog, "F": protocol.WorkBacklog, "G": protocol.WorkTodo, "H": protocol.WorkDone} {
		if got[id].State != want {
			t.Errorf("%s state = %s, want %s", id, got[id].State, want)
		}
	}
	if !slices.Equal(got["C"].BlockedBy, []string{"B"}) || !slices.Equal(got["E"].Unresolved, []string{"missing"}) || len(got["E"].BlockedBy) != 0 ||
		!slices.Equal(got["F"].Unresolved, []string{"the owner: signing"}) {
		t.Errorf("C %v, E %v %v, F %v", got["C"].BlockedBy, got["E"].BlockedBy, got["E"].Unresolved, got["F"].Unresolved)
	}
}

func TestASnapshotKeepsTheOpenItemsFirstWhenItIsCut(t *testing.T) {
	var snap snapshot
	for i := range protocol.MaxWorkItems + 10 {
		state := protocol.WorkDone
		if i%2 == 0 {
			state = protocol.WorkTodo
		}
		snap.add(protocol.WorkItem{ID: "I" + itoa(i), Title: "t", State: state, StateLabel: state, ClosedAt: int64(i)}, nil)
	}
	frame := snap.frame(1)
	if len(frame.Items) != protocol.MaxWorkItems || frame.Dropped != 10 {
		t.Fatalf("kept %d, dropped %d", len(frame.Items), frame.Dropped)
	}
	open := 0
	for _, it := range frame.Items {
		if it.State == protocol.WorkTodo {
			open++
		}
	}
	if open != (protocol.MaxWorkItems+10+1)/2 {
		t.Errorf("open items kept = %d", open)
	}
	if err := frame.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(frame.States) != 2 {
		t.Errorf("states seen = %+v", frame.States)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	s := ""
	for ; i > 0; i /= 10 {
		s = string(rune('0'+i%10)) + s
	}
	return s
}

// A task file's front matter gives the item's estimate when it is a number from 0 to 10000 (work.md, "One file per
// item"); anything else gives none.
func TestFrontMatterGivesTheEstimate(t *testing.T) {
	for text, want := range map[string]float64{
		"---\nstatus: todo\nestimate: 3\n---\n# Title\n":   3,
		"---\nstatus: todo\nestimate: 0.5\n---\n# Title\n": 0.5,
		"+++\nstatus = \"todo\"\nestimate = 8\n+++\n":      8,
	} {
		r := parseRecord("x.md", []byte(text), fileStates)
		if r.item.Estimate == nil || *r.item.Estimate != want {
			t.Errorf("%q: estimate %v, want %v", text, r.item.Estimate, want)
		}
	}
	for _, text := range []string{"---\nstatus: todo\nestimate: large\n---\n", "---\nstatus: todo\nestimate: -1\n---\n",
		"---\nstatus: todo\nestimate: 20000\n---\n", "---\nstatus: todo\n---\n"} {
		if r := parseRecord("x.md", []byte(text), fileStates); r.item.Estimate != nil {
			t.Errorf("%q: estimate %v, want none", text, *r.item.Estimate)
		}
	}
}
