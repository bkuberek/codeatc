package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/fakeconsole"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// scale makes every wait of atcd a hundredth of the spec's. The console asks for a heartbeat every second, the
// shortest it may ask, so a heartbeat comes every 10 ms; a backoff starts at 10 ms and ends at 600 ms, and the
// stale-epoch window is 600 ms.
const scale = 0.01

// wait is how long a test waits for something atcd does on its own.
const wait = 10 * time.Second

// syncBuffer is a log destination that several goroutines write to.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// shortDir returns a directory with a short path, mode 0700: a Unix socket path is at most 103 bytes, and
// t.TempDir includes the name of the test.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ld")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// fakeSampler measures a healthy machine without running anything.
type fakeSampler struct{}

func (fakeSampler) Sample(context.Context) (daemon.Sample, error) {
	return daemon.Sample{
		Cores: 8,
		Load: protocol.MachineLoad{
			Load1: 1, Load5: 1, Load15: 1, MemoryTotalBytes: 32 << 30, MemoryAvailableBytes: 16 << 30, MemoryPressure: protocol.PressureNormal,
		},
		Volumes: []protocol.Volume{{Path: "/home/user", Roles: []string{"home", "worktrees"}, FreeBytes: 500 << 30, TotalBytes: 1000 << 30}},
	}, nil
}

// fakeTools returns a prober whose tools are empty executables in a directory of the test, and whose commands
// answer without running anything.
func fakeTools(t *testing.T) *daemon.Prober {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"tmux", "claude", "codex"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return &daemon.Prober{
		Dirs: []string{dir},
		Run: func(_ context.Context, path string, args ...string) (daemon.RunResult, error) {
			switch {
			case strings.HasSuffix(path, "tmux"):
				return daemon.RunResult{Output: []byte("tmux 3.8\n")}, nil
			case len(args) > 0 && args[0] == "--version":
				return daemon.RunResult{Output: []byte("2.1.300 (Claude Code)\n")}, nil
			}
			return daemon.RunResult{}, nil
		},
	}
}

// testSource is a SessionSource of a test: it hands the test the host, and reports whatever rows the test sets.
type testSource struct {
	host     chan daemon.Host
	complete atomic.Bool
	rows     atomic.Pointer[[]protocol.SessionRow]

	mu    sync.Mutex
	given []protocol.LaneAssignment
	// taken runs each time the daemon takes a snapshot, when set.
	taken func()
}

func newTestSource() *testSource { return &testSource{host: make(chan daemon.Host, 4)} }

func (s *testSource) Run(ctx context.Context, host daemon.Host) error {
	s.host <- host
	<-ctx.Done()
	return nil
}

func (s *testSource) Snapshot() ([]protocol.SessionRow, bool) {
	var rows []protocol.SessionRow
	if got := s.rows.Load(); got != nil {
		rows = *got
	}
	complete := s.complete.Load()
	s.mu.Lock()
	taken := s.taken
	s.mu.Unlock()
	if complete && taken != nil {
		taken()
	}
	return rows, complete
}

// onSnapshot sets what runs each time the daemon takes a complete snapshot.
func (s *testSource) onSnapshot(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.taken = f
}

func (s *testSource) Summary() []protocol.SummarySession { return nil }

func (s *testSource) AssignLanes(assignments []protocol.LaneAssignment) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.given = append(s.given, assignments...)
}

// assigned returns every lane assignment the daemon gave the source, in order.
func (s *testSource) assigned() []protocol.LaneAssignment {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]protocol.LaneAssignment(nil), s.given...)
}

func (s *testSource) setRows(complete bool, rows ...protocol.SessionRow) {
	s.rows.Store(&rows)
	s.complete.Store(complete)
}

// Host waits for the daemon to start the source.
func (s *testSource) Host(t *testing.T) daemon.Host {
	t.Helper()
	select {
	case host := <-s.host:
		return host
	case <-time.After(wait):
		t.Fatal("the source was never started")
		return nil
	}
}

// rig is a console, a state directory that has joined it, and a way to run atcd against them.
type rig struct {
	t          *testing.T
	console    *fakeconsole.Console
	paths      daemon.Paths
	logs       *syncBuffer
	source     *testSource
	wake       chan struct{}
	credential string
	joinString string
	identity   daemon.Identity
}

// newRig starts a console and joins a machine named name to it, with `atcd join` itself.
func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{
		t: t, console: fakeconsole.New(t), paths: daemon.PathsIn(filepath.Join(shortDir(t), "atcd")),
		logs: &syncBuffer{}, source: newTestSource(), wake: make(chan struct{}, 1),
	}
	r.console.SetHeartbeatMs(1000)
	r.joinString = r.console.NewJoinString("gamma")
	if _, err := daemon.Join(context.Background(), daemon.JoinOptions{
		JoinString: r.joinString, Name: "gamma", Paths: r.paths, Version: "0.0.0-test", Timing: daemon.Timing{Scale: scale},
	}); err != nil {
		t.Fatalf("join: %v", err)
	}
	identity, credential, err := r.paths.LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	r.identity, r.credential = identity, credential
	t.Cleanup(func() {
		// Nothing secret reaches a log, whatever happened in the test.
		logs := r.logs.String()
		for what, secret := range map[string]string{"credential": r.credential, "join string": r.joinString} {
			if strings.Contains(logs, secret) {
				t.Errorf("the %s is in the log", what)
			}
		}
		if t.Failed() {
			t.Logf("atcd's log:\n%s", logs)
		}
	})
	return r
}

// config is the configuration of an atcd in a test.
func (r *rig) config() daemon.Config {
	return daemon.Config{
		Paths: r.paths, OTLPAddr: "off", Version: "0.0.0-test", Source: r.source,
		Logger:  slog.New(slog.NewTextHandler(r.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Timing:  daemon.Timing{Scale: scale},
		Sampler: fakeSampler{}, Prober: fakeTools(r.t), Wake: r.wake,
	}
}

// running is an atcd that runs in the test.
type running struct {
	t      *testing.T
	cancel context.CancelFunc
	done   chan error
	once   sync.Once
	err    error
}

// start runs atcd until stop, or the end of the test.
func (r *rig) start(adjust ...func(*daemon.Config)) *running {
	r.t.Helper()
	cfg := r.config()
	for _, f := range adjust {
		f(&cfg)
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &running{t: r.t, cancel: cancel, done: make(chan error, 1)}
	go func() { run.done <- daemon.Run(ctx, cfg) }()
	r.t.Cleanup(func() { _ = run.Stop() })
	return run
}

// Stop ends atcd and returns what Run returned.
func (r *running) Stop() error {
	r.once.Do(func() {
		r.cancel()
		select {
		case r.err = <-r.done:
		case <-time.After(wait):
			r.t.Error("atcd did not stop")
		}
	})
	return r.err
}

// Exited waits for atcd to end on its own, and returns what Run returned.
func (r *running) Exited() error {
	r.t.Helper()
	select {
	case err := <-r.done:
		r.once.Do(func() { r.err = err })
		return err
	case <-time.After(wait):
		r.t.Fatal("atcd did not exit")
		return nil
	}
}

// eventTypes returns the types of the events the console stored.
func eventTypes(c *fakeconsole.Console) []string {
	var types []string
	for _, e := range c.Events() {
		types = append(types, e.Type)
	}
	return types
}

// usageMinute returns a valid rollup event for a minute.
func usageMinute(minute time.Time) daemon.EventSpec {
	return daemon.EventSpec{
		Type: protocol.EventUsageMinute, At: minute,
		Data: protocol.UsageMinute{MinuteAt: minute.Truncate(time.Minute).UnixMilli(), Provider: protocol.ProviderClaude, InputTokens: 5},
	}
}

// stopped returns a valid session.stopped event for a lane.
func stopped(lane string) daemon.EventSpec {
	return daemon.EventSpec{
		Type: protocol.EventSessionStopped, LaneID: lane, Generation: 1,
		Data: protocol.SessionStopped{Mode: protocol.StopGraceful, EndReason: protocol.EndStopped},
	}
}

// mustJSON renders a value for a failure message.
func mustJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return err.Error()
	}
	return string(raw)
}

// lastBeat returns the newest heartbeat the console received.
func lastBeat(c *fakeconsole.Console) (protocol.HeartbeatRequest, bool) {
	beats := c.Heartbeats()
	if len(beats) == 0 {
		return protocol.HeartbeatRequest{}, false
	}
	return beats[len(beats)-1], true
}
