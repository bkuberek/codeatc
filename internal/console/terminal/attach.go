package terminal

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
)

// relayTarget keeps owner-only terminals separate from lane lookups used by agents.
type relayTarget struct {
	LaneID, TerminalID, Kind string
	Generation               int
	TmuxSocket, TmuxTarget   *string
	TmuxConsole              bool
}

func (m *Module) viewable(ctx context.Context, laneID, terminalID string) (relayTarget, store.Machine, error) {
	st := m.routes.Store()
	var target relayTarget
	var machineID string
	if terminalID != "" {
		t, err := st.GetTerminal(ctx, terminalID)
		if err != nil {
			return target, store.Machine{}, err
		}
		switch t.State {
		case "pending":
			return target, store.Machine{}, protocol.NewError(protocol.CodeTerminalPending, "the terminal is opening")
		case "closed":
			return target, store.Machine{}, protocol.NewError(protocol.CodeTerminalClosed, "the terminal has closed")
		}
		machineID = t.MachineID
		socket := "codeatc" // tmux.ConsoleSocket: atcd finds the terminal on either console server
		target = relayTarget{TerminalID: t.ID, TmuxTarget: t.TmuxTarget, TmuxConsole: true, TmuxSocket: &socket}
	} else {
		s, err := st.GetSession(ctx, laneID)
		if err != nil {
			return target, store.Machine{}, err
		}
		machineID = s.MachineID
		switch {
		case s.State == store.StateEnded:
			return target, store.Machine{}, protocol.NewError(protocol.CodeLaneEnded, "the session has ended")
		case deref(s.TmuxTarget) == "" || deref(s.TmuxSocket) == "":
			return target, store.Machine{}, protocol.NewError(protocol.CodeNoPane, "the session has no tmux pane to attach to")
		}
		target = relayTarget{LaneID: s.LaneID, Generation: s.Generation, Kind: s.Kind, TmuxTarget: s.TmuxTarget, TmuxSocket: s.TmuxSocket, TmuxConsole: s.TmuxConsole}
	}
	machine, err := st.GetMachine(ctx, machineID)
	if err == nil && (machine.Revoked() || !machine.Reachable) {
		err = protocol.NewError(protocol.CodeMachineUnreachable, "the machine is not reachable")
	}
	return target, machine, err
}

// attach is the browser's route to a session's terminal (terminal.md, "Attach relay"). The checks come before the
// upgrade, so a refusal is an ordinary error answer; after it, the relay is requested through desired state, the
// browser's socket waits for atcd to open its half, and the two are joined.
func (m *Module) attach(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	params, err := protocol.ParseAttachParams(r.URL.Query())
	if err != nil {
		return err
	}
	s, machine, err := m.viewable(r.Context(), r.PathValue("lane_id"), r.PathValue("terminal_id"))
	if err != nil {
		return err
	}
	if params.NeedsConfirmation(s.Kind) {
		return protocol.NewError(protocol.CodeObservedConfirmationRequired, "an interactive attach to an observed session needs confirm=%s", protocol.ConfirmObserved)
	}
	rel, err := m.reserve(machine, s, protocol.RelayAttach, params)
	if err != nil {
		return err
	}
	if err := m.request(r.Context(), rel); err != nil {
		return err
	}

	clearDeadlines(w)
	// The gate of the route has compared the Origin header with the console's own origin, which is why the
	// library's own check, which compares it with the Host header that tailscale serve passes on, is off.
	browser, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols: []string{protocol.SubprotocolAttach}, InsecureSkipVerify: true,
	})
	if err != nil {
		rel.finish(protocol.CloseRelayFailed, "the browser did not upgrade")
		return nil
	}
	browser.SetReadLimit(protocol.MaxRelayMessageBytes)
	if browser.Subprotocol() != protocol.SubprotocolAttach {
		rel.finish(protocol.CloseRelayFailed, "no attach subprotocol")
		_ = browser.Close(websocket.StatusProtocolError, "the attach socket speaks "+protocol.SubprotocolAttach)
		return nil
	}
	m.bridge(r.Context(), browser, rel, params.ReadOnly)
	return nil
}

// endOfAttach is how an attach ended, as the first of the two directions to end saw it.
type endOfAttach struct {
	// browserGone says the browser's socket closed or failed, daemonGone that atcd's did, and otherwise atcd ended
	// the attach itself and code is how the browser is told.
	browserGone, daemonGone bool
	code                    websocket.StatusCode
}

// bridge joins a browser's attach socket to the relay's: terminal bytes go both ways, a resize goes to atcd, and the
// way the relay ends decides how the browser's socket is closed (terminal.md, "Attach relay"). It returns when
// the attach is over.
//
// Reads and writes of the two sockets use a context that is never canceled: the WebSocket library closes a socket
// whose read or write is canceled, and the close code of the browser's socket is how the page learns why the attach
// ended. A socket ends its reader by being closed.
func (m *Module) bridge(session context.Context, browser *websocket.Conn, rel *relay, readOnly bool) {
	log := m.routes.Logger().With("lane", rel.laneID, "relay", rel.id)
	closing := m.routes.Closing()

	wait := time.NewTimer(m.opts.openWait)
	defer wait.Stop()
	select {
	case <-rel.opened:
	case <-wait.C:
		// atcd did not open the relay in time: the machine is not answering.
		log.Warn("the attach relay was not opened in time")
		rel.finish(websocket.StatusCode(protocol.CloseMachineUnreachable), "the machine did not open the relay")
		_ = browser.Close(websocket.StatusCode(protocol.CloseMachineUnreachable), "the machine did not answer")
		return
	case <-rel.done:
		code, reason := rel.ended()
		_ = browser.Close(code, reason)
		return
	case <-closing:
		rel.finish(websocket.StatusGoingAway, "the console is shutting down")
		_ = browser.Close(websocket.StatusGoingAway, "the console is shutting down")
		return
	case <-session.Done():
		code := sessionEndCode(session)
		rel.finish(code, closeReason(code))
		_ = browser.Close(code, closeReason(code))
		return
	}
	daemon := rel.daemon()

	keepalive, stopKeepalive := context.WithCancel(context.Background())
	defer stopKeepalive()
	// silent is closed when atcd's socket stopped answering pings, before KeepAlive closes the socket, which the
	// pump reads as the socket ending: so this is how the end is told from atcd closing it of its own accord, and it
	// is closed by the time the pump sees the end.
	silent := make(chan struct{})
	go func() { _ = link.KeepAliveEvery(keepalive, browser, m.opts.pingEvery, m.opts.pongWithin) }()
	go func() {
		_ = link.KeepAliveEvery(keepalive, daemon, m.opts.pingEvery, m.opts.pongWithin, func() { close(silent) })
	}()

	ctx := context.Background()
	ends := make(chan endOfAttach, 2)
	// decided is set once the end is decided: the pumps then forward nothing, whatever the sockets still hold.
	var decided atomic.Bool
	var pumps sync.WaitGroup
	pumps.Add(2)
	go func() {
		// atcd to the browser: terminal bytes, the window's size, and the exit frame that says how the attach ended.
		defer pumps.Done()
		for {
			kind, data, err := daemon.Read(ctx)
			if err != nil {
				ends <- endOfAttach{daemonGone: true}
				return
			}
			if decided.Load() {
				return
			}
			switch kind {
			case websocket.MessageBinary:
				if err := browser.Write(ctx, websocket.MessageBinary, data); err != nil {
					ends <- endOfAttach{browserGone: true}
					return
				}
			case websocket.MessageText:
				frame, err := protocol.DecodeDaemonFrame(data)
				if err != nil {
					log.Debug("atcd sent a frame the console does not understand", "error", err)
					continue
				}
				switch f := frame.(type) {
				case protocol.Exit:
					ends <- endOfAttach{code: closeCodeFor(f.Reason)}
					return
				case protocol.Size:
					// The window's size, for a read-only viewer that sizes its terminal to it.
					if err := browser.Write(ctx, websocket.MessageText, data); err != nil {
						ends <- endOfAttach{browserGone: true}
						return
					}
				}
			}
		}
	}()
	go func() {
		// The browser to atcd: keystrokes (not from a read-only viewer) and resize frames.
		defer pumps.Done()
		for {
			kind, data, err := browser.Read(ctx)
			if err != nil {
				ends <- endOfAttach{browserGone: true}
				return
			}
			if decided.Load() {
				return
			}
			switch kind {
			case websocket.MessageBinary:
				if readOnly {
					continue
				}
				if err := daemon.Write(ctx, websocket.MessageBinary, data); err != nil {
					ends <- endOfAttach{daemonGone: true}
					return
				}
			case websocket.MessageText:
				frame, err := protocol.DecodeConsoleFrame(data)
				if err != nil {
					continue
				}
				if resize, ok := frame.(protocol.Resize); ok {
					if out, err := protocol.EncodeFrame(resize); err == nil {
						if err := daemon.Write(ctx, websocket.MessageText, out); err != nil {
							ends <- endOfAttach{daemonGone: true}
							return
						}
					}
				}
			}
		}
	}()

	var end endOfAttach
	select {
	case end = <-ends:
	case <-closing:
		end = endOfAttach{code: websocket.StatusGoingAway}
	case <-session.Done():
		end = endOfAttach{code: sessionEndCode(session)}
	}
	decided.Store(true)
	stopKeepalive()

	switch {
	case end.browserGone:
		// The tab closed: atcd ends its tmux client, and the session keeps running.
		_ = daemon.Close(websocket.StatusNormalClosure, "")
		rel.finish(websocket.StatusNormalClosure, "")
	case end.daemonGone:
		code := websocket.StatusCode(protocol.CloseRelayFailed)
		select {
		case <-silent:
			code = websocket.StatusCode(protocol.CloseMachineUnreachable)
		default:
		}
		if relayCode, _ := rel.ended(); relayCode != 0 {
			code = relayCode
		}
		_ = browser.Close(code, closeReason(code))
		rel.finish(code, closeReason(code))
	default:
		// Both sockets close at once: a browser that never answers the close (the library waits up to 5 s for it)
		// must not keep atcd's socket open, so atcd's closes whether or not the browser answers.
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = daemon.Close(websocket.StatusNormalClosure, "")
		}()
		_ = browser.Close(end.code, closeReason(end.code))
		<-done
		rel.finish(end.code, closeReason(end.code))
	}
	pumps.Wait()
}

// closeReason is the text that goes with a close code of the attach socket.
func closeReason(code websocket.StatusCode) string {
	switch code {
	case websocket.StatusCode(protocol.CloseNormal):
		return "detached"
	case websocket.StatusCode(protocol.CloseSignedOut):
		return "the owner signed out or the sign-in expired"
	case websocket.StatusCode(protocol.CloseSessionEnded):
		return "the session ended"
	case websocket.StatusCode(protocol.CloseMachineUnreachable):
		return "the machine is unreachable"
	case websocket.StatusGoingAway:
		return "the console is shutting down"
	}
	return "the relay failed"
}

// sessionEndCode is the close code of an attach whose request context ended: 4401 when the owner's sign-in session
// ended (sign-out or expiry), so that the page sends the owner to sign in, else going away.
func sessionEndCode(session context.Context) websocket.StatusCode {
	if errors.Is(context.Cause(session), console.ErrSessionEnded) {
		return websocket.StatusCode(protocol.CloseSignedOut)
	}
	return websocket.StatusGoingAway
}
