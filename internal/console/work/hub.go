package work

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// View is what a Work view's stream sends (work.md, "Owner routes").
type View struct {
	AtMs              int64                    `json:"at_ms"`
	Items             []ItemView               `json:"items"`
	Dropped           int                      `json:"dropped"`
	DroppedLowerBound bool                     `json:"dropped_lower_bound,omitempty"`
	States            []protocol.WorkStateSeen `json:"states"`
	SessionsFree      []SessionOnItem          `json:"sessions_free"`
	Error             *ViewError               `json:"error"`
	Machine           *ViewMachine             `json:"machine"`
	Tracker           ViewTracker              `json:"tracker"`
	// Reading says a read is under way and no snapshot came yet.
	Reading bool `json:"reading"`
	// Streams are the project.s streams in order, StreamProposals the tracker projects no stream claims (Make a
	// stream), and StreamsFromTracker the project.s setting (work.md, "Streams").
	Streams            []ViewStream     `json:"streams"`
	StreamProposals    []StreamProposal `json:"stream_proposals"`
	StreamsFromTracker string           `json:"streams_from_tracker"`
}

// ViewError is the last failed read.
type ViewError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	AtMs    int64  `json:"at_ms"`
}

// ViewMachine is the tracker machine.
type ViewMachine struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

// ViewTracker is the tracker as the header shows it.
type ViewTracker struct {
	Kind           string          `json:"kind"`
	Ref            string          `json:"ref"`
	Config         json.RawMessage `json:"config"`
	MachineDefault bool            `json:"machine_default"`
}

// hub is one project's Work view: the viewers, the relay that reads its tracker while any viewer is there, the
// last snapshot and error, and the project's sessions.
type hub struct {
	m         *Module
	projectID string

	mu        sync.Mutex
	viewers   int
	idle      *time.Timer
	closed    bool
	subs      map[chan []byte]struct{}
	target    target
	rel       *relay
	snapshot  *protocol.WorkSnapshot
	lastErr   *ViewError
	reading   bool
	sessions  []store.Session
	requests  []store.Request
	readAt    time.Time
	names     map[string]string
	pending   map[string]chan protocol.Frame
	nextReq   int
	lastHints string
	last      []byte
	retry     *time.Timer
	statusNow string
	streams   streamSet
}

// acquire returns the project's hub with a viewer counted on it, made when there is none.
func (m *Module) acquire(ctx context.Context, p store.Project) (*hub, error) {
	t, err := m.resolve(ctx, p, store.ProjectUpdate{})
	if err != nil {
		return nil, err
	}
	return m.acquireTarget(ctx, p.ID, t)
}

// acquireTarget shares only hubs whose first session read succeeded.
func (m *Module) acquireTarget(ctx context.Context, projectID string, t target) (*hub, error) {
	m.mu.Lock()
	h, ok := m.hubs[projectID]
	if ok && h.join() {
		m.mu.Unlock()
		h.retarget(ctx, t)
		return h, nil
	}
	m.mu.Unlock()
	h = &hub{m: m, projectID: projectID, viewers: 1, subs: map[chan []byte]struct{}{}, pending: map[string]chan protocol.Frame{}, target: t}
	if err := h.loadSessions(ctx); err != nil {
		return nil, err
	}
	// Another subscriber may have finished its initial read while this one
	// loaded. Reuse that hub without starting a second relay.
	m.mu.Lock()
	if shared, ok := m.hubs[projectID]; ok && shared.join() {
		m.mu.Unlock()
		shared.retarget(ctx, t)
		return shared, nil
	}
	m.hubs[projectID] = h
	m.mu.Unlock()
	h.start(ctx)
	return h, nil
}

func (h *hub) join() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false
	}
	h.viewers++
	if h.idle != nil {
		h.idle.Stop()
		h.idle = nil
	}
	return true
}

// release counts a viewer out; the last one starts the idle close.
func (h *hub) release() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.viewers--
	if h.viewers > 0 || h.closed {
		return
	}
	h.idle = time.AfterFunc(h.m.opts.idleClose, h.close)
}

// close ends the hub and its relay.
func (h *hub) close() {
	h.mu.Lock()
	if h.closed || h.viewers > 0 {
		h.mu.Unlock()
		return
	}
	h.closed = true
	rel := h.rel
	if h.retry != nil {
		h.retry.Stop()
	}
	for ch := range h.subs {
		close(ch)
	}
	h.subs = map[chan []byte]struct{}{}
	h.mu.Unlock()
	h.m.mu.Lock()
	if h.m.hubs[h.projectID] == h {
		delete(h.m.hubs, h.projectID)
	}
	h.m.mu.Unlock()
	if rel != nil {
		rel.finish("nobody looks")
	}
}

// retarget restarts the relay when the project's tracker or machine changed since the hub started.
func (h *hub) retarget(ctx context.Context, t target) {
	h.mu.Lock()
	if h.target.same(t) {
		h.mu.Unlock()
		return
	}
	h.target, h.snapshot, h.lastErr = t, nil, nil
	rel := h.rel
	h.rel = nil
	h.mu.Unlock()
	if rel != nil {
		rel.finish("the tracker changed")
	}
	h.start(ctx)
}

// start asks for the relay of a readable target, and reads its frames in the background.
func (h *hub) start(ctx context.Context) {
	h.mu.Lock()
	t := h.target
	if h.closed || h.rel != nil {
		h.mu.Unlock()
		return
	}
	if !t.readable() {
		if t.err != nil {
			h.lastErr = &ViewError{Code: t.err.Code(), Message: t.err.Detail.Message, AtMs: h.m.st.Now().UnixMilli()}
		}
		h.mu.Unlock()
		h.broadcast()
		return
	}
	rel, err := h.m.reserve(t, h.projectID, false)
	if err != nil {
		h.lastErr = &ViewError{Code: protocol.CodeTooManyRelays, Message: err.Error(), AtMs: h.m.st.Now().UnixMilli()}
		h.mu.Unlock()
		h.broadcast()
		h.later()
		return
	}
	h.rel, h.reading, h.lastHints = rel, true, ""
	if h.retry != nil {
		h.retry.Stop()
		h.retry = nil
	}
	h.mu.Unlock()
	h.broadcast()
	if err := h.m.poke(context.WithoutCancel(ctx), t.machine.ID); err != nil {
		rel.finish("the relay could not be requested")
	}
	go h.run(rel, t)
}

// later tries the relay again after the idle interval, while viewers remain.
func (h *hub) later() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.retry = time.AfterFunc(h.m.opts.idleClose, func() { h.start(context.Background()) })
}

// run waits for atcd to open the relay and reads its frames until it ends.
func (h *hub) run(rel *relay, t target) {
	if !rel.waitOpen(context.Background()) {
		h.fail(rel, protocol.CodeMachineUnreachable, t.machine.Name+" did not open the relay: is its atcd running?")
		return
	}
	timedOut := rel.read(h.m.opts.readWait, func(f protocol.Frame) bool {
		switch f := f.(type) {
		case protocol.WorkSnapshot:
			h.mu.Lock()
			h.snapshot, h.lastErr, h.reading = &f, nil, false
			h.mu.Unlock()
			h.createStreams(context.Background())
			h.recordSummary(context.Background())
			h.broadcast()
			h.updateBranches(context.Background())
		case protocol.ErrorFrame:
			if f.ReqID != "" {
				h.answer(f.ReqID, f)
				return false
			}
			h.mu.Lock()
			h.lastErr, h.reading = &ViewError{Code: f.Code, Message: f.Message, AtMs: h.m.st.Now().UnixMilli()}, false
			h.mu.Unlock()
			h.m.summaries.record(context.Background(), h.projectID, t.machine.ID, nil, &f, streamSet{})
			h.broadcast()
		case protocol.ItemResult:
			h.answer(f.ReqID, f)
		case protocol.Exit:
			return true
		}
		return false
	})
	if timedOut {
		h.fail(rel, protocol.CodeMachineUnreachable, t.machine.Name+" did not send the tracker's first answer in time: check its atcd and try Refresh")
		return
	}
	h.fail(rel, protocol.CodeMachineUnreachable, "the relay to "+t.machine.Name+" ended")
}

// fail records that the relay ended, and tries again later while viewers remain.
func (h *hub) fail(rel *relay, code, message string) {
	h.mu.Lock()
	if h.rel != rel {
		h.mu.Unlock()
		return
	}
	h.rel, h.reading = nil, false
	closed := h.closed
	if !closed {
		h.lastErr = &ViewError{Code: code, Message: message, AtMs: h.m.st.Now().UnixMilli()}
	}
	for id, ch := range h.pending {
		ch <- protocol.NewErrorFrame(id, protocol.CodeMachineUnreachable, message)
		delete(h.pending, id)
	}
	h.mu.Unlock()
	if !closed {
		h.broadcast()
		h.later()
	}
}

// refresh asks atcd to read now, requesting a new relay after a failure.
func (h *hub) refresh(ctx context.Context) bool {
	h.mu.Lock()
	rel := h.rel
	h.mu.Unlock()
	if rel == nil {
		h.start(ctx)
		h.mu.Lock()
		requested := h.rel != nil
		h.mu.Unlock()
		return requested
	}
	if !rel.isOpen() {
		return false
	}
	frame := protocol.NewRefresh()
	frame.Branches = h.branchHints()
	return rel.send(ctx, frame) == nil
}

// item reads one item through the relay.
func (h *hub) item(ctx context.Context, id string) (protocol.WorkItem, error) {
	h.mu.Lock()
	rel := h.rel
	if rel == nil || !rel.isOpen() {
		h.mu.Unlock()
		return protocol.WorkItem{}, protocol.NewError(protocol.CodeNotOpen, "the project's tracker is not being read: open its Work view")
	}
	h.nextReq++
	reqID := "i" + itoa(h.nextReq)
	ch := make(chan protocol.Frame, 1)
	h.pending[reqID] = ch
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.pending, reqID)
		h.mu.Unlock()
	}()
	if err := rel.send(ctx, protocol.NewItemRequest(reqID, id)); err != nil {
		return protocol.WorkItem{}, protocol.NewError(protocol.CodeMachineUnreachable, "the item could not be asked for")
	}
	select {
	case f := <-ch:
		switch f := f.(type) {
		case protocol.ItemResult:
			return f.Item, nil
		case protocol.ErrorFrame:
			code := f.Code
			if code != protocol.CodeNotFound && code != protocol.CodeMachineUnreachable {
				code = protocol.CodeInvalid
			}
			return protocol.WorkItem{}, protocol.NewError(code, "%s", f.Message)
		}
	case <-time.After(h.m.opts.openWait):
	case <-ctx.Done():
		return protocol.WorkItem{}, ctx.Err()
	}
	return protocol.WorkItem{}, protocol.NewError(protocol.CodeMachineUnreachable, "the tracker machine did not answer in time")
}

func (h *hub) answer(reqID string, f protocol.Frame) {
	h.mu.Lock()
	ch, ok := h.pending[reqID]
	delete(h.pending, reqID)
	h.mu.Unlock()
	if ok {
		ch <- f
	}
}

// loadSessions reads the project's sessions, requests and machine names now.
func (h *hub) loadSessions(ctx context.Context) error {
	h.mu.Lock()
	h.readAt = time.Now()
	h.mu.Unlock()
	return h.read(ctx)
}

// readAfter reads the project's sessions, requests and machine names for a change the console committed at
// changed, at most every SessionsEvery. It reads nothing when a read began at or after changed, which
// saw the change; inside SessionsEvery of the last read it reads nothing and returns how long until it may, so the
// caller reads then and the change is not left for a later one (work.md, "Sessions on an item").
func (h *hub) readAfter(ctx context.Context, changed time.Time) (time.Duration, error) {
	h.mu.Lock()
	if !h.readAt.Before(changed) {
		h.mu.Unlock()
		return 0, nil
	}
	if since := time.Since(h.readAt); since < h.m.opts.sessionsEvery {
		h.mu.Unlock()
		return h.m.opts.sessionsEvery - since, nil
	}
	h.readAt = time.Now()
	h.mu.Unlock()
	return 0, h.read(ctx)
}

// read reads the project's sessions, requests and machine names.
func (h *hub) read(ctx context.Context) error {
	since := h.m.st.Now().AddDate(0, 0, -RecentDays).UnixMilli()
	sessions, err := h.m.st.ListWorkSessions(ctx, h.projectID, since)
	if err != nil {
		return err
	}
	requests, err := h.m.st.ListItemRequests(ctx, h.projectID)
	if err != nil {
		return err
	}
	if f := h.m.opts.afterRequests; f != nil {
		f()
	}
	machines, err := h.m.st.ListMachines(ctx, true)
	if err != nil {
		return err
	}
	streams, err := h.loadStreams(ctx)
	if err != nil {
		return err
	}
	names := make(map[string]string, len(machines))
	status := ""
	h.mu.Lock()
	for _, machine := range machines {
		names[machine.ID] = machine.Name
		if machine.ID == h.target.machine.ID {
			status = machineStatus(machine)
		}
	}
	h.streams = streams
	h.sessions, h.requests, h.names, h.statusNow = sessions, requests, names, status
	h.mu.Unlock()
	h.recordSummary(ctx)
	h.updateBranches(ctx)
	return nil
}

// view builds what the viewers see now.
func (h *hub) view() View {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.target
	v := View{Error: h.lastErr, Reading: h.reading, States: []protocol.WorkStateSeen{},
		Tracker: ViewTracker{Kind: t.kind, Ref: t.ref, Config: orObject(t.config), MachineDefault: t.isDefault}}
	if t.machine.ID != "" {
		status := h.statusNow
		if status == "" {
			status = machineStatus(t.machine)
		}
		v.Machine = &ViewMachine{ID: t.machine.ID, Name: t.machine.Name, Status: status}
	}
	var items []protocol.WorkItem
	switch {
	case h.snapshot != nil:
		v.AtMs, v.Dropped, v.States = h.snapshot.AtMs, h.snapshot.Dropped, h.snapshot.States
		v.DroppedLowerBound = h.snapshot.DroppedLowerBound
		items = h.snapshot.Items
	case !protocol.ReadableTracker(t.kind):
		v.AtMs = h.m.st.Now().UnixMilli()
		items = reportedItems(h.sessions)
	}
	v.Items, v.SessionsFree = join(items, h.sessions, h.names)
	attachRequests(v.Items, h.requests)
	v.StreamProposals, v.Streams, v.StreamsFromTracker = h.streams.assign(v.Items), h.streams.views(), h.streams.fromTracker
	return v
}

// broadcast sends the view to every viewer when it changed.
func (h *hub) broadcast() {
	data, err := json.Marshal(h.view())
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if string(data) == string(h.last) {
		return
	}
	h.last = data
	for ch := range h.subs {
		select {
		case ch <- data:
		default: // a slow viewer loses the older view, never the newest: the next one replaces it
			select {
			case <-ch:
			default:
			}
			ch <- data
		}
	}
}

// subscribe gives a viewer the current view at once and every change after.
func (h *hub) subscribe() (chan []byte, func()) {
	ch := make(chan []byte, 1)
	data, _ := json.Marshal(h.view())
	h.mu.Lock()
	h.last = data
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	ch <- data
	return ch, func() {
		h.mu.Lock()
		if _, ok := h.subs[ch]; ok {
			delete(h.subs, ch)
			close(ch)
		}
		h.mu.Unlock()
	}
}

// reportedItems are the items of a project with no tracker: what its sessions named with atc_progress or at their
// launch, each in the state its newest session reported.
func reportedItems(sessions []store.Session) []protocol.WorkItem {
	byID := map[string]*protocol.WorkItem{}
	var order []string
	for _, s := range sessions {
		id := deref(s.IssueRef)
		if id == "" {
			continue
		}
		state := deref(s.WorkState)
		if state == "" {
			state = protocol.WorkInProgress
		}
		if it, ok := byID[id]; ok {
			if deref(s.WorkAt) > it.UpdatedAt {
				it.State, it.StateLabel, it.UpdatedAt = state, "reported "+state, deref(s.WorkAt)
			}
			continue
		}
		byID[id] = &protocol.WorkItem{ID: id, Title: id, State: state, StateLabel: "reported " + state, UpdatedAt: deref(s.WorkAt)}
		order = append(order, id)
	}
	sort.Strings(order)
	out := make([]protocol.WorkItem, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	return out
}

func orObject(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(`{}`)
	}
	return raw
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for ; n > 0; n /= 10 {
		s = string(rune('0'+n%10)) + s
	}
	return s
}

// machineStatus is how the header names the tracker machine's state.
func machineStatus(m store.Machine) string {
	switch {
	case m.Revoked():
		return "revoked"
	case m.Reachable:
		return "online"
	}
	return "offline"
}

// branchHints reuses the view's join and session batch; it adds no per-item queries.
func (h *hub) branchHints() []protocol.WorkBranch {
	h.mu.Lock()
	defer h.mu.Unlock()
	hints := []protocol.WorkBranch{}
	if h.snapshot == nil {
		return hints
	}
	views, _ := join(h.snapshot.Items, h.sessions, h.names)
	byLane := map[string]store.Session{}
	for _, s := range h.sessions {
		byLane[s.LaneID] = s
	}
	for _, item := range views {
		var newest store.Session
		found := false
		for _, joined := range item.Sessions {
			s := byLane[joined.LaneID]
			if deref(s.Branch) == "" {
				continue
			}
			if !found || deref(s.WorkAt) > deref(newest.WorkAt) || deref(s.WorkAt) == deref(newest.WorkAt) && (s.CreatedAt > newest.CreatedAt || s.CreatedAt == newest.CreatedAt && s.LaneID > newest.LaneID) {
				newest, found = s, true
			}
		}
		if !found {
			continue
		}
		var launch protocol.LaunchItem
		_ = json.Unmarshal(newest.LaunchSpec, &launch)
		hint := protocol.WorkBranch{ItemID: item.ID, Branch: deref(newest.Branch), Repository: launch.Project.Repository}
		if hint.Validate() == nil {
			hints = append(hints, hint)
		}
		if len(hints) == protocol.MaxWorkItems {
			break
		}
	}
	return hints
}

// updateBranches sends only changed hints, avoiding snapshot/refresh feedback loops.
func (h *hub) updateBranches(ctx context.Context) {
	hints := h.branchHints()
	raw, _ := json.Marshal(hints)
	h.mu.Lock()
	rel := h.rel
	if rel == nil || !rel.isOpen() || string(raw) == h.lastHints {
		h.mu.Unlock()
		return
	}
	h.lastHints = string(raw)
	h.mu.Unlock()
	frame := protocol.NewRefresh()
	frame.Branches = hints
	if err := rel.send(ctx, frame); err != nil {
		h.mu.Lock()
		h.lastHints = ""
		h.mu.Unlock()
	}
}

// recordSummary reuses the retained snapshot when stream assignments change.
func (h *hub) recordSummary(ctx context.Context) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.snapshot != nil {
		var failed *protocol.ErrorFrame
		if h.lastErr != nil {
			failed = &protocol.ErrorFrame{Code: h.lastErr.Code}
		}
		h.m.summaries.record(ctx, h.projectID, h.target.machine.ID, h.snapshot, failed, h.streams)
	}
}
