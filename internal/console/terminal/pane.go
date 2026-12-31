package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
)

// ErrCommandDispatched marks an ambiguous command attempt. Once a WebSocket write
// starts, the daemon may have received it even when no acknowledgement arrives.
var ErrCommandDispatched = errors.New("the command may not have been submitted; check the screen before trying again")

// CommandStage says how far a failed command attempt is known to have got (terminal.md, "Slash command input").
type CommandStage int

const (
	// CommandUnknown: the request may have reached atcd, but no answer says what it did (a lost answer, a closed
	// relay or a timeout after the write began, or an answer the console does not know).
	CommandUnknown CommandStage = iota
	// CommandNotTyped: nothing of the command reached the pane. The relay never took the request, atcd's request
	// queue was full, atcd refused it before its first keystroke (command_not_typed), or the pane is gone.
	CommandNotTyped
	// CommandTyped: atcd began typing the command and sent no Enter (command_input, or a failure while typing).
	CommandTyped
	// CommandEntered: atcd sent the command's Enter, and its submission was not confirmed (command_submit).
	CommandEntered
)

// CommandError is a failed command attempt, with how far it got.
type CommandError struct {
	Stage CommandStage
	Err   error
}

func (e *CommandError) Error() string { return e.Err.Error() }
func (e *CommandError) Unwrap() error { return e.Err }

// CommandStageOf says how far a failed command attempt got: CommandUnknown when its error does not say.
func CommandStageOf(err error) CommandStage {
	var failure *CommandError
	if errors.As(err, &failure) {
		return failure.Stage
	}
	return CommandUnknown
}

// commandDispatchError puts the warning in the protocol detail, not only in the
// error chain: the HTTP router serializes the first nested protocol.Error.
func commandDispatchError(cause error) error {
	message := "the command may already have been submitted; do not retry automatically. Check with atc screen, then use atc answer -key Enter only if the command text is still there"
	var refused *protocol.Error
	if errors.As(cause, &refused) {
		message += ". " + refused.Detail.Message
	}
	return errors.Join(ErrCommandDispatched, protocol.NewError(protocol.CodeCommandUnconfirmed, "%s", message), cause)
}

// paneHub is the one `pane` relay that all viewers of a session share (terminal.md, "Pane view"): it keeps the last
// screen for a viewer that comes later, hands every viewer the screens as they change, and carries the requests of
// the owner's input and scrollback to atcd and the answers back. It closes IdleClose after its last viewer left.
type paneHub struct {
	m          *Module
	key        string
	laneID     string
	generation int
	rel        *relay

	// ready is closed when the relay is open or failed, and err says which.
	ready chan struct{}
	err   error

	mu      sync.Mutex
	viewers int
	idle    *time.Timer
	subs    map[*subscriber]struct{}
	last    protocol.Frame
	pending map[string]chan protocol.Frame
	closed  bool
	over    chan struct{}
	nextReq int
}

// subscriber is one viewer's stream of frames. A viewer that reads slowly loses the old frames, never the newest.
type subscriber struct{ frames chan protocol.Frame }

// paneKey names the hub of a session's generation.
func paneKey(laneID string, generation int) string { return fmt.Sprintf("%s/%d", laneID, generation) }

// acquirePane returns the pane hub of a session with a viewer counted on it, opening the relay when none is open.
// The caller releases the hub when its viewer leaves.
func (m *Module) acquirePane(ctx context.Context, s relayTarget, machine store.Machine) (*paneHub, error) {
	key := paneKey(s.LaneID, s.Generation)
	if s.TerminalID != "" {
		key = "terminal/" + s.TerminalID
	}
	m.mu.Lock()
	if hub, ok := m.panes[key]; ok && hub.join() {
		m.mu.Unlock()
		return hub, hub.waitReady(ctx)
	}
	rel, err := m.reserveLocked(machine, s, protocol.RelayPane, protocol.AttachParams{})
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	hub := &paneHub{
		m: m, key: key, laneID: s.LaneID, generation: s.Generation, rel: rel, ready: make(chan struct{}),
		viewers: 1, subs: map[*subscriber]struct{}{}, pending: map[string]chan protocol.Frame{}, over: make(chan struct{}),
	}
	m.panes[key] = hub
	m.mu.Unlock()

	if err := m.request(ctx, rel); err != nil {
		hub.fail(err)
		return nil, err
	}
	go hub.run()
	return hub, hub.waitReady(ctx)
}

// join counts a viewer on a hub that is still open.
func (h *paneHub) join() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false
	}
	h.viewers++
	h.stopIdle()
	return true
}

// waitReady waits until the hub's relay is open. A hub that failed is released.
func (h *paneHub) waitReady(ctx context.Context) error {
	select {
	case <-h.ready:
	case <-ctx.Done():
		h.release()
		return ctx.Err()
	}
	if h.err != nil {
		h.release()
		return h.err
	}
	return nil
}

// run waits for atcd to open the relay, reads its frames until it ends, and then closes the hub.
func (h *paneHub) run() {
	m := h.m
	wait := time.NewTimer(m.opts.openWait)
	defer wait.Stop()
	select {
	case <-h.rel.opened:
	case <-wait.C:
		h.rel.finish(websocket.StatusCode(protocol.CloseMachineUnreachable), "the machine did not open the relay")
		h.fail(protocol.NewError(protocol.CodeMachineUnreachable, "the session's machine did not open the pane relay"))
		return
	case <-h.rel.done:
		h.fail(protocol.NewError(protocol.CodeMachineUnreachable, "the pane relay was closed before it opened"))
		return
	case <-m.routes.Closing():
		h.rel.finish(websocket.StatusGoingAway, "the console is shutting down")
		h.fail(protocol.NewError(protocol.CodeMachineUnreachable, "the console is shutting down"))
		return
	}
	conn := h.rel.daemon()
	close(h.ready)

	keepalive, stop := context.WithCancel(context.Background())
	defer stop()
	go func() {
		if err := link.KeepAliveEvery(keepalive, conn, m.opts.pingEvery, m.opts.pongWithin); err != nil && keepalive.Err() == nil {
			m.routes.Logger().Warn("a pane relay stopped answering", "lane", h.laneID)
		}
	}()
	go func() {
		select {
		case <-m.routes.Closing():
			h.rel.finish(websocket.StatusGoingAway, "the console is shutting down")
		case <-h.over:
		}
	}()
	for {
		kind, data, err := conn.Read(context.Background())
		if err != nil {
			break
		}
		if kind != websocket.MessageText {
			continue
		}
		frame, err := protocol.DecodeDaemonFrame(data)
		if err != nil {
			m.routes.Logger().Debug("atcd sent a pane frame the console does not understand", "error", err)
			continue
		}
		if exit := h.handle(frame); exit {
			break
		}
	}
	stop()
	h.close()
}

// handle routes one frame of atcd: a screen or a lane goes to the viewers, an answer to the request waiting for it.
// It reports whether atcd ended the relay.
func (h *paneHub) handle(frame protocol.Frame) bool {
	switch f := frame.(type) {
	case protocol.Screen, protocol.Lane:
		h.mu.Lock()
		h.last = f
		for sub := range h.subs {
			sub.push(f)
		}
		h.mu.Unlock()
	case protocol.Ack:
		h.answer(f.ReqID, f)
	case protocol.ErrorFrame:
		if f.ReqID != "" {
			h.answer(f.ReqID, f)
		}
	case protocol.ScrollbackResult:
		h.answer(f.ReqID, f)
	case protocol.Exit:
		return true
	}
	return false
}

func (h *paneHub) answer(reqID string, frame protocol.Frame) {
	h.mu.Lock()
	ch, ok := h.pending[reqID]
	delete(h.pending, reqID)
	h.mu.Unlock()
	if ok {
		ch <- frame
	}
}

// push hands a frame to a viewer, dropping the oldest it has not read when it is behind.
func (s *subscriber) push(f protocol.Frame) {
	for {
		select {
		case s.frames <- f:
			return
		default:
		}
		select {
		case <-s.frames:
		default:
		}
	}
}

// subscribe starts a viewer's stream, which opens with the last frame atcd sent.
func (h *paneHub) subscribe() (*subscriber, func()) {
	sub := &subscriber{frames: make(chan protocol.Frame, 8)}
	h.mu.Lock()
	h.subs[sub] = struct{}{}
	if h.last != nil {
		sub.push(h.last)
	}
	h.mu.Unlock()
	return sub, func() {
		h.mu.Lock()
		delete(h.subs, sub)
		h.mu.Unlock()
	}
}

// request sends a frame atcd answers (an input or a scrollback), and waits for the answer.
func (h *paneHub) request(ctx context.Context, build func(reqID string) protocol.Frame) (protocol.Frame, error) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, protocol.NewError(protocol.CodeMachineUnreachable, "the pane relay is closed")
	}
	h.nextReq++
	reqID := fmt.Sprintf("r%d", h.nextReq)
	ch := make(chan protocol.Frame, 1)
	h.pending[reqID] = ch
	h.mu.Unlock()
	forget := func() {
		h.mu.Lock()
		delete(h.pending, reqID)
		h.mu.Unlock()
	}

	frame := build(reqID)
	data, err := protocol.EncodeFrame(frame)
	if err != nil {
		forget()
		return nil, protocol.Invalid("%s", err.Error())
	}
	conn := h.rel.daemon()
	if conn == nil {
		forget()
		return nil, protocol.NewError(protocol.CodeMachineUnreachable, "the pane relay is not open")
	}
	ambiguous := func(err error) error {
		switch f := frame.(type) {
		case protocol.Input:
			if f.Command {
				return commandDispatchError(err)
			}
		case protocol.CommandEnter:
			// atcd may have pressed the Enter.
			return commandDispatchError(err)
		}
		return err
	}
	writeCtx, cancel := context.WithTimeout(ctx, h.m.opts.requestWait)
	defer cancel()
	if err := conn.Write(writeCtx, websocket.MessageText, data); err != nil {
		forget()
		return nil, ambiguous(protocol.NewError(protocol.CodeMachineUnreachable, "the machine did not take the request"))
	}
	timer := time.NewTimer(h.m.opts.requestWait)
	defer timer.Stop()
	select {
	case frame := <-ch:
		return frame, nil
	case <-timer.C:
		forget()
		return nil, ambiguous(protocol.NewError(protocol.CodeMachineUnreachable, "the machine did not answer"))
	case <-h.over:
		forget()
		return nil, ambiguous(protocol.NewError(protocol.CodeMachineUnreachable, "the pane relay closed"))
	case <-ctx.Done():
		forget()
		return nil, ambiguous(ctx.Err())
	}
}

// release counts a viewer out. The relay closes after IdleClose without one.
func (h *paneHub) release() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.viewers > 0 {
		h.viewers--
	}
	if h.viewers == 0 && !h.closed && h.idle == nil {
		h.idle = time.AfterFunc(h.m.opts.idleClose, h.closeIfIdle)
	}
}

func (h *paneHub) stopIdle() {
	if h.idle != nil {
		h.idle.Stop()
		h.idle = nil
	}
}

func (h *paneHub) closeIfIdle() {
	h.mu.Lock()
	idle := h.viewers == 0 && !h.closed
	h.mu.Unlock()
	if idle {
		h.rel.finish(websocket.StatusNormalClosure, "no viewer is left")
		h.close()
	}
}

// fail ends a hub whose relay never opened, for the viewers that wait for it.
func (h *paneHub) fail(err error) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.err = err
	close(h.ready)
	h.mu.Unlock()
	h.close()
}

// close drops the hub from the module, ends its viewers' streams and fails the requests that wait.
func (h *paneHub) close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	h.stopIdle()
	close(h.over)
	h.mu.Unlock()
	h.rel.finish(websocket.StatusNormalClosure, "")
	h.m.mu.Lock()
	if h.m.panes[h.key] == h {
		delete(h.m.panes, h.key)
	}
	h.m.mu.Unlock()
}

// paneStream is `GET /v1/panes/{lane_id}`: the session's screen as server-sent events, one `screen` event each time it
// changes (or a `lane` event while there is no screen), and a comment after PaneKeepalive of silence.
func (m *Module) paneStream(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	s, machine, err := m.viewable(r.Context(), r.PathValue("lane_id"), r.PathValue("terminal_id"))
	if err != nil {
		return err
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		return protocol.NewError(protocol.CodeInternal, "the connection cannot stream")
	}
	hub, err := m.acquirePane(r.Context(), s, machine)
	if err != nil {
		return err
	}
	defer hub.release()
	sub, unsubscribe := hub.subscribe()
	defer unsubscribe()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	silence := time.NewTimer(m.opts.paneKeepalive)
	defer silence.Stop()
	for {
		select {
		case frame := <-sub.frames:
			if err := writePaneEvent(w, frame); err != nil {
				return nil
			}
			flusher.Flush()
			resetTimer(silence, m.opts.paneKeepalive)
		case <-silence.C:
			if _, err := fmt.Fprint(w, protocol.PaneStillHere); err != nil {
				return nil
			}
			flusher.Flush()
			silence.Reset(m.opts.paneKeepalive)
		case <-hub.over:
			return nil
		case <-r.Context().Done():
			return nil
		case <-m.routes.Closing():
			return nil
		}
	}
}

func resetTimer(t *time.Timer, d time.Duration) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
	t.Reset(d)
}

// writePaneEvent writes a screen or lane frame as a server-sent event of the pane stream.
func writePaneEvent(w http.ResponseWriter, frame protocol.Frame) error {
	var event string
	var payload any
	switch f := frame.(type) {
	case protocol.Screen:
		event, payload = protocol.PaneEventScreen, protocol.PaneScreen{LaneID: f.LaneID, Generation: f.Generation, Screen: f.Screen}
		if f.TerminalID != "" {
			payload = map[string]string{"terminal_id": f.TerminalID, "screen": f.Screen}
		}
	case protocol.Lane:
		event, payload = protocol.PaneEventLane, protocol.PaneLane{LaneID: f.LaneID, Generation: f.Generation, State: f.State}
	default:
		return nil
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
	return err
}

// paneInput is `POST /v1/panes/{lane_id}/input`: text or keys typed into a pane. An observed session needs
// ?confirm=observed.
func (m *Module) paneInput(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	var in protocol.PaneInput
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	observedConfirmed := r.URL.Query().Get("confirm") == protocol.ConfirmObserved
	if err := m.typeInto(r.Context(), r.PathValue("lane_id"), r.PathValue("terminal_id"), in, observedConfirmed); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Type types text or keys into a session's pane, as the owner's pane input does: the same checks, the same pane
// relay and the same input frame, which atcd types with tmux send-keys (terminal.md, "Pane view"). It returns once
// atcd acknowledged the input. An observed session needs observedConfirmed. The coordinators module types a
// worker's slash command (atc_command) through it, after its own checks.
func (m *Module) Type(ctx context.Context, laneID string, in protocol.PaneInput, observedConfirmed bool) error {
	return m.typeInto(ctx, laneID, "", in, observedConfirmed)
}

// typeInto types an input; a failed command says how far it got (CommandError).
func (m *Module) typeInto(ctx context.Context, laneID, terminalID string, in protocol.PaneInput, observedConfirmed bool) error {
	stage, err := m.typeIntoPane(ctx, laneID, terminalID, in, observedConfirmed)
	if err != nil && in.Command {
		return &CommandError{Stage: stage, Err: err}
	}
	return err
}

func (m *Module) typeIntoPane(ctx context.Context, laneID, terminalID string, in protocol.PaneInput, observedConfirmed bool) (CommandStage, error) {
	action, err := in.Action()
	if err != nil {
		return CommandNotTyped, protocol.Invalid("%s", err.Error())
	}
	s, machine, err := m.viewable(ctx, laneID, terminalID)
	if err != nil {
		return CommandNotTyped, err
	}
	if s.Kind == store.KindObserved && !observedConfirmed {
		return CommandNotTyped, protocol.NewError(protocol.CodeObservedConfirmationRequired, "typing into an observed session needs confirm=%s", protocol.ConfirmObserved)
	}
	hub, err := m.acquirePane(ctx, s, machine)
	if err != nil {
		return CommandNotTyped, err
	}
	defer hub.release()
	answer, err := hub.request(ctx, func(reqID string) protocol.Frame { return action.Frame(reqID) })
	switch {
	case errors.Is(err, ErrCommandDispatched):
		// The request may have reached atcd, but no answer says what it did.
		return CommandUnknown, err
	case err != nil:
		return CommandNotTyped, err
	}
	switch f := answer.(type) {
	case protocol.Ack:
		return 0, nil
	case protocol.ErrorFrame:
		err := paneError(f)
		stage := commandStageOf(f.Code)
		// Queue-full and a refusal before the first keystroke are explicit refusals before input handling. Other
		// command refusals may follow typing, so they must not trigger a resend.
		if in.Command && stage != CommandNotTyped {
			return stage, commandDispatchError(err)
		}
		return stage, err
	}
	err = protocol.NewError(protocol.CodeInternal, "atcd answered the input in a way the console does not know")
	if in.Command {
		return CommandUnknown, commandDispatchError(err)
	}
	return CommandUnknown, err
}

// commandStageOf is how far a command got that atcd refused with an error frame's code. An older atcd sends
// command_input, and failed, also for a refusal from before its first keystroke: the console takes both as typed,
// which only ever means a notice instead of a retry.
func commandStageOf(code string) CommandStage {
	switch code {
	case "busy", protocol.PaneCodeCommandNotTyped, "not_found":
		return CommandNotTyped
	case "command_input", "failed", "invalid":
		return CommandTyped
	case "command_submit":
		return CommandEntered
	}
	return CommandUnknown
}

// ScreenWait is how long Screen waits for atcd's first screen of a pane it just opened.
const ScreenWait = 5 * time.Second

// ansiSequence is an escape sequence of a screen: the colour and emphasis the pane view draws, and any other
// control sequence a screen holds.
var ansiSequence = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b[@-Z\\-_]`)

// Screen reads the bottom lines of the visible screen of a session's pane, as plain text with no blank line at its
// end, with the session's generation. It reads the screen the pane hub holds, which atcd sends each time the
// screen changes, so it is what the owner's pane view shows; the scrollback holds only what scrolled off above it,
// where a question or a dialog is not. The coordinators module reads a worker's dialog through it (atc_screen),
// after its own checks.
func (m *Module) Screen(ctx context.Context, laneID string, lines int) (protocol.PaneScreen, error) {
	s, machine, err := m.viewable(ctx, laneID, "")
	if err != nil {
		return protocol.PaneScreen{}, err
	}
	hub, err := m.acquirePane(ctx, s, machine)
	if err != nil {
		return protocol.PaneScreen{}, err
	}
	defer hub.release()
	sub, unsubscribe := hub.subscribe()
	defer unsubscribe()
	wait := time.NewTimer(ScreenWait)
	defer wait.Stop()
	for {
		select {
		case frame := <-sub.frames:
			switch f := frame.(type) {
			case protocol.Screen:
				return protocol.PaneScreen{LaneID: s.LaneID, Generation: s.Generation, Screen: bottomLines(f.Screen, lines)}, nil
			case protocol.Lane:
				return protocol.PaneScreen{}, protocol.NewError(protocol.CodeNoPane, "lane:%s has no screen to show: it is %s", s.LaneID, f.State)
			}
		case <-wait.C:
			return protocol.PaneScreen{}, protocol.NewError(protocol.CodeUnavailable, "the machine sent no screen of lane:%s", s.LaneID).WaitFor(time.Second)
		case <-ctx.Done():
			return protocol.PaneScreen{}, ctx.Err()
		}
	}
}

// bottomLines is the last lines of a screen without its escape sequences, and without the blank lines at its end.
func bottomLines(screen string, lines int) string {
	all := strings.Split(strings.TrimRight(ansiSequence.ReplaceAllString(screen, ""), " \r\n\t"), "\n")
	if lines > 0 && len(all) > lines {
		all = all[len(all)-lines:]
	}
	for i, line := range all {
		all[i] = strings.TrimRight(line, " \r")
	}
	return strings.Join(all, "\n")
}

// paneError maps an error frame of atcd to the answer of the owner's request.
func paneError(f protocol.ErrorFrame) error {
	switch f.Code {
	case protocol.PaneCodeCommandNotTyped:
		return protocol.NewError(protocol.CodeBusy, "%s", f.Message)
	case "command_input", "command_submit":
		message := f.Message
		if f.Cleared != "" {
			message += fmt.Sprintf(" (cleared input: %q)", f.Cleared)
		}
		err := protocol.NewError(protocol.CodeBusy, "%s", message)
		err.Detail.Cleared = f.Cleared
		return err
	case "not_found":
		return protocol.NewError(protocol.CodeNoPane, "the pane is gone")
	case "invalid":
		return protocol.Invalid("%s", f.Message)
	}
	return protocol.NewError(protocol.CodeUnavailable, "the machine could not do it").WaitFor(time.Second)
}

// paneScrollback is `GET /v1/panes/{lane_id}/scrollback?lines=<n>`.
func (m *Module) paneScrollback(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	lines, err := protocol.ScrollbackLines(r.URL.Query()["lines"])
	if err != nil {
		return protocol.Invalid("%s", err.Error())
	}
	s, machine, err := m.viewable(r.Context(), r.PathValue("lane_id"), r.PathValue("terminal_id"))
	if err != nil {
		return err
	}
	hub, err := m.acquirePane(r.Context(), s, machine)
	if err != nil {
		return err
	}
	defer hub.release()
	answer, err := hub.request(r.Context(), func(reqID string) protocol.Frame { return protocol.NewScrollback(reqID, lines) })
	if err != nil {
		return err
	}
	switch f := answer.(type) {
	case protocol.ScrollbackResult:
		if s.TerminalID != "" {
			protocol.WriteJSON(w, http.StatusOK, map[string]any{"terminal_id": s.TerminalID, "lines": f.Lines, "size": f.Size, "limit": f.Limit})
			return nil
		}
		protocol.WriteJSON(w, http.StatusOK, protocol.PaneScrollback{
			LaneID: s.LaneID, Generation: s.Generation, Lines: f.Lines, Size: f.Size, Limit: f.Limit,
		})
		return nil
	case protocol.ErrorFrame:
		return paneError(f)
	}
	return errors.New("atcd answered the scrollback in a way the console does not know")
}

func (m *Module) clearInput(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	cleared, err := m.ClearInput(r.Context(), r.PathValue("lane_id"), r.URL.Query().Get("confirm") == protocol.ConfirmObserved)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]string{"cleared": cleared})
	return nil
}

// ClearInput shares the pane relay and observed-session confirmation with Type.
func (m *Module) ClearInput(ctx context.Context, laneID string, observedConfirmed bool) (string, error) {
	if !console.ClearInputEnabled {
		return "", protocol.NewError(protocol.CodeFeatureDisabled, "Clear input is not available in this release")
	}
	s, machine, err := m.viewable(ctx, laneID, "")
	if err != nil {
		return "", err
	}
	if s.Kind == store.KindObserved && !observedConfirmed {
		return "", protocol.NewError(protocol.CodeObservedConfirmationRequired, "clearing observed input needs confirm=%s", protocol.ConfirmObserved)
	}
	session, err := m.routes.Store().GetSession(ctx, laneID)
	if err != nil {
		return "", err
	}
	if session.State != store.StateIdle {
		return "", protocol.NewError(protocol.CodeBusy, "the session must be idle before clearing its input")
	}
	hub, err := m.acquirePane(ctx, s, machine)
	if err != nil {
		return "", err
	}
	defer hub.release()
	answer, err := hub.request(ctx, func(id string) protocol.Frame {
		return protocol.Input{Type: protocol.FrameInput, ReqID: id, Clear: true}
	})
	if err != nil {
		return "", err
	}
	switch f := answer.(type) {
	case protocol.Ack:
		return f.Cleared, nil
	case protocol.ErrorFrame:
		return f.Cleared, paneError(f)
	}
	return "", protocol.NewError(protocol.CodeInternal, "unrecognized clear acknowledgement")
}
