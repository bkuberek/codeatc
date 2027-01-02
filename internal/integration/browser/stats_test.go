//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/console/metrics"
	"github.com/bkuberek/codeatc/internal/console/requests"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/console/webui"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// EnvShots names a directory the stats test writes its screenshots into.
const EnvShots = "ATC_BROWSER_SHOTS"

// statsWorld is a console in local access with a month of seeded usage, sessions, approvals, requests, schedules and
// heartbeats, for the stats panels.
type statsWorld struct {
	*world
	machine store.Machine
	project store.Project
	url     string
}

// newStatsWorld is a metrics world with the stats panels' seed.
func newStatsWorld(t *testing.T) *statsWorld {
	t.Helper()
	w := newMetricsWorld(t)
	w.seedStats(w.url)
	return w
}

// newMetricsWorld is a console in local access with the metrics, web UI and the other modules, and nothing seeded.
// extra are modules added to those, as newWorld takes them.
func newMetricsWorld(t *testing.T, extra ...console.Module) *statsWorld {
	t.Helper()
	url := storetest.DatabaseURL(t)
	st, err := store.Open(t.Context(), url, store.WithMaxConns(4), store.WithIDGenerator(fixedIDs()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if err := st.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	storetest.SetTimeZone(t, st, storetest.TestTimeZone)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("http://lab.localhost:%d", ln.Addr().(*net.TCPAddr).Port)
	vars := map[string]string{
		console.EnvDatabaseURL: "postgres://atc_tower@localhost/atc_tower", console.EnvOwnerTokenHash: protocol.Digest(strings.Repeat("cd", 32)),
		console.EnvOwnerLogin: "owner", console.EnvBaseURL: base, console.EnvDataDir: t.TempDir(), console.EnvMode: console.ModeLocal,
		console.EnvListen: ln.Addr().String(),
	}
	cfg, err := console.LoadConfig(func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	term := terminal.New()
	msgs := messaging.New()
	con, err := console.New(cfg, st, console.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		console.WithModules(append([]console.Module{metrics.New(), term, msgs, coordinators.New(term), requests.New(msgs), webui.New()}, extra...)...))
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{next: con.Handler()}
	srv := &http.Server{Handler: rec, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close(); con.Close() })
	return &statsWorld{world: &world{t: t, st: st, base: base, addr: ln.Addr().String(), rec: rec}, url: url}
}

func (w *statsWorld) machineNamed(name string) store.Machine {
	t, ctx := w.t, w.t.Context()
	now := w.st.Now()
	grant, err := w.st.CreateJoinGrant(ctx, store.JoinGrant{ID: w.st.NewID(), SecretDigest: "s-" + name, MachineName: name, CreatedBy: "owner",
		ExpiresAt: now.Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	m, err := w.st.RegisterMachine(ctx, store.Registration{GrantID: grant.ID, SecretDigest: "s-" + name, MachineID: w.st.NewID(), Name: name,
		OS: "linux", Arch: "amd64", LabdVersion: "0.2.30", CredentialDigest: "c-" + name})
	if err != nil {
		t.Fatal(err)
	}
	if m, err = w.st.OpenMachineSession(ctx, m.ID, store.SessionOpen{Protocol: protocol.Version, LabdVersion: "0.2.30"}); err != nil {
		t.Fatal(err)
	}
	return m
}

// seedStats stores what the panels show: usage of the last 30 days on two machines and both providers, rolled up
// nightly but today's, launches with failures, ended sessions, an unreachable span, approvals, owner requests, a
// schedule with runs, and six hours of heartbeats.
func (w *statsWorld) seedStats(url string) {
	t, ctx := w.t, w.t.Context()
	beta := w.machineNamed("beta")
	alpha := w.machineNamed("alpha")
	p, err := w.st.CreateProject(ctx, store.NewProject{Slug: "codeatc", Name: "CodeATC",
		Repositories: []store.NewRepository{{Slug: "codeatc", RepoURL: "git@github.com:example/codeatc.git"}}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	w.machine, w.project = beta, p
	exec := func(sql string, args ...any) {
		t.Helper()
		storetest.Exec(t, url, sql, args...)
	}
	now := w.st.Now()
	// The machines joined 40 days ago.
	exec(`UPDATE machines SET created_at = $1`, now.Add(-40*24*time.Hour).UnixMilli())

	// Keep 20-minute detail for the last day and representative historical daily
	// totals for the day-scale panels. Exact slot/day math is tested in the store.
	start := now.Add(-30 * 24 * time.Hour).Truncate(time.Hour)
	var minutes []store.UsageMinute
	for at := start; at.Before(now); at = at.Add(20 * time.Minute) {
		historical := at.Before(now.Add(-24 * time.Hour))
		if historical && (at.Hour() != 12 || at.Minute() != 0) {
			continue
		}
		hour := float64(at.Hour())
		load := 0.3 + 0.7*math.Max(0, math.Sin((hour-6)/24*2*math.Pi))
		for i, m := range []store.Machine{beta, alpha} {
			for j, provider := range []string{store.ProviderClaude, store.ProviderCodex} {
				tokens := int64(load * float64(400_000/(i+1)/(j+1)))
				if historical {
					tokens *= 36
				}
				cost := float64(tokens) / 1e6 * 3
				u := store.UsageMinute{MachineID: m.ID, Provider: provider, ProviderSessionID: "s", Model: "opus", MinuteAt: at.UnixMilli(),
					InputTokens: tokens / 10, OutputTokens: tokens / 20, CacheReadTokens: tokens * 8 / 10, CacheCreationTokens: tokens / 20}
				if provider == store.ProviderClaude {
					u.CostUSD = &cost
				}
				if j == 0 || i == 0 {
					u.ProjectID = &p.Slug
				}
				minutes = append(minutes, u)
			}
		}
	}
	if err := w.st.SeedUsageMinutes(ctx, minutes); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.RollupUsageDaily(ctx); err != nil {
		t.Fatal(err)
	}

	// Sessions: launches over the week, some failed, some ended.
	for i := range 14 {
		s, _, err := w.st.CreateLaunch(ctx, store.LaunchRequest{LaunchID: w.st.NewID(), MachineID: beta.ID, ProjectID: p.ID,
			Provider: []string{store.ProviderClaude, store.ProviderCodex}[i%2], Role: store.RoleWorker, Spec: json.RawMessage(`{"prompt":"x"}`),
			RequestedBy: store.OwnerActor("owner")})
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case i%5 == 4:
			if _, _, err := w.st.EndSession(ctx, s.LaneID, store.EndParams{Reason: store.EndLaunchFailed}); err != nil {
				t.Fatal(err)
			}
			if _, err := w.st.AppendEvent(ctx, store.NewEvent{Type: "session.launch_failed", Actor: store.SystemActor,
				Subject: store.Subject{Kind: store.SubjectSession, ID: s.LaneID}, Data: map[string]any{"code": []string{"cli_missing", "worktree_failed"}[i%2]}}); err != nil {
				t.Fatal(err)
			}
		case i < 10:
			if _, _, err := w.st.ApplyLaunchStarted(ctx, store.LaunchStarted{LaunchID: *s.LaunchID, PID: 1000 + i, ProcessStartedAt: now.UnixMilli(),
				TmuxSocket: "/tmp/tmux-1000/lab-console", TmuxConsole: true, TmuxTarget: fmt.Sprintf("lab-%d:@1.%%1", i)}); err != nil {
				t.Fatal(err)
			}
			if i < 8 {
				if _, _, err := w.st.EndSession(ctx, s.LaneID, store.EndParams{Reason: []string{store.EndExited, store.EndStopped}[i%2]}); err != nil {
					t.Fatal(err)
				}
			}
		}
		// Spread the rows over the last six days.
		back := time.Duration(13-i) * 10 * time.Hour
		exec(`UPDATE sessions SET created_at = created_at - $2, started_at = started_at - $2, ended_at = ended_at - $2 + 3600000 WHERE lane_id = $1`,
			s.LaneID, back.Milliseconds())
		exec(`UPDATE session_generations SET started_at = started_at - $2 WHERE lane_id = $1`, s.LaneID, back.Milliseconds())
	}
	// An unreachable span of 40 minutes, two days ago.
	down := now.Add(-50 * time.Hour).UnixMilli()
	for i, typ := range []string{"machine.unreachable", "machine.reachable"} {
		at := down + int64(i)*40*60_000
		if _, err := w.st.AppendEvent(ctx, store.NewEvent{Type: typ, Actor: store.SystemActor, Subject: store.Subject{Kind: store.SubjectMachine, ID: beta.ID},
			OccurredAt: &at}); err != nil {
			t.Fatal(err)
		}
	}
	// Approvals and owner requests of the project.
	lane := ""
	if err := storetest.Scan(t, url, `SELECT lane_id FROM sessions WHERE project_id = $1 LIMIT 1`, []any{p.ID}, &lane); err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		created := now.Add(-time.Duration(i*20+3) * time.Hour).UnixMilli()
		state := []string{"approved", "approved", "denied", "expired", "approved", "approved"}[i]
		var decided *int64
		if state == "approved" || state == "denied" {
			decided = new(created + int64(2+i)*60_000)
		}
		exec(`INSERT INTO approvals (id, project_id, kind, launch_id, request, state, decided_at, created_at, expires_at)
			VALUES ($1, $2, 'launch', $1, '{}', $3, $4, $5::bigint, $5::bigint + 7200000)`, w.st.NewID(), p.ID, state, decided, created)
	}
	for i := range 7 {
		created := now.Add(-time.Duration(i*18+2) * time.Hour).UnixMilli()
		state, by := "answered", []string{"owner", lane}[i%2]
		closed := new(created + int64(5+i)*60_000)
		if i == 6 {
			state, by, closed = "expired", "", new(created+3_600_000)
		}
		exec(`INSERT INTO owner_requests (id, asker_lane_id, asker_generation, project_id, kind, question, options, state, answered_by, escalated_at,
			created_at, expires_at, closed_at, updated_at)
			VALUES ($1, $2, 1, $3, $4, 'q', '[]', $5, nullif($6, ''), CASE WHEN $7 THEN $8::bigint END, $8::bigint, $8::bigint + 3600000, $9, $8::bigint)`,
			w.st.NewID(), lane, p.ID, []string{"decision", "approval", "check"}[i%3], state, by, i%3 == 0, created, closed)
	}
	// A schedule with its runs.
	sched, err := w.st.CreateSchedule(ctx, store.NewSchedule{Name: "nightly-review", Cron: "30 3 * * *", NextRunAt: new(now.Add(14 * time.Hour).UnixMilli()),
		Action: json.RawMessage(`{"kind":"launch","project":"` + p.ID + `","machine":"` + beta.ID + `","provider":"claude","prompt":"Review the PRs"}`)},
		nil, store.OwnerActor("owner"))
	if err != nil {
		t.Fatal(err)
	}
	for i := range 7 {
		fired := now.Add(-time.Duration(i*24+10) * time.Hour).UnixMilli()
		outcome, reason := "done", ""
		if i == 2 {
			outcome, reason = "skipped", "limit_reached"
		}
		exec(`INSERT INTO schedule_runs (id, schedule_id, trigger, due_at, fired_at, outcome, reason) VALUES ($1, $2, 'schedule', $3, $3, $4, nullif($5, ''))`,
			w.st.NewID(), sched.ID, fired, outcome, reason)
	}
	exec(`UPDATE schedules SET last_run_at = $2, last_outcome = 'done' WHERE id = $1`, sched.ID, now.Add(-10*time.Hour).UnixMilli())

	// Six hours of heartbeats, one a minute, in order.
	for age := 6 * 60; age >= 0; age-- {
		x := float64(age) / 40
		report := protocol.ResourceReport{IntervalMs: 10000, Machine: protocol.MachineReport{Cores: 16, MachineLoad: protocol.MachineLoad{
			Load1: 3 + 2.5*math.Sin(x), Load5: 3 + 2*math.Sin(x-0.3), Load15: 3 + 1.5*math.Sin(x-0.6),
			MemoryTotalBytes: 64 << 30, MemoryAvailableBytes: int64((30 + 12*math.Cos(x/2)) * (1 << 30)), MemoryPressure: protocol.PressureNormal}},
			SessionsRunning: 2 + age%3, Capacity: protocol.Capacity{Available: true, Reasons: []string{}}}
		raw, _ := json.Marshal(report)
		if _, err := w.st.RecordHeartbeat(ctx, beta.ID, store.Heartbeat{Epoch: beta.Epoch, Report: raw, ReportAgeMs: int64(age) * 60_000}); err != nil {
			t.Fatal(err)
		}
	}
}

// panelShot writes a screenshot of the Stats panel, with the page's sticky bars hidden while it is taken.
func (w *statsWorld) panelShot(ctx context.Context, name string) {
	bars := func(v string) chromedp.Action[chromedp.Void] {
		return chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
			_, err := evaluate[any](`document.querySelectorAll('.topbar, .nav, .tabbar').forEach(function (e) { e.style.visibility = '`+v+`'; })`)(ctx, t)
			return err
		})
	}
	if err := chromedp.Do(ctx, bars("hidden")); err != nil {
		w.t.Fatal(err)
	}
	panel, err := chromedp.Run(ctx, chromedp.Screenshot(chromedp.CSS(".stats-panel")))
	if err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(name, panel, 0o644); err != nil {
		w.t.Fatal(err)
	}
	if err := chromedp.Do(ctx, bars("")); err != nil {
		w.t.Fatal(err)
	}
}

// statsRequests counts the stats requests of the Stats panel that the console received since mark. The resource ring
// is the Health panel's and is counted apart (ringRequests).
func (w *statsWorld) statsRequests(mark int) int {
	n := 0
	for _, s := range w.rec.since(mark) {
		if strings.HasPrefix(s.Path, "/v1/stats/") && !strings.HasSuffix(s.Path, "/resources") {
			n++
		}
	}
	return n
}

// The machine's and the project's Stats panels, in a real browser at a desk's and a phone's width: they read their
// range lazily and once, draw their tiles, charts and tables, scroll nothing sideways, and throw no error.
func TestTheStatsPanelsInABrowser(t *testing.T) {
	path := chromium(t)
	w := newStatsWorld(t)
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
		t.Run(size.name, func(t *testing.T) {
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
			httpOnly := true
			emulate := chromedp.EmulateViewport(size.width, size.height)
			if size.mobile {
				emulate = chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile, chromedp.EmulateScale(2))
			}
			if err := chromedp.Do(ctx, emulate, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
				_, err := cdp.Call(ctx, t, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
					Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			})); err != nil {
				t.Fatal(err)
			}
			pages := []struct{ name, hash, wait string }{
				{"machine", "#/machines/" + w.machine.ID, ".stats-panel .stats-block table"},
				{"project", "#/projects/" + w.project.ID + "?tab=activity", ".stats-panel .stats-block table"},
			}
			for _, pg := range pages {
				mark := w.rec.count()
				if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/"+pg.hash), chromedp.WaitVisible(chromedp.CSS(".stats-panel")),
					poll(`document.fonts.status === 'loaded' && window.LabLive?.status() === 'live'`)); err != nil {
					t.Fatalf("%s page: %v", pg.name, err)
				}
				inView, err := chromedp.Run(ctx, evaluate[bool](`(function(){var r=document.querySelector('.stats-panel').getBoundingClientRect();return r.top < innerHeight;})()`))
				if err != nil {
					t.Fatal(err)
				}
				// The machine page draws its panel where it stays; the project page's Activity tab draws it at its top.
				if pg.name == "machine" && !inView && w.statsRequests(mark) != 0 {
					t.Errorf("%s: the panel read %d times before it came into view", pg.name, w.statsRequests(mark))
				}
				if err := chromedp.Do(ctx, chromedp.ScrollIntoView(chromedp.CSS(".stats-panel")),
					chromedp.WaitVisible(chromedp.CSS(pg.wait)), poll(`Array.from(document.querySelectorAll('.stats-panel .stat-value')).every(e => e.textContent !== '…')`)); err != nil {
					t.Fatalf("%s panel: %v", pg.name, err)
				}
				// The project page's header reads the week once for its state line, before the tab draws the panel.
				want := 1
				if pg.name == "project" {
					want = 2
				}
				if got := w.statsRequests(mark); got != want {
					t.Errorf("%s: %d stats requests after it came into view, want %d", pg.name, got, want)
				}
				type checked struct {
					Sideways bool     `json:"sideways"`
					Tiles    []string `json:"tiles"`
					Blocks   []string `json:"blocks"`
					Ranges   int      `json:"ranges"`
				}
				check, err := chromedp.Run(ctx, evaluate[checked](`(function(){
					var se = document.scrollingElement;
					return {
						sideways: se.scrollWidth > se.clientWidth + 1,
						tiles: [].map.call(document.querySelectorAll('.stats-panel .stat'), function(s){ return s.querySelector('.stat-label').textContent + '=' + s.querySelector('.stat-value').textContent; }),
						blocks: [].map.call(document.querySelectorAll('.stats-panel .stats-block > h3, .stats-panel .stats-subtitle'), function(h){ return h.textContent; }),
						ranges: document.querySelectorAll('.stats-ranges .tab').length
					};
				})()`))
				if err != nil {
					t.Fatal(err)
				}
				if check.Sideways {
					t.Errorf("%s at %s scrolls sideways", pg.name, size.name)
				}
				for _, tile := range check.Tiles {
					if strings.HasSuffix(tile, "=…") {
						t.Errorf("%s: a tile is still loading: %s", pg.name, tile)
					}
					if strings.HasPrefix(tile, "Load=") || strings.HasPrefix(tile, "Memory available=") {
						t.Errorf("%s: the Stats panel still has a tile of the Health panel: %s", pg.name, tile)
					}
				}
				if check.Ranges != 3 || len(check.Tiles) < 6 || len(check.Blocks) < 4 {
					t.Errorf("%s: %+v", pg.name, check)
				}
				t.Logf("%s %s: tiles %q; blocks %q", size.name, pg.name, check.Tiles, check.Blocks)
				if shots != "" {
					// From the top, so the sticky bars sit where they belong; and without them for the panel's own shot.
					if err := chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
						_, err := evaluate[any](`window.scrollTo(0, 0)`)(ctx, t)
						return err
					}), poll(`scrollY === 0 && document.fonts.status === 'loaded'`)); err != nil {
						t.Fatal(err)
					}
					png, err := chromedp.Run(ctx, chromedp.FullScreenshot(90))
					if err != nil {
						t.Fatal(err)
					}
					name := filepath.Join(shots, fmt.Sprintf("%s-%s.png", pg.name, size.name))
					if err := os.WriteFile(name, png, 0o644); err != nil {
						t.Fatal(err)
					}
					w.panelShot(ctx, filepath.Join(shots, fmt.Sprintf("%s-%s-panel.png", pg.name, size.name)))
				}
			}

			// Another range reads once; the page's own refresh reads nothing of the stats.
			mark := w.rec.count()
			// A script's click: the sticky top bar may cover the button where the panel scrolled to.
			if err := chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
				_, err := evaluate[any](`__browserClick(document.querySelector('.stats-ranges .tab[data-range="30d"]'))`)(ctx, t)
				return err
			}),
				chromedp.WaitVisible(chromedp.CSS(".stats-panel .stats-block table")), poll(`document.querySelector('.stats-ranges [data-range="30d"]')?.getAttribute('aria-pressed') === 'true' && Array.from(document.querySelectorAll('.stats-panel .stat-value')).every(e => e.textContent !== '…')`)); err != nil {
				t.Fatal(err)
			}
			if got := w.statsRequests(mark); got != 1 {
				t.Errorf("a range change made %d stats requests, want 1", got)
			}
			if shots != "" {
				w.panelShot(ctx, filepath.Join(shots, fmt.Sprintf("project-%s-30d-panel.png", size.name)))
			}
			mark = w.rec.count()
			if _, err := w.st.UpdateProject(t.Context(), w.project.ID, store.ProjectUpdate{Name: new("Usage refresh " + size.name)}, "owner"); err != nil {
				t.Fatal(err)
			}
			if err := chromedp.Do(ctx, poll(`document.querySelector('.phead h1').textContent.includes('Usage refresh `+size.name+`') && Array.from(document.querySelectorAll('.stats-panel .stat-value')).every(e => e.textContent !== '…')`)); err != nil {
				t.Fatal(err)
			}
			if got := w.statsRequests(mark); got != 0 {
				t.Errorf("the page's refresh made %d stats requests", got)
			}
			mu.Lock()
			if len(errs) > 0 {
				t.Errorf("errors in the page: %q", errs)
			}
			mu.Unlock()
		})
	}
}
