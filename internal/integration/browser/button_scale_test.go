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
	pages := []struct{ name, hash, ready, open string }{
		{"sessions", "#/", `document.querySelector('.page-head .btn')`, `document.querySelector('[data-view=list]') && (document.querySelector('[data-view=list]').getAttribute('aria-pressed') === 'true' || __browserClick(document.querySelector('[data-view=list]'))), ''`},
		{"radar", "#/", `document.querySelector('.radar-scope [role=option]') && document.fonts.status === 'loaded'`, `__browserClick(document.querySelector('[data-view=radar]')), ''`},
		{"machines", "#/machines", `document.querySelector('.page-head .btn')`, ``},
		{"inbox", "#/inbox", `document.querySelector('.view .btn, .view .chip')`, ``},
		{"settings", "#/settings", `document.querySelector('.view .btn, .view .switch')`, ``},
		{"launch", "#/", `document.querySelector('dialog[open] .btn')`, `__browserClick([...document.querySelectorAll('.page-head .btn, .fab')].find((b) => /Launch/.test(b.textContent) && b.getClientRects().length)), ''`},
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
					if page.open != "" {
						p.waitFor(`document.querySelector('.page-head .btn') || document.querySelector('[data-view]')`)
						p.read(page.open)
					}
					p.waitFor(page.ready)
					p.read(`scrollTo(0, 0), ''`)
					p.shoot(page.name)
					if got := p.read(buttonScale); got != "" {
						t.Errorf("%s: %s", page.name, got)
					}
				}
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}
