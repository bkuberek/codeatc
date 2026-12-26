package daemon

import (
	"context"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// HandlerHost is what the daemon gives a desired-state handler that asks for it (Binder): the Host that sessions
// see, plus what acting on desired state needs. The terminal part of atcd (launches, stops, relays, worktree
// removals) is the first handler that does.
type HandlerHost interface {
	Host

	// Applied returns the outcome recorded for an item's key, and whether there is one (Journal.Applied).
	Applied(ctx context.Context, key string) (outcome string, ok bool, err error)
	// MarkApplied records the outcome of an item under its key (Journal.MarkApplied). The first outcome stays.
	MarkApplied(ctx context.Context, key, outcome string) error

	// DialRelay opens the relay socket that desired state asked for, with the credential and the epoch of the
	// session that is open now.
	DialRelay(ctx context.Context, relayID string) (*websocket.Conn, error)

	// Paths returns atcd's state directory and the files in it.
	Paths() Paths
	// MachineName is the name the console knows this machine by.
	MachineName() string
	// Now is atcd's clock.
	Now() time.Time
}

// Binder is a DesiredHandler that needs the daemon's HandlerHost. Run calls Bind once, before the link to the
// console opens and so before the first Apply, with a context that ends when atcd stops. The handler starts what
// it needs under that context, and Wait returns when all of it has ended: Run waits for it before it closes the
// journal the handler writes to.
type Binder interface {
	DesiredHandler
	Bind(ctx context.Context, host HandlerHost) error
	Wait()
}

// Bind binds every handler of the list that is a Binder.
func (h Handlers) Bind(ctx context.Context, host HandlerHost) error {
	for _, handler := range h {
		if b, ok := handler.(Binder); ok {
			if err := b.Bind(ctx, host); err != nil {
				return err
			}
		}
	}
	return nil
}

// Wait waits for every handler of the list that is a Binder.
func (h Handlers) Wait() {
	for _, handler := range h {
		if b, ok := handler.(Binder); ok {
			b.Wait()
		}
	}
}

var _ Binder = Handlers(nil)

// handlerHost is the HandlerHost of a running daemon.
type handlerHost struct{ hostOf }

var _ HandlerHost = handlerHost{}

func (h handlerHost) Applied(ctx context.Context, key string) (string, bool, error) {
	return h.d.journal.Applied(ctx, key)
}

func (h handlerHost) MarkApplied(ctx context.Context, key, outcome string) error {
	return h.d.journal.MarkApplied(ctx, key, outcome)
}

func (h handlerHost) DialRelay(ctx context.Context, relayID string) (*websocket.Conn, error) {
	return h.d.loop.link.DialRelay(ctx, h.d.queue.Epoch(), relayID)
}

func (h handlerHost) Paths() Paths { return h.d.cfg.Paths }

// ProviderChecker is what a handler that signs a provider in asks of the daemon (terminal.md, "Provider sign-in"):
// ask the provider CLIs again now, so the next heartbeat carries their sign-in, and wake subscription detection.
// The daemon's HandlerHost implements it.
type ProviderChecker interface {
	CheckProviders(ctx context.Context) []protocol.ProviderInfo
}

var _ ProviderChecker = handlerHost{}

// CheckProviders asks the provider CLIs again and wakes the metrics' subscription detection, when it has one.
func (h handlerHost) CheckProviders(ctx context.Context) []protocol.ProviderInfo {
	providers := h.d.machine.Recheck(ctx)
	if waker, ok := h.d.cfg.Metrics.(interface{ WakeSubscriptions() }); ok {
		waker.WakeSubscriptions()
	}
	return providers
}

func (h handlerHost) MachineName() string { return h.d.identity.Name }

func (h handlerHost) Now() time.Time { return h.d.cfg.Now() }
