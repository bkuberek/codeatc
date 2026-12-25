package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/discover"
	"github.com/bkuberek/codeatc/internal/daemon/usage"
	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/pricing"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

const (
	// labdScale makes every wait of atcd a hundredth of the spec's: a heartbeat every 100 ms, a snapshot every
	// 300 ms, an upload 10 ms after the first new event.
	labdScale = 0.01
	// discoveryScale makes every interval of discovery a tenth of the spec's: the process table every 300 ms,
	// the tmux panes every 500 ms, the full reconcile every 3 s.
	discoveryScale = 0.1
)

// recordingLink is atcd's link to the console, which keeps what atcd sent and what the console answered. It can
// also make the link lie in two ways that a real network and a real race can: the answers lose the lane
// assignments, and the snapshots lose a session.
type recordingLink struct {
	link.Link

	// loseLanes makes atcd hear no lane assignment, whatever the console answers.
	loseLanes atomic.Bool
	// hide is the process whose row the snapshots leave out, or 0.
	hide atomic.Int64

	mu       sync.Mutex
	beats    []protocol.HeartbeatRequest
	assigned []protocol.LaneAssignment
}

func (r *recordingLink) Heartbeat(ctx context.Context, req protocol.HeartbeatRequest) (protocol.HeartbeatResponse, error) {
	r.mu.Lock()
	r.beats = append(r.beats, req)
	r.mu.Unlock()
	sent := req
	if pid := int(r.hide.Load()); pid != 0 && req.Snapshot != nil {
		snapshot := protocol.SessionSnapshot{Sessions: []protocol.SessionRow{}}
		for _, row := range req.Snapshot.Sessions {
			if row.PID != pid {
				snapshot.Sessions = append(snapshot.Sessions, row)
			}
		}
		sent.Snapshot = &snapshot
	}
	resp, err := r.Link.Heartbeat(ctx, sent)
	if err == nil {
		r.keep(resp.Lanes)
		if r.loseLanes.Load() {
			resp.Lanes = nil
		}
	}
	return resp, err
}

func (r *recordingLink) Upload(ctx context.Context, req protocol.UploadRequest) (protocol.UploadReply, error) {
	reply, err := r.Link.Upload(ctx, req)
	if err == nil {
		r.keep(reply.Lanes)
		if r.loseLanes.Load() {
			reply.Lanes = nil
		}
	}
	return reply, err
}

func (r *recordingLink) keep(lanes []protocol.LaneAssignment) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.assigned = append(r.assigned, lanes...)
}

// Close lets the client end its idle connections, as the daemon asks for when it stops.
func (r *recordingLink) Close() {
	if c, ok := r.Link.(interface{ Close() }); ok {
		c.Close()
	}
}

// heartbeats returns how many heartbeats atcd sent, and the snapshots among them, in order.
func (r *recordingLink) heartbeats() (count int, snapshots []protocol.SessionSnapshot) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, beat := range r.beats {
		if beat.Snapshot != nil {
			snapshots = append(snapshots, *beat.Snapshot)
		}
	}
	return len(r.beats), snapshots
}

// assignments returns every lane assignment the console made in an answer to this atcd.
func (r *recordingLink) assignments() []protocol.LaneAssignment {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]protocol.LaneAssignment(nil), r.assigned...)
}

// machine is one machine of the tests: a home, tmux, and the state directory of atcd, which has joined the console.
type machine struct {
	// launchWorkers enables the real terminal handler on a disposable tmux socket.
	launchWorkers bool
	t             *testing.T
	console       *consoleProc
	owner         *owner
	home          *home
	tmux          *tmuxEnv
	scope         *scope
	paths         daemon.Paths
	logs          *syncBuffer
	id            string
	// codexVersion is what `codex --version` says of the fake Codex process, which is the test binary.
	codexVersion string
	// metrics, when a test sets it before startLabd, is the usage collector of the daemon: telemetry is received on a
	// port of the test's own, and discovery shares the collector's project resolver and session costs, as atcd does.
	metrics *usage.Collector
	// source is the session discovery of the last atcd started, which is what the terminal handler tells of launches.
	source *discover.Source
	// codexBin is the executable that delivery runs for `codex queue`, empty for none.
	codexBin string
}

// newMachine starts a console, makes a machine of fake agents' home and tmux, and joins atcd to the console with
// `atcd join` itself. atcd is not running yet.
func newMachine(t *testing.T, name string) *machine {
	t.Helper()
	m := &machine{t: t, logs: &syncBuffer{}}
	m.tmux = newTmuxEnv(t)
	m.home = newHome(t)
	// Whatever asks the process for its home finds the test's, never the person's: ~/.claude and ~/.codex are
	// not for tests to read.
	t.Setenv("HOME", m.home.root)
	m.scope = newScope()
	m.console = startConsole(t)
	m.owner = newOwner(t, m.console)
	// A Unix socket path is at most 103 bytes, which t.TempDir() can exceed on macOS.
	short, err := os.MkdirTemp("", "ld")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(short) })
	m.paths = daemon.PathsIn(filepath.Join(short, "atcd"))

	result, err := daemon.Join(context.Background(), daemon.JoinOptions{
		JoinString: m.owner.joinString(name), Name: name, Paths: m.paths, Version: "0.0.0-test", Timing: daemon.Timing{Scale: labdScale},
	})
	if err != nil {
		t.Fatalf("join: %v", err)
	}
	m.id = result.MachineID
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("atcd's log:\n%s", m.logs.String())
			t.Logf("the console's events:\n%s", m.eventLog())
		}
		// Nothing secret reaches a log, whatever happened in the test.
		if _, credential, err := m.paths.LoadIdentity(); err == nil && strings.Contains(m.logs.String()+m.console.logs.String(), credential) {
			t.Error("the machine's credential is in a log")
		}
	})
	return m
}

// track puts the processes of fake agents on the machine, which is what discovery sees of the process table.
func (m *machine) track(agents ...agent) {
	m.scope.add(agents...)
}

// atcd is one run of the daemon, in this process, with session discovery over the machine's home.
type atcd struct {
	t      *testing.T
	cancel context.CancelFunc
	done   chan error
	once   sync.Once
	err    error

	link *recordingLink
}

// startLabd runs atcd as `atcd run` does, with session discovery as its source over the home, the tmux directory
// and the process table of the machine, and the intervals of the tests. Each call is a new process: it reads
// lanes.json again, as a start of the daemon does.
func (m *machine) startLabd(prepare ...func(*recordingLink)) *atcd {
	m.t.Helper()
	dc := discovery.Config{
		Home: m.home.root, StateDir: m.paths.Dir, TmuxTmpDir: m.tmux.base, UID: m.tmux.uid,
		Procs: m.scope, Scale: discoveryScale, Logger: debugLogger(m.logs), Prices: pricing.Default(),
		// The Codex binary here is the test binary: asking it for its version would run the tests.
		CodexVersion: func(context.Context, proc.Proc) string { return m.codexVersion },
	}
	if m.metrics != nil {
		dc.Project, dc.SessionCost, dc.SessionContext = m.metrics.Projects().ID, m.metrics.SessionCost, m.metrics.SessionContext
	}
	source, err := discover.New(dc)
	if err != nil {
		m.t.Fatal(err)
	}
	m.source = source
	l := &atcd{t: m.t, done: make(chan error, 1), link: &recordingLink{}}
	for _, f := range prepare {
		f(l.link)
	}
	sampler := wellSampler{}
	if m.launchWorkers {
		sampler.home = m.home.root
	}
	cfg := daemon.Config{
		Paths: m.paths, OTLPAddr: "off", Version: "0.0.0-test", Source: source,
		Logger:  debugLogger(m.logs),
		Timing:  daemon.Timing{Scale: labdScale},
		Sampler: sampler, Prober: tools(m.t), Wake: make(chan struct{}), Delivery: m.newDelivery(),
		Dial: func(id daemon.Identity, credential string) (link.Link, error) {
			client, err := link.New(link.ServerLink{URL: id.ConsoleURL, CASHA256: id.CASHA256})
			if err != nil {
				return nil, err
			}
			l.link.Link = client.WithIdentity(id.MachineID, credential)
			return l.link, nil
		},
	}
	if m.launchWorkers {
		cfg.Handler = m.launchHandler()
	}
	if m.metrics != nil {
		cfg.Metrics, cfg.OTLPAddr = m.metrics, "127.0.0.1:0"
	}
	ctx, cancel := context.WithCancel(context.Background())
	l.cancel = cancel
	go func() { l.done <- daemon.Run(ctx, cfg) }()
	m.t.Cleanup(func() { _ = l.Stop() })
	return l
}

// Stop ends atcd, as a service manager does, and returns what Run returned.
func (l *atcd) Stop() error {
	l.once.Do(func() {
		l.cancel()
		select {
		case l.err = <-l.done:
		case <-time.After(wait):
			l.t.Error("atcd did not stop")
		}
	})
	return l.err
}

// status asks atcd for its status over its local socket, as `atc status` does.
func (m *machine) status() (localapi.Status, error) {
	return localapi.NewClient(m.paths.Socket).Status(context.Background())
}

// wellSampler measures a machine that is well, without running anything.
type wellSampler struct{ home string }

func (s wellSampler) Sample(context.Context) (daemon.Sample, error) {
	home := s.home
	if home == "" {
		home = "/home/user"
	}
	return daemon.Sample{
		Cores: 8,
		Load: protocol.MachineLoad{
			Load1: 1, Load5: 1, Load15: 1, MemoryTotalBytes: 32 << 30, MemoryAvailableBytes: 16 << 30, MemoryPressure: protocol.PressureNormal,
		},
		Volumes: []protocol.Volume{{Path: home, Roles: []string{"home", "worktrees"}, FreeBytes: 500 << 30, TotalBytes: 1000 << 30}},
	}, nil
}

// tools gives atcd the provider CLIs and tmux of a machine that has them, without running any: the executables
// are empty files, and the commands atcd asks them answer without running anything.
func tools(t *testing.T) *daemon.Prober {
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

// eventually polls until a condition holds, and fails the test when it does not within wait.
func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	until(t, what, func() string {
		if condition() {
			return ""
		}
		return "it did not"
	})
}

// until polls until a check answers the empty string, and fails the test with the last answer when it does not
// within wait.
func until(t *testing.T, what string, check func() string) {
	t.Helper()
	deadline := time.Now().Add(wait)
	var why string
	for time.Now().Before(deadline) {
		if why = check(); why == "" {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s: %s", wait, what, why)
}

// eventLog renders the event log of the console, for a failure to be read from.
func (m *machine) eventLog() string {
	var out strings.Builder
	var list struct {
		Events []protocol.EventRecord `json:"events"`
	}
	got, err := m.owner.try(http.MethodGet, "/v1/events?limit=1000", nil)
	if err != nil || got.status != http.StatusOK || json.Unmarshal(got.body, &list) != nil {
		return "the console does not answer"
	}
	for _, e := range list.Events {
		data := string(e.Data)
		if len(data) > 160 {
			data = data[:160] + "..."
		}
		_, _ = fmt.Fprintf(&out, "%4d %-34s %s/%s %s\n", e.Rev, e.Type, e.Subject.Kind, e.Subject.ID, data)
	}
	return out.String()
}
