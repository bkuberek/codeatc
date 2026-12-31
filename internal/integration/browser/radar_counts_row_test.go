//go:build browser

package browser

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// countsRow checks a phone's row: one line B tall above the square, the readout at its left and the controls at its right on
// that line, both wholly outside the square. It answers what differs, or "".
const countsRow = `(() => {
 const f = document.querySelector('.radar-frame'); if (!f.classList.contains('radar-dock-top')) return 'the bar is not a row';
 const B = matchMedia('(pointer: coarse)').matches ? 48 : 44;
 const b = document.querySelector('.radar-bar').getBoundingClientRect(), h = document.querySelector('.radar-hud').getBoundingClientRect();
 const a = document.querySelector('.radar-actions').getBoundingClientRect(), s = document.querySelector('.radar-scope').getBoundingClientRect();
 if (Math.abs(b.height - B) > 0.5) return 'the row is ' + b.height + ' px tall, not ' + B;
 if (!(h.top < a.bottom && a.top < h.bottom)) return 'the readout and the controls are on two lines';
 if (h.right > a.left + 0.5) return 'the readout runs under the controls';
 if (b.bottom > s.top + 0.5 || a.right > s.right + 0.5) return 'the row is not above the square';
 return '';
})()`

// attentionLeads checks that the attention count shows as the readout's first count, with the waiting blip's glyph.
const attentionLeads = `(() => {
 const hud = document.querySelector('.radar-hud'), a = hud.firstElementChild;
 return !!a && a.classList.contains('radar-attention-toggle') && !a.hidden && a.getBoundingClientRect().width > 0 &&
   !!a.querySelector('.radar-hud-ping') && !document.querySelector('.radar-actions .radar-attention-toggle');
})()`

// focusRingWhole checks the focused control of the bar: it draws a focus outline, and no box that clips (an ancestor whose
// overflow is not visible) cuts the outline, nor does the stage's edge. It answers what is wrong, or "".
const focusRingWhole = `(() => {
 const a = document.activeElement; if (!a || !a.closest('.radar-bar')) return 'the focus is not in the bar: ' + (a && a.className);
 const name = a.getAttribute('aria-label') || a.className, cs = getComputedStyle(a), w = parseFloat(cs.outlineWidth) || 0, o = parseFloat(cs.outlineOffset) || 0;
 if (cs.outlineStyle === 'none' || w === 0) return name + ' has no focus outline';
 const r = a.getBoundingClientRect(), ring = {l: r.left - o - w, t: r.top - o - w, r: r.right + o + w, b: r.bottom + o + w};
 for (let e = a.parentElement; e && e !== document.body; e = e.parentElement) {
   const s = getComputedStyle(e); if (s.overflowX === 'visible' && s.overflowY === 'visible') continue;
   const c = e.getBoundingClientRect(), l = c.left + e.clientLeft, t = c.top + e.clientTop, rr = l + e.clientWidth, bb = t + e.clientHeight;
   if ((s.overflowX !== 'visible' && (ring.l < l - 0.5 || ring.r > rr + 0.5)) || (s.overflowY !== 'visible' && (ring.t < t - 0.5 || ring.b > bb + 0.5))) return name + "'s focus outline is cut by " + e.className;
 }
 const st = document.querySelector('.radar-stage').getBoundingClientRect();
 if (ring.l < st.left - 0.5 || ring.t < st.top - 0.5 || ring.r > st.right + 0.5 || ring.b > st.bottom + 0.5) return name + "'s focus outline passes the stage's edge";
 return '';
})()`

// The radar's counts row (console-api.md, "The bar", "The readout"): on a phone upright (360 to 480 px wide, Android's 480x860
// and 480x990 among them) the bar is one row B tall, the counts at its left and the controls at its right; the attention count
// leads the readout with the waiting blip's glyph, and is no longer a control. At every size, a phone's row, a desk's rail and a
// desk's corners, and phones on their side (844x390, 1040x420), a press 1 px inside each edge of a control's or a count's hit
// area lands on it and never on a neighbour; Tab from the scope runs through the attention count, the state counts and the more cue, then the controls (on a
// rail the controls first), and each focus outline shows whole: no scrolling readout and no edge of the stage cuts it. With
// ATC_BROWSER_SHOTS set it keeps a screenshot of each, light and dark.
func TestRadarCountsRow(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	cookie := w.signIn()
	for _, size := range []struct {
		width, height int64
		desk          bool
		dock          string
	}{
		{width: 360, height: 740, dock: "top"}, {width: 412, height: 915, dock: "top"}, {width: 480, height: 860, dock: "top"}, {width: 480, height: 990, dock: "top"},
		{width: 844, height: 390, dock: "side"}, {width: 1040, height: 420, dock: "side"},
		{width: 1440, height: 900, desk: true, dock: "side"}, {width: 2560, height: 1440, desk: true, dock: "over"},
	} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(fmt.Sprintf("%dx%d-%s", size.width, size.height, scheme), func(t *testing.T) {
				p := (&terminalWorld{world: w}).openTerminalPage(t, path, map[bool]string{false: "phone", true: "desk"}[size.desk], scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = fmt.Sprintf("counts-%dx%d-%s", size.width, size.height, scheme)
				if size.desk {
					p.do(chromedp.EmulateViewport(size.width, size.height))
				} else {
					p.do(chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3)))
				}
				p.navigate(w.base + "/#/")
				p.waitFor(fmt.Sprintf(`innerWidth === %d && innerHeight === %d && document.querySelector('[data-view=radar]')`, size.width, size.height))
				p.read(`String(__browserClick(document.querySelector('[data-view=radar]')))`)
				p.waitFor(`document.querySelector('.radar-scope [role=option]') && document.fonts.status === 'loaded' && document.querySelectorAll('.radar-attention > .radar-attention-item').length >= 1`)
				p.waitFor(radarRuleHolds("sessions"))
				p.waitFor(fmt.Sprintf(`document.querySelector('.radar-dock-%s')`, size.dock))
				p.waitFor(attentionLeads)
				p.waitFor(barClearOfCircle + `.length === 0`)
				if size.dock == "top" {
					p.waitFor(countsRow + ` === ''`)
				}
				// A press anywhere in a control's or a count's hit area lands on it, never on a neighbour.
				if got := p.read(hitEdges); got != "" {
					t.Errorf("hit areas: %s", got)
				}
				p.read(`scrollTo(0, 0), ''`)
				p.shoot("bar")
				// Tab from the scope through every control of the bar: each focus outline shows whole.
				n, err := strconv.Atoi(p.read(`String([...document.querySelectorAll('.radar-bar button')].filter((b) => !b.hidden && b.getClientRects().length > 0).length)`))
				if err != nil {
					t.Fatal(err)
				}
				p.read(`document.querySelector('.radar-scope').focus(), ''`)
				p.waitFor(`document.activeElement === document.querySelector('.radar-scope')`)
				var order []string
				for i := range n {
					p.read(`window.__tabFrom = document.activeElement, ''`)
					p.do(chromedp.KeyEvent(kb.Tab))
					p.waitFor(`document.activeElement !== window.__tabFrom`)
					if got := p.read(focusRingWhole); got != "" {
						t.Errorf("Tab %d: %s", i+1, got)
					}
					order = append(order, p.read(`(() => { const a = document.activeElement; return a.classList.contains('radar-attention-toggle') ? 'attention' : a.classList.contains('radar-hud-item') ? 'count' : a.classList.contains('radar-hud-more') ? 'more' : 'control'; })()`))
					if i == 0 {
						p.shoot("focus-first")
					}
				}
				// The order the bar shows: the attention count first of the counts, the counts (and the cue) before the controls, except on
				// a rail, where the controls come first.
				first := 0
				if size.dock == "side" {
					for first < len(order) && order[first] == "control" {
						first++
					}
				}
				if first >= len(order) || order[first] != "attention" {
					t.Fatalf("Tab runs %v: the attention count does not lead the counts", order)
				}
				seen := false
				for _, k := range order[first:] {
					if k == "control" {
						seen = true
					} else if seen {
						t.Fatalf("Tab runs %v: a count comes after a control", order)
					}
				}
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}
