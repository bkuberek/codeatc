package work

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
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
	m := &Module{st: st, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	h := &hub{m: m, projectID: p.ID, subs: map[chan []byte]struct{}{}}
	if h.streams, err = h.loadStreams(ctx); err != nil {
		t.Fatal(err)
	}
	h.snapshot = &protocol.WorkSnapshot{Items: []protocol.WorkItem{
		{ID: "ENG-1", ProjectID: billingID, ProjectName: "Billing"}, {ID: "ENG-2", ProjectID: billingID, ProjectName: "Billing"},
		{ID: "ENG-3", ProjectID: searchID, ProjectName: "Search"}, {ID: "ENG-4"},
	}}
	h.createStreams(ctx)
	streams, err := st.ListStreams(ctx, p.ID)
	if err != nil || len(streams) != 2 || streams[0].Slug != "billing" || streams[1].Slug != "search" {
		t.Fatalf("streams = %+v, %v", streams, err)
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
}
