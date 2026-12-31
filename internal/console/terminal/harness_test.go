package terminal_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/daemon"
	dterm "github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/fakeagent"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
	"github.com/bkuberek/codeatc/internal/testwait"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

const (
	ownerLogin = "owner@example.com"
	baseURL    = "https://console.example.ts.net"
)

var (
	ownerToken = strings.Repeat("ab", 32)
	// fakeCLIPath is the fake provider CLI of the daemon's tests, built once: tests never start a real one.
	fakeCLIPath string
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fakecli-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fakeCLIPath = filepath.Join(dir, "fakecli")
	build := exec.Command(goTool(), "build", "-o", fakeCLIPath, "../../daemon/terminal/testdata/fakecli")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "building the fake CLI: %v\n%s", err, out)
		os.Exit(1)
	}
	code := storetest.Run(m)
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// goTool is the go command that builds the fake CLI.
func goTool() string {
	if path, err := exec.LookPath("go"); err == nil {
		return path
	}
	return filepath.Join(os.Getenv("GOROOT"), "bin", "go")
}

// logBuffer collects the console's log.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// env is a console on a real Postgres with the terminal module, served by httptest. The server has a short read
// timeout, as the console's has: a socket or a stream that outlives it would show a deadline that was not cleared.
// Its idle timeout is longer than the clients' (90 seconds, http.DefaultTransport's), as the console's 120 seconds
// are longer than atcd's: without one, an idle connection would be closed at the read timeout, and a client that
// sent a POST on it just then would read EOF.
type env struct {
	t   *testing.T
	st  *store.Store
	con *console.Console
	mod *terminal.Module
	srv *httptest.Server
	log *logBuffer
	// skew is how far a test moved the store's clock ahead of the real time (advance).
	skew atomic.Int64
}

func newEnv(t *testing.T, modOpts ...terminal.Option) *env {
	t.Helper()
	e := &env{t: t}
	st := storetest.New(t, store.WithClock(func() time.Time { return time.Now().Add(time.Duration(e.skew.Load())) }))
	cfg, err := console.LoadConfig(func(name string) string {
		return map[string]string{
			console.EnvDatabaseURL: "postgres://atc_tower@localhost/atc_tower", console.EnvOwnerTokenHash: protocol.Digest(ownerToken),
			console.EnvOwnerLogin: ownerLogin, console.EnvBaseURL: baseURL,
		}[name]
	})
	if err != nil {
		t.Fatal(err)
	}
	logs := &logBuffer{}
	mod := terminal.New(modOpts...)
	con, err := console.New(cfg, st,
		console.WithLogger(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))),
		console.WithWatchPoll(20*time.Millisecond), console.WithKeepalive(time.Hour), console.WithModules(mod))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(con.Handler())
	srv.Config.ReadTimeout = 700 * time.Millisecond
	srv.Config.IdleTimeout = 2 * time.Minute
	srv.Start()
	t.Cleanup(srv.Close)
	t.Cleanup(con.Close)
	e.st, e.con, e.mod, e.srv, e.log = st, con, mod, srv, logs
	return e
}

// advance moves the store's clock ahead of the real time.
func (e *env) advance(d time.Duration) { e.skew.Add(int64(d)) }

func (e *env) ctx() context.Context { return e.t.Context() }

// browser is the owner's browser.
type browser struct {
	e      *env
	client *http.Client
	cookie *http.Cookie
}

// reply is one answer, read whole.
type reply struct {
	*http.Response
	Body []byte
}

func (r reply) json(t testing.TB, v any) {
	t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		t.Fatalf("answer %d is not JSON for %T: %v\n%s", r.StatusCode, v, err, r.Body)
	}
}

func (r reply) code() string {
	var body protocol.ErrorBody
	if json.Unmarshal(r.Body, &body) != nil {
		return ""
	}
	return body.Error.Code
}

func (e *env) owner() *browser {
	b := &browser{e: e, client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	r := b.do(http.MethodPost, "/v1/session", map[string]string{"token": ownerToken})
	if r.StatusCode != http.StatusOK {
		e.t.Fatalf("sign-in = %d %s", r.StatusCode, r.Body)
	}
	for _, c := range r.Cookies() {
		if c.Name == console.SessionCookie {
			b.cookie = c
		}
	}
	if b.cookie == nil {
		e.t.Fatal("no session cookie")
	}
	return b
}

func (b *browser) do(method, path string, body any, mutate ...func(*http.Request)) reply {
	b.e.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			b.e.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(b.e.ctx(), method, b.e.srv.URL+path, reader)
	if err != nil {
		b.e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", protocol.MediaJSON)
	}
	req.Header.Set(console.HeaderTailscaleLogin, " Owner@Example.COM ")
	if method != http.MethodGet {
		req.Header.Set("Origin", baseURL)
	}
	if b.cookie != nil {
		req.AddCookie(b.cookie)
	}
	for _, m := range mutate {
		m(req)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		b.e.t.Fatal(err)
	}
	return reply{Response: resp, Body: raw}
}

func (b *browser) get(path string) reply { b.e.t.Helper(); return b.do(http.MethodGet, path, nil) }
func (b *browser) post(path string, body any) reply {
	b.e.t.Helper()
	return b.do(http.MethodPost, path, body)
}

// dial opens a WebSocket as the owner's browser does, from the console's own page. The refusal of an upgrade is its
// status and error code; a socket is returned when the console upgraded.
func (b *browser) dial(path string, mutate ...func(http.Header)) (*websocket.Conn, reply) {
	b.e.t.Helper()
	header := http.Header{}
	header.Set(console.HeaderTailscaleLogin, ownerLogin)
	header.Set("Origin", baseURL)
	if b.cookie != nil {
		header.Set("Cookie", console.SessionCookie+"="+b.cookie.Value)
	}
	for _, m := range mutate {
		m(header)
	}
	conn, resp, err := websocket.Dial(b.e.ctx(), "ws"+strings.TrimPrefix(b.e.srv.URL, "http")+path, &websocket.DialOptions{
		HTTPHeader: header, Subprotocols: []string{protocol.SubprotocolAttach},
	})
	if err == nil {
		conn.SetReadLimit(protocol.MaxRelayMessageBytes)
		b.e.t.Cleanup(func() { _ = conn.CloseNow() })
		return conn, reply{}
	}
	var refused reply
	if resp != nil {
		refused.Response = resp
		refused.Body, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
	}
	return nil, refused
}

// dialRefused dials an attach the test expects the console to refuse, and returns the refusal. A socket that was
// admitted, or a dial that failed without an answer, fails the test and says which: the reply of either has no
// response, and reading its status would panic.
func (b *browser) dialRefused(what, path string, mutate ...func(http.Header)) reply {
	b.e.t.Helper()
	conn, refused := b.dial(path, mutate...)
	if conn != nil {
		b.e.t.Fatalf("%s was admitted, not refused", what)
	}
	if refused.Response == nil {
		b.e.t.Fatalf("%s failed without an answer from the console", what)
	}
	return refused
}

// attachPath is the route of an attach with its query.
func attachPath(laneID string, p protocol.AttachParams) string {
	return "/v1/sessions/" + laneID + "/attach?" + p.Query()
}

func interactive() protocol.AttachParams { return protocol.AttachParams{Cols: 100, Rows: 30} }

// machine is a machine that joined the console, and the atcd side of it when one runs.
type machine struct {
	e      *env
	name   string
	id     string
	client *link.Client
	epoch  int64
	home   string

	// What atcd runs with, once start is called.
	state, bin, socket string
	// fakeMode is the ATC_FAKE_MODE of the fake CLI, and seq the next sequence number of events uploaded by hand.
	fakeMode string
	seq      int64
	handler  *dterm.Handler
	host     *e2eHost
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

// join registers a machine through the owner's join token, and opens its first session and heartbeat. The report
// names the home directory, which the console places worktrees under.
func (e *env) join(name, home string) *machine {
	e.t.Helper()
	owner := e.owner()
	r := owner.post(protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: name})
	if r.StatusCode != http.StatusCreated {
		e.t.Fatalf("join token = %d %s", r.StatusCode, r.Body)
	}
	var created protocol.JoinTokenCreated
	r.json(e.t, &created)
	js, err := protocol.ParseJoinString(created.JoinString)
	if err != nil {
		e.t.Fatal(err)
	}
	anonymous, err := link.New(link.ServerLink{URL: e.srv.URL})
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(anonymous.Close)
	got, err := anonymous.Register(e.ctx(), protocol.RegisterRequest{
		JoinToken: js.Token, MachineID: e.st.NewID(), Name: name, OS: "linux", Arch: "amd64", LabdVersion: "0.1.0",
	})
	if err != nil {
		e.t.Fatal(err)
	}
	m := &machine{e: e, name: name, id: got.MachineID, client: anonymous.WithIdentity(got.MachineID, got.Credential), home: home}
	m.openSession([]string{protocol.FeatureOwnerOverride})
	m.heartbeat()
	return m
}

// openSession opens a new epoch of the machine whose atcd names the features: owner_override for the machines join
// makes, none for an older atcd.
func (m *machine) openSession(features []string) {
	m.e.t.Helper()
	session, err := m.client.OpenSession(m.e.ctx(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.1.0", Features: features,
		Manifest: protocol.Manifest{
			Hostname: m.name, OS: "linux", Arch: "amd64", Tmux: protocol.TmuxInfo{Present: true, Path: "/usr/bin/tmux", Version: "3.8"},
		},
	})
	if err != nil {
		m.e.t.Fatal(err)
	}
	m.epoch = session.Epoch
}

// heartbeat sends a healthy report with the home volume, which marks the machine reachable.
func (m *machine) heartbeat() {
	m.e.t.Helper()
	m.heartbeatWith(nil)
}

// heartbeatWith sends the healthy report as change leaves it, such as a machine short of memory.
func (m *machine) heartbeatWith(change func(*protocol.ResourceReport)) {
	m.e.t.Helper()
	report := &protocol.ResourceReport{
		IntervalMs: 10000,
		Machine: protocol.MachineReport{
			Cores:       8,
			MachineLoad: protocol.MachineLoad{Load1: 1, MemoryTotalBytes: 64 << 30, MemoryAvailableBytes: 40 << 30, MemoryPressure: protocol.PressureNormal},
			Volumes:     []protocol.Volume{{Path: m.home, Roles: []string{"home"}, FreeBytes: 1 << 40, TotalBytes: 2 << 40}},
		},
		Providers: []protocol.ProviderInfo{{Provider: "claude", Present: true, Version: "9.9.9", SignIn: protocol.SignedIn}},
		Capacity:  protocol.Capacity{Available: true, Reasons: []string{}},
	}
	if change != nil {
		change(report)
	}
	_, err := m.client.Heartbeat(m.e.ctx(), protocol.HeartbeatRequest{
		Epoch: m.epoch, Protocol: protocol.Version, Nonce: protocol.NewULID(), Report: report,
	})
	if err != nil {
		m.e.t.Fatal(err)
	}
}

// e2eHost is the daemon as the terminal handler sees it, over a real link: events go to the console's upload route,
// relays are dialed on its relay route, and the journal's applied keys are kept in memory.
type e2eHost struct {
	m *machine

	mu      sync.Mutex
	applied map[string]string
	seq     int64
	pending []protocol.Event
	wake    chan struct{}
	rejects []protocol.UploadRejection
	events  []protocol.Event
	paths   daemon.Paths
	dials   int
}

var _ daemon.HandlerHost = (*e2eHost)(nil)

func (h *e2eHost) Emit(_ context.Context, spec daemon.EventSpec) (protocol.Event, error) {
	data, err := json.Marshal(spec.Data)
	if err != nil {
		return protocol.Event{}, err
	}
	h.mu.Lock()
	h.seq++
	at := spec.At
	if at.IsZero() {
		at = time.Now()
	}
	event := protocol.Event{
		Seq: h.seq, ID: protocol.NewULID(), Type: spec.Type, OccurredAt: at.UnixMilli(),
		LaneID: protocol.NullString(spec.LaneID), Generation: spec.Generation, Data: data,
	}
	if err := event.ValidateUpload(); err != nil {
		h.seq--
		h.mu.Unlock()
		return protocol.Event{}, fmt.Errorf("%w: %w", daemon.ErrInvalidEvent, err)
	}
	h.pending = append(h.pending, event)
	h.events = append(h.events, event)
	h.mu.Unlock()
	select {
	case h.wake <- struct{}{}:
	default:
	}
	return event, nil
}

// upload sends what atcd journaled, in order, as the link loop does.
func (h *e2eHost) upload(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.wake:
		case <-time.After(200 * time.Millisecond):
		}
		h.mu.Lock()
		batch := append([]protocol.Event(nil), h.pending...)
		h.mu.Unlock()
		if len(batch) == 0 {
			continue
		}
		reply, err := h.m.client.Upload(ctx, protocol.UploadRequest{Epoch: h.m.epoch, Events: batch})
		if err != nil {
			continue
		}
		h.mu.Lock()
		h.pending = h.pending[len(batch):]
		h.rejects = append(h.rejects, reply.Rejected...)
		h.mu.Unlock()
	}
}

func (h *e2eHost) rejected() []protocol.UploadRejection {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]protocol.UploadRejection(nil), h.rejects...)
}

func (h *e2eHost) Projects() []protocol.ProjectRef { return nil }
func (h *e2eHost) SetWarning(string, bool)         {}
func (h *e2eHost) SetParseRejects(int)             {}
func (h *e2eHost) Logger() *slog.Logger            { return slog.Default() }
func (h *e2eHost) Paths() daemon.Paths             { return h.paths }
func (h *e2eHost) MachineName() string             { return h.m.name }
func (h *e2eHost) Now() time.Time                  { return time.Now() }

func (h *e2eHost) Applied(_ context.Context, key string) (string, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	outcome, ok := h.applied[key]
	return outcome, ok, nil
}

func (h *e2eHost) MarkApplied(_ context.Context, key, outcome string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.applied[key]; !ok {
		h.applied[key] = outcome
	}
	return nil
}

func (h *e2eHost) DialRelay(ctx context.Context, relayID string) (*websocket.Conn, error) {
	h.mu.Lock()
	h.dials++
	h.mu.Unlock()
	return h.m.client.DialRelay(ctx, h.m.epoch, relayID)
}

// dialed is how many relay sockets atcd opened.
func (h *e2eHost) dialed() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.dials
}

// start runs atcd's terminal side for the machine: the real handler on a tmux server of its own, with the fake CLI
// for claude and codex, applying the desired state the console publishes, uploading the events it journals, and
// heartbeating. Nothing of the person running the test is touched: its tmux socket is disposable.
func (m *machine) start(timing dterm.Timing) {
	m.e.t.Helper()
	for _, tool := range []string{"tmux", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			m.e.t.Skipf("%s is not installed: these tests run against the real tool", tool)
		}
	}
	base := filepath.Dir(m.home)
	m.state, m.bin = filepath.Join(base, "state"), filepath.Join(base, "bin")
	for _, dir := range []string{m.home, m.state, m.bin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			m.e.t.Fatal(err)
		}
	}
	for _, tool := range []string{"tmux", "git"} {
		path, _ := exec.LookPath(tool)
		if err := os.Symlink(path, filepath.Join(m.bin, tool)); err != nil {
			m.e.t.Fatal(err)
		}
	}
	// The fake runs under its own file name, so that no real atcd on the machine takes it for a session (fakeagent).
	for _, name := range []string{"claude", "codex"} {
		if _, err := fakeagent.Install(fakeCLIPath, m.bin, name); err != nil {
			m.e.t.Fatal(err)
		}
	}
	var random [6]byte
	if _, err := rand.Read(random[:]); err != nil {
		m.e.t.Fatal(err)
	}
	m.socket = "lab-test-" + hex.EncodeToString(random[:])
	tmuxtest.Own(m.e.t, tmuxtest.Socket("/tmp", m.socket))
	envFile := filepath.Join(m.home, ".config", "atcd", "env")
	if err := os.MkdirAll(filepath.Dir(envFile), 0o700); err != nil {
		m.e.t.Fatal(err)
	}
	envText := "CODEX_HOME=" + filepath.Join(m.home, ".codex") + "\n"
	if m.fakeMode != "" {
		envText += "ATC_FAKE_MODE=" + m.fakeMode + "\n"
	}
	if err := os.WriteFile(envFile, []byte(envText), 0o600); err != nil {
		m.e.t.Fatal(err)
	}

	m.handler = dterm.New(dterm.Config{
		Scopes:     tmuxtest.NoScopes{},
		SocketName: m.socket, Home: m.home, EnvFile: envFile, CodexHome: filepath.Join(m.home, ".codex"), Timing: timing,
		Prober:  &daemon.Prober{Dirs: []string{m.bin}, Timeout: 10 * time.Second},
		Environ: func() []string { return []string{"HOME=" + m.home, "USER=tester", "LOGNAME=tester", "SHELL=/bin/sh"} },
	})
	m.host = &e2eHost{m: m, applied: map[string]string{}, wake: make(chan struct{}, 1), paths: daemon.PathsIn(m.state)}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	if err := m.handler.Bind(ctx, m.host); err != nil {
		m.e.t.Fatal(err)
	}
	m.wg.Add(2)
	go func() { defer m.wg.Done(); m.host.upload(ctx) }()
	go func() { defer m.wg.Done(); m.sync(ctx) }()
	m.e.t.Cleanup(m.stop)
}

// sync is the desired-state loop of atcd, without its watch stream: it reads the console's desired state every
// 30 milliseconds and applies what changed, and heartbeats now and then.
func (m *machine) sync(ctx context.Context) {
	var held int64
	lastBeat := time.Now()
	for ctx.Err() == nil {
		state, err := m.client.Desired(ctx, m.epoch, held)
		if err == nil && !state.Unchanged {
			clean, _ := state.Sanitize()
			if err := m.handler.Apply(ctx, clean); err == nil {
				held = clean.Rev
			}
		}
		if time.Since(lastBeat) > time.Second {
			_, _ = m.client.Heartbeat(ctx, protocol.HeartbeatRequest{Epoch: m.epoch, Protocol: protocol.Version, Nonce: protocol.NewULID()})
			lastBeat = time.Now()
		}
		select {
		case <-ctx.Done():
		case <-time.After(30 * time.Millisecond):
		}
	}
}

// stop ends atcd's side and the tmux server it started, and removes what the test made.
func (m *machine) stop() {
	if m.cancel == nil {
		return
	}
	m.cancel()
	m.wg.Wait()
	m.handler.Wait()
	tmuxtest.Stop(m.e.t, tmuxtest.Socket("/tmp", m.socket))
	_ = os.Remove(filepath.Join("/tmp", fmt.Sprintf("tmux-%d", os.Getuid()), m.socket))
	_ = os.RemoveAll(filepath.Dir(m.home))
	m.cancel = nil
}

// tmux runs a tmux command on the machine's server.
func (m *machine) tmux(args ...string) string {
	m.e.t.Helper()
	out, err := exec.Command("tmux", append([]string{"-u", "-f", "/dev/null", "-L", m.socket}, args...)...).Output()
	if err != nil {
		m.e.t.Fatalf("tmux %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

// newHome makes the directory of a machine under /tmp, whose path stays short enough for a tmux socket.
func newHome(t *testing.T) string {
	t.Helper()
	base, err := os.MkdirTemp("/tmp", "lc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	return filepath.Join(base, "home")
}

// git runs git in a directory of a test, with an identity of its own.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// project registers a project whose checkout is on the machine, with a bare origin that holds a commit.
func (m *machine) project(slug string) store.Project {
	m.e.t.Helper()
	root := filepath.Join(filepath.Dir(m.home), "repos", slug)
	origin, checkout := filepath.Join(root, "origin.git"), filepath.Join(root, "checkout")
	if err := os.MkdirAll(origin, 0o755); err != nil {
		m.e.t.Fatal(err)
	}
	git(m.e.t, origin, "init", "--bare", "--initial-branch=main")
	git(m.e.t, root, "clone", origin, checkout)
	git(m.e.t, checkout, "checkout", "-B", "main")
	if err := os.WriteFile(filepath.Join(checkout, "README.md"), []byte("hello\n"), 0o644); err != nil {
		m.e.t.Fatal(err)
	}
	git(m.e.t, checkout, "add", ".")
	git(m.e.t, checkout, "commit", "-m", "first")
	git(m.e.t, checkout, "push", "origin", "main")
	p, err := m.e.st.CreateProject(m.e.ctx(), store.NewProject{
		Slug: slug, Name: slug, AllowedMachineIDs: []string{m.id},
		Repositories: []store.NewRepository{{Slug: slug, RepoURL: origin, DefaultBranch: "main"}},
	}, ownerLogin)
	if err != nil {
		m.e.t.Fatal(err)
	}
	if err := m.e.st.SetRepositoryCheckout(m.e.ctx(), *p.HomeRepositoryID, m.id, checkout, ""); err != nil {
		m.e.t.Fatal(err)
	}
	return p
}

// waitFor polls until the condition holds or fifteen seconds pass.
func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	if !testwait.Until(15*time.Second, 5*time.Millisecond, condition) {
		t.Fatalf("timed out waiting for %s", what)
	}
}

// markUnreachable marks the machines whose heartbeat is more than a millisecond old, once there is one: it waits
// on the store's clock passing that millisecond, not on a sleep.
func markUnreachable(t *testing.T, e *env) {
	t.Helper()
	if !testwait.Until(15*time.Second, time.Millisecond, func() bool {
		ids, err := e.st.MarkUnreachable(e.ctx(), time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		return len(ids) > 0
	}) {
		t.Fatal("no machine went stale")
	}
}

// session reads a stored session.
func (e *env) session(laneID string) store.Session {
	e.t.Helper()
	s, err := e.st.GetSession(e.ctx(), laneID)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

// waitSession waits until a stored session satisfies a condition.
func (e *env) waitSession(laneID, what string, condition func(store.Session) bool) store.Session {
	e.t.Helper()
	var got store.Session
	waitFor(e.t, what+"\nconsole log:\n"+e.log.String(), func() bool {
		s, err := e.st.GetSession(e.ctx(), laneID)
		if err != nil {
			return false
		}
		got = s
		return condition(s)
	})
	return got
}

// launch asks for a launch as the owner and returns the lane.
func (e *env) launch(b *browser, body map[string]any) (string, reply) {
	e.t.Helper()
	r := b.post(terminal.PathLaunches, body)
	var out struct {
		LaneID string `json:"lane_id"`
	}
	if r.StatusCode < 300 {
		r.json(e.t, &out)
	}
	return out.LaneID, r
}

// term reads a browser's attach socket for terminal bytes.
type term struct {
	t    *testing.T
	conn *websocket.Conn
	seen strings.Builder
}

// until reads until the text has been seen, or the limit passes.
func (tm *term) until(want string, limit time.Duration) bool {
	tm.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	for !strings.Contains(tm.seen.String(), want) {
		kind, data, err := tm.conn.Read(ctx)
		if err != nil {
			return false
		}
		if kind == websocket.MessageBinary {
			tm.seen.Write(data)
		}
	}
	return true
}

func (tm *term) send(data string) {
	tm.t.Helper()
	if err := tm.conn.Write(context.Background(), websocket.MessageBinary, []byte(data)); err != nil {
		tm.t.Fatal(err)
	}
}

func (tm *term) resize(cols, rows int) {
	tm.t.Helper()
	data, err := protocol.EncodeFrame(protocol.NewResize(cols, rows))
	if err != nil {
		tm.t.Fatal(err)
	}
	if err := tm.conn.Write(context.Background(), websocket.MessageText, data); err != nil {
		tm.t.Fatal(err)
	}
}

// closeCode reads until the socket closes, and returns the code the console closed it with.
func (tm *term) closeCode(limit time.Duration) websocket.StatusCode {
	tm.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	for {
		_, _, err := tm.conn.Read(ctx)
		if err != nil {
			return websocket.CloseStatus(err)
		}
	}
}

// observed is a session atcd found on a tmux server of the owner's, as a row of discovery.
func observedRow(pid int, socket, target string) protocol.SessionRow {
	started := time.Now().UnixMilli() - 3600_000 + int64(pid)
	return protocol.SessionRow{
		Generation: 1, Provider: protocol.ProviderClaude, Kind: protocol.KindObserved, PID: pid, ProcessStartedAt: started,
		ProviderSessionID: fmt.Sprintf("provider-%d", pid), CWD: "/home/user/repo", TerminalKind: protocol.TerminalTmux,
		TmuxSocket: socket, TmuxTarget: target, Title: "by hand", CLIVersion: "2.1.300",
		State: protocol.StateIdle, StateSource: protocol.SourceRegistry, StateAt: started, StartedAt: started, LastActivityAt: started,
	}
}

// observe reports an observed session of the machine, as discovery does, and returns the lane the console gave it.
// The events go through atcd's side when it runs, and straight to the upload route when it does not.
func (m *machine) observe(row protocol.SessionRow) string {
	m.e.t.Helper()
	if m.host != nil {
		if _, err := m.host.Emit(m.e.ctx(), daemon.EventSpec{Type: protocol.EventSessionUpdated, Data: row}); err != nil {
			m.e.t.Fatal(err)
		}
	} else {
		m.seq++
		event, err := protocol.NewEvent(m.seq, protocol.NewULID(), protocol.EventSessionUpdated, time.Now().UnixMilli(), "", 0, row)
		if err != nil {
			m.e.t.Fatal(err)
		}
		if _, err := m.client.Upload(m.e.ctx(), protocol.UploadRequest{Epoch: m.epoch, Events: []protocol.Event{event}}); err != nil {
			m.e.t.Fatal(err)
		}
	}
	var lane string
	waitFor(m.e.t, "the observed session to be stored", func() bool {
		sessions, err := m.e.st.ListSessions(m.e.ctx(), store.SessionFilter{MachineID: m.id, Limit: 100})
		if err != nil {
			return false
		}
		for _, s := range sessions {
			if s.Kind == store.KindObserved && deref(s.PID) == row.PID {
				lane = s.LaneID
			}
		}
		return lane != ""
	})
	return lane
}

// ownerServer is a tmux server of the owner's, standing in for one they run by hand: the console never starts or
// stops anything on it.
type ownerServer struct {
	t    *testing.T
	path string
}

func newOwnerServer(t *testing.T, script string) *ownerServer {
	t.Helper()
	s := &ownerServer{t: t}
	s.path = tmuxtest.NewSocket(t)
	if out, err := s.tmux("new-session", "-d", "-s", "byhand", "-x", "100", "-y", "30", "/bin/sh", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("tmux new-session: %v\n%s", err, out)
	}
	return s
}

func (s *ownerServer) tmux(args ...string) *exec.Cmd {
	cmd := exec.Command("tmux", append([]string{"-u", "-f", "/dev/null", "-S", s.path}, args...)...)
	cmd.Env = append(os.Environ(), "TMUX=", "TMUX_PANE=", "TMUX_TMPDIR=")
	return cmd
}

func (s *ownerServer) out(args ...string) string {
	s.t.Helper()
	out, err := s.tmux(args...).Output()
	if err != nil {
		s.t.Fatalf("tmux %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}
