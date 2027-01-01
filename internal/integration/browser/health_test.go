//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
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
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/bkuberek/codeatc/internal/console/logins"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

const gib = 1 << 30

// gibibytes is n GiB in bytes.
func gibibytes(n float64) int64 { return int64(n * gib) }

// healthReport is a healthy Linux machine's report, as atcd sends it: 16 cores, 64 GiB with 38.4 GiB available, swap
// a little used, pressures, 12 days up, a home volume 81% free, both provider CLIs signed in (their cards on the
// Subscriptions panel) and three agent sessions. tweak changes it.
func healthReport(tweak func(*protocol.ResourceReport)) protocol.ResourceReport {
	r := protocol.ResourceReport{
		IntervalMs: 10000,
		Machine: protocol.MachineReport{
			Cores: 16,
			MachineLoad: protocol.MachineLoad{
				Load1: 2.4, Load5: 1.9, Load15: 1.5, MemoryTotalBytes: 64 * gib, MemoryAvailableBytes: gibibytes(38.4),
				MemoryPressure: protocol.PressureNormal, MemoryPressureSomeAvg10: new(0.0),
			},
			MachineReadings: protocol.MachineReadings{
				CPUUsedPct: new(18.4), SwapTotalBytes: new(int64(8 * gib)), SwapUsedBytes: new(int64(gib / 4)),
				MemoryPressureSomeAvg60: new(0.1), CPUPressureSomeAvg10: new(2.1), CPUPressureSomeAvg60: new(1.8),
				IOPressureSomeAvg10: new(0.4), IOPressureSomeAvg60: new(0.6), UptimeMs: new(int64(12 * 24 * time.Hour / time.Millisecond)),
			},
			Volumes: []protocol.Volume{{Path: "/home/user", Roles: []string{protocol.VolumeRoleHome, protocol.VolumeRoleWorktrees},
				FreeBytes: 812_000_000_000, TotalBytes: 1_000_000_000_000}},
		},
		Providers: []protocol.ProviderInfo{
			{Provider: protocol.ProviderClaude, Present: true, Version: "2.1.353", SignIn: protocol.SignedIn, CheckedAgeMs: new(int64(90_000))},
			{Provider: protocol.ProviderCodex, Present: true, Version: "0.172.0", SignIn: protocol.SignedIn, CheckedAgeMs: new(int64(90_000))},
		},
		SessionsRunning: 3,
		Capacity:        protocol.Capacity{Available: true, Reasons: []string{}},
	}
	if tweak != nil {
		tweak(&r)
	}
	return r
}

// seedHealth gives each machine an hour of ring, one heartbeat a minute with the load and CPU varying, and then keeps
// its final report fresh with a heartbeat every 5 seconds until the test ends, so no machine turns unknown while the
// subtests run.
func (w *statsWorld) seedHealth(machines map[string]store.Machine, finals map[string]protocol.ResourceReport) {
	t := w.t
	beat := func(name string, report protocol.ResourceReport, ageMs int64) error {
		raw, err := json.Marshal(report)
		if err != nil {
			return err
		}
		_, err = w.st.RecordHeartbeat(context.Background(), machines[name].ID, store.Heartbeat{Epoch: machines[name].Epoch, Report: raw, ReportAgeMs: ageMs})
		return err
	}
	for name, final := range finals {
		for age := 59; age >= 0; age-- {
			x := float64(age) / 8
			report := final
			report.Machine.Load1 = final.Machine.Load1 * (1 + 0.3*math.Sin(x))
			report.Machine.CPUUsedPct = new(math.Max(2, 10+12*math.Sin(x/2)+8*math.Cos(x)))
			report.SessionsRunning = 2 + age%3
			if err := beat(name, report, int64(age)*60_000); err != nil {
				t.Fatal(err)
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				for name, final := range finals {
					if err := beat(name, final, 0); err != nil && ctx.Err() == nil {
						t.Errorf("keeper heartbeat of %s: %v", name, err)
					}
				}
			}
		}
	}()
	t.Cleanup(func() { cancel(); wg.Wait() })
}

// ringRequests counts the requests of machine id's resource ring since mark.
func (w *statsWorld) ringRequests(mark int, id string) int {
	n := 0
	for _, s := range w.rec.since(mark) {
		if s.Path == "/v1/stats/machines/"+id+"/resources" {
			n++
		}
	}
	return n
}

// machineRequests counts the reads of machine id's view since mark.
func (w *statsWorld) machineRequests(mark int, id string) int {
	n := 0
	for _, s := range w.rec.since(mark) {
		if s.Method == "GET" && s.Path == "/v1/machines/"+id {
			n++
		}
	}
	return n
}

// TestTheMachineHealthInABrowser proves the Health panel and the Machines list's health (console-api.md, "Health in
// the UI") at a desk's and a phone's size in both schemes, and that beta's page keeps the Health panel first, then
// Details, then the Subscriptions panel (console-api.md, "Subscriptions in the UI"). With ATC_BROWSER_SHOTS set it
// keeps a screenshot of each, the machine's whole page among them.
func TestTheMachineHealthInABrowser(t *testing.T) {
	path := chromium(t)
	w := newMetricsWorld(t, logins.New())
	alpha, beta, gamma := w.machineNamed("alpha"), w.machineNamed("beta"), w.machineNamed("gamma")
	w.seedAccounts(beta)
	w.seedHealth(map[string]store.Machine{"alpha": alpha, "beta": beta, "gamma": gamma}, map[string]protocol.ResourceReport{
		"alpha": healthReport(nil),
		"beta": healthReport(func(r *protocol.ResourceReport) {
			r.Machine.Cores = 12
			r.Machine.Load5 = 21.84
			r.Machine.Volumes = append(r.Machine.Volumes, protocol.Volume{Path: "/srv/src/example-repo", Roles: []string{protocol.VolumeRoleProjects},
				FreeBytes: 2_400_000_000_000, TotalBytes: 4_000_000_000_000})
		}),
		"gamma": healthReport(func(r *protocol.ResourceReport) {
			r.Machine.MemoryAvailableBytes = gibibytes(0.079 * 64)
			r.Machine.Volumes[0].FreeBytes = 40_000_000_000
		}),
	})
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cookie := w.signIn()
	for _, size := range []struct {
		name          string
		width, height int64
		mobile        bool
	}{{"desk", 1440, 1000, false}, {"phone", 390, 844, true}} {
		for _, scheme := range []string{"light", "dark"} {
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
					if e, ok := ev.(*runtime.EventExceptionThrown); ok {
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
					if shots == "" {
						return
					}
					read(`window.scrollTo(0, 0), 'ok'`)
					waitFor(`window.scrollY === 0`)
					// The tab bar is fixed to the bottom of the viewport, so a capture of the whole page would draw it over
					// the middle of the page: it is hidden for the shot, once its fade has ended.
					tabbar := func(v string) {
						read(`document.querySelectorAll('.tabbar').forEach(function (e) { e.style.visibility = '` + v + `'; }), 'ok'`)
					}
					tabbar("hidden")
					waitFor(`[].every.call(document.querySelectorAll('.tabbar'), function (e) { return getComputedStyle(e).visibility === 'hidden'; })`)
					png, err := chromedp.Run(ctx, chromedp.FullScreenshot(90))
					tabbar("")
					if err == nil {
						err = os.WriteFile(filepath.Join(shots, fmt.Sprintf("health-%s-%s-%s.png", name, size.name, scheme)), png, 0o644)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				noSideways := func(page string) {
					t.Helper()
					if read(`String(document.scrollingElement.scrollWidth <= document.scrollingElement.clientWidth + 1)`) != "true" {
						t.Errorf("%s scrolls sideways at %s", page, size.name)
					}
				}
				viewport := chromedp.EmulateViewport(size.width, size.height)
				if size.mobile {
					viewport = chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile, chromedp.EmulateScale(2))
				}
				httpOnly := true
				if err := chromedp.Do(ctx, viewport, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					if _, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
						Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}}}); err != nil {
						return err
					}
					_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
						Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
					return err
				}), chromedp.Navigate(w.base+"/#/machines")); err != nil {
					t.Fatal(err)
				}

				// The Machines list: each machine's status and meters, and the reasons of a status a press away.
				waitFor(`document.querySelectorAll('table.machine-rows .machine-status').length === 3 && document.querySelectorAll('table.machine-rows .meter-cell[data-metric="cpu"]').length === 3`)
				type row struct {
					Status string `json:"status"`
					Meters string `json:"meters"`
					Load   string `json:"load"`
					Marked string `json:"marked"`
				}
				rowsJSON := read(`JSON.stringify(Object.fromEntries([].map.call(document.querySelectorAll('table.machine-rows tbody tr'), function (tr) {
					var load = tr.querySelector('.load-tag');
					return [tr.querySelector('td.main a').textContent, {
						status: tr.querySelector('.machine-status .status-word').textContent,
						meters: [].map.call(tr.querySelectorAll('.meter-cell[data-metric]'), function (c) { return c.dataset.metric + ' ' + c.querySelector('.meter-num').textContent; }).join(' · '),
						load: load ? ((/mark-(\w+)/.exec(load.className) || [])[1] || 'plain') + ' ' + load.querySelector('[aria-hidden]').textContent : '',
						marked: [].map.call(tr.querySelectorAll('.meter-num.mark-warning, .meter-num.mark-critical'), function (p) { return p.parentNode.dataset.metric + ':' + p.className.replace(/.*mark-/, ''); }).join(',')
					}];
				})))`)
				var rows map[string]row
				if err := json.Unmarshal([]byte(rowsJSON), &rows); err != nil {
					t.Fatal(err)
				}
				if got := rows["alpha"]; got.Status != "healthy" || got.Meters != "cpu 18% · memory 40% · disk 19%" || got.Load != "ok 0.2× ok" || got.Marked != "" {
					t.Errorf("alpha's row = %+v", got)
				}
				if got := rows["beta"]; got.Status != "warning" || got.Load != "critical 1.8× overloaded" || got.Marked != "" {
					t.Errorf("beta's row = %+v", got)
				}
				if got := rows["gamma"]; got.Status != "critical" || got.Marked != "memory:warning,disk:critical" {
					t.Errorf("gamma's row = %+v", got)
				}
				if err := chromedp.Do(ctx, clickButton(`table.machine-rows tbody tr:nth-child(3) .machine-status`)); err != nil {
					t.Fatal(err)
				}
				waitFor(`document.querySelector('.status-pop:popover-open')`)
				notes := read(`document.querySelector('.status-pop').textContent`)
				disk, mem := strings.Index(notes, "Disk 4.0% free at /home/user"), strings.Index(notes, "Memory available 7.9%")
				if disk < 0 || mem < 0 || disk > mem {
					t.Errorf("gamma's notes = %q", notes)
				}
				if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Escape)); err != nil {
					t.Fatal(err)
				}
				waitFor(`!document.querySelector('.status-pop:popover-open')`)
				noSideways("the Machines list")
				shoot("machines")

				// beta's page.
				mark := w.rec.count()
				if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/machines/"+beta.ID)); err != nil {
					t.Fatal(err)
				}
				waitFor(`document.querySelector('.health-panel .health-charts .chart canvas, .health-panel .health-charts .chart .uplot')`)
				waitFor(`document.querySelector('.stats-panel .stat-value') && !/^…$/.test(document.querySelector('.stats-panel .stat-value').textContent)`)
				waitFor(`document.querySelectorAll('.accounts-panel .account-card[data-provider]').length === 2`)
				if read(`String(document.querySelector('.panel') === document.querySelector('.health-panel'))`) != "true" {
					t.Error("the Health panel is not the first panel of the page")
				}
				const pageOrder = `[].filter.call(document.querySelectorAll('section.panel'), function (p) { return !p.parentElement.closest('.panel'); })
					.slice(0, 3).map(function (p) { return p.classList.contains('health-panel') ? 'Health' : p.querySelector('h2').textContent; }).join('|')`
				if got := read(pageOrder); got != "Health|Details|Subscriptions" {
					t.Errorf("the page opens with %q, want Health|Details|Subscriptions", got)
				}
				if got := read(`document.querySelector('.health-head .badge').textContent`); got != "warning" {
					t.Errorf("the panel's badge = %q", got)
				}
				if got := read(`String(document.querySelectorAll('.health-reason').length) + ' ' + document.querySelector('.health-reason').textContent`); !strings.HasPrefix(got, "1 ") || !strings.Contains(got, "per core over 5 minutes") {
					t.Errorf("the reasons = %q", got)
				}
				if got := read(`[].map.call(document.querySelectorAll('.health-tiles .stat.marked-warning, .health-tiles .stat.marked-critical'), function (s) { return s.dataset.tile + ':' + s.className.replace(/.*marked-/, ''); }).join(',')`); got != "load:warning" {
					t.Errorf("the marked tiles = %q, want load:warning", got)
				}
				if got := read(`String([].filter.call(document.querySelectorAll('.health-tiles .stat-label'), function (l) { return l.textContent.indexOf('Disk') === 0; }).length)`); got != "2" {
					t.Errorf("%s Disk tiles, want 2", got)
				}
				titles := read(`[].map.call(document.querySelectorAll('.health-charts .chart-title'), function (c) { return c.textContent; }).join('|')`)
				for _, want := range []string{"CPU", "Load", "Memory available", "Pressure", "Sessions running"} {
					if !slices.Contains(strings.Split(titles, "|"), want) {
						t.Errorf("no %q chart; the charts are %q", want, titles)
					}
				}
				if got := read(`[].map.call(document.querySelectorAll('.stats-panel .stat-label'), function (l) { return l.textContent; }).filter(function (l) { return l === 'Load' || l === 'Memory available'; }).join(',')`); got != "" {
					t.Errorf("the Stats panel has the tiles %q", got)
				}
				if got := w.ringRequests(mark, beta.ID); got != 1 {
					t.Errorf("%d ring requests after the page opened, want 1", got)
				}
				noSideways("beta's page")

				// The page's own refresh updates the panel in place and reads no ring: a machine event makes the page
				// read the machine again, and the panel and its charts stay the same nodes.
				read(`window.__panel = document.querySelector('.health-panel'), window.__chart = document.querySelector('.health-charts .chart'), 'ok'`)
				refreshed := w.rec.count()
				if _, err := w.st.AppendEvent(t.Context(), store.NewEvent{Type: "machine.updated", Actor: store.SystemActor,
					Subject: store.Subject{Kind: store.SubjectMachine, ID: beta.ID}}); err != nil {
					t.Fatal(err)
				}
				deadline := time.Now().Add(30 * time.Second)
				for w.machineRequests(refreshed, beta.ID) == 0 {
					if time.Now().After(deadline) {
						t.Fatal("the page did not refresh after a machine event")
					}
					time.Sleep(100 * time.Millisecond)
				}
				waitFor(`document.querySelector('.health-panel') === window.__panel && document.querySelector('.health-charts .chart') === window.__chart`)
				waitFor(`document.querySelectorAll('.accounts-panel .account-card[data-provider]').length === 2`)
				if got := read(pageOrder); got != "Health|Details|Subscriptions" {
					t.Errorf("after a refresh the page opens with %q, want Health|Details|Subscriptions", got)
				}
				if got := w.ringRequests(mark, beta.ID); got != 1 {
					t.Errorf("%d ring requests after a refresh, want 1", got)
				}
				shoot("machine")

				if shots != "" {
					hide := func(v string) {
						read(`document.querySelectorAll('.topbar, .nav, .tabbar').forEach(function (e) { e.style.visibility = '` + v + `'; }), 'ok'`)
					}
					hide("hidden")
					// The tab bar fades its visibility over a moment: the shot waits for it to be gone.
					waitFor(`[].every.call(document.querySelectorAll('.topbar, .nav, .tabbar'), function (e) { return getComputedStyle(e).visibility === 'hidden'; })`)
					png, err := chromedp.Run(ctx, chromedp.Screenshot(chromedp.CSS(".health-panel")))
					if err == nil {
						err = os.WriteFile(filepath.Join(shots, fmt.Sprintf("health-panel-%s-%s.png", size.name, scheme)), png, 0o644)
					}
					hide("")
					if err != nil {
						t.Fatal(err)
					}
				}
				mu.Lock()
				defer mu.Unlock()
				if len(errs) > 0 {
					t.Errorf("errors in the page: %q", errs)
				}
			})
		}
	}
}
