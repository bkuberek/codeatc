// Package clonehost runs atcd's real clone handler (internal/daemon/clone) for the tests of the console and the
// browser: it applies a machine's desired state as atcd does, keeping its project registry, and dials its relays with
// the machine's credential. Git runs in the environment the test gives, so it reads no configuration of the user who
// runs the tests. It is test support and no binary imports it.
package clonehost

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/agentenv"
	"github.com/bkuberek/codeatc/internal/daemon/clone"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// Host is the daemon's side the clone handler needs: the registry of desired state, the relay dial and the applied
// keys, kept in memory.
type Host struct {
	t      testing.TB
	client *link.Client
	epoch  int64
	home   string
	name   string

	mu       sync.Mutex
	applied  map[string]string
	projects []protocol.ProjectRef
	rechecks int
}

var (
	_ daemon.HandlerHost       = (*Host)(nil)
	_ daemon.CheckoutRechecker = (*Host)(nil)
)

// Emit fails the test: a clone journals no event.
func (h *Host) Emit(context.Context, daemon.EventSpec) (protocol.Event, error) {
	h.t.Error("the clone handler journaled an event")
	return protocol.Event{}, nil
}

// Projects is the registry of the last desired state.
func (h *Host) Projects() []protocol.ProjectRef {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.projects
}

// SetWarning does nothing.
func (h *Host) SetWarning(string, bool) {}

// SetParseRejects does nothing.
func (h *Host) SetParseRejects(int) {}

// Logger discards.
func (h *Host) Logger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// Applied reads an applied key.
func (h *Host) Applied(_ context.Context, key string) (string, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.applied[key]
	return v, ok, nil
}

// MarkApplied records a key's first outcome.
func (h *Host) MarkApplied(_ context.Context, key, outcome string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.applied[key]; !ok {
		h.applied[key] = outcome
	}
	return nil
}

// DialRelay opens a relay with the machine's credential.
func (h *Host) DialRelay(ctx context.Context, relayID string) (*websocket.Conn, error) {
	return h.client.DialRelay(ctx, h.epoch, relayID)
}

// Paths is the machine's home.
func (h *Host) Paths() daemon.Paths { return daemon.Paths{Dir: h.home} }

// MachineName is the machine's name.
func (h *Host) MachineName() string { return h.name }

// Now is the clock.
func (h *Host) Now() time.Time { return time.Now() }

// RecheckCheckouts counts the handler's asks for a check.
func (h *Host) RecheckCheckouts() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rechecks++
}

// Rechecks is how many times the handler asked for a check.
func (h *Host) Rechecks() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rechecks
}

// Serve runs atcd's clone handler for the machine until the test ends, applying its desired state every 20
// milliseconds: the registry first, then the relays. Git runs in env.
func Serve(t testing.TB, client *link.Client, epoch int64, name, home string, env []string) *Host {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h := clone.New(clone.Config{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Home: home,
		Env: agentenv.Policy{Home: home, File: filepath.Join(home, ".config", "atcd", "env"), Environ: func() []string { return env }}})
	host := &Host{t: t, client: client, epoch: epoch, home: home, name: name, applied: map[string]string{}}
	if err := h.Bind(ctx, host); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			if d, err := client.Desired(ctx, epoch, 0); err == nil {
				host.mu.Lock()
				host.projects = d.Projects
				host.mu.Unlock()
				_ = h.Apply(ctx, d)
			}
			select {
			case <-ctx.Done():
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	t.Cleanup(func() { cancel(); <-done; h.Wait() })
	return host
}
