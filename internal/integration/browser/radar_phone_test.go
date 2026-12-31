//go:build browser

package browser

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// readoutInView reads the readout: the shown counts, those not wholly inside the readout's box, and the more cue. It
// answers {shown, out, cue (the cue's text, empty while it is hidden), label, ok}; ok says the cue shows exactly while a
// count is out of view, and names how many, and that each count out of view is transparent and each in view opaque, so
// that no count shows in part.
const readoutInView = `(() => {
 const hud = document.querySelector('.radar-hud'), cue = document.querySelector('.radar-hud-more'), f = document.querySelector('.radar-frame');
 const down = f.classList.contains('radar-dock-side'), box = hud.getBoundingClientRect();
 const shown = [...hud.querySelectorAll('.radar-hud-item')].filter((b) => !b.hidden);
 const out = shown.filter((b) => { const r = b.getBoundingClientRect(); return down ? r.top < box.top - 0.5 || r.bottom > box.bottom + 0.5 : r.left < box.left - 0.5 || r.right > box.right + 0.5; });
 const c = cue.getBoundingClientRect(), visible = !cue.hidden && c.width > 0 && c.height > 0;
 const label = cue.getAttribute('aria-label') || '';
 const whole = shown.every((b) => getComputedStyle(b).opacity === (out.includes(b) ? '0' : '1'));
 const ok = whole && (out.length ? visible && cue.textContent === '+' + out.length && label === out.length + (out.length === 1 ? ' more state' : ' more states') : cue.hidden);
 return {shown: shown.length, out: out.length, cue: cue.hidden ? '' : cue.textContent, label, ok};
})()`

// tabReach is how far a shown tab bar reaches up into the window, or 0.
const tabReach = `(() => { const t = document.querySelector('.tabbar'), b = t && t.getBoundingClientRect(), cs = t && getComputedStyle(t);
 return t && b.height > 0 && cs.display !== 'none' && cs.visibility !== 'hidden' && b.top < innerHeight ? Math.ceil(innerHeight - b.top) : 0; })()`

// immersiveFrame says that the frame fills the window as an immersive frame does: the class, a top bar that is not sticky
// and has scrolled out of the window, the frame's top 4 px under the window's top, and the frame as tall as the window less
// 8 px and a shown tab bar, so that its bottom is above the tab bar, its square at its top (the rule gives the square's
// side, radarRule).
const immersiveFrame = `(() => {
 const f = document.querySelector('.radar-frame'), r = f.getBoundingClientRect(), s = document.querySelector('.radar-scope').getBoundingClientRect(), top = document.querySelector('.topbar');
 const tab = ` + tabReach + `;
 return f.classList.contains('radar-immersive') && getComputedStyle(top).position === 'static' && top.getBoundingClientRect().bottom <= 0.5 &&
   Math.abs(r.top - 4) < 1 && Math.abs(r.height - (innerHeight - 8 - tab)) < 1 && r.bottom <= innerHeight - tab + 0.5 && Math.abs(s.top - r.top) < 1 && s.height <= r.height + 0.5;
})()`

// sectorNamesWhole says that the last drawing of the scope's static layer named each machine's sector with a form of its
// name that is not cut short (the scope's data-sector-names holds the names as last drawn, glyph by glyph).
const sectorNamesWhole = `(() => { const n = {}; JSON.parse(document.querySelector('.radar-scope').getAttribute('data-sector-names') || '[]').forEach((t) => { const m = /^(ALPHA|BETA)\b/.exec(t); if (m) n[m[1]] = t; }); return ['ALPHA', 'BETA'].every((k) => typeof n[k] === 'string' && n[k].startsWith(k + ' · ') && !n[k].includes('…')); })()`

// launchClear says that the panel's last row, with the panel scrolled to its end, is above the floating Launch, and that
// the panel's body ends with the room the Launch takes above the panel's bottom where the frame rests: 20 px above the
// window's bottom, or for an immersive frame 4 px above the tab bar. It answers {ok, last, launch, bottom, tail}.
const launchClear = `(() => {
 const panel = document.querySelector('.radar-panel'), body = panel.querySelector('.radar-panel-body');
 const launch = [...document.querySelectorAll('.page-head .btn.primary')].find((b) => getComputedStyle(b).position === 'fixed');
 if (!launch) return {ok: false, why: 'no floating Launch'};
 panel.scrollTop = panel.scrollHeight;
 const l = launch.getBoundingClientRect(), p = panel.getBoundingClientRect();
 let last = 0;
 for (const e of body.querySelectorAll('.radar-attention-item, .radar-item, .radar-reading, .radar-items > summary, .radar-prompt')) {
   const r = e.getBoundingClientRect(); if (r.height > 0 && getComputedStyle(e).display !== 'none') last = Math.max(last, Math.min(r.bottom, p.bottom));
 }
 const tail = parseFloat(getComputedStyle(document.querySelector('.radar-frame')).getPropertyValue('--radar-panel-tail')) || 0;
 const rest = document.querySelector('.radar-frame').classList.contains('radar-immersive') ? 4 + ` + tabReach + ` : 20;
 const want = Math.max(0, Math.ceil(innerHeight - l.top) + 8 - rest);
 return {ok: last > 0 && last <= l.top + 0.5 && Math.abs(tail - want) < 1, last, launch: l.top, bottom: p.bottom, tail, want};
})()`

// The radar on the owner's Android phone, at its real viewports (console-api.md, "Size and full screen", "Layout and panel",
// "The readout"), beside the emulated phone sizes: on its side in Chrome (1040x300) and in the installed app (1040x420), and
// upright in Chrome (480x860) and in the app (480x990); 390x844 and 844x390 are the emulated phone's. On its side the frame is
// immersive: the page's top bar scrolls away once and the square takes the window's height less 8 px, following the browser's
// bars as the window's height changes, without scrolling the page again; the rail has two columns and every count shows, and
// the sector names are whole. At 844x390 the rail keeps one column and the more cue names the counts out of view and scrolls
// to them. Upright the frame is Below with the counts and the controls on one row (every count shows at 480 px wide, and at 390 px the more cue names those out of view), the page head leaves its title to the top
// bar, and the panel's last rows scroll clear of the floating Launch. Two more windows on their side are immersive: a desk's
// at 1280x480 with a fine pointer, and a phone's at 667x375, where the tab bar shows and the frame ends above it with the
// panel's last rows clear of the Launch. Showing List and then Radar again scrolls the page for the frame anew.
func TestRadarOnAndroidViewports(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	cookie := w.signIn()
	type viewportCase struct {
		width, height int64
		side          bool // on its side: immersive
		cue           bool // a count is out of view, so the more cue shows
		desk          bool // a desk: no mobile or touch emulation, a fine pointer
		whole         bool // on its side, the square takes the frame's whole height beside a rail of two columns
		tab           bool // the tab bar shows
	}
	for _, size := range []viewportCase{
		{width: 1040, height: 300, side: true, whole: true}, {width: 1040, height: 420, side: true, whole: true},
		{width: 480, height: 860, tab: true}, {width: 480, height: 990, tab: true}, {width: 390, height: 844, tab: true},
		{width: 844, height: 390, side: true, cue: true},
		{width: 1280, height: 480, side: true, desk: true}, {width: 667, height: 375, side: true, tab: true},
	} {
		t.Run(fmt.Sprintf("%dx%d", size.width, size.height), func(t *testing.T) {
			p := (&terminalWorld{world: w}).openTerminalPage(t, path, map[bool]string{false: "phone", true: "desk"}[size.desk], "dark", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			p.prefix = fmt.Sprintf("android-%dx%d", size.width, size.height)
			viewport := func(width, height int64) {
				t.Helper()
				if size.desk {
					p.do(chromedp.EmulateViewport(width, height))
				} else {
					p.do(chromedp.EmulateViewport(width, height, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3)))
				}
				p.waitFor(fmt.Sprintf(`innerWidth === %d && innerHeight === %d`, width, height))
			}
			p.navigate(w.base + "/#/")
			viewport(size.width, size.height)
			p.waitFor(`document.querySelector('[data-view=radar]')`)
			p.read(`String(__browserClick(document.querySelector('[data-view=radar]')))`)
			p.waitFor(`document.querySelector('.radar-scope [role=option]') && document.fonts.status === 'loaded' && document.querySelectorAll('.radar-attention > .radar-attention-owner').length >= 1`)
			p.waitFor(radarRuleHolds("sessions"))
			p.waitFor(barClearOfCircle + `.length === 0`)
			p.waitFor(`(` + readoutInView + `).ok && (` + readoutInView + `).shown === 5`)
			// A desk's pointer is not coarse (the headless shell reports none), which gives the bar its desk sizes.
			p.waitFor(`matchMedia('(pointer: coarse)').matches === ` + fmt.Sprint(!size.desk) + ` && (` + tabReach + ` > 0) === ` + fmt.Sprint(size.tab))
			if size.side {
				p.waitFor(immersiveFrame)
				p.waitFor(sectorNamesWhole)
				if size.whole {
					p.waitFor(`document.querySelector('.radar-beside.radar-dock-side') && Math.abs(document.querySelector('.radar-scope').getBoundingClientRect().height - (innerHeight - 8)) < 1`)
				}
				if size.cue {
					// One column, which would cost the square 56 px as two: the readout scrolls with the cue.
					p.waitFor(`!document.querySelector('.radar-rail-split') && (` + readoutInView + `).out > 0`)
					p.read(`window.__firstOut = (() => { const hud = document.querySelector('.radar-hud'), box = hud.getBoundingClientRect();
						return [...hud.querySelectorAll('.radar-hud-item')].find((b) => !b.hidden && b.getBoundingClientRect().bottom > box.bottom + 0.5); })(); 'ok'`)
					x, y := p.pointAt(`.radar-hud-more`)
					p.tapAt(x, y)
					p.waitFor(`(() => { const hud = document.querySelector('.radar-hud'), box = hud.getBoundingClientRect(), r = __firstOut.getBoundingClientRect();
						return hud.scrollTop > 0 && r.top >= box.top - 0.5 && r.bottom <= box.bottom + 0.5; })() && (` + readoutInView + `).ok`)
				} else if size.whole {
					p.waitFor(`document.querySelector('.radar-rail-split') && (` + readoutInView + `).out === 0`)
				}
				if size.tab {
					// The frame rests 4 px under the window's top, its bottom 4 px above the tab bar: the panel's last rows scroll clear
					// of the Launch.
					p.read(`(() => { const b = document.querySelector('.radar-panel-toggle'); if (b.getAttribute('aria-expanded') !== 'true') __browserClick(b); return ''; })()`)
					p.waitFor(`!document.querySelector('.radar-panel').hidden && document.querySelector('.radar-panel').getBoundingClientRect().bottom <= innerHeight - ` + tabReach + ` + 0.5 && ` + immersiveFrame)
					if got := p.read(`JSON.stringify(` + launchClear + `)`); !strings.Contains(got, `"ok":true`) {
						t.Fatalf("the Launch covers the panel's last rows where the immersive frame rests: %s", got)
					}
				}
				p.shoot("immersive")
				// The browser's bars hide: the window is 60 px taller (up to 500 px), and the square follows without the page scrolling.
				scrolled := p.read(`String(scrollY)`)
				viewport(size.width, min(size.height+60, 500))
				p.waitFor(immersiveFrame + ` && String(scrollY) === ` + js(scrolled))
				p.waitFor(radarRuleHolds("sessions"))
				viewport(size.width, size.height)
				p.waitFor(immersiveFrame + ` && String(scrollY) === ` + js(scrolled))
				// Once: scrolled back to the page's head, a new layout leaves the page where the owner put it.
				p.read(`scrollTo(0, 0), 'ok'`)
				p.waitFor(`scrollY === 0 && document.querySelector('.topbar').getBoundingClientRect().top === 0`)
				viewport(size.width, size.height+10)
				p.waitFor(radarRuleHolds("sessions") + ` && Math.abs(document.querySelector('.radar-frame').getBoundingClientRect().height - (innerHeight - 8 - ` + tabReach + `)) < 1`)
				p.waitFor(`scrollY === 0`)
				// Upright and back on its side, the frame is immersive anew and the page scrolls for it again.
				viewport(size.height, size.width)
				p.waitFor(`!document.querySelector('.radar-immersive') && document.querySelector('.radar-below')`)
				viewport(size.width, size.height)
				p.waitFor(immersiveFrame)
				p.waitFor(radarRuleHolds("sessions"))
				// List and Radar again: the page scrolls for the frame anew.
				p.read(`scrollTo(0, 0), __browserClick(document.querySelector('[data-view=list]')), 'ok'`)
				p.waitFor(`scrollY === 0 && !document.querySelector('.radar-frame')?.isConnected && document.querySelector('[data-view=list][aria-pressed=true]')`)
				p.read(`String(__browserClick(document.querySelector('[data-view=radar]')))`)
				p.waitFor(immersiveFrame)
				p.waitFor(radarRuleHolds("sessions"))
			} else {
				p.waitFor(`document.querySelector('.radar-below.radar-dock-top') && !document.querySelector('.radar-immersive') && getComputedStyle(document.querySelector('.topbar')).position === 'sticky'`)
				// One row holds the counts and the controls: at 480 px every count shows; narrower, the readout scrolls with the more cue.
				p.waitFor(`(` + readoutInView + `).ok && ((` + readoutInView + `).out === 0) === ` + fmt.Sprint(size.width >= 480))
				// The top bar names the page; the page head keeps its heading for screen readers only.
				p.waitFor(`(() => { const h = document.querySelector('.page-head h1'), r = h.getBoundingClientRect(), bar = document.querySelector('.bar-title');
					return h.textContent === 'Sessions' && r.width <= 1 && r.height <= 1 && bar.textContent === 'Sessions' && bar.getBoundingClientRect().width > 40 &&
						document.querySelector('.page-head .view-toggle').getBoundingClientRect().width > 0; })()`)
				// The panel's last rows scroll clear of the floating Launch: with the panel's bottom where the frame rests, 20 px above the
				// window's bottom, and at the page's end.
				p.read(`(() => { const p = document.querySelector('.radar-panel').getBoundingClientRect(); window.__rest = Math.round(scrollY + p.bottom - (innerHeight - 20)); scrollTo(0, __rest); return 'ok'; })()`)
				p.waitFor(`scrollY === __rest && Math.abs(document.querySelector('.radar-panel').getBoundingClientRect().bottom - (innerHeight - 20)) < 1`)
				if got := p.read(`JSON.stringify(` + launchClear + `)`); !strings.Contains(got, `"ok":true`) {
					t.Fatalf("the Launch covers the panel's last rows where the panel rests: %s", got)
				}
				p.read(`scrollTo(0, document.documentElement.scrollHeight), 'ok'`)
				p.waitFor(`scrollY > 0 && scrollY === document.documentElement.scrollHeight - innerHeight`)
				p.waitFor(`(` + launchClear + `).ok`)
				p.shoot("upright")
			}
			if errs := p.errs(); len(errs) > 0 {
				t.Fatal(errs)
			}
		})
	}
}
