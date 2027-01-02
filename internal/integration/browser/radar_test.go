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
// screen readers, the card of the selected session, Enter opening it, and a still frame under reduced motion. At each of its
// sizes, in normal and full-screen mode, the frame's layout, the bar's place and the square's side are those the rule of
// "Layout and panel" gives for the frame's measured width and height, no part of the bar lies on the circle, and every control and
// count has its size. At 1440x900 the frame lays out again when its top moves; at 1440x900 and 390x844 the readout counts the
// sessions by state and a pressed count spotlights its state. With ATC_BROWSER_SHOTS set it keeps a screenshot of each size and
// scheme, with and without the card.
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
	// The one session waiting for input: moving it to idle makes the readout lose a count, and back again.
	waiting, err := w.st.ListSessions(t.Context(), store.SessionFilter{States: []string{store.StateWaitingForInput}, Live: true})
	if err != nil || len(waiting) != 1 {
		t.Fatalf("the waiting sessions = %v, %v", waiting, err)
	}
	waitingLane := waiting[0].LaneID
	setState := func(to string) {
		t.Helper()
		if _, _, err := w.st.SetSessionState(t.Context(), waitingLane, store.StateChange{To: to, Source: "registry"}); err != nil {
			t.Fatal(err)
		}
	}
	cookie := w.signIn()
	for _, scheme := range []string{"light", "dark"} {
		for _, size := range []struct {
			name          string
			width, height int64
			mobile        bool
			layout, dock  string // of the normal frame, as the rule gives them
		}{{"wide", 2560, 1440, false, "beside", "over"}, {"desk", 1440, 900, false, "beside", "side"}, {"phone", 390, 844, true, "below", "top"},
			{"portrait-large", 480, 1040, true, "below", "top"}, {"portrait-square", 900, 868, false, "beside", "side"},
			{"short-landscape", 756, 210, false, "beside", "side"}, {"medium", 900, 600, false, "beside", "side"}} {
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
					out, err := chromedp.Run(ctx, evaluate[string](js))
					if err != nil {
						t.Fatalf("%s: %v", js, err)
					}
					return out
				}
				waitFor := bindPoll(ctx, t)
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
				read(`__browserClick(document.querySelector('.view-toggle [data-view=radar]')), ''`)
				waitFor(`document.querySelectorAll('.radar-scope [role=option]').length === ` + fmt.Sprint(live))
				// Layout regressions: drawer defaults follow measured layout, and
				// short windows retain a drawable scope instead of collapsing it.
				waitFor(`document.querySelector('.radar-scope').getBoundingClientRect().width >= Math.min(240, document.querySelector('.radar-frame').getBoundingClientRect().width)`)
				// Details starts hidden in a Drawer and shown Below and Beside.
				waitFor(`document.querySelector('.radar-drawer') ? document.querySelector('.radar-panel-toggle[aria-expanded=false]') : document.querySelector('.radar-panel-toggle[aria-expanded=true]')`)
				// The layout and the bar's place are those the rule gives, here and for each size: Beside at 1440x900, 900x600 and 756x210,
				// Below at 390x844 and 480x1040; the bar over the corners at 2560x1440, a row at 390x844 and 480x1040, a rail at the others.
				waitFor(`document.querySelector('.radar-frame').classList.contains('radar-` + size.layout + `') && document.querySelector('.radar-frame').classList.contains('radar-dock-` + size.dock + `')`)
				waitFor(radarRuleHolds("sessions"))
				waitFor("(" + barClearOfCircle + ").length === 0")
				waitFor("(" + radarControlSizes + ").length === 0")
				waitFor(`!document.querySelector('.radar-below') || document.querySelector('.radar-panel').getBoundingClientRect().height >= 20 * parseFloat(getComputedStyle(document.documentElement).fontSize)`)
				if got := read(`localStorage.getItem('lab-ui-sessions-view')`); !strings.Contains(got, "radar") {
					t.Errorf("the stored view = %s", got)
				}
				if got := read(`document.querySelector('figure.radar figcaption').textContent`); !strings.HasPrefix(got, fmt.Sprintf("%d sessions on 2 machines", live)) {
					t.Errorf("the caption = %q", got)
				}
				// The caption is the screen reader's: a box of at most 1x1 px, the figure's last child, and the scope's description.
				if got := read(`(() => { const c = document.querySelector('figure.radar figcaption'), r = c.getBoundingClientRect(), f = document.querySelector('figure.radar');
					return [r.width <= 1 && r.height <= 1, c === f.lastElementChild, !document.querySelector('.radar-panel').contains(c), document.querySelector('.radar-scope').getAttribute('aria-describedby') === c.id].join(); })()`); got != "true,true,true,true" {
					t.Errorf("the caption is hidden, last, outside the panel and the scope's description = %s", got)
				}
				// The head says what the scope shows: the sessions and the machines; every session is shown, and none is a coordinator
				// or in a paused project, so the line under it is empty.
				waitFor(`document.querySelector('.radar-panel-head .radar-panel-title').textContent === '` + fmt.Sprint(live) + ` sessions · 2 machines' && document.querySelector('.radar-panel-sub').hidden`)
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
				if size.name == "medium" {
					// A zero-width attachment settles no default; the probe's frame, 756 px wide in this window, is a Drawer, hidden.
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
					// 756x210 is Beside with the panel shown, and the square keeps its 240 px: the frame is as tall as it.
					waitFor(`!document.querySelector('.radar-max') && document.querySelector('.radar-panel-toggle[aria-expanded=true]') && document.querySelector('.radar-panel').getBoundingClientRect().height >= 160`)
					waitFor(`(() => { var f=document.querySelector('.radar-frame').getBoundingClientRect(), s=document.querySelector('.radar-scope').getBoundingClientRect(); return Math.abs(s.width - 240) < 1 && f.height >= s.height; })()`)
					read(`document.querySelector('.radar-panel').scrollIntoView({block:'center'}), ''`)
					shoot("-normal-short-details")
					read(`__browserClick(document.querySelector('.radar-panel-toggle')), ''`)
					waitFor(`document.querySelector('.radar-panel').hidden && Math.abs(document.querySelector('.radar-scope').getBoundingClientRect().width - 240) < 1`)
					waitFor(radarRuleHolds("sessions"))
					shoot("-minimum-scope")
					read(`__browserClick(document.querySelector('.radar-full')), ''`)
					waitFor(`document.querySelector('.radar-max') && Math.abs(document.querySelector('.radar-scope').getBoundingClientRect().width - 240) < 1`)
					waitFor(radarRuleHolds("sessions"))
					waitFor(`(() => { var f = document.querySelector('.radar-max'); return f.scrollHeight > f.clientHeight && getComputedStyle(f).overflowY === 'auto'; })()`)
					shoot("-full-scroll")
					return
				}
				// Existing filters and one display group live in the overlay, with no page-flow filter bar.
				waitFor(`document.querySelector('.radar-toolbar .radar-display-controls')`)
				waitFor(`document.querySelector('.radar-toolbar-toggle[aria-expanded=false]')`)
				waitFor(`document.querySelectorAll('.radar-item').length === ` + fmt.Sprint(live))
				waitFor(`document.querySelector('.radar-below') || document.querySelector('.radar-panel').getBoundingClientRect().height <= document.querySelector('.radar-scope').getBoundingClientRect().height + 1`)
				waitFor(`document.querySelector('.radar-items').open && document.querySelector('.radar-reading').open`)

				waitFor(radarRuleHolds("sessions"))
				shoot("-collapsed")
				driver := radarDriver{t: t, read: read, waitFor: waitFor, press: press}
				if size.name == "desk" || size.name == "phone" {
					// The readout counts the sessions by state, in its order; a count spotlights its state.
					driver.checkReadout([]string{"warn:1", "ok:3", "info:1", "idle:2", "done:1"}, "warn", "harbor-worker-3", "#ffb547", "harbor-worker-2", size.name == "desk", 4.5)
				}
				if size.name == "desk" {
					// The head stays at the top of the panel while it scrolls: at 1440x900 the panel beside the square scrolls.
					if scrolls := read(`(() => { const p = document.querySelector('.radar-panel'); window.__panelScrolls = p.scrollHeight > p.clientHeight + 40; if (window.__panelScrolls) p.scrollTop = 200; return String(window.__panelScrolls); })()`); scrolls != "true" {
						t.Fatal("the panel at 1440x900 does not scroll, so its head's stickiness is not tested")
					}
					waitFor(`(() => { const p = document.querySelector('.radar-panel'); return p.scrollTop > 0 && Math.abs(p.querySelector('.radar-panel-head').getBoundingClientRect().top - (p.getBoundingClientRect().top + p.clientTop)) <= 1; })()`)
					read(`document.querySelector('.radar-panel').scrollTop = 0, ''`)
				}
				if size.name == "wide" || size.name == "desk" || size.name == "phone" {
					// The bar's place never depends on the counts: it stays when the waiting session leaves the readout, and when it returns.
					// The place is the frame's layout and bar class, the square, and where the readout's first count and the controls stand.
					const place = `JSON.stringify([['radar-below', 'radar-beside', 'radar-drawer', 'radar-dock-over', 'radar-dock-top', 'radar-dock-side'].filter((c) => document.querySelector('.radar-frame').classList.contains(c)),
						['.radar-scope', '.radar-hud', '.radar-actions'].map((s) => { const r = document.querySelector(s).getBoundingClientRect(); return [r.x, r.y, s === '.radar-hud' ? 0 : r.width, s === '.radar-hud' ? 0 : r.height]; })])`
					before := read(place)
					t.Cleanup(func() { setState(store.StateWaitingForInput) })
					setState(store.StateIdle)
					waitFor(`!document.querySelector('.radar-hud-item[data-tone=warn]:not([hidden])') && document.querySelector('.radar-hud-item[data-tone=idle] .radar-hud-n').textContent === '3'`)
					if got := read(place); got != before {
						t.Errorf("the bar moved when a state disappeared: %s, then %s", before, got)
					}
					setState(store.StateWaitingForInput)
					waitFor(`!!document.querySelector('.radar-hud-item[data-tone=warn]:not([hidden])') && document.querySelector('.radar-hud-item[data-tone=idle] .radar-hud-n').textContent === '2'`)
					if got := read(place); got != before {
						t.Errorf("the bar moved when a state appeared: %s, then %s", before, got)
					}
				}
				if size.name == "desk" {
					// The frame lays out again when its top moves in the page: a block inserted above it makes the square smaller
					// by the block's height and removing it restores the square; so does a head above it that grows. No window resize
					// and no update come between, and scrolling alone prompts nothing.
					const side = `document.querySelector('.radar-scope').getBoundingClientRect().width`
					fit := read(`String(` + side + `)`)
					read(`(() => { const block = document.createElement('div'); block.id = 'refit-block'; block.style.height = '120px'; const list = document.querySelector('.session-list'); list.parentNode.insertBefore(block, list); return ''; })()`)
					waitFor(`Math.abs(` + side + ` - (` + fit + ` - 120)) < 1.5`)
					waitFor(radarRuleHolds("sessions"))
					read(`document.getElementById('refit-block').remove(); ''`)
					waitFor(`Math.abs(` + side + ` - ` + fit + `) < 1.5`)
					waitFor(radarRuleHolds("sessions"))
					read(`document.querySelector('.page-head').style.minHeight = (document.querySelector('.page-head').offsetHeight + 80) + 'px'; ''`)
					waitFor(`Math.abs(` + side + ` - (` + fit + ` - 80)) < 1.5`)
					waitFor(radarRuleHolds("sessions"))
					read(`document.querySelector('.page-head').style.minHeight = ''; ''`)
					waitFor(`Math.abs(` + side + ` - ` + fit + `) < 1.5`)
					waitFor(radarRuleHolds("sessions"))
					// Scrolling moves the frame in the window and not in the page: three rendered frames after it, the square is as it was.
					read(`window.scrollTo(0, 60); ''`)
					waitFor(`window.scrollY > 0`)
					if kept, err := chromedp.Run(ctx, evaluate[bool](`new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => requestAnimationFrame(() => resolve(Math.abs(`+side+` - `+fit+`) < 1.5)))))`, chromedp.EvalAwaitPromise)); err != nil || !kept {
						t.Errorf("scrolling laid the radar out again: %v, %v", kept, err)
					}
					read(`window.scrollTo(0, 0); ''`)
				}
				if size.mobile {
					read(`(() => { var b = document.querySelector('.radar-panel-toggle'); if (b.getAttribute('aria-expanded') === 'true') __browserClick(b); return ''; })()`)
				}
				shoot("-normal-panel-hidden")
				if size.mobile {
					read(`__browserClick(document.querySelector('.radar-panel-toggle')), ''`)
					waitFor(`(() => { var s = document.querySelector('.radar-scope').getBoundingClientRect(), p = document.querySelector('.radar-panel').getBoundingClientRect(); return p.top >= s.bottom && p.height > 0; })()`)
					shoot("-normal-panel-shown")
					read(`__browserClick(document.querySelector('.radar-panel-toggle')), ''`)
				}
				read(`__browserClick(document.querySelector('.radar-toolbar-toggle')), ''`)
				waitFor(`document.querySelector('.radar-toolbar-toggle[aria-expanded=true]')`)
				if got := read(`String(document.querySelectorAll('.radar-display-controls[aria-label="Radar display"]').length)`); got != "1" {
					t.Errorf("display groups = %s", got)
				}
				waitFor(`[...document.querySelectorAll('.radar-display-controls[aria-label="Radar display"] button')].every(b => (` + hitArea + `)(b).h >= (matchMedia('(pointer: coarse)').matches ? 44 : 32))`)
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
					  __browserClick(document.querySelector('[data-display=%s]'));
					  return '';
					})()`, step.name, step.on, step.name))
					waitFor(`window.__radarDrawing.samples >= 4 && window.__radarDrawing.stable >= 4`)
				}
				read(`window.__radarDrawing.stop(), ''`)
				waitFor(`(() => { var r = document.querySelector('.radar-toolbar-controls').getBoundingClientRect(); return r.left >= 0 && r.right <= innerWidth; })()`)
				shoot("")
				read(`__browserClick(document.querySelector('[data-display=sweep]')), __browserClick(document.querySelector('[data-display=titles]')), ''`)
				waitFor(`(() => { var on = getComputedStyle(document.querySelector('[data-display=details]')), off = getComputedStyle(document.querySelector('[data-display=titles]')); return on.color !== off.color && off.backgroundColor === 'rgba(0, 0, 0, 0)' && getComputedStyle(document.querySelector('[data-display=titles]'), '::before').content !== getComputedStyle(document.querySelector('[data-display=details]'), '::before').content; })()`)
				shoot("-display-off")
				read(`__browserClick(document.querySelector('[data-display=sweep]')), __browserClick(document.querySelector('[data-display=titles]')), ''`)

				// Full screen: the button fills the screen with the scope (the Fullscreen API, or the window where the
				// browser refuses it), the largest square that fits; the button again leaves it.
				read(`__browserClick(document.querySelector('.radar-full')), ''`)
				waitFor(`document.querySelector('.radar-frame').classList.contains('radar-max')`)
				waitFor(`(() => { var f = document.querySelector('.radar-frame'), s = document.querySelector('.radar-scope').getBoundingClientRect(); return Math.abs(s.width - parseFloat(f.style.getPropertyValue('--radar-size'))) < 3; })()`)
				if got := read(`document.querySelector('.radar-full').getAttribute('aria-label')`); got != "Exit full screen" {
					t.Errorf("the full-screen button says %q", got)
				}
				waitFor(`document.querySelector('.radar-toolbar-toggle').getAttribute('aria-expanded') === 'false'`)
				waitFor(radarRuleHolds("sessions"))
				waitFor("(" + barClearOfCircle + ").length === 0")
				waitFor("(" + radarControlSizes + ").length === 0")
				// A Below frame is as wide as the square, so its row and square may reach past a short window, which the frame scrolls.
				waitFor(`!document.querySelector('.radar-below') || (() => { var p = document.querySelector('.radar-panel'); return p.hidden || p.getBoundingClientRect().height >= 160; })()`)
				waitFor(`document.querySelector('.radar-scope').getBoundingClientRect().width >= 240`)
				shoot("-full-collapsed")
				read(`__browserClick(document.querySelector('.radar-toolbar-toggle')), ''`)
				waitFor(`document.querySelector('.radar-max .radar-display-controls') && document.querySelector('.radar-toolbar-toggle').getAttribute('aria-expanded') === 'true'`)
				shoot("-full-open")
				if size.mobile {
					read(`__browserClick(document.querySelector('.radar-panel-toggle')), ''`)
					waitFor(`document.querySelector('.radar-panel-toggle[aria-expanded=true]') && document.querySelector('.radar-panel').getBoundingClientRect().width > 200`)
					// Expanded controls may leave room for a drawer rather than a below-scope panel.
					waitFor(`(() => { var s = document.querySelector('.radar-scope').getBoundingClientRect(), p = document.querySelector('.radar-panel').getBoundingClientRect(); return p.height > 0 && (document.querySelector('.radar-below') ? p.top >= s.bottom && p.bottom <= innerHeight : !!document.querySelector('.radar-drawer')); })()`)
					waitFor(toolbarClearOfPanelHead)
					shoot("-full-panel")
					read(`__browserClick(document.querySelector('.radar-toolbar-toggle')), ''`)
					waitFor(`document.querySelector('.radar-toolbar-toggle[aria-expanded=false]')`)
					shoot("-full-panel-filters-closed")
					read(`__browserClick(document.querySelector('.radar-toolbar-toggle')), ''`)
					read(`__browserClick(document.querySelector('.radar-panel-toggle')), ''`)
				}

				// The same provider select filters both views and updates the caption.
				read(`(() => { var s = document.querySelector('.radar-toolbar [aria-label="All providers"]'); s.value = 'codex'; s.dispatchEvent(new Event('change')); return ''; })()`)
				waitFor(`document.querySelectorAll('.radar-scope [role=option]').length > 0 && document.querySelectorAll('.radar-scope [role=option]').length < ` + fmt.Sprint(live))
				waitFor(`document.querySelector('.radar-caption').textContent.includes(' of ` + fmt.Sprint(live) + ` shown')`)
				waitFor(`document.querySelector('.radar-panel-sub').textContent === document.querySelectorAll('.radar-scope [role=option]').length + ' of ` + fmt.Sprint(live) + ` shown' && !document.querySelector('.radar-panel-sub').hidden`)
				read(`(() => { var s = document.querySelector('.radar-toolbar [aria-label="All providers"]'); s.value = ''; s.dispatchEvent(new Event('change')); return ''; })()`)
				waitFor(`document.querySelectorAll('.radar-scope [role=option]').length === ` + fmt.Sprint(live) + ` && document.querySelector('.radar-panel-sub').hidden`)
				// A redraw of the page (here a state chip, as a refresh does) keeps the radar full screen.
				read(`__browserClick(document.querySelector('.chips .chip')), __browserClick(document.querySelector('.chips .chip.active')), ''`)
				waitFor(`document.querySelectorAll('.radar-scope [role=option]').length === ` + fmt.Sprint(live))
				if got := read(`String(document.querySelector('.radar-frame').classList.contains('radar-max') && document.querySelector('.radar-frame').isConnected && (document.fullscreenElement === null || document.fullscreenElement === document.querySelector('.radar-frame')))`); got != "true" {
					t.Error("a redraw of the page took the radar out of full screen")
				}
				read(`__browserClick(document.querySelector('.radar-full')), ''`)
				waitFor(`!document.querySelector('.radar-frame').classList.contains('radar-max') && document.querySelector('.radar-full').getAttribute('aria-label') === 'Full screen'`)

				waitFor(`document.querySelector('.radar-toolbar .radar-display-controls') && document.querySelector('.radar-toolbar .chips')`)
				// Fullscreen expansion is remembered on exit/re-entry and across a document reload.
				read(`__browserClick(document.querySelector('.radar-full')), ''`)
				waitFor(`document.querySelector('.radar-max .radar-toolbar-toggle[aria-expanded=true]')`)
				read(`document.querySelector('.radar-scope').focus(), ''`)
				press("t")
				waitFor(`document.querySelector('.radar-toolbar-toggle[aria-expanded=false]')`)
				read(`__browserClick(document.querySelector('.radar-full')), ''`)
				waitFor(`!document.querySelector('.radar-max')`)
				// Items and the key are open until the owner closes them; a closed one is remembered under its own key, and a wide panel
				// keeps Items open and stores nothing for it.
				wide := read(`String(!!document.querySelector('.radar-panel-wide'))`) == "true"
				read(`__browserClick(document.querySelector('[data-display=details]')), __browserClick(document.querySelector('.radar-reading > summary')), ''`)
				if !wide {
					read(`__browserClick(document.querySelector('.radar-items > summary')), ''`)
				}
				stored := `s.legendClosed === true && !('legend' in s) && !('items' in s) && ` + map[bool]string{true: `s.itemsClosed === false`, false: `s.itemsClosed === true`}[wide]
				waitFor(`(() => { const s = JSON.parse(localStorage.getItem('lab-ui-sessions-radar')); return ` + stored + `; })()`)
				if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/")); err != nil {
					t.Fatal(err)
				}
				waitFor(`document.querySelector('.radar-scope [role=option]')`)
				waitFor(`document.querySelector('.radar-toolbar-toggle[aria-expanded=true]') && document.querySelector('[data-display=details][aria-pressed=false]') && !document.querySelector('.radar-reading').open && (` + fmt.Sprint(wide) + ` ? document.querySelector('.radar-items').open : !document.querySelector('.radar-items').open)`)
				read(`__browserClick(document.querySelector('[data-display=details]')), __browserClick(document.querySelector('.radar-reading > summary')), ''`)
				if !wide {
					read(`__browserClick(document.querySelector('.radar-items > summary')), ''`)
				}
				waitFor(`JSON.parse(localStorage.getItem('lab-ui-sessions-radar')).legendClosed === false && (` + fmt.Sprint(wide) + ` || JSON.parse(localStorage.getItem('lab-ui-sessions-radar')).itemsClosed === false)`)

				read(`__browserClick(document.querySelector('.radar-full')), ''`)
				waitFor(`document.querySelector('.radar-max .radar-toolbar-toggle[aria-expanded=false]')`)
				read(`__browserClick(document.querySelector('.radar-full')), ''`)
				waitFor(`!document.querySelector('.radar-max')`)

				// The keyboard moves between the blips and shows each one's card; Enter opens the session.
				read(`document.querySelector('.radar-panel').open = true, document.querySelector('.radar-scope').focus(), ''`)
				press(kb.ArrowRight)
				waitFor(`document.querySelector('.radar-scope').getAttribute('aria-activedescendant') && !document.querySelector('.radar-card').classList.contains('hidden')`)
				active := read(`document.getElementById(document.querySelector('.radar-scope').getAttribute('aria-activedescendant')).textContent`)
				if got := read(`document.querySelector('.radar-card .rc-name').textContent`); !strings.HasPrefix(active, got) {
					t.Errorf("the card names %q, the option is %q", got, active)
				}
				// The card has the blip's glyph and the role beside the state; the meta line and the Role fact are gone.
				waitFor(`document.querySelector('.radar-card .rc-head canvas.radar-glyph') && document.querySelector('.radar-card .rc-role') && !document.querySelector('.radar-card .rc-meta') && ![...document.querySelectorAll('.radar-card dt')].some((d) => d.textContent === 'Role')`)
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
				stable, err := chromedp.Run(ctx, evaluate[bool](`new Promise(resolve => requestAnimationFrame(() => {
				  var a = document.querySelector('.radar-scope canvas').toDataURL();
				  requestAnimationFrame(() => requestAnimationFrame(() => resolve(document.querySelector('.radar-scope canvas').toDataURL() === a)));
				}))`, chromedp.EvalAwaitPromise))
				if err != nil || !stable {
					t.Errorf("reduced motion stability = %v, %v", stable, err)
				}
				// Needs attention comes last: pinning the waiting session's blip would keep it animating in the frames above.
				if size.name == "desk" || size.name == "phone" {
					driver.checkNeedsAttention(w, setState)
				}

				if size.name == "phone" {
					if err := chromedp.Do(ctx, chromedp.EmulateViewport(844, 390, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3))); err != nil {
						t.Fatal(err)
					}
					read(`__browserClick(document.querySelector('.radar-full')), ''`)
					waitFor(`document.querySelector('.radar-max.radar-beside')`)
					read(`(() => { var b = document.querySelector('.radar-panel-toggle'); if (b.getAttribute('aria-expanded') !== 'true') __browserClick(b); return ''; })()`)
					waitFor(`getComputedStyle(document.querySelector('.radar-panel')).position === 'static' && document.querySelector('.radar-panel').getBoundingClientRect().height > 0`)
					shoot("-landscape-panel")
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
// options and draws one frame, stays within 100 ms or twice an independent browser baseline under load, both when no
// blip moved (the places are kept) and when one did (the places are worked out again, from scratch).
// The sweep retains at least half the baseline frame rate, capped at the original 30 FPS requirement.
//
// The budgets are elapsed time, the one exception to the browser tests' rule against asserting it (console-api.md,
// "Tests of the UI"): they are enforced only with ATC_BROWSER_BUDGET=1, which the nightly soak sets, so a loaded
// runner fails no pull request. Without it the test still checks the thousand options, the kept and reworked places
// and the bounded panel, and records every timing.
func TestTheRadarDrawsAThousandBlips(t *testing.T) {
	budgets := os.Getenv("ATC_BROWSER_BUDGET") == "1"
	path := chromium(t)
	w := newWorld(t)
	cookie := w.signIn()
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox, chromedp.WindowSize(1440, 900))
	alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
	defer cancelAlloc()
	ctx, cancel := chromedp.NewContext(alloc)
	defer cancel()
	ctx, timeout := context.WithTimeout(ctx, time.Minute)
	defer timeout()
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
	// The scope's size follows its place on the page, so the radar goes in below a settled page: the Machines list,
	// not its loading placeholder, which is taller.
	if err := chromedp.Do(ctx, poll(`window.LabRadar && document.querySelector('main .page-head') && !document.querySelector('main .skeleton') && document.fonts.status === 'loaded'`)); err != nil {
		t.Fatal(err)
	}
	const sampleCount = 21
	type timing struct {
		Options, ReferenceOptions, ReferenceRows int
		Samples, Reference                       []float64
		Changed, ChangedReference                []float64
		Zoomed, ZoomedReference                  []float64
		Kept, PlacedEach, ZoomPlaced             bool
	}
	got, err := chromedp.Run(ctx, evaluate[timing](`(async function(){
        var tones = ['ok', 'warn', 'idle', 'info', 'done', 'faint'];
        var blips = [];
        for (var i = 0; i < 1000; i++) blips.push({ id: 'item-' + i, sector: 's' + (i % 8), r: (i % 97) / 97, tone: tones[i % tones.length],
            shape: 'circle', size: 2.6, label: 'item-' + i, sub: 'An item of the ledger', text: 'item ' + i, marks: i % 9 ? [] : ['#d97757'] });
        var sectors = []; for (var s = 0; s < 8; s++) sectors.push({ key: 's' + s, name: 'label ' + s });
        var r = LabRadar.scope({ label: 'Load' });
        document.querySelector('main').appendChild(r.node);
        window.__radar = r;
        // No radar code or UI helpers: an algorithm regression cannot slow its own reference.
        var ref = document.createElement('div');
        ref.style.cssText = 'position:fixed;left:0;top:0;visibility:hidden;width:600px;height:600px';
        ref.setAttribute('aria-hidden', 'true');
        document.querySelector('main').appendChild(ref);
        var canvas = document.createElement('canvas'); canvas.width = canvas.height = 600;
        ref.appendChild(canvas); var pen = canvas.getContext('2d');
        var rows = document.createElement('div'); ref.appendChild(rows);
        function reference() {
            rows.replaceChildren();
            for (var i = 0; i < 1000; i++) {
                var option = document.createElement('div');
                option.className = 'sr-only'; option.setAttribute('role', 'option'); option.textContent = 'item ' + i;
                rows.appendChild(option);
                var row = document.createElement('button'); row.type = 'button'; row.setAttribute('aria-pressed', 'false');
                for (var part = 0; part < 3; part++) {
                    var text = document.createElement('span'); text.textContent = 'item ' + i; row.appendChild(text);
                }
                rows.appendChild(row);
            }
            pen.clearRect(0, 0, 600, 600);
            for (var i = 0; i < 1000; i++) {
                pen.beginPath(); pen.arc(i % 600, (i * 7) % 600, 2.6, 0, Math.PI * 2); pen.fill();
            }
            rows.getBoundingClientRect();
        }
        function frame() { return new Promise(resolve => requestAnimationFrame(resolve)); }
        function radar() { r.update(blips, sectors, ''); }
        function measure(update) { var start = performance.now(); update(); return performance.now() - start; }
        for (var warm = 0; warm < 3; warm++) { await frame(); radar(); reference(); }
        var samples = [], references = [], placed = r.placements();
        for (var n = 0; n < `+strconv.Itoa(sampleCount)+`; n++) {
            await frame();
            // Alternate ordering to avoid consistently charging GC to either workload.
            if (n % 2) { references.push(measure(reference)); samples.push(measure(radar)); }
            else { samples.push(measure(radar)); references.push(measure(reference)); }
        }
        // Identical updates keep the places; an update that moves one blip works them all out again.
        var kept = r.placements() === placed, placedEach = true, changed = [], changedReferences = [];
        for (var c = 0; c < `+strconv.Itoa(sampleCount)+`; c++) {
            await frame();
            var moved = blips[(c * 37) % blips.length], before = r.placements();
            moved.r = (moved.r + 0.37) % 1;
            if (c % 2) { changedReferences.push(measure(reference)); changed.push(measure(radar)); }
            else { changed.push(measure(radar)); changedReferences.push(measure(reference)); }
            if (r.placements() !== before + 1) placedEach = false;
        }
        // Zooming in a step at a time to 4x and fitting again works the places out for the zoom's screen scale (G51).
        var zoomed = [], zoomedReferences = [], scopeEl = r.node.querySelector('.radar-scope'), zoomPlaced = false;
        function zoomKey(k) { return function () { scopeEl.dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true })); }; }
        for (var zc = 0; zc < `+strconv.Itoa(sampleCount)+`; zc++) {
            await frame();
            var step = zoomKey(zc % 5 === 4 ? '0' : '+'), placedBefore = r.placements();
            if (zc % 2) { zoomedReferences.push(measure(reference)); zoomed.push(measure(step)); }
            else { zoomed.push(measure(step)); zoomedReferences.push(measure(reference)); }
            if (r.placements() > placedBefore) zoomPlaced = true;
        }
        var result = { Samples: samples, Reference: references, Changed: changed, ChangedReference: changedReferences, Kept: kept, PlacedEach: placedEach,
            Zoomed: zoomed, ZoomedReference: zoomedReferences, ZoomPlaced: zoomPlaced,
            Options: r.node.querySelectorAll('[role=option]').length,
            ReferenceOptions: rows.querySelectorAll('[role=option]').length,
            ReferenceRows: rows.querySelectorAll('button').length };
        ref.remove();
        return result;
    })()`, chromedp.EvalAwaitPromise))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Samples) != sampleCount || len(got.Reference) != sampleCount || len(got.Changed) != sampleCount || len(got.ChangedReference) != sampleCount || len(got.Zoomed) != sampleCount || len(got.ZoomedReference) != sampleCount || got.ReferenceOptions != 1000 || got.ReferenceRows != 1000 {
		t.Fatalf("incomplete performance samples: %+v", got)
	}
	if !got.Kept || !got.PlacedEach {
		t.Errorf("identical updates keep the places (%v), and each update that moves a blip works them out once (%v)", got.Kept, got.PlacedEach)
	}
	median := func(values []float64) float64 {
		sorted := slices.Clone(values)
		slices.Sort(sorted)
		return sorted[len(sorted)/2]
	}
	for i, sample := range got.Samples {
		if sample <= 0 || got.Reference[i] <= 0 || got.Changed[i] <= 0 || got.ChangedReference[i] <= 0 {
			t.Fatalf("invalid timing pair: %v / %v, %v / %v", sample, got.Reference[i], got.Changed[i], got.ChangedReference[i])
		}
	}
	// Aggregate before division: a fast/noisy reference sample must not dominate the ratio.
	budget := max(100.0, 2*median(got.Reference))
	ratio := median(got.Samples) / budget
	t.Logf("1,000-blip update: median %.1f milliseconds, maximum %.1f milliseconds, samples %v; reference %v; budget %.1f milliseconds, ratio %.3f", median(got.Samples), slices.Max(got.Samples), got.Samples, got.Reference, budget, ratio)
	bounded, err := chromedp.Run(ctx, evaluate[bool](`(() => {
	  var panel = document.querySelector('.radar-panel');
	  panel.open = true; document.querySelector('.radar-items').open = true;
	  return panel.getBoundingClientRect().height <= document.querySelector('.radar-scope').getBoundingClientRect().height + 1 && panel.scrollHeight > panel.clientHeight;
	})()`))
	if err != nil || !bounded {
		t.Errorf("a thousand Items stay inside the scrolling panel: %v, %v", bounded, err)
	}

	if got.Options != 1000 {
		t.Errorf("1,000 blips: %d options, want 1000", got.Options)
	}
	if budgets && ratio > 1 {
		t.Errorf("1,000 blips: budget ratio %.3f, want at most 1", ratio)
	}
	changedBudget := max(100.0, 2*median(got.ChangedReference))
	changedRatio := median(got.Changed) / changedBudget
	t.Logf("1,000-blip update with one blip moved, placed from scratch: median %.1f milliseconds, maximum %.1f milliseconds, samples %v; reference %v; budget %.1f milliseconds, ratio %.3f", median(got.Changed), slices.Max(got.Changed), got.Changed, got.ChangedReference, changedBudget, changedRatio)
	if budgets && changedRatio > 1 {
		t.Errorf("1,000 blips with one moved: budget ratio %.3f, want at most 1", changedRatio)
	}
	if !got.ZoomPlaced {
		t.Errorf("zooming a thousand blips works their places out for the zoom (G51)")
	}
	zoomedBudget := max(100.0, 2*median(got.ZoomedReference))
	zoomedRatio := median(got.Zoomed) / zoomedBudget
	t.Logf("1,000-blip zoom step, placed for the zoom: median %.1f milliseconds, maximum %.1f milliseconds, samples %v; reference %v; budget %.1f milliseconds, ratio %.3f", median(got.Zoomed), slices.Max(got.Zoomed), got.Zoomed, got.ZoomedReference, zoomedBudget, zoomedRatio)
	if budgets && zoomedRatio > 1 {
		t.Errorf("1,000 blips zooming: budget ratio %.3f, want at most 1", zoomedRatio)
	}
	frameRate := func() float64 {
		rate, err := chromedp.Run(ctx, evaluate[float64](`(async function () {
            function frame() { return new Promise(resolve => requestAnimationFrame(resolve)); }
            for (var warm = 0; warm < 3; warm++) await frame();
            var start = await frame(), last;
            for (var n = 0; n < 30; n++) last = await frame();
            return 30000 / (last - start);
        })()`, chromedp.EvalAwaitPromise))
		if err != nil {
			t.Fatal(err)
		}
		return rate
	}
	var baseline, sweep []float64
	for range 3 {
		if err := chromedp.Do(ctx, media("reduce")); err != nil {
			t.Fatal(err)
		}
		baseline = append(baseline, frameRate())
		if err := chromedp.Do(ctx, media("no-preference")); err != nil {
			t.Fatal(err)
		}
		sweep = append(sweep, frameRate())
	}
	baselineMedian, sweepMedian := median(baseline), median(sweep)
	minimum := min(30.0, baselineMedian/2)
	t.Logf("frames per second: baseline %v (median %.1f), sweep %v (median %.1f), minimum %.1f", baseline, baselineMedian, sweep, sweepMedian, minimum)
	if baselineMedian <= 0 {
		t.Errorf("no frames rendered: baseline %v", baseline)
	}
	if budgets && sweepMedian < minimum {
		t.Errorf("sweep %.1f frames/s, want at least %.1f (baseline %.1f)", sweepMedian, minimum, baselineMedian)
	}
	if !budgets {
		t.Log("budgets recorded, not enforced: ATC_BROWSER_BUDGET=1 enforces them, as the nightly soak does")
	}
}

// checkNeedsAttention checks the Sessions radar's Needs attention: the owner's rows first, as the console counts them, then the one
// session that waits for input, which keeps its row (and the owner's rows theirs) while its state changes; the banners the owner's
// rows take the place of show only in List view; and the attention control says how many rows wait while they are off screen. The
// panel is shown.
func (d radarDriver) checkNeedsAttention(w *world, setState func(string)) {
	t, read, waitFor := d.t, d.read, d.waitFor
	t.Helper()
	read(`(() => { const b = document.querySelector('.radar-panel-toggle'); if (b.getAttribute('aria-expanded') !== 'true') __browserClick(b); return ''; })()`)
	waitFor(`document.querySelector('.radar-panel-toggle[aria-expanded=true]') && !document.querySelector('.radar-panel').hidden`)
	read(`window.__ownerWant = null; Promise.all([LabAPI.inbox(1), LabAPI.approvals('pending'), LabAPI.requests({limit: 1})]).then((r) => { window.__ownerWant = {awaiting: r[0].awaiting || 0, approvals: (r[1].approvals || []).length, requests: r[2].at_owner || 0, rows: LabRadar.inboxRows(r[0].awaiting || 0, (r[1].approvals || []).length, r[2].at_owner || 0)}; }); ''`)
	waitFor(`window.__ownerWant !== null`)
	if got := read(`String(window.__ownerWant.rows.length)`); got == "0" {
		t.Fatalf("the world has no message or launch waiting for the owner: %s", read(`JSON.stringify(window.__ownerWant)`))
	}
	// The owner's rows are the first children of Needs attention, with the console's counts and the links of the banners.
	waitFor(`(() => { const rows = [...document.querySelectorAll('.radar-attention-owner')], want = window.__ownerWant.rows, list = document.querySelector('.radar-attention');
		return rows.length === want.length && rows.every((r, i) => r === list.children[i] && r.getAttribute('href') === want[i].href && r.querySelector('.radar-attention-name').textContent === want[i].text); })()`)
	// The next row is the waiting session's: its glyph, its handle and its reason, and it is the only blip row.
	waitFor(`(() => { const rows = [...document.querySelectorAll('.radar-attention button.radar-attention-item')]; if (rows.length !== 1) return false;
		const r = rows[0]; return r === document.querySelector('.radar-attention').children[window.__ownerWant.rows.length] && r.querySelector('.radar-attention-name').textContent === 'harbor-worker-3' &&
		!!r.querySelector('canvas.radar-glyph') && r.querySelector('.radar-attention-reason').textContent === 'Waiting for input'; })()`)
	// Pressing it selects the session: the scope names its option, the card shows, and the row is pressed.
	read(`__browserClick(document.querySelector('.radar-attention button.radar-attention-item')), ''`)
	waitFor(`(() => { const o = document.getElementById(document.querySelector('.radar-scope').getAttribute('aria-activedescendant') || 'none'), r = document.querySelector('.radar-attention button.radar-attention-item');
		return !!o && o.textContent.startsWith('harbor-worker-3') && !document.querySelector('.radar-card').classList.contains('hidden') && r.getAttribute('aria-pressed') === 'true'; })()`)
	// The owner's rows keep their nodes while the waiting session's row comes and goes.
	read(`window.__owner = document.querySelector('.radar-attention-owner'), window.__ownerName = window.__owner.querySelector('.radar-attention-name'), ''`)
	setState(store.StateIdle)
	waitFor(`!document.querySelector('.radar-attention button.radar-attention-item') && !document.querySelector('.radar-attention-empty') && document.querySelector('.radar-attention-owner') === window.__owner`)
	setState(store.StateWaitingForInput)
	waitFor(`!!document.querySelector('.radar-attention button.radar-attention-item') && document.querySelector('.radar-attention-owner') === window.__owner && window.__owner.querySelector('.radar-attention-name') === window.__ownerName`)
	// The banners are the same rows: not rendered while the radar shows, rendered in List view with the same text and a full stop.
	banners := `[...document.querySelectorAll('.session-notices .banner')]`
	waitFor(banners + `.length === window.__ownerWant.rows.length && ` + banners + `.every((b) => b.getClientRects().length === 0)`)
	read(`window.__navBadge = (document.querySelector('a[href="#/inbox"] .nav-badge') || {textContent: ''}).textContent, ''`)
	read(`__browserClick(document.querySelector('.view-toggle [data-view=list]')), ''`)
	waitFor(`!document.querySelector('.radar-scope') && ` + banners + `.length === window.__ownerWant.rows.length && ` + banners + `.every((b, i) => b.getClientRects().length > 0 && b.textContent === window.__ownerWant.rows[i].text + '.')`)
	read(`__browserClick(document.querySelector('.view-toggle [data-view=radar]')), ''`)
	waitFor(`document.querySelector('.radar-scope [role=option]') && ` + banners + `.every((b) => b.getClientRects().length === 0)`)
	if got := read(`(document.querySelector('a[href="#/inbox"] .nav-badge') || {textContent: ''}).textContent`); got != read(`window.__navBadge`) {
		t.Errorf("the navigation's Inbox badge changed from %q to %q", read(`window.__navBadge`), got)
	}
	// The attention count, the readout's first, names the rows of Needs attention in place: in the readout's own style with the
	// first row on screen, in amber while they are off screen; Details stays "Details".
	read(`document.querySelector('.radar-attention > .radar-attention-item').scrollIntoView({block: 'center'}), ''`)
	waitFor(attentionControlIs("shown") + ` && document.querySelector('.radar-panel-toggle').getAttribute('aria-label') === 'Details'`)
	read(`window.__details = document.querySelector('.radar-panel-toggle'), window.__attn = document.querySelector('.radar-attention-toggle'), window.__attnCount = window.__attn.firstChild, __browserClick(window.__details), ''`)
	waitFor(`document.querySelector('.radar-panel').hidden && document.querySelector('.radar-attention-toggle') === window.__attn && ` + attentionControlIs("waiting") + ` &&
		window.__details.getAttribute('aria-label') === 'Details' && window.__details.getAttribute('aria-expanded') === 'false'`)
	// A hidden panel takes no room in any layout: it does not display and has no height, and a Below frame holds only the bar and the square.
	waitFor(`(() => { const p = document.querySelector('.radar-panel'), f = document.querySelector('.radar-frame'), s = document.querySelector('.radar-stage');
		if (!p.hidden || getComputedStyle(p).display !== 'none' || p.getBoundingClientRect().height !== 0) return false;
		return !f.classList.contains('radar-below') || Math.abs(f.getBoundingClientRect().bottom - s.getBoundingClientRect().bottom) <= 1; })()`)
	// A change of the inbox's count updates it in place: the control and its count are the same nodes.
	read(`window.__before = window.__attn.textContent, ''`)
	setState(store.StateIdle)
	waitFor(`document.querySelector('.radar-attention-toggle') === window.__attn && window.__attn.firstChild === window.__attnCount && window.__attn.textContent !== window.__before && ` + attentionControlIs("waiting"))
	setState(store.StateWaitingForInput)
	waitFor(`window.__attn.textContent === window.__before && document.querySelector('.radar-attention-toggle') === window.__attn && document.querySelector('.radar-panel-toggle') === window.__details`)
	// Pressing it shows the panel and its first row, with the focus there, and keeps its count in the controls' own style.
	read(`__browserClick(window.__attn), ''`)
	waitFor(`!document.querySelector('.radar-panel').hidden && getComputedStyle(document.querySelector('.radar-panel')).display !== 'none' && ` + attentionControlIs("shown") + ` && window.__details.getAttribute('aria-label') === 'Details' &&
		window.__details.getAttribute('aria-expanded') === 'true' && document.activeElement === document.querySelector('.radar-attention > .radar-attention-item')`)
	// A request the owner has not answered adds to the count of the requests row: it keeps its node and its text node and says so.
	read(`window.__inbox = document.querySelector('.radar-attention-owner[data-owner=requests]'), window.__inboxName = window.__inbox.querySelector('.radar-attention-name'), window.__inboxText = window.__inboxName.textContent, ''`)
	live, err := w.st.ListSessions(t.Context(), store.SessionFilter{Live: true})
	if err != nil || len(live) == 0 {
		t.Fatalf("the live sessions = %v, %v", live, err)
	}
	if _, err := w.st.CreateRequest(t.Context(), store.NewRequest{ID: w.st.NewID(), AskerLaneID: live[0].LaneID, AskerGeneration: live[0].Generation,
		Kind: protocol.RequestApproval, Question: "Does the example look right?", Options: []string{"Yes", "No"}, ExpiresAt: w.st.Now().Add(time.Hour).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	waitFor(`(() => { const n = document.querySelector('.radar-attention-owner[data-owner=requests]'); return n === window.__inbox && n.querySelector('.radar-attention-name') === window.__inboxName && window.__inboxName.textContent !== window.__inboxText && /^[0-9]+ requests wait for your answer$/.test(window.__inboxName.textContent); })()`)
}
