//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"fmt"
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
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// terminalWorld is the console with a reachable machine beta, whose atcd names the features given, and a managed
// session on it with a pane on the console's tmux server. No atcd attaches: the page keeps trying, and its bars are
// what the test reads.
type terminalWorld struct {
	*world
	beta    store.Machine
	session store.Session
}

func newTerminalWorld(t *testing.T, features string) *terminalWorld {
	t.Helper()
	w := &terminalWorld{world: newWorld(t)}
	ctx, st := t.Context(), w.st
	grant, err := st.CreateJoinGrant(ctx, store.JoinGrant{ID: st.NewID(), SecretDigest: "s-beta", MachineName: "beta", CreatedBy: "owner",
		ExpiresAt: st.Now().Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	credential := strings.Repeat("T", 42) + "E"
	m, err := st.RegisterMachine(ctx, store.Registration{GrantID: grant.ID, SecretDigest: "s-beta", MachineID: st.NewID(), Name: "beta",
		OS: "linux", Arch: "amd64", LabdVersion: "0.4.0", CredentialDigest: protocol.Digest(credential)})
	if err != nil {
		t.Fatal(err)
	}
	manifest := json.RawMessage(`{"hostname":"beta","os":"linux","arch":"amd64","tmux":{"present":true},"providers":[],"features":[` + features + `]}`)
	if m, err = st.OpenMachineSession(ctx, m.ID, store.SessionOpen{Protocol: protocol.Version, LabdVersion: "0.4.0", Manifest: manifest}); err != nil {
		t.Fatal(err)
	}
	w.beat(m, 40<<30, true)
	w.beta = m
	s, _, err := st.CreateLaunch(ctx, store.LaunchRequest{LaunchID: st.NewID(), MachineID: m.ID, Provider: store.ProviderClaude,
		Role: store.RoleWorker, Spec: json.RawMessage(`{}`), RequestedBy: store.OwnerActor("owner")})
	if err != nil {
		t.Fatal(err)
	}
	if w.session, _, err = st.ApplyLaunchStarted(ctx, store.LaunchStarted{LaunchID: *s.LaunchID, PID: 4321, ProcessStartedAt: st.Now().UnixMilli(),
		TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxConsole: true, TmuxTarget: "atc-beta-worker-1:@1.%1"}); err != nil {
		t.Fatal(err)
	}
	_ = credential
	return w
}

// terminalPage is one browser on the terminal page, at a size and in a scheme.
type terminalPage struct {
	t      *testing.T
	ctx    context.Context
	shots  string
	prefix string
	errs   func() []string
}

// openTerminalPage starts a browser at the size and scheme, signs it in, and opens the page at the path.
func (w *terminalWorld) openTerminalPage(t *testing.T, path, size, scheme string, cookie *network.Cookie) *terminalPage {
	t.Helper()
	width, height, mobile := int64(1440), int64(900), false
	if size == "phone" {
		width, height, mobile = 390, 844, true
	}
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox,
		chromedp.WindowSize(int(width), int(height)))
	alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
	t.Cleanup(cancelAlloc)
	ctx, cancel := chromedp.NewContext(alloc)
	t.Cleanup(cancel)
	var mu sync.Mutex
	var errs []string
	if err := chromedp.Listen(ctx, func(ev any) {
		if e, ok := ev.(*cdpruntime.EventExceptionThrown); ok {
			mu.Lock()
			d := e.ExceptionDetails
			text := d.Text
			if d.Exception != nil {
				text += " " + d.Exception.Description
			}
			errs = append(errs, fmt.Sprintf("%s:%d %s", d.URL, d.LineNumber, text))
			mu.Unlock()
		}
	}); err != nil {
		t.Fatal(err)
	}
	emulate := chromedp.EmulateViewport(width, height)
	if mobile {
		emulate = chromedp.EmulateViewport(width, height, chromedp.EmulateMobile, chromedp.EmulateScale(2))
	}
	httpOnly := true
	if err := chromedp.Do(ctx, emulate, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		if _, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
			Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}},
		}); err != nil {
			return err
		}
		_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
			Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
		return err
	})); err != nil {
		t.Fatal(err)
	}
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return &terminalPage{t: t, ctx: ctx, shots: shots, prefix: "terminal-" + size + "-" + scheme, errs: func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(errs)
	}}
}

func (p *terminalPage) navigate(url string) {
	p.t.Helper()
	if err := chromedp.Do(p.ctx, chromedp.Navigate(url)); err != nil {
		p.t.Fatal(err)
	}
}

func (p *terminalPage) read(js string) string {
	p.t.Helper()
	out, err := chromedp.Run(p.ctx, chromedp.Evaluate[string](js))
	if err != nil {
		p.t.Fatalf("%s: %v", js, err)
	}
	return out
}

func (p *terminalPage) waitFor(js string) {
	p.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for p.read(`String(Boolean(`+js+`))`) != "true" {
		if time.Now().After(deadline) {
			p.t.Fatalf("waiting for %s", js)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (p *terminalPage) shoot(name string) {
	if p.shots == "" {
		return
	}
	buf, err := chromedp.Run(p.ctx, chromedp.FullScreenshot(90))
	if err == nil {
		err = os.WriteFile(filepath.Join(p.shots, p.prefix+"-"+name+".png"), buf, 0o644)
	}
	if err != nil {
		p.t.Error(err)
	}
}

// keyBar lists the visible buttons of the key bar, in order.
const keyBar = `[...document.querySelectorAll('.term-keys > button')].filter((b) => !b.classList.contains('hidden') && b.offsetParent !== null).map((b) => b.textContent).join(',')`

// The terminal page at a desk's and a phone's size, light and dark: Copy is in the key bar at the foot of the page,
// after Paste, and not in the top bar; read-only, the key bar keeps Copy alone.
func TestTheTerminalPageInABrowser(t *testing.T) {
	path := chromium(t)
	w := newTerminalWorld(t, `"terminals"`)
	cookie := w.signIn()
	page := w.base + "/terminal?lane=" + w.session.LaneID
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				p := w.openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.navigate(page)
				p.waitFor(`document.querySelector('.term-keys') && document.querySelector('.term-title').textContent.includes('beta')`)
				keys := p.read(keyBar)
				if !strings.HasSuffix(keys, "Paste,Copy") {
					t.Errorf("the key bar = %s, want Copy after Paste", keys)
				}
				if got := p.read(`[...document.querySelectorAll('.term-bar button')].map((b) => b.textContent).join(',')`); strings.Contains(got, "Copy") {
					t.Errorf("the top bar still has Copy: %s", got)
				}
				// The key bar is at the foot of the page, below the screen.
				if got := p.read(`String(document.querySelector('.term-keys').getBoundingClientRect().top >= document.querySelector('.term-screen').getBoundingClientRect().bottom - 1)`); got != "true" {
					t.Error("the key bar is not below the screen")
				}
				// A phone's key bar scrolls sideways: the shot shows its end, where Paste and Copy are.
				p.read(`String(document.querySelector('.term-keys').scrollLeft = document.querySelector('.term-keys').scrollWidth)`)
				p.shoot("control")

				p.navigate(page + "&ro=1")
				p.waitFor(`document.querySelector('.term-title').textContent.includes('beta') && document.querySelector('.term-keys button:not(.hidden)')`)
				if got := p.read(keyBar); got != "Copy" {
					t.Errorf("read-only, the key bar = %q, want Copy alone", got)
				}
				p.shoot("read-only")
				if errs := p.errs(); len(errs) > 0 {
					t.Errorf("page errors: %v", errs)
				}
			})
		}
	}
}
