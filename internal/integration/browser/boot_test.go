//go:build browser

package browser

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// failScript fails the requests for the script at the path, the first fails of them (every one when fails is
// negative), as a browser does when the network changes under a request (net::ERR_NETWORK_CHANGED), and counts the
// requests.
func failScript(ctx context.Context, t *testing.T, path string, fails int64) *atomic.Int64 {
	t.Helper()
	var seen atomic.Int64
	if err := chromedp.Listen(ctx, func(ev any) {
		e, ok := ev.(*fetch.EventRequestPaused)
		if !ok {
			return
		}
		n := seen.Add(1)
		// A command cannot run on the goroutine that delivers the events.
		go func() {
			_ = chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
				if fails < 0 || n <= fails {
					_, err := cdp.Call(ctx, tg, fetch.FailRequest, fetch.FailRequestParams{RequestID: e.RequestID, ErrorReason: network.ErrorReasonInternetDisconnected})
					return err
				}
				_, err := cdp.Call(ctx, tg, fetch.ContinueRequest, fetch.ContinueRequestParams{RequestID: e.RequestID})
				return err
			}))
		}()
	}); err != nil {
		t.Fatal(err)
	}
	if err := chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, fetch.Enable, fetch.EnableParams{Patterns: []*fetch.RequestPattern{{URLPattern: "*" + path, RequestStage: fetch.RequestStageRequest}}})
		return err
	})); err != nil {
		t.Fatal(err)
	}
	return &seen
}

// startNavigation sends the navigation without waiting for a load: boot.js may replace the document before it loads.
func startNavigation(ctx context.Context, t *testing.T, url string) {
	t.Helper()
	if err := chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, page.Navigate, page.NavigateParams{URL: url})
		return err
	})); err != nil {
		t.Fatal(err)
	}
}

// A script of the UI page that fails to load once (a phone changing networks, a browser dropping its connections
// when the machine's network changes) reloads the page, which then starts; the count of reloads is forgotten.
func TestTheUIPageReloadsWhenAScriptFailsToLoad(t *testing.T) {
	path := chromium(t)
	w := &terminalWorld{world: newWorld(t)}
	cookie := w.signIn()
	p := w.openTerminalPage(t, path, "desk", "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	seen := failScript(p.ctx, t, "/ui/app/app.js", 1)
	startNavigation(p.ctx, t, w.base+"/#/")
	p.waitFor(`document.querySelector('.topbar') && sessionStorage.getItem('atc-boot-reloads') === null`)
	if n := seen.Load(); n != 2 {
		t.Fatalf("app.js was requested %d times, want 2: the failed load and the one after the reload", n)
	}
	if errs := p.errs(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

// A script that fails every time reloads the page twice, then the page says that it could not load its files, on a
// desk and a phone, light and dark; Try again loads it once the script loads.
func TestTheUIPageSaysItCouldNotLoadAfterTwoReloads(t *testing.T) {
	path := chromium(t)
	w := &terminalWorld{world: newWorld(t)}
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				p := w.openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "boot-" + size + "-" + scheme
				seen := failScript(p.ctx, t, "/ui/app/app.js", -1)
				startNavigation(p.ctx, t, w.base+"/#/")
				p.waitFor(`document.querySelector('body.offline-page main.offline[role=alert] h1')?.textContent === 'CodeATC could not load its files'`)
				// The message shows only in place of a third reload, so the count is final.
				if n := seen.Load(); n != 3 {
					t.Fatalf("app.js was requested %d times, want 3: the first load and two reloads", n)
				}
				// The message fits the screen, in the page's scheme, with a button a thumb can press.
				bg := map[string]string{"light": "rgb(244, 246, 251)", "dark": "rgb(7, 11, 20)"}[scheme]
				p.waitFor(`(() => {
  const main = document.querySelector('main.offline').getBoundingClientRect(), b = document.querySelector('main.offline button').getBoundingClientRect();
  return document.documentElement.scrollWidth <= innerWidth && main.left >= 0 && main.right <= innerWidth && b.height >= 44 &&
    b.left >= 0 && b.right <= innerWidth && getComputedStyle(document.body).backgroundColor === '` + bg + `' &&
    document.querySelector('main.offline button').textContent === 'Try again';
 })()`)
				p.shoot("could-not-load")
				// Try again with the script back loads the page.
				if err := chromedp.Do(p.ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					_, err := cdp.Call(ctx, tg, fetch.Disable, cdp.Empty{})
					return err
				})); err != nil {
					t.Fatal(err)
				}
				p.read(`__browserClick(document.querySelector('main.offline button')); 'ok'`)
				p.waitFor(`document.querySelector('.topbar') && sessionStorage.getItem('atc-boot-reloads') === null`)
			})
		}
	}
}
