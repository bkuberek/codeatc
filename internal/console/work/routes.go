package work

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// keepaliveEvery is the silence after which the stream writes a comment.
const keepaliveEvery = 15 * time.Second

// stream is `GET /v1/projects/{project}/work/stream`: server-sent snapshot events of the project's Work view, while
// the viewer stays. It holds the project's work relay open, and reads the project's sessions again when the console
// changes something, at most every SessionsEvery.
func (m *Module) stream(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	ctx := r.Context()
	// The stream holds one wake from before its first read, and takes the next as it consumes one, before reading:
	// a poke that lands while a read is running closes the held wake, and causes one more read after it.
	wake := m.routes.Hub().Wait()
	p, err := m.project(ctx, r.PathValue("project"))
	if err != nil {
		return err
	}
	h, err := m.acquire(ctx, p)
	if err != nil {
		return err
	}
	defer h.release()
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	head := w.Header()
	head.Set("Content-Type", "text/event-stream")
	head.Set("Cache-Control", "no-store")
	head.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	write := func(s string) bool {
		if _, err := w.Write([]byte(s)); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !write(": open\n\n") {
		return nil
	}
	views, unsubscribe := h.subscribe()
	defer unsubscribe()
	keepalive := time.NewTicker(keepaliveEvery)
	defer keepalive.Stop()
	updatedAt := p.UpdatedAt
	// A change inside SessionsEvery of the last read is read when the interval ends: due is the time of the
	// earliest such change, and later holds the timer that reads it.
	var due time.Time
	later := time.NewTimer(time.Hour)
	later.Stop()
	defer later.Stop()
	readFor := func(changed time.Time) error {
		wait, err := h.readAfter(ctx, changed)
		switch {
		case wait > 0 && due.IsZero():
			due = changed
			later.Reset(wait)
		case wait == 0 && err == nil && !due.IsZero():
			due = time.Time{}
			later.Stop()
		}
		return err
	}
	for {
		select {
		case data, ok := <-views:
			if !ok || !write("event: snapshot\ndata: "+string(data)+"\n\n") {
				return nil
			}
		case <-later.C:
			changed := due
			due = time.Time{}
			if readFor(changed) == nil {
				h.broadcast()
			}
		case <-wake:
			wake = m.routes.Hub().Wait()
			if err := readFor(time.Now()); err != nil {
				continue
			}
			if p, err := m.st.GetProject(ctx, h.projectID); err == nil && p.UpdatedAt != updatedAt {
				updatedAt = p.UpdatedAt
				// A change of the project.s streams or settings: read them now, not at the next unthrottled wake.
				_ = h.loadSessions(ctx)
				if t, err := m.resolve(ctx, p, store.ProjectUpdate{}); err == nil {
					h.retarget(ctx, t)
				}
			}
			h.broadcast()
		case <-keepalive.C:
			if !write(": keepalive\n\n") {
				return nil
			}
		case <-ctx.Done():
			return nil
		case <-m.routes.Closing():
			return nil
		}
	}
}

// openHub is the project's hub while a viewer holds it, or nil.
func (m *Module) openHub(ctx context.Context, ref string) (*hub, error) {
	p, err := m.project(ctx, ref)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hubs[p.ID], nil
}

// refresh is `POST /v1/projects/{project}/work/refresh`.
func (m *Module) refresh(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	h, err := m.openHub(r.Context(), r.PathValue("project"))
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]bool{"refreshed": h != nil && h.refresh(r.Context())})
	return nil
}

// item is `GET /v1/projects/{project}/work/items/{item}`: one item with its body, read through the open relay.
func (m *Module) item(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	ctx := r.Context()
	id := r.PathValue("item")
	if len(id) == 0 || len(id) > 256 || id[0] == '-' {
		return protocol.NewError(protocol.CodeNotFound, "no such item")
	}
	h, err := m.openHub(ctx, r.PathValue("project"))
	if err != nil {
		return err
	}
	if h == nil {
		return protocol.NewError(protocol.CodeNotOpen, "the project's tracker is not being read: open its Work view")
	}
	item, err := h.item(ctx, id)
	if err != nil {
		return err
	}
	if err := item.Validate(); err != nil {
		return protocol.NewError(protocol.CodeInvalid, "%s", err)
	}
	h.mu.Lock()
	sessions, names, requests := h.sessions, h.names, h.requests
	h.mu.Unlock()
	views, _ := join([]protocol.WorkItem{item}, sessions, names)
	attachRequests(views, requests)
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"item": views[0]})
	return nil
}

// testBody is Test connection's: the dialog's tracker settings, unsaved.
type testBody struct {
	TrackerKind      string          `json:"tracker_kind"`
	TrackerRef       string          `json:"tracker_ref"`
	TrackerConfig    json.RawMessage `json:"tracker_config"`
	TrackerMachineID string          `json:"tracker_machine_id"`
}

// TestResult is what Test connection answers.
type TestResult struct {
	OK                bool                     `json:"ok"`
	Counts            map[string]int           `json:"counts,omitempty"`
	Total             int                      `json:"total"`
	Dropped           int                      `json:"dropped"`
	DroppedLowerBound bool                     `json:"dropped_lower_bound,omitempty"`
	Samples           []protocol.WorkItem      `json:"samples,omitempty"`
	States            []protocol.WorkStateSeen `json:"states,omitempty"`
	Machine           string                   `json:"machine,omitempty"`
	Error             *ViewError               `json:"error,omitempty"`
}

// test is `POST /v1/projects/{project}/work/test`: one read of the settings the dialog holds, on their machine.
func (m *Module) test(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	ctx := r.Context()
	p, err := m.project(ctx, r.PathValue("project"))
	if err != nil {
		return err
	}
	var body testBody
	if err := protocol.DecodeBody(w, r, &body); err != nil {
		return err
	}
	ref := body.TrackerRef
	if body.TrackerKind == protocol.TrackerBeads && ref == "" {
		ref = protocol.BeadsOwnDatabase
	}
	if _, err := protocol.ValidateTracker(body.TrackerKind, ref, body.TrackerConfig); err != nil {
		return protocol.Invalid("%s", err)
	}
	if !protocol.ReadableTracker(body.TrackerKind) {
		return protocol.Invalid("tracker none has nothing to test")
	}
	if body.TrackerMachineID != "" {
		if machine, err := m.st.GetMachine(ctx, body.TrackerMachineID); err != nil || machine.Revoked() {
			return protocol.Invalid("tracker_machine_id names no machine that is not revoked")
		}
	}
	t, err := m.resolve(ctx, p, store.ProjectUpdate{TrackerKind: &body.TrackerKind, TrackerRef: &ref, TrackerConfig: &body.TrackerConfig, TrackerMachineID: &body.TrackerMachineID})
	if err != nil {
		return err
	}
	out := TestResult{Machine: t.machine.Name}
	if t.err != nil {
		out.Error = &ViewError{Code: t.err.Code(), Message: t.err.Detail.Message}
		protocol.WriteJSON(w, http.StatusOK, out)
		return nil
	}
	snap, failed, err := m.once(ctx, t, p.ID)
	switch {
	case err != nil:
		var pe *protocol.Error
		if !errors.As(err, &pe) {
			return err
		}
		out.Error = &ViewError{Code: pe.Code(), Message: pe.Detail.Message}
	case failed != nil:
		out.Error = &ViewError{Code: failed.Code, Message: failed.Message}
	default:
		s := summarize(snap, streamSet{})
		out.OK, out.Counts, out.Total, out.Dropped, out.States = true, s.Counts, s.Total, s.Dropped, snap.States
		out.DroppedLowerBound = snap.DroppedLowerBound
		out.Samples = snap.Items[:min(3, len(snap.Items))]
	}
	protocol.WriteJSON(w, http.StatusOK, out)
	return nil
}

// listSummaries is `GET /v1/work/summaries`.
func (m *Module) listSummaries(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	rows, err := m.summaries.list(r.Context())
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"summaries": rows})
	return nil
}

// refreshSummaries is `POST /v1/work/summaries/refresh`: one once read per project with a readable tracker, at most
// MaxWorkRelays at a time, in the background.
func (m *Module) refreshSummaries(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	count, err := m.startSummaryRefresh(r.Context(), false)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusAccepted, map[string]int{"projects": count})
	return nil
}

func (m *Module) startSummaryRefresh(ctx context.Context, scheduled bool) (int, error) {
	if !m.refreshing.CompareAndSwap(false, true) {
		return 0, nil
	}
	handedOff := false
	defer func() {
		if !handedOff {
			m.refreshing.Store(false)
		}
	}()
	projects, err := m.st.ListProjects(ctx, false)
	if err != nil {
		return 0, err
	}
	var targets []struct {
		t  target
		id string
	}
	for _, p := range projects {
		if !protocol.ReadableTracker(p.TrackerKind) {
			continue
		}
		t, err := m.resolve(ctx, p, store.ProjectUpdate{})
		if err != nil {
			return 0, err
		}
		if t.err != nil {
			code := t.err.Code()
			m.summaries.record(ctx, p.ID, t.machine.ID, nil, &protocol.ErrorFrame{Code: code, Message: t.err.Detail.Message}, streamSet{})
			continue
		}
		targets = append(targets, struct {
			t  target
			id string
		}{t, p.ID})
	}
	handedOff = true
	m.routes.Go(func(ctx context.Context) {
		defer func() {
			m.refreshing.Store(false)
			if m.opts.afterSummaryRefresh != nil {
				m.opts.afterSummaryRefresh()
			}
		}()
		slots := make(chan struct{}, MaxWorkRelays)
		var wg sync.WaitGroup
		for _, x := range targets {
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				wg.Wait()
				return
			}
			if scheduled && !m.summaryReadsAllowed(ctx) {
				<-slots
				break
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-slots }()
				if _, _, err := m.summaryOnce(ctx, x.t, x.id, scheduled); err != nil {
					m.log.Debug("a work summary could not be read", "project", x.id, "error", err)
				}
			}()
		}
		wg.Wait()
	})
	return len(targets), nil
}
