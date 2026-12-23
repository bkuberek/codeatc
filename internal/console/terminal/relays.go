package terminal

import (
	"context"
	"sync"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// relay is one WebSocket the console asked a machine's atcd to open (worker-protocol.md, "On-demand relay
// WebSocket"). It lives in the console's memory only: a console restart drops every relay, and the viewers reconnect.
type relay struct {
	m          *Module
	id         string
	kind       string
	machineID  string
	laneID     string
	generation int
	item       protocol.RelayItem

	// opened is closed when atcd's socket is attached, and done when the relay is over.
	opened chan struct{}
	done   chan struct{}

	mu     sync.Mutex
	conn   *websocket.Conn
	over   bool
	code   websocket.StatusCode
	reason string
}

// reserve records a relay for a viewer, within the limits of the worker protocol: a machine holds at most 16 relays
// and a session at most 4 attach relays.
func (m *Module) reserve(machine store.Machine, s relayTarget, kind string, params protocol.AttachParams) (*relay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reserveLocked(machine, s, kind, params)
}

// reserveLocked is reserve for a caller that holds the module's lock.
func (m *Module) reserveLocked(machine store.Machine, s relayTarget, kind string, params protocol.AttachParams) (*relay, error) {
	onMachine, attached := 0, 0
	for _, rel := range m.relays {
		if rel.machineID != machine.ID {
			continue
		}
		onMachine++
		if rel.kind == protocol.RelayAttach && rel.laneID == s.LaneID && rel.item.TerminalID == s.TerminalID {
			attached++
		}
	}
	if onMachine >= protocol.MaxRelaysPerMachine || (kind == protocol.RelayAttach && attached >= protocol.MaxAttachPerSession) {
		return nil, protocol.NewError(protocol.CodeTooManyRelays, "this session or machine holds as many terminals as it may")
	}
	rel := &relay{
		m: m, id: protocol.NewULID(), kind: kind, machineID: machine.ID, laneID: s.LaneID, generation: s.Generation,
		opened: make(chan struct{}), done: make(chan struct{}),
	}
	rel.item = protocol.RelayItem{
		RelayID: rel.id, Kind: kind, TerminalID: s.TerminalID, LaneID: s.LaneID, Generation: s.Generation, TmuxSocket: deref(s.TmuxSocket),
		TmuxConsole: s.TmuxConsole, TmuxTarget: deref(s.TmuxTarget), ReadOnly: params.ReadOnly, Cols: params.Cols, Rows: params.Rows,
		ExpiresAt: m.routes.Store().Now().Add(m.opts.openWait).UnixMilli(),
	}
	m.relays[rel.id] = rel
	return rel, nil
}

// request asks the machine for the relay: the item enters its desired state, and its watch stream is woken.
func (m *Module) request(ctx context.Context, rel *relay) error {
	if err := m.poke(ctx, rel.machineID); err != nil {
		rel.finish(protocol.CloseRelayFailed, "the relay could not be requested")
		return err
	}
	return nil
}

// pendingRelays is the relays of a machine that atcd was asked to open and has not opened, while their time lasts.
func (m *Module) pendingRelays(machineID string) []protocol.RelayItem {
	now := m.routes.Store().Now().UnixMilli()
	m.mu.Lock()
	defer m.mu.Unlock()
	var items []protocol.RelayItem
	for _, rel := range m.relays {
		if rel.machineID != machineID || rel.item.ExpiresAt <= now || rel.isOpen() || rel.isOver() {
			continue
		}
		items = append(items, rel.item)
	}
	return items
}

// claim finds the relay that atcd's socket belongs to. A relay that is unknown, of another machine, already opened,
// over or expired is not found, and the answer does not say which.
func (m *Module) claim(machineID, relayID string) (*relay, error) {
	m.mu.Lock()
	rel, ok := m.relays[relayID]
	m.mu.Unlock()
	if !ok || rel.machineID != machineID || rel.isOpen() || rel.isOver() ||
		rel.item.ExpiresAt <= m.routes.Store().Now().UnixMilli() {
		return nil, protocol.NewError(protocol.CodeNotFound, "no such relay")
	}
	return rel, nil
}

func (r *relay) isOpen() bool {
	select {
	case <-r.opened:
		return true
	default:
		return false
	}
}

func (r *relay) isOver() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.over
}

// attach joins atcd's socket to the relay. It is false when the relay ended or was opened already.
func (r *relay) attach(conn *websocket.Conn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.over || r.conn != nil {
		return false
	}
	r.conn = conn
	close(r.opened)
	return true
}

// daemon returns atcd's socket, once attached.
func (r *relay) daemon() *websocket.Conn {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.conn
}

// finish ends the relay, and says what its viewers are told: the close code and reason. It drops the relay from the
// registry and closes atcd's socket without waiting for it. It is safe to call more than once; the first call decides.
func (r *relay) finish(code websocket.StatusCode, reason string) {
	r.mu.Lock()
	if r.over {
		r.mu.Unlock()
		return
	}
	r.over, r.code, r.reason = true, code, reason
	conn := r.conn
	close(r.done)
	r.mu.Unlock()

	r.m.mu.Lock()
	delete(r.m.relays, r.id)
	r.m.mu.Unlock()
	if conn != nil {
		_ = conn.CloseNow()
	}
}

// ended returns the code and reason the relay ended with.
func (r *relay) ended() (websocket.StatusCode, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.code, r.reason
}

// closeCodeFor is how a viewer is told that atcd ended an attach (terminal.md, "Attach relay", "Detach").
func closeCodeFor(reason string) websocket.StatusCode {
	switch reason {
	case protocol.ExitDetached:
		return websocket.StatusCode(protocol.CloseNormal)
	case protocol.ExitSessionEnded, protocol.ExitNotFound:
		return websocket.StatusCode(protocol.CloseSessionEnded)
	}
	return websocket.StatusCode(protocol.CloseRelayFailed)
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
