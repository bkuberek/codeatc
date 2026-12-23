package metrics_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/metrics"
	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/journal"
	"github.com/bkuberek/codeatc/internal/daemon/usage"
	"github.com/bkuberek/codeatc/internal/otel"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

const (
	ownerLogin = "owner@example.com"
	baseURL    = "https://console.example.ts.net"
	checkout   = "/home/user/development/owner/lab-console"
	claudeSID  = "6f0c2c1e-0000-4000-8000-000000000001"
	codexSID   = "019d0000-0000-7000-8000-000000000002"
)

var (
	ownerToken = strings.Repeat("ab", 32)
	// t0 is 15:00 on 13 December 2026 UTC, which is 16:00 in Paris: the Paris day began at 23:00 UTC on the 12th.
	t0 = time.Date(2026, time.December, 13, 15, 0, 0, 0, time.UTC)
)

// rig is a real console on a real Postgres, served by httptest, with a clock the test moves, and a daemon's side
// that journals into a real journal and uploads through the protocol's own client.
type rig struct {
	t     *testing.T
	st    *store.Store
	clock *storetest.Clock
	con   *console.Console
	srv   *httptest.Server
	owner *browser

	machine store.Machine
	client  *link.Client
	epoch   int64
	journal *journal.Journal
	queue   *daemon.Queue
	sent    int64
}

func newRig(t *testing.T, opts ...store.Option) *rig {
	t.Helper()
	clock := storetest.NewClock(t0)
	st := storetest.New(t, append([]store.Option{store.WithClock(clock.Now)}, opts...)...)
	storetest.SetTimeZone(t, st, storetest.TestTimeZone)
	vars := map[string]string{
		console.EnvDatabaseURL: "postgres://atc_tower@localhost/atc_tower", console.EnvOwnerTokenHash: protocol.Digest(ownerToken),
		console.EnvOwnerLogin: ownerLogin, console.EnvBaseURL: baseURL,
	}
	cfg, err := console.LoadConfig(func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	con, err := console.New(cfg, st, console.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		console.WithModules(metrics.New(metrics.WithClock(clock.Now))))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(con.Handler())
	t.Cleanup(srv.Close)
	t.Cleanup(con.Close)
	r := &rig{t: t, st: st, clock: clock, con: con, srv: srv}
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
	got := b.send(http.MethodPost, "/v1/session", map[string]string{"token": ownerToken})
	if got.StatusCode != http.StatusOK {
		b.r.t.Fatalf("sign-in = %d %s", got.StatusCode, got.Body)
	}
	for _, c := range got.Cookies() {
		if c.Name == console.SessionCookie {
			b.cookie = c
		}
	}
	return b
}

// getJSON reads a JSON answer, and fails the test unless it is a 200.
func (b *browser) getJSON(path string, v any) {
	b.r.t.Helper()
	got := b.get(path)
	if got.StatusCode != http.StatusOK {
		b.r.t.Fatalf("GET %s = %d %s", path, got.StatusCode, got.Body)
	}
	got.json(b.r.t, v)
}

// --- the daemon's side ---

// join registers a machine and opens its session, as atcd does, and gives the rig a journal and a queue.
func (r *rig) join(name string) {
	r.t.Helper()
	created := r.owner.send(http.MethodPost, protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: name})
	if created.StatusCode != http.StatusCreated {
		r.t.Fatalf("join token = %d %s", created.StatusCode, created.Body)
	}
	var token protocol.JoinTokenCreated
	created.json(r.t, &token)
	js, err := protocol.ParseJoinString(token.JoinString)
	if err != nil {
		r.t.Fatal(err)
	}
	anonymous, err := link.New(link.ServerLink{URL: r.srv.URL})
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(anonymous.Close)
	id := r.st.NewID()
	got, err := anonymous.Register(r.ctx(), protocol.RegisterRequest{JoinToken: js.Token, MachineID: id, Name: name, OS: "linux", Arch: "amd64", LabdVersion: "0.1.0"})
	if err != nil {
		r.t.Fatal(err)
	}
	r.client = anonymous.WithIdentity(got.MachineID, got.Credential)
	opened, err := r.client.OpenSession(r.ctx(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.1.0",
		Manifest: protocol.Manifest{
			Hostname: name, OS: "linux", Arch: "amd64", Tmux: protocol.TmuxInfo{Present: true, Path: "/usr/bin/tmux", Version: "3.4"},
			Providers: []protocol.ProviderInfo{{Provider: "claude", Present: true, Version: "2.1.332", SignIn: protocol.SignedIn}},
		},
	})
	if err != nil {
		r.t.Fatal(err)
	}
	r.epoch = opened.Epoch
	if r.machine, err = r.st.GetMachine(r.ctx(), got.MachineID); err != nil {
		r.t.Fatal(err)
	}
	r.openJournal()
}

func (r *rig) openJournal(options ...journal.Option) {
	r.t.Helper()
	options = append([]journal.Option{journal.WithClock(r.clock.Now)}, options...)
	j, err := journal.Open(filepath.Join(r.t.TempDir(), "journal.db"), options...)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = j.Close() })
	r.journal, r.queue, r.sent = j, daemon.NewQueue(j, r.clock.Now), 0
}

// session records an observed session of the machine in the console, as the upload of a row would.
func (r *rig) session(provider, psid string, pid int) store.Session {
	r.t.Helper()
	started := t0.UnixMilli() - 3_600_000 + int64(pid)
	s, _, err := r.st.DiscoverSession(r.ctx(), store.Discovered{
		MachineID: r.machine.ID, Provider: provider, State: store.StateWorking, StateSource: store.StateSourceRegistry,
		ProviderSessionID: psid, PID: &pid, ProcessStartedAt: &started, CWD: checkout + "/internal", Title: "wire up the usage views",
		Model: "claude-opus-5-5",
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

// upload sends what the journal holds beyond what was sent, in batches, as atcd does.
func (r *rig) upload() protocol.UploadReply {
	r.t.Helper()
	var last protocol.UploadReply
	for {
		events, err := r.journal.Pending(r.ctx(), r.sent, 500, protocol.MaxBodyBytes/2)
		if err != nil {
			r.t.Fatal(err)
		}
		if len(events) == 0 {
			return last
		}
		if last, err = r.client.Upload(r.ctx(), protocol.UploadRequest{Epoch: r.epoch, Events: events}); err != nil {
			r.t.Fatal(err)
		}
		if len(last.Rejected) > 0 {
			r.t.Fatalf("the console refused events: %+v", last.Rejected)
		}
		r.sent = events[len(events)-1].Seq
		if err := r.journal.Confirm(r.ctx(), last.HighWater); err != nil {
			r.t.Fatal(err)
		}
	}
}

// host is the daemon's host for the collector: it journals through the real queue.
type host struct {
	queue    *daemon.Queue
	projects []protocol.ProjectRef
}

func (h *host) Emit(ctx context.Context, e daemon.EventSpec) (protocol.Event, error) {
	return h.queue.Emit(ctx, e)
}
func (h *host) Projects() []protocol.ProjectRef { return h.projects }
func (h *host) SetWarning(string, bool)         {}
func (h *host) Logger() *slog.Logger            { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// sessions is discovery as the collector sees it.
type sessions struct{ rows []protocol.SessionRow }

func (s *sessions) Snapshot() ([]protocol.SessionRow, bool) { return s.rows, true }

// telemetry is the collector of a daemon behind a real OTLP receiver.
type telemetry struct {
	r         *rig
	collector *usage.Collector
	receiver  http.Handler
	sessions  *sessions
}

func (r *rig) newTelemetry(registry ...protocol.ProjectRef) *telemetry {
	r.t.Helper()
	c := usage.New(usage.Options{Machine: r.machine.Name, Home: r.t.TempDir(), StateDir: r.t.TempDir(), Now: r.clock.Now})
	s := &sessions{}
	c.Attach(&host{queue: r.queue, projects: registry}, s)
	return &telemetry{r: r, collector: c, sessions: s, receiver: otel.NewReceiver(c.Sink(), otel.WithClock(r.clock.Now))}
}

func (tm *telemetry) post(signal otel.Signal, body []byte) {
	tm.r.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7319"+signal.Path(), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	tm.receiver.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		tm.r.t.Fatalf("POST %s = %d", signal.Path(), rec.Code)
	}
}

// step moves the clock past the minute's grace and closes it.
func (tm *telemetry) step(d time.Duration) int {
	tm.r.clock.Advance(d)
	return tm.collector.Step(tm.r.ctx())
}

// row is a live session row of discovery.
func row(provider, psid, lane string, generation int, state string) protocol.SessionRow {
	return protocol.SessionRow{
		LaneID: protocol.NullString(lane), Generation: generation, Provider: provider, Kind: protocol.KindObserved, PID: 4100,
		ProcessStartedAt: 1, ProviderSessionID: psid, CWD: checkout + "/internal", State: state,
	}
}

// --- OTLP JSON in the shape the CLIs send ---

func attrs(m map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(m))
	for key, value := range m {
		var v map[string]any
		switch x := value.(type) {
		case string:
			v = map[string]any{"stringValue": x}
		case int:
			v = map[string]any{"intValue": strconv.Itoa(x)}
		case bool:
			v = map[string]any{"boolValue": x}
		}
		out = append(out, map[string]any{"key": key, "value": v})
	}
	return out
}

type point struct {
	name  string
	value float64
	attrs map[string]any
}

func marshal(v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return raw
}

func (r *rig) metrics(resource map[string]any, points ...point) []byte {
	var metrics []map[string]any
	for _, p := range points {
		dp := map[string]any{"attributes": attrs(p.attrs), "timeUnixNano": strconv.FormatInt(r.clock.Now().UnixNano(), 10), "asDouble": p.value}
		metrics = append(metrics, map[string]any{"name": p.name, "unit": "1", "sum": map[string]any{"aggregationTemporality": 1, "isMonotonic": true, "dataPoints": []any{dp}}})
	}
	return marshal(map[string]any{"resourceMetrics": []any{map[string]any{
		"resource": map[string]any{"attributes": attrs(resource)}, "scopeMetrics": []any{map[string]any{"scope": map[string]any{"name": "test"}, "metrics": metrics}},
	}}})
}

func (r *rig) logs(resource map[string]any, event string, extra map[string]any) []byte {
	a := map[string]any{"event.name": event}
	for k, v := range extra {
		a[k] = v
	}
	return marshal(map[string]any{"resourceLogs": []any{map[string]any{
		"resource": map[string]any{"attributes": attrs(resource)},
		"scopeLogs": []any{map[string]any{"scope": map[string]any{"name": "test"}, "logRecords": []any{map[string]any{
			"timeUnixNano": strconv.FormatInt(r.clock.Now().UnixNano(), 10), "body": map[string]any{"stringValue": event}, "attributes": attrs(a),
		}}}},
	}}})
}

func claudeAttrs(extra map[string]any) map[string]any {
	a := map[string]any{"session.id": claudeSID, "model": "claude-opus-5-5", "user.email": "owner@example.com", "organization.id": "org-1"}
	for k, v := range extra {
		a[k] = v
	}
	return a
}

var claudeResource = map[string]any{"service.name": "claude-code", "host.name": "not-this"}
var codexResource = map[string]any{"service.name": "codex_cli_rs"}

func sessionRowsOf(s ...store.Session) []protocol.SessionRow {
	var rows []protocol.SessionRow
	for _, x := range s {
		rows = append(rows, row(x.Provider, *x.ProviderSessionID, x.LaneID, x.Generation, x.State))
	}
	return rows
}
