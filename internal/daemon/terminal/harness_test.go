package terminal_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/fakeagent"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

// fakeCLIPath is the fake provider CLI, built once for the tests of this package.
var fakeCLIPath string

// TestMain builds the fake provider CLI that stands in for claude and codex: tests never start a real one.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fakecli-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fakeCLIPath = filepath.Join(dir, "fakecli")
	build := exec.Command(goTool(), "build", "-o", fakeCLIPath, "./testdata/fakecli")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "building the fake CLI: %v\n%s", err, out)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// The variables that steer the fake CLI, which reach it through the env file of a launch.
const (
	// fakeRecordEnv names the file the fake writes what it was started with to.
	fakeRecordEnv = "ATC_FAKE_RECORD"
	// fakeModeEnv is "idle" (the default), "stubborn" (ignores SIGTERM), "exit" (exits at once with status 3) or
	// "hookreview" (a fake Codex shows its composer, then "Hooks need review" until Escape).
	fakeModeEnv = "ATC_FAKE_MODE"
	// fakeCodexEnv is how a fake Codex shows its thread: "lock" (the writer lock and the rollout, the default),
	// "rollout" (the rollout alone), "two" (two rollouts for the directory, no lock) or "none".
	fakeCodexEnv = "ATC_FAKE_CODEX"
	// fakeReviewDelayEnv is how long a fake Codex in "hookreview" mode shows its composer before the dialog.
	fakeReviewDelayEnv = "ATC_FAKE_REVIEW_DELAY"
	// fakeThread is the thread the fake Codex owns.
	fakeThread = "0198a2b4-7c3d-7e5f-9a1b-2c3d4e5f6a7b"
)

// fakeRecord is what the fake CLI writes of its start.
type fakeRecord struct {
	Name string            `json:"name"`
	Args []string          `json:"args"`
	CWD  string            `json:"cwd"`
	Env  map[string]string `json:"env"`
	PID  int               `json:"pid"`
}

// goTool is the go command that builds the fake CLI.
func goTool() string {
	if path, err := exec.LookPath("go"); err == nil {
		return path
	}
	return filepath.Join(os.Getenv("GOROOT"), "bin", "go")
}

// requireTools skips a test, with a clear reason, when tmux or git is not installed. CI installs both.
func requireTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"tmux", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed: these tests run against the real tool", tool)
		}
	}
}

// eventLog collects what the handler journals.
type eventLog struct {
	mu     sync.Mutex
	events []protocol.Event
}

func (l *eventLog) add(e protocol.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
}

func (l *eventLog) all() []protocol.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]protocol.Event(nil), l.events...)
}

// ofType returns the events of a type, in order.
func (l *eventLog) ofType(eventType string) []protocol.Event {
	var out []protocol.Event
	for _, e := range l.all() {
		if e.Type == eventType {
			out = append(out, e)
		}
	}
	return out
}

// fakeHost is the daemon as the handler sees it: it validates each event as the console will, keeps the events
// and the applied keys in memory, and dials relays at a test server standing in for the console.
type fakeHost struct {
	idleGuard func() bool
	t         *testing.T
	paths     daemon.Paths
	events    *eventLog
	log       *slog.Logger

	mu      sync.Mutex
	applied map[string]string
	seq     int64
	// failing makes Emit of these event types fail, as a journal that cannot be written does.
	failing map[string]bool
	relayTo string // the URL relay sockets are dialed at, with no path
	// projects is the registry of desired state the handler reads.
	projects []protocol.ProjectRef
	dials    []string
	// served are the files the console would answer GET /v1/machines/{id}/attachments/{id} with, and fetches
	// counts the fetches of each.
	served  map[string][]byte
	fetches map[string]int
}

// FetchAttachment answers a file of served, as the console's machine route would, and not_found for any other.
func (h *fakeHost) FetchAttachment(_ context.Context, id string, w io.Writer) error {
	h.mu.Lock()
	data, ok := h.served[id]
	if h.fetches == nil {
		h.fetches = map[string]int{}
	}
	h.fetches[id]++
	h.mu.Unlock()
	if !ok {
		return protocol.NewError(protocol.CodeNotFound, "no such file")
	}
	_, err := w.Write(data)
	return err
}

// serve makes the stand-in console answer a file.
func (h *fakeHost) serve(id string, data []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.served == nil {
		h.served = map[string][]byte{}
	}
	h.served[id] = data
}

func (h *fakeHost) fetched(id string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.fetches[id]
}

var _ daemon.HandlerHost = (*fakeHost)(nil)

func (h *fakeHost) Emit(_ context.Context, spec daemon.EventSpec) (protocol.Event, error) {
	data, err := json.Marshal(spec.Data)
	if err != nil {
		return protocol.Event{}, err
	}
	h.mu.Lock()
	if h.failing[spec.Type] {
		h.mu.Unlock()
		return protocol.Event{}, errors.New("the journal cannot be written")
	}
	h.seq++
	seq := h.seq
	h.mu.Unlock()
	at := spec.At
	if at.IsZero() {
		at = time.Now()
	}
	id := spec.ID
	if id == "" {
		id = protocol.NewULID()
	}
	event := protocol.Event{
		Seq: seq, ID: id, Type: spec.Type, OccurredAt: at.UnixMilli(),
		LaneID: protocol.NullString(spec.LaneID), Generation: spec.Generation, Data: data,
	}
	if err := event.ValidateUpload(); err != nil {
		return protocol.Event{}, fmt.Errorf("%w: %w", daemon.ErrInvalidEvent, err)
	}
	h.events.add(event)
	return event, nil
}

// fail makes Emit of an event type fail, or succeed again.
func (h *fakeHost) fail(eventType string, failing bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.failing == nil {
		h.failing = map[string]bool{}
	}
	h.failing[eventType] = failing
}

func (h *fakeHost) Projects() []protocol.ProjectRef {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.projects
}
func (h *fakeHost) SetWarning(string, bool) {}
func (h *fakeHost) SetParseRejects(int)     {}
func (h *fakeHost) Logger() *slog.Logger    { return h.log }

func (h *fakeHost) Applied(_ context.Context, key string) (string, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	outcome, ok := h.applied[key]
	return outcome, ok, nil
}

func (h *fakeHost) MarkApplied(_ context.Context, key, outcome string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.applied[key]; !ok {
		h.applied[key] = outcome
	}
	return nil
}

func (h *fakeHost) outcome(key string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.applied[key]
}

func (h *fakeHost) DialRelay(ctx context.Context, relayID string) (*websocket.Conn, error) {
	h.mu.Lock()
	h.dials = append(h.dials, relayID)
	target := h.relayTo
	h.mu.Unlock()
	if target == "" {
		return nil, errors.New("no console to dial")
	}
	conn, resp, err := websocket.Dial(ctx, target+"/relays/"+relayID, &websocket.DialOptions{Subprotocols: []string{protocol.SubprotocolRelay}})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(protocol.MaxRelayMessageBytes)
	return conn, nil
}

func (h *fakeHost) Paths() daemon.Paths { return h.paths }
func (h *fakeHost) MachineName() string { return "testbox" }
func (h *fakeHost) Now() time.Time      { return time.Now() }

// recordingDiscovery notes the launches it is told of.
type recordingDiscovery struct {
	mu       sync.Mutex
	launches []terminal.Launch
}

func (d *recordingDiscovery) NoteLaunch(l terminal.Launch) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.launches = append(d.launches, l)
}

func (d *recordingDiscovery) noted() []terminal.Launch {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]terminal.Launch(nil), d.launches...)
}

// rig is a handler bound to a fake host, on a tmux server of its own, with fake CLIs for claude and codex.
type rig struct {
	t         *testing.T
	home      string
	state     string
	bin       string
	socket    string
	codexHome string
	envFile   string
	host      *fakeHost
	events    *eventLog
	handler   *terminal.Handler
	cfg       terminal.Config
	console   *tmux.Console
	discovery *recordingDiscovery
	ctx       context.Context
	cancel    context.CancelFunc
	logs      *syncBuffer
}

// syncBuffer is a log buffer that tests read while the handler writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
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

// rigOptions adjust a rig before its handler starts.
type rigOptions struct {
	scopes terminal.Scopes
	procs  proc.Source
	timing terminal.Timing
	noTmux bool
	noBind bool
	// linkHome makes the home a symbolic link to a directory beside it, as macOS reaches /tmp and /var through
	// links to /private.
	linkHome bool
}

// newRig builds a rig. The directories live under /tmp, because a tmux socket path is limited to about 100
// bytes, which t.TempDir() can exceed on macOS.
func newRig(t *testing.T, opts ...func(*rigOptions)) *rig {
	t.Helper()
	requireTools(t)
	o := rigOptions{procs: proc.System(), scopes: tmuxtest.NoScopes{}}
	for _, opt := range opts {
		opt(&o)
	}
	base, err := os.MkdirTemp("/tmp", "lt-")
	if err != nil {
		t.Fatal(err)
	}
	var random [6]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	r := &rig{
		t: t, home: filepath.Join(base, "home"), state: filepath.Join(base, "state"), bin: filepath.Join(base, "bin"),
		socket: "lab-test-" + hex.EncodeToString(random[:]), events: &eventLog{}, discovery: &recordingDiscovery{},
		logs: &syncBuffer{},
	}
	tmuxtest.Own(t, tmuxtest.Socket("/tmp", r.socket))
	if o.linkHome {
		target := filepath.Join(base, "home.real")
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		mustLink(t, target, r.home)
	}
	for _, dir := range []string{r.home, r.state, r.bin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r.codexHome = filepath.Join(r.home, ".codex")
	r.envFile = filepath.Join(r.home, ".config", "atcd", "env")
	installFake(t, r.bin, "claude")
	installFake(t, r.bin, "codex")
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	// The tools the handler finds are the ones in bin: tmux and git are linked in, and the fake CLIs are copies.
	if !o.noTmux {
		mustLink(t, tmuxPath, filepath.Join(r.bin, "tmux"))
	}
	mustLink(t, gitPath, filepath.Join(r.bin, "git"))
	r.writeEnv(nil)

	r.ctx, r.cancel = context.WithCancel(context.Background())
	r.host = &fakeHost{
		t: t, paths: daemon.PathsIn(r.state), events: r.events, applied: map[string]string{},
		log: slog.New(slog.NewTextHandler(r.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	timing := o.timing
	cfg := terminal.Config{
		Logger: r.host.log, SocketName: r.socket, Discovery: r.discovery, Home: r.home, CodexHome: r.codexHome,
		EnvFile: r.envFile, Timing: timing, Procs: o.procs, Scopes: o.scopes,
		Prober: &daemon.Prober{Dirs: []string{r.bin}, Timeout: 10 * time.Second},
		// The environment a launch copies its base from: a home of the test's own, and nothing of the person running it.
		Environ: func() []string { return []string{"HOME=" + r.home, "USER=tester", "LOGNAME=tester", "SHELL=/bin/sh"} },
	}
	r.cfg = cfg
	r.handler = terminal.New(cfg)
	console, err := tmux.NewConsole(tmux.Options{SocketName: r.socket, Binary: tmuxPath, Env: []string{"HOME=" + r.home, "PATH=/usr/bin:/bin"}})
	if err != nil {
		t.Fatal(err)
	}
	r.console = console
	t.Cleanup(r.close)
	if !o.noBind {
		if err := r.handler.Bind(r.ctx, r.host); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func mustLink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// close stops the handler, kills the test's tmux server, and removes what the rig made.
func (r *rig) close() {
	r.cancel()
	r.handler.Wait()
	tmuxtest.Stop(r.t, tmuxtest.Socket("/tmp", r.socket))
	_ = os.Remove(filepath.Join("/tmp", fmt.Sprintf("tmux-%d", os.Getuid()), r.socket))
	_ = os.RemoveAll(filepath.Dir(r.home))
}

// writeEnv writes the env file with the variables of the fake CLI and the extra ones, mode 0600.
func (r *rig) writeEnv(extra map[string]string) {
	r.t.Helper()
	vars := map[string]string{"CODEX_HOME": r.codexHome, fakeRecordEnv: filepath.Join(r.state, "fake-record.json")}
	for k, v := range extra {
		vars[k] = v
	}
	var b strings.Builder
	b.WriteString("# the secrets of the managed sessions\n")
	for k, v := range vars {
		fmt.Fprintf(&b, "%s=%s\n", k, v)
	}
	if err := os.MkdirAll(filepath.Dir(r.envFile), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(r.envFile, []byte(b.String()), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// record reads what the fake CLI wrote of its start.
func (r *rig) record() fakeRecord {
	r.t.Helper()
	path := filepath.Join(r.state, "fake-record.json")
	var rec fakeRecord
	waitFor(r.t, "the fake CLI's record", func() bool {
		raw, err := os.ReadFile(path)
		return err == nil && json.Unmarshal(raw, &rec) == nil && rec.PID != 0
	})
	return rec
}

// installFake installs the fake CLI in dir under a provider's name, as a wrapper that runs it under its own file name,
// so that no real atcd on the machine takes it for a session (fakeagent).
func installFake(t *testing.T, dir, name string) {
	t.Helper()
	if _, err := fakeagent.Install(fakeCLIPath, dir, name); err != nil {
		t.Fatal(err)
	}
}

// waitFor polls until the condition holds or ten seconds pass.
func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// waitEvent waits for the nth (1-based) event of a type, and returns it.
func (r *rig) waitEvent(eventType string, n int) protocol.Event {
	r.t.Helper()
	var found protocol.Event
	waitFor(r.t, fmt.Sprintf("the %s event number %d\nlogs:\n%s", eventType, n, r.logs.String()), func() bool {
		events := r.events.ofType(eventType)
		if len(events) < n {
			return false
		}
		found = events[n-1]
		return true
	})
	return found
}

// decode reads the data of an event into its payload type.
func decode[T any](t *testing.T, e protocol.Event) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(e.Data, &v); err != nil {
		t.Fatalf("event %s: %v", e.Type, err)
	}
	return v
}

// screenHas says whether the pane of a managed session shows a text.
func (r *rig) screenHas(name, want string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	screen, err := r.console.Capture(ctx, name)
	return err == nil && strings.Contains(screen, want)
}

// repo is a project's checkout and the remote it came from.
type repo struct {
	origin   string
	checkout string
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

// newRepo makes a repository with a commit on main, a bare origin that holds it, and a checkout of it.
func (r *rig) newRepo(name string) repo {
	r.t.Helper()
	root := filepath.Join(filepath.Dir(r.home), "repos", name)
	origin, checkout := filepath.Join(root, "origin.git"), filepath.Join(root, "checkout")
	if err := os.MkdirAll(origin, 0o755); err != nil {
		r.t.Fatal(err)
	}
	git(r.t, origin, "init", "--bare", "--initial-branch=main")
	git(r.t, root, "clone", origin, checkout)
	git(r.t, checkout, "checkout", "-B", "main")
	if err := os.WriteFile(filepath.Join(checkout, "README.md"), []byte("hello\n"), 0o644); err != nil {
		r.t.Fatal(err)
	}
	git(r.t, checkout, "add", ".")
	git(r.t, checkout, "commit", "-m", "first")
	git(r.t, checkout, "push", "origin", "main")
	return repo{origin: origin, checkout: checkout}
}

// launchItem is a valid launch of a claude worker in a checkout, as a console of release A2 sends it: with the handle
// the session has and the tmux session named for it. legacyItem is one stored before handles.
func (r *rig) launchItem(rp repo, mutate ...func(*protocol.LaunchItem)) protocol.LaunchItem {
	laneID := protocol.NewULID()
	now := time.Now()
	item := protocol.LaunchItem{
		LaunchID: protocol.NewULID(), LaneID: laneID, Generation: 1, Provider: protocol.ProviderClaude, Role: protocol.RoleWorker,
		Handle: "demo-worker-" + strings.ToLower(laneID[len(laneID)-6:]), TmuxSession: "lab-demo-worker-" + strings.ToLower(laneID[len(laneID)-6:]),
		Project: protocol.ProjectRef{
			ID: protocol.NewULID(), Slug: "demo", RepoURL: rp.origin, CheckoutPath: rp.checkout, DefaultBranch: "main",
		},
		Mode: protocol.ModeCheckout, PermissionMode: "default",
		RequestedAt: now.UnixMilli(), ExpiresAt: now.Add(10 * time.Minute).UnixMilli(),
	}
	for _, m := range mutate {
		m(&item)
	}
	tmuxSessions.Store(item.LaneID, item.TmuxSessionOf())
	return item
}

// legacyItem is a launch item stored before handles: it has no handle and no tmux_session, and its session is
// atc-<lane id in lowercase>.
func (r *rig) legacyItem(rp repo, mutate ...func(*protocol.LaunchItem)) protocol.LaunchItem {
	return r.launchItem(rp, append([]func(*protocol.LaunchItem){func(l *protocol.LaunchItem) { l.Handle, l.TmuxSession = "", "" }}, mutate...)...)
}

// worktreeOf gives a launch item a worktree under the rig's home, as the console computes it.
func (r *rig) worktreeOf(item *protocol.LaunchItem, branch string) {
	item.Mode = protocol.ModeWorktree
	item.Worktree = &protocol.WorktreeSpec{
		Path:   filepath.Join(r.home, "development", ".worktrees", item.Project.Slug, item.LaneID),
		Branch: branch, BaseRef: "origin/main",
	}
}

// apply hands the handler a snapshot of desired state.
func (r *rig) apply(d protocol.DesiredState) {
	r.t.Helper()
	d.AcceptLaunches = true
	if err := r.handler.Apply(r.ctx, d); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) applyLaunch(item protocol.LaunchItem) {
	r.t.Helper()
	r.apply(protocol.DesiredState{Rev: 1, Launches: []protocol.LaunchItem{item}})
}

// tmuxSessions remembers the tmux session each launch item of the tests names, by lane.
var tmuxSessions sync.Map

// session is the tmux name a lane's session is launched with: the launch item's tmux_session, which is atc-<lane id in
// lowercase> for an item stored before handles. A test that renames the session reads it by @lab_lane instead.
func session(laneID string) string {
	if name, ok := tmuxSessions.Load(laneID); ok {
		return name.(string)
	}
	return "lab-" + strings.ToLower(laneID)
}

// console is a test server that stands in for the console's relay route: it accepts each relay socket and hands it
// to the test.
type consoleStub struct {
	srv    *httptest.Server
	mu     sync.Mutex
	conns  map[string]chan *websocket.Conn
	opened []string
}

func newConsoleStub(t *testing.T) *consoleStub {
	t.Helper()
	s := &consoleStub{conns: map[string]chan *websocket.Conn{}}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		id := strings.TrimPrefix(req.URL.Path, "/relays/")
		conn, err := websocket.Accept(w, req, &websocket.AcceptOptions{Subprotocols: []string{protocol.SubprotocolRelay}})
		if err != nil {
			return
		}
		conn.SetReadLimit(protocol.MaxRelayMessageBytes)
		s.mu.Lock()
		s.opened = append(s.opened, id)
		s.mu.Unlock()
		s.channel(id) <- conn
		// The test owns the socket from here; keep the handler open until it is closed.
		<-req.Context().Done()
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *consoleStub) channel(id string) chan *websocket.Conn {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch, ok := s.conns[id]
	if !ok {
		ch = make(chan *websocket.Conn, 1)
		s.conns[id] = ch
	}
	return ch
}

// accepted waits for atcd to dial a relay and returns the console's end of its socket.
func (s *consoleStub) accepted(t *testing.T, relayID string) *websocket.Conn {
	t.Helper()
	select {
	case conn := <-s.channel(relayID):
		t.Cleanup(func() { _ = conn.CloseNow() })
		return conn
	case <-time.After(10 * time.Second):
		t.Fatalf("atcd did not open relay %s", relayID)
		return nil
	}
}

func (s *consoleStub) wsURL() string { return "ws" + strings.TrimPrefix(s.srv.URL, "http") }

// openSpec is the tmux session the handler would make for a launch, made by hand: what atcd leaves behind when it
// dies between creating a session and reporting it.
func openSpec(item protocol.LaunchItem, r *rig) tmux.PaneSpec {
	return tmux.PaneSpec{
		Name: session(item.LaneID), Window: item.Provider, Dir: item.Project.CheckoutPath,
		Command: []string{filepath.Join(r.bin, "claude"), "by-hand"},
		Options: []tmux.Option{
			{Key: tmux.OptionLane, Value: item.LaneID}, {Key: tmux.OptionLaunch, Value: item.LaunchID},
			{Key: tmux.OptionGeneration, Value: fmt.Sprint(item.Generation)},
		},
	}
}

// fastStart is the timing of a rig that does not wait the seconds of production for a process that died at start.
func fastStart() func(*rigOptions) {
	return func(o *rigOptions) {
		o.timing.StartWatch = []time.Duration{200 * time.Millisecond, 400 * time.Millisecond}
	}
}

// newRigOn is atcd started again on the state of a rig: a new handler, host and event log over the same
// directories, journal and tmux server, as a restart leaves them. The journal of the old host is not carried over,
// which is an atcd whose journal was wiped; tests that need it carry applied keys by hand.
func newRigOn(t *testing.T, old *rig) *rig {
	t.Helper()
	old.cancel()
	old.handler.Wait()
	r := *old
	r.events, r.discovery, r.logs = &eventLog{}, &recordingDiscovery{}, &syncBuffer{}
	r.ctx, r.cancel = context.WithCancel(context.Background())
	r.host = &fakeHost{
		t: t, paths: old.host.paths, events: r.events, applied: map[string]string{},
		log: slog.New(slog.NewTextHandler(r.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	r.cfg.Logger, r.cfg.Discovery = r.host.log, r.discovery
	r.handler = terminal.New(r.cfg)
	t.Cleanup(func() {
		r.cancel()
		r.handler.Wait()
	})
	if err := r.handler.Bind(r.ctx, r.host); err != nil {
		t.Fatal(err)
	}
	return &r
}
