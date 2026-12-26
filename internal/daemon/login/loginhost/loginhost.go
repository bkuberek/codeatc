// Package loginhost runs atcd's real sign-in handler (internal/daemon/login) for the tests of the console and the
// browser: it applies a machine's desired state as atcd does and dials its relays with the machine's credential, over
// the fake provider CLIs of logintest. It is test support and no binary imports it.
package loginhost

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/agentenv"
	"github.com/bkuberek/codeatc/internal/daemon/login"
	"github.com/bkuberek/codeatc/internal/daemon/login/logintest"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// Host is the daemon's side the login handler needs: the relay dial and the applied keys, kept in memory.
type Host struct {
	t      testing.TB
	client *link.Client
	epoch  int64
	dir    string
	name   string
	log    io.Writer

	mu      sync.Mutex
	applied map[string]string
}

var _ daemon.HandlerHost = (*Host)(nil)

// Emit fails the test: the sign-in journals no event.
func (h *Host) Emit(context.Context, daemon.EventSpec) (protocol.Event, error) {
	h.t.Error("the login handler journaled an event")
	return protocol.Event{}, nil
}

// Projects is empty.
func (h *Host) Projects() []protocol.ProjectRef { return nil }

// SetWarning does nothing.
func (h *Host) SetWarning(string, bool) {}

// SetParseRejects does nothing.
func (h *Host) SetParseRejects(int) {}

// Logger writes to the test's log.
func (h *Host) Logger() *slog.Logger { return slog.New(slog.NewTextHandler(h.log, nil)) }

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

// Paths is the test's directory.
func (h *Host) Paths() daemon.Paths { return daemon.Paths{Dir: h.dir} }

// MachineName is the machine's name.
func (h *Host) MachineName() string { return h.name }

// Now is the clock.
func (h *Host) Now() time.Time { return time.Now() }

// Journal is everything the handler recorded, as atcd's journal would hold it.
func (h *Host) Journal() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	raw, _ := json.Marshal(h.applied)
	return string(raw)
}

// Serve installs the fake CLIs in dir and runs the login handler for the machine until the test ends, applying its
// desired state every 20 milliseconds. The handler logs to log.
func Serve(t testing.TB, client *link.Client, epoch int64, name, dir string, timing login.Timing, log io.Writer) *Host {
	t.Helper()
	logintest.Install(t, dir)
	ctx, cancel := context.WithCancel(context.Background())
	h := login.New(login.Config{
		Logger: slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug})), Home: dir,
		Prober: &daemon.Prober{Dirs: []string{dir, "/usr/bin", "/bin"}, Timeout: 5 * time.Second}, Timing: timing,
		// The agents' environment of a home of the test's own, so the fakes never touch the real one.
		Env: agentenv.Policy{Home: dir, File: filepath.Join(dir, ".config", "atcd", "env"), Environ: logintest.Environ(dir)},
	})
	host := &Host{t: t, client: client, epoch: epoch, dir: dir, name: name, log: log, applied: map[string]string{}}
	if err := h.Bind(ctx, host); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			if d, err := client.Desired(ctx, epoch, 0); err == nil {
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
