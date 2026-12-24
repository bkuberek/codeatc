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

// ownerLedger is a ledger with a "Waiting on the owner" table (work.md, "Owner items"): two owner items, units that
// wait on them, one that waits on another unit, one on a courier, and one ready.
const ownerLedger = `# Work ledger

## press-session

| Unit | Waits on | State |
|---|---|---|
| **K1** Print the catalog | the owner: Print budget | blocked |
| **K2** Bind the catalog | K1; the owner: Print budget | blocked |
| **K3** Mail the catalog | the owner: Mailing-list consent | blocked |
| **K4** Ship a sample | the courier: pickup window | blocked |
| **K5** Proof the cover | K6 | blocked |
| **K6** Design the cover | — | ready |

## Waiting on the owner

| Owner item | Decides or does | What waits on it |
|---|---|---|
| **Print budget** | Raise the print budget past its cap | K1, K2 |
| **Mailing-list consent** | Approve the consent text | K3 |
`

// The Work page with owner items: a blocked card shows why (Waiting on you and the owner item's title, its blockers,
// an outside reason), the Waiting on you strip lists the owner items by how many items each unblocks, and Answer opens
// the request inline with the Approvals page's card; answering clears it from the card and the strip. At a desk's and a
// phone's size, in the light and dark themes.
func TestOwnerBlockersOnTheWorkPage(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	checkout := t.TempDir()
	w.seed(checkout)
	write := func(rel, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(checkout, filepath.Dir(rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(checkout, rel), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("docs/ledger.md", ownerLedger)
	ctx0 := t.Context()
	kind, ref, config := "files", "docs/ledger.md", json.RawMessage(`{"layout":"table"}`)
	if _, err := w.st.UpdateProject(ctx0, w.project.ID, store.ProjectUpdate{TrackerKind: &kind, TrackerRef: &ref, TrackerConfig: &config}, "owner"); err != nil {
		t.Fatal(err)
	}
	asker, _, err := w.st.CreateLaunch(ctx0, store.LaunchRequest{LaunchID: w.st.NewID(), MachineID: w.machine.ID, ProjectID: w.project.ID,
		Provider: store.ProviderClaude, Role: store.RoleCoordinator, Spec: json.RawMessage(`{"prompt":"x"}`), RequestedBy: store.OwnerActor("owner")})
	if err != nil {
		t.Fatal(err)
	}
	// ask stores an open request at the owner about the owner item Print budget, as atc ask --item does.
	ask := func() string {
		t.Helper()
		got, err := w.st.CreateRequest(ctx0, store.NewRequest{ID: w.st.NewID(), AskerLaneID: asker.LaneID, AskerGeneration: asker.Generation,
			ProjectID: w.project.ID, Item: "Print budget", Kind: protocol.RequestDecision, Question: "Raise the print budget past its cap?",
			Options: []string{"Raise it", "Keep the cap"}, Detail: "The catalog run needs **two** more batches.", ExpiresAt: w.st.Now().Add(time.Hour).UnixMilli()})
		if err != nil {
			t.Fatal(err)
		}
		return got.Request.ID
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
	for _, run := range []struct {
		name          string
		width, height int64
		mobile        bool
		scheme        string
	}{{"desk-light", 1440, 1000, false, "light"}, {"desk-dark", 1440, 1000, false, "dark"}, {"phone-light", 390, 844, true, "light"}, {"phone-dark", 390, 844, true, "dark"}} {
		t.Run(run.name, func(t *testing.T) {
			// Each run opens a fresh view: the last one's hub closes once nobody looks, and the new one reads the
			// request asked for this run.
			time.Sleep(3 * time.Second)
			requestID := ask()
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox,
				chromedp.WindowSize(int(run.width), int(run.height)))
			alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer cancelAlloc()
			ctx, cancel := chromedp.NewContext(alloc)
			defer cancel()
			var mu sync.Mutex
			var errs []string
			if err := chromedp.Listen(ctx, func(ev any) {
				if e, ok := ev.(*cdpruntime.EventExceptionThrown); ok {
					mu.Lock()
					errs = append(errs, fmt.Sprintf("%s:%d %s", e.ExceptionDetails.URL, e.ExceptionDetails.LineNumber, e.ExceptionDetails.Text))
					mu.Unlock()
				}
			}); err != nil {
				t.Fatal(err)
			}
			httpOnly := true
			emulate := chromedp.EmulateViewport(run.width, run.height)
			if run.mobile {
				emulate = chromedp.EmulateViewport(run.width, run.height, chromedp.EmulateMobile, chromedp.EmulateScale(2))
			}
			if err := chromedp.Do(ctx, emulate, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
				if _, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
					Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: run.scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}}); err != nil {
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
			eval := func(js string) { t.Helper(); read(`(function(){ ` + js + `; return ''; })()`) }
			wait := func(sel string) {
				t.Helper()
				wctx, cancel := context.WithTimeout(ctx, 60*time.Second) // a CI runner under load reads the tracker slowly
				defer cancel()
				if err := chromedp.Do(wctx, chromedp.WaitVisible(chromedp.CSS(sel))); err != nil {
					text, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`(document.querySelector('main') || document.body).innerText.slice(0, 3000)`))
					mu.Lock()
					t.Fatalf("waiting for %s: %v\npage: %s\nerrors: %q", sel, err, text, errs)
				}
			}
			waitFor := func(what, js string) {
				t.Helper()
				for range 200 {
					if read("String("+js+")") == "true" {
						return
					}
					_ = chromedp.Do(ctx, chromedp.Sleep(100*time.Millisecond))
				}
				t.Fatalf("%s never held: %s", what, js)
			}
			shot := func(name string, viewport bool) {
				t.Helper()
				if shots == "" {
					return
				}
				_ = chromedp.Do(ctx, chromedp.Sleep(300*time.Millisecond))
				capture := chromedp.FullScreenshot(90)
				if viewport {
					capture = chromedp.CaptureScreenshot()
				}
				png, err := chromedp.Run(ctx, capture)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(shots, "owner-"+run.name+"-"+name+".png"), png, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/work")); err != nil {
				t.Fatal(err)
			}
			// The columns, on a phone too, so every card is drawn.
			eval(`localStorage.setItem('lab-ui-project-work', JSON.stringify({mode: 'board'}))`)
			if err := chromedp.Do(ctx, chromedp.Reload()); err != nil {
				t.Fatal(err)
			}
			wait("details.work-owner > summary")
			// The view may still hold the last run's snapshot, read before this run's request: Refresh reads again.
			for i := 0; read(`String(!!document.querySelector('.work-card[data-item="K1"] .work-answer'))`) != "true"; i++ {
				if i == 60 {
					t.Fatal("the request on K1 never showed")
				}
				if i%10 == 9 {
					eval(`var b = Array.from(document.querySelectorAll('button')).find(function (x) { return x.getAttribute('aria-label') === 'Refresh'; }); if (b) b.click()`)
				}
				_ = chromedp.Do(ctx, chromedp.Sleep(500*time.Millisecond))
			}

			// The strip: open, the owner items by how many items each unblocks, Answer where a request waits.
			type stripRow struct{ Title, Unblocks, Action string }
			var strip struct {
				Open    bool
				Summary string
				Rows    []stripRow
			}
			if err := json.Unmarshal([]byte(read(`JSON.stringify({open: document.querySelector('details.work-owner').open,
				summary: document.querySelector('details.work-owner > summary').textContent,
				rows: Array.from(document.querySelectorAll('.work-owner-list li')).map(function (li) { return {
					title: li.querySelector('.work-title').textContent, unblocks: li.querySelector('.work-unblocks').textContent,
					action: (li.querySelector('.work-answer, .work-not-asked') || {}).textContent || '' }; })})`)), &strip); err != nil {
				t.Fatal(err)
			}
			wantRows := []stripRow{{"Raise the print budget past its cap", "unblocks 2 items", "Answer"}, {"Approve the consent text", "unblocks 1 item", "Not asked yet"}}
			if !strip.Open || strip.Summary != "Waiting on you (2)" || !slices.Equal(strip.Rows, wantRows) {
				t.Errorf("the strip = %+v", strip)
			}

			// The blocked cards say why.
			reason := func(id string) string {
				return read(`(function(){ var r = document.querySelector('.work-card[data-item="` + id + `"] .work-reason'); return r ? r.textContent : ''; })()`)
			}
			if got := reason("K1"); !strings.Contains(got, "Waiting on you") || !strings.Contains(got, "Raise the print budget past its cap") {
				t.Errorf("K1's reason = %q", got)
			}
			if got := reason("K5"); got != "Waits on K6" || read(`String(!!document.querySelector('.work-card[data-item="K5"] .work-reason [data-item-link="K6"]'))`) != "true" {
				t.Errorf("K5's reason = %q, with a link to K6", got)
			}
			if got := reason("K4"); got != "Waits on the courier: pickup window" {
				t.Errorf("K4's reason = %q", got)
			}
			if got := reason("K6"); got != "" {
				t.Errorf("a ready card has a reason: %q", got)
			}
			// The owner items are in the Blocked column, with their mark.
			if got := read(`(function(){ var c = document.querySelector('.work-col[aria-label="Blocked"] .work-card[data-item="Print-budget"]'); return c ? c.querySelector('.work-owner-mark').textContent : ''; })()`); got != "Ownerunblocks 2 items" {
				t.Errorf("the owner item's card = %q", got)
			}
			if run.mobile {
				eval(`var g = document.querySelector('.work-board'), c = g.querySelector('.work-col[aria-label="Blocked"]');
					g.style.scrollSnapType = 'none'; g.scrollLeft = c.offsetLeft - g.offsetLeft;
					window.scrollTo(0, g.getBoundingClientRect().top + window.scrollY - 70)`)
				shot("board-blocked", true)
				eval(`window.scrollTo(0, 0)`)
			}
			shot("board", false)

			// Answer opens the request inline, with the Approvals page's card: the detail and one button per option.
			eval(`document.querySelector('.work-card[data-item="K1"] .work-answer').click()`)
			wait("dialog.work-answer-sheet .request-card .req-option")
			if got := read(`Array.from(document.querySelectorAll('dialog.work-answer-sheet .req-option')).map(function (b) { return b.textContent; }).join('|')`); got != "Raise it|Keep the cap" {
				t.Errorf("the options = %q", got)
			}
			if got := read(`document.querySelector('dialog.work-answer-sheet .req-detail strong').textContent`); got != "two" {
				t.Errorf("the detail's markdown = %q", got)
			}
			shot("answer", true)
			eval(`document.querySelector('dialog.work-answer-sheet .req-option[data-option="0"]').click()`)
			waitFor("the answer", `(document.querySelector('dialog.work-answer-sheet .req-result') || {}).textContent === 'Answered: Raise it'`)
			// The page shows the answer as the request is sent; the store has it once the route commits.
			for i := 0; ; i++ {
				r, err := w.st.GetRequest(ctx0, requestID)
				if err == nil && r.State == store.RequestAnswered && r.Answer() == "Raise it" {
					break
				}
				if i == 50 {
					t.Fatalf("the stored request = %+v, %v", r, err)
				}
				time.Sleep(100 * time.Millisecond)
			}
			eval(`document.querySelector('dialog.work-answer-sheet').close()`)
			// Answered: the card and the strip no longer offer it.
			waitFor("the answer cleared", `!document.querySelector('.work-card[data-item="K1"] .work-answer') && !document.querySelector('dialog.work-answer-sheet')`)
			if got := read(`document.querySelector('.work-owner-list li .work-not-asked') ? document.querySelector('.work-owner-list li').textContent : ''`); !strings.Contains(got, "Not asked yet") {
				t.Errorf("the strip after the answer = %q", got)
			}
			shot("answered", false)

			// The sheet of a blocked item says why and links its owner item.
			eval(`document.querySelector('.work-card[data-item="K2"] .work-title').click()`)
			wait("dialog.work-sheet .work-sheet-reason")
			if got := read(`document.querySelector('dialog.work-sheet .work-sheet-reason').textContent`); !strings.Contains(got, "Waiting on you") {
				t.Errorf("K2's sheet = %q", got)
			}
			shot("sheet", true)
			eval(`document.querySelector('dialog.work-sheet').close()`)
			// On the radar the owner items are squares, and the legend says so.
			eval(`document.querySelector('.work-head [data-mode="radar"]').click()`)
			eval(`document.querySelector('.radar-panel').open = true; document.querySelector('.radar-reading').open = true`)
			wait(".radar-legend .rl-square")
			shot("radar", true)
			eval(`document.querySelector('.work-head [data-mode="board"]').click()`)
			// Closed by the owner, the strip stays closed after a reload; opened again, it stays open.
			until := func(cond string) {
				t.Helper()
				for i := 0; read(`String(!!(`+cond+`))`) != "true"; i++ {
					if i == 100 {
						t.Fatalf("never true: %s", cond)
					}
					_ = chromedp.Do(ctx, chromedp.Sleep(100*time.Millisecond))
				}
			}
			wait("details.work-owner > summary")
			eval(`document.querySelector('details.work-owner > summary').click()`)
			until(`!document.querySelector('details.work-owner').open && JSON.parse(localStorage.getItem('lab-ui-project-work') || '{}').owner === 'closed'`)
			if err := chromedp.Do(ctx, chromedp.Reload()); err != nil {
				t.Fatal(err)
			}
			wait("details.work-owner > summary")
			if got := read(`String(document.querySelector('details.work-owner').open)`); got != "false" {
				t.Errorf("the strip after a reload: open = %s, want closed", got)
			}
			eval(`document.querySelector('details.work-owner > summary').click()`)
			until(`document.querySelector('details.work-owner').open && JSON.parse(localStorage.getItem('lab-ui-project-work') || '{}').owner === 'open'`)
			mu.Lock()
			defer mu.Unlock()
			if len(errs) > 0 {
				t.Errorf("script errors: %q", errs)
			}
		})
	}
}
