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
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/version"
)

// enrol registers a machine with its system and atcd, as atcd's join and session open would. It is not heard from
// until something beats for it, so it stays unreachable until then.
func (w *statsWorld) enrol(name, os, arch, atcd string) store.Machine {
	t, ctx := w.t, w.t.Context()
	grant, err := w.st.CreateJoinGrant(ctx, store.JoinGrant{ID: w.st.NewID(), SecretDigest: "s-" + name, MachineName: name, CreatedBy: "owner",
		ExpiresAt: w.st.Now().Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	m, err := w.st.RegisterMachine(ctx, store.Registration{GrantID: grant.ID, SecretDigest: "s-" + name, MachineID: w.st.NewID(), Name: name,
		OS: os, Arch: arch, LabdVersion: atcd, CredentialDigest: "c-" + name})
	if err != nil {
		t.Fatal(err)
	}
	if m, err = w.st.OpenMachineSession(ctx, m.ID, store.SessionOpen{Protocol: protocol.Version, LabdVersion: atcd}); err != nil {
		t.Fatal(err)
	}
	return m
}

// machineListRow is a row of the Machines list as the test reads it.
type machineListRow struct {
	Status string `json:"status"`
	Count  string `json:"count"`
	Kind   string `json:"kind"`
	System string `json:"system"`
	CPU    string `json:"cpu"`
	Memory string `json:"memory"`
	Disk   string `json:"disk"`
	Marks  string `json:"marks"`
	Load   string `json:"load"`
	// LoadMark is the load tag's mark, "" while it has none.
	LoadMark string   `json:"loadMark"`
	Workers  string   `json:"workers"`
	Chips    []string `json:"chips"`
	// Titles is each chip's accessible name, Pcts its weekly share and the share's colour, Described its description.
	Titles    []string `json:"titles"`
	Pcts      []string `json:"pcts"`
	Described []string `json:"described"`
	Uses      int      `json:"uses"`
	// Versions is the version line under each chip, "" for none; Below says every line is under its chip and inside
	// its column, and Flags counts badges among the chips.
	Versions []string `json:"versions"`
	Below    bool     `json:"below"`
	Flags    int      `json:"flags"`
	Atcd     string   `json:"atcd"`
	Heard    string   `json:"heard"`
	Stale    bool     `json:"stale"`
	Height   float64  `json:"height"`
}

const machineListRowsJS = `JSON.stringify(Object.fromEntries([].map.call(document.querySelectorAll('table.machine-rows tbody tr'), function (tr) {
	var cell = function (label) { return tr.querySelector('td[data-label="' + label + '"]'); };
	var text = function (el) { return el ? el.textContent.trim() : ''; };
	var status = cell('Status').querySelector('.machine-status');
	return [text(cell('Machine').querySelector('a')), {
		status: text(status.querySelector('.status-word')), count: text(status.querySelector('.status-count')),
		kind: status.className.replace(/.*status-/, ''), system: text(cell('Machine').querySelector('.machine-sys')),
		cpu: text(cell('CPU').querySelector('.meter-num')), memory: text(cell('Memory').querySelector('.meter-num')), disk: text(cell('Disk').querySelector('.meter-num')),
		marks: [].map.call(tr.querySelectorAll('.meter-num.mark-warning, .meter-num.mark-critical'), function (n) { return n.closest('[data-metric]').dataset.metric + ':' + n.className.replace(/.*mark-/, ''); }).join(','),
		load: text(tr.querySelector('.load-tag [aria-hidden]')), loadMark: (function (l) { var m = l && /mark-(\w+)/.exec(l.className); return m ? m[1] : ''; })(tr.querySelector('.load-tag')), workers: text(cell('Workers').querySelector('.meter-num')),
		chips: [].map.call(tr.querySelectorAll('.prov-chip-label'), text), titles: [].map.call(tr.querySelectorAll('.prov-chip'), function (c) { return c.querySelector('.sr-only').textContent; }),
		pcts: [].map.call(tr.querySelectorAll('.prov-chip-pct'), function (p) { return p.lastChild.textContent + ':' + p.className.replace(/.*use-/, ''); }),
		described: [].map.call(tr.querySelectorAll('.prov-chip'), function (c) { var d = document.getElementById(c.getAttribute('aria-describedby')); return d ? d.textContent : ''; }),
		uses: tr.querySelectorAll('.prov-chip-use').length,
		versions: [].map.call(tr.querySelectorAll('.prov-item'), function (i) { return text(i.querySelector('.prov-version')); }),
		below: [].every.call(tr.querySelectorAll('.prov-version'), function (v) { var c = v.parentNode.querySelector('.prov-chip').getBoundingClientRect(), r = v.getBoundingClientRect(); return r.top >= c.bottom - 0.5 && r.left >= c.left - 0.5 && r.width > 0; }),
		flags: tr.querySelectorAll('.prov-chips .badge').length, atcd: text(cell('atcd')), heard: text(cell('Heard')),
		stale: !!tr.querySelector('.heard.stale'), height: tr.getBoundingClientRect().height
	}];
})))`

// TestTheMachinesListInABrowser proves the Machines list (console-api.md, "The Machines list") at 1440 by 900 and 390
// by 844 in both schemes: the fleet's line, one status per machine from its reachability and health with its notes a
// press or a hover away (and still open across a refresh) with its warnings in words and its placement, the meters
// with their marks and the CPU load's level and details under CPU, workers against the cap, provider chips with the account's domain and the weekly use and never
// an email, the CLI version under each chip, each chip's details in its description and its tooltip,
// the system, atcd flagged only when it differs from the console, a stale heard time, rows of one height on a desk, no
// sideways scroll, and that a list read after the console's upgrade compares atcd with the new version. With
// ATC_BROWSER_SHOTS set it keeps a screenshot of the list, of an open status, of an open chip tooltip and of an open
// load tooltip.
func TestTheMachinesListInABrowser(t *testing.T) {
	path := chromium(t)
	old := version.Version
	version.Version = "0.4.2"
	t.Cleanup(func() { version.Version = old })
	w := newMetricsWorld(t)
	ctx := t.Context()
	alpha := w.enrol("alpha", "linux", "amd64", "0.4.2")
	beta := w.enrol("beta", "darwin", "arm64", "0.4.1")
	gamma := w.enrol("gamma", "linux", "arm64", "0.4.2")
	w.enrol("delta", "linux", "amd64", "0.4.2") // never heard from: unreachable
	// zeta beats without a report: reachable, health unknown. The fleet line must not call the fleet healthy.
	zeta := w.enrol("zeta", "linux", "amd64", "0.4.2")
	beatZeta := func() error {
		_, err := w.st.RecordHeartbeat(context.Background(), zeta.ID, store.Heartbeat{Epoch: zeta.Epoch})
		return err
	}
	if err := beatZeta(); err != nil {
		t.Fatal(err)
	}
	keeperCtx, stopKeeper := context.WithCancel(context.Background())
	var keeper sync.WaitGroup
	keeper.Go(func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-keeperCtx.Done():
				return
			case <-tick.C:
				if err := beatZeta(); err != nil && keeperCtx.Err() == nil {
					t.Errorf("keeper heartbeat of zeta: %v", err)
				}
			}
		}
	})
	t.Cleanup(func() { stopKeeper(); keeper.Wait() })
	now := time.Now().UnixMilli()
	reset := now + 3*24*3600000
	for i, s := range []struct {
		machine       store.Machine
		provider, key string
		email         string
		weekly        float64
	}{
		{alpha, store.ProviderClaude, strings.Repeat("a1", 32), "user@example.com", 61},
		{alpha, store.ProviderCodex, strings.Repeat("b2", 32), "dev@example.org", 88},
		{beta, store.ProviderClaude, strings.Repeat("a1", 32), "user@example.com", 61},
		{gamma, store.ProviderCodex, strings.Repeat("c3", 32), "ops@example.net", 0},
	} {
		if err := w.st.DetectSubscription(ctx, s.machine.ID, s.provider, s.key, "pro", s.email); err != nil {
			t.Fatal(err)
		}
		id, err := w.st.ResolveSubscription(ctx, s.machine.ID, s.provider, s.key, "pro")
		if err != nil {
			t.Fatal(err)
		}
		if s.weekly == 0 {
			continue
		}
		if _, err := w.st.RecordProviderWindow(ctx, store.ProviderWindow{MachineID: s.machine.ID, Provider: s.provider, WindowName: "weekly",
			ObservedAt: now - int64(i), UsedPct: s.weekly, ResetsAt: &reset, Source: store.SourceCodexTokenCount, SubscriptionID: id}); err != nil {
			t.Fatal(err)
		}
	}
	p, err := w.st.CreateProject(ctx, store.NewProject{Slug: "example", Name: "Example", AllowedMachineIDs: []string{alpha.ID, beta.ID},
		Repositories: []store.NewRepository{{Slug: "repo", RepoURL: "git@github.com:example/repo.git"}}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	for i, m := range []store.Machine{alpha, alpha, beta} {
		lane, _, err := w.st.CreateLaunch(ctx, store.LaunchRequest{LaunchID: w.st.NewID(), MachineID: m.ID, ProjectID: p.ID, Provider: store.ProviderClaude,
			Role: store.RoleWorker, Spec: json.RawMessage(`{"prompt":"x"}`), RequestedBy: store.OwnerActor("owner")})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := w.st.ApplyLaunchStarted(ctx, store.LaunchStarted{LaunchID: *lane.LaunchID, PID: 5000 + i, ProcessStartedAt: now,
			TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxConsole: true, TmuxTarget: fmt.Sprintf("lab-x:@%d.%%%d", i, i)}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := w.st.SetSessionState(ctx, lane.LaneID, store.StateChange{To: store.StateWorking, Source: "registry"}); err != nil {
			t.Fatal(err)
		}
	}
	w.seedHealth(map[string]store.Machine{"alpha": alpha, "beta": beta, "gamma": gamma}, map[string]protocol.ResourceReport{
		"alpha": healthReport(func(r *protocol.ResourceReport) {
			r.Machine.CPUModel, r.Machine.CPUThrottled = "Example CPU 9000", new(false)
			r.Machine.CPUPressureSomeAvg300, r.Machine.IOPressureSomeAvg300 = new(1.5), new(0.5)
			r.Machine.TopProcesses = []protocol.TopProcess{{Name: "node", CPUPct: 180.4}, {Name: "codex", CPUPct: 30}}
		}),
		"beta": healthReport(func(r *protocol.ResourceReport) {
			r.Machine.Cores = 12
			r.Machine.Load5 = 21.84
			r.Providers[0].Version = "2.1.360" // newer than alpha's: shown, not flagged
		}),
		"gamma": healthReport(func(r *protocol.ResourceReport) {
			r.Machine.MemoryAvailableBytes = gibibytes(0.079 * 64)
			r.Machine.Volumes[0].FreeBytes = 40_000_000_000
			r.Warnings = []string{protocol.WarnOTLPUnavailable}
		}),
	})
	cookie := w.signIn()
	for _, m := range []store.Machine{alpha, beta} {
		if code, body := w.ownerCall(cookie, "POST", "/v1/machines/"+m.ID+"/allow-workers", map[string]bool{"allow_workers": true}); code != 200 {
			t.Fatalf("allow workers on %s: %d %s", m.Name, code, body)
		}
		if code, body := w.ownerCall(cookie, "PUT", "/v1/machines/"+m.ID+"/worker-cap", map[string]int{"worker_cap": 4}); code != 200 {
			t.Fatalf("worker cap of %s: %d %s", m.Name, code, body)
		}
	}
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tokens := 0
	for _, size := range []struct {
		name          string
		width, height int64
		mobile        bool
	}{{"desk", 1440, 900, false}, {"phone", 390, 844, true}} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size.name+"-"+scheme, func(t *testing.T) {
				// The tokens an earlier run made are revoked, so each list starts with the machines alone.
				if code, body := w.ownerCall(cookie, "GET", "/v1/join-tokens", nil); code == 200 {
					var list struct {
						JoinTokens []struct {
							ID string `json:"id"`
						} `json:"join_tokens"`
					}
					if err := json.Unmarshal([]byte(body), &list); err != nil {
						t.Fatal(err)
					}
					for _, g := range list.JoinTokens {
						if code, body := w.ownerCall(cookie, "POST", "/v1/join-tokens/"+g.ID+"/revoke", map[string]string{}); code != 200 {
							t.Fatalf("revoke token: %d %s", code, body)
						}
					}
				} else {
					t.Fatalf("join tokens: %d %s", code, body)
				}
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
						errs = append(errs, e.ExceptionDetails.Text)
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
				shoot := func(name string, full bool) {
					t.Helper()
					if shots == "" {
						return
					}
					waitFor(`document.fonts.status === 'loaded'`)
					var png []byte
					var err error
					if full {
						read(`document.querySelectorAll('.tabbar').forEach(function (e) { e.style.visibility = 'hidden'; }), 'ok'`)
						waitFor(`[].every.call(document.querySelectorAll('.tabbar'), function (e) { return getComputedStyle(e).visibility === 'hidden'; })`)
						png, err = chromedp.Run(ctx, chromedp.FullScreenshot(90))
						read(`document.querySelectorAll('.tabbar').forEach(function (e) { e.style.visibility = ''; }), 'ok'`)
					} else {
						png, err = chromedp.Run(ctx, chromedp.CaptureScreenshot())
					}
					if err == nil {
						err = os.WriteFile(filepath.Join(shots, fmt.Sprintf("machines-%s-%s-%s.png", name, size.name, scheme)), png, 0o644)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				// refresh makes the list read again, through a join_grant event, and waits until the rebuilt table is in.
				refresh := func() {
					t.Helper()
					read(`document.querySelector('table.rows').dataset.before = '1', 'ok'`)
					tokens++
					if code, body := w.ownerCall(cookie, "POST", "/v1/join-tokens", map[string]string{"machine_name": fmt.Sprintf("epsilon%d", tokens)}); code != 201 {
						t.Fatalf("join token: %d %s", code, body)
					}
					waitFor(`document.querySelector('table.rows') && !document.querySelector('table.rows').dataset.before`)
				}
				viewport := chromedp.EmulateViewport(size.width, size.height)
				if size.mobile {
					viewport = chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile, chromedp.EmulateScale(2))
				}
				httpOnly := true
				if err := chromedp.Do(ctx, viewport, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					if _, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{
						{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}}); err != nil {
						return err
					}
					_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
						Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
					return err
				}), chromedp.Navigate(w.base+"/#/machines")); err != nil {
					t.Fatal(err)
				}
				waitFor(`document.querySelector('table.rows') && document.querySelector('table.rows').querySelectorAll('tbody tr').length === 5 && document.fonts.status === 'loaded'`)
				shoot("list", true)

				var rows map[string]machineListRow
				if err := json.Unmarshal([]byte(read(machineListRowsJS)), &rows); err != nil {
					t.Fatal(err)
				}
				a, b, g, d, z := rows["alpha"], rows["beta"], rows["gamma"], rows["delta"], rows["zeta"]
				if a.Status != "healthy" || a.Count != "" || a.CPU != "18%" || a.Memory != "40%" || a.Disk != "19%" || a.Marks != "" || a.Load != "0.2× ok" || a.LoadMark != "ok" ||
					a.Workers != "2 / 4" || a.System != "Linux · amd64" || a.Atcd != "0.4.2" || a.Stale || a.Uses != 2 ||
					!slices.Equal(a.Chips, []string{"example.com", "example.org"}) {
					t.Errorf("alpha's row = %+v", a)
				}
				if len(a.Titles) != 2 || a.Titles[0] != "Claude Code: user@example.com · weekly 61%" || a.Titles[1] != "Codex: dev@example.org · weekly 88%" {
					t.Errorf("alpha's chips say %q", a.Titles)
				}
				if b.Status != "warning" || b.Count != "1" || b.Kind != "warn" || b.Load != "1.8× overloaded" || b.LoadMark != "critical" || b.Workers != "1 / 4" ||
					b.System != "macOS · arm64" || b.Atcd != "0.4.1update available" {
					t.Errorf("beta's row = %+v", b)
				}
				if g.Status != "critical" || g.Count != "3" || g.Kind != "bad" || g.Marks != "memory:warning,disk:critical" || g.Disk != "96%" ||
					g.Workers != "0 / 2" || !slices.Equal(g.Chips, []string{"example.net"}) || g.Uses != 0 {
					t.Errorf("gamma's row = %+v", g)
				}
				if d.Status != "unreachable" || d.Kind != "bad" || d.Heard != "never" || !d.Stale || d.CPU != "—" {
					t.Errorf("delta's row = %+v", d)
				}
				if z.Status != "unknown" || z.Kind != "muted" || z.CPU != "—" {
					t.Errorf("zeta's row = %+v", z)
				}
				// The weekly limit's share is in the chip after the account, in the bar's colours (Beacon from 80%), and a
				// chip with no weekly reading has none. Each chip's description is its tooltip's text.
				if !slices.Equal(a.Pcts, []string{"61%:ok", "88%:warn"}) || !slices.Equal(b.Pcts, []string{"61%:ok"}) || len(g.Pcts) != 0 {
					t.Errorf("the shares in the chips: alpha %q, beta %q, gamma %q", a.Pcts, b.Pcts, g.Pcts)
				}
				if len(a.Described) != 2 || !strings.HasPrefix(a.Described[0], "Claude Code. Account: user@example.com. CLI 2.1.353. Weekly limit 61% · resets ") ||
					!strings.Contains(a.Described[1], "CLI 0.172.0. Weekly limit 88%") || len(g.Described) != 1 || !strings.Contains(g.Described[0], "Weekly limit unknown") {
					t.Errorf("the chips' descriptions: alpha %q, gamma %q", a.Described, g.Described)
				}
				// Each chip has its provider CLI's version under it, in small muted text; a version that differs from another
				// machine's is shown as it is, with no flag.
				if !slices.Equal(a.Versions, []string{"2.1.353", "0.172.0"}) || !slices.Equal(b.Versions, []string{"2.1.360"}) ||
					!slices.Equal(g.Versions, []string{"0.172.0"}) || len(d.Versions) != 0 || len(z.Versions) != 0 {
					t.Errorf("the versions under the chips: alpha %q, beta %q, gamma %q, delta %q, zeta %q", a.Versions, b.Versions, g.Versions, d.Versions, z.Versions)
				}
				if !a.Below || !b.Below || !g.Below || a.Flags+b.Flags+g.Flags != 0 {
					t.Errorf("a version is not under its chip, or is flagged: alpha %+v, beta %+v, gamma %+v", a, b, g)
				}
				if got := read(`(function (v) { var s = getComputedStyle(v), c = getComputedStyle(v.parentNode.querySelector('.prov-chip-label')); return [parseFloat(s.fontSize) < parseFloat(c.fontSize), s.color !== c.color, v.getAttribute('aria-hidden')].join('|'); })(document.querySelector('.prov-version'))`); got != "true|true|true" {
					t.Errorf("the version line is not small, muted text hidden from screen readers: %q", got)
				}
				// The full account is the chip's title and its text for screen readers only.
				if got := read(`String([].some.call(document.querySelectorAll('table.machine-rows *'), function (e) { return !e.children.length && !e.closest('.sr-only') && e.textContent.includes('@'); }))`); got != "false" {
					t.Error("an email shows in the list")
				}
				if got := read(`document.querySelector('.fleet-summary').textContent`); got != "5 machines·3 sessions·3 / 8 workers·1 critical·1 warning·1 unknown·1 unreachable" {
					t.Errorf("the fleet line = %q", got)
				}
				if !size.mobile {
					if heights := []float64{a.Height, b.Height, g.Height, d.Height, z.Height}; slices.Max(heights)-slices.Min(heights) > 1 {
						t.Errorf("the rows' heights differ: %v", heights)
					}
				}
				if read(`String(document.scrollingElement.scrollWidth <= document.scrollingElement.clientWidth + 1)`) != "true" {
					t.Errorf("the list scrolls sideways at %s", size.name)
				}
				// Every cell is inside its row and the table: nothing is cut off or scrolled away.
				if got := read(`String([].every.call(document.querySelectorAll('table.machine-rows td > *'), function (e) { var c = e.getBoundingClientRect(), t = e.closest('.table-wrap').getBoundingClientRect(), r = e.closest('tr').getBoundingClientRect(); return !c.width || c.left >= t.left - 1 && c.right <= t.right + 1 && c.right <= r.right + 1; }))`); got != "true" {
					t.Errorf("a cell of the list is cut off at %s", size.name)
				}

				// gamma's status opens its notes on a press, keeps them open across a refresh, and Escape closes them.
				const gammaStatus = `[...document.querySelectorAll('.machine-status')].find(function (b) { return b.closest('tr').querySelector('td.main a').textContent === 'gamma'; })`
				const popOpen = `document.querySelector('.status-pop:popover-open')`
				if err := chromedp.Do(ctx, clickButton(`table.rows tbody tr:nth-child(4) .machine-status`)); err != nil {
					t.Fatal(err)
				}
				waitFor(popOpen + ` && ` + gammaStatus + `.getAttribute('aria-expanded') === 'true'`)
				pop := read(popOpen + `.textContent`)
				if !strings.Contains(pop, "Disk 4.0% free at /home/user") || !strings.Contains(pop, "Memory available 7.9%") || !strings.Contains(pop, protocol.WarnOTLPUnavailable) ||
					!strings.Contains(pop, "Telemetry does not reach atcd") || !strings.Contains(pop, "PlacementNot taking workers: the owner has not marked it for workers.") {
					t.Errorf("gamma's notes = %q", pop)
				}
				if read(`String((function (p, b) { var r = p.getBoundingClientRect(), s = b.getBoundingClientRect(); return r.top >= s.bottom && r.left >= 0 && r.right <= innerWidth; })(`+popOpen+`, `+gammaStatus+`))`) != "true" {
					t.Error("the notes are not under the status, inside the window")
				}
				shoot("status", false)
				refresh()
				waitFor(popOpen + ` && ` + gammaStatus + `.getAttribute('aria-expanded') === 'true'`)
				if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Escape)); err != nil {
					t.Fatal(err)
				}
				waitFor(`!` + popOpen + ` && document.activeElement === ` + gammaStatus)
				// Enter opens it for a screen reader: the focus moves into a labelled dialog whose notes describe it, a refresh
				// leaves the focus there, and Escape and Tab give it back to the button.
				if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Enter)); err != nil {
					t.Fatal(err)
				}
				waitFor(popOpen + ` && document.activeElement === ` + popOpen)
				if got := read(`(function (p) { var d = document.getElementById(p.getAttribute('aria-describedby')); return [p.getAttribute('role'), p.getAttribute('aria-label'),
					p.getAttribute('aria-modal'), d && p.contains(d) && d.textContent.includes('Disk 4.0% free at /home/user') && d.textContent.includes('Memory available 7.9%')].join('|'); })(` + popOpen + `)`); got != "dialog|gamma status: critical||true" {
					t.Errorf("the notes' dialog says %q", got)
				}
				refresh()
				waitFor(popOpen + ` && ` + gammaStatus + `.getAttribute('aria-expanded') === 'true' && document.activeElement === ` + popOpen)
				if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Escape)); err != nil {
					t.Fatal(err)
				}
				waitFor(`!` + popOpen + ` && document.activeElement === ` + gammaStatus)
				if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Enter)); err != nil {
					t.Fatal(err)
				}
				waitFor(popOpen + ` && document.activeElement === ` + popOpen)
				if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Tab)); err != nil {
					t.Fatal(err)
				}
				waitFor(`!` + popOpen + ` && document.activeElement === ` + gammaStatus)

				// A long list of notes with the status at the foot of the window stays inside it and scrolls.
				read(gammaStatus + `.scrollIntoView({ block: 'end' }), 'ok'`)
				if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Enter)); err != nil {
					t.Fatal(err)
				}
				waitFor(popOpen)
				read(`(function (list) { for (var i = 0; i < 60; i++) { var li = document.createElement('li'); li.textContent = 'Extra note ' + i + ' of a long list'; list.appendChild(li); } window.dispatchEvent(new Event('resize')); return 'ok'; })(` + popOpen + `.querySelector('ul'))`)
				waitFor(`(function (p) { var r = p.getBoundingClientRect(); return p.scrollHeight > p.clientHeight && r.top >= 0 && r.bottom <= innerHeight && r.left >= 0 && r.right <= innerWidth && getComputedStyle(p).overflowY === 'auto'; })(` + popOpen + `)`)
				if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Escape)); err != nil {
					t.Fatal(err)
				}
				waitFor(`!` + popOpen)

				// On a desk the pointer resting on a status shows its notes, and leaving it hides them.
				if !size.mobile {
					center := func(js string) (float64, float64) {
						var xy []float64
						if err := json.Unmarshal([]byte(read(`JSON.stringify((function (r) { return [r.left + r.width / 2, r.top + r.height / 2]; })(`+js+`.getBoundingClientRect()))`)), &xy); err != nil {
							t.Fatal(err)
						}
						return xy[0], xy[1]
					}
					x, y := center(`document.querySelector('table.rows tbody tr:nth-child(2) .machine-status')`)
					if err := chromedp.Do(ctx, chromedp.MouseEvent("mouseMoved", x, y)); err != nil {
						t.Fatal(err)
					}
					waitFor(popOpen + ` && ` + popOpen + `.textContent.includes('per core')`)
					if err := chromedp.Do(ctx, chromedp.MouseEvent("mouseMoved", 5, 5)); err != nil {
						t.Fatal(err)
					}
					waitFor(`!` + popOpen)
				}

				// A chip's tooltip: its details on focus (a tap focuses a chip on a touch screen) and on a press, kept across a
				// refresh while the chip has the focus, and closed by Escape; on a desk also while the pointer rests on it.
				const chipTip = `document.querySelector('.detail-tip:popover-open')`
				const alphaChip = `document.querySelector('table.rows tbody tr:nth-child(1) .prov-chip')`
				tipSays := func(want ...string) string {
					cond := chipTip + ` && ` + chipTip + `.getAttribute('aria-hidden') === 'true'`
					for _, w := range want {
						cond += ` && ` + chipTip + `.textContent.includes('` + w + `')`
					}
					return cond
				}
				alphaTip := tipSays("Claude Code", "Account: user@example.com", "CLI 2.1.353", "Weekly limit 61% · resets ", "Read ")
				if err := chromedp.Do(ctx, clickButton(`table.rows tbody tr:nth-child(1) .prov-chip`)); err != nil {
					t.Fatal(err)
				}
				waitFor(alphaTip + ` && document.activeElement === ` + alphaChip)
				if read(`String((function (p, b) { var r = p.getBoundingClientRect(), s = b.closest('.prov-item').getBoundingClientRect(); return (r.top >= s.bottom || r.bottom <= s.top) && r.left >= 0 && r.right <= innerWidth; })(`+chipTip+`, `+alphaChip+`))`) != "true" {
					t.Error("the chip's tooltip covers the chip or its version, or leaves the window")
				}
				shoot("chip", false)
				refresh()
				waitFor(alphaTip + ` && document.activeElement === ` + alphaChip)
				if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Escape)); err != nil {
					t.Fatal(err)
				}
				waitFor(`!` + chipTip)
				read(`document.activeElement.blur(), 'ok'`)
				if !size.mobile {
					var xy []float64
					if err := json.Unmarshal([]byte(read(`JSON.stringify((function (r) { return [r.left + r.width / 2, r.top + r.height / 2]; })(document.querySelectorAll('table.rows tbody tr:nth-child(1) .prov-chip')[1].getBoundingClientRect()))`)), &xy); err != nil {
						t.Fatal(err)
					}
					if err := chromedp.Do(ctx, chromedp.MouseEvent("mouseMoved", xy[0], xy[1])); err != nil {
						t.Fatal(err)
					}
					waitFor(tipSays("Codex", "Account: dev@example.org", "CLI 0.172.0", "Weekly limit 88%"))
					if err := chromedp.Do(ctx, chromedp.MouseEvent("mouseMoved", 5, 5)); err != nil {
						t.Fatal(err)
					}
					waitFor(`!` + chipTip)
				}

				// alpha's load describes its Linux readings: threads and model, pressure over three spans, the busiest names.
				if got := read(`document.getElementById(document.querySelector('table.rows tbody tr:nth-child(1) .load-tag').getAttribute('aria-describedby')).textContent`); !strings.Contains(got, "16 threads · Example CPU 9000. CPU pressure 2% · 2% · 2% (10 s, 1 min, 5 min). IO pressure 0% · 1% · 1% (10 s, 1 min, 5 min). Busiest: node 180% · codex 30%. No thermal throttling") {
					t.Errorf("alpha's load says %q", got)
				}
				// The load under CPU opens its details the same way: beta, a Mac at 21.8 on 12 cores, is overloaded.
				betaLoad := `document.querySelector('table.rows tbody tr:nth-child(2) .load-tag')`
				if got := read(`(function (b) { var d = document.getElementById(b.getAttribute('aria-describedby')); return b.querySelector('.sr-only').textContent + '|' + (d ? d.textContent : ''); })(` + betaLoad + `)`); !strings.HasPrefix(got, "CPU load 1.8 per core, overloaded|CPU load: overloaded, 1.8× (21.8 / 12 cores). CPU-bound: work waits for the CPU 2% of the time; fewer workers would run faster. The level reads the larger of the 1 and 5 min load; the status word reads the 5 min load. Load 2.40 · 21.84 · 1.50 (1, 5, 15 min)") {
					t.Errorf("beta's load says %q", got)
				}
				if err := chromedp.Do(ctx, clickButton(`table.rows tbody tr:nth-child(2) .load-tag`)); err != nil {
					t.Fatal(err)
				}
				waitFor(tipSays("CPU load: overloaded, 1.8× (21.8 / 12 cores)", "CPU-bound", "Load per core 0.20 · 1.82 · 0.13") + ` && document.activeElement === ` + betaLoad)
				shoot("load", false)
				if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Escape)); err != nil {
					t.Fatal(err)
				}
				waitFor(`!` + chipTip)
				read(`document.activeElement.blur(), 'ok'`)

				// After the console's upgrade, the next read of the list compares each atcd with the new version.
				read(`(function () { var fetch = window.fetch; window.fetch = function (u, init) { return fetch(u, init).then(function (r) {
					if (String(u).indexOf('/v1/settings') !== 0) return r;
					return r.clone().json().then(function (j) { j.console.version = '0.4.3'; return new Response(JSON.stringify(j), { status: r.status, headers: r.headers }); });
				}); }; return 'ok'; })()`)
				refresh()
				if err := json.Unmarshal([]byte(read(machineListRowsJS)), &rows); err != nil {
					t.Fatal(err)
				}
				if got := rows["alpha"].Atcd; got != "0.4.2update available" {
					t.Errorf("after the upgrade alpha's atcd = %q", got)
				}
				mu.Lock()
				defer mu.Unlock()
				if len(errs) > 0 {
					t.Errorf("script errors: %v", errs)
				}
			})
		}
	}
}
