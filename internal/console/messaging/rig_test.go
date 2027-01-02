package messaging_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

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

const (
	ownerLogin = "owner@example.com"
	baseURL    = "https://console.example.ts.net"
)

var (
	ownerToken = strings.Repeat("ab", 32)
	t0         = time.Date(2026, time.December, 13, 15, 0, 0, 0, time.UTC)
)

// rig is a real console on a real Postgres, served by httptest, with the messaging module and a clock the test
// moves. Machines are real registrations made through the console's own routes, and their daemons are the
// protocol's own client, so a send goes the way atcd's does.
type rig struct {
	t     *testing.T
	st    *store.Store
	clock *storetest.Clock
	con   *console.Console
	srv   *httptest.Server
	owner *browser
	mod   *messaging.Module
}

func newRig(t *testing.T, opts ...messaging.Option) *rig {
	t.Helper()
	clock := storetest.NewClock(t0)
	st := storetest.New(t, store.WithClock(clock.Now))
	vars := map[string]string{
		console.EnvDatabaseURL: "postgres://atc_tower@localhost/atc_tower", console.EnvOwnerTokenHash: protocol.Digest(ownerToken),
		console.EnvOwnerLogin: ownerLogin, console.EnvBaseURL: baseURL, console.EnvDataDir: t.TempDir(),
	}
	cfg, err := console.LoadConfig(func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	opts = append([]messaging.Option{messaging.WithReleaseEvery(20 * time.Millisecond)}, opts...)
	logs := &syncBuffer{}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the console's log:\n%s", logs.String())
		}
	})
	mod := messaging.New(opts...)
	con, err := console.New(cfg, st, console.WithLogger(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))),
		console.WithModules(mod))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(con.Handler())
	t.Cleanup(srv.Close)
	t.Cleanup(con.Close)
	r := &rig{t: t, st: st, clock: clock, con: con, srv: srv, mod: mod}
	r.owner = r.newBrowser().signIn()
	return r
}

func (r *rig) ctx() context.Context { return r.t.Context() }

// sweep runs the console's expiry jobs once, as its timer does.
func (r *rig) sweep() {
	r.t.Helper()
	if err := r.con.Sweep(r.ctx()); err != nil {
		r.t.Fatal(err)
	}
}

// --- the owner's browser ---

type browser struct {
	r      *rig
	client *http.Client
	cookie *http.Cookie
}

func (r *rig) newBrowser() *browser {
	return &browser{r: r, client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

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
	_ = json.Unmarshal(r.Body, &body)
	return body.Error.Code
}

func (b *browser) send(method, path string, body any) reply {
	b.r.t.Helper()
	got, err := b.do(method, path, body)
	if err != nil {
		b.r.t.Fatal(err)
	}
	return got
}

// do is send for a goroutine of a test, which cannot end the test: it answers the error instead.
func (b *browser) do(method, path string, body any) (reply, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return reply{}, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(b.r.ctx(), method, b.r.srv.URL+path, reader)
	if err != nil {
		return reply{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", protocol.MediaJSON)
	}
	req.Header.Set(console.HeaderTailscaleLogin, ownerLogin)
	if method != http.MethodGet {
		req.Header.Set("Origin", baseURL)
	}
	if b.cookie != nil {
		req.AddCookie(b.cookie)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return reply{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return reply{}, err
	}
	return reply{Response: resp, Body: raw}, nil
}

func (b *browser) get(path string) reply { b.r.t.Helper(); return b.send(http.MethodGet, path, nil) }

func (b *browser) signIn() *browser {
	b.r.t.Helper()
	r := b.send(http.MethodPost, "/v1/session", map[string]string{"token": ownerToken})
	if r.StatusCode != http.StatusOK {
		b.r.t.Fatalf("sign-in = %d %s", r.StatusCode, r.Body)
	}
	for _, c := range r.Cookies() {
		if c.Name == console.SessionCookie {
			b.cookie = c
		}
	}
	return b
}

// --- machines, projects, sessions ---

// machine is a registered machine with its session open: atcd's side of the protocol.
type machine struct {
	r          *rig
	name       string
	credential string
	id         string
	client     *link.Client
	epoch      int64
	// seq is the sequence number of the last event the machine uploaded.
	seq int64
}

// machine registers a machine the way atcd does, and opens its session.
func (r *rig) machine(name string) *machine {
	r.t.Helper()
	made := r.owner.send(http.MethodPost, protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: name})
	if made.StatusCode != http.StatusCreated {
		r.t.Fatalf("create join token = %d %s", made.StatusCode, made.Body)
	}
	var created protocol.JoinTokenCreated
	made.json(r.t, &created)
	js, err := protocol.ParseJoinString(created.JoinString)
	if err != nil {
		r.t.Fatal(err)
	}
	anonymous, err := link.New(link.ServerLink{URL: r.srv.URL})
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(anonymous.Close)
	got, err := anonymous.Register(r.ctx(), protocol.RegisterRequest{
		JoinToken: js.Token, MachineID: r.st.NewID(), Name: name, OS: "linux", Arch: "amd64", LabdVersion: "0.1.0",
	})
	if err != nil {
		r.t.Fatalf("register %s: %v", name, err)
	}
	m := &machine{r: r, name: name, credential: got.Credential, id: got.MachineID, client: anonymous.WithIdentity(got.MachineID, got.Credential)}
	m.open()
	return m
}

// open opens a session, which makes a new epoch.
func (m *machine) open() {
	m.r.t.Helper()
	opened, err := m.client.OpenSession(m.r.ctx(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.1.0",
		Manifest: protocol.Manifest{Hostname: m.name, OS: "linux", Arch: "amd64"},
	})
	if err != nil {
		m.r.t.Fatalf("open session: %v", err)
	}
	m.epoch = opened.Epoch
}

// report uploads message.report events as atcd's delivery does when it moves a message it holds.
func (m *machine) report(reports ...protocol.MessageReport) {
	m.r.t.Helper()
	events := make([]protocol.Event, 0, len(reports))
	for _, rep := range reports {
		m.seq++
		ev, err := protocol.NewEvent(m.seq, protocol.NewULID(), protocol.EventMessageReport, m.r.clock.Now().UnixMilli(), "", 0, rep)
		if err != nil {
			m.r.t.Fatal(err)
		}
		events = append(events, ev)
	}
	if _, err := m.client.Upload(m.r.ctx(), protocol.UploadRequest{Epoch: m.epoch, Events: events}); err != nil {
		m.r.t.Fatalf("upload reports: %v", err)
	}
}

// as sends a message the way atcd forwards one for a session of this machine.
func (m *machine) as(lane string, body protocol.SendBody) (protocol.SendReply, error) {
	m.r.t.Helper()
	return m.client.SendMessage(m.r.ctx(), protocol.SendRequest{
		Epoch: m.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: lane, Generation: 1}, SendBody: body,
	})
}

// asOwner sends a message the way atcd forwards one for the owner at a shell of this machine.
func (m *machine) asOwner(body protocol.SendBody) (protocol.SendReply, error) {
	m.r.t.Helper()
	return m.client.SendMessage(m.r.ctx(), protocol.SendRequest{Epoch: m.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner}, SendBody: body})
}

// desired reads the machine's desired state, and returns its messages.
func (m *machine) desired() protocol.DesiredState {
	m.r.t.Helper()
	d, err := m.client.Desired(m.r.ctx(), m.epoch, 0)
	if err != nil {
		m.r.t.Fatalf("desired: %v", err)
	}
	return d
}

func (m *machine) messageIDs() []string {
	var ids []string
	for _, item := range m.desired().Messages {
		ids = append(ids, item.ID)
	}
	return ids
}

// project creates a project.
func (r *rig) project(slug string) store.Project {
	r.t.Helper()
	p, err := r.st.CreateProject(r.ctx(), store.NewProject{
		Slug: slug, Name: slug, Repositories: []store.NewRepository{{Slug: slug, RepoURL: "git@github.com:example/" + slug + ".git"}},
	}, ownerLogin)
	if err != nil {
		r.t.Fatalf("create project %s: %v", slug, err)
	}
	return p
}

// seat describes a session to record.
type seat struct {
	provider string
	name     string
	role     string
	project  string // a project ID
	state    string
	// socket is the Claude messaging socket path, "" for none. tmux says the session is in a pane.
	socket string
	tmux   bool
	// noThread leaves a Codex session without a thread ID.
	noThread bool
	// parent is the lane of the session this one is nested in.
	parent string
	// stream is the ID of the project's stream the session works for.
	stream string
}

var nextPID = 100

// session records an observed session on a machine, as discovery's report would have.
func (r *rig) session(m *machine, s seat) store.Session {
	r.t.Helper()
	nextPID++
	pid, started := nextPID, r.clock.Now().UnixMilli()
	d := store.Discovered{
		MachineID: m.id, ProjectID: s.project, Provider: s.provider, Role: s.role, State: s.state, StateSource: store.StateSourceRegistry,
		PID: &pid, ProcessStartedAt: &started, Title: s.name, CWD: "/home/user/repo", ParentLaneID: s.parent, StreamID: s.stream,
	}
	if d.Provider == "" {
		d.Provider = store.ProviderClaude
	}
	if d.State == "" {
		d.State = store.StateIdle
	}
	if !s.noThread {
		d.ProviderSessionID = "psid-" + r.st.NewID()
	}
	switch {
	case d.Provider == store.ProviderCodex:
		d.Messaging = json.RawMessage(`{"queue_capable":true}`)
	case s.socket != "":
		d.Messaging = json.RawMessage(`{"socket_path":"` + s.socket + `","peer_protocol":1}`)
	}
	if s.tmux {
		d.TmuxSocket, d.TmuxTarget = "/tmp/tmux-1000/default", "work:@1.%1"
	}
	got, created, err := r.st.DiscoverSession(r.ctx(), d)
	if err != nil || !created {
		r.t.Fatalf("discover session: created=%v err=%v", created, err)
	}
	return got
}

// pending accepts a launch whose process does not exist yet, in a project.
func (r *rig) pending(m *machine, project string) store.Session {
	r.t.Helper()
	s, created, err := r.st.CreateLaunch(r.ctx(), store.LaunchRequest{
		LaunchID: r.st.NewID(), MachineID: m.id, ProjectID: project, Provider: store.ProviderClaude, Role: store.RoleWorker,
		Spec: json.RawMessage(`{"prompt":"hi"}`), RequestedBy: store.OwnerActor(ownerLogin),
	})
	if err != nil || !created {
		r.t.Fatalf("create launch: created=%v err=%v", created, err)
	}
	return s
}

// claude and codex record a session that can receive.
func (r *rig) claude(m *machine, name string) store.Session {
	return r.session(m, seat{name: name, socket: "/tmp/cc-socks/" + name + ".sock"})
}

func (r *rig) codex(m *machine, name string) store.Session {
	return r.session(m, seat{provider: store.ProviderCodex, name: name})
}

// to is a send body with a fresh ID.
func to(address, body string) protocol.SendBody {
	return protocol.SendBody{ID: protocol.NewULID(), To: address, Body: body}
}

// refusal is what a console refused a send with.
type refusal struct {
	Status     int
	Message    string
	RetryAfter time.Duration
}

// refusedWith checks that an error is the protocol refusal with the code, and returns what it says.
func refusedWith(t *testing.T, err error, code string) refusal {
	t.Helper()
	var refused *protocol.Error
	if !errors.As(err, &refused) || refused.Detail.Code != code {
		t.Fatalf("error = %v, want a %s refusal", err, code)
	}
	return refusal{Status: refused.Status, Message: refused.Detail.Message, RetryAfter: refused.RetryAfter}
}

// stored reads a message from the store.
func (r *rig) stored(id string) store.Message {
	r.t.Helper()
	m, err := r.st.GetMessage(r.ctx(), id)
	if err != nil {
		r.t.Fatalf("message %s: %v", id, err)
	}
	return m
}
