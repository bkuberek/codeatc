//go:build browser

package browser

import (
	"context"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// signoutSocketSpy records, in sessionStorage so that it survives a navigation, every attach socket the page opens, the code
// each one closed with, and what the page fetched after the first close.
const signoutSocketSpy = `(() => {
  const Native = window.WebSocket;
  const log = (k, v) => sessionStorage.setItem(k, JSON.stringify([...JSON.parse(sessionStorage.getItem(k) || '[]'), v]));
  window.WebSocket = class extends Native {
    constructor(...args) {
      super(...args);
      this.addEventListener('open', () => log('opened', String(args[0])));
      this.addEventListener('close', (e) => log('closes', e.code));
    }
  };
  const nativeFetch = window.fetch;
  window.fetch = (...args) => { if (sessionStorage.getItem('closes')) log('fetched after close', String(args[0])); return nativeFetch(...args); };
})();`

// A terminal page whose owner signs out (here, through a fetch of its own) is closed with 4401 and goes to
// the sign-in page instead of reconnecting (terminal.md, "Attach relay"; security.md, "Sign-in and sessions").
func TestTheTerminalPageGoesToSignInWhenTheOwnerSignsOut(t *testing.T) {
	path := chromium(t)
	w := newTerminalWorld(t, `"terminals"`)
	cookie := w.signIn()
	p := w.openTerminalPage(t, path, "desk", "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	p.prefix = "terminal-signout"
	if err := chromedp.Do(p.ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: signoutSocketSpy})
		return err
	})); err != nil {
		t.Fatal(err)
	}
	p.navigate(w.base + "/terminal?lane=" + w.session.LaneID)
	// The attach socket is open: no atcd opens the relay, so the console holds it while it waits for one.
	p.waitFor(`JSON.parse(sessionStorage.getItem('opened') || '[]').length > 0 && !sessionStorage.getItem('closes')`)
	p.read(`String(fetch('/v1/session', {method: 'DELETE'}))`)
	p.waitFor(`location.pathname === '/sign-in'`)
	if got := p.read(`String(JSON.parse(sessionStorage.getItem('closes') || '[]')[0])`); got != "4401" {
		t.Errorf("the attach socket closed with %s, want 4401", got)
	}
	// The page went on the close code alone, without asking the console why the attach ended.
	if got := p.read(`sessionStorage.getItem('fetched after close') || 'none'`); got != "none" {
		t.Errorf("after the close the page fetched %s", got)
	}
	p.shoot("sign-in")
	if errs := p.errs(); len(errs) > 0 {
		t.Errorf("page errors: %v", errs)
	}
}
