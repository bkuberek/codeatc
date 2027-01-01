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
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, run := range []struct {
		name          string
		width, height int64
		mobile        bool
		scheme        string
	}{{"desk-light", 1440, 1000, false, "light"}, {"desk-dark", 1440, 1000, false, "dark"}, {"phone-light", 390, 844, true, "light"}, {"phone-dark", 390, 844, true, "dark"}} {
		t.Run(run.name, func(t *testing.T) {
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
			// ask opens a request at the owner about the owner item Print budget through the route atcd forwards atc ask
			// --item to, so the console tells the open pages, as it does for a real ask.
			ask := func() string {
				t.Helper()
				got, err := w.client.AskRequest(ctx0, protocol.AskRequest{Epoch: w.machine.Epoch,
					From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: asker.LaneID, Generation: asker.Generation},
					RequestAsk: protocol.RequestAsk{ID: w.st.NewID(), Item: "Print budget", Kind: protocol.RequestDecision, Question: "Raise the print budget past its cap?",
						Options: []string{"Raise it", "Keep the cap"}, Detail: "The catalog run needs **two** more batches.", ExpiresInMs: time.Hour.Milliseconds()}})
				if err != nil {
					t.Fatal(err)
				}
				return got.RequestID
			}
			labdCtx, stopLabd := context.WithCancel(context.Background())
			defer stopLabd()
			w.labd(labdCtx)
			cookie := w.signIn()
			// Each viewport owns its console and tracker, so no earlier snapshot or request is reused.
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
				out, err := chromedp.Run(ctx, evaluate[string](js))
				if err != nil {
					t.Fatalf("%s: %v", js, err)
				}
				return out
			}
			eval := func(js string) { t.Helper(); read(`(function(){ ` + js + `; return ''; })()`) }
			wait := func(sel string) {
				t.Helper()
				checkPoll(ctx, t, `!!document.querySelector(`+jsString(sel)+`) && document.querySelector(`+jsString(sel)+`).getClientRects().length > 0 && getComputedStyle(document.querySelector(`+jsString(sel)+`)).visibility !== 'hidden'`)
			}
			waitFor := func(what, js string) {
				t.Helper()
				if err := chromedp.Do(ctx, poll(js)); err != nil {
					t.Fatalf("%s never held: %v", what, err)
				}
			}
			shot := func(name string, viewport bool) {
				t.Helper()
				if shots == "" {
					return
				}
				if err := chromedp.Do(ctx, poll("document.fonts.status === 'loaded'")); err != nil {
					t.Fatal(err)
				}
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
			// Let the first tracker subscription deliver its snapshot before a
			// preference reload can cancel its initialization.
			wait(`.work-answer[data-request="` + requestID + `"]`)
			// The columns, on a phone too, so every card is drawn.
			eval(`localStorage.setItem('lab-ui-project-work', JSON.stringify({mode: 'board'}))`)
			reloadPage(ctx, t)
			wait("details.work-owner > summary")
			wait(`.work-card[data-item="K1"] .work-answer[data-request="` + requestID + `"]`)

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
			eval(`__browserClick(document.querySelector('.work-card[data-item="K1"] .work-answer'))`)
			wait("dialog.work-answer-sheet .request-card .req-option")
			if got := read(`Array.from(document.querySelectorAll('dialog.work-answer-sheet .req-option')).map(function (b) { return b.textContent; }).join('|')`); got != "Raise it|Keep the cap" {
				t.Errorf("the options = %q", got)
			}
			if got := read(`document.querySelector('dialog.work-answer-sheet .req-detail strong').textContent`); got != "two" {
				t.Errorf("the detail's markdown = %q", got)
			}
			shot("answer", true)
			eval(`__browserClick(document.querySelector('dialog.work-answer-sheet .req-option[data-option="0"]'))`)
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
			eval(`__browserClick(document.querySelector('.work-card[data-item="K2"] .work-title'))`)
			wait("dialog.work-sheet .work-sheet-reason")
			if got := read(`document.querySelector('dialog.work-sheet .work-sheet-reason').textContent`); !strings.Contains(got, "Waiting on you") {
				t.Errorf("K2's sheet = %q", got)
			}
			shot("sheet", true)
			eval(`document.querySelector('dialog.work-sheet').close()`)
			// On the radar the owner items are squares, and the legend says so with the radar's own drawing of one.
			eval(`__browserClick(document.querySelector('.page-head [data-mode="radar"]'))`)
			eval(`document.querySelector('.radar-panel').open = true`)
			// The key is open without being opened. Needs attention lists every open owner item first, in the strip's order, each with
			// its Answer or "Not asked yet" (the request was answered), then the items that wait on the owner, then the blocked ones.
			waitFor("the key", `document.querySelector('.radar-reading').open`)
			const attentionRows = `[...document.querySelectorAll('.radar-attention > *')].map((r) => [r.getAttribute('data-owner') || 'blip', (r.querySelector('.radar-attention-name') || {}).textContent, ((r.querySelector('.radar-attention-reason') || r.querySelector('.work-answer, .work-not-asked') || r.querySelector('.badge') || {}).textContent || '') + (r.querySelector('canvas.radar-glyph') ? '+glyph' : '')].join('|'))`
			waitFor("the owner items' rows", `(() => { const rows = `+attentionRows+`; return rows.length >= 7 && rows[0] === 'item:Print-budget|Print-budget|Not asked yet' && rows[1] === 'item:Mailing-list-consent|Mailing-list-consent|Not asked yet' &&
				rows.slice(2, 5).map((r) => r.split('|')[1]).sort().join() === 'K1,K2,K3' && rows.slice(2, 5).every((r) => r.endsWith('|Waiting on you+glyph')) &&
				rows.slice(5).map((r) => r.split('|')[1]).sort().join() === 'K4,K5' && rows.slice(5).every((r) => r.endsWith('|Blocked+glyph')); })()`)
			// Pressing the row of a shown owner item selects its blip.
			eval(`__browserClick(document.querySelector('.radar-attention-owner[data-owner="item:Print-budget"] .radar-attention-pick'))`)
			waitFor("the owner item's selection", `(() => { const o = document.getElementById(document.querySelector('.radar-scope').getAttribute('aria-activedescendant') || 'none'); return !!o && o.textContent.startsWith('Print-budget') && document.querySelector('.radar-attention-owner[data-owner="item:Print-budget"] .radar-attention-pick').getAttribute('aria-pressed') === 'true'; })()`)
			// A new request for the owner item gives its row Answer, in place: the row is the same node.
			eval(`window.__row = document.querySelector('.radar-attention-owner[data-owner="item:Print-budget"]')`)
			secondID := ask()
			waitFor("Answer on the row", `(() => { const row = document.querySelector('.radar-attention-owner[data-owner="item:Print-budget"]'); return row === window.__row && !!row.querySelector('.work-answer[data-request="`+secondID+`"]') && !row.querySelector('.work-not-asked'); })()`)
			// A filter never hides an owner item: with the state filter showing nothing, the rows stay, as plain text with Answer, and no blip row remains.
			eval(workFilterJS("state", "in_review"))
			waitFor("the owner rows with the filter", `document.querySelectorAll('.radar-scope [role=option]').length === 0 && (() => { const rows = [...document.querySelectorAll('.radar-attention > *')]; return rows.length === 2 && rows.every((r) => r.classList.contains('radar-attention-owner') && !r.querySelector('button[data-blip]')) && rows[0] === window.__row && !!rows[0].querySelector('.work-answer[data-request="`+secondID+`"]') && !!rows[1].querySelector('.work-not-asked'); })()`)
			eval(`__browserClick(document.querySelector('.radar-attention-owner[data-owner="item:Print-budget"] .work-answer'))`)
			wait("dialog.work-answer-sheet .request-card .req-option")
			eval(`document.querySelector('dialog.work-answer-sheet').close()`)
			eval(workFilterJS("state"))
			waitFor("the rows with no filter", `document.querySelectorAll('.radar-scope [role=option]').length > 0 && document.querySelector('.radar-attention-owner[data-owner="item:Print-budget"]') === window.__row && !!window.__row.querySelector('button[data-blip="Print-budget"]')`)
			waitFor("the owner item's key", `[...document.querySelectorAll('.radar-legend .rl-keys li')].some((li) => li.textContent.includes('An owner item') && li.querySelector('canvas.radar-glyph') && li.getClientRects().length > 0)`)
			shot("radar", true)
			eval(`__browserClick(document.querySelector('.page-head [data-mode="board"]'))`)
			// Closed by the owner, the strip stays closed after a reload; opened again, it stays open.
			until := func(cond string) { t.Helper(); waitFor("owner preference", cond) }
			wait("details.work-owner > summary")
			eval(`__browserClick(document.querySelector('details.work-owner > summary'))`)
			until(`!document.querySelector('details.work-owner').open && JSON.parse(localStorage.getItem('lab-ui-project-work') || '{}').owner === 'closed'`)
			reloadPage(ctx, t)
			wait("details.work-owner > summary")
			if got := read(`String(document.querySelector('details.work-owner').open)`); got != "false" {
				t.Errorf("the strip after a reload: open = %s, want closed", got)
			}
			eval(`__browserClick(document.querySelector('details.work-owner > summary'))`)
			until(`document.querySelector('details.work-owner').open && JSON.parse(localStorage.getItem('lab-ui-project-work') || '{}').owner === 'open'`)
			// A redraw between the click and its toggle event (a snapshot or a filter, in one task here) keeps the choice.
			eval(`__browserClick(document.querySelector('details.work-owner > summary'));` + workFilterJS("state", "in_review"))
			until(`!!document.querySelector('details.work-owner') && !document.querySelector('details.work-owner').open && JSON.parse(localStorage.getItem('lab-ui-project-work') || '{}').owner === 'closed'`)
			eval(workFilterJS("state"))
			// Only a click on the summary stores the choice: a toggle without a click, on the strip or on one a redraw
			// has replaced, stores nothing.
			eval(`window.__toggled = 0; window.__oldStrip = document.querySelector('details.work-owner');
				window.__oldStrip.addEventListener('toggle', () => window.__toggled++); window.__oldStrip.open = true`)
			waitFor("the strip's toggle without a click", `window.__toggled === 1`)
			if got := read(`String(JSON.parse(localStorage.getItem('lab-ui-project-work') || '{}').owner)`); got != "closed" {
				t.Errorf("the preference after a toggle without a click = %s, want closed", got)
			}
			eval(workFilterJS("state", "in_review"))
			waitFor("a redrawn strip", `!!document.querySelector('details.work-owner') && document.querySelector('details.work-owner') !== window.__oldStrip && !window.__oldStrip.isConnected`)
			eval(`window.__oldStrip.open = false`)
			waitFor("the replaced strip's first toggle", `window.__toggled === 2`)
			eval(`window.__oldStrip.open = true`)
			waitFor("the replaced strip's second toggle", `window.__toggled === 3`)
			if got := read(`String(JSON.parse(localStorage.getItem('lab-ui-project-work') || '{}').owner) + ' ' + document.querySelector('details.work-owner').open`); got != "closed false" {
				t.Errorf("the preference and strip after a replaced strip toggled = %s, want closed false", got)
			}
			eval(workFilterJS("state"))
			mu.Lock()
			defer mu.Unlock()
			if len(errs) > 0 {
				t.Errorf("script errors: %q", errs)
			}
		})
	}
}
