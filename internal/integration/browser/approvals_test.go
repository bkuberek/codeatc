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
	"github.com/chromedp/chromedp/kb"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The Approvals page (owner-requests.md, "The Approvals page"; proposal 0016, slice S2): on a desk the queue sits beside
// the decision, sorted by expiry, with the tabs and their counts; the decision's footer stays put while a long detail
// scrolls; the keys 1 to 6 move focus to an option only while focus is in the decision, and Enter answers with it; a
// launch approval is a decision with Approve and Deny. On a phone the queue is the page and a row opens the decision as
// its own page. At a desk's and a phone's size, in the light and dark themes.
func TestApprovalsQueueBesideTheDecision(t *testing.T) {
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
	}{{"desk-light", 1440, 900, false, "light"}, {"desk-dark", 1440, 900, false, "dark"}, {"phone-light", 390, 844, true, "light"}, {"phone-dark", 390, 844, true, "dark"}} {
		t.Run(run.name, func(t *testing.T) {
			w := newWorkWorld(t)
			w.seed(t.TempDir())
			ctx0 := t.Context()
			asker, _, err := w.st.CreateLaunch(ctx0, store.LaunchRequest{LaunchID: w.st.NewID(), MachineID: w.machine.ID, ProjectID: w.project.ID,
				Provider: store.ProviderClaude, Role: store.RoleWorker, Spec: json.RawMessage(`{"prompt":"x"}`), RequestedBy: store.OwnerActor("owner")})
			if err != nil {
				t.Fatal(err)
			}
			labdCtx, stopLabd := context.WithCancel(context.Background())
			defer stopLabd()
			w.labd(labdCtx)
			ask := func(kind, question, item, detail string, options []string, expires time.Duration) string {
				t.Helper()
				got, err := w.client.AskRequest(ctx0, protocol.AskRequest{Epoch: w.machine.Epoch,
					From:       protocol.SendFrom{Kind: protocol.FromSession, LaneID: asker.LaneID, Generation: asker.Generation},
					RequestAsk: protocol.RequestAsk{ID: w.st.NewID(), Kind: kind, Question: question, Item: item, Detail: detail, Options: options, ExpiresInMs: expires.Milliseconds()}})
				if err != nil {
					t.Fatal(err)
				}
				return got.RequestID
			}
			long := "The decision's detail is long, so the pane scrolls.\n\n" + strings.Repeat("- A line of the detail that takes room in the pane.\n", 60)
			decision := ask(protocol.RequestDecision, "Which retention window should raw events have?", "EX-7", long, []string{"30 days", "90 days", "1 year"}, 20*time.Hour)
			check := ask(protocol.RequestCheck, "Does the banner match on your phone?", "EX-9", "Open the page and compare.", []string{"Yes", "No"}, 30*time.Minute)
			approval, _, err := w.st.CreateApproval(ctx0, store.NewApproval{ProjectID: w.project.ID, LaunchID: w.st.NewID(), Provider: "claude", MachineID: w.machine.ID, IssueRef: "EX-22",
				Request: json.RawMessage(`{"provider":"claude","machine_name":"alpha","issue_ref":"EX-22","prompt":"Build the thing.","model":"sonnet"}`)})
			if err != nil {
				t.Fatal(err)
			}
			cookie := w.signIn()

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
			waitFor := bindPoll(ctx, t)
			shot := func(name string) {
				t.Helper()
				if shots == "" {
					return
				}
				waitFor("document.fonts.status === 'loaded'")
				png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(shots, "approvals-"+run.name+"-"+name+".png"), png, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			navigate := func(hash string) {
				t.Helper()
				if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/"+hash)); err != nil {
					t.Fatal(err)
				}
			}
			rows := func() string {
				return read(`Array.from(document.querySelectorAll('.apv-row')).map(function (r) { return r.getAttribute('data-request'); }).join(',')`)
			}

			navigate("#/approvals")
			waitFor(`document.querySelectorAll('.apv-row').length === 3`)
			// The queue by expiry, soonest first: the check (30 minutes), the launch approval (its TTL), the decision (20 h).
			if got, want := rows(), check+","+approval.ID+","+decision; got != want {
				t.Errorf("the queue = %s, want %s", got, want)
			}
			if got := read(`document.querySelector('.apv-lede').textContent`); got != "3 wait for you · 1 expires within the hour" {
				t.Errorf("the head's line = %q", got)
			}
			if got := read(`Array.from(document.querySelectorAll('.apv-seg-btn .apv-count')).map(function (c) { return c.textContent; }).join(',')`); got != "3,0,0" {
				t.Errorf("the tabs' counts = %s", got)
			}
			if got := read(`document.querySelector('.apv-row .task-chip .apv-item-id').textContent`); got != "EX-9" {
				t.Errorf("the first row's item = %q", got)
			}

			if !run.mobile {
				// The first entry is open beside the queue, and the page takes the window's width.
				waitFor(`!!document.querySelector('.apv-split-pane .apv-decision[data-entry="` + check + `"]')`)
				if got := read(`String(document.querySelector('.apv-split').getBoundingClientRect().width > 1300)`); got != "true" {
					t.Errorf("the frame is not the window's width")
				}
				shot("queue")

				// The decision with the long detail: its footer stays at the bottom of the pane while the detail scrolls.
				eval(`__browserClick(document.querySelector('.apv-row[data-request="` + decision + `"]'))`)
				waitFor(`!!document.querySelector('.apv-decision[data-entry="` + decision + `"] .apv-option')`)
				if got := read(`location.hash`); got != "#/approvals?request="+decision {
					t.Errorf("the address = %s", got)
				}
				footer := `JSON.stringify(document.querySelector('.apv-answer').getBoundingClientRect().top)`
				before := read(footer)
				eval(`var s = document.querySelector('.apv-decision-scroll'); s.scrollTop = s.scrollHeight`)
				waitFor(`document.querySelector('.apv-decision-scroll').scrollTop > 200`)
				if after := read(footer); after != before {
					t.Errorf("the footer moved from %s to %s while the detail scrolled", before, after)
				}
				if got := read(`String(document.querySelector('.apv-answer').getBoundingClientRect().bottom <= window.innerHeight)`); got != "true" {
					t.Errorf("the footer is below the window")
				}
				// All options of one weight: the same class, the same width.
				if got := read(`(function(){ var b = Array.from(document.querySelectorAll('.apv-option')); return b.map(function (x) { return x.className + ':' + Math.round(x.getBoundingClientRect().width); }).filter(function (v, i, a) { return a.indexOf(v) === i; }).length + ':' + b.map(function (x) { return x.querySelector('.apv-option-label').textContent; }).join('|'); })()`); got != "1:30 days|90 days|1 year" {
					t.Errorf("the options = %s", got)
				}
				shot("decision")

				// Keys: a digit in the comment stays a digit; in the decision, 2 moves focus to the second option, and Enter answers.
				if err := chromedp.Do(ctx, chromedp.Focus(chromedp.CSS(`.apv-comment`)), chromedp.KeyEvent("2")); err != nil {
					t.Fatal(err)
				}
				if got := read(`document.querySelector('.apv-comment').value + '|' + document.activeElement.className`); got != "2|apv-comment" {
					t.Errorf("after 2 in the comment: %s", got)
				}
				eval(`var c = document.querySelector('.apv-comment'); c.value = 'Keep it cheap.'; c.dispatchEvent(new Event('input'))`)
				if err := chromedp.Do(ctx, chromedp.Click(chromedp.CSS(`.apv-decision .apv-question`)), chromedp.KeyEvent("2")); err != nil {
					t.Fatal(err)
				}
				if got := read(`document.activeElement.getAttribute('data-option')`); got != "1" {
					t.Fatalf("after 2 in the decision, focus is on option %q", got)
				}
				if got, err := w.st.GetRequest(ctx0, decision); err != nil || got.State != store.RequestAtOwner {
					t.Fatalf("a key answered: %+v %v", got.State, err)
				}
				if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Enter)); err != nil {
					t.Fatal(err)
				}
				waitFor(`!!document.querySelector('.apv-decision[data-entry="` + decision + `"] .apv-outcome')`)
				if got := read(`document.querySelector('.apv-outcome-title').textContent + '|' + document.querySelector('.apv-sent-body').textContent`); got != "Answered: 90 days|[answer "+decision+"] 90 days\nAnswered by the owner.\nComment: Keep it cheap." {
					t.Errorf("the outcome = %q", got)
				}
				got, err := w.st.GetRequest(ctx0, decision)
				if err != nil || got.State != store.RequestAnswered || got.AnswerIndex == nil || *got.AnswerIndex != 1 {
					t.Errorf("the request after Enter: %+v %v", got, err)
				}
				waitFor(`document.querySelector('.apv-seg-btn[data-tab="decided"] .apv-count').textContent === '1'`)
				eval(`document.querySelector('.apv-answer') || document.querySelector('.apv-outcome').scrollIntoView({ block: 'center' })`)
				shot("answered")

				// The launch approval: a decision with Approve and Deny of one weight.
				eval(`__browserClick(document.querySelector('.apv-row[data-request="` + approval.ID + `"]'))`)
				waitFor(`!!document.querySelector('.apv-decision[data-entry="` + approval.ID + `"] .apv-option')`)
				if got := read(`document.querySelector('.apv-question').textContent + '|' + Array.from(document.querySelectorAll('.apv-option-label')).map(function (b) { return b.textContent; }).join('|')`); got != "Launch a Claude Code worker on alpha for EX-22|Approve|Deny" {
					t.Errorf("the launch approval = %q", got)
				}
				shot("launch")
			} else {
				// A phone: the queue is the page, with the short tab labels and no pane.
				if got := read(`Array.from(document.querySelectorAll('.apv-seg-btn > span:first-child')).map(function (s) { return s.textContent; }).join(',')`); got != "For you,Coordinators,Decided" {
					t.Errorf("the phone's tabs = %s", got)
				}
				if got := read(`String(getComputedStyle(document.querySelector('.apv-split-pane')).display)`); got != "none" {
					t.Errorf("the pane shows on a phone: %s", got)
				}
				if got := read(`String(document.documentElement.scrollWidth <= window.innerWidth)`); got != "true" {
					t.Errorf("the page is wider than the phone")
				}
				shot("queue")
				// A row opens the decision's own page, with the top bar's title and back button.
				eval(`__browserClick(document.querySelector('.apv-row[data-request="` + decision + `"]'))`)
				waitFor(`location.hash === '#/approvals/` + decision + `' && !!document.querySelector('.apv-decision.page .apv-option')`)
				if got := read(`document.querySelector('.bar-title').textContent + '|' + String(getComputedStyle(document.querySelector('.bar-back')).display !== 'none')`); got != "Decision|true" {
					t.Errorf("the top bar = %s", got)
				}
				// The options stack at the width of the page.
				if got := read(`(function(){ var b = Array.from(document.querySelectorAll('.apv-option')).map(function (x) { return x.getBoundingClientRect(); }); return String(b.length === 3 && b[0].left === b[1].left && b[1].top > b[0].top && b[0].width > 300); })()`); got != "true" {
					t.Errorf("the options do not stack at the page's width")
				}
				if got := read(`String(document.documentElement.scrollWidth <= window.innerWidth)`); got != "true" {
					t.Errorf("the decision page is wider than the phone")
				}
				shot("decision")
				eval(`document.querySelector('.apv-answer').scrollIntoView({ block: 'end' })`)
				shot("answer")
				// An address that names an entry opens its page on a phone too.
				navigate("#/approvals?request=" + check)
				waitFor(`location.hash === '#/approvals/` + check + `' && !!document.querySelector('.apv-decision.page[data-entry="` + check + `"]')`)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(errs) > 0 {
				t.Errorf("the page threw: %q", errs)
			}
		})
	}
}
