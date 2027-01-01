//go:build browser

package browser

import (
	"fmt"
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// hitArea is a function of the page that measures what a press on a button can land on: the button's own box, or the
// transparent hit area its ::after draws round it when that is larger (console-api.md, "Web UI": the button scale).
const hitArea = `((b) => { const r = b.getBoundingClientRect(), a = getComputedStyle(b, '::after');
 let w = r.width, h = r.height;
 if (a.content !== 'none' && a.position === 'absolute') { w = Math.max(w, parseFloat(a.width) || 0); h = Math.max(h, parseFloat(a.height) || 0); }
 return {w, h}; })`

// hitEdges presses, as elementFromPoint finds, 1 px inside each edge of the hit area of every shown radar control and count
// (its own box, at least 32 px square or 44 px for a coarse pointer, centred on it) and checks that each press lands on that
// target, not on a neighbour: neighbouring hit areas meet and never overlap. A point outside the window, or outside the scroll
// box that clips a count of a row or a rail, is skipped. It answers the presses that land elsewhere, or "".
const hitEdges = `(() => {
 const coarse = matchMedia('(pointer: coarse)').matches, floor = coarse ? 44 : 32, bad = [];
 const name = (b) => b.getAttribute('aria-label') || b.className;
 const targets = [...document.querySelectorAll('.radar-actions button, .radar-zoom button, .radar-hud-item, .radar-hud-attention, .radar-hud-more')]
   .filter((b) => !b.hidden && b.getClientRects().length && !b.classList.contains('radar-hud-out') && getComputedStyle(b).visibility === 'visible');
 for (const b of targets) {
   const r = b.getBoundingClientRect(), cx = r.left + r.width / 2, cy = r.top + r.height / 2;
   const hw = Math.max(r.width, floor) / 2 - 1, hh = Math.max(r.height, floor) / 2 - 1;
   const box = b.parentElement, cs = getComputedStyle(box), scroll = cs.overflowX !== 'visible' || cs.overflowY !== 'visible';
   const k = box.getBoundingClientRect(), c = {l: k.left + box.clientLeft, t: k.top + box.clientTop, r: k.left + box.clientLeft + box.clientWidth, b: k.top + box.clientTop + box.clientHeight};
   for (const [x, y] of [[cx - hw, cy], [cx + hw, cy], [cx, cy - hh], [cx, cy + hh]]) {
     if (x < 0 || y < 0 || x >= innerWidth || y >= innerHeight) continue;
     if (scroll && (x < c.l || x > c.r || y < c.t || y > c.b)) continue;
     const at = document.elementFromPoint(x, y), got = at && at.closest('button');
     if (got !== b) bad.push(name(b) + ' at ' + Math.round(x - cx) + ',' + Math.round(y - cy) + ' lands on ' + (got ? name(got) : at ? at.className : 'nothing'));
   }
 }
 return bad.slice(0, 6).join('; ');
})()`

// buttonScale checks the buttons on the page: every shown button of the scale (buttons, segmented buttons, chips, icon buttons
// and the radar's controls and counts) has a hit area at least 32 px square, or 44 px for a coarse pointer; the page head's
// buttons and view toggles are --btn-h high (34 px, or 40 px for a coarse pointer; the phone's floating Launch keeps its own
// size); and nothing runs past the window's right
// edge. It answers what is wrong, or "".
var buttonScale = `(() => {
 const coarse = matchMedia('(pointer: coarse)').matches, floor = coarse ? 44 : 32, btnH = coarse ? 40 : 34, hit = ` + hitArea + `, bad = [];
 const name = (b) => (b.getAttribute('aria-label') || b.textContent || b.className).trim().slice(0, 30);
 for (const b of document.querySelectorAll('.btn, .seg-btn, .chip, .icon-btn, .radar-actions button, .radar-zoom button, .radar-hud-item, .radar-hud-attention, .radar-hud-more')) {
   if (!b.getClientRects().length || b.closest('[hidden], .hidden, .sr-only')) continue;
   const r = b.getBoundingClientRect(); if (r.width === 0 || r.height === 0) continue;
   const a = hit(b); if (a.w < floor - 0.5 || a.h < floor - 0.5) bad.push(name(b) + ' hits ' + Math.round(a.w) + 'x' + Math.round(a.h));
 }
 for (const b of document.querySelectorAll('.page-head .btn:not(.small):not(.icon-btn), .page-head .view-toggle')) {
   if (!b.getClientRects().length || getComputedStyle(b).position === 'fixed') continue;
   const h = b.getBoundingClientRect().height; if (Math.abs(h - btnH) > 0.5) bad.push(name(b) + ' is ' + h + ' px high, not ' + btnH);
 }
 if (document.documentElement.scrollWidth > innerWidth) bad.push('the page is ' + document.documentElement.scrollWidth + ' px wide in a ' + innerWidth + ' px window');
 return bad.slice(0, 6).join('; ');
})()`

// One button scale across the console (console-api.md, "Web UI"): on Sessions (List and Radar), Machines, Inbox, Settings and
// the Launch dialog, at a desk and on phones upright (390x844 and 360x740), every button, chip, toggle and radar control has a
// hit area of at least 32 px (44 px for a coarse pointer), the page head's buttons and toggles are 34 px high (40 px), and no
// page runs past the window. With ATC_BROWSER_SHOTS set it keeps a screenshot of each page, light and dark.
func TestButtonScale(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	cookie := w.signIn()
	// Each page's ready condition is polled, and does what opens the page (a view toggle, the Launch dialog) only while the
	// page is not yet in that state, so that a press that a redraw takes away is pressed again on the next poll.
	pages := []struct{ name, hash, ready string }{
		{"sessions", "#/", `(() => { const b = document.querySelector('[data-view=list]'); if (!b) return false; if (b.getAttribute('aria-pressed') !== 'true') { __browserClick(b); return false; } return !!document.querySelector('.page-head .btn'); })()`},
		{"radar", "#/", `(() => { const b = document.querySelector('[data-view=radar]'); if (!b) return false; if (b.getAttribute('aria-pressed') !== 'true') { __browserClick(b); return false; } return !!document.querySelector('.radar-scope [role=option]') && document.fonts.status === 'loaded'; })()`},
		{"machines", "#/machines", `document.querySelector('.page-head .btn')`},
		{"inbox", "#/inbox", `document.querySelector('.view .btn, .view .chip')`},
		{"settings", "#/settings", `document.querySelector('.view .btn, .view .switch')`},
		{"launch", "#/", `(() => { if (document.querySelector('dialog[open] .btn')) return true; const b = [...document.querySelectorAll('.page-head .btn')].find((x) => /Launch/.test(x.textContent) && x.getClientRects().length); if (b) __browserClick(b); return false; })()`},
	}
	for _, size := range []struct {
		name          string
		width, height int64
		phone         bool
	}{{"desk", 1440, 900, false}, {"phone", 390, 844, true}, {"phone-small", 360, 740, true}} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size.name+"-"+scheme, func(t *testing.T) {
				p := (&terminalWorld{world: w}).openTerminalPage(t, path, map[bool]string{false: "desk", true: "phone"}[size.phone], scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				if size.phone {
					p.do(chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3)))
				} else {
					p.do(chromedp.EmulateViewport(size.width, size.height))
				}
				for _, page := range pages {
					p.prefix = fmt.Sprintf("buttons-%s-%s", size.name, scheme)
					p.navigate(w.base + "/" + page.hash)
					p.waitFor(fmt.Sprintf(`innerWidth === %d && document.querySelector('.page-head, .view')`, size.width))
					p.waitFor(page.ready)
					p.read(`scrollTo(0, 0), ''`)
					p.shoot(page.name)
					if got := p.read(buttonScale); got != "" {
						t.Errorf("%s: %s", page.name, got)
					}
					if page.name == "radar" {
						if got := p.read(hitEdges); got != "" {
							t.Errorf("radar: %s", got)
						}
					}
				}
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}
