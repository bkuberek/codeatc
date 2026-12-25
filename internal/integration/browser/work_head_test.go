//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/store"
)

func headGit(t *testing.T, checkout string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", checkout, "-c", "user.name=Example", "-c", "user.email=owner@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// A real checkout feeds the real reader, relay, and browser. Both badge causes and
// the session-tip fallback are visible on cards and in the asynchronously loaded sheet.
func TestWorkHeadAndStaleBadge(t *testing.T) {
	browser := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	checkout := t.TempDir()
	headGit(t, checkout, "init", "-b", "main")
	headGit(t, checkout, "commit", "--allow-empty", "-m", "Base")
	headGit(t, checkout, "checkout", "-b", "task")
	headGit(t, checkout, "commit", "--allow-empty", "-m", "Task")
	commit := headGit(t, checkout, "rev-parse", "HEAD")
	headGit(t, checkout, "checkout", "-b", "review")
	headGit(t, checkout, "commit", "--allow-empty", "-m", "Review changed")
	headGit(t, checkout, "checkout", "main")
	headGit(t, checkout, "commit", "--allow-empty", "-m", "Base changed")
	headGit(t, checkout, "branch", "session")
	fallback := headGit(t, checkout, "rev-parse", "main")
	ledger := "# Delivery\n\n| ID | Title | State | Head |\n|---|---|---|---|\n" +
		"| G41 | Launch transaction limits | ready | `task@" + commit + "` |\n" +
		"| G42 | Review the Work view | approved | `review@" + commit + "` |\n" +
		"| G43 | Session branch fallback | in progress | |\n"
	if err := os.WriteFile(filepath.Join(checkout, "ledger.md"), []byte(ledger), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := w.st.CreateProject(t.Context(), store.NewProject{Slug: "delivery", Name: "Delivery", TrackerKind: "files", TrackerRef: "ledger.md", TrackerConfig: json.RawMessage(`{"layout":"table"}`), TrackerMachineID: w.machine.ID, AllowedMachineIDs: []string{w.machine.ID}, Repositories: []store.NewRepository{{Slug: "delivery", RepoURL: "https://github.com/example/repo"}}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	home, err := w.st.HomeRepository(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetRepositoryCheckout(t.Context(), home.ID, w.machine.ID, checkout, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.st.CreateLaunch(t.Context(), store.LaunchRequest{LaunchID: w.st.NewID(), MachineID: w.machine.ID, ProjectID: p.ID, Provider: "claude", Role: "worker", Spec: json.RawMessage(`{"project":{"repository":"delivery"}}`), IssueRef: "G43", Branch: "session", RequestedBy: store.OwnerActor("owner")}); err != nil {
		t.Fatal(err)
	}
	ctx0, cancel0 := context.WithCancel(t.Context())
	defer cancel0()
	w.labd(ctx0)
	cookie := w.signIn()
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, scheme := range []string{"light", "dark"} {
		for _, size := range []struct {
			name          string
			width, height int64
			mobile        bool
		}{{"desk", 1440, 900, false}, {"phone", 390, 844, true}} {
			t.Run(size.name+"-"+scheme, func(t *testing.T) {
				opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(browser), chromedp.NoSandbox, chromedp.WindowSize(int(size.width), int(size.height)))
				alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
				defer cancelAlloc()
				ctx, cancel := chromedp.NewContext(alloc)
				defer cancel()
				viewport := chromedp.EmulateViewport(size.width, size.height)
				if size.mobile {
					viewport = chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile, chromedp.EmulateScale(2))
				}
				httpOnly := true
				if err := chromedp.Do(ctx, viewport, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					if _, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}}); err != nil {
						return err
					}
					_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
					return err
				}), chromedp.Navigate(w.base+"/#/projects/"+p.ID+"/work")); err != nil {
					t.Fatal(err)
				}
				read := func(js string) string {
					t.Helper()
					result, err := chromedp.Run(ctx, chromedp.Evaluate[string](js))
					if err != nil {
						t.Fatal(err)
					}
					return result
				}
				wait := func(js string) {
					t.Helper()
					deadline := time.Now().Add(20 * time.Second)
					for read("String(Boolean("+js+"))") != "true" {
						if time.Now().After(deadline) {
							t.Fatalf("waiting for %s; page=%s", js, read("document.body.innerText"))
						}
						time.Sleep(50 * time.Millisecond)
					}
				}
				shoot := func(name string) {
					t.Helper()
					if shots == "" {
						return
					}
					wait(`document.fonts.status === 'loaded' && document.getAnimations().every(a => a.playState !== 'running')`)
					png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
					if err == nil {
						err = os.WriteFile(filepath.Join(shots, "g4-"+size.name+"-"+scheme+"-"+name+".png"), png, 0o644)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				wait(`document.querySelector('.page-head [data-mode="list"]')`)
				read(`document.querySelector('.page-head [data-mode="list"]').click(), ''`)
				wait(`document.querySelectorAll('.work-list .work-head-commit').length === 3 && document.querySelectorAll('.work-list .work-head-commit .badge-warn').length === 2`)
				if !strings.Contains(read(`document.querySelector('.work-list').innerText`), fallback[:12]) {
					t.Fatal("session tip missing")
				}
				if size.mobile {
					shoot("list")
					read(`[...document.querySelectorAll('.work-list tbody tr')].find(r => r.querySelector('.work-id').textContent === 'G42').querySelector('td.main').click(), ''`)
				} else {
					read(`document.querySelector('.page-head [data-mode="board"]').click(), ''`)
					wait(`document.querySelectorAll('.work-card .work-head-commit').length === 3`)
					shoot("cards")
					read(`document.querySelector('.work-card[data-item="G42"]').click(), ''`)
				}
				wait(`document.querySelector('dialog.work-sheet .work-fields') && document.querySelector('dialog.work-sheet .work-head-commit .badge-warn')`)
				if !strings.Contains(read(`document.querySelector('dialog.work-sheet').innerText`), "branch tip no longer matches") {
					t.Fatal("stale reason absent from sheet")
				}
				if read(`String(document.documentElement.scrollWidth <= innerWidth)`) != "true" {
					t.Fatal("page overflows")
				}
				shoot("sheet")
			})
		}
	}
}
