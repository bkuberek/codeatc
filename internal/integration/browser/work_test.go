//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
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

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/console/metrics"
	"github.com/bkuberek/codeatc/internal/console/notifications"
	"github.com/bkuberek/codeatc/internal/console/requests"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/console/webui"
	"github.com/bkuberek/codeatc/internal/console/work"
	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	labdwork "github.com/bkuberek/codeatc/internal/daemon/work"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// workWorld is a console with the work module, a machine whose stand-in labd serves work relays with the real reader
// over a disposable checkout of task files, and a project on it with sessions.
type workWorld struct {
	*world
	machine store.Machine
	project store.Project
	client  *link.Client
}

func newWorkWorld(t *testing.T, opts ...store.Option) *workWorld {
	return newWorkWorldWithOptions(t, nil, opts...)
}

func newWorkWorldWithOptions(t *testing.T, workOpts []work.Option, opts ...store.Option) *workWorld {
	return newWorkWorldConfigured(t, workOpts, nil, opts...)
}

func newWorkWorldConfigured(t *testing.T, workOpts []work.Option, coordinatorOpts []coordinators.Option, opts ...store.Option) *workWorld {
	t.Helper()
	st := storetest.New(t, append([]store.Option{store.WithIDGenerator(fixedIDs())}, opts...)...)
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
		console.WithModules(metrics.New(), notifications.New(), term, msgs, coordinators.New(term, coordinatorOpts...), requests.New(msgs),
			work.New(append([]work.Option{work.WithTiming(10*time.Second, 2*time.Second, time.Second)}, workOpts...)...), webui.New()))
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{next: con.Handler()}
	srv := &http.Server{Handler: rec, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close(); con.Close() })
	return &workWorld{world: &world{t: t, st: st, base: base, addr: ln.Addr().String(), rec: rec}}
}

// The task files of the disposable checkout: one file per task in each form the reader takes, with a body that tries
// what a hostile tracker might.
var taskFiles = map[string]string{
	"A5-work.md": "---\nstatus: in progress\nowner: lab-console-worker-7\npriority: 1\nlabels: [ui, work]\n---\n# A5 Work view\n\n- [x] specs\n- [x] labd readers\n- [ ] browser test\n\n" +
		"## Plan\n\nThe view reads the tracker **while someone looks**, as [the spec](https://example.com/work) says.\n\n" +
		"| Step | Who | Done |\n|:---|---|:-:|\n| Specs | `alpha` | yes |\n| Readers | **worker** | yes |\n| Browser test | a \\| b | no |\n\n" +
		"### Code\n\n```go\nfunc main() { fmt.Println(\"<b>not bold</b>\") }\n```\n\n---\n\n1. first\n2. second\n",
	"A4-stats.md":        "# A4 Stats panels\n\n**Status: Done December 20, 2026.**\n",
	"F2-file-browser.md": "---\nstatus: queued\npriority: 2\ndepends_on: [A5-work]\n---\n# F2 File browser\n",
	"D1-private-repo.md": "---\nstatus: ready\npriority: 1\n---\n# D1 Private repository\n\nMove the findings out of the public specs.\n",
	"E1-github.md":       "---\nstatus: deferred\ndepends_on: [W1-credentials]\n---\n# E1 GitHub reader\n",
	"B2-sqlite.md":       "# B2 SQLite twin\n\nStatus: blocked\n\nWaits on the migration audit.\n",
	"A6-review.md":       "---\nstatus: in review\npriority: 0\nlabels: [review]\n---\n# A6 Review the release\n\n<script>document.title='pwned'</script>\n\n[a link](javascript:alert(1)) and [docs](https://example.com/docs)\n\n![tracker image](https://example.com/beacon.png)\n\n**Bold** and `code`.\n",
	"T9-coordinators.md": "# T9 Coordinators\n\nBranch: impl/t9\n",
	"C3-ledger.md":       "---\nstatus: ready\npriority: 3\n---\n# C3 Ledger layout\n",
}

func (w *workWorld) seed(checkout string) {
	t, ctx := w.t, w.t.Context()
	for name, text := range taskFiles {
		path := filepath.Join(checkout, "odd", "tasks", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	now := w.st.Now()
	grant, err := w.st.CreateJoinGrant(ctx, store.JoinGrant{ID: w.st.NewID(), SecretDigest: "s-alpha", MachineName: "alpha", CreatedBy: "owner",
		ExpiresAt: now.Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	credential := strings.Repeat("A", 42) + "E"
	m, err := w.st.RegisterMachine(ctx, store.Registration{GrantID: grant.ID, SecretDigest: "s-alpha", MachineID: w.st.NewID(), Name: "alpha",
		OS: "linux", Arch: "amd64", LabdVersion: "0.3.0", CredentialDigest: protocol.Digest(credential)})
	if err != nil {
		t.Fatal(err)
	}
	manifest := json.RawMessage(`{"hostname":"alpha","os":"linux","arch":"amd64","tmux":{"present":true},"providers":[],"features":["work"]}`)
	if m, err = w.st.OpenMachineSession(ctx, m.ID, store.SessionOpen{Protocol: protocol.Version, LabdVersion: "0.3.0", Manifest: manifest}); err != nil {
		t.Fatal(err)
	}
	report, _ := json.Marshal(protocol.ResourceReport{IntervalMs: 10000, Machine: protocol.MachineReport{Cores: 16,
		MachineLoad: protocol.MachineLoad{Load1: 1, MemoryTotalBytes: 64 << 30, MemoryAvailableBytes: 40 << 30, MemoryPressure: protocol.PressureNormal}},
		Capacity: protocol.Capacity{Available: true, Reasons: []string{}}})
	if _, err := w.st.RecordHeartbeat(ctx, m.ID, store.Heartbeat{Epoch: m.Epoch, Report: report}); err != nil {
		t.Fatal(err)
	}
	w.machine = m
	p, err := w.st.CreateProject(ctx, store.NewProject{Slug: "lab-console", Name: "Lab Console", Autonomy: store.AutonomyManual, TrackerKind: "files", TrackerRef: "odd/tasks/*.md",
		TrackerMachineID: m.ID, AllowedMachineIDs: []string{m.ID}, Color: "#2563eb",
		Repositories: []store.NewRepository{{Slug: "lab-console", RepoURL: "git@github.com:example/lab-console.git"}}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	home, err := w.st.HomeRepository(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetRepositoryCheckout(ctx, home.ID, m.ID, checkout, "owner"); err != nil {
		t.Fatal(err)
	}
	w.project = p
	// Two workers: one on A5 with a note, one on A6 by its branch; and a driven session on no item.
	for _, s := range []struct{ issue, branch, provider, state, note string }{
		{"A5-work", "", store.ProviderClaude, "in_review", "PR #61 open"},
		{"", "lab/A6-review", store.ProviderCodex, "", ""},
		{"", "main", store.ProviderClaude, "", ""},
	} {
		lane, _, err := w.st.CreateLaunch(ctx, store.LaunchRequest{LaunchID: w.st.NewID(), MachineID: m.ID, ProjectID: p.ID, Provider: s.provider,
			Role: store.RoleWorker, Spec: json.RawMessage(`{"prompt":"x"}`), IssueRef: s.issue, Branch: s.branch, RequestedBy: store.OwnerActor("owner")})
		if err != nil {
			t.Fatal(err)
		}
		if s.state != "" {
			if _, _, err := w.st.ReportProgress(ctx, lane.LaneID, store.Progress{State: s.state, Note: s.note}); err != nil {
				t.Fatal(err)
			}
		}
	}
	client, err := link.New(link.ServerLink{URL: w.base})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	w.client = client.WithIdentity(m.ID, credential)
}

// labd serves every work relay desired state names, with the real reader, until the test ends.
func (w *workWorld) labd(ctx context.Context, overrides ...labdwork.Env) {
	env := labdwork.Env{Rules: attachpath.Rules{GOOS: runtime.GOOS}}
	if len(overrides) > 0 {
		env = overrides[0]
	}
	served := map[string]bool{}
	finished := make(chan string, 64)
	go func() {
		for ctx.Err() == nil {
			for draining := true; draining; {
				select {
				case id := <-finished:
					delete(served, id)
				default:
					draining = false
				}
			}
			d, err := w.client.Desired(ctx, w.machine.Epoch, 0)
			if err != nil && ctx.Err() == nil {
				w.t.Logf("labd: desired state: %v", err)
			}
			if err == nil {
				for _, item := range d.Relays {
					if item.Kind != protocol.RelayWork || served[item.RelayID] {
						continue
					}
					conn, err := w.client.DialRelay(ctx, w.machine.Epoch, item.RelayID)
					if err != nil {
						w.t.Logf("labd: relay: %v", err)
						continue
					}
					served[item.RelayID] = true
					go func() {
						defer func() {
							select {
							case finished <- item.RelayID:
							case <-ctx.Done():
							}
						}()
						defer func() { _ = conn.CloseNow() }()
						labdwork.Serve(ctx, conn, item.Work.Once, func() (labdwork.Reader, error) {
							return labdwork.NewReader(*item.Work, env)
						}, labdwork.Timing{Every: time.Second})
					}()
				}
			}
			select {
			case <-ctx.Done():
			case <-time.After(200 * time.Millisecond):
			}
		}
	}()
}

// The Work view at a desk's and a phone's size: the board and the list with the tracker's items and the sessions on
// them, the ready queue, an item's sheet with a hostile body rendered safe, the project list's summary, and the
// tracker's Settings with Test connection.
func TestTheWorkViewInABrowser(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	labdCtx, stopLabd := context.WithCancel(context.Background())
	defer stopLabd()
	w.labd(labdCtx)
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
	}{{"wide", 2560, 1440, false}, {"desk", 1440, 900, false}, {"phone", 390, 844, true}} {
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
			httpOnly := true
			emulate := chromedp.EmulateViewport(size.width, size.height)
			if size.mobile {
				emulate = chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile, chromedp.EmulateScale(2))
			}
			if err := chromedp.Do(ctx, emulate, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
				if _, err := cdp.Call(ctx, t, emulation.SetCPUThrottlingRate, emulation.SetCPUThrottlingRateParams{Rate: 4}); err != nil {
					return err
				}
				_, err := cdp.Call(ctx, t, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
					Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			})); err != nil {
				t.Fatal(err)
			}
			eval := func(js string) {
				t.Helper()
				if err := chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					_, err := evaluate[any](js)(ctx, tg)
					return err
				})); err != nil {
					t.Fatal(err)
				}
			}
			// wait waits for a selector, and on a timeout says what the page shows instead.
			wait := func(sel string) {
				t.Helper()
				checkPoll(ctx, t, `!!document.querySelector(`+jsString(sel)+`) && document.querySelector(`+jsString(sel)+`).getClientRects().length > 0 && getComputedStyle(document.querySelector(`+jsString(sel)+`)).visibility !== 'hidden'`)
			}
			waitFor := bindPoll(ctx, t)
			// settle waits until no animation runs, so a shot never catches a dialog mid-transition.
			settle := func() {
				t.Helper()
				checkPoll(ctx, t, `document.getAnimations().every(a => a.playState !== "running" || a.effect?.getComputedTiming().iterations === Infinity)`)
			}
			shot := func(name string) {
				t.Helper()
				if shots == "" {
					return
				}
				settle()
				capture := chromedp.FullScreenshot(90)
				if name == "detail" {
					capture = chromedp.CaptureScreenshot() // the sheet over the page, as it is seen
				}
				png, err := chromedp.Run(ctx, capture)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(shots, "work-"+size.name+"-"+name+".png"), png, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			// The project's page links to its Work page, which is the page's full width.
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects/"+w.project.ID)); err != nil {
				t.Fatal(err)
			}
			wait(".project-tabs")
			eval(`__browserClick(document.querySelector('.project-tabs [data-tab="work"]'))`)
			// A manual project's ready queue is a strip, closed until opened, with a launch per item.
			wait("details.work-ready > summary")
			if strip, err := chromedp.Run(ctx, evaluate[string](`(function(){ var d = document.querySelector('details.work-ready');
				return d.open + ' ' + d.querySelector('summary').textContent; })()`)); err != nil || strip != "false Ready (2)" {
				t.Errorf("the ready strip = %q, %v", strip, err)
			}
			eval(`__browserClick(document.querySelector('details.work-ready > summary'))`)
			wait(".work-ready-list li")
			if href, err := chromedp.Run(ctx, evaluate[string](`location.hash + ' ' + document.querySelector('main').classList.contains('wide')`)); err != nil ||
				href != "#/projects/"+w.project.ID+"/work true" {
				t.Errorf("the Work page = %q, %v", href, err)
			}
			waitFor(`document.querySelectorAll('.work-card .work-id, .work-list tbody .work-id').length === ` + fmt.Sprint(len(taskFiles)))
			type page struct {
				Mode     string   `json:"mode"`
				Cards    []string `json:"cards"`
				Columns  []string `json:"columns"`
				Ready    []string `json:"ready"`
				Chips    []string `json:"chips"`
				Notes    []string `json:"notes"`
				Free     string   `json:"free"`
				Sideways bool     `json:"sideways"`
			}
			read := func() page {
				t.Helper()
				got, err := chromedp.Run(ctx, evaluate[page](`(function(){
					var se = document.scrollingElement;
					function texts(sel) { return [].map.call(document.querySelectorAll(sel), function (n) { return n.textContent.trim(); }); }
					return {
						mode: document.querySelector('.work-board') ? 'board' : (document.querySelector('.work-list') ? 'list' : ''),
						cards: texts('.work-card .work-id, .work-list tbody .work-id'),
						columns: texts('.work-col h3'),
						ready: texts('.work-ready-list .work-id'),
						chips: texts('.work-board .work-chip a, .work-list .work-chip a'),
						notes: texts('.work-note'),
						free: (document.querySelector('.work-free summary') || {}).textContent || '',
						sideways: se.scrollWidth > se.clientWidth + 1
					};
				})()`))
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			got := read()
			wantMode := "board"
			if size.mobile {
				wantMode = "list"
			}
			if got.Mode != wantMode || len(got.Cards) != len(taskFiles) || got.Sideways {
				t.Fatalf("first view = %+v", got)
			}
			if !slices.Equal(got.Ready, []string{"D1-private-repo", "C3-ledger"}) {
				t.Errorf("ready = %q", got.Ready)
			}
			if len(got.Chips) != 2 || !slices.ContainsFunc(got.Notes, func(n string) bool { return strings.Contains(n, "in review — PR #61 open") }) {
				t.Errorf("chips %q, notes %q", got.Chips, got.Notes)
			}
			if !slices.Contains(got.Notes, "also waits on: W1-credentials") {
				t.Errorf("the unresolved dependency is no note: %q", got.Notes)
			}
			if !strings.Contains(got.Free, "Sessions on no item (1)") {
				t.Errorf("free sessions = %q", got.Free)
			}
			// checkBoard: on the board a chip stays one line, its handle cut with an ellipsis and whole in its title; a
			// board wider than the page fades at its edge and scrolls.
			checkBoard := func() {
				t.Helper()
				type chipLook struct {
					Lines             bool
					Title             string
					Overflow, Visible bool
				}
				look, err := chromedp.Run(ctx, evaluate[chipLook](`(function(){
					var b = document.querySelector('.work-board');
					var a = b.querySelector('.work-chip-name');
					var chip = a.closest('.work-chip');
					var lh = parseFloat(getComputedStyle(a).lineHeight) || 16;
					var over = b.scrollWidth > b.clientWidth + 1;
					return { Lines: chip.getBoundingClientRect().height > 2 * lh, Title: a.title,
						Overflow: over, Visible: !over || b.closest('.work-board-frame').classList.contains('more-right') };
				})()`))
				if err != nil {
					t.Fatal(err)
				}
				if look.Lines || !strings.HasPrefix(look.Title, "lab-console-worker-") || !look.Visible {
					t.Errorf("the board's chips and edge = %+v", look)
				}
				t.Logf("board overflows: %v", look.Overflow)
			}
			if got.Mode == "board" {
				checkBoard()
			}
			shot(got.Mode)

			// The other mode.
			other := "list"
			if got.Mode == "list" {
				other = "board"
			}
			eval(`__browserClick(document.querySelector('.page-head [data-mode="` + other + `"]'))`)
			if other == "board" {
				wait(".work-board")
			} else {
				wait(".work-list")
			}
			if again := read(); again.Mode != other || again.Sideways {
				t.Errorf("after switching to %s: %+v", other, again)
			} else if other == "board" {
				// State totals are unchanged when the board repeats its columns for each lane.
				totals := map[string]int{}
				for _, column := range again.Columns {
					split := strings.LastIndexByte(column, ' ')
					if split < 0 {
						t.Fatalf("column has no count: %q", column)
					}
					count, err := strconv.Atoi(column[split+1:])
					if err != nil {
						t.Fatal(err)
					}
					totals[column[:split]] += count
				}
				for name, want := range map[string]int{"Backlog": 2, "To do": 2, "In progress": 1, "Blocked": 1, "In review": 1, "Done": 1, "Unknown": 1} {
					if totals[name] != want {
						t.Errorf("%s total = %d, want %d", name, totals[name], want)
					}
				}
			}
			if other == "board" {
				checkBoard()
			}
			shot(other)

			// The radar: an option per item the columns show, a caption, the keyboard's card, and Enter for the sheet.
			eval(`__browserClick(document.querySelector('.page-head [data-mode="radar"]'))`)
			wait(".work .radar-scope canvas")
			type radarLook struct {
				Options        int
				Caption, First string
				Pressed        bool
			}
			rl, err := chromedp.Run(ctx, evaluate[radarLook](`(function(){
				var o = document.querySelectorAll('.work .radar-scope [role=option]');
				return { Options: o.length, Caption: document.querySelector('.work figcaption').textContent, First: o.length ? o[0].textContent : '',
					Pressed: document.querySelector('.page-head [data-mode="radar"]').getAttribute('aria-pressed') === 'true' };
			})()`))
			if err != nil || rl.Options != len(taskFiles) || !strings.HasPrefix(rl.Caption, fmt.Sprintf("%d items in ", len(taskFiles))) || !rl.Pressed {
				t.Errorf("the radar = %+v, %v", rl, err)
			}
			// The caption is the screen reader's: a box of at most 1x1 px, the figure's last child, and the scope's description. The
			// head says the same count in its own words, with no line under it while every item is shown.
			if got, err := chromedp.Run(ctx, evaluate[string](`(() => { const c = document.querySelector('.work figcaption'), r = c.getBoundingClientRect(), f = document.querySelector('.work figure.radar');
				return [r.width <= 1 && r.height <= 1, c === f.lastElementChild, !document.querySelector('.radar-panel').contains(c), document.querySelector('.radar-scope').getAttribute('aria-describedby') === c.id].join(); })()`)); err != nil || got != "true,true,true,true" {
				t.Errorf("the caption is hidden, last, outside the panel and the scope's description = %s, %v", got, err)
			}
			groupsOf := regexp.MustCompile(`^[0-9]+ items in ([0-9]+) groups?`).FindStringSubmatch(rl.Caption)
			if groupsOf == nil {
				t.Fatalf("the caption names no groups: %q", rl.Caption)
			}
			headTitle := fmt.Sprintf("%d items · %s groups", len(taskFiles), groupsOf[1])
			if groupsOf[1] == "1" {
				headTitle = fmt.Sprintf("%d items · 1 group", len(taskFiles))
			}
			waitFor(`document.querySelector('.radar-panel-head .radar-panel-title').textContent === ` + jsString(headTitle) + ` && document.querySelector('.radar-panel-sub').hidden`)
			waitFor(`document.querySelector('.radar-toolbar .work-filters') && document.querySelector('.radar-toolbar-toggle[aria-expanded=false]')`)
			// The frame's layout, the bar's place and the square's side are those the rule gives for its measured width and height.
			waitFor(radarRuleHolds("work"))
			waitFor("(" + barClearOfCircle + ").length === 0")
			waitFor("(" + radarControlSizes + ").length === 0")
			if size.width >= 1100 {
				// A desk has the square at the left of the frame, after its bar, and the panel beside it, within the frame.
				waitFor(`(() => { var f = document.querySelector('.radar-frame').getBoundingClientRect(), s = document.querySelector('.radar-scope').getBoundingClientRect(), b = document.querySelector('.radar-bar').getBoundingClientRect(), p = document.querySelector('.radar-panel').getBoundingClientRect(); return Math.abs(Math.min(s.left, b.left)-f.left) < 2 && p.width >= 350 && p.right <= f.right + 1 && s.bottom <= innerHeight - 20; })()`)
			}
			// The readout counts the shown items by state with the Work radar's words, and a pressed count spotlights its state.
			radarDriver{t: t, read: func(js string) string {
				t.Helper()
				out, err := chromedp.Run(ctx, evaluate[string](js))
				if err != nil {
					t.Fatalf("%s: %v", js, err)
				}
				return out
			}, waitFor: waitFor, press: func(key string) {
				t.Helper()
				if err := chromedp.Do(ctx, chromedp.KeyEvent(key)); err != nil {
					t.Fatal(err)
				}
			}}.checkReadout([]string{"warn:1", "info:1", "ok:1", "idle:2", "faint:3", "done:1"}, "warn", "B2-sqlite", "#ffb547", "A5-work", size.name != "phone", 3.6)
			waitFor(`document.querySelectorAll('.radar-item').length === ` + fmt.Sprint(len(taskFiles)))
			if size.mobile {
				waitFor(`document.querySelector('.work-head').getBoundingClientRect().height < 180`)
			}

			if groups, err := chromedp.Run(ctx, evaluate[string](`Array.from(document.querySelectorAll('.radar-item-group')).map(g => g.dataset.state).join(',')`)); err != nil || groups != "in_review,in_progress,blocked,todo,backlog,done,unknown" {
				t.Errorf("Items state order = %q, %v", groups, err)
			}
			waitFor(`document.querySelector('.radar-item [role=progressbar]') && document.querySelector('.radar-item-session')`)
			waitFor(`document.querySelector('.radar-below') || document.querySelector('.radar-panel').getBoundingClientRect().height <= document.querySelector('.radar-scope').getBoundingClientRect().height + 1`)
			waitFor(`document.querySelector('.radar-items').open && document.querySelector('.radar-reading').open && (document.querySelector('.radar-panel-wide') ? getComputedStyle(document.querySelector('.radar-panel-body')).gridTemplateColumns.split(' ').length === 2 : getComputedStyle(document.querySelector('.radar-panel-body')).gridTemplateColumns.split(' ').length !== 2)`)

			// Row hover selects the corresponding blip in a two-column panel; in a one-column panel, where the card would move
			// the row from under the pointer, it selects nothing and the click does. Arrow-key selection highlights its row.
			eval(`document.querySelector('.radar-item').dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse' }))`)
			if hovered, err := chromedp.Run(ctx, evaluate[string](`(document.querySelector('.radar-panel-wide') ? 'wide ' : 'narrow ') + String(!!document.querySelector('.radar-item[aria-pressed=true]'))`)); err != nil {
				t.Fatal(err)
			} else if hovered == "narrow true" {
				t.Error("a hover over a row of a one-column panel selected it")
			} else if hovered == "narrow false" {
				eval(`document.querySelector('.radar-item').click()`)
			}
			waitFor(`document.querySelector('.radar-item[aria-pressed=true]').dataset.blip === document.querySelector('.radar-item').dataset.blip && document.querySelector('.radar-scope [aria-selected=true]')`)
			eval(`document.querySelector('.radar-scope').focus()`)
			if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.ArrowRight)); err != nil {
				t.Fatal(err)
			}
			waitFor(`document.querySelector('.radar-item[aria-pressed=true]').dataset.blip === document.querySelector('.radar-scope [aria-selected=true]').textContent.split(',')[0]`)
			shot("radar-collapsed")
			eval(`__browserClick(document.querySelector('.radar-toolbar-toggle'))`)
			wait(".radar-toolbar-controls .work-filters")
			shot("radar-open")
			wide, err := chromedp.Run(ctx, evaluate[bool](`Boolean(document.querySelector('.radar-panel-wide'))`))
			if err != nil {
				t.Fatal(err)
			}
			if !wide {
				// Items is open already; closing it is remembered under its own key, and opening it again forgets that.
				eval(`document.querySelector('.radar-panel').open = true`)
				eval(`__browserClick(document.querySelector('.radar-items > summary'))`)
				waitFor(`!document.querySelector('.radar-items').open && JSON.parse(localStorage.getItem('lab-ui-project-work-radar')).itemsClosed === true`)
				eval(`__browserClick(document.querySelector('.radar-items > summary'))`)
				waitFor(`document.querySelector('.radar-items').open && JSON.parse(localStorage.getItem('lab-ui-project-work-radar')).itemsClosed === false`)
				eval(`(() => { var p = document.querySelector('.radar-panel'), i = document.querySelector('.radar-items'); p.scrollTop += i.getBoundingClientRect().top - p.getBoundingClientRect().top - 12; })()`)
				shot("radar-items")
				eval(`document.querySelector('.radar-panel').scrollTop = 0`)
			}

			// A shared state filter narrows the radar and changes the active-filter badge.
			eval(workFilterJS("state", "blocked"))
			waitFor(`document.querySelectorAll('.radar-scope [role=option]').length === 1 && document.querySelectorAll('.radar-item').length === 1 && document.querySelector('.radar-caption').textContent.includes('1 of ') && document.querySelector('.radar-toolbar-toggle').getAttribute('aria-label') === 'Filters, 1 active'`)
			waitFor(`document.querySelector('.radar-panel-sub').textContent === '1 of ` + fmt.Sprint(len(taskFiles)) + ` shown' && !document.querySelector('.radar-panel-sub').hidden`)
			eval(workFilterJS("state"))
			waitFor(`document.querySelectorAll('.radar-scope [role=option]').length === ` + fmt.Sprint(len(taskFiles)) + ` && document.querySelector('.radar-panel-sub').hidden`)
			eval(`__browserClick(document.querySelector('.radar-full'))`)
			waitFor(`document.querySelector('.radar-max .radar-toolbar-toggle[aria-expanded=false]')`)
			waitFor(radarRuleHolds("work"))
			waitFor("(" + barClearOfCircle + ").length === 0")
			if size.mobile {
				eval(`(() => { var b = document.querySelector('.radar-panel-toggle'); if (b.getAttribute('aria-expanded') !== 'true') __browserClick(b); })()`)
				waitFor(`(() => { var s = document.querySelector('.radar-scope').getBoundingClientRect(), p = document.querySelector('.radar-panel').getBoundingClientRect(); return p.top >= s.bottom && p.height > 0 && p.bottom <= innerHeight; })()`)
				shot("radar-full-panel")
				eval(`__browserClick(document.querySelector('.radar-panel-toggle'))`)
			}
			shot("radar-full-collapsed")
			eval(`__browserClick(document.querySelector('.radar-toolbar-toggle'))`)
			wait(".radar-max .work-filters")
			shot("radar-full-open")
			// Rebuilding page content replaces the filter nodes while the lifted frame stays connected.
			eval(`(() => { const d = document.querySelector('.work-filters [data-filter="state"]'); d.querySelector('summary').click(); const box = d.querySelector('input[value="in_review"]'); box.focus(); box.click(); })()`)
			waitFor(`document.querySelector('.radar-max .work-filters') && document.querySelector('.radar-max .radar-toolbar-toggle[aria-expanded=true]') && document.querySelector('.radar-max .work-filters [data-filter="state"]').open && document.activeElement.getAttribute('data-focus-key') === 'work-state:in_review' && document.querySelectorAll('.radar-scope [role=option]').length === 1`)
			// Escape closes the checklist, not full screen.
			if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Escape)); err != nil {
				t.Fatal(err)
			}
			waitFor(`document.querySelector('.radar-max') && !document.querySelector('.work-filters [data-filter="state"]').open && document.activeElement.getAttribute('data-focus-key') === 'work-state'`)
			eval(workFilterJS("state"))
			waitFor(`document.querySelectorAll('.radar-scope [role=option]').length === ` + fmt.Sprint(len(taskFiles)))
			eval(`__browserClick(document.querySelector('.radar-full'))`)
			waitFor(`!document.querySelector('.radar-max') && document.querySelector('.work .radar-frame')`)
			eval(`document.querySelector('.radar-panel').open = true`)
			if size.mobile {
				wait(".radar-panel-body")
			}
			// Needs attention lists the blocked item and the one in review, in that order, each with its glyph and reason, and no owner
			// row: the ledger has no owner item.
			waitFor(`(() => { const rows = [...document.querySelectorAll('.radar-attention > *')]; return rows.length === 2 && !document.querySelector('.radar-attention-owner') &&
				rows.every((r) => r.matches('button.radar-attention-item') && !!r.querySelector('canvas.radar-glyph')) &&
				rows.map((r) => r.querySelector('.radar-attention-name').textContent + ':' + r.querySelector('.radar-attention-reason').textContent).join() === 'B2-sqlite:Blocked,A6-review:In review'; })()`)
			// The attention control names them: plain with the first row on screen, amber while they are off screen; Details stays "Details".
			eval(`document.querySelector('.radar-attention > .radar-attention-item').scrollIntoView({block: 'center'})`)
			waitFor(attentionControlIs("shown") + ` && document.querySelector('.radar-panel-toggle').getAttribute('aria-label') === 'Details'`)
			eval(`window.__details = document.querySelector('.radar-panel-toggle'), window.__attn = document.querySelector('.radar-attention-toggle'), __browserClick(window.__details)`)
			waitFor(`document.querySelector('.radar-panel').hidden && ` + attentionControlIs("waiting") + ` && window.__attn.textContent === '2' && window.__attn.getAttribute('aria-label') === '2 need your attention' && window.__attn.title === '2 need your attention' && document.querySelector('.radar-attention-toggle') === window.__attn && window.__details.getAttribute('aria-label') === 'Details'`)
			// A hidden panel takes no room in any layout: no display, no height, and a Below frame holds only the bar and the square.
			waitFor(`(() => { const p = document.querySelector('.radar-panel'), f = document.querySelector('.work .radar-frame'), s = f.querySelector('.radar-stage');
				if (!p.hidden || getComputedStyle(p).display !== 'none' || p.getBoundingClientRect().height !== 0) return false;
				return !f.classList.contains('radar-below') || Math.abs(f.getBoundingClientRect().bottom - s.getBoundingClientRect().bottom) <= 1; })()`)
			eval(`__browserClick(window.__details)`)
			waitFor(`!document.querySelector('.radar-panel').hidden && getComputedStyle(document.querySelector('.radar-panel')).display !== 'none' && window.__details.getAttribute('aria-label') === 'Details'`)
			eval(`document.querySelector('.radar-attention > .radar-attention-item').scrollIntoView({block: 'center'})`)
			waitFor(attentionControlIs("shown"))
			if got, err := chromedp.Run(ctx, evaluate[bool](`(() => { var b = document.querySelector('.radar-attention-item'); if (!b) return false; __browserClick(b); const o = document.getElementById(document.querySelector('.radar-scope').getAttribute('aria-activedescendant') || 'none'); return !!o && o.textContent.startsWith('B2-sqlite') && !document.querySelector('.radar-card').classList.contains('hidden') && b.getAttribute('aria-pressed') === 'true'; })()`)); err != nil || !got {
				t.Errorf("attention selection = %v, %v", got, err)
			}
			if shots != "" {
				png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(shots, "work-"+size.name+"-radar.png"), png, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			// Nothing waits under a filter that shows only done items: the attention count goes (its name is "Nothing needs your
			// attention"), and with the panel hidden Details opens it on Needs attention, which says so.
			eval(workFilterJS("state", "done"))
			waitFor(`document.querySelector('.radar-attention-empty') && document.querySelector('.radar-attention-toggle') === window.__attn && ` + attentionControlIs("none") + ` && window.__attn.getAttribute('aria-label') === 'Nothing needs your attention'`)
			eval(`__browserClick(window.__details)`)
			waitFor(`document.querySelector('.radar-panel').hidden && ` + attentionControlIs("none"))
			eval(`__browserClick(window.__details)`)
			waitFor(`(() => { const p = document.querySelector('.radar-panel'), n = document.querySelector('.radar-needs').getBoundingClientRect(), e = document.querySelector('.radar-attention-empty');
				return !p.hidden && getComputedStyle(p).display !== 'none' && window.__details.getAttribute('aria-expanded') === 'true' && e.textContent === 'Nothing needs attention.' &&
					n.height > 0 && n.top < innerHeight && n.bottom > 0; })() && ` + attentionControlIs("none"))
			eval(workFilterJS("state"))
			waitFor(`document.querySelectorAll('.radar-scope [role=option]').length === ` + fmt.Sprint(len(taskFiles)) + ` && document.querySelectorAll('.radar-attention > .radar-attention-item').length === 2`)
			eval(`document.querySelector('.radar-panel').scrollTop = 0, scrollTo(0, 0)`)
			eval(`document.querySelector('.work .radar-scope').focus()`)
			if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.ArrowRight)); err != nil {
				t.Fatal(err)
			}
			wait(".work .radar-card:not(.hidden) .rc-name")
			wait(".work .radar-card .rc-head canvas.radar-glyph")
			if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Enter)); err != nil {
				t.Fatal(err)
			}
			wait("dialog.work-sheet")
			eval(`document.querySelector('dialog.work-sheet').close()`)
			eval(`__browserClick(document.querySelector('.page-head [data-mode="` + other + `"]'))`)
			waitFor(`document.querySelector('.work-board, .work-list') && !document.querySelector('.radar-scope')`)

			// A filter: ready only.
			eval(`__browserClick(document.getElementById('work-ready-only'))`)
			waitFor(`document.querySelectorAll('.work-card .work-id, .work-list tbody .work-id').length === 2`)
			if filtered := read(); len(filtered.Cards) != 2 {
				t.Errorf("ready only shows %q", filtered.Cards)
			}
			eval(`__browserClick(document.getElementById('work-ready-only'))`)

			// The hostile item's sheet: its body is text, its javascript: link no link, its image no image.
			eval(`(function(){ var c = [].filter.call(document.querySelectorAll('.work-card, .work-list tbody tr'), function (n) { return n.textContent.indexOf('A6-review') >= 0; })[0]; __browserClick(c.querySelector('td.main') || c); })()`)
			wait("dialog.work-sheet .md")
			type sheet struct {
				Scripts, Images int
				Hrefs           []string
				Title, Body     string
			}
			s, err := chromedp.Run(ctx, evaluate[sheet](`(function(){
				var d = document.querySelector('dialog.work-sheet');
				return { Scripts: d.querySelectorAll('script').length, Images: d.querySelectorAll('img').length,
					Hrefs: [].map.call(d.querySelectorAll('.md a'), function (a) { return a.getAttribute('href'); }), Title: document.title, Body: d.querySelector('.md').textContent };
			})()`))
			if err != nil {
				t.Fatal(err)
			}
			if s.Scripts != 0 || s.Images != 0 || !slices.Equal(s.Hrefs, []string{"https://example.com/docs"}) || s.Title == "pwned" ||
				!strings.Contains(s.Body, "<script>") {
				t.Errorf("the sheet = %+v", s)
			}
			shot("detail")
			eval(`document.querySelector('dialog.work-sheet').close()`)

			// A project with a coordinator has no ready strip: the coordinator launches, and ready items keep their badge.
			// The page counts the project events it receives: Settings, opened below, must not get these two late and
			// rebuild its form under a Test connection that is under way.
			eval(`window.projectEvents = 0; LabLive.subscribe(function (ev) { if (ev.type === 'project.autonomy_changed') window.projectEvents++; })`)
			if _, err := w.st.SetAutonomy(ctx, w.project.ID, store.AutonomySupervised, "owner"); err != nil {
				t.Fatal(err)
			}
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects")); err != nil {
				t.Fatal(err)
			}
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/work")); err != nil {
				t.Fatal(err)
			}
			wait(".work-filters")
			if n, err := chromedp.Run(ctx, evaluate[int](`document.querySelectorAll('.work-ready, .work-ready-list').length`)); err != nil || n != 0 {
				t.Errorf("a supervised project shows %d ready blocks, %v", n, err)
			}
			if _, err := w.st.SetAutonomy(ctx, w.project.ID, store.AutonomyManual, "owner"); err != nil {
				t.Fatal(err)
			}
			checkPoll(ctx, t, `document.querySelector('.work-filters')`, `window.projectEvents === 2`)

			// The project list: the summary the views stored.
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects")); err != nil {
				t.Fatal(err)
			}
			wait(".work-summary")
			summary, err := chromedp.Run(ctx, evaluate[string](`document.querySelector('.work-summary').textContent`))
			if err != nil || !strings.Contains(summary, "1 in progress") || !strings.Contains(summary, "2 ready") {
				t.Errorf("the list's summary = %q, %v", summary, err)
			}
			shot("projects")

			// Settings: the tracker section, and Test connection on the machine.
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects/"+w.project.ID)); err != nil {
				t.Fatal(err)
			}
			wait(".project-tabs")
			wait(".phead-more")
			eval(`window.originalWatch = LabLive.watch; LabLive.watch = function(opts, fn){
			if (opts.types.length === 1 && opts.types[0] === 'project.') window.settingsRefresh = fn;
			return window.originalWatch(opts, fn); };
			window.originalFetch = fetch; window.settingsPatches = []; window.projectReads = 0;
			window.fetch = function(url, options){ if(options && options.method === 'PATCH') window.settingsPatches.push(JSON.parse(options.body)); if(String(url).endsWith('/v1/projects/` + w.project.ID + `') && !(options && options.method && options.method !== 'GET')) window.projectReads++; return window.originalFetch(url, options); };`)
			eval(`__browserClick(document.querySelector('.phead-more'))`)
			wait(`dialog.menu-sheet[open] a.sheet-item[href$="/settings"]`)
			eval(`__browserClick(document.querySelector('dialog.menu-sheet[open] a.sheet-item[href$="/settings"]'))`)
			wait(".tracker-field")
			eval(`(function(){ var b = [].filter.call(document.querySelectorAll('.tracker-field button'), function (b) { return (b.getAttribute('aria-label') || b.textContent) === 'Test connection'; })[0]; b.scrollIntoView(); __browserClick(b); })()`)
			wait(".tracker-seen")
			result, err := chromedp.Run(ctx, evaluate[string](`document.querySelector('.tracker-test').textContent`))
			if err != nil || !strings.Contains(result, "9 items on alpha") {
				t.Errorf("Test connection = %q, %v", result, err)
			}
			// A refresh that reads nothing new keeps the form, and with it the result just shown.
			eval(`window.testNode = document.querySelector('.tracker-test'); window.readsBefore = window.projectReads; window.settingsRefresh()`)
			bindPoll(ctx, t)(`window.projectReads > window.readsBefore`)
			bindPoll(ctx, t)(`document.querySelector('.tracker-test') === window.testNode && window.testNode.textContent.indexOf('9 items on alpha') >= 0`)
			eval(`document.querySelector('.tracker-test').scrollIntoView({block: 'center'})`)
			if shots != "" {
				settle()
				png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(shots, "work-"+size.name+"-settings.png"), png, 0o644); err != nil {
					t.Fatal(err)
				}
			}

			// Settings page saves only changed keys, discards edits, and guards navigation on both sizes.
			poll := bindPoll(ctx, t)
			poll(`document.querySelector('#settings-repositories') && document.querySelector('#settings-folders') && [...document.querySelectorAll('.project-settings-form > .panel')].slice(0,3).map(p=>p.id).join(',') === 'settings-general,settings-repositories,settings-folders'`)
			poll(`document.querySelector('.settings-save').classList.contains('hidden') && getComputedStyle(document.querySelector('.settings-save')).display === 'none'`)
			eval(`location.hash = '#/projects/` + w.project.ID + `/settings?section=tracker'`)
			poll(`document.querySelector('.settings-nav a[data-section="tracker"][aria-current]') !== null`)
			eval(`window.settingsOriginal = document.querySelector('[name="max_workers"]').value;
			var input = document.querySelector('[name="max_workers"]'); input.value = Number(input.value) + 1;
			input.dispatchEvent(new Event('input', {bubbles:true}));`)
			poll(`document.querySelector('.settings-save [role="status"]').textContent === '1 unsaved change'`)
			eval(`window.draftInput = document.querySelector('[name="max_workers"]'); window.settingsRefresh();
			var event = new Event('beforeunload', {cancelable:true}); window.dispatchEvent(event); window.unloadGuarded = event.defaultPrevented;`)
			poll(`window.unloadGuarded && document.querySelector('[name="max_workers"]') === window.draftInput`)

			eval(`window.confirm = function(){ window.guardAsked = true; return false; }; location.hash = '#/projects'`)
			poll(`window.guardAsked && location.hash.includes('/settings')`)
			// A section link retains the draft.
			eval(`__browserClick(document.querySelector('.settings-nav a[data-section="limits"]'))`)
			poll(`document.querySelector('[name="max_workers"]').value === String(Number(window.settingsOriginal) + 1) && document.querySelector('.settings-nav a[data-section="limits"][aria-current]') !== null`)
			eval(`__browserClick(document.querySelector('.settings-save button[type="button"]'))`)
			poll(`document.querySelector('[name="max_workers"]').value === window.settingsOriginal && document.querySelector('.settings-save button[type="submit"]').disabled`)
			eval(`var input = document.querySelector('[name="max_workers"]'); input.value = Number(input.value) + 1;
			input.dispatchEvent(new Event('input', {bubbles:true})); __browserClick(document.querySelector('.settings-save button[type="submit"]'))`)
			poll(`document.querySelector('.settings-save').classList.contains('hidden')`)
			poll(`window.settingsPatches.length === 1 && Object.keys(window.settingsPatches[0]).join(',') === 'max_workers'`)
			// UTF-8 byte counts and field errors stay with the prompt editor.
			eval(`var text = document.querySelector('[name="worker_prompt"]'); text.value = 'é'.repeat(32769); text.dispatchEvent(new Event('input', {bubbles:true}));`)
			poll(`!document.querySelector('[name="worker_prompt"]').checkValidity() && document.querySelector('[name="worker_prompt"]').nextElementSibling.textContent.includes('65,538')`)
			eval(`__browserClick(document.querySelector('.settings-save button[type="button"]'))`)
			poll(`document.querySelector('.settings-save').classList.contains('hidden')`)
			eval(`var input = document.querySelector('[aria-label="Colour as #rrggbb"]'); input.value = 'invalid'; input.dispatchEvent(new Event('input', {bubbles:true})); __browserClick(document.querySelector('.settings-save button[type="submit"]'))`)
			wait(".color-field + .field-error")
			eval(`__browserClick(document.querySelector('.settings-save button[type="button"]'))`)
			poll(`document.querySelector('.settings-save').classList.contains('hidden')`)
			layoutOK, err := chromedp.Run(ctx, evaluate[bool](`document.documentElement.scrollWidth <= innerWidth && document.querySelectorAll('.project-settings-form .panel').length === 13 && (innerWidth <= 720 ? document.querySelector('.page-head h1').innerText === 'Lab Console' && document.querySelector('.settings-phone-crumb').innerText === 'Settings' : document.querySelector('[name="name"]').closest('.field').getBoundingClientRect().top === document.querySelector('[name="home_repository"]').closest('.field').getBoundingClientRect().top)`))
			if err != nil || !layoutOK {
				t.Errorf("settings layout = %v, %v", layoutOK, err)
			}
			settingsShot := func(suffix string) {
				t.Helper()
				if shots == "" {
					return
				}
				png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(shots, "p1-"+size.name+"-settings-page"+suffix+".png"), png, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			// A refresh keeps the owner's scroll: only opening a deep link or a section link positions the page. Inside
			// a panel, not at its top, a refresh that went back to the linked section would move the page. The page has
			// settled from the last rebuild when a section of its navigation is current.
			poll(`document.querySelector('.settings-nav a[aria-current]') !== null`)
			// The refresh rebuilds only when the project changed, so change it, and put it back after the rebuild.
			if _, err := w.st.SetAutonomy(ctx, w.project.ID, store.AutonomySupervised, "owner"); err != nil {
				t.Fatal(err)
			}
			eval(`window.scrollTo(0, document.querySelector('#settings-workers').getBoundingClientRect().top + scrollY + 60);
			window.keptScroll = scrollY; window.formBefore = document.querySelector('.project-settings-form');
			window.refreshFonts = new Promise(function(resolve){window.releaseRefreshFonts=resolve;});
			Object.defineProperty(document.fonts,'ready',{configurable:true,get:function(){return window.refreshFonts;}});
			window.settingsRefresh()`)
			poll(`document.querySelector('.project-settings-form') !== window.formBefore`)
			eval(`window.refreshFrames=0; requestAnimationFrame(function frame(){window.refreshFrames++;if(window.refreshFrames<4)requestAnimationFrame(frame);});`)
			poll(`window.refreshFrames === 4`)
			poll(`document.querySelector('.settings-nav a[aria-current]') === null`)
			eval(`document.querySelector('#settings-coordinator').style.paddingBottom='400px'; window.releaseRefreshFonts()`)
			poll(`document.querySelector('.project-settings-form') !== window.formBefore && document.querySelector('.settings-nav a[aria-current]') !== null`)
			if _, err := w.st.SetAutonomy(ctx, w.project.ID, store.AutonomyManual, "owner"); err != nil {
				t.Fatal(err)
			}
			checkPoll(ctx, t, `Math.abs(scrollY - window.keptScroll) <= 1`, `document.querySelector('.settings-nav a[aria-current]') !== null`)
			eval(`delete document.fonts.ready; document.querySelector('#settings-coordinator').style.removeProperty('padding-bottom')`)
			eval(`window.scrollTo(0, 0)`)
			poll(`scrollY === 0`)
			settingsShot("")
			eval(`var input = document.querySelector('[name="name"]'); input.value += ' edited'; input.dispatchEvent(new Event('input', {bubbles:true}));`)
			poll(`(function(){var bar=document.querySelector('.settings-save'), rect=bar.getBoundingClientRect();return !bar.classList.contains('hidden') && getComputedStyle(bar).transform === 'none' && rect.left === 0 && rect.right === innerWidth && getComputedStyle(bar).backgroundColor === getComputedStyle(document.querySelector('#settings-general')).backgroundColor && parseFloat(document.querySelector('main').style.getPropertyValue('--settings-save-height')) === rect.height;})()`)
			eval(`document.querySelector('.settings-save button[type="submit"]').focus({preventScroll:true})`)
			poll(`document.activeElement === document.querySelector('.settings-save button[type="submit"]')`)
			settingsShot("-dirty")
			eval(`var input = document.querySelector('[name="max_workers"]'); input.value = Number(input.value)+1; input.dispatchEvent(new Event('input',{bubbles:true})); window.scrollTo(0,document.documentElement.scrollHeight)`)
			poll(`document.querySelector('.settings-save [role="status"]').textContent === '2 unsaved changes' && document.querySelector('#settings-memory select').getBoundingClientRect().bottom <= document.querySelector('.settings-save').getBoundingClientRect().top`)
			eval(`__browserClick(document.querySelector('.settings-save button[type="button"]'))`)
			poll(`document.querySelector('.settings-save').classList.contains('hidden')`)
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/settings?section=tracker")); err != nil {
				t.Fatal(err)
			}
			poll(`document.querySelector('.settings-nav a[data-section="tracker"][aria-current]') !== null && document.querySelector('#settings-tracker').getBoundingClientRect().top < innerHeight`)
			eval(`var input = document.querySelector('[name="max_workers"]'); input.value = Number(input.value) + 1;
			input.dispatchEvent(new Event('input', {bubbles:true})); window.confirm = function(){ return true; }; location.hash = '#/projects'`)
			poll(`!document.querySelector('.project-settings-form') && location.hash === '#/projects'`)

			// Hold font readiness while observers run, then change layout before allowing positioning.
			eval(`window.settingsFonts = new Promise(function(resolve){window.releaseSettingsFonts=resolve;});
			Object.defineProperty(document.fonts,'ready',{configurable:true,get:function(){return window.settingsFonts;}});
			location.hash = '#/projects/` + w.project.ID + `/settings?section=tracker'`)
			wait("#settings-tracker")
			eval(`window.fontWaitFrames=0; requestAnimationFrame(function frame(){window.fontWaitFrames++;if(window.fontWaitFrames<4)requestAnimationFrame(frame);});`)
			poll(`window.fontWaitFrames === 4`)
			poll(`location.hash.endsWith('section=tracker') && document.querySelector('#settings-tracker').getBoundingClientRect().top > innerHeight`)
			// The latest request wins even when fonts and the form are not ready for scrolling yet.
			eval(`location.hash = '#/projects/` + w.project.ID + `/settings?section=workers'`)
			poll(`location.hash.endsWith('section=workers')`)
			eval(`document.querySelector('#settings-coordinator').style.paddingBottom='400px'; window.releaseSettingsFonts();`)
			poll(`location.hash.endsWith('section=workers') && document.querySelector('.settings-nav a[data-section="workers"][aria-current]') !== null && document.querySelector('#settings-workers').getBoundingClientRect().top < innerHeight`)
			eval(`delete document.fonts.ready; location.hash='#/projects'`)
			poll(`!document.querySelector('.project-settings-form')`)

			mu.Lock()
			if len(errs) > 0 {
				t.Errorf("errors in the page: %q", errs)
			}
			mu.Unlock()
		})
	}
}
