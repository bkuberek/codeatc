package logins_test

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
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/logins"
	"github.com/bkuberek/codeatc/internal/daemon/login"
	"github.com/bkuberek/codeatc/internal/daemon/login/loginhost"
	"github.com/bkuberek/codeatc/internal/daemon/login/logintest"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
	"github.com/bkuberek/codeatc/internal/testwait"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

const (
	ownerToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	ownerLogin = "owner@example.com"
	baseURL    = "https://console.example.ts.net"
)

// buffer is a log that tests read while handlers write it.
type buffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type rig struct {
	t    *testing.T
	st   *store.Store
	srv  *httptest.Server
	ckie *http.Cookie
	log  *buffer
}

func newRig(t *testing.T, opts ...logins.Option) *rig {
	t.Helper()
	return newRigWithStore(t, storetest.New(t), opts...)
}

func newRigWithStore(t *testing.T, st *store.Store, opts ...logins.Option) *rig {
	t.Helper()
	vars := map[string]string{
		console.EnvDatabaseURL: "postgres://atc_tower@localhost/atc_tower", console.EnvOwnerTokenHash: protocol.Digest(ownerToken),
		console.EnvOwnerLogin: ownerLogin, console.EnvBaseURL: baseURL,
	}
	cfg, err := console.LoadConfig(func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	logs := &buffer{}
	if len(opts) == 0 {
		opts = []logins.Option{logins.WithTiming(5*time.Second, 20*time.Second, time.Minute, 5*time.Second)}
	}
	con, err := console.New(cfg, st, console.WithLogger(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))),
		console.WithWatchPoll(time.Hour),
		console.WithModules(logins.New(opts...)))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(con.Handler())
	t.Cleanup(srv.Close)
	t.Cleanup(con.Close)
	r := &rig{t: t, st: st, srv: srv, log: logs}
	if status, body := r.send(http.MethodPost, "/v1/session", map[string]string{"token": ownerToken}, true, true); status != http.StatusOK {
		t.Fatalf("sign-in = %d %s", status, body)
	}
	return r
}

// send makes one request as the owner's browser: with its cookie when signedIn and its Origin when origin.
func (r *rig) send(method, p string, body any, signedIn, origin bool) (int, string) {
	r.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(r.t.Context(), method, r.srv.URL+p, reader)
	if err != nil {
		r.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", protocol.MediaJSON)
	}
	req.Header.Set(console.HeaderTailscaleLogin, ownerLogin)
	if origin {
		req.Header.Set("Origin", baseURL)
	}
	if r.ckie != nil && signedIn {
		req.AddCookie(r.ckie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, c := range resp.Cookies() {
		if c.Name == console.SessionCookie {
			r.ckie = c
		}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func (r *rig) do(method, p string, body any) (int, string) {
	r.t.Helper()
	return r.send(method, p, body, true, true)
}

// machine is an enrolled machine whose relays a real login handler serves, over fake provider CLIs.
type machine struct {
	r      *rig
	id     string
	name   string
	client *link.Client
	epoch  int64
	dir    string
	log    *buffer
	host   *loginhost.Host
	// credential is the machine's own, for the tests that prove it opens no owner route.
	credential string
	// warnings go in the next heartbeat's report.
	warnings []string
}

func (r *rig) machine(name string, features ...string) *machine {
	r.t.Helper()
	status, body := r.do(http.MethodPost, protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: name})
	var created protocol.JoinTokenCreated
	if status != http.StatusCreated && status != http.StatusOK || json.Unmarshal([]byte(body), &created) != nil {
		r.t.Fatalf("join token = %d %s", status, body)
	}
	js, err := protocol.ParseJoinString(created.JoinString)
	if err != nil {
		r.t.Fatal(err)
	}
	anonymous, err := link.New(link.ServerLink{URL: r.srv.URL})
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(anonymous.Close)
	got, err := anonymous.Register(r.t.Context(), protocol.RegisterRequest{
		JoinToken: js.Token, MachineID: r.st.NewID(), Name: name, OS: "linux", Arch: "amd64", LabdVersion: "0.16.0",
	})
	if err != nil {
		r.t.Fatal(err)
	}
	m := &machine{r: r, id: got.MachineID, name: name, client: anonymous.WithIdentity(got.MachineID, got.Credential), dir: r.t.TempDir(), log: &buffer{},
		credential: got.Credential}
	opened, err := m.client.OpenSession(r.t.Context(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.16.0", Features: features, Manifest: protocol.Manifest{Hostname: name, OS: "linux", Arch: "amd64"},
	})
	if err != nil {
		r.t.Fatal(err)
	}
	m.epoch = opened.Epoch
	return m
}

// beat sends a heartbeat whose report names the providers.
func (m *machine) beat(providers ...protocol.ProviderInfo) {
	m.r.t.Helper()
	age := int64(1000)
	for i := range providers {
		providers[i].CheckedAgeMs = &age
	}
	report := protocol.ResourceReport{
		IntervalMs: 10000,
		Machine: protocol.MachineReport{Cores: 4, MachineLoad: protocol.MachineLoad{
			MemoryTotalBytes: 8 << 30, MemoryAvailableBytes: 6 << 30, MemoryPressure: "normal"}, Volumes: []protocol.Volume{}},
		Providers: providers,
		Capacity:  protocol.Capacity{Available: true, Reasons: []string{}},
		Warnings:  m.warnings,
	}
	if _, err := m.client.Heartbeat(m.r.t.Context(), protocol.HeartbeatRequest{Epoch: m.epoch, Protocol: protocol.Version, Nonce: protocol.NewULID(), Report: &report}); err != nil {
		m.r.t.Fatal(err)
	}
}

// serve runs the real login handler over the fake CLIs, applying desired state as atcd does, until the test ends.
func (m *machine) serve(timing login.Timing) {
	m.host = loginhost.Serve(m.r.t, m.client, m.epoch, m.name, m.dir, timing, m.log)
}

func decodeLogin(t *testing.T, body string) logins.View {
	t.Helper()
	var got struct {
		Login logins.View `json:"login"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return got.Login
}

// waitState reads the login until its state is one of want.
func (m *machine) waitState(id string, want ...string) logins.View {
	m.r.t.Helper()
	var last logins.View
	if !testwait.Until(30*time.Second, 5*time.Millisecond, func() bool {
		status, body := m.r.do(http.MethodGet, "/v1/machines/"+m.name+"/logins/"+id, nil)
		if status != http.StatusOK {
			m.r.t.Fatalf("login = %d %s", status, body)
		}
		last = decodeLogin(m.r.t, body)
		return slices.Contains(want, last.State)
	}) {
		m.r.t.Fatalf("the login stayed %+v, not %v", last, want)
	}
	return last
}

func signedOut(provider string) protocol.ProviderInfo {
	return protocol.ProviderInfo{Provider: provider, Present: true, Version: "9.9.9", SignIn: protocol.SignedOut}
}

// requireNoCode fails when a code reached the console's or atcd's log, atcd's journal, or the events.
func (r *rig) requireNoCode(m *machine, codes ...string) {
	r.t.Helper()
	events, err := r.st.EventsAfter(r.t.Context(), 0, 1000)
	if err != nil {
		r.t.Fatal(err)
	}
	raw, _ := json.Marshal(events)
	places := map[string]string{"the console's log": r.log.String(), "atcd's log": m.log.String(), "the events": string(raw)}
	if m.host != nil {
		places["atcd's journal"] = m.host.Journal()
	}
	for _, code := range codes {
		for place, text := range places {
			if strings.Contains(text, code) {
				r.t.Errorf("the code reached %s", place)
			}
		}
	}
}

// A sign-in through the console: the link comes from atcd, the code goes through once, the provider signs in,
// and nothing records the code.
func TestASignInThroughTheConsoleSignsTheProviderIn(t *testing.T) {
	// Postgres permits the next login's start transaction to overtake a finish
	// that has published its terminal state but has not begun its event write.
	var delayFinish atomic.Bool
	finishing, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	st := storetest.New(t, store.WithQueryHook(func(_ context.Context, query string, _ []any) {
		if query == "begin" && delayFinish.CompareAndSwap(true, false) {
			close(finishing)
			<-release
		}
	}))
	r := newRigWithStore(t, st)
	t.Cleanup(unblock)
	m := r.machine("alpha", protocol.FeatureProviderLogin)
	m.beat(signedOut(protocol.ProviderClaude), signedOut(protocol.ProviderCodex))
	m.serve(login.Timing{TypePause: 20 * time.Millisecond})

	status, body := r.do(http.MethodPost, "/v1/machines/alpha/logins", map[string]any{"provider": "claude", "confirm": true})
	if status != http.StatusCreated {
		t.Fatalf("start = %d %s", status, body)
	}
	started := decodeLogin(t, body)
	if (started.State != logins.StateStarting && started.State != logins.StateWaitingForCode &&
		started.State != logins.StateWaitingForBrowser && started.State != logins.StateSubmitting) ||
		started.Method != protocol.LoginMethodClaudeAI {
		t.Fatalf("started = %+v", started)
	}
	waiting := m.waitState(started.ID, logins.StateWaitingForCode)
	if waiting.URL != "https://claude.ai/oauth/authorize?code=true&state=example" || waiting.URLHost != "claude.ai" || !waiting.NeedsCode {
		t.Fatalf("waiting = %+v", waiting)
	}

	// A second sign-in of the provider waits for the first.
	if status, body := r.do(http.MethodPost, "/v1/machines/alpha/logins", map[string]any{"provider": "claude", "confirm": true}); status != http.StatusConflict || !strings.Contains(body, protocol.CodeLoginInProgress) {
		t.Errorf("second start = %d %s", status, body)
	}

	// SQLite serializes writers before the query hook, so this barrier is
	// Postgres-only; both backends use the same per-login event assertions.
	delayFinish.Store(storetest.Backend() == "postgres")
	status, body = r.do(http.MethodPost, "/v1/machines/alpha/logins/"+started.ID+"/code", map[string]string{"code": "  " + logintest.GoodCode + "\n"})
	if status != http.StatusAccepted || strings.Contains(body, logintest.GoodCode) {
		t.Fatalf("code = %d %s", status, body)
	}
	if got := decodeLogin(t, body); (got.State != logins.StateSubmitting && got.State != protocol.LoginSignedIn &&
		got.State != protocol.LoginFailed && got.State != protocol.LoginTimedOut && got.State != protocol.LoginCanceled) || got.NeedsCode {
		t.Errorf("after the code = %+v", got)
	}
	// The code goes once.
	if status, body := r.do(http.MethodPost, "/v1/machines/alpha/logins/"+started.ID+"/code", map[string]string{"code": logintest.BadCode}); status != http.StatusConflict || !strings.Contains(body, protocol.CodeLoginNotWaiting) || strings.Contains(body, logintest.BadCode) {
		t.Errorf("second code = %d %s", status, body)
	}
	if storetest.Backend() == "postgres" {
		select {
		case <-finishing:
		case <-time.After(30 * time.Second):
			t.Fatal("the first login did not begin writing its finished event")
		}
	}
	done := m.waitState(started.ID, protocol.LoginSignedIn, protocol.LoginFailed)
	if done.State != protocol.LoginSignedIn || done.SignIn != protocol.SignedIn || done.URL != "" || done.FinishedAt == nil {
		t.Fatalf("done = %+v", done)
	}

	// The view shows the finished login on the provider's account.
	status, body = r.do(http.MethodGet, "/v1/machines/alpha/subscriptions", nil)
	if status != http.StatusOK {
		t.Fatalf("subscriptions = %d %s", status, body)
	}
	var view struct {
		Machine   logins.MachineRef `json:"machine"`
		Providers []logins.Account  `json:"providers"`
	}
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatal(err)
	}
	if !view.Machine.LoginSupported || len(view.Providers) != 2 || view.Providers[0].Login == nil || view.Providers[0].Login.State != protocol.LoginSignedIn || view.Providers[1].Login != nil {
		t.Errorf("view = %s", body)
	}

	// A new sign-in may start once the last one finished.
	var again logins.View
	if status, body := r.do(http.MethodPost, "/v1/machines/alpha/logins", map[string]any{"provider": "claude", "method": "console", "confirm": true}); status != http.StatusCreated {
		t.Errorf("restart = %d %s", status, body)
	} else {
		again = decodeLogin(t, body)
		unblock()
		m.waitState(again.ID, logins.StateWaitingForCode)
		r.do(http.MethodPost, "/v1/machines/alpha/logins/"+again.ID+"/cancel", nil)
	}

	unblock()
	// A terminal view is not a journal barrier. Wait for both finishes, then
	// require exactly one start and finish for each ID, including their data.
	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for {
		events, err := r.st.EventsAfter(t.Context(), 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		byLogin := map[string][]string{}
		finished := 0
		var types []string
		for _, e := range events {
			if !strings.HasPrefix(e.Type, "provider.") {
				continue
			}
			var data protocol.ProviderLoginFinished
			if err := json.Unmarshal(e.Data, &data); err != nil {
				t.Fatal(err)
			}
			byLogin[data.LoginID] = append(byLogin[data.LoginID], e.Type)
			types = append(types, e.Type)
			if e.Type == protocol.EventProviderLoginFinished {
				finished++
			}
			wantMethod, wantOutcome := protocol.LoginMethodClaudeAI, protocol.LoginSignedIn
			if data.LoginID == again.ID {
				wantMethod, wantOutcome = protocol.LoginMethodConsole, protocol.LoginCanceled
			}
			if data.Provider != protocol.ProviderClaude || data.Method != wantMethod ||
				(e.Type == protocol.EventProviderLoginFinished && data.Outcome != wantOutcome) {
				t.Errorf("event data = %+v", data)
			}
		}
		if finished >= 2 {
			if len(byLogin) != 2 {
				t.Errorf("events by login = %v", byLogin)
			}
			for _, id := range []string{started.ID, again.ID} {
				if strings.Join(byLogin[id], " ") != "provider.login_started provider.login_finished" {
					t.Errorf("login %s events = %v", id, byLogin[id])
				}
			}
			if storetest.Backend() == "postgres" && strings.Join(types[:2], " ") != "provider.login_started provider.login_started" {
				t.Errorf("the barrier did not force interleaving: %v", types)
			}
			break
		}
		select {
		case <-poll.C:
		case <-deadline.C:
			t.Fatalf("login events did not finish: %v", byLogin)
		}
	}

	r.requireNoCode(m, logintest.GoodCode, logintest.BadCode, "GOODCODE", "BADCODE")
}

func TestAWrongCodeFailsWithTheCLIsMessage(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha", protocol.FeatureProviderLogin)
	m.beat(signedOut(protocol.ProviderClaude))
	m.serve(login.Timing{TypePause: 20 * time.Millisecond})
	_, body := r.do(http.MethodPost, "/v1/machines/alpha/logins", map[string]any{"provider": "claude", "confirm": true})
	l := decodeLogin(t, body)
	m.waitState(l.ID, logins.StateWaitingForCode)
	r.do(http.MethodPost, "/v1/machines/alpha/logins/"+l.ID+"/code", map[string]string{"code": logintest.BadCode})
	done := m.waitState(l.ID, protocol.LoginFailed, protocol.LoginSignedIn)
	if done.State != protocol.LoginFailed || done.Reason != protocol.LoginReasonRejected || !strings.HasPrefix(done.Message, "Couldn't log in: That code wasn't accepted.") {
		t.Fatalf("done = %+v", done)
	}
	r.requireNoCode(m, logintest.BadCode, "BADCODE")
}

func TestCodexShowsItsDeviceCodeAndTakesNoCode(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha", protocol.FeatureProviderLogin)
	m.beat(signedOut(protocol.ProviderCodex))
	m.serve(login.Timing{})
	status, body := r.do(http.MethodPost, "/v1/machines/alpha/logins", map[string]any{"provider": "codex", "confirm": true})
	if status != http.StatusCreated {
		t.Fatalf("start = %d %s", status, body)
	}
	l := decodeLogin(t, body)
	if l.Method != protocol.LoginMethodDevice {
		t.Errorf("method = %q", l.Method)
	}
	waiting := m.waitState(l.ID, logins.StateWaitingForBrowser)
	if waiting.DeviceCode != "WXYZ-98765" || waiting.URL != "https://auth.openai.com/codex/device" || waiting.NeedsCode {
		t.Fatalf("waiting = %+v", waiting)
	}
	if status, body := r.do(http.MethodPost, "/v1/machines/alpha/logins/"+l.ID+"/code", map[string]string{"code": "anything"}); status != http.StatusConflict {
		t.Errorf("code to codex = %d %s", status, body)
	}
	if err := os.WriteFile(filepath.Join(m.dir, "approved"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if done := m.waitState(l.ID, protocol.LoginSignedIn, protocol.LoginFailed); done.State != protocol.LoginSignedIn || done.DeviceCode != "" {
		t.Fatalf("done = %+v", done)
	}
}

func TestCancelStopsTheSignIn(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha", protocol.FeatureProviderLogin)
	m.beat(signedOut(protocol.ProviderClaude))
	m.serve(login.Timing{})
	_, body := r.do(http.MethodPost, "/v1/machines/alpha/logins", map[string]any{"provider": "claude", "confirm": true})
	l := decodeLogin(t, body)
	m.waitState(l.ID, logins.StateWaitingForCode)
	status, body := r.do(http.MethodPost, "/v1/machines/alpha/logins/"+l.ID+"/cancel", nil)
	if got := decodeLogin(t, body); status != http.StatusOK || got.State != protocol.LoginCanceled {
		t.Fatalf("cancel = %d %s", status, body)
	}
	// atcd kills the CLI: its sign-in ends in its own log.
	if !testwait.Until(10*time.Second, 5*time.Millisecond, func() bool { return strings.Contains(m.log.String(), "a provider sign-in ended") }) {
		t.Fatalf("atcd did not end the sign-in: %s", m.log.String())
	}
	events, _ := r.st.EventsAfter(t.Context(), 0, 1000)
	found := false
	for _, e := range events {
		if e.Type == protocol.EventProviderLoginFinished && e.ActorKind == store.ActorOwner {
			found = true
		}
	}
	if !found {
		t.Error("the owner's cancel is not the finished event's actor")
	}
}

func TestASignInPastItsLimitTimesOut(t *testing.T) {
	r := newRig(t, logins.WithTiming(5*time.Second, 20*time.Second, 2*time.Second, 500*time.Millisecond))
	m := r.machine("alpha", protocol.FeatureProviderLogin)
	m.beat(signedOut(protocol.ProviderClaude))
	m.serve(login.Timing{Limit: 2 * time.Second})
	_, body := r.do(http.MethodPost, "/v1/machines/alpha/logins", map[string]any{"provider": "claude", "confirm": true})
	l := decodeLogin(t, body)
	if done := m.waitState(l.ID, protocol.LoginTimedOut, protocol.LoginFailed); done.State != protocol.LoginTimedOut {
		t.Fatalf("done = %+v", done)
	}
}

func TestAMachineThatNeverOpensTheRelayFailsTheSignIn(t *testing.T) {
	r := newRig(t, logins.WithTiming(300*time.Millisecond, time.Second, time.Minute, time.Second))
	m := r.machine("alpha", protocol.FeatureProviderLogin)
	m.beat(signedOut(protocol.ProviderClaude))
	_, body := r.do(http.MethodPost, "/v1/machines/alpha/logins", map[string]any{"provider": "claude", "confirm": true})
	l := decodeLogin(t, body)
	if done := m.waitState(l.ID, protocol.LoginFailed); done.Reason != protocol.LoginReasonUnreachable {
		t.Fatalf("done = %+v", done)
	}
}

func TestTheRoutesRefuseWhatTheyCannotDo(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha", protocol.FeatureProviderLogin)
	m.beat(signedOut(protocol.ProviderClaude), protocol.ProviderInfo{Provider: protocol.ProviderCodex, SignIn: protocol.SignedUnknown})
	old := r.machine("beta")
	old.beat(signedOut(protocol.ProviderClaude))
	start := func(machine string, body map[string]any) (int, string) {
		return r.do(http.MethodPost, "/v1/machines/"+machine+"/logins", body)
	}
	for _, tc := range []struct {
		name, machine string
		body          map[string]any
		status        int
		code          string
	}{
		{"no confirm", "alpha", map[string]any{"provider": "claude"}, 400, protocol.CodeInvalid},
		{"unknown provider", "alpha", map[string]any{"provider": "gemini", "confirm": true}, 400, protocol.CodeInvalid},
		{"method of another provider", "alpha", map[string]any{"provider": "codex", "method": "claudeai", "confirm": true}, 400, protocol.CodeInvalid},
		{"unknown method", "alpha", map[string]any{"provider": "claude", "method": "sso", "confirm": true}, 400, protocol.CodeInvalid},
		{"missing CLI", "alpha", map[string]any{"provider": "codex", "confirm": true}, 409, protocol.CodeCLIMissing},
		{"old atcd", "beta", map[string]any{"provider": "claude", "confirm": true}, 409, protocol.CodeLoginUnsupported},
		{"unknown machine", "gamma", map[string]any{"provider": "claude", "confirm": true}, 404, protocol.CodeNotFound},
	} {
		status, body := start(tc.machine, tc.body)
		if status != tc.status || !strings.Contains(body, `"`+tc.code+`"`) {
			t.Errorf("%s: %d %s", tc.name, status, body)
		}
	}
	if status, body := r.do(http.MethodPost, "/v1/machines/beta/subscriptions/refresh", nil); status != http.StatusConflict || !strings.Contains(body, protocol.CodeLoginUnsupported) {
		t.Errorf("refresh on an old atcd = %d %s", status, body)
	}
	if status, body := r.do(http.MethodGet, "/v1/machines/alpha/logins/01JFL0G1N00000000000000000", nil); status != http.StatusNotFound {
		t.Errorf("unknown login = %d %s", status, body)
	}

	// An unreachable machine is refused before anything starts.
	// Once a millisecond has passed since the heartbeats, which the store's clock says.
	if !testwait.Until(10*time.Second, time.Millisecond, func() bool {
		ids, err := r.st.MarkUnreachable(t.Context(), time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		return len(ids) > 0
	}) {
		t.Fatal("no machine went stale")
	}
	if status, body := start("alpha", map[string]any{"provider": "claude", "confirm": true}); status != http.StatusConflict || !strings.Contains(body, protocol.CodeMachineUnreachable) {
		t.Errorf("unreachable = %d %s", status, body)
	}
	if status, body := r.do(http.MethodPost, "/v1/machines/alpha/subscriptions/refresh", nil); status != http.StatusConflict || !strings.Contains(body, protocol.CodeMachineUnreachable) {
		t.Errorf("refresh on an unreachable machine = %d %s", status, body)
	}
}

func TestACodeOfTheWrongShapeIsRefusedWithoutRepeatingIt(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha", protocol.FeatureProviderLogin)
	m.beat(signedOut(protocol.ProviderClaude))
	m.serve(login.Timing{})
	_, body := r.do(http.MethodPost, "/v1/machines/alpha/logins", map[string]any{"provider": "claude", "confirm": true})
	l := decodeLogin(t, body)
	m.waitState(l.ID, logins.StateWaitingForCode)
	for _, code := range []string{"", "two words", "SECRETLINE\nSECOND", strings.Repeat("X", protocol.MaxLoginCodeBytes+1), "caf\u00e9-SECRET"} {
		status, body := r.do(http.MethodPost, "/v1/machines/alpha/logins/"+l.ID+"/code", map[string]string{"code": code})
		if status != http.StatusBadRequest || (code != "" && strings.Contains(body, code)) || strings.Contains(body, "SECRET") {
			t.Errorf("code %q = %d %s", code, status, body)
		}
	}
	// The login still waits for a good code.
	if got := m.waitState(l.ID, logins.StateWaitingForCode); !got.NeedsCode {
		t.Errorf("after refusals = %+v", got)
	}
	r.do(http.MethodPost, "/v1/machines/alpha/logins/"+l.ID+"/cancel", nil)
	r.requireNoCode(m, "SECRET")
}

// request sends one request with exactly the headers given, and the owner's session cookie when cookie is set.
func (r *rig) request(method, p string, headers map[string]string, cookie bool) (int, string) {
	r.t.Helper()
	req, err := http.NewRequestWithContext(r.t.Context(), method, r.srv.URL+p, strings.NewReader(`{"provider":"claude","confirm":true,"code":"`+logintest.GoodCode+`"}`))
	if err != nil {
		r.t.Fatal(err)
	}
	req.Header.Set("Content-Type", protocol.MediaJSON)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	if cookie {
		req.AddCookie(r.ckie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// Only the owner's browser reaches the routes. Each refusal below satisfies every other gate: the owner's identity
// header always; without a session, a machine's real credential and epoch, which open the daemon routes; with the
// session, an Origin that is missing, another site's, "null" (a sandboxed frame such as an HTML artifact of the
// Files view or of a message, whose origin is opaque) or the console's name on another scheme. None reaches the
// module: no event is written, and a refused code is never repeated.
func TestOnlyTheOwnersBrowserReachesTheRoutes(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha", protocol.FeatureProviderLogin)
	m.beat(signedOut(protocol.ProviderClaude))
	routes := []struct{ method, path string }{
		{http.MethodGet, "/v1/machines/alpha/subscriptions"},
		{http.MethodPost, "/v1/machines/alpha/subscriptions/refresh"},
		{http.MethodPost, "/v1/machines/alpha/logins"},
		{http.MethodGet, "/v1/machines/alpha/logins/01JFL0G1N00000000000000000"},
		{http.MethodPost, "/v1/machines/alpha/logins/01JFL0G1N00000000000000000/code"},
		{http.MethodPost, "/v1/machines/alpha/logins/01JFL0G1N00000000000000000/cancel"},
	}
	identity := map[string]string{console.HeaderTailscaleLogin: ownerLogin}
	with := func(extra map[string]string) map[string]string {
		out := map[string]string{console.HeaderTailscaleLogin: ownerLogin}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	// The credential is real: it opens the machine's own daemon route.
	if _, err := m.client.Desired(t.Context(), m.epoch, 0); err != nil {
		t.Fatalf("the machine's credential does not open its daemon route: %v", err)
	}
	for _, route := range routes {
		name := route.method + " " + route.path
		check := func(what string, status int, body string, want int) {
			t.Helper()
			if status != want || strings.Contains(body, logintest.GoodCode) {
				t.Errorf("%s %s = %d %s", name, what, status, body)
			}
		}
		status, body := r.request(route.method, route.path, with(map[string]string{"Origin": baseURL}), false)
		check("without a session", status, body, http.StatusUnauthorized)
		status, body = r.request(route.method, route.path, with(map[string]string{
			"Origin": baseURL, "Authorization": "Bearer " + m.credential, "Lab-Epoch": strconv.FormatInt(m.epoch, 10),
		}), false)
		check("with the machine's credential and epoch", status, body, http.StatusUnauthorized)
		if route.method != http.MethodPost {
			continue
		}
		status, body = r.request(route.method, route.path, identity, true)
		check("without an Origin", status, body, http.StatusForbidden)
		for _, origin := range []string{"https://attacker.example", "null", "http://console.example.ts.net", baseURL + ".attacker.example"} {
			status, body = r.request(route.method, route.path, with(map[string]string{"Origin": origin}), true)
			check("from Origin "+origin, status, body, http.StatusForbidden)
		}
	}
	events, _ := r.st.EventsAfter(t.Context(), 0, 1000)
	for _, e := range events {
		if strings.HasPrefix(e.Type, "provider.") {
			t.Errorf("a refused request wrote %s", e.Type)
		}
	}
	// With every gate satisfied the same request starts: the refusals above were the gates', not the route's.
	status, body := r.request(http.MethodPost, "/v1/machines/alpha/logins", with(map[string]string{"Origin": baseURL}), true)
	if status != http.StatusCreated {
		t.Fatalf("the owner's own start = %d %s", status, body)
	}
	l := decodeLogin(t, body)
	r.do(http.MethodPost, "/v1/machines/alpha/logins/"+l.ID+"/cancel", nil)
}

func TestRefreshAsksTheMachineNow(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha", protocol.FeatureProviderLogin)
	m.beat(signedOut(protocol.ProviderClaude), signedOut(protocol.ProviderCodex))
	m.serve(login.Timing{})
	if err := os.MkdirAll(filepath.Join(m.dir, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.dir, ".claude", "signed-in"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	status, body := r.do(http.MethodPost, "/v1/machines/alpha/subscriptions/refresh", nil)
	if status != http.StatusOK {
		t.Fatalf("refresh = %d %s", status, body)
	}
	var got struct {
		Providers []struct {
			Provider, SignIn, Version string
			Present                   bool
			CheckedAt                 *int64 `json:"checked_at"`
		} `json:"providers"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil || len(got.Providers) != 2 {
		t.Fatalf("refresh = %s", body)
	}
	for _, p := range got.Providers {
		if !p.Present || p.CheckedAt == nil {
			t.Errorf("provider = %+v", p)
		}
	}
	if strings.Contains(body, m.dir) {
		t.Error("the refresh answered a CLI's path")
	}
}

func TestTheViewShowsSubscriptionWindowsAndSessions(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha", protocol.FeatureProviderLogin)
	m.beat(protocol.ProviderInfo{Provider: protocol.ProviderClaude, Present: true, Version: "2.1.353", SignIn: protocol.SignedIn},
		signedOut(protocol.ProviderCodex))
	ctx := t.Context()
	sub, err := r.st.CreateSubscription(ctx, protocol.ProviderClaude, "Team plan")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.st.AssignSubscription(ctx, m.id, protocol.ProviderClaude, sub.ID); err != nil {
		t.Fatal(err)
	}
	now := r.st.Now().UnixMilli()
	for _, w := range []store.ProviderWindow{
		{Provider: protocol.ProviderClaude, WindowName: "weekly", ObservedAt: now - 1000, MachineID: m.id, UsedPct: 61, SubscriptionID: &sub.ID, Source: "statusline"},
		{Provider: protocol.ProviderClaude, WindowName: "five_hour", ObservedAt: now - 1000, MachineID: m.id, UsedPct: 12.5, SubscriptionID: &sub.ID, Source: "statusline"},
	} {
		if _, err := r.st.RecordProviderWindow(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	status, body := r.do(http.MethodGet, "/v1/machines/"+m.id+"/subscriptions", nil)
	if status != http.StatusOK {
		t.Fatalf("view = %d %s", status, body)
	}
	var view struct {
		Providers []logins.Account `json:"providers"`
	}
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatal(err)
	}
	claude := view.Providers[0]
	if claude.Provider != "claude" || claude.SignIn != protocol.SignedIn || claude.Version != "2.1.353" || claude.CheckedAt == nil {
		t.Errorf("claude = %+v", claude)
	}
	if claude.Subscription == nil || claude.Subscription.Name != "Team plan" || !claude.Subscription.Manual {
		t.Errorf("subscription = %+v", claude.Subscription)
	}
	if len(claude.Windows) != 2 || claude.Windows[0].WindowName != "five_hour" || *claude.Windows[1].UsedPct != 61 || claude.Windows[0].Machine != "alpha" {
		t.Errorf("windows = %+v", claude.Windows)
	}
	if codex := view.Providers[1]; codex.SignIn != protocol.SignedOut || codex.Subscription != nil || len(codex.Windows) != 0 {
		t.Errorf("codex = %+v", codex)
	}
}

// A detected subscription is named by its account's email in the machine's view, and the owner's name wins.
func TestTheViewNamesTheSubscriptionByItsEmail(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha", protocol.FeatureProviderLogin)
	m.beat(signedOut(protocol.ProviderClaude), signedOut(protocol.ProviderCodex))
	ctx := t.Context()
	if err := r.st.DetectSubscription(ctx, m.id, protocol.ProviderCodex, strings.Repeat("ab", 32), "pro", "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	name := func() string {
		t.Helper()
		status, body := r.do(http.MethodGet, "/v1/machines/"+m.id+"/subscriptions", nil)
		if status != http.StatusOK {
			t.Fatalf("view = %d %s", status, body)
		}
		var view struct {
			Providers []logins.Account `json:"providers"`
		}
		if err := json.Unmarshal([]byte(body), &view); err != nil {
			t.Fatal(err)
		}
		codex := view.Providers[1]
		if codex.Provider != protocol.ProviderCodex || codex.Subscription == nil || codex.Subscription.Manual {
			t.Fatalf("codex = %+v", codex)
		}
		return codex.Subscription.Name
	}
	if got := name(); got != "alice@example.com" {
		t.Fatalf("subscription.name = %q", got)
	}
	subs, err := r.st.ListSubscriptions(ctx)
	if err != nil || len(subs) != 1 {
		t.Fatalf("subscriptions = %+v, %v", subs, err)
	}
	if err := r.st.RenameSubscription(ctx, subs[0].ID, "Personal"); err != nil {
		t.Fatal(err)
	}
	if got := name(); got != "Personal" {
		t.Fatalf("subscription.name after a rename = %q", got)
	}
}

// The machine's env_refused warning reaches the Subscriptions view as a flag, and goes when atcd clears it.
func TestTheViewSaysWhenAtcdRefusesItsEnvFile(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha", protocol.FeatureProviderLogin)
	read := func() logins.MachineRef {
		t.Helper()
		status, body := r.do(http.MethodGet, "/v1/machines/alpha/subscriptions", nil)
		var view struct {
			Machine logins.MachineRef `json:"machine"`
		}
		if status != http.StatusOK || json.Unmarshal([]byte(body), &view) != nil {
			t.Fatalf("view = %d %s", status, body)
		}
		return view.Machine
	}
	m.warnings = []string{protocol.WarnEnvRefused}
	m.beat(signedOut(protocol.ProviderClaude))
	if !read().EnvRefused {
		t.Fatal("the warning did not reach the view")
	}
	m.warnings = nil
	m.beat(signedOut(protocol.ProviderClaude))
	if read().EnvRefused {
		t.Fatal("the cleared warning stayed")
	}
}
