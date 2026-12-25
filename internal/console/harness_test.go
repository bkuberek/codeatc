package console_test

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
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

const (
	// ownerLogin is the owner as the console is configured with it. The browser helper sends it in another case
	// and with spaces around it, which the console must accept.
	ownerLogin = "owner@example.com"
	baseURL    = "https://console.example.ts.net"
)

// ownerToken is the token the owner types; the console only holds its hash.
var ownerToken = strings.Repeat("ab", 32)

// t0 is where the clock of a test starts.
var t0 = time.Date(2026, time.December, 13, 15, 0, 0, 0, time.UTC)

// logBuffer collects the console's log, so that a test can check what it never holds.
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

// testLogger writes everything, debug included, to the writer.
func testLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// harness is a console on a real Postgres, served by httptest, with a clock the test moves.
type harness struct {
	t     *testing.T
	st    *store.Store
	clock *storetest.Clock
	con   *console.Console
	srv   *httptest.Server
	log   *logBuffer
}

// env is the environment `atc-tower serve` reads, with the owner configured as the tests expect.
func env(extra map[string]string) func(string) string {
	vars := map[string]string{
		console.EnvDatabaseURL:    "postgres://atc_tower@localhost/atc_tower",
		console.EnvOwnerTokenHash: protocol.Digest(ownerToken),
		console.EnvOwnerLogin:     ownerLogin,
		console.EnvBaseURL:        baseURL,
	}
	for k, v := range extra {
		vars[k] = v
	}
	return func(name string) string { return vars[name] }
}

func newHarness(t *testing.T, opts ...console.Option) *harness {
	t.Helper()
	return newHarnessWith(t, nil, opts...)
}

// newHarnessWith is a harness whose environment has extra variables, such as another access provider's.
func newHarnessWith(t *testing.T, extra map[string]string, opts ...console.Option) *harness {
	t.Helper()
	clock := storetest.NewClock(t0)
	st := storetest.New(t, store.WithClock(clock.Now))
	storetest.SetTimeZone(t, st, storetest.TestTimeZone)
	cfg, err := console.LoadConfig(env(extra))
	if err != nil {
		t.Fatal(err)
	}
	logs := &logBuffer{}
	opts = append([]console.Option{
		console.WithLogger(testLogger(logs)),
		console.WithWatchPoll(20 * time.Millisecond),
		console.WithKeepalive(time.Hour),
		// A wrong owner token waits a few milliseconds here, not seconds; the tests of the delay set their own.
		console.WithSignInDelays(time.Millisecond, 4*time.Millisecond),
	}, opts...)
	con, err := console.New(cfg, st, opts...)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(con.Handler())
	t.Cleanup(srv.Close)
	t.Cleanup(con.Close) // runs before srv.Close, so that open streams end and the server can close
	return &harness{t: t, st: st, clock: clock, con: con, srv: srv, log: logs}
}

func (h *harness) ctx() context.Context { return h.t.Context() }

func (h *harness) nowMs() int64 { return h.clock.Now().UnixMilli() }

// browser is the owner's browser: the headers tailscale serve adds, the origin of a page of the console, and the
// session cookie once it has signed in.
type browser struct {
	h      *harness
	client *http.Client
	cookie *http.Cookie
	// login is what the Tailscale-User-Login header carries.
	login string
}

func (h *harness) browser() *browser {
	return &browser{
		h: h, login: "  Owner@Example.COM ",
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

// reply is one answer of the console, read whole.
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

// code returns the error code of an error answer, or "".
func (r reply) code() string {
	var body protocol.ErrorBody
	if json.Unmarshal(r.Body, &body) != nil {
		return ""
	}
	return body.Error.Code
}

// send makes a request. A mutator may change the headers before it is sent.
func (b *browser) send(method, path string, body any, mutate ...func(*http.Request)) reply {
	b.h.t.Helper()
	var reader io.Reader
	contentType := ""
	switch v := body.(type) {
	case nil:
	case string:
		reader, contentType = strings.NewReader(v), "application/x-www-form-urlencoded"
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			b.h.t.Fatal(err)
		}
		reader, contentType = bytes.NewReader(raw), protocol.MediaJSON
	}
	req, err := http.NewRequestWithContext(b.h.ctx(), method, b.h.srv.URL+path, reader)
	if err != nil {
		b.h.t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set(console.HeaderTailscaleLogin, b.login)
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
		b.h.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		b.h.t.Fatal(err)
	}
	return reply{Response: resp, Body: raw}
}

func (b *browser) get(path string) reply { b.h.t.Helper(); return b.send(http.MethodGet, path, nil) }

func (b *browser) post(path string, body any) reply {
	b.h.t.Helper()
	return b.send(http.MethodPost, path, body)
}

// signIn signs in with the owner token and keeps the cookie.
func (b *browser) signIn() *browser {
	b.h.t.Helper()
	r := b.send(http.MethodPost, "/v1/session", map[string]string{"token": ownerToken})
	if r.StatusCode != http.StatusOK {
		b.h.t.Fatalf("sign-in = %d %s", r.StatusCode, r.Body)
	}
	for _, c := range r.Cookies() {
		if c.Name == console.SessionCookie {
			b.cookie = c
		}
	}
	if b.cookie == nil {
		b.h.t.Fatal("sign-in set no session cookie")
	}
	return b
}

// owner is a signed-in browser.
func (h *harness) owner() *browser { return h.browser().signIn() }

// daemon is atcd's side: the link client against the console, with the identity of one machine.
type daemon struct {
	h          *harness
	name       string
	machineID  string
	credential string
	client     *link.Client
	epoch      int64
	nextSeq    int64
}

// joinMachine creates a join token as the owner and registers a machine with it, through the link client.
func (h *harness) joinMachine(name string) *daemon {
	h.t.Helper()
	token := h.joinToken(h.owner(), name)
	return h.register(name, token)
}

// joinToken makes a join token through the owner API and returns its token, "<grant>.<secret>".
func (h *harness) joinToken(owner *browser, name string) string {
	h.t.Helper()
	r := owner.post(protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: name})
	if r.StatusCode != http.StatusCreated {
		h.t.Fatalf("create join token = %d %s", r.StatusCode, r.Body)
	}
	var created protocol.JoinTokenCreated
	r.json(h.t, &created)
	js, err := protocol.ParseJoinString(created.JoinString)
	if err != nil {
		h.t.Fatal(err)
	}
	return js.Token
}

func (h *harness) register(name, token string) *daemon {
	h.t.Helper()
	anonymous, err := link.New(link.ServerLink{URL: h.srv.URL})
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(anonymous.Close)
	machineID := h.st.NewID()
	got, err := anonymous.Register(h.ctx(), protocol.RegisterRequest{
		JoinToken: token, MachineID: machineID, Name: name, OS: "linux", Arch: "amd64", LabdVersion: "0.1.0",
	})
	if err != nil {
		h.t.Fatalf("register %s: %v", name, err)
	}
	client := anonymous.WithIdentity(got.MachineID, got.Credential)
	return &daemon{h: h, name: name, machineID: got.MachineID, credential: got.Credential, client: client, nextSeq: 1}
}

// open opens a session, like each start of atcd.
func (d *daemon) open(features ...string) protocol.SessionResponse {
	d.h.t.Helper()
	got, err := d.client.OpenSession(d.h.ctx(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.1.0", Features: features,
		Manifest: protocol.Manifest{
			Hostname: d.name, OS: "linux", Arch: "amd64",
			Tmux:      protocol.TmuxInfo{Present: true, Path: "/usr/bin/tmux", Version: "3.4"},
			Providers: []protocol.ProviderInfo{{Provider: "claude", Present: true, Version: "2.1.300", SignIn: protocol.SignedIn}},
		},
	})
	if err != nil {
		d.h.t.Fatalf("open session: %v", err)
	}
	d.epoch = got.Epoch
	return got
}

// joined registers a machine and opens its session.
func (h *harness) joined(name string) *daemon {
	h.t.Helper()
	d := h.joinMachine(name)
	d.open()
	return d
}

// report is a healthy resource report with a home volume.
func report() *protocol.ResourceReport {
	return &protocol.ResourceReport{
		IntervalMs: 10000, AgeMs: 140,
		Machine: protocol.MachineReport{
			Cores: 8,
			MachineLoad: protocol.MachineLoad{
				Load1: 1, MemoryTotalBytes: 64 << 30, MemoryAvailableBytes: 40 << 30, MemoryPressure: protocol.PressureNormal,
			},
			Volumes: []protocol.Volume{{Path: "/home/user", Roles: []string{"home", "worktrees"}, FreeBytes: 1 << 40, TotalBytes: 2 << 40}},
		},
		Providers:       []protocol.ProviderInfo{{Provider: "claude", Present: true, Version: "2.1.300", SignIn: protocol.SignedIn}},
		SessionsRunning: 0, Capacity: protocol.Capacity{Available: true, Reasons: []string{}},
	}
}

// beat sends a heartbeat. rep and snapshot may be nil.
func (d *daemon) beat(rev int64, rep *protocol.ResourceReport, snapshot []protocol.SessionRow) (protocol.HeartbeatResponse, error) {
	d.h.t.Helper()
	req := protocol.HeartbeatRequest{
		Epoch: d.epoch, Protocol: protocol.Version, Nonce: protocol.NewULID(), DesiredRev: rev,
		EventsThrough: d.nextSeq - 1, Report: rep,
	}
	if snapshot != nil {
		req.Snapshot = &protocol.SessionSnapshot{Sessions: snapshot}
	}
	return d.client.Heartbeat(d.h.ctx(), req)
}

func (d *daemon) mustBeat(rep *protocol.ResourceReport, snapshot []protocol.SessionRow) protocol.HeartbeatResponse {
	d.h.t.Helper()
	got, err := d.beat(0, rep, snapshot)
	if err != nil {
		d.h.t.Fatalf("heartbeat: %v", err)
	}
	return got
}

// event builds the next event of the machine's journal.
func (d *daemon) event(typ, laneID string, generation int, payload any) protocol.Event {
	d.h.t.Helper()
	ev, err := protocol.NewEvent(d.nextSeq, protocol.NewULID(), typ, d.h.nowMs(), laneID, generation, payload)
	if err != nil {
		d.h.t.Fatal(err)
	}
	d.nextSeq++
	return ev
}

// upload sends events and fails the test unless the console takes the batch.
func (d *daemon) upload(events ...protocol.Event) protocol.UploadReply {
	d.h.t.Helper()
	got, err := d.client.Upload(d.h.ctx(), protocol.UploadRequest{Epoch: d.epoch, Events: events})
	if err != nil {
		d.h.t.Fatalf("upload: %v", err)
	}
	return got
}

// desired reads desired state in full.
func (d *daemon) desired() protocol.DesiredState {
	d.h.t.Helper()
	got, err := d.client.Desired(d.h.ctx(), d.epoch, 0)
	if err != nil {
		d.h.t.Fatalf("desired: %v", err)
	}
	return got
}

// row is an observed Claude session of a machine's process, idle.
func (h *harness) row(pid int) protocol.SessionRow {
	started := t0.UnixMilli() - 3600_000 + int64(pid)
	return protocol.SessionRow{
		Generation: 1, Provider: protocol.ProviderClaude, Kind: protocol.KindObserved, PID: pid, ProcessStartedAt: started,
		ProviderSessionID: "provider-" + string(rune('a'+pid%26)), CWD: "/home/user/repo", TerminalKind: protocol.TerminalTmux,
		TmuxSocket: "/tmp/tmux-1000/default", TmuxTarget: "main:@1.%1", Title: "a session", Model: "claude-opus", CLIVersion: "2.1.300",
		State: protocol.StateIdle, StateSource: protocol.SourceRegistry, StateAt: t0.UnixMilli() - 60_000, StartedAt: started,
		LastActivityAt: t0.UnixMilli() - 60_000,
	}
}

// sessions lists the stored sessions of a machine.
func (h *harness) sessions(machineID string) []store.Session {
	h.t.Helper()
	got, err := h.st.ListSessions(h.ctx(), store.SessionFilter{MachineID: machineID, Limit: 1000})
	if err != nil {
		h.t.Fatal(err)
	}
	return got
}

// eventTypes lists the types of every stored event, oldest first.
func (h *harness) eventTypes() []string {
	h.t.Helper()
	evs, err := h.st.EventsAfter(h.ctx(), 0, 1000)
	if err != nil {
		h.t.Fatal(err)
	}
	types := make([]string, len(evs))
	for i, e := range evs {
		types[i] = e.Type
	}
	return types
}

func (h *harness) countEvents(typ string) int {
	h.t.Helper()
	evs, err := h.st.EventsOfType(h.ctx(), typ, 0, 1000)
	if err != nil {
		h.t.Fatal(err)
	}
	return len(evs)
}

// refusal is what a test reads of the console's refusal. It is not an error itself, so a test may ignore it.
type refusal struct {
	Status     int
	Detail     protocol.ErrorDetail
	RetryAfter time.Duration
}

// refusedWith fails the test unless err is the console's refusal with this code.
func refusedWith(t testing.TB, err error, code string) refusal {
	t.Helper()
	var refused *protocol.Error
	if err == nil {
		t.Fatalf("no error, want %s", code)
	}
	if !errors.As(err, &refused) || refused.Detail.Code != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
	return refusal{Status: refused.Status, Detail: refused.Detail, RetryAfter: refused.RetryAfter}
}
