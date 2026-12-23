package terminal

import (
	"context"
	"errors"
	"os/exec"
	"strings"

	"github.com/bkuberek/codeatc/internal/tmux"
)

// legacyID tags the ID of a session on the old console server, so that `$3` of one server never names a session
// of the other: `old:$3` is `$3` on the old server.
const legacyID = "old:"

// consoles are the console's tmux servers: the one atcd launches on (`tmux -L codeatc`), and until v1.0.0 the one on
// `lab-console`, which holds the managed sessions a labd launched before the rename to CodeATC (deployment.md, "Old
// tmux socket"). It has the methods of *tmux.Console that the handler uses. A session ID routes to its own server;
// a name to the new server, or to the old one when the new one has no such session. Open, and every method it does
// not override, is the new server's: nothing is ever started on the old one.
type consoles struct {
	*tmux.Console
	// legacy is the old server, nil when there is none to look at.
	legacy *tmux.Console
}

// on runs fn on the server that holds the session ref names, with ref as that server knows it. It tries a name on
// the new server first, and on the old one when the new one answers tmux.ErrNotFound, so it serves only a method
// whose answer says that a session is missing; holderOf serves the others.
func on[T any](c *consoles, ref string, fn func(*tmux.Console, string) (T, error)) (T, error) {
	if id, ok := strings.CutPrefix(ref, legacyID); ok {
		if c.legacy == nil {
			var zero T
			return zero, tmux.ErrNotFound
		}
		return fn(c.legacy, id)
	}
	v, err := fn(c.Console, ref)
	if c.legacy != nil && !strings.HasPrefix(ref, "$") && errors.Is(err, tmux.ErrNotFound) {
		return fn(c.legacy, ref)
	}
	return v, err
}

// holderOf is the server that holds the session ref names, with ref as that server knows it, found by asking before
// fn runs, for a method whose answer does not say that a session is missing: one that only builds a command
// (AttachCommand), one that takes a missing session for done (Close), one that reads a missing session's option as ""
// (SessionOption), and one whose display-message answers "" for a missing session (WindowSize). A tagged ID is the old server's; a name the new server does not hold and the old one does is
// the old server's; anything else is the new server's.
func holderOf[T any](ctx context.Context, c *consoles, ref string, fn func(*tmux.Console, string) (T, error)) (T, error) {
	var zero T
	if id, ok := strings.CutPrefix(ref, legacyID); ok {
		if c.legacy == nil {
			return zero, tmux.ErrNotFound
		}
		return fn(c.legacy, id)
	}
	if c.legacy == nil || strings.HasPrefix(ref, "$") {
		return fn(c.Console, ref)
	}
	onNew, err := c.HasSession(ctx, ref)
	if err != nil {
		return zero, err
	}
	if !onNew {
		onOld, err := c.legacy.HasSession(ctx, ref)
		if err != nil {
			return zero, err
		}
		if onOld {
			return fn(c.legacy, ref)
		}
	}
	return fn(c.Console, ref)
}

// do is on for a method that answers only an error.
func do(c *consoles, ref string, fn func(*tmux.Console, string) error) error {
	_, err := on(c, ref, func(s *tmux.Console, r string) (struct{}, error) { return struct{}{}, fn(s, r) })
	return err
}

// ListSessions lists the sessions of both servers, the old server's with tagged IDs. A server that does not run
// has none; the new one's error is the answer's.
func (c *consoles) ListSessions(ctx context.Context) ([]tmux.SessionInfo, error) {
	sessions, err := c.Console.ListSessions(ctx)
	if c.legacy == nil {
		return sessions, err
	}
	old, lerr := c.legacy.ListSessions(ctx)
	if lerr != nil && !errors.Is(lerr, tmux.ErrNotFound) && err == nil {
		err = lerr
	}
	for _, s := range old {
		s.ID = legacyID + s.ID
		sessions = append(sessions, s)
	}
	if errors.Is(err, tmux.ErrNotFound) && len(old) > 0 {
		err = nil
	}
	return sessions, err
}

// ListPanes lists the panes of both servers, the old server's with tagged session IDs.
func (c *consoles) ListPanes(ctx context.Context) ([]tmux.PaneInfo, error) {
	panes, err := c.Console.ListPanes(ctx)
	if c.legacy == nil {
		return panes, err
	}
	old, lerr := c.legacy.ListPanes(ctx)
	if lerr != nil && !errors.Is(lerr, tmux.ErrNotFound) && err == nil {
		err = lerr
	}
	for _, p := range old {
		p.SessionID = legacyID + p.SessionID
		panes = append(panes, p)
	}
	if errors.Is(err, tmux.ErrNotFound) && len(old) > 0 {
		err = nil
	}
	return panes, err
}

func (c *consoles) Rename(ctx context.Context, session, name string) error {
	return do(c, session, func(s *tmux.Console, r string) error { return s.Rename(ctx, r, name) })
}

func (c *consoles) Pane(ctx context.Context, name string) (tmux.Pane, error) {
	p, err := on(c, name, func(s *tmux.Console, r string) (tmux.Pane, error) { return s.Pane(ctx, r) })
	if err == nil {
		p.Name = name // as the caller named it, so that a tagged ID stays tagged
	}
	return p, err
}

func (c *consoles) Capture(ctx context.Context, name string) (string, error) {
	return on(c, name, func(s *tmux.Console, r string) (string, error) { return s.Capture(ctx, r) })
}

func (c *consoles) Screen(ctx context.Context, name string) (string, error) {
	return on(c, name, func(s *tmux.Console, r string) (string, error) { return s.Screen(ctx, r) })
}

func (c *consoles) Tail(ctx context.Context, name string, lines int) (string, error) {
	return on(c, name, func(s *tmux.Console, r string) (string, error) { return s.Tail(ctx, r, lines) })
}

func (c *consoles) History(ctx context.Context, name string, lines int) (tmux.Scrollback, error) {
	return on(c, name, func(s *tmux.Console, r string) (tmux.Scrollback, error) { return s.History(ctx, r, lines) })
}

func (c *consoles) Keys(ctx context.Context, name string, keys ...string) error {
	return do(c, name, func(s *tmux.Console, r string) error { return s.Keys(ctx, r, keys...) })
}

func (c *consoles) Clients(ctx context.Context, name string) (int, error) {
	return on(c, name, func(s *tmux.Console, r string) (int, error) { return s.Clients(ctx, r) })
}

func (c *consoles) WindowSize(ctx context.Context, name string) (cols, rows int, err error) {
	size, err := holderOf(ctx, c, name, func(s *tmux.Console, r string) ([2]int, error) {
		cols, rows, err := s.WindowSize(ctx, r)
		return [2]int{cols, rows}, err
	})
	return size[0], size[1], err
}

func (c *consoles) SessionOption(ctx context.Context, name, key string) (string, error) {
	return holderOf(ctx, c, name, func(s *tmux.Console, r string) (string, error) { return s.SessionOption(ctx, r, key) })
}

func (c *consoles) Type(ctx context.Context, name, text string) error {
	return do(c, name, func(s *tmux.Console, r string) error { return s.Type(ctx, r, text) })
}

func (c *consoles) Signal(ctx context.Context, name string, signal tmux.Signal) error {
	return do(c, name, func(s *tmux.Console, r string) error { return s.Signal(ctx, r, signal) })
}

func (c *consoles) Close(ctx context.Context, name string) error {
	_, err := holderOf(ctx, c, name, func(s *tmux.Console, r string) (struct{}, error) { return struct{}{}, s.Close(ctx, r) })
	return err
}

func (c *consoles) AttachCommand(ctx context.Context, name string, readOnly bool) (*exec.Cmd, error) {
	return holderOf(ctx, c, name, func(s *tmux.Console, r string) (*exec.Cmd, error) { return s.AttachCommand(ctx, r, readOnly) })
}

func (c *consoles) Attach(ctx context.Context, name string, readOnly bool, term tmux.Terminal) error {
	_, err := holderOf(ctx, c, name, func(s *tmux.Console, r string) (struct{}, error) {
		return struct{}{}, s.Attach(ctx, r, readOnly, term)
	})
	return err
}
