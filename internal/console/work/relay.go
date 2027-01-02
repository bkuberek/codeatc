package work

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// relay is one work relay a machine's atcd was asked to open. It lives in the console's memory only.
type relay struct {
	m         *Module
	id        string
	machineID string
	item      protocol.RelayItem

	opened chan struct{}
	done   chan struct{}

	mu   sync.Mutex
	conn *websocket.Conn
	over bool

	scheduled bool
	writeMu   sync.Mutex
}

// reserve records a relay of a target, within the machine's limit of work relays.
func (m *Module) reserve(t target, projectID string, once bool) (*relay, error) {
	return m.reserveRead(context.Background(), t, projectID, once, false)
}

// reserveRead serializes admission with live hubs. Live Work takes precedence.
func (m *Module) reserveRead(ctx context.Context, t target, projectID string, once, scheduled bool) (*relay, error) {
	m.mu.Lock()
	if scheduled && (m.hubs[projectID] != nil || !m.summaryReadsAllowed(ctx)) {
		m.mu.Unlock()
		return nil, nil
	}
	if !once {
		for _, rel := range m.relays {
			if rel.scheduled && rel.item.ProjectID == projectID {
				m.mu.Unlock()
				rel.finish("the live Work reader takes precedence")
				return m.reserveRead(ctx, t, projectID, once, scheduled)
			}
		}
	}
	defer m.mu.Unlock()
	n := 0
	for _, rel := range m.relays {
		if rel.machineID == t.machine.ID {
			n++
		}
	}
	if n >= MaxWorkRelays {
		return nil, protocol.NewError(protocol.CodeTooManyRelays, "%s reads as many trackers as it may at once: try again shortly", t.machine.Name)
	}
	read := t.read
	read.Once = once
	rel := &relay{m: m, scheduled: scheduled, id: protocol.NewULID(), machineID: t.machine.ID, opened: make(chan struct{}), done: make(chan struct{})}
	rel.item = protocol.RelayItem{
		RelayID: rel.id, Kind: protocol.RelayWork, ReadOnly: true, ProjectID: projectID, Work: &read,
		ExpiresAt: m.st.Now().Add(m.opts.openWait).UnixMilli(),
	}
	m.relays[rel.id] = rel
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

// attach joins atcd's socket to the relay.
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

// finish ends the relay and drops it; the first call decides.
func (r *relay) finish(reason string) {
	r.mu.Lock()
	if r.over {
		r.mu.Unlock()
		return
	}
	r.over = true
	conn := r.conn
	close(r.done)
	r.mu.Unlock()
	r.m.mu.Lock()
	delete(r.m.relays, r.id)
	r.m.mu.Unlock()
	if conn != nil {
		_ = conn.Close(websocket.StatusNormalClosure, reason)
		_ = conn.CloseNow()
	}
}

// send writes a frame to atcd.
func (r *relay) send(ctx context.Context, f protocol.Frame) error {
	r.mu.Lock()
	conn := r.conn
	r.mu.Unlock()
	if conn == nil {
		return protocol.NewError(protocol.CodeNotOpen, "the work relay is not open")
	}
	data, err := protocol.EncodeFrame(f)
	if err != nil {
		return err
	}
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, data)
}

// waitOpen waits for atcd to open the relay, and says whether it did.
func (r *relay) waitOpen(ctx context.Context) bool {
	wait := time.NewTimer(r.m.opts.openWait)
	defer wait.Stop()
	select {
	case <-r.opened:
		return true
	case <-wait.C:
	case <-r.done:
	case <-ctx.Done():
	case <-r.m.routes.Closing():
	}
	r.finish("the machine did not open the relay")
	return false
}

var errFirstRead = errors.New("the tracker did not send its first answer in time")

// read returns whether a positive firstWait expired before an answer. Zero leaves the deadline to the caller.
func (r *relay) read(firstWait time.Duration, handle func(protocol.Frame) bool) bool {
	conn := r.conn
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	var stopFirst func()
	if firstWait > 0 {
		stopFirst = r.m.opts.firstAnswerTimer(firstWait, func() { cancel(errFirstRead) })
		defer stopFirst()
	}
	answered := false
	go func() {
		if err := link.KeepAlive(ctx, conn); err != nil && ctx.Err() == nil {
			r.finish("atcd stopped answering")
		}
	}()
	go func() {
		select {
		case <-r.m.routes.Closing():
			r.finish("the console is shutting down")
		case <-r.done:
		case <-ctx.Done():
		}
	}()
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			break
		}
		if kind != websocket.MessageText {
			continue
		}
		frame, err := protocol.DecodeDaemonFrame(data)
		if err != nil {
			r.m.log.Debug("atcd sent a work frame the console does not understand", "error", err)
			continue
		}
		switch f := frame.(type) {
		case protocol.WorkSnapshot:
			answered = true
		case protocol.ErrorFrame:
			if f.ReqID == "" {
				answered = true
			}
		}
		if answered && stopFirst != nil {
			stopFirst()
		}
		if handle(frame) {
			break
		}
	}
	r.finish("the relay ended")
	return !answered && errors.Is(context.Cause(ctx), errFirstRead)
}

// once runs one read of a target through a relay of its own (Test connection, the list's Refresh): it answers the
// first snapshot or error, or machine_unreachable when atcd opens nothing in time.
func (m *Module) once(ctx context.Context, t target, projectID string) (protocol.WorkSnapshot, *protocol.ErrorFrame, error) {
	return m.summaryOnce(ctx, t, projectID, false)
}

func (m *Module) summaryOnce(ctx context.Context, t target, projectID string, scheduled bool) (protocol.WorkSnapshot, *protocol.ErrorFrame, error) {
	rel, err := m.reserveRead(ctx, t, projectID, true, scheduled)
	if err != nil || rel == nil {
		return protocol.WorkSnapshot{}, nil, err
	}
	if scheduled && m.opts.summaryReadStarted != nil {
		m.opts.summaryReadStarted()
	}
	if err := m.poke(ctx, t.machine.ID); err != nil {
		rel.finish("the relay could not be requested")
		return protocol.WorkSnapshot{}, nil, err
	}
	if !rel.waitOpen(ctx) {
		return protocol.WorkSnapshot{}, nil, protocol.NewError(protocol.CodeMachineUnreachable, "%s did not open the relay: is its atcd running?", t.machine.Name)
	}
	var snap *protocol.WorkSnapshot
	var failed *protocol.ErrorFrame
	done := make(chan struct{})
	go func() {
		defer close(done)
		rel.read(0, func(f protocol.Frame) bool {
			switch f := f.(type) {
			case protocol.WorkSnapshot:
				snap = &f
				return true
			case protocol.ErrorFrame:
				if f.ReqID == "" {
					failed = &f
					return true
				}
			case protocol.Exit:
				return true
			}
			return false
		})
	}()
	select {
	case <-done:
	case <-ctx.Done():
		rel.finish("the caller left")
		<-done
		return protocol.WorkSnapshot{}, nil, ctx.Err()
	case <-time.After(45 * time.Second):
		rel.finish("no read in time")
		<-done
	}
	switch {
	case snap != nil:
		// A read of its own reads the project's streams once, so that the summary counts them (work.md, "Database cost").
		ss, err := loadStreamSet(ctx, m.st, projectID)
		if err != nil {
			m.log.Warn("work: the streams could not be read for the summary", "project", projectID, "err", err)
		}
		if err == nil {
			m.summaries.record(ctx, projectID, t.machine.ID, snap, nil, ss)
		}
		return *snap, nil, nil
	case failed != nil:
		m.summaries.record(ctx, projectID, t.machine.ID, nil, failed, streamSet{})
		return protocol.WorkSnapshot{}, failed, nil
	}
	return protocol.WorkSnapshot{}, nil, protocol.NewError(protocol.CodeMachineUnreachable, "%s read nothing in time", t.machine.Name)
}
