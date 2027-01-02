package work

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// ViewStream is a stream of the project as the Work view groups by it (work.md, "Streams"): its order, slug, name
// and scope.
type ViewStream struct {
	Slug      string `json:"slug"`
	Name      string `json:"name"`
	ScopeKind string `json:"scope_kind"`
	ScopeRef  string `json:"scope_ref,omitempty"`
	// Unmatched says the stream's scope matches no item while the tracker is what it is: a tracker project stream
	// of a project that no longer reads Linear.
	Unmatched bool `json:"unmatched,omitempty"`
}

// StreamProposal is a tracker project among the snapshot's items that no stream claims: Make a stream.
type StreamProposal struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// streamSet is what the hub knows of the project's streams: the streams in order, and the project's setting.
type streamSet struct {
	streams     []store.Stream
	fromTracker string
	skip        []string
	trackerKind string
}

// matches says whether a stream's scope claims an item: its tracker project, or one of its labels ignoring case.
func (ss streamSet) matches(s store.Stream, it protocol.WorkItem) bool {
	ref := deref(s.ScopeRef)
	switch s.ScopeKind {
	case protocol.StreamScopeTrackerProject:
		return ss.trackerKind == protocol.TrackerLinear && it.ProjectID != "" && strings.EqualFold(it.ProjectID, ref)
	case protocol.StreamScopeLabel:
		for _, l := range it.Labels {
			if strings.EqualFold(l, ref) {
				return true
			}
		}
	}
	return false
}

// streamOf is the slug of the first stream, by position, whose scope claims the item; "" for none.
func (ss streamSet) streamOf(it protocol.WorkItem) string {
	for _, s := range ss.streams {
		if ss.matches(s, it) {
			return s.Slug
		}
	}
	return ""
}

// views are the streams as the Work view lists them.
func (ss streamSet) views() []ViewStream {
	out := make([]ViewStream, 0, len(ss.streams))
	for _, s := range ss.streams {
		out = append(out, ViewStream{Slug: s.Slug, Name: s.Name, ScopeKind: s.ScopeKind, ScopeRef: deref(s.ScopeRef),
			Unmatched: s.ScopeKind == protocol.StreamScopeTrackerProject && ss.trackerKind != protocol.TrackerLinear})
	}
	return out
}

// unclaimed are the tracker projects among the items that no stream claims, with their item counts, by name.
func unclaimed(items []ItemView) []StreamProposal {
	byID := map[string]*StreamProposal{}
	for _, it := range items {
		if it.Stream != "" || it.ProjectID == "" {
			continue
		}
		id := strings.ToLower(it.ProjectID)
		p, ok := byID[id]
		if !ok {
			p = &StreamProposal{ID: id, Name: it.ProjectName}
			byID[id] = p
		}
		p.Count++
	}
	out := make([]StreamProposal, 0, len(byID))
	for _, p := range byID {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// assignStreams gives each item its stream and answers the proposals: the unclaimed tracker projects not in
// stream_skip, which the owner dismissed or whose stream the owner removed. With create, only those create leaves
// alone (past the limit of streams) are proposed. A tracker other than Linear has no tracker projects and so no
// proposal.
func (ss streamSet) assign(items []ItemView) []StreamProposal {
	for i := range items {
		items[i].Stream = ss.streamOf(items[i].WorkItem)
	}
	if ss.trackerKind != protocol.TrackerLinear {
		return []StreamProposal{}
	}
	out := []StreamProposal{}
	room := protocol.MaxStreams - len(ss.streams)
	for _, p := range unclaimed(items) {
		if contains(ss.skip, p.ID) {
			continue
		}
		if ss.fromTracker == protocol.StreamsCreate && room > 0 {
			room--
			continue
		}
		out = append(out, p)
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// loadStreams reads the project's streams and its stream settings: one read of each, with the sessions.
func (h *hub) loadStreams(ctx context.Context) (streamSet, error) {
	return loadStreamSet(ctx, h.m.st, h.projectID)
}

// loadStreamSet reads a project's streams and its stream settings: one read of each.
func loadStreamSet(ctx context.Context, st *store.Store, projectID string) (streamSet, error) {
	p, err := st.GetProject(ctx, projectID)
	if errors.Is(err, store.ErrNotFound) {
		return streamSet{}, nil // a project gone since the view opened has no streams
	}
	if err != nil {
		return streamSet{}, err
	}
	streams, err := st.ListStreams(ctx, projectID)
	if err != nil {
		return streamSet{}, err
	}
	return streamSet{streams: streams, fromTracker: p.StreamsFromTracker, skip: p.StreamSkip, trackerKind: p.TrackerKind}, nil
}

// createStreams makes a stream of each tracker project the snapshot's items name that no stream claims, when the
// project's streams_from_tracker is create, and reads the streams again when it made any. The store decides, in one
// transaction, what to leave alone.
func (h *hub) createStreams(ctx context.Context) {
	h.mu.Lock()
	ss := h.streams
	var items []ItemView
	if h.snapshot != nil && ss.fromTracker == protocol.StreamsCreate && ss.trackerKind == protocol.TrackerLinear {
		items = make([]ItemView, 0, len(h.snapshot.Items))
		for _, it := range h.snapshot.Items {
			items = append(items, ItemView{WorkItem: it})
		}
	}
	h.mu.Unlock()
	if len(items) == 0 {
		return
	}
	for i := range items {
		items[i].Stream = ss.streamOf(items[i].WorkItem)
	}
	var wanted []store.TrackerProject
	for _, p := range unclaimed(items) {
		if !contains(ss.skip, p.ID) {
			wanted = append(wanted, store.TrackerProject{ID: p.ID, Name: p.Name})
		}
	}
	if len(wanted) == 0 || len(ss.streams) >= protocol.MaxStreams {
		return
	}
	made, err := h.m.st.CreateTrackerStreams(ctx, h.projectID, wanted)
	if err != nil {
		h.m.log.Warn("work: create streams from the tracker", "project", h.projectID, "err", err)
		return
	}
	if len(made) == 0 {
		return
	}
	if fresh, err := h.loadStreams(ctx); err == nil {
		h.mu.Lock()
		h.streams = fresh
		h.mu.Unlock()
		h.recordSummary(ctx)
	}
	h.broadcast()
}
