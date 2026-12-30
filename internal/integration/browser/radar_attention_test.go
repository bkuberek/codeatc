//go:build browser

package browser

import (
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

// On a phone the rows of Needs attention sit below the square and the tab bar: the attention control beside Details says how
// many wait whenever they are not on screen, with Details on or off, and pressing it brings the first row to the screen (opening
// the panel when it is hidden) and moves the focus to it. Details stays a plain toggle (console-api.md, "Needs attention").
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
	// Details on, the page at its top: the rows are below the fold, so the control shows the count of the rows, named in full.
	p.read(`(() => { const d = document.querySelector('.radar-panel-toggle'); if (d.getAttribute('aria-expanded') !== 'true') __browserClick(d); scrollTo(0, 0); return ''; })()`)
	const shown = `(() => { const a = document.querySelector('.radar-attention-toggle'), n = document.querySelectorAll('.radar-attention > *').length, label = LabRadar.attentionLabel(n);
		return !a.hidden && a.getBoundingClientRect().width > 0 && a.textContent === String(n) && a.getAttribute('aria-label') === label && a.title === label; })()`
	const details = `document.querySelector('.radar-panel-toggle').getAttribute('aria-label') === 'Details' && document.querySelector('.radar-panel-toggle').title === 'Details'`
	p.waitFor(`!document.querySelector('.radar-panel').hidden && document.querySelector('.radar-panel-toggle').getAttribute('aria-expanded') === 'true' && !` + attentionRowOnScreen + ` && ` + shown + ` && ` + details)
	if got := p.read(`String(window.scrollY)`); got != "0" {
		t.Fatalf("the page is scrolled to %s before the press", got)
	}
	// Pressing it brings the first row on screen with the focus, and the control goes; Details is still on.
	x, y := p.pointAt(`.radar-attention-toggle`)
	p.tapAt(x, y)
	p.waitFor(attentionRowOnScreen + ` && document.activeElement === document.querySelector('.radar-attention > .radar-attention-item') && document.querySelector('.radar-attention-toggle').hidden &&
		document.querySelector('.radar-panel-toggle').getAttribute('aria-expanded') === 'true' && ` + details)
	// Scrolled away again, the control comes back.
	p.read(`scrollTo(0, 0), ''`)
	p.waitFor(`!` + attentionRowOnScreen + ` && ` + shown)
	// Details off: the panel is hidden and the control shows; pressing it opens the panel and brings the first row on screen.
	p.read(`String(__browserClick(document.querySelector('.radar-panel-toggle')))`)
	p.waitFor(`document.querySelector('.radar-panel').hidden && document.querySelector('.radar-panel-toggle').getAttribute('aria-expanded') === 'false' && ` + shown + ` && ` + details)
	x, y = p.pointAt(`.radar-attention-toggle`)
	p.tapAt(x, y)
	p.waitFor(`!document.querySelector('.radar-panel').hidden && document.querySelector('.radar-panel-toggle').getAttribute('aria-expanded') === 'true' && ` + attentionRowOnScreen +
		` && document.activeElement === document.querySelector('.radar-attention > .radar-attention-item') && document.querySelector('.radar-attention-toggle').hidden && ` + details)
	p.waitFor(radarRuleHolds("sessions"))
}
