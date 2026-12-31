package console

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

// ErrSessionEnded is the cause of a stream's context when the owner session that opened it ended: the owner signed
// out, or the session reached its expiry (security.md, "Sign-in and sessions"). A module that holds a socket open
// reads it with context.Cause to tell the browser why it closes.
var ErrSessionEnded = errors.New("the owner's session ended")

// sessionHold is one open stream or socket of an owner session.
type sessionHold struct {
	digest    string
	expiresAt int64
	cancel    context.CancelCauseFunc
}

// sessionHolds are the open streams and sockets of every owner session, by token digest, so that signing out ends
// them at once.
type sessionHolds struct {
	mu sync.Mutex
	m  map[string]map[*sessionHold]struct{}
}

func newSessionHolds() *sessionHolds { return &sessionHolds{m: map[string]map[*sessionHold]struct{}{}} }

func (s *sessionHolds) add(h *sessionHold) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m[h.digest] == nil {
		s.m[h.digest] = map[*sessionHold]struct{}{}
	}
	s.m[h.digest][h] = struct{}{}
}

func (s *sessionHolds) remove(h *sessionHold) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m[h.digest], h)
	if len(s.m[h.digest]) == 0 {
		delete(s.m, h.digest)
	}
}

// end ends every stream and socket of a session.
func (s *sessionHolds) end(digest string) {
	s.mu.Lock()
	holds := s.m[digest]
	delete(s.m, digest)
	s.mu.Unlock()
	for h := range holds {
		h.cancel(ErrSessionEnded)
	}
}

type sessionHoldKey struct{}

// holdSession binds a streaming owner route to the session that opened it: the request's context is canceled with
// ErrSessionEnded when the owner signs out on this console, when the session reaches its expiry, and when a check
// against the store (at most every OwnerCacheFor) finds the session gone, which is how a sign-out on another console
// reaches it. The returned func releases the hold when the handler returns.
func (c *Console) holdSession(r *http.Request, owner Owner) (*http.Request, func()) {
	ctx, cancel := context.WithCancelCause(r.Context())
	h := &sessionHold{digest: owner.sessionDigest, expiresAt: owner.sessionExpiresAt, cancel: cancel}
	c.holds.add(h)
	// A sign-out that ran between the authentication and the add found no hold to end: look at the store itself,
	// past the cache, so that such a stream ends at once too.
	if _, err := c.st.TouchOwnerSession(ctx, h.digest); errors.Is(err, store.ErrNotFound) {
		cancel(ErrSessionEnded)
	}
	go c.watchSession(ctx, h)
	return r.WithContext(context.WithValue(ctx, sessionHoldKey{}, h)), func() {
		c.holds.remove(h)
		cancel(context.Canceled)
	}
}

// watchSession ends a hold at its session's expiry, or when the store no longer has the session. The expiry is
// read on the console's clock at every poke of the hub too, so that it is checked whenever a stream would wake.
func (c *Console) watchSession(ctx context.Context, h *sessionHold) {
	expiry := time.NewTimer(c.untilExpiry(h))
	defer expiry.Stop()
	recheck := time.NewTicker(c.recheckEvery())
	defer recheck.Stop()
	for {
		wake := c.hub.Wait()
		if c.sessionExpired(h) {
			h.cancel(ErrSessionEnded)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-c.closing:
			return
		case <-wake:
		case <-expiry.C:
			expiry.Reset(c.untilExpiry(h))
		case <-recheck.C:
			if _, err := c.ownerSession(ctx, h.digest); errors.Is(err, store.ErrNotFound) {
				h.cancel(ErrSessionEnded)
				return
			}
		}
	}
}

// recheckEvery is how often a hold looks for its session in the store.
func (c *Console) recheckEvery() time.Duration {
	if c.opts.recheckEvery > 0 {
		return c.opts.recheckEvery
	}
	return OwnerCacheFor
}

func (c *Console) sessionExpired(h *sessionHold) bool { return h.expiresAt <= c.nowMs() }

// untilExpiry is the time left of a hold's session on the console's clock, which is the store's.
func (c *Console) untilExpiry(h *sessionHold) time.Duration {
	return time.Duration(h.expiresAt-c.nowMs()) * time.Millisecond
}

// SessionEnded says whether the owner session of a streaming route's request has ended: its context was canceled
// with ErrSessionEnded, or its expiry passed on the console's clock. A stream checks it before it writes, so that
// nothing goes out after the end even before the watcher has canceled the context.
func (c *Console) SessionEnded(ctx context.Context) bool {
	if errors.Is(context.Cause(ctx), ErrSessionEnded) {
		return true
	}
	h, ok := ctx.Value(sessionHoldKey{}).(*sessionHold)
	return ok && c.sessionExpired(h)
}
