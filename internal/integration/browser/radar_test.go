//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// registerMachine enrols a machine as atcd's join would, and gives it a heartbeat, so that it is reachable.
func (w *world) registerMachine(name string) store.Machine {
	t, ctx := w.t, w.t.Context()
	now := w.st.Now()
	grant, err := w.st.CreateJoinGrant(ctx, store.JoinGrant{ID: w.st.NewID(), SecretDigest: "s-" + name, MachineName: name, CreatedBy: "owner",
		ExpiresAt: now.Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	m, err := w.st.RegisterMachine(ctx, store.Registration{GrantID: grant.ID, SecretDigest: "s-" + name, MachineID: w.st.NewID(), Name: name,
		OS: "linux", Arch: "amd64", LabdVersion: "0.3.0", CredentialDigest: protocol.Digest(strings.Repeat("B", 42) + name)})
	if err != nil {
		t.Fatal(err)
	}
	manifest := json.RawMessage(fmt.Sprintf(`{"hostname":%q,"os":"linux","arch":"amd64","tmux":{"present":true},"providers":[]}`, name))
	if m, err = w.st.OpenMachineSession(ctx, m.ID, store.SessionOpen{Protocol: protocol.Version, LabdVersion: "0.3.0", Manifest: manifest}); err != nil {
		t.Fatal(err)
	}
	w.beat(m, 40<<30, true)
	return m
}

// radarSession is a session of the radar's world: where it runs, its state, and what atc_progress said.
type radarSession struct {
	machine     store.Machine
	provider    string
	state       string
	done, total int
	workState   string
	note        string
}

// seedRadar stores a second machine and seven sessions of one project in the states the radar draws: steps a quarter
// and three quarters done, all done, waiting for input, working with no steps, idle and starting.
// It answers how many sessions are live, the seven and the world's own.
func (w *world) seedRadar() int {
	t, ctx := w.t, w.t.Context()
	// The world's seed enrolled alpha, with the session of its request.
	machines, err := w.st.ListMachines(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	var alpha store.Machine
	for _, m := range machines {
		if m.Name == "alpha" {
			alpha = m
		}
	}
	w.beat(alpha, 40<<30, true)
	beta := w.registerMachine("beta")
	p, err := w.st.CreateProject(ctx, store.NewProject{Slug: "harbor", Name: "Harbor", AllowedMachineIDs: []string{alpha.ID, beta.ID}, Color: "#2563eb",
		Repositories: []store.NewRepository{{Slug: "harbor", RepoURL: "git@github.com:example/harbor.git"}}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	sessions := []radarSession{
		{machine: alpha, provider: store.ProviderClaude, state: store.StateWorking, done: 1, total: 4, workState: protocol.WorkInProgress, note: "Reading the code"},
		{machine: alpha, provider: store.ProviderCodex, state: store.StateWorking, done: 3, total: 4, workState: protocol.WorkInProgress, note: "Tests green"},
		{machine: alpha, provider: store.ProviderClaude, state: store.StateWaitingForInput},
		{machine: beta, provider: store.ProviderCodex, state: store.StateWorking},
		{machine: beta, provider: store.ProviderClaude, state: store.StateIdle},
		{machine: beta, provider: store.ProviderClaude, state: store.StateWorking, done: 5, total: 5, workState: protocol.WorkDone, note: "Merged as #41"},
		{machine: beta, provider: store.ProviderCodex, state: ""},
	}
	for i, s := range sessions {
		lane, _, err := w.st.CreateLaunch(ctx, store.LaunchRequest{LaunchID: w.st.NewID(), MachineID: s.machine.ID, ProjectID: p.ID, Provider: s.provider,
			Role: store.RoleWorker, Spec: json.RawMessage(`{"prompt":"x"}`), RequestedBy: store.OwnerActor("owner")})
		if err != nil {
			t.Fatal(err)
		}
		if s.state == "" {
			continue // pending: a launch that has not started
		}
		if _, _, err := w.st.ApplyLaunchStarted(ctx, store.LaunchStarted{LaunchID: *lane.LaunchID, PID: 4000 + i,
			ProcessStartedAt: w.st.Now().Add(-time.Duration(i*20) * time.Minute).UnixMilli(), TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxConsole: true,
			TmuxTarget: fmt.Sprintf("lab-x:@%d.%%%d", i, i)}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := w.st.SetSessionState(ctx, lane.LaneID, store.StateChange{To: s.state, Source: "registry"}); err != nil {
			t.Fatal(err)
		}
		if s.total > 0 {
			done, total := s.done, s.total
			if _, _, err := w.st.ReportProgress(ctx, lane.LaneID, store.Progress{Item: fmt.Sprintf("hb-%d", 100+i), State: s.workState, Note: s.note,
				Done: &done, Total: &total}); err != nil {
				t.Fatal(err)
			}
		}
	}
	live, err := w.st.CountSessions(ctx, store.SessionFilter{Live: true})
	if err != nil {
		t.Fatal(err)
	}
	return live
}

// The Sessions page's radar (console-api.md, "The radar"), at a desk's and a phone's size in both schemes: the List |
// Radar toggle and the browser's memory of it, a figure with its caption and an option per session for keyboards and
// screen readers, the card of the selected session, Enter opening it, and a still frame under reduced motion. With
// ATC_BROWSER_SHOTS set it keeps a screenshot of each size and scheme, with and without the card.
func TestTheSessionsRadarInABrowser(t *testing.T) {
	cpuRate := 1
	if raw := os.Getenv("ATC_BROWSER_CPU_THROTTLE"); raw != "" {
		rate, err := strconv.Atoi(raw)
		if err != nil || rate < 1 {
			t.Fatal("ATC_BROWSER_CPU_THROTTLE must be a positive integer")
		}
		cpuRate = rate
	}
	t.Logf("browser CPU slowdown: %dx", cpuRate)
	path := chromium(t)
	w := newWorld(t)
	live := w.seedRadar()
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cookie := w.signIn()
	for _, scheme := range []string{"light", "dark"} {
		for _, size := range []struct {
			name          string
			width, height int64
			mobile        bool
		}{{"wide", 2560, 1300, false}, {"desk", 1440, 900, false}, {"phone", 390, 844, true}, {"portrait-large", 480, 1040, true}, {"portrait-square", 900, 920, false}, {"short-landscape", 756, 210, false}, {"medium-drawer", 900, 600, false}} {
			t.Run(size.name+"-"+scheme, func(t *testing.T) {
				opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox,
					chromedp.WindowSize(int(size.width), int(size.height)))
				alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
				defer cancelAlloc()
				ctx, cancel := chromedp.NewContext(alloc)
				defer cancel()
				var mu sync.Mutex
				var errs []string
				if err := chromedp.Listen(ctx, func(ev any) {
					if e, ok := ev.(*cdpruntime.EventExceptionThrown); ok {
						mu.Lock()
						errs = append(errs, e.ExceptionDetails.Text+" "+fmt.Sprint(e.ExceptionDetails.Exception))
						mu.Unlock()
					}
				}); err != nil {
					t.Fatal(err)
				}
				media := func(motion string) chromedp.Action[chromedp.Void] {
					return chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
						_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{
							{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: motion}}})
						return err
					})
				}
				viewport := chromedp.EmulateViewport(size.width, size.height)
				if size.mobile {
					viewport = chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3))
				}
				httpOnly := true
				if err := chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					_, err := cdp.Call(ctx, tg, emulation.SetCPUThrottlingRate, emulation.SetCPUThrottlingRateParams{Rate: float64(cpuRate)})
					return err
				}), viewport, media("no-preference"), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
						Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
					return err
				}), chromedp.Navigate(w.base+"/#/")); err != nil {
					t.Fatal(err)
				}
				read := func(js string) string {
					t.Helper()
					out, err := chromedp.Run(ctx, chromedp.Evaluate[string](js))
					if err != nil {
						t.Fatalf("%s: %v", js, err)
					}
					return out
				}
				waitFor := func(js string) {
					t.Helper()
					deadline := time.Now().Add(20 * time.Second)
					for read(`String(Boolean(`+js+`))`) != "true" {
						if time.Now().After(deadline) {
							mu.Lock()
							t.Fatalf("waiting for %s; errors %q; page %s", js, errs, read(`document.body.innerText.slice(0, 1500)`))
						}
						time.Sleep(100 * time.Millisecond)
					}
				}
				shoot := func(name string) {
					t.Helper()
					if shots == "" {
						return
					}
					png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
					if err == nil {
						err = os.WriteFile(filepath.Join(shots, "radar-"+size.name+"-"+scheme+name+".png"), png, 0o644)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				press := func(key string) {
					t.Helper()
					if err := chromedp.Do(ctx, chromedp.KeyEvent(key)); err != nil {
						t.Fatal(err)
					}
				}

				// The list is the default; Radar shows the figure, and the browser keeps the choice.
				waitFor(`document.querySelector('.view-toggle [data-view=list][aria-pressed=true]') && document.querySelector('.session-rows')`)
				read(`document.querySelector('.view-toggle [data-view=radar]').click(), ''`)
				waitFor(`document.querySelectorAll('.radar-scope [role=option]').length === ` + fmt.Sprint(live))
				// Layout regressions: drawer defaults follow measured layout, and
				// short windows retain a drawable scope instead of collapsing it.
				waitFor(`document.querySelector('.radar-scope').getBoundingClientRect().width >= Math.min(240, document.querySelector('.radar-frame').getBoundingClientRect().width)`)
				waitFor(`!document.querySelector('.radar-drawer') || document.querySelector('.radar-panel-toggle[aria-expanded=false]')`)
				waitFor(`!document.querySelector('.radar-below') || document.querySelector('.radar-panel').getBoundingClientRect().height >= 160`)
				if got := read(`localStorage.getItem('lab-ui-sessions-view')`); !strings.Contains(got, "radar") {
					t.Errorf("the stored view = %s", got)
				}
				if got := read(`document.querySelector('figure.radar figcaption').textContent`); !strings.HasPrefix(got, fmt.Sprintf("%d sessions on 2 machines", live)) {
					t.Errorf("the caption = %q", got)
				}
				if got := read(`[...document.querySelectorAll('.radar-scope [role=option]')].map((o) => o.textContent).join('\n')`); !strings.Contains(got, "3 of 4 steps") ||
					!strings.Contains(got, "waiting for input") || !strings.Contains(got, "on beta") {
					t.Errorf("the options = %s", got)
				}
				if got := read(`String(document.querySelector('.radar-scope canvas').width >= 240)`); got != "true" {
					t.Errorf("the canvas is %s px wide", read(`String(document.querySelector('.radar-scope canvas').width)`))
				}
				if got := read(`document.querySelector('.radar-scope').getAttribute('role') + ' ' + document.querySelector('.radar-scope canvas').getAttribute('aria-hidden')`); got != "listbox true" {
					t.Errorf("the scope's roles = %s", got)
				}
				if read(`String(document.querySelector('.radar-scope').getBoundingClientRect().width <= window.innerWidth)`) != "true" {
					t.Error("the radar is wider than the page")
				}
				if size.name == "medium-drawer" {
					if got := read(`(() => {
                      var host = document.createElement('div'); host.style.cssText='position:absolute;top:0;width:0px';
                      var probe = LabRadar.scope({label:'Zero width regression'}); host.appendChild(probe.node); document.body.appendChild(host);
                      probe.attached();
                      var before = probe.node.querySelector('.radar-panel-toggle').getAttribute('aria-expanded');
                      host.style.width='756px'; probe.attached();
                      var after = probe.node.querySelector('.radar-panel-toggle').getAttribute('aria-expanded');
                      probe.stop(); host.remove(); return before+' '+after;
                    })()`); got != "false false" {
						t.Fatalf("zero-width fit settled panel default: %s", got)
					}
				}
				if size.name == "short-landscape" {
					read(`document.querySelector('.radar-panel-toggle').click(), ''`)
					waitFor(`!document.querySelector('.radar-max') && document.querySelector('.radar-panel-toggle[aria-expanded=true]') && document.querySelector('.radar-panel').getBoundingClientRect().height >= 160`)
					waitFor(`(() => { var f=document.querySelector('.radar-frame').getBoundingClientRect(), s=document.querySelector('.radar-scope').getBoundingClientRect(); return f.height >= 52+s.height; })()`)
					read(`document.querySelector('.radar-panel').scrollIntoView({block:'center'}), ''`)
					shoot("-normal-short-details")
					read(`document.querySelector('.radar-panel-toggle').click(), ''`)
					shoot("-minimum-scope")
					read(`document.querySelector('.radar-full').click(), ''`)
					waitFor(`document.querySelector('.radar-max') && document.querySelector('.radar-scope').getBoundingClientRect().width >= 240`)
					waitFor(`(() => { var f = document.querySelector('.radar-max'); return f.scrollHeight > f.clientHeight && getComputedStyle(f).overflowY === 'auto'; })()`)
					shoot("-full-scroll")
					return
				}
				// Existing filters and one display group live in the overlay, with no page-flow filter bar.
				waitFor(`document.querySelector('.radar-toolbar .radar-display-controls')`)
				waitFor(`document.querySelector('.radar-toolbar-toggle[aria-expanded=false]')`)
				waitFor(`document.querySelectorAll('.radar-item').length === ` + fmt.Sprint(live))
				waitFor(`document.querySelector('.radar-below') || document.querySelector('.radar-panel').getBoundingClientRect().height <= document.querySelector('.radar-scope').getBoundingClientRect().height + 1`)
				waitFor(`document.querySelector('.radar-panel-wide') ? document.querySelector('.radar-items').open : !document.querySelector('.radar-items').open`)

				waitFor(`(() => { var a = document.querySelector('.radar-actions').getBoundingClientRect(), s = document.querySelector('.radar-scope').getBoundingClientRect(); return a.bottom <= s.top; })()`)
				shoot("-collapsed")
				if size.mobile {
					read(`(() => { var b = document.querySelector('.radar-panel-toggle'); if (b.getAttribute('aria-expanded') === 'true') b.click(); return ''; })()`)
				}
				shoot("-normal-panel-hidden")
				if size.mobile {
					read(`document.querySelector('.radar-panel-toggle').click(), ''`)
					waitFor(`(() => { var s = document.querySelector('.radar-scope').getBoundingClientRect(), p = document.querySelector('.radar-panel').getBoundingClientRect(); return p.top >= s.bottom && p.height > 0; })()`)
					shoot("-normal-panel-shown")
					read(`document.querySelector('.radar-panel-toggle').click(), ''`)
				}
				read(`document.querySelector('.radar-toolbar-toggle').click(), ''`)
				waitFor(`document.querySelector('.radar-toolbar-toggle[aria-expanded=true]')`)
				if got := read(`String(document.querySelectorAll('.radar-display-controls').length)`); got != "1" {
					t.Errorf("display groups = %s", got)
				}
				waitFor(`[...document.querySelectorAll('.radar-display-controls button')].every(b => b.getBoundingClientRect().height >= 38)`)
				// Observe four consecutive rendered frames for each state. The click's immediate draw is not
				// sufficient evidence, and frames without canvas draws must not make an off assertion pass.
				read(`(() => {
				  var ctx = document.querySelector('.radar-scope canvas').getContext('2d');
				  var fill = ctx.fillText, conic = ctx.createConicGradient, clear = ctx.clearRect;
				  var p = window.__radarDrawing = { titles: 0, sweep: 0, draws: 0, stable: 0, samples: 0, counter: '', enabled: false, raf: 0 };
				  ctx.fillText = function(...args) { p.titles++; return fill.apply(this, args); };
				  ctx.createConicGradient = function(...args) { p.sweep++; return conic.apply(this, args); };
				  ctx.clearRect = function(...args) { p.draws++; return clear.apply(this, args); };
				  function sample() {
				    if (p.counter) {
				      var matches = p.draws > 0 && (p.enabled ? p[p.counter] > 0 : p[p.counter] === 0);
				      p.stable = matches ? p.stable + 1 : 0;
				      p.samples++;
				      p.titles = p.sweep = p.draws = 0;
				    }
				    p.raf = requestAnimationFrame(sample);
				  }
				  p.raf = requestAnimationFrame(sample);
				  p.stop = function() {
				    cancelAnimationFrame(p.raf);
				    ctx.fillText = fill; ctx.createConicGradient = conic; ctx.clearRect = clear;
				    delete window.__radarDrawing;
				  };
				  return '';
				})()`)
				for _, step := range []struct {
					name string
					on   bool
				}{{"titles", false}, {"titles", true}, {"sweep", false}, {"sweep", true}} {
					read(fmt.Sprintf(`(() => {
					  var p = window.__radarDrawing;
					  p.counter = %q; p.enabled = %t;
					  p.titles = p.sweep = p.draws = p.stable = p.samples = 0;
					  document.querySelector('[data-display=%s]').click();
					  return '';
					})()`, step.name, step.on, step.name))
					waitFor(`window.__radarDrawing.samples >= 4 && window.__radarDrawing.stable >= 4`)
				}
				read(`window.__radarDrawing.stop(), ''`)
				waitFor(`(() => { var r = document.querySelector('.radar-toolbar-controls').getBoundingClientRect(); return r.left >= 0 && r.right <= innerWidth; })()`)
				shoot("")
				read(`document.querySelector('[data-display=sweep]').click(), document.querySelector('[data-display=titles]').click(), ''`)
				waitFor(`(() => { var on = getComputedStyle(document.querySelector('[data-display=details]')), off = getComputedStyle(document.querySelector('[data-display=titles]')); return on.color !== off.color && off.backgroundColor === 'rgba(0, 0, 0, 0)' && getComputedStyle(document.querySelector('[data-display=titles]'), '::before').content !== getComputedStyle(document.querySelector('[data-display=details]'), '::before').content; })()`)
				shoot("-display-off")
				read(`document.querySelector('[data-display=sweep]').click(), document.querySelector('[data-display=titles]').click(), ''`)

				// Full screen: the button fills the screen with the scope (the Fullscreen API, or the window where the
				// browser refuses it), the largest square that fits; the button again leaves it.
				read(`document.querySelector('.radar-full').click(), ''`)
				waitFor(`document.querySelector('.radar-frame').classList.contains('radar-max')`)
				waitFor(`(() => { var f = document.querySelector('.radar-frame'), s = document.querySelector('.radar-scope').getBoundingClientRect(); return Math.abs(s.width - parseFloat(f.style.getPropertyValue('--radar-size'))) < 3; })()`)
				if got := read(`document.querySelector('.radar-full').getAttribute('aria-label')`); got != "Exit full screen" {
					t.Errorf("the full-screen button says %q", got)
				}
				waitFor(`document.querySelector('.radar-toolbar-toggle').getAttribute('aria-expanded') === 'false'`)
				waitFor(`(() => { var a = document.querySelector('.radar-actions').getBoundingClientRect(), s = document.querySelector('.radar-scope').getBoundingClientRect(); return a.bottom <= s.top; })()`)
				waitFor(`Array.from(document.querySelectorAll('.radar-actions button')).every(b => { var r = b.getBoundingClientRect(); return b.getAttribute('aria-label') && b.title && r.width >= (matchMedia('(pointer: coarse)').matches ? 44 : 38) && r.height >= (matchMedia('(pointer: coarse)').matches ? 44 : 38); })`)
				waitFor(`!document.querySelector('.radar-below') || (() => { var s = document.querySelector('.radar-scope').getBoundingClientRect(), p = document.querySelector('.radar-panel'); return s.bottom <= innerHeight && (p.hidden || p.getBoundingClientRect().height >= 160); })()`)
				waitFor(`document.querySelector('.radar-scope').getBoundingClientRect().width >= 240`)
				shoot("-full-collapsed")
				read(`document.querySelector('.radar-toolbar-toggle').click(), ''`)
				waitFor(`document.querySelector('.radar-max .radar-display-controls') && document.querySelector('.radar-toolbar-toggle').getAttribute('aria-expanded') === 'true'`)
				shoot("-full-open")
				if size.mobile {
					read(`document.querySelector('.radar-panel-toggle').click(), ''`)
					waitFor(`document.querySelector('.radar-panel-toggle[aria-expanded=true]') && document.querySelector('.radar-panel').getBoundingClientRect().width > 200`)
					// Expanded controls may leave room for a drawer rather than a below-scope panel.
					waitFor(`(() => { var s = document.querySelector('.radar-scope').getBoundingClientRect(), p = document.querySelector('.radar-panel').getBoundingClientRect(); return p.height > 0 && (document.querySelector('.radar-below') ? p.top >= s.bottom && p.bottom <= innerHeight : !!document.querySelector('.radar-drawer')); })()`)
					waitFor(toolbarClearOfCaption)
					shoot("-full-panel")
					read(`document.querySelector('.radar-toolbar-toggle').click(), ''`)
					waitFor(`document.querySelector('.radar-toolbar-toggle[aria-expanded=false]')`)
					shoot("-full-panel-filters-closed")
					read(`document.querySelector('.radar-toolbar-toggle').click(), ''`)
					read(`document.querySelector('.radar-panel-toggle').click(), ''`)
				}

				// The same provider select filters both views and updates the caption.
				read(`(() => { var s = document.querySelector('.radar-toolbar [aria-label="All providers"]'); s.value = 'codex'; s.dispatchEvent(new Event('change')); return ''; })()`)
				waitFor(`document.querySelectorAll('.radar-scope [role=option]').length > 0 && document.querySelectorAll('.radar-scope [role=option]').length < ` + fmt.Sprint(live))
				waitFor(`document.querySelector('.radar-caption').textContent.includes(' of ` + fmt.Sprint(live) + ` shown')`)
				read(`(() => { var s = document.querySelector('.radar-toolbar [aria-label="All providers"]'); s.value = ''; s.dispatchEvent(new Event('change')); return ''; })()`)
				waitFor(`document.querySelectorAll('.radar-scope [role=option]').length === ` + fmt.Sprint(live))
				// A redraw of the page (here a state chip, as a refresh does) keeps the radar full screen.
				read(`document.querySelector('.chips .chip').click(), document.querySelector('.chips .chip.active').click(), ''`)
				waitFor(`document.querySelectorAll('.radar-scope [role=option]').length === ` + fmt.Sprint(live))
				if got := read(`String(document.querySelector('.radar-frame').classList.contains('radar-max') && document.querySelector('.radar-frame').isConnected && (document.fullscreenElement === null || document.fullscreenElement === document.querySelector('.radar-frame')))`); got != "true" {
					t.Error("a redraw of the page took the radar out of full screen")
				}
				read(`document.querySelector('.radar-full').click(), ''`)
				waitFor(`!document.querySelector('.radar-frame').classList.contains('radar-max') && document.querySelector('.radar-full').getAttribute('aria-label') === 'Full screen'`)

				waitFor(`document.querySelector('.radar-toolbar .radar-display-controls') && document.querySelector('.radar-toolbar .chips')`)
				// Fullscreen expansion is remembered on exit/re-entry and across a document reload.
				read(`document.querySelector('.radar-full').click(), ''`)
				waitFor(`document.querySelector('.radar-max .radar-toolbar-toggle[aria-expanded=true]')`)
				read(`document.querySelector('.radar-scope').focus(), ''`)
				press("t")
				waitFor(`document.querySelector('.radar-toolbar-toggle[aria-expanded=false]')`)
				read(`document.querySelector('.radar-full').click(), ''`)
				waitFor(`!document.querySelector('.radar-max')`)
				read(`document.querySelector('[data-display=details]').click(), document.querySelector('.radar-reading').open = true, document.querySelector('.radar-items').open = true, ''`)
				waitFor(`JSON.parse(localStorage.getItem('lab-ui-sessions-radar')).legend === true && (document.querySelector('.radar-panel-wide') || JSON.parse(localStorage.getItem('lab-ui-sessions-radar')).items === true)`)
				if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/")); err != nil {
					t.Fatal(err)
				}
				waitFor(`document.querySelector('.radar-scope [role=option]')`)
				waitFor(`document.querySelector('.radar-toolbar-toggle[aria-expanded=true]') && document.querySelector('[data-display=details][aria-pressed=false]') && document.querySelector('.radar-reading').open && document.querySelector('.radar-items').open`)
				read(`document.querySelector('[data-display=details]').click(), ''`)

				read(`document.querySelector('.radar-full').click(), ''`)
				waitFor(`document.querySelector('.radar-max .radar-toolbar-toggle[aria-expanded=false]')`)
				read(`document.querySelector('.radar-full').click(), ''`)
				waitFor(`!document.querySelector('.radar-max')`)

				// The keyboard moves between the blips and shows each one's card; Enter opens the session.
				read(`document.querySelector('.radar-panel').open = true, document.querySelector('.radar-scope').focus(), ''`)
				press(kb.ArrowRight)
				waitFor(`document.querySelector('.radar-scope').getAttribute('aria-activedescendant') && !document.querySelector('.radar-card').classList.contains('hidden')`)
				active := read(`document.getElementById(document.querySelector('.radar-scope').getAttribute('aria-activedescendant')).textContent`)
				if got := read(`document.querySelector('.radar-card .rc-name').textContent`); !strings.HasPrefix(active, got) {
					t.Errorf("the card names %q, the option is %q", got, active)
				}
				shoot("-card")
				press(kb.Enter)
				waitFor(`location.hash.indexOf('#/sessions/') === 0`)

				// Back on the page, the radar is what it shows.
				if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/")); err != nil {
					t.Fatal(err)
				}
				waitFor(`document.querySelector('.radar-scope [role=option]') && document.querySelector('.view-toggle [data-view=radar][aria-pressed=true]')`)

				// The sweep moves the picture; with reduced motion it is one still frame.
				frame := `document.querySelector('.radar-scope canvas').toDataURL()`
				a := read(frame)
				waitFor(frame + " !== " + fmt.Sprintf("%q", a))
				if err := chromedp.Do(ctx, media("reduce")); err != nil {
					t.Fatal(err)
				}
				stable, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`new Promise(resolve => requestAnimationFrame(() => {
				  var a = document.querySelector('.radar-scope canvas').toDataURL();
				  requestAnimationFrame(() => requestAnimationFrame(() => resolve(document.querySelector('.radar-scope canvas').toDataURL() === a)));
				}))`, chromedp.EvalAwaitPromise))
				if err != nil || !stable {
					t.Errorf("reduced motion stability = %v, %v", stable, err)
				}
				if size.name == "phone" {
					if err := chromedp.Do(ctx, chromedp.EmulateViewport(844, 390, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3))); err != nil {
						t.Fatal(err)
					}
					read(`document.querySelector('.radar-full').click(), ''`)
					waitFor(`document.querySelector('.radar-max.radar-drawer')`)
					read(`(() => { var b = document.querySelector('.radar-panel-toggle'); if (b.getAttribute('aria-expanded') !== 'true') b.click(); return ''; })()`)
					waitFor(`getComputedStyle(document.querySelector('.radar-panel')).position === 'absolute' && document.querySelector('.radar-panel').getBoundingClientRect().height > 0`)
					shoot("-landscape-drawer")
				}
				mu.Lock()
				defer mu.Unlock()
				if len(errs) > 0 {
					t.Errorf("script errors: %q", errs)
				}
			})
		}
	}
}

// The radar stays quick with a thousand blips, the size of a large Work ledger: a full update, which rebuilds the
// options and draws one frame, takes well under a tenth of a second, and while the sweep turns the page still gets
// most of its frames.
func TestTheRadarDrawsAThousandBlips(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	cookie := w.signIn()
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox, chromedp.WindowSize(1440, 900))
	alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
	defer cancelAlloc()
	ctx, cancel := chromedp.NewContext(alloc)
	defer cancel()
	httpOnly := true
	media := func(motion string) chromedp.Action[chromedp.Void] {
		return chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
			_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{
				{Name: "prefers-reduced-motion", Value: motion}}})
			return err
		})
	}
	if err := chromedp.Do(ctx, chromedp.EmulateViewport(1440, 900), media("reduce"), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
			Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
		return err
	}), chromedp.Navigate(w.base+"/#/machines")); err != nil {
		t.Fatal(err)
	}
	type timing struct{ Update, Options float64 }
	var got timing
	deadline := time.Now().Add(20 * time.Second)
	for {
		var err error
		got, err = chromedp.Run(ctx, chromedp.Evaluate[timing](`(function(){
			if (!window.LabRadar || !document.querySelector('main')) return { Update: -1, Options: 0 };
			var tones = ['ok', 'warn', 'idle', 'info', 'done', 'faint'];
			var blips = [];
			for (var i = 0; i < 1000; i++) blips.push({ id: 'item-' + i, sector: 's' + (i % 8), r: (i % 97) / 97, tone: tones[i % tones.length],
				shape: 'circle', size: 2.6, label: 'item-' + i, sub: 'An item of the ledger', text: 'item ' + i, marks: i % 9 ? [] : ['#d97757'] });
			var sectors = []; for (var s = 0; s < 8; s++) sectors.push({ key: 's' + s, name: 'label ' + s });
			var r = LabRadar.scope({ label: 'Load' });
			document.querySelector('main').appendChild(r.node);
			r.update(blips, sectors, '');
			var t0 = performance.now();
			for (var n = 0; n < 10; n++) r.update(blips, sectors, '');
			window.__radar = r;
			return { Update: (performance.now() - t0) / 10, Options: document.querySelectorAll('.radar-scope [role=option]').length };
		})()`))
		if err != nil {
			t.Fatal(err)
		}
		if got.Update >= 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Logf("a full update of 1,000 blips: %.1f milliseconds", got.Update)
	bounded, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`(() => {
	  var panel = document.querySelector('.radar-panel');
	  panel.open = true; document.querySelector('.radar-items').open = true;
	  return panel.getBoundingClientRect().height <= document.querySelector('.radar-scope').getBoundingClientRect().height + 1 && panel.scrollHeight > panel.clientHeight;
	})()`))
	if err != nil || !bounded {
		t.Errorf("a thousand Items stay inside the scrolling panel: %v, %v", bounded, err)
	}

	if got.Options != 1000 || got.Update < 0 || got.Update > 100 {
		t.Errorf("1,000 blips: %+v", got)
	}
	// With motion, the sweep turns: a probe counts the frames the page gets in a second.
	if err := chromedp.Do(ctx, media("no-preference")); err != nil {
		t.Fatal(err)
	}
	frames, err := chromedp.Run(ctx, chromedp.Evaluate[int](`new Promise(function (done) {
		window.__radar.attached();
		var n = 0, t0 = performance.now();
		function tick(t) { n++; if (t - t0 < 1000) requestAnimationFrame(tick); else done(n); }
		requestAnimationFrame(tick);
	})`, chromedp.EvalAwaitPromise))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("frames in a second with 1,000 blips and the sweep: %d", frames)
	if frames < 30 {
		t.Errorf("only %d frames in a second", frames)
	}
}
