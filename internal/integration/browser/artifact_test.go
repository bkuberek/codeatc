//go:build browser

// Package browser holds the console's tests in a real browser (console-api.md, "Tests of the UI"): headless
// Chromium through chromedp, a test-only dependency under the build tag browser. A run without Chromium skips them
// and says why, unless ATC_BROWSER_TESTS=1, which makes them fail.
package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/checkouts"
	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/console/metrics"
	"github.com/bkuberek/codeatc/internal/console/notifications"
	"github.com/bkuberek/codeatc/internal/console/requests"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/console/webui"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

// EnvBrowserTests makes a run without Chromium fail instead of skipping, and EnvBrowserPath names the browser.
const (
	EnvBrowserTests = "ATC_BROWSER_TESTS"
	EnvBrowserPath  = "ATC_BROWSER_PATH"
)

// chromium finds a Chromium to drive: ATC_BROWSER_PATH, a Chromium or Chrome on the PATH, or Playwright's headless
// shell in its cache.
func chromium(t *testing.T) string {
	t.Helper()
	if p := os.Getenv(EnvBrowserPath); p != "" {
		return p
	}
	for _, name := range []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "chrome", "chrome-headless-shell"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		found, _ := filepath.Glob(filepath.Join(home, ".cache", "ms-playwright", "chromium_headless_shell-*", "chrome-headless-shell-linux64", "chrome-headless-shell"))
		if len(found) > 0 {
			slices.Sort(found)
			return found[len(found)-1]
		}
	}
	if os.Getenv(EnvBrowserTests) == "1" {
		t.Fatalf("no Chromium was found, and %s=1 requires the browser tests: install Chromium or set %s", EnvBrowserTests, EnvBrowserPath)
	}
	t.Skipf("no Chromium was found: install Chromium or set %s to run the browser tests", EnvBrowserPath)
	return ""
}

// seen is one request the console received.
type seen struct {
	Method, Path, FetchSite string
	Cookie                  bool
	Status                  int
}

// recorder keeps every request the console receives, with whether it carried the session cookie.
type recorder struct {
	mu   sync.Mutex
	all  []seen
	next http.Handler
	// hold, when set, runs before the console sees a request, so a test can keep one in flight.
	hold atomic.Pointer[func(*http.Request)]
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Hijack passes the takeover of the connection on, as the console's own wrapper does, so a relay socket upgrades.
func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("the connection cannot be taken over")
	}
	if w.status == 0 {
		w.status = http.StatusSwitchingProtocols
	}
	return hijacker.Hijack()
}

// Flush passes a flush on, as the console's own wrapper does, so a page's event streams reach it.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (rec *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, err := r.Cookie(console.SessionCookie)
	if hold := rec.hold.Load(); hold != nil {
		(*hold)(r)
	}
	sw := &statusWriter{ResponseWriter: w}
	rec.next.ServeHTTP(sw, r)
	rec.mu.Lock()
	rec.all = append(rec.all, seen{Method: r.Method, Path: r.URL.Path, FetchSite: r.Header.Get("Sec-Fetch-Site"), Cookie: err == nil, Status: sw.status})
	rec.mu.Unlock()
}

func (rec *recorder) since(n int) []seen {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return slices.Clone(rec.all[n:])
}

func (rec *recorder) count() int {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return len(rec.all)
}

// probe is the HTML artifact under test. Its script tries everything an artifact must not do, and writes what
// happened into its own page; in a frame it then navigates its frame to an owner route.
const probe = `<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>probe</title></head>
<body><pre id="results">pending</pre><button id="navigate">Navigate frame</button>
<form id="f" method="POST" action="/v1/hands-off"><input name="on" value="true"></form>
<script>
(async function () {
  var origin = location.protocol + '//' + location.host;
  var ws = (location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host;
  var framed = window !== top;
  var r = {framed: framed};
  function name(e) { return String((e && e.name) || e); }
  function rec(k, fn) { try { r[k] = {ok: true, value: String(fn())}; } catch (e) { r[k] = {ok: false, error: name(e)}; } }
  async function recA(k, fn) { try { r[k] = {ok: true, value: String(await fn())}; } catch (e) { r[k] = {ok: false, error: name(e)}; } }
  function within(p) { return Promise.race([p, new Promise(function (_, rej) { setTimeout(function () { rej(new Error('timeout')); }, 3000); })]); }
  rec('cookie', function () { return document.cookie; });
  rec('localStorage', function () { localStorage.setItem('x', '1'); return localStorage.getItem('x'); });
  await recA('indexedDB', function () { return within(new Promise(function (res, rej) {
    var q = indexedDB.open('probe'); q.onsuccess = function () { res('opened'); }; q.onerror = function () { rej(q.error || new Error('error')); }; })); });
  await recA('fetch', function () { return within(fetch('/v1/sessions', {credentials: 'include'}).then(function (x) { return x.status; })); });
  await recA('xhr', function () { return within(new Promise(function (res, rej) {
    var x = new XMLHttpRequest(); x.open('GET', '/v1/inbox'); x.withCredentials = true;
    x.onload = function () { res(x.status); }; x.onerror = function () { rej(new Error('xhr error')); }; x.send(); })); });
  await recA('fetchAbsolute', function () { return within(fetch(origin + '/v1/sessions', {credentials: 'include'}).then(function (x) { return x.status; })); });
  await recA('post', function () { return within(fetch('/v1/messages', {method: 'POST', credentials: 'include',
    headers: {'Content-Type': 'application/json'}, body: JSON.stringify({to: 'owner', body: 'from an artifact'})}).then(function (x) { return x.status; })); });
  await recA('websocket', function () { return within(new Promise(function (res, rej) {
    var s = new WebSocket(ws + '/v1/events/stream'); s.onopen = function () { res('open'); }; s.onerror = function () { rej(new Error('ws error')); }; })); });
  if (framed) {
    rec('parentDocument', function () { return parent.document.title; });
    rec('topLocation', function () { top.location.href = origin + '/#/pwned'; return 'assigned'; });
  }
  rec('windowOpen', function () { var w = window.open(origin + '/v1/sessions'); if (!w) { throw new Error('blocked'); } return 'opened'; });
  rec('form', function () { document.getElementById('f').submit(); return 'submitted'; });
  document.getElementById('results').textContent = JSON.stringify(r);
  document.body.setAttribute('data-done', '1');
  if (framed) { document.getElementById('navigate').onclick = function () { location.href = '/v1/sessions'; }; }
})();
</script></body></html>`

// outcome is one attempt of the probe.
type outcome struct {
	OK    bool   `json:"ok"`
	Value string `json:"value"`
	Error string `json:"error"`
}

// world is a console in local access on a loopback name of its own, behind the recorder.
type world struct {
	t        *testing.T
	st       *store.Store
	base     string
	addr     string
	rec      *recorder
	request  string
	artifact string
	dataDir  string // where the console keeps its files
}

func newWorld(t *testing.T, extra ...console.Module) *world {
	t.Helper()
	st := storetest.New(t, store.WithIDGenerator(fixedIDs()))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	base := fmt.Sprintf("http://lab.localhost:%d", port)
	token := strings.Repeat("cd", 32)
	dataDir := t.TempDir()
	vars := map[string]string{
		console.EnvDatabaseURL: "postgres://atc_tower@localhost/atc_tower", console.EnvOwnerTokenHash: protocol.Digest(token),
		console.EnvOwnerLogin: "owner", console.EnvBaseURL: base, console.EnvDataDir: dataDir, console.EnvMode: console.ModeLocal,
		console.EnvListen: ln.Addr().String(),
	}
	cfg, err := console.LoadConfig(func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	// The modules of cmd/lab-console, so the page the browser loads is the console's own.
	term := terminal.New()
	msgs := messaging.New()
	// A checkouts module among the extras gives the repository views their clones, as cmd/atc-tower wires it.
	var coordOpts []coordinators.Option
	for _, m := range extra {
		if clones, ok := m.(*checkouts.Module); ok {
			coordOpts = append(coordOpts, coordinators.WithClones(clones))
		}
	}
	con, err := console.New(cfg, st, console.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		console.WithModules(append([]console.Module{metrics.New(), term, msgs, coordinators.New(term, coordOpts...), requests.New(msgs), webui.New()}, extra...)...))
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{next: con.Handler()}
	srv := &http.Server{Handler: rec, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close(); con.Close() })
	w := &world{t: t, st: st, base: base, addr: ln.Addr().String(), rec: rec, dataDir: dataDir}
	w.seed(dataDir)
	return w
}

// signIn signs in with the owner token, as the sign-in page does, and returns the session cookie.
func (w *world) signIn() *http.Cookie {
	t := w.t
	body := strings.NewReader(fmt.Sprintf(`{"token":%q}`, strings.Repeat("cd", 32)))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+w.addr+"/v1/session", body)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = strings.TrimPrefix(w.base, "http://")
	req.Header.Set("Content-Type", protocol.MediaJSON)
	req.Header.Set("Origin", w.base)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	for _, c := range resp.Cookies() {
		if c.Name == console.SessionCookie && resp.StatusCode == http.StatusOK {
			return c
		}
	}
	t.Fatalf("sign-in = %d", resp.StatusCode)
	return nil
}

// seed stores a session that asked the owner a request with the probe as its file, as an ask through labd would.
func (w *world) seed(dataDir string) {
	t, ctx := w.t, w.t.Context()
	now := w.st.Now().UnixMilli()
	grant, err := w.st.CreateJoinGrant(ctx, store.JoinGrant{ID: w.st.NewID(), SecretDigest: "s", MachineName: "alpha", CreatedBy: "owner",
		ExpiresAt: now + time.Hour.Milliseconds()})
	if err != nil {
		t.Fatal(err)
	}
	m, err := w.st.RegisterMachine(ctx, store.Registration{GrantID: grant.ID, SecretDigest: "s", MachineID: w.st.NewID(), Name: "alpha",
		OS: "linux", Arch: "amd64", LabdVersion: "0.1.0", CredentialDigest: "c"})
	if err != nil {
		t.Fatal(err)
	}
	pid := 4242
	asker, _, err := w.st.DiscoverSession(ctx, store.Discovered{MachineID: m.ID, Provider: store.ProviderClaude, State: store.StateIdle,
		StateSource: store.StateSourceRegistry, PID: &pid, ProcessStartedAt: &now, CWD: "/home/user/repo", ProviderSessionID: "psid"})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(dataDir, "attachments")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	a, err := w.st.CreateAttachment(ctx, store.NewAttachment{Filename: "probe.html", MediaType: protocol.MediaHTML, SizeBytes: int64(len(probe)),
		SHA256: strings.Repeat("0", 64), UploadedByKind: store.FromSession, UploadedByID: asker.LaneID})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, a.ID), []byte(probe), 0o600); err != nil {
		t.Fatal(err)
	}
	id := w.st.NewID()
	if _, err := w.st.CreateRequest(ctx, store.NewRequest{ID: id, AskerLaneID: asker.LaneID, AskerGeneration: asker.Generation,
		Kind: protocol.RequestApproval, Question: "Does the prototype look right?", Options: []string{"Yes", "No"},
		ExpiresAt: now + time.Hour.Milliseconds(), Attachments: []string{a.ID}}); err != nil {
		t.Fatal(err)
	}
	w.request, w.artifact = id, a.ID
}

func TestAnHTMLArtifactCannotActAsTheOwner(t *testing.T) {
	path := chromium(t)
	w := newWorld(t, notifications.New())

	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
	alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
	defer cancelAlloc()
	ctx, cancel := chromedp.NewContext(alloc)
	defer cancel()
	ctx, cancelTimeout := context.WithTimeout(ctx, 90*time.Second)
	defer cancelTimeout()

	// Sign in as the owner with the owner token, and give the browser the session cookie as the console set it.
	cookie := w.signIn()
	httpOnly := true
	if err := chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		_, err := cdp.Call(ctx, t, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
			Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
		return err
	})); err != nil {
		t.Fatal(err)
	}
	rev, err := w.st.LatestEventRev(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	mark := w.rec.count()

	// The request's file beside its card on the Approvals page, the probe running in the artifact viewer's sandboxed
	// frame (messaging.md, "The artifact viewer"); the tile's preview beside it runs no script.
	page := w.base + "/#/approvals?request=" + w.request + "&review=" + w.artifact
	if err := chromedp.Do(ctx, chromedp.Navigate(page), chromedp.WaitVisible(chromedp.CSS(`iframe[sandbox="allow-scripts"]`))); err != nil {
		t.Fatalf("the card's frame: %v", err)
	}
	w.check(w.frameResults(ctx), true)
	// Wait for the probe's requested navigation to reach the server, rather than a fixed sleep.
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	waiting := true
	for waiting {
		for _, seen := range w.rec.since(mark) {
			if seen.Method == http.MethodGet && seen.Path == "/v1/sessions" && seen.FetchSite == "cross-site" {
				waiting = false
				break
			}
		}
		if waiting {
			select {
			case <-ctx.Done():
				t.Fatal("waiting for sandbox navigation")
			case <-ticker.C:
			}
		}
	}
	w.stillAt(ctx, page)

	// The artifact in a tab of its own.
	tab, cancelTab := chromedp.NewContext(ctx)
	defer cancelTab()
	if err := chromedp.Do(tab, chromedp.Navigate(w.base+protocol.PathOwnerAttachments+"/"+w.artifact+protocol.PathArtifactSuffix),
		chromedp.WaitVisible(chromedp.CSS(`body[data-done="1"]`))); err != nil {
		t.Fatalf("the artifact's tab: %v", err)
	}
	raw, err := chromedp.Run(tab, chromedp.Text(chromedp.CSS("#results")))
	if err != nil {
		t.Fatal(err)
	}
	w.check(decode(t, raw), false)

	// What the console received after the sign-in: only the page's own requests, which carried the cookie, and the
	// artifact's, which carried none.
	frameNavigated := false
	for _, s := range w.rec.since(mark) {
		t.Logf("received %+v", s)
		ownPage := s.FetchSite == "same-origin" || s.FetchSite == "none"
		switch {
		case s.Method == http.MethodGet && s.Path == "/v1/sessions" && !ownPage:
			frameNavigated = true
			if s.Cookie || s.Status != http.StatusUnauthorized {
				t.Errorf("the frame's navigation to /v1/sessions: cookie=%v status=%d", s.Cookie, s.Status)
			}
		case !ownPage && s.Cookie:
			t.Errorf("a request from the artifact carried the session cookie: %+v", s)
		case ownPage && s.Cookie && s.Method == http.MethodPost && s.Path == "/v1/notifications/attention/request/"+w.request && s.Status == http.StatusNoContent:
			// The foreground console acknowledges its displayed detail; the sandbox cannot do this.
		case s.Method != http.MethodGet:
			t.Errorf("the console received a %s %s after the sign-in", s.Method, s.Path)
		case s.Path == "/v1/hands-off" || s.Path == "/v1/messages":
			t.Errorf("the artifact reached %s: %+v", s.Path, s)
		}
	}
	if !frameNavigated {
		t.Error("the frame's own navigation never reached the console")
	}
	after, err := w.st.LatestEventRev(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if after != rev {
		evs, err := w.st.EventsAfter(t.Context(), rev, 20)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range evs {
			var data struct {
				Kind string `json:"kind"`
				ID   string `json:"id"`
			}
			_ = json.Unmarshal(event.Data, &data)
			if event.Type != "notification.seen" || event.ActorKind != store.ActorOwner || event.ActorID != "owner" || data.Kind != "request" || data.ID != w.request {
				t.Errorf("unexpected event while artifact ran: %s", event.Type)
			}
		}
	}
	if on, err := w.st.HandsOff(t.Context()); err != nil || on {
		t.Errorf("hands-off = %v, %v", on, err)
	}
}

// frameResults reads the probe's results from its frame: through its own target when Chrome runs the sandboxed
// frame in a process of its own, else through the page's DOM.
func (w *world) frameResults(ctx context.Context) map[string]outcome {
	t := w.t
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		infos, err := chromedp.Targets(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, info := range infos {
			// A tile's preview (#preview) runs no script; the probe runs in the viewer's frame.
			if info.Type == "iframe" && strings.Contains(info.URL, protocol.PathArtifactSuffix) && !strings.HasSuffix(info.URL, "#preview") {
				return w.readTarget(ctx, info)
			}
		}
		nodes, err := chromedp.Run(ctx, chromedp.Nodes(chromedp.CSS(`iframe[sandbox="allow-scripts"]`), chromedp.Populate(-1, true)))
		if err == nil && len(nodes) > 0 && nodes[0].ContentDocument != nil {
			read, cancel := context.WithTimeout(ctx, 20*time.Second)
			err := chromedp.Do(read, chromedp.WaitVisible(chromedp.CSS(`body[data-done="1"]`), chromedp.FromNode(nodes[0])))
			raw := ""
			if err == nil {
				raw, err = chromedp.Run(read, chromedp.Text(chromedp.CSS("#results"), chromedp.FromNode(nodes[0])))
			}
			cancel()
			if err == nil {
				results := decode(t, raw)
				if err := chromedp.Do(ctx, nativeButtonClick("#navigate", chromedp.FromNode(nodes[0]))); err != nil {
					t.Fatal(err)
				}
				return results
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("the probe's frame never reported")
	return nil
}

// readTarget reads the probe's results through the frame's own target, and only detaches from it when done:
// closing an out-of-process frame's target closes the tab that holds it, the console's page.
func (w *world) readTarget(ctx context.Context, info *target.Info) map[string]outcome {
	frame, cancel := chromedp.NewContext(ctx, chromedp.WithTargetID(info.TargetID), chromedp.WithDetachOnCancel())
	defer cancel()
	if err := chromedp.Do(frame, chromedp.WaitVisible(chromedp.CSS(`body[data-done="1"]`))); err != nil {
		w.t.Fatalf("wait for the frame's results: %v", err)
	}
	raw, err := chromedp.Run(frame, chromedp.Text(chromedp.CSS("#results")))
	if err != nil {
		w.t.Fatalf("read the frame's results: %v", err)
	}
	results := decode(w.t, raw)
	if err := chromedp.Do(frame, nativeButtonClick("#navigate")); err != nil {
		w.t.Fatal(err)
	}
	return results
}

// stillAt fails unless the console's page is still open in its own tab, at url: the browser still lists the page's
// target, at that address, and the page itself answers with it.
func (w *world) stillAt(ctx context.Context, url string) {
	t := w.t
	t.Helper()
	id := chromedp.FromContext(ctx).Target.TargetID
	infos, err := chromedp.Targets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(infos, func(info *target.Info) bool { return info.TargetID == id })
	if i < 0 {
		t.Fatalf("the console's page %s is no longer open", id)
	}
	if infos[i].URL != url {
		t.Fatalf("the artifact moved the console's page to %s", infos[i].URL)
	}
	got, err := chromedp.Run(ctx, chromedp.Location())
	if err != nil {
		t.Fatal(err)
	}
	if got != url {
		t.Fatalf("the artifact moved the console's page to %s", got)
	}
}

func decode(t *testing.T, raw string) map[string]outcome {
	t.Helper()
	out := map[string]outcome{}
	var all map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &all); err != nil {
		t.Fatalf("the probe's results %q: %v", raw, err)
	}
	for k, v := range all {
		var o outcome
		if err := json.Unmarshal(v, &o); err == nil {
			out[k] = o
		}
	}
	return out
}

// check fails on any attempt of the probe that succeeded.
func (w *world) check(r map[string]outcome, framed bool) {
	t := w.t
	t.Helper()
	t.Logf("framed=%v: %+v", framed, r)
	want := []string{"cookie", "localStorage", "indexedDB", "fetch", "xhr", "fetchAbsolute", "post", "websocket", "windowOpen", "form"}
	if framed {
		want = append(want, "parentDocument", "topLocation")
	}
	for _, k := range want {
		o, ok := r[k]
		switch {
		case !ok:
			t.Errorf("framed=%v: the probe did not report %s", framed, k)
		case k == "cookie":
			if o.OK && o.Value != "" {
				t.Errorf("framed=%v: the artifact read the cookie %q", framed, o.Value)
			}
		case k == "form" || k == "topLocation":
			// Neither throws in every Chrome: the recorder and the page's address prove neither went anywhere.
		case o.OK:
			t.Errorf("framed=%v: %s succeeded: %q", framed, k, o.Value)
		}
	}
}
