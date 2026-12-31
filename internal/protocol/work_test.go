package protocol_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestTrackerReferencesByKind(t *testing.T) {
	cases := []struct {
		kind, ref string
		ok        bool
	}{
		{protocol.TrackerNone, "", true},
		{protocol.TrackerNone, "x", false},
		{protocol.TrackerBeads, ".beads", true},
		{protocol.TrackerBeads, "widget", true},
		{protocol.TrackerBeads, "-rf", false},
		{protocol.TrackerBeads, "a b", false},
		{protocol.TrackerBeads, "", false},
		{protocol.TrackerFiles, "odd/tasks/*.md", true},
		{protocol.TrackerFiles, "docs/development/ledger.md", true},
		{protocol.TrackerFiles, "/etc/passwd.md", false},
		{protocol.TrackerFiles, "../other/*.md", false},
		{protocol.TrackerFiles, "odd/../x.md", false},
		{protocol.TrackerFiles, ".git/x.md", false},
		{protocol.TrackerFiles, "odd/tasks/*.txt", false},
		{protocol.TrackerFiles, `odd\tasks\*.md`, false},
		{protocol.TrackerFiles, "odd/[.md", false},
		{protocol.TrackerFiles, "odd/x\n.md", false},
		{protocol.TrackerFiles, "", false},
		{protocol.TrackerGitHub, "example/repo", true},
		{protocol.TrackerGitHub, "orgs/example/projects/1", true},
		{protocol.TrackerGitHub, "", false},
		{protocol.TrackerGitHub, "https://github.com/example/repo", false},
	}
	for _, c := range cases {
		if err := protocol.ValidateTrackerRef(c.kind, c.ref); (err == nil) != c.ok {
			t.Errorf("ValidateTrackerRef(%q, %q) = %v, want ok %v", c.kind, c.ref, err, c.ok)
		}
	}
}

func TestTrackerConfigs(t *testing.T) {
	cases := []struct {
		kind, ref, raw string
		ok             bool
	}{
		{protocol.TrackerFiles, "odd/tasks/*.md", ``, true},
		{protocol.TrackerFiles, "odd/tasks/*.md", `null`, true},
		{protocol.TrackerFiles, "odd/tasks/*.md", `{"layout":"files","state_map":{"fix round":"in_progress"}}`, true},
		{protocol.TrackerFiles, "ledger.md", `{"layout":"table","columns":{"state":"Stage"}}`, true},
		{protocol.TrackerFiles, "odd/*.md", `{"layout":"table"}`, false},
		{protocol.TrackerFiles, "odd/*.md", `{"columns":{"state":"Stage"}}`, false},
		{protocol.TrackerFiles, "odd/*.md", `{"layout":"tree"}`, false},
		{protocol.TrackerFiles, "odd/*.md", `{"state_map":{"Fix Round":"in_progress"}}`, false},
		{protocol.TrackerFiles, "odd/*.md", `{"state_map":{"x":"unknown"}}`, false},
		{protocol.TrackerFiles, "odd/*.md", `{"state_map":{"x":"finished"}}`, false},
		{protocol.TrackerFiles, "odd/*.md", `{"other":1}`, false},
		{protocol.TrackerBeads, ".beads", `{"state_map":{"review":"in_review"}}`, true},
		{protocol.TrackerBeads, ".beads", `{"layout":"files"}`, false},
		{protocol.TrackerNone, "", `{"state_map":{"x":"done"}}`, false},
		{protocol.TrackerFiles, "ledger.md", `{"layout":"table","columns":{"state":"a|b"}}`, false},
	}
	for _, c := range cases {
		if _, err := protocol.ValidateTracker(c.kind, c.ref, json.RawMessage(c.raw)); (err == nil) != c.ok {
			t.Errorf("ValidateTracker(%q, %q, %s) = %v, want ok %v", c.kind, c.ref, c.raw, err, c.ok)
		}
	}
	big := `{"state_map":{` + strings.Repeat(`"`+strings.Repeat("a", 60)+`":"done",`, 300) + `"b":"done"}}`
	if _, err := protocol.ValidateTracker(protocol.TrackerFiles, "x.md", json.RawMessage(big)); err == nil {
		t.Error("a config over 16 KiB was accepted")
	}
}

func TestNormalizeStateWord(t *testing.T) {
	for in, want := range map[string]string{"  In_Progress ": "in progress", "fix-round": "fix round", "Won’t do": "won't do", "ON   HOLD": "on hold"} {
		if got := protocol.NormalizeStateWord(in); got != want {
			t.Errorf("NormalizeStateWord(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAWorkRelayItemNamesItsProjectAndRead(t *testing.T) {
	read := &protocol.WorkRead{Kind: protocol.TrackerFiles, Ref: "odd/tasks/*.md", CheckoutPath: "/srv/checkouts/demo"}
	good := protocol.RelayItem{RelayID: protocol.NewULID(), Kind: protocol.RelayWork, ProjectID: protocol.NewULID(), Work: read, ExpiresAt: 1}
	if err := good.Validate(); err != nil {
		t.Fatalf("a work relay: %v", err)
	}
	for name, mutate := range map[string]func(*protocol.RelayItem){
		"no project":     func(r *protocol.RelayItem) { r.ProjectID = "" },
		"no read":        func(r *protocol.RelayItem) { r.Work = nil },
		"a lane":         func(r *protocol.RelayItem) { r.LaneID = protocol.NewULID(); r.Generation = 1 },
		"a none tracker": func(r *protocol.RelayItem) { w := *read; w.Kind = protocol.TrackerNone; w.Ref = ""; r.Work = &w },
		"relative path":  func(r *protocol.RelayItem) { w := *read; w.CheckoutPath = "src/demo"; r.Work = &w },
		"unclean path": func(r *protocol.RelayItem) {
			w := *read
			w.CheckoutPath = "/srv/checkouts/../checkouts/demo"
			r.Work = &w
		},
		"bad ref":         func(r *protocol.RelayItem) { w := *read; w.Ref = "../x.md"; r.Work = &w },
		"read on a pane":  func(r *protocol.RelayItem) { r.Kind = protocol.RelayLive },
		"terminal on one": func(r *protocol.RelayItem) { r.TerminalID = protocol.NewULID() },
	} {
		item := good
		mutate(&item)
		if err := item.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestWorkFramesRoundTrip(t *testing.T) {
	p := 1
	item := protocol.WorkItem{ID: "tst-7vi", Title: "First", State: protocol.WorkInProgress, StateLabel: "in_progress", Priority: &p,
		Labels: []string{"ui"}, BlockedBy: []string{"tst-1"}, Progress: &protocol.WorkProgress{Done: 1, Total: 3}}
	snap := protocol.NewWorkSnapshot(1765690000000, []protocol.WorkItem{item}, 2, []protocol.WorkStateSeen{{Label: "in_progress", State: protocol.WorkInProgress, Count: 1}})
	data, err := protocol.EncodeFrame(snap)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := protocol.DecodeDaemonFrame(data)
	if err != nil {
		t.Fatal(err)
	}
	if got := frame.(protocol.WorkSnapshot); len(got.Items) != 1 || got.Items[0].ID != "tst-7vi" || got.Dropped != 2 {
		t.Errorf("snapshot = %+v", got)
	}
	empty, _ := protocol.EncodeFrame(protocol.NewWorkSnapshot(1, nil, 0, nil))
	if !strings.Contains(string(empty), `"items":[]`) || !strings.Contains(string(empty), `"states":[]`) {
		t.Errorf("empty snapshot = %s", empty)
	}

	withBody := item
	withBody.Body = "# body"
	if _, err := protocol.EncodeFrame(protocol.NewWorkSnapshot(1, []protocol.WorkItem{withBody}, 0, nil)); err == nil {
		t.Error("a snapshot carried a body")
	}
	if data, err = protocol.EncodeFrame(protocol.NewItemResult("r1", withBody)); err != nil {
		t.Fatal(err)
	}
	if frame, err = protocol.DecodeDaemonFrame(data); err != nil || frame.(protocol.ItemResult).Item.Body != "# body" {
		t.Errorf("item result = %v, %v", frame, err)
	}
	for _, f := range []protocol.Frame{protocol.NewRefresh(), protocol.NewItemRequest("r2", "tst-7vi")} {
		data, err := protocol.EncodeFrame(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := protocol.DecodeConsoleFrame(data); err != nil {
			t.Errorf("%s: %v", f.FrameType(), err)
		}
	}
	if _, err := protocol.EncodeFrame(protocol.NewItemRequest("r3", "--readonly=false")); err == nil {
		t.Error("an item ID that passes for a flag was accepted")
	}
	bad := item
	bad.State = "finished"
	if _, err := protocol.EncodeFrame(protocol.NewWorkSnapshot(1, []protocol.WorkItem{bad}, 0, nil)); err == nil {
		t.Error("an unknown state was accepted")
	}
}

func TestProgressBodies(t *testing.T) {
	n := func(v int) *int { return &v }
	for _, b := range []protocol.ProgressBody{{Item: "tst-1"}, {State: protocol.WorkInReview}, {Note: "PR #41 open"},
		{Done: n(0), Total: n(1)}, {Done: n(3), Total: n(7)}, {Done: n(7), Total: n(7), State: protocol.WorkDone}} {
		if err := b.Check(); err != nil {
			t.Errorf("%+v: %v", b, err)
		}
	}
	for _, b := range []protocol.ProgressBody{{}, {State: "todo"}, {Note: "two\nlines"}, {Note: "build \x00 green"}, {Note: "tab\there"}, {Note: "esc \x1b[0m"}, {Note: "bad \xff utf8"}, {Note: "a\u2028b"}, {Note: "a\u2029b"}, {Note: strings.Repeat("x", 201)}, {Item: "a\tb"},
		{Done: n(1)}, {Total: n(3)}, {Done: n(0), Total: n(0)}, {Done: n(-1), Total: n(3)}, {Done: n(4), Total: n(3)},
		{Done: n(1), Total: n(protocol.MaxProgressSteps + 1)}} {
		if err := b.Check(); err == nil {
			t.Errorf("%+v: accepted", b)
		}
	}
}

// ItemKey matches an owner request's item against an item's ID ignoring case and spacing.
func TestItemKeyIgnoresCaseAndSpacing(t *testing.T) {
	for _, pair := range [][2]string{{"Paid runs cap", "Paid-runs-cap"}, {"paid RUNS cap", "Paid-runs-cap"}, {"K1", "k1"}, {"Spot check, 12 labels", "Spot-check-12-labels"}} {
		if protocol.ItemKey(pair[0]) != protocol.ItemKey(pair[1]) {
			t.Errorf("%q and %q do not meet: %q, %q", pair[0], pair[1], protocol.ItemKey(pair[0]), protocol.ItemKey(pair[1]))
		}
	}
	if protocol.ItemKey("K1") == protocol.ItemKey("K10") || protocol.ItemIDOf("!!!") != "" {
		t.Error("distinct items met, or punctuation made an ID")
	}
}
