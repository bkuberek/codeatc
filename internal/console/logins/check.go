package logins

import (
	"context"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
)

// check is one providers relay of a machine: atcd asks its CLIs again and answers once. A second refresh while it
// runs waits for the same answer.
type check struct {
	m         *Module
	relayID   string
	machineID string
	item      protocol.RelayItem

	opened chan struct{}
	done   chan struct{}

	mu        sync.Mutex
	conn      *websocket.Conn
	finished  bool
	providers []protocol.ProviderInfo
	err       error
}

func (c *check) waitingOpen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn == nil && !c.finished
}

// acquire returns the running check of a machine, or starts one.
func (m *Module) acquire(ctx context.Context, machine store.Machine) (*check, error) {
	m.mu.Lock()
	if c, ok := m.checks[machine.ID]; ok {
		m.mu.Unlock()
		return c, nil
	}
	c := &check{m: m, relayID: protocol.NewULID(), machineID: machine.ID, opened: make(chan struct{}), done: make(chan struct{})}
	c.item = protocol.RelayItem{RelayID: c.relayID, Kind: protocol.RelayProviders, ReadOnly: true, ExpiresAt: m.st.Now().Add(m.opts.openWait).UnixMilli()}
	m.checks[machine.ID] = c
	m.mu.Unlock()
	go c.run(machine.Name)
	if err := m.poke(context.WithoutCancel(ctx), machine.ID); err != nil {
		c.finish(nil, err)
		return nil, err
	}
	return c, nil
}

// wait answers the check's providers, or why there are none.
func (c *check) wait(ctx context.Context) ([]protocol.ProviderInfo, error) {
	select {
	case <-c.done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.providers, c.err
}

func (c *check) attach(conn *websocket.Conn) bool {
	c.mu.Lock()
	if c.finished || c.conn != nil {
		c.mu.Unlock()
		return false
	}
	conn.SetReadLimit(protocol.MaxRelayMessageBytes)
	c.conn = conn
	close(c.opened)
	c.mu.Unlock()
	go c.read(conn)
	return true
}

// run ends the check when atcd does not open its relay or answer in time.
func (c *check) run(machineName string) {
	open := time.NewTimer(c.m.opts.openWait)
	defer open.Stop()
	select {
	case <-c.opened:
	case <-open.C:
		c.finish(nil, protocol.NewError(protocol.CodeMachineUnreachable, "%s did not open the relay: is it online, and is its atcd running?", machineName))
		return
	case <-c.done:
		return
	case <-c.m.routes.Closing():
		c.finish(nil, protocol.NewError(protocol.CodeUnavailable, "the console is shutting down"))
		return
	}
	answer := time.NewTimer(c.m.opts.answerWait)
	defer answer.Stop()
	select {
	case <-answer.C:
		c.finish(nil, protocol.NewError(protocol.CodeMachineUnreachable, "%s did not answer in time", machineName))
	case <-c.done:
	case <-c.m.routes.Closing():
		c.finish(nil, protocol.NewError(protocol.CodeUnavailable, "the console is shutting down"))
	}
}

func (c *check) read(conn *websocket.Conn) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		if err := link.KeepAlive(ctx, conn); err != nil && ctx.Err() == nil {
			_ = conn.CloseNow()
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
			continue
		}
		if r, ok := frame.(protocol.ProvidersResult); ok {
			protocol.CleanProviderVersions(r.Providers)
			c.finish(r.Providers, nil)
			return
		}
		if _, ok := frame.(protocol.Exit); ok {
			break
		}
	}
	c.finish(nil, protocol.NewError(protocol.CodeMachineUnreachable, "the relay to the machine ended before it answered"))
}

// finish ends the check once and drops it.
func (c *check) finish(providers []protocol.ProviderInfo, err error) {
	c.mu.Lock()
	if c.finished {
		c.mu.Unlock()
		return
	}
	c.finished, c.providers, c.err = true, providers, err
	conn := c.conn
	close(c.done)
	c.mu.Unlock()
	c.m.mu.Lock()
	if c.m.checks[c.machineID] == c {
		delete(c.m.checks, c.machineID)
	}
	c.m.mu.Unlock()
	if conn != nil {
		_ = conn.Close(websocket.StatusNormalClosure, "done")
		_ = conn.CloseNow()
	}
}
