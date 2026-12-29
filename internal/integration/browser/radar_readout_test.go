//go:build browser

package browser

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp/kb"
)

// radarDriver is what the readout checks need of a page: running JavaScript, waiting on a condition, and pressing a key.
type radarDriver struct {
	t       *testing.T
	read    func(string) string
	waitFor func(string)
	press   func(string)
}

// installFrames records what the radar's canvas draws, one frame at a time (a frame starts at the canvas's clearRect): every
// text it draws, and every body it fills (a dot of radius window.__bodyR, 4.5 px by default) with its opacity and colour. A radar that draws nothing
// gives no frame, so a condition on frames never passes on silence.
const installFrames = `(() => {
 if (window.__frames) window.__frames.restore();
 const proto = CanvasRenderingContext2D.prototype, main = () => document.querySelector('.radar-scope canvas');
 const clear = proto.clearRect, arc = proto.arc, fill = proto.fill, text = proto.fillText, state = { done: [], cur: null };
 let last = null;
 proto.clearRect = function (...a) { if (this.canvas === main()) { if (state.cur) { state.done.push(state.cur); if (state.done.length > 8) state.done.shift(); } state.cur = { texts: [], bodies: [] }; } return clear.apply(this, a); };
 proto.arc = function (x, y, r, ...rest) { if (this.canvas === main()) last = { x, y, r }; return arc.call(this, x, y, r, ...rest); };
 proto.fill = function (...a) { if (state.cur && this.canvas === main() && last && Math.abs(last.r - (window.__bodyR || 4.5)) < 0.01) state.cur.bodies.push({ x: last.x, y: last.y, alpha: this.globalAlpha, fill: String(this.fillStyle) }); return fill.apply(this, a); };
 proto.fillText = function (t, ...a) { if (state.cur && this.canvas === main()) state.cur.texts.push(String(t)); return text.call(this, t, ...a); };
 state.restore = () => { proto.clearRect = clear; proto.arc = arc; proto.fill = fill; proto.fillText = text; delete window.__frames; };
 state.last = (n) => state.done.slice(-n);
 window.__frames = state;
 return 'ok';
})()`

// handlesJS lists the names the radar's rows give its blips (a session's handle, a work item's ID).
const handlesJS = `[...document.querySelectorAll('.radar-item-id')].map((e) => e.textContent.replace(/^\s*✓\s*/, '').trim())`

// readoutJS describes the readout: each visible count as tone:number:accessible name:title, in order.
const readoutJS = `[...document.querySelectorAll('.radar-hud-item:not([hidden])')].map((b) => b.dataset.tone + ':' + b.querySelector('.radar-hud-n').textContent + ':' + b.getAttribute('aria-label') + ':' + b.title + ':' + b.getAttribute('aria-pressed'))`

// readoutWords says the words of the counts show where the stage is at least 560 px wide, and never on a rail; the accessible
// name of a count carries its word whether it shows or not.
const readoutWords = `(() => {
 const f = document.querySelector('.radar-frame'), bar = document.querySelector('.radar-bar').getBoundingClientRect(), side = f.classList.contains('radar-dock-side');
 const show = !side && bar.width >= 560, bad = [];
 for (const b of document.querySelectorAll('.radar-hud-item:not([hidden])')) {
   const word = b.querySelector('.radar-hud-word'), shown = getComputedStyle(word).display !== 'none';
   if (shown !== show) bad.push(b.dataset.tone + ' word shown ' + shown);
   if (!b.getAttribute('aria-label').endsWith(' ' + word.textContent)) bad.push(b.dataset.tone + ' name lacks its word');
   if (!b.querySelector('.radar-hud-dot') || b.querySelector('.radar-hud-dot').getBoundingClientRect().width < 8) bad.push(b.dataset.tone + ' has no dot');
 }
 return bad;
})()`

// framesJS is the condition on the last four frames the canvas drew. "all": each shows every blip at the opacity it had before a
// spotlight (base, the bodies of a frame drawn then) and names at least two blips. "spot": each names no blip but those of the
// spotlit state (lit) and the one the keyboard selected (picked), if any, and draws the bodies of the spotlit state at their opacity
// and every other body at 20% of its opacity; with litNamed it names the blip of the state too, which a scope with no room beside
// it for the label (a phone's) may leave out.
func framesJS(mode string, litNamed bool) string {
	return `(() => {
 const base = window.__baseBodies, f = window.__frames, frames = f ? f.last(4) : [];
 if (frames.length < 4 || !base) return false;
 const handles = ` + handlesJS + `, lit = window.__lit, litFill = window.__litFill, spot = ` + fmt.Sprint(mode == "spot") + `;
 const nearest = (b) => { const hits = base.filter((o) => Math.hypot(o.x - b.x, o.y - b.y) < 3); return hits.length === 1 ? hits[0] : null; };
 return frames.every((frame) => {
   if (!frame.bodies.length) return false;
   const named = new Set(frame.texts.filter((t) => handles.includes(t)));
   if (spot ? ![...named].every((n) => n === lit || n === window.__picked) || (` + fmt.Sprint(litNamed) + ` && !named.has(lit)) : named.size < 2) return false;
   return frame.bodies.every((b) => {
     const o = nearest(b);
     if (!o) return false;
     const want = spot && b.fill !== litFill ? 0.2 * o.alpha : o.alpha;
     return Math.abs(b.alpha - want) < 0.015;
   });
 });
})()`
}

// checkReadout checks the readout of a radar on the page that shows it: a count per state of the shown blips, in the readout's
// order (want: each tone:number:word), named "Spotlight n word" and titled "Spotlight the word ones"; the words as the stage
// allows; and what pressing a count does. lit is the blip the state holds alone (the spotlight on tone leaves only it named,
// where the scope has room for its label: litNamed), litFill the colour its body is filled with, picked the label of another blip
// the keyboard selects while it is spotlit, which keeps its label, bodyR the radius of a blip's body (a work item's is 3.6 px).
func (d radarDriver) checkReadout(want []string, tone, lit, litFill, picked string, litNamed bool, bodyR float64) {
	d.t.Helper()
	d.waitFor(readoutJS + `.map((s) => s.split(':').slice(0, 2).join(':')).join(',') === ` + fmt.Sprintf("%q", strings.Join(want, ",")))
	if got := d.read(`JSON.stringify(` + readoutWords + `)`); got != "[]" {
		d.t.Fatal("readout words:", got)
	}
	for _, line := range strings.Split(d.read(readoutJS+`.join('\n')`), "\n") {
		parts := strings.SplitN(line, ":", 5)
		if len(parts) != 5 || !strings.HasPrefix(parts[2], "Spotlight "+parts[1]+" ") || parts[3] != "Spotlight the "+strings.TrimPrefix(parts[2], "Spotlight "+parts[1]+" ")+" ones" || parts[4] != "false" {
			d.t.Fatalf("a count is %q", line)
		}
	}
	d.read(installFrames)
	d.read(fmt.Sprintf(`window.__bodyR = %v; ''`, bodyR))
	defer d.read(`window.__frames && window.__frames.restore(), ''`)
	d.waitFor(`window.__frames.last(4).length === 4 && window.__frames.last(4).every((f) => f.bodies.length > 0)`)
	d.read(`window.__baseBodies = window.__frames.last(1)[0].bodies; window.__lit = ` + fmt.Sprintf("%q", lit) + `; window.__litFill = ` + fmt.Sprintf("%q", litFill) + `; window.__picked = ''; ''`)
	d.waitFor(framesJS("all", litNamed))

	// Pressing a count spotlights its state: it is pressed, named to show all, and titled to show every blip; the others stay
	// as they were; the canvas names only the blips of the state and draws every other blip at 20% of its opacity.
	button := `document.querySelector('.radar-hud-item[data-tone=` + tone + `]')`
	d.read(`__browserClick(` + button + `); ''`)
	d.waitFor(button + `.getAttribute('aria-pressed') === 'true' && ` + button + `.getAttribute('aria-label').startsWith('Show all; spotlighting 1 ') && ` + button + `.title === 'Show every blip' && document.querySelector('.radar-scope').dataset.spotlight === '` + tone + `'`)
	d.waitFor(`[...document.querySelectorAll('.radar-hud-item:not([hidden])')].every((b) => b.dataset.tone === '` + tone + `' || (b.getAttribute('aria-pressed') === 'false' && b.getAttribute('aria-label').startsWith('Spotlight ') && b.title.startsWith('Spotlight the ')))`)
	d.waitFor(framesJS("spot", litNamed))
	// It changes nothing else: the options still list every blip, and the caption stays.
	if got := d.read(`String(document.querySelectorAll('.radar-scope [role=option]').length === ` + handlesJS + `.length)`); got != "true" {
		d.t.Fatal("a spotlight changed the listbox")
	}

	// Pressing it again brings every label and every opacity back.
	d.read(`__browserClick(` + button + `); ''`)
	d.waitFor(button + `.getAttribute('aria-pressed') === 'false' && document.querySelector('.radar-scope').dataset.spotlight === ''`)
	d.waitFor(framesJS("all", litNamed))

	// The pressed count, then a blip selected by the keyboard: it keeps its label under the spotlight; Escape ends the spotlight
	// and keeps the selection; a second Escape clears the selection.
	d.read(`__browserClick(` + button + `); ''`)
	d.waitFor(button + `.getAttribute('aria-pressed') === 'true'`)
	d.read(`document.querySelector('.radar-scope').focus(); ''`)
	for i := 0; i < 16; i++ {
		if d.read(`String((document.getElementById(document.querySelector('.radar-scope').getAttribute('aria-activedescendant')) || {textContent: ''}).textContent.startsWith(`+fmt.Sprintf("%q", picked)+`))`) == "true" {
			break
		}
		d.press(kb.ArrowRight)
	}
	d.waitFor(`(document.getElementById(document.querySelector('.radar-scope').getAttribute('aria-activedescendant')) || {textContent: ''}).textContent.startsWith(` + fmt.Sprintf("%q", picked) + `)`)
	d.read(`window.__picked = ` + fmt.Sprintf("%q", picked) + `; ''`)
	d.waitFor(framesJS("spot", litNamed))
	d.waitFor(`window.__frames.last(4).length === 4 && window.__frames.last(4).every((f) => f.texts.includes(` + fmt.Sprintf("%q", picked) + `))`)
	d.press(kb.Escape)
	d.waitFor(`document.querySelector('.radar-scope').dataset.spotlight === '' && ` + button + `.getAttribute('aria-pressed') === 'false' && !!document.querySelector('.radar-scope').getAttribute('aria-activedescendant')`)
	d.waitFor(framesJS("all", litNamed))
	d.press(kb.Escape)
	d.waitFor(`!document.querySelector('.radar-scope').getAttribute('aria-activedescendant')`)
}
