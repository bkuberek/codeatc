//go:build browser

package browser

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// waitClean waits until a check that answers what is wrong answers "", and fails with its last answer.
func waitClean(p *terminalPage, check string) {
	p.t.Helper()
	if err := chromedp.Do(p.ctx, poll("("+check+") === ''")); err != nil {
		p.t.Fatalf("%s: %v", p.read("String("+check+")"), strings.SplitN(err.Error(), "\n", 2)[0])
	}
}

// zoomPlaced checks the zoom controls (console-api.md, "Zoom and pan", Controls). want "none": a coarse pointer shows no zoom
// button at all. want "corner": a row of round buttons 24 px across with a 32 px hit area, 10 px in from the square's
// bottom-left corner, and at 1x (zoomed false) every shown button and the group lie at least 8 px outside the rim (half the
// square less 20 px under 420 px, else 26 px), as the bar must. It answers what is wrong, or "".
const zoomPlaced = `((want, zoomed) => {
 const f = document.querySelector('.radar-frame'), s = document.querySelector('.radar-scope').getBoundingClientRect();
 const group = document.querySelector('.radar-zoom'), shown = [...group.querySelectorAll('button')].filter((b) => b.getClientRects().length > 0);
 if (want === 'none') return f.classList.contains('radar-zoom-none') && shown.length === 0 && getComputedStyle(group).display === 'none' ? '' : 'zoom buttons show for a coarse pointer';
 if (f.classList.contains('radar-zoom-none') || shown.length < 2) return 'no zoom buttons for a fine pointer';
 const cx = s.left + s.width / 2, cy = s.top + s.height / 2, rim = s.width / 2 - (s.width < 420 ? 20 : 26), bad = [];
 for (const e of zoomed ? [] : [group, ...shown]) {
   const r = e.getBoundingClientRect(), nx = Math.max(r.left, Math.min(cx, r.right)), ny = Math.max(r.top, Math.min(cy, r.bottom));
   if (Math.hypot(cx - nx, cy - ny) < rim + 8 - 0.5) bad.push((e.getAttribute('aria-label') || 'the group') + ' comes within 8 px of the rim');
 }
 for (const b of shown) {
   const r = b.getBoundingClientRect(), cs = getComputedStyle(b), after = getComputedStyle(b, '::after');
   if (Math.abs(r.width - 24) > 0.5 || Math.abs(r.height - 24) > 0.5 || parseFloat(cs.borderTopLeftRadius) < 11.5) bad.push(b.getAttribute('aria-label') + ' is ' + r.width + 'x' + r.height + ', not round and 24 px');
   if (parseFloat(after.width) < 31.5 || parseFloat(after.height) < 31.5) bad.push(b.getAttribute('aria-label') + "'s hit area is " + after.width + ' by ' + after.height);
   if (Math.abs(r.top - shown[0].getBoundingClientRect().top) > 0.5) bad.push('the buttons are not a row');
 }
 const g = shown[0].getBoundingClientRect();
 if (Math.abs(g.left - s.left - 10) > 1 || Math.abs(s.bottom - g.bottom - 10) > 1) bad.push('the row is not 10 px in from the corner');
 return bad.slice(0, 4).join('; ');
})`

// zoomRingWhole checks the focused zoom button: its focus outline shows (:focus-visible), and neither a box that clips it
// nor the stage's edge cuts it. It answers what is wrong, or "".
const zoomRingWhole = `(() => {
 const b = document.activeElement, st = document.querySelector('.radar-stage').getBoundingClientRect();
 if (!b || !b.closest('.radar-zoom')) return 'the focus is not on a zoom button: ' + (b && b.className);
 const cs = getComputedStyle(b), w = parseFloat(cs.outlineWidth) || 0, o = parseFloat(cs.outlineOffset) || 0, r = b.getBoundingClientRect(), name = b.getAttribute('aria-label');
 if (!b.matches(':focus-visible') || cs.outlineStyle === 'none' || w === 0) return name + ' shows no focus outline';
 const ring = {l: r.left - o - w, t: r.top - o - w, r: r.right + o + w, b: r.bottom + o + w};
 if (ring.l < st.left - 0.5 || ring.t < st.top - 0.5 || ring.r > st.right + 0.5 || ring.b > st.bottom + 0.5) return name + "'s focus outline passes the stage's edge";
 for (let e = b.parentElement; e && e !== document.body; e = e.parentElement) {
   const s = getComputedStyle(e); if (s.overflowX === 'visible' && s.overflowY === 'visible') continue;
   const c = e.getBoundingClientRect();
   if (ring.l < c.left - 0.5 || ring.t < c.top - 0.5 || ring.r > c.right + 0.5 || ring.b > c.bottom + 0.5) return name + "'s focus outline is cut by " + e.className;
 }
 return '';
})()`

// zoomFocusWhole reaches each shown zoom button with the keyboard (Shift+Tab away from it and Tab back, so the browser
// shows its focus ring) and answers what is wrong with the rings, or "".
func zoomFocusWhole(p *terminalPage) string {
	p.t.Helper()
	n, err := strconv.Atoi(p.read(`String([...document.querySelectorAll('.radar-zoom button')].filter((e) => e.getClientRects().length > 0).length)`))
	if err != nil {
		p.t.Fatal(err)
	}
	var bad []string
	for i := range n {
		p.read(fmt.Sprintf(`[...document.querySelectorAll('.radar-zoom button')].filter((e) => e.getClientRects().length > 0)[%d].focus(), ''`, i))
		p.do(chromedp.KeyEvent(kb.Tab, chromedp.KeyModifiers(chromedp.ModifierShift)))
		p.do(chromedp.KeyEvent(kb.Tab))
		if got := p.read(zoomRingWhole); got != "" {
			bad = append(bad, got)
		}
	}
	p.read(`document.activeElement && document.activeElement.blur(), ''`)
	return strings.Join(bad, "; ")
}

// sectorNamesShort says what is wrong with the sector names the scope last drew on the Sessions page, or "": each machine's
// is its short form, the name, the workers over the cap with W, the coordinators with C and the other sessions as +N, each
// left out when 0 ("ALPHA · 3/2 W · +1"), never a unit in words and never cut; and the scope's title says the numbers in
// words ("3 of 2 workers").
const sectorNamesShort = `(() => {
 const names = JSON.parse(document.querySelector('.radar-scope').getAttribute('data-sector-names') || '[]'), bad = [];
 for (const k of ['ALPHA', 'BETA']) {
   const n = names.find((t) => t.startsWith(k));
   if (!n) { bad.push(k + ' is not named'); continue; }
   if (!/^(ALPHA|BETA)( · \d+\/\d+ W)?( · \d+ C)?( · \+\d+)?$/.test(n) || /SESSION|WORKER|…/.test(n)) bad.push(k + ' is named ' + JSON.stringify(n));
 }
 if (!/alpha: \d+ of \d+ workers/.test(document.querySelector('.radar-scope').title)) bad.push('the title says ' + JSON.stringify(document.querySelector('.radar-scope').title));
 return bad.join('; ');
})()`

// The zoom controls never lie over the circle (owner, G50). A phone or any coarse pointer has no zoom buttons: two fingers pinch
// and one drags (TestRadarZoomAndPan), and the keys still zoom; the square keeps all its room, upright (360x740 to 480x990) and
// on its side (844x390, 1040x300, 1040x420, 667x375). A fine pointer (a desk's 1440x900, 1280x480 on its side and 2560x1440
// with the bar over the corners) keeps a row of round 24 px buttons 10 px in from the square's bottom-left corner, 8 px
// outside the rim, at 1x and zoomed (Fit shows) each with a hit area that lands on it and on no neighbour and its focus
// outline whole. The sector names are the short form at every size. With ATC_BROWSER_SHOTS set it keeps a screenshot of
// each, light and dark.
func TestRadarZoomClearOfTheCircle(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	cookie := w.signIn()
	for _, size := range []struct {
		width, height int64
		desk          bool
	}{
		{width: 360, height: 740}, {width: 390, height: 844}, {width: 412, height: 915}, {width: 480, height: 990},
		{width: 844, height: 390}, {width: 1040, height: 420}, {width: 1040, height: 300}, {width: 667, height: 375},
		{width: 1440, height: 900, desk: true}, {width: 1280, height: 480, desk: true}, {width: 2560, height: 1440, desk: true},
	} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(fmt.Sprintf("%dx%d-%s", size.width, size.height, scheme), func(t *testing.T) {
				p := (&terminalWorld{world: w}).openTerminalPage(t, path, map[bool]string{false: "phone", true: "desk"}[size.desk], scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = fmt.Sprintf("zoom-place-%dx%d-%s", size.width, size.height, scheme)
				if size.desk {
					p.do(chromedp.EmulateViewport(size.width, size.height))
				} else {
					p.do(chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3)))
				}
				p.navigate(w.base + "/#/")
				p.waitFor(fmt.Sprintf(`innerWidth === %d && innerHeight === %d && document.querySelector('[data-view=radar]')`, size.width, size.height))
				p.read(`String(__browserClick(document.querySelector('[data-view=radar]')))`)
				p.waitFor(`document.querySelector('.radar-scope [role=option]') && document.fonts.status === 'loaded'`)
				p.waitFor(radarRuleHolds("sessions"))
				want := map[bool]string{false: "none", true: "corner"}[size.desk]
				waitClean(p, `(`+zoomPlaced+`)(`+js(want)+`, false)`)
				p.waitFor(`(` + readoutInView + `).ok`)
				waitClean(p, sectorNamesShort)
				if got := p.read(hitEdges); got != "" {
					t.Errorf("hit areas at 1x: %s", got)
				}
				if got := zoomFocusWhole(p); got != "" {
					t.Errorf("at 1x: %s", got)
				}
				p.shoot("1x")
				// Zoomed with the + key, as a keyboard does on any pointer: on a coarse pointer still no button shows; on a fine
				// one Fit joins the row, every hit area still its own.
				p.read(`document.querySelector('.radar-scope').focus(), document.querySelector('.radar-scope').dispatchEvent(new KeyboardEvent('keydown', {key: '+', bubbles: true})), ''`)
				p.waitFor(`document.querySelector('.radar-scope').dataset.zoom === '1.5'`)
				waitClean(p, `(`+zoomPlaced+`)(`+js(want)+`, true)`)
				if size.desk {
					p.waitFor(`!document.querySelector('.radar-zoom-fit').hidden`)
					if got := p.read(hitEdges); got != "" {
						t.Errorf("hit areas zoomed: %s", got)
					}
					if got := zoomFocusWhole(p); got != "" {
						t.Errorf("zoomed: %s", got)
					}
				}
				p.shoot("zoomed")
				p.read(`document.querySelector('.radar-scope').focus(), document.querySelector('.radar-scope').dispatchEvent(new KeyboardEvent('keydown', {key: '0', bubbles: true})), ''`)
				p.waitFor(`document.querySelector('.radar-scope').dataset.zoom === '1' && (` + readoutInView + `).ok`)
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}

// cardWhole checks the selected blip's card in the panel with the page scrolled to its end and the panel at its top: every
// action of the card is inside the window, under the sticky top bar, inside the panel's box, above the tab bar and the
// floating Launch, and the element at its middle is the action itself, so that nothing covers it. It answers what is wrong,
// or "".
const cardWhole = `(() => {
 const panel = document.querySelector('.radar-panel'), card = panel.querySelector('.radar-card:not(.hidden)');
 if (!card) return 'no card';
 panel.scrollTop = 0;
 const p = panel.getBoundingClientRect(), box = {t: p.top + panel.clientTop, b: p.top + panel.clientTop + panel.clientHeight};
 const top = document.querySelector('.topbar').getBoundingClientRect().bottom, tab = document.querySelector('.tabbar').getBoundingClientRect().top;
 const launch = [...document.querySelectorAll('.page-head .btn.primary')].find((b) => getComputedStyle(b).position === 'fixed');
 const l = launch ? launch.getBoundingClientRect() : null, bad = [];
 const actions = [...card.querySelectorAll('.radar-card-actions button, .radar-card-actions a')];
 if (actions.length < 2) return 'the card has ' + actions.length + ' actions';
 for (const a of actions) {
   const r = a.getBoundingClientRect(), name = a.getAttribute('aria-label') || a.textContent.trim();
   if (r.top < Math.max(0, top, box.t) - 0.5 || r.bottom > Math.min(innerHeight, tab, box.b) + 0.5 || r.left < 0 || r.right > innerWidth) { bad.push(name + ' is clipped: ' + Math.round(r.top) + '..' + Math.round(r.bottom) + ' in ' + Math.round(Math.max(top, box.t)) + '..' + Math.round(Math.min(tab, box.b))); continue; }
   if (l && r.bottom > l.top + 0.5 && r.right > l.left + 0.5 && r.left < l.right - 0.5) bad.push(name + ' is under the Launch');
   const at = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
   if (!at || !a.contains(at)) bad.push(name + ' is covered by ' + (at ? at.className : 'nothing'));
 }
 return bad.slice(0, 4).join('; ');
})()`

// The radar's panel on a phone upright shows a selected session's whole card (owner, G50): the panel is as tall as the window
// holds it with the page scrolled to its end, so a card with every action shows whole, none clipped by the panel's bottom nor
// under the tab bar or the floating Launch, light and dark. The test selects, with the keyboard, the session whose card is the
// tallest (one with steps and a note). With ATC_BROWSER_SHOTS set it keeps a screenshot of each.
func TestRadarPhonePanelShowsTheWholeCard(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	cookie := w.signIn()
	for _, size := range []struct{ width, height int64 }{{360, 740}, {390, 844}, {412, 915}, {480, 990}} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(fmt.Sprintf("%dx%d-%s", size.width, size.height, scheme), func(t *testing.T) {
				p := (&terminalWorld{world: w}).openTerminalPage(t, path, "phone", scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = fmt.Sprintf("panel-card-%dx%d-%s", size.width, size.height, scheme)
				p.do(chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3)))
				p.navigate(w.base + "/#/")
				p.waitFor(fmt.Sprintf(`innerWidth === %d && innerHeight === %d && document.querySelector('[data-view=radar]')`, size.width, size.height))
				p.read(`String(__browserClick(document.querySelector('[data-view=radar]')))`)
				p.waitFor(`document.querySelector('.radar-scope [role=option]') && document.fonts.status === 'loaded' && !document.querySelector('.radar-panel').hidden`)
				p.waitFor(radarRuleHolds("sessions"))
				// Walk the options with the arrow keys and keep the one whose card is the tallest (a session with steps and a note).
				p.read(`(() => { const s = document.querySelector('.radar-scope'), key = (k) => s.dispatchEvent(new KeyboardEvent('keydown', {key: k, bubbles: true}));
					const tall = () => { const c = document.querySelector('.radar-panel .radar-card:not(.hidden)'); return c ? c.getBoundingClientRect().height : 0; };
					s.focus(); key('Home'); let best = 0, most = tall(); const n = s.querySelectorAll('[role=option]').length;
					for (let i = 1; i < n; i++) { key('ArrowDown'); if (tall() > most + 0.5) { most = tall(); best = i; } }
					key('Home'); for (let i = 0; i < best; i++) key('ArrowDown'); window.__tallest = most; return String(most); })()`)
				p.waitFor(`Math.abs(document.querySelector('.radar-panel .radar-card:not(.hidden)').getBoundingClientRect().height - __tallest) < 1 && document.querySelectorAll('.radar-panel .radar-card:not(.hidden) .radar-card-actions > *').length >= 2`)
				p.read(`scrollTo(0, document.documentElement.scrollHeight), ''`)
				p.waitFor(`scrollY > 0 && Math.abs(scrollY - (document.documentElement.scrollHeight - innerHeight)) < 1`)
				waitClean(p, cardWhole)
				p.shoot("card")
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}

// installNames draws a scope of n machine sectors, each name a different length, on a host width px wide, and records the
// glyphs its static layer draws (their places and widths, in CSS pixels), as TestRadarScope does.
const installNames = `((width, n) => {
  if (window.__namesStop) window.__namesStop();
  const host = document.createElement('div'); host.style.cssText = 'position:fixed;top:0;left:0;width:' + width + 'px;z-index:20;background:#070b14';
  document.body.appendChild(host);
  const proto = CanvasRenderingContext2D.prototype, fillText = proto.fillText, clearRect = proto.clearRect;
  const rec = window.__names = { glyphs: [], side: 0 };
  const mine = (ctx) => !ctx.canvas.isConnected;
  proto.clearRect = function (...args) { if (mine(this)) rec.glyphs = []; return clearRect.apply(this, args); };
  proto.fillText = function (text, ...rest) {
    if (mine(this)) { const t = this.getTransform(), k = Math.hypot(t.a, t.b); rec.side = this.canvas.width / k; rec.glyphs.push({ x: t.e / k, y: t.f / k, w: this.measureText(text).width }); }
    return fillText.call(this, text, ...rest);
  };
  const keys = ['alpha', 'beta', 'gamma', 'delta', 'epsilon'].slice(0, n);
  const sectors = keys.map((k, i) => {
    const runway = { workers: i, cap: 4 + 3 * i, fill: 0.2, blocked: false }, names = LabRadar.sectorNames(k, i + 1, runway, { coordinators: i % 2, others: 2 * i });
    return { key: k, name: names[0], names, runway };
  });
  const probe = LabRadar.scope({ label: 'Names fixture', toolbar: { storageKey: 'names-probe-' + width + '-' + n } });
  host.appendChild(probe.node);
  probe.setControls([], 0);
  probe.update(keys.map((k, i) => ({ id: 'names-' + i, sector: k, r: LabRadar.RING.idle, tone: 'idle', label: 'idle ' + i })), sectors, 'Names fixture');
  probe.attached();
  window.__namesStop = () => { probe.stop(); host.remove(); proto.fillText = fillText; proto.clearRect = clearRect; window.__namesStop = null; };
  return 'ok';
})`

// namesCentred measures each drawn sector name's arc: the bearing of the middle of the run from its first glyph's outer edge to
// its last glyph's, against its sector's middle bearing (the sectors divide the circle equally from the top, clockwise). It
// answers what is off by more than half a degree, or "" once every sector is named.
const namesCentred = `((n) => {
  const rec = window.__names;
  const scope = [...document.querySelectorAll('.radar-scope')].pop(), names = JSON.parse(scope.getAttribute('data-sector-names') || '[]');
  if (names.length !== n) return 'named ' + names.length + ' of ' + n;
  const c = rec.side / 2, keys = ['ALPHA', 'BETA', 'GAMMA', 'DELTA', 'EPSILON'], wrap = (a) => Math.atan2(Math.sin(a), Math.cos(a)), bad = [];
  let i = 0;
  for (const name of names) {
    const count = Array.from(name).length, gl = rec.glyphs.slice(i, i + count); i += count;
    if (gl.length !== count) return 'the glyphs of ' + name + ' are not all drawn';
    const k = keys.findIndex((key) => name.startsWith(key.slice(0, 2)));
    const at = Math.hypot(gl[0].x - c, gl[0].y - c), a0 = Math.atan2(gl[0].y - c, gl[0].x - c), aN = Math.atan2(gl[count - 1].y - c, gl[count - 1].x - c);
    const dir = count > 1 ? Math.sign(wrap(aN - a0)) || 1 : 1, from = a0 - dir * gl[0].w / 2 / at, to = aN + dir * gl[count - 1].w / 2 / at;
    const mid = from + wrap(to - from) / 2, want = -Math.PI / 2 + (k + 0.5) * 2 * Math.PI / n, off = Math.abs(wrap(mid - want)) * 180 / Math.PI;
    if (off > 0.5) bad.push(name + ' is ' + off.toFixed(2) + '° off its sector\'s middle');
  }
  return bad.join('; ');
})`

// Every sector's name is centred on its sector's middle bearing (owner, G50), with one to five sectors and names of unequal
// lengths, on squares from a phone's to a desk's, in the fixture's bar and zoom places: a name that would meet a control or the
// square's edge there is cut where it stands, never moved along its arc. The names' run is measured from the glyphs the
// canvas draws.
func TestRadarSectorNamesCentred(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		t.Run(size, func(t *testing.T) {
			p := (&terminalWorld{world: w}).openTerminalPage(t, path, size, "dark", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			p.navigate(w.base + "/#/")
			p.waitFor(`typeof LabRadar !== 'undefined' && document.querySelector('.session-list') && document.fonts.status === 'loaded'`)
			widths := []int{300, 356, 448}
			if size == "desk" {
				widths = []int{448, 700, 1000}
			}
			for _, width := range widths {
				for n := 1; n <= 5; n++ {
					p.read(fmt.Sprintf(`%s(%d, %d)`, installNames, width, n))
					if err := chromedp.Do(p.ctx, poll(fmt.Sprintf(`(%s)(%d) === ''`, namesCentred, n))); err != nil {
						t.Errorf("%d px, %d sectors: %s", width, n, p.read(fmt.Sprintf(`String((%s)(%d))`, namesCentred, n)))
					}
				}
			}
			p.read(`window.__namesStop && window.__namesStop(), ''`)
			if errs := p.errs(); len(errs) > 0 {
				t.Fatal(errs)
			}
		})
	}
}
