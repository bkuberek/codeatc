package terminal

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/creack/pty"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

const (
	// closeWait bounds the write of the last frame of a relay.
	closeWait = 3 * time.Second
	// outputFlush is how long the output of a client that ended may still be read from the PTY.
	outputFlush = 500 * time.Millisecond
	// attachFailedWithin is how soon a client that ends is a session that was never there to attach to.
	attachFailedWithin = 3 * time.Second
)

// serveAttach is the attach relay: a tmux client of the session on a PTY of the size the browser has, with terminal
// bytes flowing both ways (terminal.md, "Attach relay"). The session keeps running when the client ends.
func (h *Handler) serveAttach(ctx context.Context, item protocol.RelayItem, conn *websocket.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	client, err := h.attachClient(ctx, item)
	if errors.Is(err, tmux.ErrNotFound) {
		// The session is not there: the attach ends at once with not_found (terminal.md, "Attach relay").
		h.finish(ctx, conn, protocol.ExitNotFound, "")
		return
	}
	if err != nil {
		h.cfg.Logger.Warn("an attach client cannot be made", "lane", item.LaneID, "error", err)
		h.finish(ctx, conn, protocol.ExitError, "atcd cannot start a tmux client for this session")
		return
	}
	sessionExists := client.exists
	started := time.Now()
	size := pty.Winsize{Cols: uint16(item.Cols), Rows: uint16(item.Rows)}
	if item.ReadOnly {
		// A read-only client does not size the window, so a PTY of the browser's size would show tmux's dotted
		// fill: the PTY takes the window's size, and the browser is told it.
		if cols, rows, err := client.windowSize(ctx); err == nil && protocol.ValidateTerminalSize(cols, rows) == nil {
			size = pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}
		}
	}
	ptmx, err := pty.StartWithSize(client.cmd, &size)
	if err != nil {
		h.cfg.Logger.Warn("the tmux client could not be started on a PTY", "lane", item.LaneID, "error", err)
		h.finish(ctx, conn, protocol.ExitError, "atcd cannot start a tmux client for this session")
		return
	}
	// The window follower and the input reader set the PTY's size through the raw descriptor, which Close releases:
	// sizer orders the two, so no resize runs during or after Close. Byte reads and writes go through the file,
	// which Close interrupts safely, so no goroutine is waited for here (a write blocked on a full PTY would hang it).
	sizer := &ptySizer{f: ptmx}
	defer func() { _ = sizer.Close() }()

	waited := make(chan error, 1)
	go func() { waited <- client.cmd.Wait() }()
	if item.ReadOnly {
		h.sendWindowSize(ctx, conn, int(size.Cols), int(size.Rows))
		go h.followWindowSize(ctx, conn, sizer, client.windowSize, size)
	}
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		h.pumpOutput(ctx, conn, ptmx)
	}()
	inErr := make(chan error, 1)
	go func() { inErr <- h.pumpInput(ctx, conn, ptmx, sizer, item.ReadOnly) }()

	select {
	case err := <-waited:
		// The client ended on its own: the owner detached, or the session is gone. Its last output is still on the PTY.
		select {
		case <-outDone:
		case <-time.After(outputFlush):
		}
		reason := protocol.ExitDetached
		if !sessionExists(context.WithoutCancel(ctx)) {
			reason = protocol.ExitSessionEnded
			if item.TerminalID != "" {
				h.shellExited(item.TerminalID)
			} else if err != nil && time.Since(started) < attachFailedWithin {
				reason = protocol.ExitNotFound
			}
		}
		h.finish(ctx, conn, reason, "")
	case err := <-inErr:
		// The console closed the socket, or the keepalive did: the tab is gone. The client gets SIGTERM, and SIGKILL
		// two seconds later, and the session runs on.
		if ctx.Err() == nil && !errors.Is(err, context.Canceled) {
			h.cfg.Logger.Debug("an attach relay ended", "lane", item.LaneID, "error", err)
		}
		cancel()
		h.clientEnded(<-waited)
		_ = conn.Close(websocket.StatusNormalClosure, "")
	case <-ctx.Done():
		h.clientEnded(<-waited)
		_ = conn.Close(websocket.StatusGoingAway, "")
	}
}

// clientEnded logs how a tmux client ended: by the signal that atcd sent it, or on its own.
func (h *Handler) clientEnded(err error) {
	if err != nil {
		h.cfg.Logger.Debug("a tmux client ended", "error", err)
	}
}

// attachClient builds the tmux client command for the relay's session, and the functions that say whether that
// session still exists and how big its window is. A managed session is on the console's server and is attached with
// -L; every other one is on a socket of its own and is attached with -S and the full path (terminal.md, "Attach
// relay"). On the console's server the session is the one whose @lab_lane is the relay's lane, found with one listing
// when the relay opens; the client attaches to it by its name then, and what atcd asks of it while the client runs
// (does it exist, how big is its window) goes by its ID, so a rename that lands while a browser is attached changes
// nothing. tmux.ErrNotFound means the session is not there.
func (h *Handler) attachClient(ctx context.Context, item protocol.RelayItem) (attachment, error) {
	if item.TmuxConsole {
		if h.tmuxMissing() {
			return attachment{}, tmux.ErrNoTmux
		}
		// A socket that macOS deleted while its server ran is brought back before the client looks for it.
		h.recoverSocket(ctx)
		session, err := h.targetSession(ctx, item)
		if err != nil {
			return attachment{}, err
		}
		cmd, err := h.console.AttachCommand(ctx, session.Name, item.ReadOnly)
		if err != nil {
			return attachment{}, err
		}
		return attachment{
			cmd: cmd,
			exists: func(ctx context.Context) bool {
				sessions, err := h.listSessions(ctx)
				return err == nil && hasSessionID(sessions, session.ID)
			},
			windowSize: func(ctx context.Context) (int, int, error) { return h.console.WindowSize(ctx, session.ID) },
		}, nil
	}
	session := sessionOfTarget(item.TmuxTarget)
	observer, err := h.observer(item.TmuxSocket)
	if err != nil {
		return attachment{}, err
	}
	cmd, err := observer.AttachCommand(ctx, session, item.ReadOnly)
	if err != nil {
		return attachment{}, err
	}
	return attachment{
		cmd: cmd,
		exists: func(ctx context.Context) bool {
			sessions, err := observer.ListSessions(ctx)
			return err == nil && hasSession(sessions, session)
		},
		windowSize: func(ctx context.Context) (int, int, error) { return observer.WindowSize(ctx, session) },
	}, nil
}

// attachment is a tmux client that is not started yet, and what atcd asks of its session while it runs.
type attachment struct {
	cmd *exec.Cmd
	// exists says whether the session still exists, and windowSize reads the size of its current window.
	exists     func(context.Context) bool
	windowSize func(context.Context) (cols, rows int, err error)
}

// sendWindowSize tells the browser of a read-only attach the size of the window. A frame that cannot be written is
// not an error here: the socket's reader ends the relay.
func (h *Handler) sendWindowSize(ctx context.Context, conn *websocket.Conn, cols, rows int) {
	frame, err := protocol.EncodeFrame(protocol.NewSize(cols, rows))
	if err != nil {
		return
	}
	_ = conn.Write(ctx, websocket.MessageText, frame)
}

// followWindowSize keeps a read-only client's PTY at the size of the session's window, which another client (the
// owner's desktop, or a browser that took control) can change, and tells the browser each time it does.
func (h *Handler) followWindowSize(ctx context.Context, conn *websocket.Conn, sizer *ptySizer, read func(context.Context) (int, int, error), last pty.Winsize) {
	ticker := time.NewTicker(h.cfg.Timing.WindowPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		cols, rows, err := read(ctx)
		if err != nil || (cols == int(last.Cols) && rows == int(last.Rows)) || protocol.ValidateTerminalSize(cols, rows) != nil {
			continue
		}
		last = pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}
		h.sendWindowSize(ctx, conn, cols, rows)
		if err := sizer.Setsize(&last); err != nil {
			h.cfg.Logger.Debug("the PTY could not follow the window", "error", err)
		}
	}
}

func hasSession(sessions []tmux.SessionInfo, name string) bool {
	for _, s := range sessions {
		if s.Name == name {
			return true
		}
	}
	return false
}

func hasSessionID(sessions []tmux.SessionInfo, id string) bool {
	for _, s := range sessions {
		if s.ID == id {
			return true
		}
	}
	return false
}

// pumpOutput copies the PTY to the console in binary frames of at most 32 KiB, gathering for at most OutputGather,
// so that a burst of small writes is one frame.
func (h *Handler) pumpOutput(ctx context.Context, conn *websocket.Conn, ptmx *os.File) {
	chunks := make(chan []byte, 16)
	go func() {
		defer close(chunks)
		buf := make([]byte, protocol.MaxRelayOutputFrame)
		for {
			n, err := ptmx.Read(buf)
			if n > 0 {
				chunk := append([]byte(nil), buf[:n]...)
				select {
				case chunks <- chunk:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	for first := range chunks {
		frame := first
		timer := time.NewTimer(h.cfg.Timing.OutputGather)
	gather:
		for len(frame) < protocol.MaxRelayOutputFrame {
			select {
			case more, ok := <-chunks:
				if !ok {
					break gather
				}
				if len(frame)+len(more) > protocol.MaxRelayOutputFrame {
					if !h.writeOutput(ctx, conn, frame) {
						timer.Stop()
						return
					}
					frame = more
					continue
				}
				frame = append(frame, more...)
			case <-timer.C:
				break gather
			}
		}
		timer.Stop()
		if !h.writeOutput(ctx, conn, frame) {
			return
		}
	}
}

func (h *Handler) writeOutput(ctx context.Context, conn *websocket.Conn, frame []byte) bool {
	return conn.Write(ctx, websocket.MessageBinary, frame) == nil
}

// pumpInput reads the console's frames: binary frames are keystrokes for the PTY (dropped for a read-only attach,
// where tmux's -r ignores them too), and a resize frame sets the PTY's size (not for a read-only attach, whose PTY
// follows the session's window).
func (h *Handler) pumpInput(ctx context.Context, conn *websocket.Conn, ptmx *os.File, sizer *ptySizer, readOnly bool) error {
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		switch kind {
		case websocket.MessageBinary:
			if readOnly {
				continue
			}
			if _, err := ptmx.Write(data); err != nil {
				return err
			}
		case websocket.MessageText:
			frame, err := protocol.DecodeConsoleFrame(data)
			if err != nil {
				h.cfg.Logger.Debug("an attach relay got a frame it does not understand", "error", err)
				continue
			}
			// A read-only client does not size the window, and its PTY follows the window instead.
			if resize, ok := frame.(protocol.Resize); ok && !readOnly {
				if err := sizer.Setsize(&pty.Winsize{Cols: uint16(resize.Cols), Rows: uint16(resize.Rows)}); err != nil {
					h.cfg.Logger.Debug("the PTY could not be resized", "error", err)
				}
			}
		}
	}
}

// ptySizer sets an attach PTY's window size and closes it, one at a time: pty.Setsize reads the file's raw
// descriptor, which Close releases, so a resize racing the close could reach a closed or reused descriptor.
type ptySizer struct {
	mu     sync.Mutex
	f      *os.File
	closed bool
}

// Setsize sets the PTY's window size, or reports os.ErrClosed once the PTY is closed.
func (s *ptySizer) Setsize(size *pty.Winsize) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return os.ErrClosed
	}
	return pty.Setsize(s.f, size)
}

// Close closes the PTY once; later calls return nil.
func (s *ptySizer) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	return s.f.Close()
}
