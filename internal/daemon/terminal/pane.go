package terminal

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// paneTerm is one pane as the pane view reads and types into it, whichever server it is on. The console's server
// addresses a pane by its session's name and every other server by the tmux target of the row.
type paneTerm struct {
	lane       string
	generation int
	screen     func(ctx context.Context) (string, error)
	history    func(ctx context.Context, lines int) (tmux.Scrollback, error)
	typing     func(ctx context.Context, text string) error
	keys       func(ctx context.Context, keys ...string) error
}

// paneOf returns the terminal of a pane relay's item. On the console's server the session is the one whose @lab_lane is
// the relay's lane, found with one listing when the relay opens, and addressed by its ID from then on: the relay
// reads its screen every 200 milliseconds and types the owner's input, and a rename of the session changes neither.
// tmux.ErrNotFound means the session is not there.
func (h *Handler) paneOf(ctx context.Context, item protocol.RelayItem) (paneTerm, error) {
	if item.TmuxConsole {
		if h.tmuxMissing() {
			return paneTerm{}, tmux.ErrNoTmux
		}
		session, err := h.targetSession(ctx, item)
		if err != nil {
			return paneTerm{}, err
		}
		id, c := session.ID, h.console
		return paneTerm{
			screen:  func(ctx context.Context) (string, error) { return c.Screen(ctx, id) },
			history: func(ctx context.Context, n int) (tmux.Scrollback, error) { return c.History(ctx, id, n) },
			typing:  func(ctx context.Context, text string) error { return c.Type(ctx, id, text) },
			keys:    func(ctx context.Context, keys ...string) error { return c.Keys(ctx, id, keys...) },
		}, nil
	}
	o, err := h.observer(item.TmuxSocket)
	if err != nil {
		return paneTerm{}, err
	}
	target := item.TmuxTarget
	return paneTerm{
		screen:  func(ctx context.Context) (string, error) { return o.Screen(ctx, target) },
		history: func(ctx context.Context, n int) (tmux.Scrollback, error) { return o.History(ctx, target, n) },
		typing:  func(ctx context.Context, text string) error { return o.Type(ctx, target, text) },
		keys:    func(ctx context.Context, keys ...string) error { return o.Keys(ctx, target, keys...) },
	}, nil
}

// inputQueue is how many input requests a pane relay holds while it types the one before.
const inputQueue = 16

// servePane is the pane relay: the screen of a session every PaneInterval, sent only when its digest changes, and
// the owner's input and scrollback requests (terminal.md, "Pane view").
func (h *Handler) servePane(ctx context.Context, item protocol.RelayItem, conn *websocket.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	term, err := h.paneOf(ctx, item)
	if errors.Is(err, tmux.ErrNotFound) {
		// The session is gone: there is no screen to show, and no reason to keep the relay.
		if item.TerminalID == "" {
			_ = sendFrame(ctx, conn, protocol.NewLane(item.LaneID, item.Generation, protocol.StateEnded))
		}
		h.finish(ctx, conn, protocol.ExitNotFound, "")
		return
	}
	if err != nil {
		h.finish(ctx, conn, protocol.ExitError, "atcd cannot read this pane")
		return
	}

	requests := make(chan protocol.Frame, inputQueue)
	readErr := make(chan error, 1)
	go func() { readErr <- h.readPaneFrames(ctx, conn, requests) }()
	term.lane, term.generation = item.LaneID, item.Generation
	go h.servePaneRequests(ctx, conn, term, requests)

	ticker := time.NewTicker(h.cfg.Timing.PaneInterval)
	defer ticker.Stop()
	var last [sha256.Size]byte
	sent := false
	for {
		screen, err := term.screen(ctx)
		switch {
		case err == nil:
			if digest := sha256.Sum256([]byte(screen)); !sent || digest != last {
				if err := sendFrame(ctx, conn, protocol.Screen{Type: protocol.FrameScreen, TerminalID: item.TerminalID, LaneID: item.LaneID, Generation: item.Generation, Screen: screen}); err != nil {
					if ctx.Err() == nil {
						h.cfg.Logger.Debug("a pane relay could not send a screen", "error", err)
					}
					return
				}
				last, sent = digest, true
			}
		case errors.Is(err, tmux.ErrNotFound):
			// The session is gone: there is no screen to show, and no reason to keep the relay.
			if item.TerminalID == "" {
				_ = sendFrame(ctx, conn, protocol.NewLane(item.LaneID, item.Generation, protocol.StateEnded))
			}
			h.finish(ctx, conn, protocol.ExitNotFound, "")
			return
		case ctx.Err() != nil:
			return
		default:
			h.cfg.Logger.Debug("a pane could not be read", "lane", item.LaneID, "error", err)
		}
		select {
		case <-ctx.Done():
			_ = conn.Close(websocket.StatusGoingAway, "")
			return
		case err := <-readErr:
			if ctx.Err() == nil {
				h.cfg.Logger.Debug("a pane relay ended", "lane", item.LaneID, "error", err)
			}
			_ = conn.Close(websocket.StatusNormalClosure, "")
			return
		case <-ticker.C:
		}
	}
}

// readPaneFrames reads the console's frames and queues the requests. A frame atcd does not understand is dropped.
func (h *Handler) readPaneFrames(ctx context.Context, conn *websocket.Conn, requests chan<- protocol.Frame) error {
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		if kind != websocket.MessageText {
			continue
		}
		frame, err := protocol.DecodeConsoleFrame(data)
		if err != nil {
			h.cfg.Logger.Debug("a pane relay got a frame it does not understand", "error", err)
			continue
		}
		select {
		case requests <- frame:
		default:
			// More requests than a person types: refuse this one, so the console answers it and does not wait.
			reqID := ""
			switch f := frame.(type) {
			case protocol.Input:
				reqID = f.ReqID
			case protocol.Scrollback:
				reqID = f.ReqID
			case protocol.CommandEnter:
				reqID = f.ReqID
			}
			if reqID != "" {
				_ = sendFrame(ctx, conn, protocol.NewErrorFrame(reqID, "busy", "atcd has too many requests for this pane waiting"))
			}
		}
	}
}

// servePaneRequests carries out the console's requests in the order they came: typing must not interleave.
func (h *Handler) servePaneRequests(ctx context.Context, conn *websocket.Conn, term paneTerm, requests <-chan protocol.Frame) {
	for {
		select {
		case <-ctx.Done():
			return
		case frame := <-requests:
			switch f := frame.(type) {
			case protocol.Input:
				if err := h.invalidateIdle(term.lane, term.generation); err != nil {
					if f.Command {
						// Nothing was typed: the console may try the command again.
						err = commandNotTyped{err}
					}
					h.answer(ctx, conn, f.ReqID, err)
					continue
				}
				if f.Clear {
					cleared, err := tmux.ClearInput(ctx, term.screen, term.keys)
					if err != nil {
						if errors.Is(err, tmux.ErrCommandInput) {
							failure := protocol.NewErrorFrame(f.ReqID, "command_input", err.Error())
							failure.Cleared = cleared
							_ = sendFrame(ctx, conn, failure)
						} else {
							h.answer(ctx, conn, f.ReqID, err)
						}
					} else {
						ack := protocol.NewAck(f.ReqID)
						ack.Cleared = cleared
						_ = sendFrame(ctx, conn, ack)
					}
				} else {
					h.answer(ctx, conn, f.ReqID, h.typeInto(ctx, term, f))
				}
			case protocol.Scrollback:
				h.sendScrollback(ctx, conn, term, f)
			case protocol.CommandEnter:
				h.answer(ctx, conn, f.ReqID, h.enterCommand(ctx, term, f))
			}
		}
	}
}

// answer acknowledges a request, or reports why it failed.
func (h *Handler) answer(ctx context.Context, conn *websocket.Conn, reqID string, err error) {
	var frame protocol.Frame
	switch {
	case err == nil:
		frame = protocol.NewAck(reqID)
	case errors.Is(err, tmux.ErrNotFound):
		frame = protocol.NewErrorFrame(reqID, "not_found", "the pane is gone")
	case errors.As(err, new(commandNotTyped)):
		// Nothing reached the pane: the console may try again (worker-protocol.md, "Pane relay frames").
		frame = protocol.NewErrorFrame(reqID, protocol.PaneCodeCommandNotTyped, err.Error())
	case errors.Is(err, tmux.ErrCommandNoEnter):
		frame = protocol.NewErrorFrame(reqID, protocol.PaneCodeCommandNoEnter, err.Error())
	case errors.Is(err, tmux.ErrCommandSubmit):
		frame = protocol.NewErrorFrame(reqID, "command_submit", tmux.ErrCommandSubmit.Error())
	case errors.Is(err, tmux.ErrCommandInput):
		frame = protocol.NewErrorFrame(reqID, "command_input", err.Error())
	case errors.Is(err, tmux.ErrTextTooLong):
		frame = protocol.NewErrorFrame(reqID, "invalid", "the text is too long for this pane")
	default:
		h.cfg.Logger.Warn("input to a pane failed", "error", err)
		frame = protocol.NewErrorFrame(reqID, "failed", "atcd could not type into the pane")
	}
	if err := sendFrame(ctx, conn, frame); err != nil && ctx.Err() == nil {
		h.cfg.Logger.Debug("an answer could not be sent", "error", err)
	}
}

// typeInto types the text of an input, waits EnterDelay when keys follow it, so that the CLI reads the text as
// typing and not as a paste, and then presses the keys.
func (h *Handler) typeInto(ctx context.Context, term paneTerm, in protocol.Input) error {
	if in.Command {
		typed := false
		typing := func(ctx context.Context, text string) error {
			typed = true
			return term.typing(ctx, text)
		}
		err := tmux.SendCommand(ctx, term.screen, typing, term.keys, in.Text, h.cfg.Timing.EnterDelay)
		if err != nil && !typed {
			return commandNotTyped{err}
		}
		return err
	}
	if in.Text != "" {
		if err := term.typing(ctx, in.Text); err != nil {
			return err
		}
		if len(in.Keys) > 0 && !h.sleep(ctx, h.cfg.Timing.EnterDelay) {
			return ctx.Err()
		}
	}
	if len(in.Keys) > 0 {
		return term.keys(ctx, in.Keys...)
	}
	return nil
}

// sendScrollback answers a scrollback request with the newest lines that fit one WebSocket message.
func (h *Handler) sendScrollback(ctx context.Context, conn *websocket.Conn, term paneTerm, req protocol.Scrollback) {
	history, err := term.history(ctx, req.Lines)
	if err != nil {
		h.answer(ctx, conn, req.ReqID, err)
		return
	}
	lines := fitMessage(history.Lines, protocol.MaxRelayMessageBytes-4096)
	if err := sendFrame(ctx, conn, protocol.NewScrollbackResult(req.ReqID, lines, history.Size, history.Limit)); err != nil && ctx.Err() == nil {
		h.cfg.Logger.Debug("a scrollback could not be sent", "error", err)
	}
}

// fitMessage drops the oldest lines of text until it is at most limit bytes.
func fitMessage(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := len(text) - limit
	if text[cut-1] == '\n' {
		return text[cut:]
	}
	if nl := strings.IndexByte(text[cut:], '\n'); nl >= 0 {
		return text[cut+nl+1:]
	}
	return ""
}

// commandNotTyped is a command refusal from before its first keystroke: the pane holds nothing of it, so the
// console may try it again. A refusal after typing began keeps its own code: the text may be in the input.
type commandNotTyped struct{ err error }

func (e commandNotTyped) Error() string { return "nothing was typed: " + e.err.Error() }
func (e commandNotTyped) Unwrap() error { return e.err }

// enterCommand carries out a guarded Enter (command_enter): one Enter on a command left unsent, only in the relay's
// own generation and only while the screen shows exactly the command above an idle prompt (tmux.EnterCommand).
// Anything else answers tmux.ErrCommandNoEnter, and no key is sent.
func (h *Handler) enterCommand(ctx context.Context, term paneTerm, f protocol.CommandEnter) error {
	if f.Generation != term.generation {
		return fmt.Errorf("%w (the session is in generation %d, not %d)", tmux.ErrCommandNoEnter, term.generation, f.Generation)
	}
	if err := h.invalidateIdle(term.lane, term.generation); err != nil {
		return errors.Join(tmux.ErrCommandNoEnter, err)
	}
	return tmux.EnterCommand(ctx, term.screen, term.keys, f.Text)
}
