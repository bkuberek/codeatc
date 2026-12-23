package console

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// stream writes a server-sent event stream and keeps track of the silence, so that the caller can write the
// keepalive comment the protocol asks for.
type stream struct {
	w         http.ResponseWriter
	rc        *http.ResponseController
	lastWrite time.Time
}

// startStream sends the headers of an event stream and flushes them, so the reader's request returns at once.
func startStream(w http.ResponseWriter) (*stream, error) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	s := &stream{w: w, rc: http.NewResponseController(w)}
	if err := s.write([]byte(": open\n\n")); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *stream) write(b []byte) error {
	if _, err := s.w.Write(b); err != nil {
		return err
	}
	if err := s.rc.Flush(); err != nil {
		return err
	}
	s.lastWrite = time.Now()
	return nil
}

// keepalive writes the comment line after the given silence.
func (s *stream) keepalive(after time.Duration, comment string) error {
	if time.Since(s.lastWrite) < after {
		return nil
	}
	return s.write([]byte(comment))
}

// lastEventID reads where a stream resumes: the Last-Event-ID header of a reconnecting reader, or the after
// query parameter. It returns false when neither names a revision.
func lastEventID(r *http.Request) (int64, bool) {
	for _, raw := range []string{r.Header.Get("Last-Event-ID"), r.URL.Query().Get("after")} {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n >= 0 {
			return n, true
		}
	}
	return 0, false
}

// watch is the revision stream of a machine (worker-protocol.md, "Watch stream"). It carries hints only: a
// revision greater than the reader's. The stream ends when the machine is revoked, when another process of the
// machine takes over the epoch, when the reader goes away and when the console shuts down.
//
// It looks at the machine's revision whenever the hub is poked and every poll interval. A lost poke costs at most
// one interval, and the heartbeat carries the revision as well.
func (c *Console) watch(w http.ResponseWriter, r *http.Request, m store.Machine) error {
	sent, _ := lastEventID(r)
	out, err := startStream(w)
	if err != nil {
		return nil
	}
	ctx := r.Context()
	for {
		wake := c.hub.Wait()
		cur, err := c.st.GetMachine(ctx, m.ID)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return nil
		case err != nil:
			// The database is away for a moment; the heartbeat carries the revision meanwhile.
			c.log.Debug("watch could not read the machine", "machine", m.Name, "error", err)
		case cur.Revoked() || cur.Epoch != m.Epoch:
			return nil
		case cur.DesiredRev > sent:
			if out.write(protocol.WatchHint(cur.DesiredRev)) != nil {
				return nil
			}
			sent = cur.DesiredRev
		}
		if out.keepalive(c.opts.keepalive, protocol.WatchKeepaliveComment) != nil {
			return nil
		}
		if !c.waitForChange(ctx, wake) {
			return nil
		}
	}
}

// waitForChange blocks until the hub is poked, the poll interval passes, or the stream must end, which it
// reports by returning false.
func (c *Console) waitForChange(ctx context.Context, wake <-chan struct{}) bool {
	timer := time.NewTimer(c.opts.watchPoll)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-c.closing:
		return false
	case <-wake:
	case <-timer.C:
	}
	return true
}
