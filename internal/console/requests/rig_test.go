package requests_test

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
	"github.com/bkuberek/codeatc/internal/console/requests"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

const (
	ownerLogin = "owner@example.com"
	baseURL    = "https://console.example.ts.net"
)

var (
	ownerToken = strings.Repeat("ab", 32)
	t0         = time.Date(2026, time.December, 21, 15, 0, 0, 0, time.UTC)
)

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

// rig is a real console on a real Postgres with the messaging and requests modules, served by httptest. Its
// machines are registered through the console's routes and speak through the protocol's own client, as atcd does.
type rig struct {
	t       *testing.T
	st      *store.Store
	clock   *storetest.Clock
	con     *console.Console
	srv     *httptest.Server
	owner   *browser
	dataDir string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	clock := storetest.NewClock(t0)
	st := storetest.New(t, store.WithClock(clock.Now))
	dataDir := t.TempDir()
	vars := map[string]string{
		console.EnvDatabaseURL: "postgres://atc_tower@localhost/atc_tower", console.EnvOwnerTokenHash: protocol.Digest(ownerToken),
		console.EnvOwnerLogin: ownerLogin, console.EnvBaseURL: baseURL, console.EnvDataDir: dataDir,
	}
	cfg, err := console.LoadConfig(func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the console's log:\n%s", logs.String())
		}
	})
	msgs := messaging.New(messaging.WithAttachmentSweepEvery(0))
	// The expiry loop sleeps on a timer that never fires: these tests expire requests through the store.
	never := make(chan time.Time)
	con, err := console.New(cfg, st, console.WithLogger(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))),
		console.WithModules(msgs, requests.New(msgs, requests.WithTimer(func(time.Duration) <-chan time.Time { return never }))))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(con.Handler())
	t.Cleanup(srv.Close)
	t.Cleanup(con.Close)
	r := &rig{t: t, st: st, clock: clock, con: con, srv: srv, dataDir: dataDir}
	r.owner = r.newBrowser().signIn()
	return r
}

func (r *rig) ctx() context.Context { return r.t.Context() }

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
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			b.r.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(b.r.ctx(), method, b.r.srv.URL+path, reader)
	if err != nil {
		b.r.t.Fatal(err)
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
		b.r.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		b.r.t.Fatal(err)
	}
	return reply{Response: resp, Body: raw}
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

// --- machines and sessions ---

type machine struct {
	r      *rig
	name   string
	id     string
	client *link.Client
	epoch  int64
}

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
	m := &machine{r: r, name: name, id: got.MachineID, client: anonymous.WithIdentity(got.MachineID, got.Credential)}
	opened, err := m.client.OpenSession(r.ctx(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.1.0", Manifest: protocol.Manifest{Hostname: name, OS: "linux", Arch: "amd64"},
	})
	if err != nil {
		r.t.Fatalf("open session: %v", err)
	}
	m.epoch = opened.Epoch
	return m
}

func (m *machine) from(s store.Session) protocol.SendFrom {
	return protocol.SendFrom{Kind: protocol.FromSession, LaneID: s.LaneID, Generation: s.Generation}
}

var owner = protocol.SendFrom{Kind: protocol.FromOwner}

func (m *machine) ask(from protocol.SendFrom, a protocol.RequestAsk) (protocol.AskReply, error) {
	m.r.t.Helper()
	if a.ID == "" {
		a.ID = protocol.NewULID()
	}
	return m.client.AskRequest(m.r.ctx(), protocol.AskRequest{Epoch: m.epoch, From: from, RequestAsk: a})
}

func (m *machine) answer(from protocol.SendFrom, id, option, comment string) (protocol.RequestActionReply, error) {
	m.r.t.Helper()
	return m.client.AnswerRequest(m.r.ctx(), id, protocol.AnswerRequestRequest{Epoch: m.epoch, From: from,
		RequestAnswerBody: protocol.RequestAnswerBody{Option: option, Comment: comment}})
}

func (m *machine) escalate(from protocol.SendFrom, id, note string) (protocol.RequestActionReply, error) {
	m.r.t.Helper()
	return m.client.EscalateRequest(m.r.ctx(), id, protocol.EscalateRequestRequest{Epoch: m.epoch, From: from,
		RequestEscalateBody: protocol.RequestEscalateBody{Note: note}})
}

func (m *machine) cancel(from protocol.SendFrom, id string) (protocol.RequestActionReply, error) {
	m.r.t.Helper()
	return m.client.CancelRequest(m.r.ctx(), id, protocol.CancelRequestRequest{Epoch: m.epoch, From: from})
}

func (m *machine) upload(from protocol.SendFrom, files map[string][]byte) []protocol.Attachment {
	m.r.t.Helper()
	var uploads []link.Upload
	for name, body := range files {
		uploads = append(uploads, link.Upload{Name: name, Body: bytes.NewReader(body)})
	}
	got, err := m.client.UploadAttachments(m.r.ctx(), m.epoch, from, uploads)
	if err != nil {
		m.r.t.Fatalf("upload: %v", err)
	}
	return got.Attachments
}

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

var nextPID = 1000

// launched starts a managed Claude Code session in a tmux pane, which can receive a message.
func (r *rig) launched(m *machine, project, role, coordinator string) store.Session {
	r.t.Helper()
	return r.launchedIn(m, project, role, coordinator, "")
}

// launchedIn is launched into a stream of the project (its ID).
func (r *rig) launchedIn(m *machine, project, role, coordinator, stream string) store.Session {
	r.t.Helper()
	nextPID++
	s, created, err := r.st.CreateLaunch(r.ctx(), store.LaunchRequest{
		LaunchID: r.st.NewID(), MachineID: m.id, ProjectID: project, Provider: store.ProviderClaude, Role: role,
		Spec: json.RawMessage(`{"prompt":"hi"}`), RequestedBy: store.OwnerActor(ownerLogin), CoordinatorLaneID: coordinator, StreamID: stream,
	})
	if err != nil || !created {
		r.t.Fatalf("create launch: created=%v err=%v", created, err)
	}
	out, _, err := r.st.ApplyLaunchStarted(r.ctx(), store.LaunchStarted{
		LaunchID: *s.LaunchID, PID: nextPID, ProcessStartedAt: r.clock.Now().UnixMilli(), TmuxSocket: "/tmp/tmux-1000/codeatc",
		TmuxConsole: true, TmuxTarget: "lab-x:@1.%1",
	})
	if err != nil {
		r.t.Fatalf("launch started: %v", err)
	}
	return out
}

// observed records a discovered session in a pane, with a project or none and a role.
func (r *rig) observed(m *machine, project, role string) store.Session {
	return r.observedIn(m, project, role, true)
}

// observedIn records a discovered session, in a tmux pane or in none.
func (r *rig) observedIn(m *machine, project, role string, pane bool) store.Session {
	r.t.Helper()
	nextPID++
	pid, started := nextPID, r.clock.Now().UnixMilli()
	d := store.Discovered{
		MachineID: m.id, ProjectID: project, Provider: store.ProviderClaude, Role: role, State: store.StateIdle,
		StateSource: store.StateSourceRegistry, PID: &pid, ProcessStartedAt: &started, CWD: "/home/user/repo",
		ProviderSessionID: "psid-" + r.st.NewID(),
	}
	if pane {
		d.TmuxSocket, d.TmuxTarget = "/tmp/tmux-1000/default", "w:@1.%1"
	}
	s, _, err := r.st.DiscoverSession(r.ctx(), d)
	if err != nil {
		r.t.Fatalf("discover: %v", err)
	}
	return s
}

// refusal is what the console refused a call with.
type refusal struct {
	Detail     protocol.ErrorDetail
	RetryAfter time.Duration
}

func refusedWith(t *testing.T, err error, code string) refusal {
	t.Helper()
	var refused *protocol.Error
	if !errors.As(err, &refused) || refused.Detail.Code != code {
		t.Fatalf("error = %v, want a %s refusal", err, code)
	}
	return refusal{Detail: refused.Detail, RetryAfter: refused.RetryAfter}
}

func (r *rig) request(id string) store.Request {
	r.t.Helper()
	got, err := r.st.GetRequest(r.ctx(), id)
	if err != nil {
		r.t.Fatalf("request %s: %v", id, err)
	}
	return got
}

func (r *rig) thread(id string) []store.Message {
	r.t.Helper()
	msgs, err := r.st.ListThread(r.ctx(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return msgs
}

// sent finds the message of a request's thread to a lane whose first line starts with prefix.
func (r *rig) sent(id, lane, prefix string) store.Message {
	r.t.Helper()
	for _, m := range r.thread(id) {
		if m.ToLaneID != nil && *m.ToLaneID == lane && strings.HasPrefix(m.Body, prefix) {
			return m
		}
	}
	r.t.Fatalf("no message to %s starting %q in thread %s", lane, prefix, id)
	return store.Message{}
}

func ask(question string, options ...string) protocol.RequestAsk {
	if len(options) == 0 {
		options = []string{"Postgres", "SQLite"}
	}
	return protocol.RequestAsk{Question: question, Options: options, Kind: protocol.RequestDecision}
}
