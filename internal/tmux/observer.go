package tmux

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
)

// Observer is the restricted adapter for every tmux server that is not the console's: the `default`
// socket and any other socket in the owner's socket directory, which hold sessions the owner started by
// hand. atcd only reads them, plus attach and confirmed input, so the only commands it runs there are
// list-sessions, list-panes, list-clients, display-message, capture-pane, attach-session and send-keys. It
// never runs start-server, new-session, kill-*, set-option, load-buffer or paste-buffer: the adapter
// refuses any other command with ErrForbidden, whatever calls it.
//
// An Observer addresses a pane by its tmux target, such as the `tmux_target` of a session row
// (`<session>:<window_id>.<pane_id>`) or a pane ID like `%3`, which names a pane on its server whatever its
// session is called.
type Observer struct {
	*server
	socket string
}

// NewObserver returns the adapter for the server at a socket's full path, passed to tmux as `-S`.
func NewObserver(socketPath string, options Options) (*Observer, error) {
	if !filepath.IsAbs(socketPath) || strings.ContainsRune(socketPath, 0) {
		return nil, errors.New("an observed tmux socket is named by its full path")
	}
	s, err := newServer(options, []string{"-S", socketPath}, true)
	if err != nil {
		return nil, err
	}
	return &Observer{server: s, socket: socketPath}, nil
}

// SocketPath returns the socket this adapter reads.
func (o *Observer) SocketPath() string { return o.socket }

// ListSessions lists the server's sessions. ErrNotFound means no server answers on the socket.
func (o *Observer) ListSessions(ctx context.Context) ([]SessionInfo, error) {
	return o.listSessions(ctx)
}

// ListPanes lists every pane of the server. ErrNotFound means no server answers on the socket.
func (o *Observer) ListPanes(ctx context.Context) ([]PaneInfo, error) { return o.listPanes(ctx) }

// Clients counts the clients attached to a session, by its name.
func (o *Observer) Clients(ctx context.Context, session string) (int, error) {
	if err := validName(session); err != nil {
		return 0, err
	}
	return o.clients(ctx, target(session))
}

// WindowSize reads the size of the current window of a session, by the session's name.
func (o *Observer) WindowSize(ctx context.Context, session string) (cols, rows int, err error) {
	if err := validName(session); err != nil {
		return 0, 0, err
	}
	return o.windowSize(ctx, target(session))
}

// Capture returns the visible screen of a pane as text.
func (o *Observer) Capture(ctx context.Context, tgt string) (string, error) {
	return o.capture(ctx, tgt)
}

// Screen returns the visible screen of a pane with its colour and emphasis.
func (o *Observer) Screen(ctx context.Context, tgt string) (string, error) { return o.screen(ctx, tgt) }

// History reads the newest lines of a pane's scrollback.
func (o *Observer) History(ctx context.Context, tgt string, lines int) (Scrollback, error) {
	return o.history(ctx, tgt, lines)
}

// Keys sends named keys to a pane. The console calls it only for input the owner confirmed.
func (o *Observer) Keys(ctx context.Context, tgt string, keys ...string) error {
	return o.keys(ctx, tgt, keys...)
}

// Type sends literal text to a pane, as keys: an observed server allows no paste buffer, so text over
// MaxSendKeysText is refused with ErrTextTooLong. Control characters are dropped, as the console's Type drops them.
func (o *Observer) Type(ctx context.Context, tgt, text string) error {
	text = printable(text)
	if len(text) > MaxSendKeysText {
		return ErrTextTooLong
	}
	return o.typeKeys(ctx, tgt, text)
}

// AttachCommand returns the client command that attaches to a session of the observed server, not started,
// for a caller that starts it with a PTY of its own. It runs `tmux -u -S <path> attach-session [-r] -t =<session>:`.
func (o *Observer) AttachCommand(ctx context.Context, session string, readOnly bool) (*exec.Cmd, error) {
	return o.attachCommand(ctx, session, readOnly)
}

// Attach connects a terminal to a session of the observed server and returns when that client ends.
func (o *Observer) Attach(ctx context.Context, session string, readOnly bool, term Terminal) error {
	return o.attach(ctx, session, readOnly, term)
}
