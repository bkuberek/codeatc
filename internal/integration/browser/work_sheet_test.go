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

	"github.com/bkuberek/codeatc/internal/store"
)

// ledgerFile is the one-table tracker of the ledger project: a table of units under a heading.
const ledgerFile = "# Plan\n\n## Phase B\n\n| Unit | State | Waits on | Notes |\n|---|---|---|---|\n" +
	"| **B4** Parser rewrite. Then more. | in progress | none | Uses the `lexer` from [the docs](https://example.com/lexer); **fast** path first |\n" +
	"| **B5** Cache | todo | B4 | a \\| b |\n"

// The sheet of a work item renders its body as markdown (work.md, "The Work page"): a task file's headings, checklist,
// table, code, rule and links, and a ledger row as a list of its fields with each value's markdown; in both schemes,
// at a desk's and a phone's size. With ATC_BROWSER_SHOTS set it keeps a screenshot of each sheet.
func TestTheWorkSheetRendersMarkdown(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	// A second project, whose tracker is one table in a file of its checkout.
	ledgerCheckout := t.TempDir()
	if err := os.WriteFile(filepath.Join(ledgerCheckout, "plan.md"), []byte(ledgerFile), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx0 := t.Context()
	ledger, err := w.st.CreateProject(ctx0, store.NewProject{Slug: "ledger", Name: "Ledger", TrackerKind: "files", TrackerRef: "plan.md", TrackerConfig: json.RawMessage(`{"layout":"table"}`),
		TrackerMachineID: w.machine.ID, AllowedMachineIDs: []string{w.machine.ID},
		Repositories: []store.NewRepository{{Slug: "ledger", RepoURL: "git@github.com:example/ledger.git"}}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	home, err := w.st.HomeRepository(ctx0, ledger)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetRepositoryCheckout(ctx0, home.ID, w.machine.ID, ledgerCheckout, "owner"); err != nil {
		t.Fatal(err)
	}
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
	for _, scheme := range []string{"light", "dark"} {
		for _, size := range []struct {
			name          string
			width, height int64
			mobile        bool
		}{{"desk", 1440, 900, false}, {"phone", 390, 844, true}} {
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
				})); err != nil {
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
					time.Sleep(300 * time.Millisecond)
					png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
					if err == nil {
						err = os.WriteFile(filepath.Join(shots, "sheet-"+name+"-"+size.name+"-"+scheme+".png"), png, 0o644)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				// open opens a project's Work page as a list and an item's sheet.
				open := func(projectID, item string) {
					t.Helper()
					if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects/"+projectID+"/work")); err != nil {
						t.Fatal(err)
					}
					waitFor(`document.querySelector('.page-head [data-mode="list"]')`)
					read(`document.querySelector('.page-head [data-mode="list"]').click(), ''`)
					// The row whose ID is the item: another row may name it, as a blocker it waits on.
					row := `[...document.querySelectorAll('.work-list tbody tr')].filter((r) => (r.querySelector('.work-id') || {}).textContent === '` + item + `')`
					waitFor(row + `.length > 0`)
					read(row + `[0].querySelector('td.main').click(), ''`)
					waitFor(`document.querySelector('dialog.work-sheet[open] .work-detail-body')`)
				}

				// A task file: headings, the checklist, a table, code, a rule, an ordered list and safe links.
				open(w.project.ID, "A5-work")
				waitFor(`document.querySelector('dialog.work-sheet .md table')`)
				type look struct {
					H4, H5, Tables, Checks, Pre, Hr, Ol, Bold int
					Cells                                     []string
					Links                                     []string
					Front                                     bool
				}
				var got look
				got, err := chromedp.Run(ctx, chromedp.Evaluate[look](`(function(){
					var d = document.querySelector('dialog.work-sheet .md');
					return { H4: d.querySelectorAll('h4').length, H5: d.querySelectorAll('h5').length, Tables: d.querySelectorAll('table').length,
						Checks: d.querySelectorAll('ul.md-tasks .md-check[role=img]').length, Pre: d.querySelectorAll('pre').length,
						Hr: d.querySelectorAll('hr').length, Ol: d.querySelectorAll('ol li').length, Bold: d.querySelectorAll('b').length,
						Cells: [...d.querySelectorAll('td')].map((c) => c.textContent),
						Links: [...d.querySelectorAll('a')].map((a) => a.getAttribute('href') + ' ' + a.target + ' ' + a.rel),
						Front: d.textContent.indexOf('owner: lab-console-worker-7') >= 0 };
				})()`))
				if err != nil {
					t.Fatal(err)
				}
				if got.H4 != 1 || got.H5 != 1 || got.Tables != 1 || got.Checks != 3 || got.Pre != 1 || got.Hr != 1 || got.Ol != 2 || got.Bold != 0 || got.Front ||
					!slices.Contains(got.Cells, "a | b") || !slices.Equal(got.Links, []string{"https://example.com/work _blank noopener noreferrer"}) {
					t.Errorf("the task file's sheet = %+v", got)
				}
				shoot("task-file")
				read(`document.querySelector('dialog.work-sheet').close(), ''`)

				// A ledger row: its fields, each value's markdown rendered.
				open(ledger.ID, "B4")
				waitFor(`document.querySelector('dialog.work-sheet .work-fields dt')`)
				type fields struct {
					Names                []string
					Code, Strong, Tables int
					Links                []string
				}
				f, err := chromedp.Run(ctx, chromedp.Evaluate[fields](`(function(){
					var dl = document.querySelector('dialog.work-sheet .work-fields');
					return { Names: [...dl.querySelectorAll('dt')].map((d) => d.textContent), Code: dl.querySelectorAll('dd code').length,
						Strong: dl.querySelectorAll('dd strong').length, Tables: document.querySelectorAll('dialog.work-sheet .md table').length,
						Links: [...dl.querySelectorAll('dd a')].map((a) => a.getAttribute('href') + ' ' + a.target + ' ' + a.rel) };
				})()`))
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(f.Names, []string{"Unit", "State", "Waits on", "Notes"}) || f.Code != 1 || f.Strong < 2 || f.Tables != 0 ||
					!slices.Equal(f.Links, []string{"https://example.com/lexer _blank noopener noreferrer"}) {
					t.Errorf("the ledger row's sheet = %+v", f)
				}
				if text := read(`document.querySelector('dialog.work-sheet .work-fields').textContent`); strings.Contains(text, "|---") || strings.Contains(text, "**") {
					t.Errorf("the row shows markdown as text: %q", text)
				}
				shoot("ledger-row")
				mu.Lock()
				defer mu.Unlock()
				if len(errs) > 0 {
					t.Errorf("script errors: %q", errs)
				}
			})
		}
	}
}
