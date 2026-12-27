//go:build browser

package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/console/logins"
	"github.com/bkuberek/codeatc/internal/daemon/login"
	"github.com/bkuberek/codeatc/internal/daemon/login/loginhost"
	"github.com/bkuberek/codeatc/internal/daemon/login/logintest"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
)

// lockedBuffer is atcd's log, which its handler writes while the test reads it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// enrollLoginMachine enrolls beta through a join token and a session open that names provider_login, reports
// Claude Code signed out and Codex signed in, and serves its sign-in relays with atcd's real handler over the fake
// CLIs of logintest.
func (w *world) enrollLoginMachine(cookie *http.Cookie, log *lockedBuffer) (store.Machine, *loginhost.Host, func(warnings []string)) {
	t := w.t
	t.Helper()
	status, body := w.ownerCall(cookie, http.MethodPost, protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: "beta"})
	var created protocol.JoinTokenCreated
	if status != http.StatusCreated || json.Unmarshal([]byte(body), &created) != nil {
		t.Fatalf("join token = %d %s", status, body)
	}
	js, err := protocol.ParseJoinString(created.JoinString)
	if err != nil {
		t.Fatal(err)
	}
	anonymous, err := link.New(link.ServerLink{URL: w.base})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(anonymous.Close)
	got, err := anonymous.Register(t.Context(), protocol.RegisterRequest{
		JoinToken: js.Token, MachineID: w.st.NewID(), Name: "beta", OS: "linux", Arch: "amd64", LabdVersion: "0.16.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	client := anonymous.WithIdentity(got.MachineID, got.Credential)
	opened, err := client.OpenSession(t.Context(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.16.0", Features: []string{protocol.FeatureProviderLogin},
		Manifest: protocol.Manifest{Hostname: "beta", OS: "linux", Arch: "amd64"},
	})
	if err != nil {
		t.Fatal(err)
	}
	age := int64(90_000)
	report := protocol.ResourceReport{
		IntervalMs: 10000,
		Machine: protocol.MachineReport{Cores: 8, MachineLoad: protocol.MachineLoad{Load1: 1, MemoryTotalBytes: 64 << 30,
			MemoryAvailableBytes: 40 << 30, MemoryPressure: protocol.PressureNormal}, Volumes: []protocol.Volume{}},
		Providers: []protocol.ProviderInfo{
			{Provider: protocol.ProviderClaude, Present: true, Version: "2.1.353", SignIn: protocol.SignedOut, CheckedAgeMs: &age},
			{Provider: protocol.ProviderCodex, Present: true, Version: "0.172.0", SignIn: protocol.SignedIn, CheckedAgeMs: &age},
		},
		Capacity: protocol.Capacity{Available: true, Reasons: []string{}},
	}
	beat := func(warnings []string) {
		t.Helper()
		report.Warnings = warnings
		if _, err := client.Heartbeat(t.Context(), protocol.HeartbeatRequest{Epoch: opened.Epoch, Protocol: protocol.Version, Nonce: protocol.NewULID(), Report: &report}); err != nil {
			t.Fatal(err)
		}
	}
	beat(nil)
	host := loginhost.Serve(t, client, opened.Epoch, "beta", t.TempDir(), login.Timing{TypePause: 20 * time.Millisecond}, log)
	m, err := w.st.GetMachine(t.Context(), got.MachineID)
	if err != nil {
		t.Fatal(err)
	}
	return m, host, beat
}

// seedAccounts gives beta a Claude Code session and a Codex subscription with its windows.
func (w *world) seedAccounts(beta store.Machine) store.Session {
	t, ctx := w.t, w.t.Context()
	now := w.st.Now().UnixMilli()
	pid := 5151
	lane, _, err := w.st.DiscoverSession(ctx, store.Discovered{MachineID: beta.ID, Provider: store.ProviderClaude, State: store.StateWorking,
		StateSource: store.StateSourceRegistry, PID: &pid, ProcessStartedAt: &now, CWD: "/home/user/development/example/repo",
		ProviderSessionID: "accounts-session", Title: "Refactor the parser"})
	if err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("ef", 32)
	if err := w.st.DetectSubscription(ctx, beta.ID, protocol.ProviderCodex, key, "pro", "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	id, err := w.st.ResolveSubscription(ctx, beta.ID, protocol.ProviderCodex, key, "pro")
	if err != nil {
		t.Fatal(err)
	}
	reset := now + 2*3600_000
	for _, win := range []struct {
		name string
		pct  float64
	}{{"five_hour", 34}, {"weekly", 86}} {
		if _, err := w.st.RecordProviderWindow(ctx, store.ProviderWindow{MachineID: beta.ID, Provider: protocol.ProviderCodex, WindowName: win.name,
			ObservedAt: now - 60_000, UsedPct: win.pct, ResetsAt: &reset, Source: store.SourceCodexTokenCount, SubscriptionID: id}); err != nil {
			t.Fatal(err)
		}
	}
	return lane
}

// TestTheSubscriptionsPanelSignsAProviderIn drives a machine's Subscriptions panel in a real browser at a desk's and a
// phone's size in both themes (console-api.md, "Subscriptions in the UI"): the cards show each provider's sign-in,
// subscription, windows and sessions; Sign in names the session that uses the provider, opens the provider's link in
// a new tab without a referrer, takes the code once and clears it, and ends signed in through atcd's real handler and
// a fake CLI in a PTY; Codex shows its device code, and Cancel stops it. The code never reaches the page after it is
// sent, the events or atcd's log. With ATC_BROWSER_SHOTS set it keeps a screenshot of each step.
func TestTheSubscriptionsPanelSignsAProviderIn(t *testing.T) {
	path := chromium(t)
	shots := os.Getenv(EnvShots)
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 1000}, {"phone", 390, 844}} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size.name+"-"+scheme, func(t *testing.T) {
				w := newWorld(t, logins.New())
				cookie := w.signIn()
				atcdLog := &lockedBuffer{}
				beta, host, beat := w.enrollLoginMachine(cookie, atcdLog)
				session := w.seedAccounts(beta)

				opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
				alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
				defer cancelAlloc()
				browser, cancelBrowser := chromedp.NewContext(alloc)
				defer cancelBrowser()
				ctx, cancel := context.WithTimeout(browser, 120*time.Second)
				defer cancel()
				read := func(js string) string {
					t.Helper()
					out, err := chromedp.Run(ctx, evaluate[string](js))
					if err != nil {
						t.Fatalf("%s: %v", js, err)
					}
					return out
				}
				waitFor := bindPoll(ctx, t)
				// click presses a control of the dialog once its animations ended, so a trusted click lands where the
				// control stays.
				click := func(sel string) {
					t.Helper()
					waitFor(`(d => d && d.getAnimations({subtree: true}).every(a => a.playState !== 'running') && document.querySelector('` + sel + `'))(document.querySelector('dialog.login-dialog'))`)
					if err := chromedp.Do(ctx, clickButton(sel)); err != nil {
						t.Fatal(err)
					}
				}
				shot := func(step string) {
					t.Helper()
					if shots == "" {
						return
					}
					buf, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
					if err == nil {
						_ = os.MkdirAll(shots, 0o755)
						err = os.WriteFile(filepath.Join(shots, "accounts-"+size.name+"-"+scheme+"-"+step+".png"), buf, 0o644)
					}
					if err != nil {
						t.Error(err)
					}
				}
				httpOnly := true
				if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					if _, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{
						{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}}); err != nil {
						return err
					}
					_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
						Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
					return err
				}), chromedp.Navigate(w.base+"/#/machines/"+beta.ID)); err != nil {
					t.Fatal(err)
				}

				// The cards.
				claude, codex := `.account-card[data-provider="claude"]`, `.account-card[data-provider="codex"]`
				waitFor(`document.querySelector('` + codex + ` .account-windows li')`)
				if got := read(`document.querySelector('` + claude + `').innerText`); !strings.Contains(got, "signed out") || !strings.Contains(got, "claude 2.1.353") ||
					!strings.Contains(got, "checked") || !strings.Contains(got, session.Handle) {
					t.Errorf("claude card = %q", got)
				}
				if got := read(`document.querySelector('` + codex + `').innerText`); !strings.Contains(got, "signed in") || !strings.Contains(got, "alice@example.com · pro") ||
					!strings.Contains(got, "Five hours 34%") || !strings.Contains(got, "Weekly 86%") {
					t.Errorf("codex card = %q", got)
				}
				// The Details panel names the same subscription by the same email.
				if got := read(`(dt => dt ? dt.nextElementSibling.textContent : 'none')([...document.querySelectorAll('dl.facts dt')].find(dt => dt.textContent === 'Subscriptions'))`); !strings.Contains(got, "codex: alice@example.com") {
					t.Errorf("the Details row = %q", got)
				}
				if got := read(`document.querySelector('` + codex + ` .meter-warn') ? 'warn' : 'none'`); got != "warn" {
					t.Errorf("the weekly window at 86%% has no warning bar")
				}
				if got := read(`[...document.querySelectorAll('.account-card [data-provider]')].map(b => b.textContent).join('|')`); got != "Sign in|Switch account" {
					t.Errorf("buttons = %q", got)
				}
				if got := read(`String(document.documentElement.scrollWidth <= window.innerWidth)`); got != "true" {
					t.Error("the page scrolls sideways")
				}
				// The shots show what the checks read: the Details row, then the Codex card.
				read(`(() => { [...document.querySelectorAll('dl.facts dt')].find(dt => dt.textContent === 'Subscriptions').scrollIntoView({block: 'center'}); return 'ok' })()`)
				shot("details")
				read(`(() => { document.querySelector('` + codex + `').scrollIntoView({block: 'center'}); return 'ok' })()`)
				shot("panel")
				read(`(() => { window.scrollTo(0, 0); return 'ok' })()`)

				// Confirm: the warning names the session that uses Claude Code on beta.
				if err := chromedp.Do(ctx, clickButton(claude+` button[data-provider]`)); err != nil {
					t.Fatal(err)
				}
				waitFor(`document.querySelector('dialog.login-dialog[open] #login-method')`)
				if got := read(`document.querySelector('dialog.login-dialog').innerText`); !strings.Contains(got, "replaces the account Claude Code uses on beta") ||
					!strings.Contains(got, "1 session uses it: "+session.Handle) {
					t.Errorf("confirm = %q", got)
				}
				shot("confirm")
				click(`dialog.login-dialog .actions .btn.primary`)

				// The link and the code.
				waitFor(`document.querySelector('dialog.login-dialog a.login-link')`)
				link := read(`(a => [a.href, a.target, a.rel, a.referrerPolicy].join(' '))(document.querySelector('a.login-link'))`)
				if link != "https://claude.ai/oauth/authorize?code=true&state=example _blank noopener noreferrer no-referrer" {
					t.Errorf("link = %q", link)
				}
				if got := read(`document.querySelector('#login-code').type + ' ' + document.querySelector('#login-code').autocomplete`); got != "text off" {
					t.Errorf("code field = %q", got)
				}
				shot("link")
				// The code's request is held in flight, and the page is read while it is: the field is empty and off, and
				// no field, storage, address or history state holds the code. outerHTML alone would not show a value.
				held, release := make(chan struct{}), make(chan struct{})
				var once sync.Once
				hold := func(r *http.Request) {
					if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/code") {
						once.Do(func() { close(held) })
						<-release
					}
				}
				w.rec.hold.Store(&hold)
				var releaseOnce sync.Once
				defer releaseOnce.Do(func() { close(release) })
				if err := chromedp.Do(ctx, chromedp.SendKeys(`#login-code`, logintest.GoodCode)); err != nil {
					t.Fatal(err)
				}
				if got := read(`document.querySelector('#login-code').value === '` + logintest.GoodCode + `' ? 'typed' : 'missing'`); got != "typed" {
					t.Fatal("the code was not typed into its field")
				}
				click(`.login-code-form button[type="submit"]`)
				select {
				case <-held:
				case <-ctx.Done():
					t.Fatal("the code was never sent")
				}
				const traces = `[...document.querySelectorAll('input, textarea, select')].some(e => String(e.value).includes('GOODCODE')) ||
					JSON.stringify(Object.assign({}, localStorage)).includes('GOODCODE') || JSON.stringify(Object.assign({}, sessionStorage)).includes('GOODCODE') ||
					location.href.includes('GOODCODE') || JSON.stringify(history.state || null).includes('GOODCODE') ||
					document.documentElement.outerHTML.includes('GOODCODE')`
				if got := read(`(f => f && f.value === '' && f.disabled ? 'cleared' : 'kept')(document.querySelector('#login-code'))`); got != "cleared" {
					t.Error("the code field kept the code while its request was in flight")
				}
				if got := read(`String(` + traces + `)`); got != "false" {
					t.Error("the page kept the code while its request was in flight")
				}
				releaseOnce.Do(func() { close(release) })
				waitFor(`document.querySelector('dialog.login-dialog .login-result.ok')`)
				if got := read(`String(` + traces + `)`); got != "false" {
					t.Error("the page kept the code after the sign-in")
				}
				if got := read(`document.querySelector('dialog.login-dialog').innerText`); !strings.Contains(got, "Claude Code on beta is signed in.") {
					t.Errorf("result = %q", got)
				}
				shot("signed-in")
				click(`dialog.login-dialog .actions .btn`)
				waitFor(`!document.querySelector('dialog.login-dialog')`)
				waitFor(`(document.querySelector('` + claude + ` .account-login') || {}).textContent === 'Sign-in: Claude Code on beta is signed in.'`)

				// Codex shows its device code; Cancel stops the CLI.
				if err := chromedp.Do(ctx, clickButton(codex+` button[data-provider]`)); err != nil {
					t.Fatal(err)
				}
				click(`dialog.login-dialog[open] .actions .btn.primary`)
				waitFor(`(document.querySelector('dialog.login-dialog .device-code') || {}).textContent === 'WXYZ-98765'`)
				if got := read(`document.querySelector('a.login-link').href`); got != "https://auth.openai.com/codex/device" {
					t.Errorf("codex link = %q", got)
				}
				shot("device-code")
				click(`dialog.login-dialog .actions .btn.danger-text`)
				waitFor(`(document.querySelector('dialog.login-dialog .login-result') || {}).textContent === 'canceled The sign-in was canceled.'`)
				click(`dialog.login-dialog .actions .btn`)
				waitFor(`!document.querySelector('dialog.login-dialog')`)

				// A refused env file is said on the panel, with the file and what stops, never its contents.
				if got := read(`String(!!document.querySelector('.account-warning'))`); got != "false" {
					t.Error("the panel warns of an env file atcd accepts")
				}
				beat([]string{protocol.WarnEnvRefused})
				if err := chromedp.Do(ctx, chromedp.Reload()); err != nil {
					t.Fatal(err)
				}
				waitFor(`(document.querySelector('.accounts-panel .account-warning') || {}).textContent && document.querySelector('.accounts-panel .account-warning').textContent.includes('refuses ~/.config/atcd/env')`)
				shot("env-refused")

				// Nothing kept the code.
				events, err := w.st.EventsAfter(t.Context(), 0, 1000)
				if err != nil {
					t.Fatal(err)
				}
				raw, _ := json.Marshal(events)
				for place, text := range map[string]string{"the events": string(raw), "atcd's log": atcdLog.String(), "atcd's journal": host.Journal()} {
					if strings.Contains(text, "GOODCODE") {
						t.Errorf("the code reached %s", place)
					}
				}
			})
		}
	}
}

// Account reports arriving before the first desired-state read must not block subsequent desired state.
func TestAccountFixturesAllowDesiredStateBeforeAWorkerPolls(t *testing.T) {
	w := newWorld(t, logins.New())
	machine, err := w.st.GetLiveMachineByName(t.Context(), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	w.seedAccounts(machine)
	if _, err := w.st.SubscriptionSecret(t.Context()); err != nil {
		t.Fatalf("desired state cannot be built after seeding accounts: %v", err)
	}
}
