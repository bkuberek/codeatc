package console

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// handleOwner registers a route behind the owner's gate. With needSession false only the identity and the origin
// are checked, which is what the sign-in routes need.
func (c *Console) handleOwner(pattern string, h OwnerHandler, needSession bool, cfg routeConfig) {
	laneRoute := strings.Contains(pattern, "{"+laneParam+"}")
	c.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		r, cancel := c.budget(r, cfg)
		defer cancel()
		owner, err := c.authenticateOwner(r, needSession)
		if err == nil && needSession && cfg.streaming {
			if c.opts.afterAuth != nil {
				c.opts.afterAuth()
			}
			var release func()
			r, release = c.holdSession(r, owner)
			defer release()
		}
		if err == nil && laneRoute {
			err = c.resolveLanePath(r)
		}
		if err == nil {
			err = h(w, r, owner)
		}
		if err != nil {
			c.fail(w, r, err)
		}
	})
}

// laneParam is the path value of every route that names a session.
const laneParam = "lane_id"

// resolveLanePath reads the session a route's {lane_id} names (terminal.md, "Session handles", Resolving): a value
// that is a ULID, in either case, is a lane ID, and anything else a handle, which one lookup on sessions_handle turns
// into its lane. The path value then holds the lane ID, so every handler of such a route takes a handle unchanged.
// An unknown handle is 404 not_found.
func (c *Console) resolveLanePath(r *http.Request) error {
	laneID, err := ResolveLane(r.Context(), c.st, r.PathValue(laneParam))
	if err != nil {
		return err
	}
	r.SetPathValue(laneParam, laneID)
	return nil
}

// ResolveLane returns the lane ID of a session a caller names where a lane ID is taken: a lane ID (in either case, or
// as lane:<id>) or a handle (or handle:<h>). A value that names no session is 404 not_found.
func ResolveLane(ctx context.Context, st interface {
	ResolveLaneID(context.Context, string) (string, error)
}, value string,
) (string, error) {
	laneID, err := st.ResolveLaneID(ctx, value)
	if errors.Is(err, store.ErrNotFound) {
		return "", protocol.NewError(protocol.CodeNotFound, "no session has the lane ID or handle %q", value)
	}
	return laneID, err
}

// handleMachine registers a route behind the daemon's gate.
func (c *Console) handleMachine(pattern string, h MachineHandler, cfg routeConfig) {
	c.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		r, cancel := c.budget(r, cfg)
		defer cancel()
		m, err := c.authenticateMachine(r, cfg.epoch)
		if err == nil {
			err = h(w, r, m)
		}
		if err != nil {
			c.fail(w, r, err)
		}
	})
}

// handleOpen registers a route with no gate, for what reveals nothing.
func (c *Console) handleOpen(pattern string, h func(w http.ResponseWriter, r *http.Request) error) {
	c.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		r, cancel := c.budget(r, routeConfig{})
		defer cancel()
		if err := h(w, r); err != nil {
			c.fail(w, r, err)
		}
	})
}

// budget bounds a request that is not a stream.
func (c *Console) budget(r *http.Request, cfg routeConfig) (*http.Request, context.CancelFunc) {
	if cfg.streaming {
		return r, func() {}
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestBudget)
	return r.WithContext(ctx), cancel
}

// fail answers a refusal. A refusal the protocol names goes out as it is; anything else is mapped to the
// nearest code, and what the console will not describe is logged and answered as internal.
func (c *Console) fail(w http.ResponseWriter, r *http.Request, err error) {
	if canceled(r, err) {
		// The caller went away, or its connection closed under a console that stops: no one reads an answer, and
		// it is no failure of the console's.
		c.log.Debug("request canceled", "method", r.Method, "route", r.Pattern)
		return
	}
	refused := c.refusal(err)
	if refused.Status >= http.StatusInternalServerError {
		c.log.Error("request failed", "method", r.Method, "route", r.Pattern, "code", refused.Detail.Code, "error", err)
	}
	protocol.WriteError(w, refused)
}

// canceled says whether a handler failed because the request's own context was canceled, which is the server's
// sign that the client closed the connection. A deadline of the console's own (the request budget) is not this.
func canceled(r *http.Request, err error) bool {
	return errors.Is(err, context.Canceled) && errors.Is(r.Context().Err(), context.Canceled)
}

// refusal maps an error of a handler to the refusal the protocol puts on the wire. The text of a store error is
// never copied into the answer, because it can hold what a caller sent.
func (c *Console) refusal(err error) *protocol.Error {
	var refused *protocol.Error
	switch {
	case errors.As(err, &refused):
		return refused
	case errors.Is(err, store.ErrBadCredential), errors.Is(err, store.ErrMachineRevoked):
		return protocol.NewError(protocol.CodeBadCredential, "the machine credential was refused")
	case errors.Is(err, store.ErrStaleEpoch):
		return protocol.NewError(protocol.CodeStaleEpoch, "the session's epoch is not the machine's current epoch")
	case errors.Is(err, store.ErrNotFound):
		return protocol.NewError(protocol.CodeNotFound, "not found")
	case errors.Is(err, store.ErrHandleTaken):
		return protocol.NewError(protocol.CodeHandleTaken, "another session holds that handle")
	case errors.Is(err, store.ErrInvalid):
		return protocol.Invalid("the request was refused as invalid")
	case errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrInvalidTransition):
		return protocol.NewError(protocol.CodeInvalid, "the request conflicts with what is stored")
	case store.IsUnavailable(err), errors.Is(err, context.DeadlineExceeded):
		return protocol.NewError(protocol.CodeUnavailable, "the database could not answer").WaitFor(unavailableWait)
	}
	return protocol.NewError(protocol.CodeInternal, "the console failed to answer")
}

// recoverer answers a panic as an internal error, so one bad request never takes the process down.
func (c *Console) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler { //nolint:errorlint // ErrAbortHandler is compared by identity, as net/http does
					panic(v)
				}
				c.log.Error("handler panicked", "method", r.Method, "route", r.Pattern, "panic", v)
				protocol.WriteError(w, protocol.NewError(protocol.CodeInternal, "the console failed to answer"))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// statusWriter keeps the status of an answer for the log, and passes Flush and Hijack on, because streams and
// WebSockets need them.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(status int) {
	if s.status == 0 {
		s.status = status
	}
	s.ResponseWriter.WriteHeader(status)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

// Flush passes a flush on, which the streams need.
func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack passes the takeover of the connection on, which a WebSocket upgrade needs, and records the status the
// upgrade answers with.
func (s *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := s.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("the connection cannot be taken over")
	}
	if s.status == 0 {
		s.status = http.StatusSwitchingProtocols
	}
	return hijacker.Hijack()
}

// Unwrap lets http.ResponseController reach the connection under the wrapper.
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// logRequests writes one line per request, with the route pattern and never the headers, the query or the body,
// because those carry credentials. Liveness traffic is logged at debug level.
func (c *Console) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		route := r.Pattern
		if route == "" {
			route = "unmatched"
		}
		level := c.requestLevel(route, sw.status)
		if sw.status == 0 && r.Context().Err() != nil {
			// Nothing was answered because the caller went away first.
			level = slog.LevelDebug
		}
		c.log.Log(r.Context(), level, "request", "route", route, "status", sw.status, "duration", time.Since(start).Round(time.Millisecond))
	})
}

func (c *Console) requestLevel(route string, status int) slog.Level {
	switch {
	case status >= http.StatusInternalServerError:
		return slog.LevelError
	case status >= http.StatusBadRequest:
		return slog.LevelWarn
	case strings.Contains(route, "/heartbeat"), strings.Contains(route, "/desired"), strings.Contains(route, "/watch"),
		strings.Contains(route, "/events"), strings.HasSuffix(route, "/healthz"):
		return slog.LevelDebug
	}
	return slog.LevelInfo
}

// securityHeaders sets what every answer carries: it is never cached and never sniffed, and no referrer leaves
// the console. The referrer policy is same-origin and not no-referrer: under no-referrer a browser sends
// "Origin: null" with the POST of a form, and the Origin check would refuse the sign-in and sign-out forms.
func (c *Console) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}
