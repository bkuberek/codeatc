//go:build browser

package browser

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/testwait"
)

// besideKeys counts, before any script of the page runs, the Escape listeners review.js's beside view adds to the
// document and takes back: window.__rvKeys {now, max}.
const besideKeys = `(() => {
  const add = EventTarget.prototype.addEventListener, remove = EventTarget.prototype.removeEventListener;
  const keys = new Set();
  window.__rvKeys = { now: 0, max: 0 };
  const beside = (target, type, fn) => target === document && type === 'keydown' && typeof fn === 'function' && String(fn).includes('setFull');
  EventTarget.prototype.addEventListener = function (type, fn, opts) {
    if (beside(this, type, fn)) { keys.add(fn); window.__rvKeys.now = keys.size; window.__rvKeys.max = Math.max(window.__rvKeys.max, keys.size); }
    return add.call(this, type, fn, opts);
  };
  EventTarget.prototype.removeEventListener = function (type, fn, opts) {
    if (beside(this, type, fn)) { keys.delete(fn); window.__rvKeys.now = keys.size; }
    return remove.call(this, type, fn, opts);
  };
})();`

// The file beside its request outlives the answer (messaging.md, "The artifact viewer"; owner-requests.md, "The
// Approvals page"), at a desk's size, light and dark. The owner opens a request's markdown file beside it and answers
// from the rail: the rail says how it was answered, the same viewer keeps the same file, the address keeps it and the
// filters stay hidden, through the refresh that reads the request now that it is no longer open and through the next
// one. Close drops the file from the address and brings the filters back. A link to a request answered before the page
// opens draws its file beside it with the outcome, through a refresh too. A link to a file the request does not have
// closes the view in place. The beside view's Escape listener is one at most, and none once it is closed or the page
// is left, full screen included.
func TestTheFileBesideItsRequestOutlivesTheAnswer(t *testing.T) {
	path := chromium(t)
	w := newViewerWorld(t)
	cookie := w.signIn()
	for _, scheme := range []string{"light", "dark"} {
		t.Run(scheme, func(t *testing.T) {
			spec := w.put(t, "empty-state.md", protocol.MediaMarkdown, []byte(viewerSpec))
			open := w.ask(t, "Does the empty state read right?", spec)
			palette := w.put(t, "palette.md", protocol.MediaMarkdown, []byte("### Palette\n\nThe picker keeps **two accents**: blue for a match, amber for a near one.\n"))
			decided := w.ask(t, "Which accents should the picker keep?", palette)
			if _, err := w.st.AnswerRequest(t.Context(), decided, store.RequestAnswer{Index: 0, Comment: "Keep both accents as drawn.", Owner: "owner"}); err != nil {
				t.Fatal(err)
			}
			p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, "desk", scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			p.prefix = "review-desk-" + scheme
			ctx, cancel := context.WithTimeout(p.ctx, 120*time.Second)
			defer cancel()
			p.ctx = ctx
			if err := chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
				_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: besideKeys})
				return err
			})); err != nil {
				t.Fatal(err)
			}
			click := func(js string) {
				t.Helper()
				if _, err := chromedp.Run(ctx, evaluate[any](`__browserClick(`+js+`)`)); err != nil {
					t.Fatalf("click %s: %v", js, err)
				}
			}
			settled := `document.fonts.status === 'loaded' && document.getAnimations().every(a => a.playState !== 'running')`
			chipsHidden := `document.querySelector('.chips[aria-label="Show"]')?.classList.contains('hidden')`
			// reads counts the console's reads of one request, the page's own GET /v1/requests/{id}.
			reads := func(id string) int {
				n := 0
				for _, s := range w.rec.since(0) {
					if s.Method == http.MethodGet && s.Path == protocol.PathRequests+"/"+id {
						n++
					}
				}
				return n
			}
			// refreshed waits for the page to read the request again, after a request of another session's makes the
			// live feed bring a request. event.
			refreshed := func(id string) {
				t.Helper()
				before := reads(id)
				w.ask(t, "Is the legend right?")
				if !testwait.Until(30*time.Second, 20*time.Millisecond, func() bool { return reads(id) > before }) {
					t.Fatalf("the page never read request %s again", id)
				}
			}
			beside := func(req, file, outcome string) string {
				return `!!document.querySelector('.rv-beside[data-mark="kept"][data-request="` + req + `"] .vw-viewer[data-file="` + file + `"] .vw-doc .md') && ` +
					`document.querySelector('.rv-rail .req-result')?.textContent === '` + outcome + `' && document.querySelectorAll('.rv-rail .req-option').length === 0 && ` +
					`location.hash === '#/approvals?request=` + req + `&review=` + file + `' && ` + chipsHidden + ` && window.__rvKeys.now === 1`
			}

			// Beside an open request: answer from the rail.
			p.navigate(w.base + "/#/approvals?request=" + open + "&review=" + spec)
			p.waitFor(`!!document.querySelector('.rv-beside[data-request="` + open + `"] .vw-viewer[data-file="` + spec + `"] .vw-doc .md table') && ` +
				`document.querySelectorAll('.rv-rail .req-option').length === 2 && ` + chipsHidden + ` && window.__rvKeys.now === 1`)
			if _, err := chromedp.Run(ctx, evaluate[bool](`document.querySelector('.rv-beside').dataset.mark = 'kept', true`)); err != nil {
				t.Fatal(err)
			}
			answered := reads(open)
			click(`document.querySelector('.rv-rail .req-option[data-option="0"]')`)
			p.waitFor(beside(open, spec, "Answered: Ship it"))
			// The refresh the answer sets off reads the request, no longer open, and keeps it beside its file.
			if !testwait.Until(30*time.Second, 20*time.Millisecond, func() bool { return reads(open) > answered }) {
				t.Fatal("the page never read the answered request")
			}
			p.waitFor(beside(open, spec, "Answered: Ship it"))
			refreshed(open)
			p.waitFor(beside(open, spec, "Answered: Ship it") + ` && ` + settled)
			p.shoot("beside-answered")

			// Close: the address drops the file and the filters come back.
			click(`document.querySelector('.rv-beside .vw-bar [aria-label="Close"]')`)
			p.waitFor(`location.hash === '#/approvals?request=` + open + `' && !document.querySelector('.rv-beside') && !` + chipsHidden + ` && ` +
				`window.__rvKeys.now === 0 && !document.body.classList.contains('rv-full')`)

			// A link to a request decided before the page opened.
			p.navigate(w.base + "/#/approvals?request=" + decided + "&review=" + palette)
			p.waitFor(`!!document.querySelector('.rv-beside[data-request="` + decided + `"] .vw-viewer[data-file="` + palette + `"] .vw-doc .md strong') && window.__rvKeys.now === 1`)
			if _, err := chromedp.Run(ctx, evaluate[bool](`document.querySelector('.rv-beside').dataset.mark = 'kept', true`)); err != nil {
				t.Fatal(err)
			}
			outcome := beside(decided, palette, "Answered: Ship it") + ` && document.querySelector('.rv-rail .req-answer blockquote')?.textContent === 'Keep both accents as drawn.'`
			p.waitFor(outcome)
			refreshed(decided)
			p.waitFor(outcome + ` && !document.querySelector('.toast') && ` + settled)
			p.shoot("beside-decided")

			// Full screen, then the page is left: the key and full screen go with it.
			click(`document.querySelector('.rv-beside .vw-bar [aria-label="Full screen"]')`)
			p.waitFor(`document.body.classList.contains('rv-full') && document.querySelector('.rv-beside')?.classList.contains('full')`)
			p.navigate(w.base + "/#/inbox")
			p.waitFor(`!document.querySelector('.rv-beside') && window.__rvKeys.now === 0 && !document.body.classList.contains('rv-full')`)

			// A file the request does not have: the view closes in place.
			p.navigate(w.base + "/#/approvals?request=" + open + "&review=" + palette)
			p.waitFor(`location.hash === '#/approvals?request=` + open + `' && !document.querySelector('.rv-beside') && !!document.getElementById('request-` + open + `') && !` +
				chipsHidden + ` && window.__rvKeys.now === 0`)
			p.waitFor(`window.__rvKeys.max === 1`)
			if errs := p.errs(); len(errs) > 0 {
				t.Fatalf("exceptions in the page: %v", errs)
			}
		})
	}
}
