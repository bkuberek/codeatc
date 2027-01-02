package work

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Summary is a project's work in counts (work.md, "Owner routes"): what project_work holds. Streams are the counts of
// each stream that has an item, by slug, absent for a project with no stream (work.md, "Streams").
type Summary struct {
	Counts            map[string]int          `json:"counts"`
	Ready             int                     `json:"ready"`
	Unknown           int                     `json:"unknown"`
	Dropped           int                     `json:"dropped"`
	DroppedLowerBound bool                    `json:"dropped_lower_bound,omitempty"`
	Total             int                     `json:"total"`
	Streams           map[string]StreamCounts `json:"streams,omitempty"`
}

// StreamCounts are one stream's items in counts per category, with its ready items.
type StreamCounts struct {
	Counts map[string]int `json:"counts"`
	Ready  int            `json:"ready"`
}

// summarize counts a snapshot, and each stream's items apart: an item counts in the first stream, by position, whose
// scope claims it.
func summarize(snap protocol.WorkSnapshot, ss streamSet) Summary {
	s := Summary{Counts: map[string]int{}, Dropped: snap.Dropped, DroppedLowerBound: snap.DroppedLowerBound, Total: len(snap.Items) + snap.Dropped}
	for _, item := range snap.Items {
		s.Counts[item.State]++
		if item.Ready {
			s.Ready++
		}
		if item.State == protocol.WorkUnknown {
			s.Unknown++
		}
	}
	if len(ss.streams) == 0 {
		return s
	}
	for _, item := range snap.Items {
		slug := ss.streamOf(item)
		if slug == "" {
			continue
		}
		if s.Streams == nil {
			s.Streams = map[string]StreamCounts{}
		}
		c, ok := s.Streams[slug]
		if !ok {
			c.Counts = map[string]int{}
		}
		c.Counts[item.State]++
		if item.Ready {
			c.Ready++
		}
		s.Streams[slug] = c
	}
	return s
}

// summaries keeps the stored rows of project_work in memory after their first read, so that a snapshot whose
// summary did not change reads and writes nothing (work.md, "Database cost").
type summaries struct {
	st *store.Store

	mu     sync.Mutex
	loaded bool
	rows   map[string]store.ProjectWork
}

// canonical writes a summary the same way every time, so stored and new compare as bytes.
func canonical(raw json.RawMessage) string {
	var s Summary
	if err := json.Unmarshal(raw, &s); err != nil {
		return string(raw)
	}
	if s.Counts == nil {
		s.Counts = map[string]int{}
	}
	out, _ := json.Marshal(s)
	return string(out)
}

func (s *summaries) load(ctx context.Context) error {
	if s.loaded {
		return nil
	}
	rows, err := s.st.ListProjectWork(ctx)
	if err != nil {
		return err
	}
	s.rows = map[string]store.ProjectWork{}
	for _, r := range rows {
		r.Summary = json.RawMessage(canonical(r.Summary))
		s.rows[r.ProjectID] = r
	}
	s.loaded = true
	return nil
}

// list answers every stored summary.
func (s *summaries) list(ctx context.Context) ([]store.ProjectWork, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(ctx); err != nil {
		return nil, err
	}
	out := make([]store.ProjectWork, 0, len(s.rows))
	for _, r := range s.rows {
		out = append(out, r)
	}
	return out, nil
}

// record stores a project's summary after a read: the snapshot's counts, or the last summary with the read's error
// code. It writes only when the summary or the error code changed. ss are the project's streams, which the summary
// counts apart.
func (s *summaries) record(ctx context.Context, projectID, machineID string, snap *protocol.WorkSnapshot, failed *protocol.ErrorFrame, ss streamSet) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(ctx); err != nil {
		slog.Default().Warn("the work summaries could not be read", "error", err)
		return
	}
	cur, had := s.rows[projectID]
	next := store.ProjectWork{ProjectID: projectID, MachineID: &machineID}
	switch {
	case snap != nil:
		raw, _ := json.Marshal(summarize(*snap, ss))
		next.Summary = raw
	case had:
		next.Summary = cur.Summary
	default:
		raw, _ := json.Marshal(Summary{Counts: map[string]int{}})
		next.Summary = raw
	}
	if failed != nil {
		code := failed.Code
		next.ErrorCode = &code
	}
	if had && canonical(cur.Summary) == canonical(next.Summary) && deref(cur.ErrorCode) == deref(next.ErrorCode) {
		return
	}
	stored, wrote, err := s.st.PutProjectWork(ctx, next)
	if err != nil {
		slog.Default().Warn("a work summary could not be stored", "project", projectID, "error", err)
		return
	}
	if wrote {
		stored.Summary = json.RawMessage(canonical(next.Summary))
		s.rows[projectID] = stored
	}
}
