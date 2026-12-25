//go:build browser

package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/console/files"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/console/metrics"
	"github.com/bkuberek/codeatc/internal/console/requests"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/console/webui"
	"github.com/bkuberek/codeatc/internal/console/work"
	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/daemon/browse"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// filesWorld is a console with the files module, a machine whose stand-in labd serves files relays with the real
// handler over a disposable checkout (with a worktree made by Git) and a notes folder, and an owner request whose
// detail names a file of the checkout.
type filesWorld struct {
	*world
	machine  store.Machine
	project  store.Project
	client   *link.Client
	home     string
	checkout string
	request  string
	dataDir  string
}

func newFilesWorld(t *testing.T) *filesWorld {
	t.Helper()
	st := storetest.New(t)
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
		console.WithModules(metrics.New(), term, msgs, coordinators.New(term), requests.New(msgs), work.New(),
			files.New(files.WithTiming(10*time.Second, 2*time.Second, 20*time.Second)), webui.New()))
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{next: con.Handler()}
	srv := &http.Server{Handler: rec, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close(); con.Close() })
	return &filesWorld{world: &world{t: t, st: st, base: base, addr: ln.Addr().String(), rec: rec}, dataDir: cfg.DataDir}
}

// The design the owner is asked to approve: a self-contained page.
const designPage = `<!doctype html>
<html><head><meta charset="utf-8"><title>Approvals, redesigned</title>
<style>
  body { margin: 0; font: 15px/1.5 system-ui, sans-serif; background: #f4f6fb; color: #172033; }
  header { padding: 18px 24px; background: linear-gradient(120deg, #2a4bd3, #6a3fd1); color: #fff; }
  header h1 { margin: 0; font-size: 20px; }
  main { display: grid; gap: 14px; padding: 20px 24px; grid-template-columns: repeat(auto-fill, minmax(240px, 1fr)); }
  .card { background: #fff; border-radius: 12px; padding: 14px 16px; box-shadow: 0 1px 3px rgba(20, 30, 60, .12); }
  .card h2 { margin: 0 0 6px; font-size: 15px; }
  .opts { display: flex; gap: 8px; margin-top: 10px; }
  .opts button { flex: 1; padding: 8px; border: 1px solid #c9d1e6; border-radius: 8px; background: #fff; font: inherit; }
  .opts button.primary { background: #2a4bd3; border-color: #2a4bd3; color: #fff; }
</style></head>
<body><header><h1>Approvals, redesigned</h1><div id="clock">prototype</div></header>
<main>
  <div class="card"><h2>Which store for the ledger?</h2><p>Postgres keeps one database; SQLite keeps the ledger beside the code.</p>
    <div class="opts"><button class="primary">Postgres</button><button>SQLite</button><button>Not now</button></div></div>
  <div class="card"><h2>Ship the Files tab?</h2><p>Read-only, owner-only, nothing stored.</p>
    <div class="opts"><button class="primary">Ship it</button><button>Wait</button></div></div>
  <div class="card"><h2>Check the phone layout</h2><p>Open this page on the phone and compare.</p>
    <div class="opts"><button class="primary">Looks right</button><button>Needs work</button></div></div>
</main>
<script>document.getElementById('clock').textContent = 'prototype · scripts run in the sandbox';</script>
</body></html>`

const planText = "# F2 plan\n\nThe file browser reads a project's roots through `labd`, and stores nothing.\n\n" +
	"## Steps\n\n1. Specs, in [files.md](../docs/specs/files.md) and the [README](../README.md).\n2. The `files` relay.\n3. The Files tab.\n\n" +
	"See also [the design](design.html), and the [Go docs](https://go.dev/doc/).\n\n```go\nfunc main() {}\n```\n"

func (w *filesWorld) seed() {
	t, ctx := w.t, w.t.Context()
	w.home = t.TempDir()
	w.checkout = filepath.Join(w.home, "development", "lab-console")
	notes := filepath.Join(w.home, "notes")
	logo := image.NewRGBA(image.Rect(0, 0, 96, 48))
	for x := range 96 {
		for y := range 48 {
			logo.Set(x, y, color.RGBA{R: uint8(40 + x), G: uint8(75 + y*2), B: 211, A: 255})
		}
	}
	var logoPNG bytes.Buffer
	if err := png.Encode(&logoPNG, logo); err != nil {
		t.Fatal(err)
	}
	put := func(p, text string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(w.checkout, "README.md"), "# Lab Console\n\nThe console of the lab.\n")
	put(filepath.Join(w.checkout, "docs", "plan.md"), planText)
	put(filepath.Join(w.checkout, "docs", "design.html"), designPage)
	put(filepath.Join(w.checkout, "docs", "probe.html"), probe)
	put(filepath.Join(w.checkout, "docs", "specs", "files.md"), "# Files\n\nThe owner's read-only view.\n")
	put(filepath.Join(w.checkout, "assets", "logo.png"), logoPNG.String())
	put(filepath.Join(w.checkout, "cmd", "labd", "main.go"), "package main\n\nimport \"fmt\"\n\n// main says hello.\nfunc main() {\n\tfmt.Println(\"hello\")\n}\n")
	put(filepath.Join(w.checkout, "secrets", ".env"), "TOKEN=do-not-show\n")
	put(filepath.Join(w.checkout, "secrets", "deploy.key"), "do-not-show\n")
	put(filepath.Join(notes, "index.md"), "# Notes\n\nDecisions and context.\n")
	if _, err := exec.LookPath("git"); err == nil {
		for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"commit", "-q", "-m", "init"},
			{"worktree", "add", "-q", "-b", "impl/f2", filepath.Join(w.home, "development", ".worktrees", "lab-console", "lab-console", "f2-ui")}} {
			cmd := exec.Command("git", append([]string{"-C", w.checkout, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "init.defaultBranch=main"}, args...)...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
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
	manifest := json.RawMessage(`{"hostname":"alpha","os":"linux","arch":"amd64","tmux":{"present":true},"providers":[],"features":["work","folders","files"]}`)
	if m, err = w.st.OpenMachineSession(ctx, m.ID, store.SessionOpen{Protocol: protocol.Version, LabdVersion: "0.3.0", Manifest: manifest}); err != nil {
		t.Fatal(err)
	}
	report, _ := json.Marshal(protocol.ResourceReport{IntervalMs: 10000, Machine: protocol.MachineReport{Cores: 16,
		MachineLoad: protocol.MachineLoad{Load1: 1, MemoryTotalBytes: 64 << 30, MemoryAvailableBytes: 40 << 30, MemoryPressure: protocol.PressureNormal}},
		Capacity: protocol.Capacity{Available: true, Reasons: []string{}}})
	if _, err := w.st.RecordHeartbeat(ctx, m.ID, store.Heartbeat{Epoch: m.Epoch, Report: report}); err != nil {
		t.Fatal(err)
	}
	if m, err = w.st.GetMachine(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	w.machine = m
	p, err := w.st.CreateProject(ctx, store.NewProject{Slug: "lab-console", Name: "Lab Console", AllowedMachineIDs: []string{m.ID}, Color: "#2563eb",
		Repositories: []store.NewRepository{{Slug: "lab-console", RepoURL: "git@github.com:example/lab-console.git"}}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	homeRepo, err := w.st.HomeRepository(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetRepositoryCheckout(ctx, homeRepo.ID, m.ID, w.checkout, "owner"); err != nil {
		t.Fatal(err)
	}
	w.project = p
	client, err := link.New(link.ServerLink{URL: w.base})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	w.client = client.WithIdentity(m.ID, credential)
	// The folder, through the owner's route as the Folders panel adds one.
	cookie := w.signIn()
	body := strings.NewReader(fmt.Sprintf(`{"slug":"notes","name":"Notes","purpose":"notes","paths":{%q:%q}}`, m.ID, notes))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+w.addr+"/v1/projects/lab-console/folders", body)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = strings.TrimPrefix(w.base, "http://")
	req.Header.Set("Content-Type", protocol.MediaJSON)
	req.Header.Set("Origin", w.base)
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("folder = %d", resp.StatusCode)
	}

	// A worker in the checkout asks the owner about the design, naming it as a code span.
	pid := 4343
	started := now.UnixMilli()
	asker, _, err := w.st.DiscoverSession(ctx, store.Discovered{MachineID: m.ID, ProjectID: p.ID, Provider: store.ProviderClaude, State: store.StateIdle,
		StateSource: store.StateSourceRegistry, PID: &pid, ProcessStartedAt: &started, CWD: w.checkout, ProviderSessionID: "psid-f2"})
	if err != nil {
		t.Fatal(err)
	}
	id := w.st.NewID()
	if _, err := w.st.CreateRequest(ctx, store.NewRequest{ID: id, AskerLaneID: asker.LaneID, AskerGeneration: asker.Generation,
		Kind: protocol.RequestApproval, Question: "Approve the new Approvals design?", Options: []string{"Approve", "Needs work"},
		Detail: "The prototype is `docs/design.html`; the plan is in `docs/plan.md`.", ExpiresAt: started + time.Hour.Milliseconds()}); err != nil {
		t.Fatal(err)
	}
	w.request = id
}

// labd serves every files relay desired state names, with the real handler and the registry desired state gives.
func (w *filesWorld) labd(ctx context.Context) {
	served := map[string]bool{}
	rules := attachpath.Rules{Home: w.home, GOOS: runtime.GOOS}
	go func() {
		for ctx.Err() == nil {
			d, err := w.client.Desired(ctx, w.machine.Epoch, 0)
			if err == nil {
				for _, item := range d.Relays {
					if item.Kind != protocol.RelayFiles || served[item.RelayID] {
						continue
					}
					served[item.RelayID] = true
					conn, err := w.client.DialRelay(ctx, w.machine.Epoch, item.RelayID)
					if err != nil {
						continue
					}
					projects := d.Projects
					go func() {
						defer func() { _ = conn.CloseNow() }()
						browse.Serve(ctx, conn, browse.Project{ID: item.ProjectID, Registry: func() []protocol.ProjectRef { return projects }, Rules: rules})
					}()
				}
			}
			select {
			case <-ctx.Done():
			case <-time.After(150 * time.Millisecond):
			}
		}
	}()
}

// The Files tab at a desk's and a phone's size: the roots with a Git worktree and a folder, a listing, markdown
// rendered with its relative links, a design running in its sandbox, source with line numbers, an image, refused
// secrets; and a request's code span that opens its file.
func TestTheFilesTabInABrowser(t *testing.T) {
	path := chromium(t)
	w := newFilesWorld(t)
	w.seed()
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
				_, err := cdp.Call(ctx, t, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
					Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			})); err != nil {
				t.Fatal(err)
			}
			eval := func(js string) {
				t.Helper()
				if err := chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					_, err := chromedp.Evaluate[any](js)(ctx, tg)
					return err
				})); err != nil {
					t.Fatal(err)
				}
			}
			text := func(js string) string {
				t.Helper()
				s, err := chromedp.Run(ctx, chromedp.Evaluate[string](js))
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
			wait := func(sel string) {
				t.Helper()
				wctx, cancel := context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
				if err := chromedp.Do(wctx, chromedp.WaitVisible(chromedp.CSS(sel))); err != nil {
					page, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`(document.querySelector('main') || document.body).innerText.slice(0, 3000)`))
					var paths []string
					for _, r := range w.rec.since(0) {
						if strings.Contains(r.Path, "/files") {
							paths = append(paths, fmt.Sprintf("%s %s %d", r.Method, r.Path, r.Status))
						}
					}
					mu.Lock()
					t.Fatalf("waiting for %s: %v\npage: %s\nfiles requests: %q\nerrors: %q", sel, err, page, paths, errs)
				}
			}
			settle := func() {
				t.Helper()
				for range 60 {
					n, err := chromedp.Run(ctx, chromedp.Evaluate[int](`document.getAnimations().filter(function (a) { return a.playState === 'running'; }).length`))
					if err != nil {
						t.Fatal(err)
					}
					if n == 0 {
						return
					}
					_ = chromedp.Do(ctx, chromedp.Sleep(50*time.Millisecond))
				}
				t.Fatal("animations kept running")
			}
			shot := func(name string) {
				t.Helper()
				if shots == "" {
					return
				}
				settle()
				_ = chromedp.Do(ctx, chromedp.Sleep(150*time.Millisecond))
				png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(shots, "files-"+size.name+"-"+name+".png"), png, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			// click waits for and activates the first element whose accessible name starts with name.
			click := func(sel, name string) {
				t.Helper()
				js := fmt.Sprintf(`(function () { var el = Array.prototype.filter.call(document.querySelectorAll(%q), function (e) { return (e.getAttribute('aria-label') || e.textContent).trim().indexOf(%q) === 0; })[0]; if (!el) return 'missing'; el.scrollIntoView({block: 'center'}); el.click(); return 'ok'; })()`, sel, name)
				waitCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
				if err := chromedp.Do(waitCtx, chromedp.Poll[chromedp.Void](`(`+js+`) === 'ok'`)); err != nil {
					t.Fatalf("no %s named %q: %v", sel, name, err)
				}
			}

			// The project's page, on its Files tab: the checkout's root listing.
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects/lab-console?tab=files")); err != nil {
				t.Fatal(err)
			}
			wait(".browse-row")
			wait(`.browse-row[title=""]`)
			roots := text(`Array.prototype.map.call(document.querySelectorAll('.browse-pick select')[1].options, function (o) { return o.textContent; }).join('|')`)
			if !strings.Contains(roots, "lab-console · main") || !strings.Contains(roots, "↳ f2-ui · impl/f2") || !strings.Contains(roots, "notes") {
				t.Errorf("the roots = %q", roots)
			}
			if listed := text(`document.querySelector('.browse-list').innerText`); strings.Contains(listed, ".git") || !strings.Contains(listed, "docs/") {
				t.Errorf("the root's listing = %q", listed)
			}
			eval(`window.scrollTo(0, document.querySelector('.ptab-panel').getBoundingClientRect().top + window.scrollY - 124)`)
			shot("root")

			// A markdown plan, rendered, with its relative links inside the root and the outside one as a plain link.
			click(".browse-row .browse-name", "docs/")
			wait(`.browse-crumbs .crumb + .crumb-sep`)
			click(".browse-row .browse-name", "plan.md")
			wait(".browse-view .md h2, .browse-view .md .md-heading")
			if n := text(`String(document.querySelectorAll('.browse-view .md a.md-rel').length)`); n != "3" {
				t.Errorf("relative links = %s, want 3", n)
			}
			if h := text(`document.querySelector('.browse-view .md a.md-rel').getAttribute('href')`); !strings.Contains(h, "path=docs/specs/files.md") {
				t.Errorf("the first relative link = %s", h)
			}
			if loc := text(`location.hash`); !strings.Contains(loc, "tab=files") || !strings.Contains(loc, "path=docs/plan.md") {
				t.Errorf("the location = %s", loc)
			}
			eval(`window.scrollTo(0, document.querySelector('.ptab-panel').getBoundingClientRect().top + window.scrollY - 124)`)
			shot("markdown")

			// The design, running in its sandbox; its source with line numbers.
			if size.mobile {
				click(".browse-back", "←")
				wait(".browse-row")
			}
			click(".browse-row .browse-name", "design.html")
			wait("iframe.browse-frame")
			if sb := text(`document.querySelector('iframe.browse-frame').getAttribute('sandbox')`); sb != "allow-scripts" {
				t.Errorf("the frame's sandbox = %q", sb)
			}
			_ = chromedp.Do(ctx, chromedp.Sleep(700*time.Millisecond))
			eval(`window.scrollTo(0, document.querySelector('.ptab-panel').getBoundingClientRect().top + window.scrollY - 124)`)
			shot("html")
			click(".seg .btn", "Source")
			wait(".browse-view .file-lines .ln")

			// Source code with line numbers.
			eval(`location.hash = '#/projects/lab-console?tab=files&machine=alpha&root=lab-console&path=cmd/labd/main.go'`)
			wait(".browse-view .file-lines .ln")
			if n := text(`String(document.querySelectorAll('.browse-view .file-lines .ln').length)`); n != "8" {
				t.Errorf("main.go has %s lines, want 8", n)
			}
			eval(`window.scrollTo(0, document.querySelector('.ptab-panel').getBoundingClientRect().top + window.scrollY - 124)`)
			shot("text")

			// An image, and the secrets: listed greyed, never opened.
			eval(`location.hash = '#/projects/lab-console?tab=files&machine=alpha&root=lab-console&path=assets/logo.png'`)
			wait(".browse-view img.browse-image")
			eval(`location.hash = '#/projects/lab-console?tab=files&machine=alpha&root=lab-console&path=secrets'`)
			wait(".browse-row.refused")
			if n := text(`String(document.querySelectorAll('.browse-row.refused').length)`); n != "2" {
				t.Errorf("refused rows = %s, want 2", n)
			}
			click(".browse-row .browse-name", ".env")
			if open := text(`String(!!document.querySelector('.browse-view'))`); open != "false" {
				t.Error("a refused file opened")
			}
			if strings.Contains(text(`document.body.innerText`), "do-not-show") {
				t.Error("a secret reached the page")
			}
			eval(`window.scrollTo(0, document.querySelector('.ptab-panel').getBoundingClientRect().top + window.scrollY - 124)`)
			shot("refused")

			// The notes folder.
			eval(`location.hash = '#/projects/lab-console?tab=files&machine=alpha&root=notes&path=index.md'`)
			wait(".browse-view .md")

			// The request's code span opens the design in the Files view.
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/approvals?request="+w.request)); err != nil {
				t.Fatal(err)
			}
			wait(".req-detail a.path-link")
			if n := text(`String(document.querySelectorAll('.req-detail a.path-link').length)`); n != "2" {
				t.Errorf("path links in the request = %s, want 2", n)
			}
			shot("request")
			eval(`document.querySelector('.req-detail a.path-link').click()`)
			wait("iframe.browse-frame")
			if loc := text(`location.hash`); !strings.Contains(loc, "path=docs/design.html") {
				t.Errorf("the request's link went to %s", loc)
			}
			mu.Lock()
			if len(errs) > 0 {
				t.Errorf("the page threw: %q", errs)
			}
			mu.Unlock()
		})
	}
}

// The hostile artifact of TestAnHTMLArtifactCannotActAsTheOwner, served from a checkout through the Files view's
// frame and its artifact route in a tab of its own: every attempt fails, and nothing is written.
func TestABrowsedHTMLFileCannotActAsTheOwner(t *testing.T) {
	path := chromium(t)
	w := newFilesWorld(t)
	w.seed()
	labdCtx, stopLabd := context.WithCancel(context.Background())
	defer stopLabd()
	w.labd(labdCtx)

	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
	alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
	defer cancelAlloc()
	ctx, cancel := chromedp.NewContext(alloc)
	defer cancel()
	ctx, cancelTimeout := context.WithTimeout(ctx, 120*time.Second)
	defer cancelTimeout()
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

	page := w.base + "/#/projects/lab-console?tab=files&machine=alpha&root=lab-console&path=docs/probe.html"
	if err := chromedp.Do(ctx, chromedp.Navigate(page), chromedp.WaitVisible(chromedp.CSS(`iframe.browse-frame[sandbox="allow-scripts"]`))); err != nil {
		t.Fatalf("the Files view's frame: %v", err)
	}
	w.check(w.frameResults(ctx), true)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	navigated := false
	for !navigated {
		for _, request := range w.rec.since(mark) {
			if request.Method == http.MethodGet && request.Path == "/v1/sessions" && request.FetchSite == "cross-site" {
				navigated = true
				break
			}
		}
		if !navigated {
			select {
			case <-ctx.Done():
				t.Fatal("waiting for sandbox navigation")
			case <-ticker.C:
			}
		}
	}
	if got, err := chromedp.Run(ctx, chromedp.Location()); err != nil || !strings.Contains(got, "path=docs/probe.html") {
		t.Fatalf("the artifact moved the console's page to %s (%v)", got, err)
	}

	tab, cancelTab := chromedp.NewContext(ctx)
	defer cancelTab()
	artifact := w.base + "/v1/projects/lab-console/files/artifact?machine=alpha&root=lab-console&path=docs/probe.html"
	if err := chromedp.Do(tab, chromedp.Navigate(artifact), chromedp.WaitVisible(chromedp.CSS(`body[data-done="1"]`))); err != nil {
		t.Fatalf("the artifact's tab: %v", err)
	}
	raw, err := chromedp.Run(tab, chromedp.Text(chromedp.CSS("#results")))
	if err != nil {
		t.Fatal(err)
	}
	w.check(decode(t, raw), false)

	frameNavigated := false
	for _, s := range w.rec.since(mark) {
		ownPage := s.FetchSite == "same-origin" || s.FetchSite == "none"
		switch {
		case s.Method == http.MethodGet && s.Path == "/v1/sessions" && !ownPage:
			frameNavigated = true
			if s.Cookie || s.Status != http.StatusUnauthorized {
				t.Errorf("the frame's navigation to /v1/sessions: cookie=%v status=%d", s.Cookie, s.Status)
			}
		case !ownPage && s.Cookie:
			t.Errorf("a request from the artifact carried the session cookie: %+v", s)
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
		evs, _ := w.st.EventsAfter(t.Context(), rev, 20)
		t.Errorf("events were written while the artifact ran: %d -> %d %+v", rev, after, evs)
	}
}
