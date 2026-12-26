package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// The limits of one delivery call. Claude Code closes a messaging connection that sends no complete line within
// 30 seconds (messaging.md), so the socket is used as soon as it is dialed.
const (
	dialTimeout  = 3 * time.Second
	writeTimeout = 5 * time.Second
	// queueTimeout bounds `codex queue`, which exits once it has queued the message.
	queueTimeout = 30 * time.Second
	// queueOutputLimit bounds what is read of the command's output, which is read only for its failure text.
	queueOutputLimit = 2 << 10
)

// The ways a route can fail, which the delivery tells apart because they end differently.
var (
	// errBusy says the route may be used only when the session is idle, and it is not. It is not a failure: the
	// message waits for the session.
	errBusy = errors.New("the session is not idle")
	// errInputNotEmpty says the session is idle but its input holds unsent text, which the tmux route would submit
	// along with the message. It waits as errBusy does, and the console is told why (message.waiting).
	errInputNotEmpty = fmt.Errorf("%w: its input holds unsent text", errBusy)
	// errNoRoute says the session has no way to take a message of this route.
	errNoRoute = errors.New("no route to this session")
)

// userLine is the line that a Claude Code messaging socket takes (messaging.md, "Claude Code"): the format comes
// from Claude Code's own debug log, and the tested versions are in session-discovery.md.
type userLine struct {
	Type    string      `json:"type"`
	Message userMessage `json:"message"`
}

type userMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// SocketLine returns the one line that is written to a Claude Code messaging socket, with its newline.
func SocketLine(text string) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(userLine{Type: "user", Message: userMessage{Role: "user", Content: text}}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Dialer connects to a Unix socket.
type Dialer func(ctx context.Context, path string) (net.Conn, error)

func dialUnix(ctx context.Context, path string) (net.Conn, error) {
	d := net.Dialer{Timeout: dialTimeout}
	return d.DialContext(ctx, "unix", path)
}

// viaSocket is route 1: it connects to the session's messaging socket, writes one line and closes. It never reads
// the session's key file or any token: the auth line is optional on macOS and Linux. A path that is no socket
// of this user's is not dialed.
func viaSocket(ctx context.Context, dial Dialer, path, text string) error {
	info, err := os.Lstat(path)
	switch {
	case err != nil:
		return fmt.Errorf("the messaging socket: %w", err)
	case info.Mode()&os.ModeSocket == 0:
		return fmt.Errorf("%s is no socket", path)
	}
	if !ownedByUs(info) {
		return fmt.Errorf("%s belongs to another user", path)
	}
	line, err := SocketLine(text)
	if err != nil {
		return err
	}
	conn, err := dial(ctx, path)
	if err != nil {
		return fmt.Errorf("connect to the messaging socket: %w", err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if _, err := conn.Write(line); err != nil {
		return fmt.Errorf("write to the messaging socket: %w", err)
	}
	return nil
}

// Typer types into a tmux pane. internal/tmux's Observer is one.
type Typer interface {
	// Screen reads the styled input prompt, including dim provider placeholders.
	Screen(context.Context, string) (string, error)
	// Type sends literal text to the pane, as keys.
	Type(ctx context.Context, target, text string) error
	// Keys sends named keys.
	Keys(ctx context.Context, target string, keys ...string) error
	// ListPanes lists every pane of the server, with the @lab_lane option of its session: how a managed session's
	// pane is found (paneTarget).
	ListPanes(ctx context.Context) ([]tmux.PaneInfo, error)
}

// TyperFor builds the Typer of the tmux server at a socket path.
type TyperFor func(socketPath string) (Typer, error)

// observerFor returns the default TyperFor: the restricted adapter of internal/tmux, which runs send-keys and
// nothing that changes the server.
func observerFor(binary string) TyperFor {
	return func(socketPath string) (Typer, error) {
		return tmux.NewObserver(socketPath, tmux.Options{Binary: binary})
	}
}

// paneTarget is the pane that text for a session is typed into. A managed session on the console's server is found by
// its @lab_lane option, never by the target of discovery's row, which can lag a rename by a few seconds
// (terminal.md, "Session naming"): the pane of the session whose @lab_lane is the lane, addressed by its pane ID,
// which a rename changes nothing of. Any other session, an observed one among them, is typed into at the target of
// its row. One listing of the server answers it.
func paneTarget(ctx context.Context, typer Typer, row protocol.SessionRow) (string, error) {
	if !row.TmuxConsole || row.Kind != protocol.KindManaged || row.LaneID == "" {
		return row.TmuxTarget, nil
	}
	panes, err := typer.ListPanes(ctx)
	if err != nil {
		return "", fmt.Errorf("list the panes of the console's tmux server: %w", err)
	}
	pane, ok := tmux.LanePane(panes, string(row.LaneID))
	if !ok {
		return "", fmt.Errorf("the console's tmux server has no session of lane %s: %w", row.LaneID, tmux.ErrNotFound)
	}
	return pane.PaneID, nil
}

// viaTmux is route 3: the wrapped text typed into the pane with `send-keys -l`, then Enter as a key of its own.
// It is the last fallback, and it types only into a session that is idle: never into one that works, and never
// into one that waits for a permission, where the text would answer the prompt.
func viaTmux(ctx context.Context, typer Typer, target, text string, idle bool) error {
	if !idle {
		return errBusy
	}
	// Never join a draft: a recognized input with unsent text (the owner's, or a command whose submission was not
	// confirmed) waits until it is empty. A screen the reader does not know is typed into as before.
	screen, err := typer.Screen(ctx, target)
	if err != nil {
		return fmt.Errorf("read the pane: %w", err)
	}
	if tmux.InputHasText(screen) {
		return errInputNotEmpty
	}
	if err := typer.Type(ctx, target, text); err != nil {
		return fmt.Errorf("type into the pane: %w", err)
	}
	if err := typer.Keys(ctx, target, "Enter"); err != nil {
		return fmt.Errorf("press Enter in the pane: %w", err)
	}
	return nil
}

// QueueFunc runs `codex queue` for a thread.
type QueueFunc func(ctx context.Context, thread, text string) error

// queueCodex runs `codex queue --thread <thread> --message <text>`. The text is one argument, so no shell reads
// it, and it is never logged. A command that exits non-zero fails with the start of what it printed, which holds
// the reason and never the message.
func queueCodex(ctx context.Context, codex, thread, text string) error {
	ctx, cancel := context.WithTimeout(ctx, queueTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, codex, "queue", "--thread", thread, "--message", text)
	var out limited
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return fmt.Errorf("codex queue exited with status %d: %s", exit.ExitCode(), bytes.TrimSpace(out.buf.Bytes()))
		}
		return fmt.Errorf("run codex queue: %w", err)
	}
	return nil
}

// limited keeps the first queueOutputLimit bytes written to it, and drops the rest.
type limited struct{ buf bytes.Buffer }

func (l *limited) Write(p []byte) (int, error) {
	if room := queueOutputLimit - l.buf.Len(); room > 0 {
		l.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}
