//go:build browser

package browser

import (
	"fmt"
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// attentionRowOnScreen says whether the first row of Needs attention is on screen: inside the viewport and above the tab bar.
const attentionRowOnScreen = `(() => {
 const row = document.querySelector('.radar-attention > .radar-attention-item'); if (!row) return false;
 const r = row.getBoundingClientRect(), bar = document.querySelector('.tabbar'), b = bar ? bar.getBoundingClientRect() : null;
 const bottom = b && b.height > 0 && getComputedStyle(bar).display !== 'none' ? b.top : innerHeight;
 return r.height > 0 && r.top >= 0 && r.bottom <= bottom + 0.5;
})()`

// attentionControlIs is a condition: the attention count is the readout's first count and has the number of rows of Needs
// attention as its text, its name and its title, in the look of state: "none" (no row; it does not show, as a state's count with
// no blip does not), "shown" (a row on screen; the readout's own style, no fill) or "waiting" (rows off screen; amber). Hover can change the fill and the ink of
// the control the pointer last pressed, so the ink is checked only off hover and the fill as amber or not.
func attentionControlIs(state string) string {
	return fmt.Sprintf(`(() => { const a = document.querySelector('.radar-attention-toggle'), hud = document.querySelector('.radar-hud'), state = %q;
 if (!a || a.parentElement !== hud || a !== hud.firstElementChild || !a.classList.contains('radar-hud-attention') || document.querySelector('.radar-actions .radar-attention-toggle')) return false;
 const n = document.querySelectorAll('.radar-attention > .radar-attention-item').length, label = LabRadar.attentionLabel(n);
 const r = a.getBoundingClientRect(), cs = getComputedStyle(a);
 if (state === 'none') return n === 0 && a.hidden && r.width === 0 && cs.display === 'none' && a.classList.contains('radar-attention-none') && a.getAttribute('aria-label') === label;
 if (a.hidden || r.width === 0 || cs.display === 'none' || cs.visibility !== 'visible' || !a.querySelector('.radar-hud-ping')) return false;
 if (a.textContent !== String(n) || a.getAttribute('aria-label') !== label || a.title !== label || a.tabIndex < 0) return false;
 const none = a.classList.contains('radar-attention-none'), waiting = a.classList.contains('radar-attention-waiting');
 const amber = cs.backgroundColor === 'rgb(58, 42, 13)' || cs.backgroundColor === 'rgb(74, 54, 17)';
 if (state === 'shown') return n > 0 && !none && !waiting && !amber;
 return n > 0 && waiting && !none && amber;
})()`, state)
}

// On a phone the rows of Needs attention sit below the square and the tab bar: the attention count, the readout's first count,
// shows the count in amber whenever they are not on screen, with Details on or off, and pressing it brings the first row to
// the screen (opening the panel when it is hidden) and moves the focus to it; with a row on screen it shows the count in the
// readout's own style. Details stays a plain toggle (console-api.md, "The bar", "Needs attention").
func TestRadarAttentionControlOnAPhone(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	cookie := w.signIn()
	p := (&terminalWorld{world: w}).openTerminalPage(t, path, "phone", "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	if err := chromedp.Do(p.ctx, chromedp.EmulateViewport(480, 860, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(2))); err != nil {
		t.Fatal(err)
	}
	p.navigate(w.base + "/#/")
	p.waitFor(`document.querySelector('[data-view="radar"]')`)
	p.read(`String(__browserClick(document.querySelector('[data-view="radar"]')))`)
	p.waitFor(`document.querySelector('.radar-scope [role=option]') && document.querySelector('.radar-below') && document.querySelectorAll('.radar-attention > .radar-attention-item').length >= 2`)
	p.waitFor(radarRuleHolds("sessions"))
	// Details on, the page at its top: the rows are below the fold, so the control shows the count of the rows in amber, named in full.
	p.read(`(() => { const d = document.querySelector('.radar-panel-toggle'); if (d.getAttribute('aria-expanded') !== 'true') __browserClick(d); scrollTo(0, 0); return ''; })()`)
	shown := attentionControlIs("waiting")
	// It is the readout's first count, before every state's count, and the first of the bar in the tab order; the controls' group
	// ends with Full screen.
	p.waitFor(shown)
	if got := p.read(`(() => { const a = document.querySelector('.radar-attention-toggle'), hud = document.querySelector('.radar-hud'), b = [...document.querySelector('.radar-actions').children];
		const tab = [...document.querySelectorAll('.radar-bar button')].filter((x) => x.tabIndex >= 0 && !x.hidden);
		return String(hud.firstElementChild === a && tab[0] === a && b[b.length - 1] === document.querySelector('.radar-full')); })()`); got != "true" {
		t.Fatal("the attention count is not the first count of the readout")
	}
	const details = `document.querySelector('.radar-panel-toggle').getAttribute('aria-label') === 'Details' && document.querySelector('.radar-panel-toggle').title === 'Details'`
	p.waitFor(`!document.querySelector('.radar-panel').hidden && document.querySelector('.radar-panel-toggle').getAttribute('aria-expanded') === 'true' && !` + attentionRowOnScreen + ` && ` + shown + ` && ` + details)
	if got := p.read(`String(window.scrollY)`); got != "0" {
		t.Fatalf("the page is scrolled to %s before the press", got)
	}
	// Pressing it brings the first row on screen with the focus, and the control keeps its count in the controls' own style;
	// Details is still on.
	x, y := p.pointAt(`.radar-attention-toggle`)
	p.tapAt(x, y)
	p.waitFor(attentionRowOnScreen + ` && document.activeElement === document.querySelector('.radar-attention > .radar-attention-item') && ` + attentionControlIs("shown") + ` &&
		document.querySelector('.radar-panel-toggle').getAttribute('aria-expanded') === 'true' && ` + details)
	// Pressed again with the row on screen, it focuses the first row and stays as it is.
	p.read(`document.querySelector('.radar-attention-toggle').focus(), ''`)
	x, y = p.pointAt(`.radar-attention-toggle`)
	p.tapAt(x, y)
	p.waitFor(attentionRowOnScreen + ` && document.activeElement === document.querySelector('.radar-attention > .radar-attention-item') && ` + attentionControlIs("shown"))
	// Scrolled away again, the control turns amber.
	p.read(`scrollTo(0, 0), ''`)
	p.waitFor(`!` + attentionRowOnScreen + ` && ` + shown)
	// Details off: the panel is hidden and the control shows; pressing it opens the panel and brings the first row on screen.
	p.read(`String(__browserClick(document.querySelector('.radar-panel-toggle')))`)
	p.waitFor(`document.querySelector('.radar-panel').hidden && document.querySelector('.radar-panel-toggle').getAttribute('aria-expanded') === 'false' && ` + shown + ` && ` + details)
	x, y = p.pointAt(`.radar-attention-toggle`)
	p.tapAt(x, y)
	p.waitFor(`!document.querySelector('.radar-panel').hidden && document.querySelector('.radar-panel-toggle').getAttribute('aria-expanded') === 'true' && ` + attentionRowOnScreen +
		` && document.activeElement === document.querySelector('.radar-attention > .radar-attention-item') && ` + attentionControlIs("shown") + ` && ` + details)
	p.waitFor(radarRuleHolds("sessions"))
}
