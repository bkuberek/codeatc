package work

import (
	"errors"
	"net/http"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// postProgress is atc_progress as atcd forwards it (work.md, "atc_progress"): a session with a lane says which item
// it is on and how it goes. It writes only a change, counts every call against the lane's hourly limit, and never
// touches the tracker.
func (m *Module) postProgress(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	ctx := r.Context()
	var req protocol.ProgressRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	if err := protocol.CheckEpochFrom(req.Epoch, req.From); err != nil {
		return err
	}
	if req.Epoch != machine.Epoch {
		return store.ErrStaleEpoch
	}
	if req.From.Kind == protocol.FromOwner {
		return protocol.NewError(protocol.CodeForbidden, "atc_progress reports a session's own work; the owner changes items in the tracker")
	}
	if err := req.Check(); err != nil {
		return err
	}
	s, err := m.st.GetSession(ctx, req.From.LaneID)
	switch {
	case errors.Is(err, store.ErrNotFound), err == nil && s.MachineID != machine.ID:
		return protocol.NewError(protocol.CodeForbidden, "lane:%s is not a session of this machine", req.From.LaneID)
	case err != nil:
		return err
	case s.State == store.StateEnded:
		return protocol.NewError(protocol.CodeLaneEnded, "lane:%s has ended", req.From.LaneID)
	}
	if !m.progress.allow(s.LaneID, m.st.Now()) {
		return protocol.NewError(protocol.CodeLimitReached, "atc_progress is limited to %d calls an hour per session", ProgressPerHour)
	}
	kind := protocol.TrackerNone
	if s.ProjectID != nil {
		p, err := m.st.GetProject(ctx, *s.ProjectID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err == nil {
			kind = p.TrackerKind
		}
	}
	if req.Item != "" && !protocol.ItemPattern.MatchString(req.Item) {
		return protocol.Invalid("item is not an ID of the project's tracker (%s): letters, digits, ., _ and -, up to 64", kind)
	}
	note, _ := messaging.Redact(req.Note)
	for len(note) > protocol.MaxProgressNote || !utf8.ValidString(note) {
		note = note[:min(len(note), protocol.MaxProgressNote)-1]
	}
	out, changed, err := m.st.ReportProgress(ctx, s.LaneID, store.Progress{Item: req.Item, State: req.State, Note: note, Done: req.Done, Total: req.Total})
	if err != nil {
		return err
	}
	if changed && out.ProjectID != nil {
		m.mu.Lock()
		h := m.hubs[*out.ProjectID]
		m.mu.Unlock()
		if h != nil {
			h.refresh(ctx)
			_ = h.loadSessions(ctx, true)
			h.broadcast()
		}
		m.routes.Hub().Poke()
	}
	protocol.WriteJSON(w, http.StatusOK, protocol.ProgressReply{
		LaneID: out.LaneID, Item: deref(out.IssueRef), State: deref(out.WorkState), Note: deref(out.WorkNote),
		Done: out.WorkDone, Total: out.WorkTotal, Changed: changed,
	})
	return nil
}

// rateLimiter counts calls per lane in a sliding window, in memory: a console restart forgets them.
type rateLimiter struct {
	limit  int
	window time.Duration
	mu     sync.Mutex
	calls  map[string][]time.Time
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	return &rateLimiter{limit: limit, window: window, calls: map[string][]time.Time{}}
}

// allow counts a call of a lane, and says whether it is within the limit.
func (l *rateLimiter) allow(lane string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.calls[lane][:0]
	for _, at := range l.calls[lane] {
		if now.Sub(at) < l.window {
			kept = append(kept, at)
		}
	}
	if len(kept) >= l.limit {
		l.calls[lane] = kept
		return false
	}
	l.calls[lane] = append(kept, now)
	if len(l.calls) > 10000 {
		for id, times := range l.calls {
			if len(times) == 0 || now.Sub(times[len(times)-1]) >= l.window {
				delete(l.calls, id)
			}
		}
	}
	return true
}
