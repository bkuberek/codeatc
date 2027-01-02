package work

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// Invented Linear project UUIDs.
const (
	billingID = "0b6f3c1e-1111-4a2b-9c3d-000000000001"
	searchID  = "0b6f3c1e-2222-4a2b-9c3d-000000000002"
	onboardID = "0b6f3c1e-3333-4a2b-9c3d-000000000003"
)

func items(list ...protocol.WorkItem) []ItemView {
	out := make([]ItemView, 0, len(list))
	for _, it := range list {
		out = append(out, ItemView{WorkItem: it})
	}
	return out
}

func ref(s string) *string { return &s }

func TestTheFirstStreamWhoseScopeMatchesHasTheItem(t *testing.T) {
	ss := streamSet{trackerKind: protocol.TrackerLinear, fromTracker: protocol.StreamsPropose, streams: []store.Stream{
		{Slug: "billing", ScopeKind: protocol.StreamScopeTrackerProject, ScopeRef: ref(billingID)},
		{Slug: "urgent", ScopeKind: protocol.StreamScopeLabel, ScopeRef: ref("Urgent")},
		{Slug: "search-label", ScopeKind: protocol.StreamScopeLabel, ScopeRef: ref("search")},
		{Slug: "web", ScopeKind: protocol.StreamScopeNone, Paths: []string{"services/web/"}},
	}}
	views := items(
		protocol.WorkItem{ID: "ENG-1", ProjectID: "0B6F3C1E-1111-4A2B-9C3D-000000000001", ProjectName: "Billing", Labels: []string{"urgent"}},
		protocol.WorkItem{ID: "ENG-2", ProjectID: searchID, ProjectName: "Search", Labels: []string{"search", "URGENT"}},
		protocol.WorkItem{ID: "ENG-3", ProjectID: searchID, ProjectName: "Search"},
		protocol.WorkItem{ID: "ENG-4", ProjectID: onboardID, ProjectName: "Onboarding"},
		protocol.WorkItem{ID: "ENG-5"},
	)
	proposals := ss.assign(views)
	want := []string{"billing", "urgent", "", "", ""}
	for i, v := range views {
		if v.Stream != want[i] {
			t.Fatalf("%s stream = %q, want %q", v.ID, v.Stream, want[i])
		}
	}
	// ENG-2 went to a label stream, so Search counts one item: ENG-3.
	if len(proposals) != 2 || proposals[0].Name != "Onboarding" || proposals[0].Count != 1 || proposals[1].ID != searchID || proposals[1].Count != 1 {
		t.Fatalf("proposals = %+v", proposals)
	}

	// A project that no longer reads Linear: the tracker project stream matches nothing, and nothing is proposed.
	ss.trackerKind = protocol.TrackerGitHub
	views = items(protocol.WorkItem{ID: "#1", ProjectID: billingID}, protocol.WorkItem{ID: "#2", Labels: []string{"Search"}})
	if proposals := ss.assign(views); len(proposals) != 0 || views[0].Stream != "" || views[1].Stream != "search-label" {
		t.Fatalf("github: %+v, %+v", views, proposals)
	}
	if v := ss.views(); !v[0].Unmatched || v[1].Unmatched {
		t.Fatalf("views = %+v", v)
	}
}

// A Linear project in stream_skip, dismissed or whose stream the owner removed, is never proposed; with create, the
// others are proposed only past the limit of streams.
func TestTheSkipListSilencesProposals(t *testing.T) {
	views := func() []ItemView {
		return items(protocol.WorkItem{ID: "ENG-1", ProjectID: billingID, ProjectName: "Billing"}, protocol.WorkItem{ID: "ENG-2", ProjectID: searchID, ProjectName: "Search"})
	}
	ss := streamSet{trackerKind: protocol.TrackerLinear, fromTracker: protocol.StreamsPropose, skip: []string{searchID}}
	if proposals := ss.assign(views()); len(proposals) != 1 || proposals[0].ID != billingID {
		t.Fatalf("propose: %+v", proposals)
	}
	ss.fromTracker = protocol.StreamsCreate
	if proposals := ss.assign(views()); len(proposals) != 0 {
		t.Fatalf("create with room: %+v", proposals)
	}
	for i := range protocol.MaxStreams {
		ss.streams = append(ss.streams, store.Stream{Slug: fmt.Sprintf("s%d", i), ScopeKind: protocol.StreamScopeLabel, ScopeRef: ref(fmt.Sprintf("l%d", i))})
	}
	if proposals := ss.assign(views()); len(proposals) != 1 || proposals[0].ID != billingID {
		t.Fatalf("create past the limit: %+v", proposals)
	}
}

func TestASnapshotMakesStreamsWhenTheProjectSaysCreate(t *testing.T) {
	st := storetest.New(t)
	ctx := t.Context()
	p, err := st.CreateProject(ctx, store.NewProject{Slug: "shop", Name: "shop",
		Repositories: []store.NewRepository{{Slug: "shop", RepoURL: "git@github.com:example/shop.git"}}}, "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	kind, config, create := protocol.TrackerLinear, json.RawMessage(`{"scope":"mine","token_file":"/home/user/linear.toml"}`), protocol.StreamsCreate
	if _, err := st.UpdateProject(ctx, p.ID, store.ProjectUpdate{TrackerKind: &kind, TrackerConfig: &config, StreamsFromTracker: &create}, "owner@example.com"); err != nil {
		t.Fatal(err)
	}
	m := &Module{st: st, summaries: &summaries{st: st}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	h := &hub{m: m, projectID: p.ID, subs: map[chan []byte]struct{}{}}
	if h.streams, err = h.loadStreams(ctx); err != nil {
		t.Fatal(err)
	}
	h.snapshot = &protocol.WorkSnapshot{Items: []protocol.WorkItem{
		{ID: "ENG-1", State: protocol.WorkTodo, ProjectID: billingID, ProjectName: "Billing"}, {ID: "ENG-2", State: protocol.WorkTodo, ProjectID: billingID, ProjectName: "Billing"},
		{ID: "ENG-3", State: protocol.WorkTodo, ProjectID: searchID, ProjectName: "Search", Labels: []string{"search"}}, {ID: "ENG-4"},
	}}
	h.createStreams(ctx)
	streams, err := st.ListStreams(ctx, p.ID)
	if err != nil || len(streams) != 2 || streams[0].Slug != "billing" || streams[1].Slug != "search" {
		t.Fatalf("streams = %+v, %v", streams, err)
	}
	row, err := st.GetProjectWork(ctx, p.ID)
	var summary Summary
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(row.Summary, &summary); err != nil || summary.Streams["billing"].Counts[protocol.WorkTodo] != 2 || summary.Streams["search"].Counts[protocol.WorkTodo] != 1 {
		t.Fatalf("automatic stream summary = %s, %v", row.Summary, err)
	}
	v := h.view()
	if len(v.Streams) != 2 || len(v.StreamProposals) != 0 || v.Items[2].Stream != "search" || v.Items[3].Stream != "" {
		t.Fatalf("view = %+v", v)
	}
	// Another snapshot of the same projects makes nothing more.
	h.createStreams(ctx)
	if again, _ := st.ListStreams(ctx, p.ID); len(again) != 2 {
		t.Fatalf("again = %+v", again)
	}
	// Keep exactly the same tracker snapshot while editing stream scopes and order.
	actor := "owner@example.com"
	kind, scope := protocol.StreamScopeLabel, "urgent"
	if _, err := st.UpdateStream(ctx, streams[0].ID, store.StreamUpdate{ScopeKind: &kind, ScopeRef: &scope}, actor); err != nil {
		t.Fatal(err)
	}
	if err := h.read(ctx); err != nil {
		t.Fatal(err)
	}
	check := func(want string, count int) {
		t.Helper()
		row, err := st.GetProjectWork(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		var got Summary
		if err := json.Unmarshal(row.Summary, &got); err != nil || got.Streams[want].Counts[protocol.WorkTodo] != count {
			t.Fatalf("summary = %s, %v", row.Summary, err)
		}
	}
	check("billing", 0)
	if _, err := st.UpdateStream(ctx, streams[0].ID, store.StreamUpdate{ScopeKind: ref(protocol.StreamScopeLabel), ScopeRef: ref("search")}, actor); err != nil {
		t.Fatal(err)
	}
	if err := h.read(ctx); err != nil {
		t.Fatal(err)
	}
	check("billing", 1)
	position := 0
	if _, err := st.UpdateStream(ctx, streams[1].ID, store.StreamUpdate{Position: &position}, actor); err != nil {
		t.Fatal(err)
	}
	if err := h.read(ctx); err != nil {
		t.Fatal(err)
	}
	check("search", 1)
	check("billing", 0)
	h.lastErr = &ViewError{Code: protocol.CodeMachineUnreachable}
	if err := st.DeleteStream(ctx, streams[1].ID, actor); err != nil {
		t.Fatal(err)
	}
	if err := h.read(ctx); err != nil {
		t.Fatal(err)
	}
	check("billing", 1)
	row, err = st.GetProjectWork(ctx, p.ID)
	if err != nil || row.ErrorCode == nil || *row.ErrorCode != protocol.CodeMachineUnreachable {
		t.Fatalf("retained error = %+v, %v", row, err)
	}
}

// A summary counts each stream's items apart, by the first stream whose scope claims them, with its ready items; an
// item no stream claims counts only in the project's counts, and a project with no stream has no streams.
func TestASummaryCountsEachStream(t *testing.T) {
	ss := streamSet{trackerKind: protocol.TrackerBeads, streams: []store.Stream{
		{Slug: "payments", ScopeKind: protocol.StreamScopeLabel, ScopeRef: ref("payments")},
		{Slug: "api", ScopeKind: protocol.StreamScopeLabel, ScopeRef: ref("API")},
		{Slug: "web", ScopeKind: protocol.StreamScopeNone, Paths: []string{"web/"}},
	}}
	snap := protocol.NewWorkSnapshot(1, []protocol.WorkItem{
		{ID: "a", State: protocol.WorkInProgress, Labels: []string{"api", "payments"}},
		{ID: "b", State: protocol.WorkTodo, Ready: true, Labels: []string{"payments"}},
		{ID: "c", State: protocol.WorkBlocked, Labels: []string{"api"}},
		{ID: "d", State: protocol.WorkTodo, Ready: true, Labels: []string{"api"}},
		{ID: "e", State: protocol.WorkDone},
	}, 0, nil)
	s := summarize(snap, ss)
	if s.Counts[protocol.WorkTodo] != 2 || s.Ready != 2 || s.Total != 5 {
		t.Fatalf("summary = %+v", s)
	}
	pay, api := s.Streams["payments"], s.Streams["api"]
	if pay.Counts[protocol.WorkInProgress] != 1 || pay.Counts[protocol.WorkTodo] != 1 || pay.Ready != 1 || len(pay.Counts) != 2 {
		t.Fatalf("payments = %+v", pay)
	}
	if api.Counts[protocol.WorkBlocked] != 1 || api.Counts[protocol.WorkTodo] != 1 || api.Ready != 1 || len(api.Counts) != 2 {
		t.Fatalf("api = %+v", api)
	}
	if _, ok := s.Streams["web"]; ok || len(s.Streams) != 2 {
		t.Fatalf("streams = %+v", s.Streams)
	}
	if none := summarize(snap, streamSet{}); none.Streams != nil {
		t.Fatalf("a project with no stream has streams: %+v", none.Streams)
	}
	raw, _ := json.Marshal(summarize(snap, streamSet{}))
	if string(raw) != canonical(raw) || json.Valid(raw) && bytesContain(raw, `"streams"`) {
		t.Fatalf("a summary with no stream = %s", raw)
	}
}

// The stored summary carries the project's streams: a read through a relay of its own (the list's Refresh) reads
// them, and a change of the streams' counts alone changes the stored row.
func TestTheStoredSummaryCountsTheStreams(t *testing.T) {
	st := storetest.New(t)
	ctx := t.Context()
	p, err := st.CreateProject(ctx, store.NewProject{Slug: "shop", Name: "shop", TrackerKind: protocol.TrackerBeads, TrackerRef: ".beads",
		Repositories: []store.NewRepository{{Slug: "shop", RepoURL: "git@github.com:example/shop.git"}}}, "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateStream(ctx, p.ID, store.NewStream{Slug: "payments", Name: "Payments", ScopeKind: protocol.StreamScopeLabel, ScopeRef: "payments"}, store.OwnerActor("owner@example.com")); err != nil {
		t.Fatal(err)
	}
	ss, err := loadStreamSet(ctx, st, p.ID)
	if err != nil || len(ss.streams) != 1 {
		t.Fatalf("streams = %+v, %v", ss, err)
	}
	sums := &summaries{st: st}
	snap := protocol.NewWorkSnapshot(1, []protocol.WorkItem{{ID: "a", State: protocol.WorkTodo, Labels: []string{"payments"}}, {ID: "b", State: protocol.WorkTodo}}, 0, nil)
	sums.record(ctx, p.ID, "machine-1", &snap, nil, ss)
	row, err := st.GetProjectWork(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got Summary
	if err := json.Unmarshal(row.Summary, &got); err != nil || got.Streams["payments"].Counts[protocol.WorkTodo] != 1 || got.Counts[protocol.WorkTodo] != 2 {
		t.Fatalf("stored = %s, %v", row.Summary, err)
	}
	// The item moves out of the stream: the project's counts are the same, the stream's are not.
	moved := protocol.NewWorkSnapshot(2, []protocol.WorkItem{{ID: "a", State: protocol.WorkTodo}, {ID: "b", State: protocol.WorkTodo}}, 0, nil)
	sums.record(ctx, p.ID, "machine-1", &moved, nil, ss)
	again, _ := st.GetProjectWork(ctx, p.ID)
	got = Summary{}
	if err := json.Unmarshal(again.Summary, &got); err != nil || len(got.Streams) != 0 {
		t.Fatalf("stored after the move = %s, %v", again.Summary, err)
	}
}

func bytesContain(b []byte, s string) bool { return strings.Contains(string(b), s) }
