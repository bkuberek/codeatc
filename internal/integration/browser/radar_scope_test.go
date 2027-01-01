//go:build browser

package browser

import (
	"slices"
	"testing"

	"github.com/chromedp/cdproto/network"
)

// installScope gives a desk or phone page a scope of its own, of six sectors, three of them machines with runways
// (two with room, one at its cap), and seven idle blips round the idle ring, and records what the canvas draws: the
// static layer's centred circles and arcs with their line widths, every circle at a blip (bodies and the sweep's
// halos) with its opacity, and the text of the sectors' names.
const installScope = `((width) => {
  const host = document.createElement('div'); host.id = 'radar-scope-probe';
  host.style.cssText = 'position:fixed;top:0;left:0;width:' + width + 'px;z-index:20;background:#070b14';
  document.body.appendChild(host);
  const proto = CanvasRenderingContext2D.prototype, arc = proto.arc, fillText = proto.fillText, clearRect = proto.clearRect;
  const beginPath = proto.beginPath, stroke = proto.stroke;
  const rec = window.__scope = { centred: [], blips: [], glyphs: [], strokes: [] };
  let path = [];
  proto.beginPath = function (...args) { path = []; return beginPath.apply(this, args); };
  // Each stroke of the static layer: its colour, its width and the centred arcs of its path (none for a tick or spoke).
  proto.stroke = function (...args) {
    if (mine(this) && !this.canvas.isConnected) rec.strokes.push({ style: String(this.strokeStyle), width: this.lineWidth, arcs: path });
    return stroke.apply(this, args);
  };
  const mine = (ctx) => !ctx.canvas.isConnected || host.contains(ctx.canvas);
  // The static layer is drawn again on a resize or an update; keep only its latest picture.
  proto.clearRect = function (...args) {
    if (mine(this) && !this.canvas.isConnected) { rec.centred = []; rec.glyphs = []; rec.strokes = []; }
    return clearRect.apply(this, args);
  };
  proto.arc = function (x, y, r, start, end, ...rest) {
    if (mine(this)) {
      if (x === y && x > 30 && r > 30) { if (!this.canvas.isConnected) { const a = { r, full: end - start >= 6.28, width: this.lineWidth }; rec.centred.push(a); path.push(a); } }
      else if (this.canvas.isConnected && r >= 4 && r <= 12) rec.blips.push({ x: Math.round(x * 10), y: Math.round(y * 10), r, alpha: this.globalAlpha });
    }
    return arc.call(this, x, y, r, start, end, ...rest);
  };
  proto.fillText = function (text, ...rest) {
    // A sector name is drawn glyph by glyph, each moved to its place and turned: keep where each glyph is, in CSS pixels.
    if (mine(this) && !this.canvas.isConnected) { const t = this.getTransform(), k = Math.hypot(t.a, t.b); rec.glyphs.push({ x: t.e / k, y: t.f / k, turn: Math.atan2(t.b, t.a), size: this.canvas.width / k }); }
    return fillText.call(this, text, ...rest);
  };
  const keys = ['alpha', 'beta', 'gamma', 'delta', 'epsilon', 'zeta'];
  const room = { workers: 1, cap: 4, fill: 0.25, blocked: false }, full = { workers: 4, cap: 4, fill: 1, blocked: true };
  const sectors = keys.map((k, i) => {
    const runway = i === 0 || i === 3 ? room : i === 1 ? full : null, names = LabRadar.sectorNames(k, 3, runway, runway ? { coordinators: 1, others: 2 } : null);
    return { key: k, name: names[names.length - 1], names, runway };
  });
  const probe = LabRadar.scope({ label: 'Scope fixture', toolbar: { storageKey: 'scope-probe' } });
  host.appendChild(probe.node);
  probe.setControls([], 0);
  probe.update(keys.concat(['alpha']).map((k, i) => ({ id: 'scope-' + i, sector: k, r: LabRadar.RING.idle, tone: 'idle', label: 'idle ' + i })), sectors, 'Scope fixture');
  probe.attached();
  window.__scopeForms = sectors[1].names.map((n) => n.toUpperCase());
  window.__scopeStop = () => { probe.stop(); host.remove(); proto.arc = arc; proto.fillText = fillText; proto.clearRect = clearRect; proto.beginPath = beginPath; proto.stroke = stroke; };
  return 'ok';
})`

// scopeDrawing reads the recording: the rim (the largest full centred circle of the static layer), the runways (the
// static layer's centred arcs that are not full circles, wider than a hairline), the name drawn for the sector at
// the right (its name upright, clear of the controls in the top corner), the opacities of the blips' bodies (their default 4.5 px radius) and the number of halos (a larger circle at a body's
// centre, under it, fainter than it).
const scopeDrawing = `(() => {
  const rec = window.__scope, statics = rec.centred;
  const rim = Math.max(0, ...statics.filter((a) => a.full).map((a) => a.r));
  const runways = statics.filter((a) => !a.full && a.width >= 2).map((a) => a.r - rim);
  const bodies = rec.blips.filter((b) => b.r === 4.5), at = new Set(bodies.map((b) => b.x + ',' + b.y));
  const halos = rec.blips.filter((b) => b.r > 4.5 && at.has(b.x + ',' + b.y) && b.alpha < 1).length;
  // The contrast of a stroke's colour, composited over Night, against Night.
  const night = [7, 11, 20], lum = (c) => c.map((v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); }).reduce((s, v, i) => s + [0.2126, 0.7152, 0.0722][i] * v, 0);
  const contrast = (style) => { const m = style.match(/[\d.]+/g).map(Number), a = m.length > 3 ? m[3] : 1, c = night.map((v, i) => v + a * (m[i] - v)); return (lum(c) + 0.05) / (lum(night) + 0.05); };
  const min = (list) => list.length ? Math.min(...list.map((t) => contrast(t.style))) : 0;
  const rimStrokes = rec.strokes.filter((t) => t.arcs.some((a) => a.full && a.r === rim)), rings = rec.strokes.filter((t) => t.arcs.some((a) => a.full && a.r < rim));
  const tracks = rec.strokes.filter((t) => t.arcs.some((a) => !a.full && a.r > rim) && /^rgba\(141, 155, 184/.test(t.style));
  const lines = rec.strokes.filter((t) => t.arcs.length === 0);
  const names = JSON.parse(document.querySelector('#radar-scope-probe .radar-scope').getAttribute('data-sector-names') || '[]');
  const forms = window.__scopeForms, named = names.filter((n) => n.startsWith('BETA'));
  // Each glyph of the names: its distance from the centre less the rim, and how far its turn is from the tangent there.
  const C = rec.glyphs.length ? rec.glyphs[0].size / 2 : 0, wrap = (a) => Math.abs(Math.atan2(Math.sin(a), Math.cos(a)));
  const radii = rec.glyphs.map((q) => Math.round((Math.hypot(q.x - C, q.y - C) - rim) * 100) / 100);
  const tangent = Math.max(0, ...rec.glyphs.map((q) => { const a = Math.atan2(q.y - C, q.x - C); return Math.min(wrap(q.turn - a - Math.PI / 2), wrap(q.turn - a + Math.PI / 2)); }));
  const turns = new Set(rec.glyphs.map((q) => q.turn.toFixed(3))).size, upside = rec.glyphs.filter((q) => Math.cos(q.turn) < -Math.SQRT1_2).length;
  return { rim, runways: [...new Set(runways)], runwayArcs: runways.length, named: named[named.length - 1] || '', forms,
    rimContrast: min(rimStrokes), ringContrast: min(rings), rings: rings.length, trackContrast: min(tracks), tracks: tracks.length,
    lineWidths: [...new Set(lines.map((t) => t.width))].sort((a, b) => a - b),
    lower: names.filter((n) => n !== n.toUpperCase()), glyphs: rec.glyphs.length, glyphRadii: [...new Set(radii)], tangent, turns, upside, bodyAlphas: [...new Set(bodies.map((b) => b.alpha))], bodies: bodies.length, halos };
})()`

type scopeRecord struct {
	Rim        float64
	Runways    []float64
	RunwayArcs int
	Named      string
	Forms      []string
	Lower      []string
	Glyphs     int
	GlyphRadii []float64
	Tangent    float64
	Turns      int
	Upside     int
	BodyAlphas []float64
	Bodies     int
	Halos      int

	RimContrast, RingContrast, TrackContrast float64
	Rings, Tracks                            int
	LineWidths                               []float64
}

// The scope of the command center (console-api.md, "The radar"), at a desk and a phone, light and dark: each machine's
// runway runs just outside the rim, a track and its fill, so starting blips at the edge never sit on it; the sectors'
// names are in upper case, in the short form on a desk as on a phone ("BETA · 4/4 W · 1 C · +2", never the units in words); and the sweep lights the blips it passes with a halo but never dims one: every blip's
// body keeps its state's opacity while the sweep turns, and with Sweep off there is no halo.
func TestRadarScope(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				p := (&terminalWorld{world: w}).openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "radar-scope-" + size + "-" + scheme
				width := "900"
				if size == "phone" {
					width = "356"
				}
				p.navigate(w.base + "/#/")
				p.waitFor(`typeof LabRadar !== 'undefined' && document.querySelector('.session-list') && document.fonts.status === 'loaded'`)
				p.read(installScope + `(` + width + `)`)
				// Wait for a turn of the sweep's worth of frames: halos under the blips it passed.
				p.waitFor(`(` + scopeDrawing + `).halos >= 3 && (` + scopeDrawing + `).bodies >= 70`)
				var got scopeRecord
				p.decode(scopeDrawing, &got)
				p.shoot("sweep")
				if got.Rim <= 0 {
					t.Fatal("no rim drawn")
				}
				if got.RunwayArcs != 6 || len(got.Runways) != 1 || got.Runways[0] != 4 {
					t.Errorf("runways %d arcs at %v px from the rim, want 6 arcs (a track and a fill for each of three machines) 4 px outside it", got.RunwayArcs, got.Runways)
				}
				// The lines keep their hierarchy and contrast on Night (the scope's colours are the same in both themes): the
				// rim and the runways' tracks at 3:1 or more, the three range rings fainter, and ticks and spokes in three widths.
				if got.RimContrast < 3 || got.Tracks != 3 || got.TrackContrast < 3 || got.Rings != 3 || got.RingContrast < 1.6 || got.RingContrast >= got.RimContrast {
					t.Errorf("rim %.2f:1, %d rings at least %.2f:1, %d tracks at least %.2f:1; want the rim and tracks at 3:1, three fainter rings", got.RimContrast, got.Rings, got.RingContrast, got.Tracks, got.TrackContrast)
				}
				if !slices.Equal(got.LineWidths, []float64{0.75, 1, 1.5}) {
					t.Errorf("ticks and spokes drawn at widths %v, want 0.75, 1 and 1.5", got.LineWidths)
				}
				// One form on every square, the short one (G50): the units are the legend's and the description's.
				want := "BETA · 4/4 W · 1 C · +2"
				if len(got.Forms) != 1 || got.Named != want {
					t.Errorf("the sector at the right is named %q, want %q (of %q)", got.Named, want, got.Forms)
				}
				// The names curve along the rim (G38): every glyph sits on one circle outside the runways (13 px beyond the rim
				// under a 420 px square, 16 px from it), turned to its tangent, so the glyphs take many turns; none is upside down
				// (turned more than 45° past upright: a name centred at the left or right side tips its ends past the vertical).
				wantAt := 16.0
				if size == "phone" {
					wantAt = 13
				}
				if got.Glyphs < 30 || len(got.GlyphRadii) != 1 || got.GlyphRadii[0] != wantAt || got.Tangent > 1e-3 || got.Turns < 10 || got.Upside > 0 {
					t.Errorf("%d glyphs at %v px from the rim, %.4f rad off the tangent at most, %d turns, %d upside down; want them on a circle %v px out, along it, curving, upright", got.Glyphs, got.GlyphRadii, got.Tangent, got.Turns, got.Upside, wantAt)
				}
				if len(got.Lower) > 0 {
					t.Errorf("sector names not in upper case: %q", got.Lower)
				}
				if len(got.BodyAlphas) != 1 || got.BodyAlphas[0] != 1 {
					t.Errorf("idle blips drawn at opacities %v while the sweep turns, want only 1", got.BodyAlphas)
				}
				// Sweep off: the next picture has the same bodies and no halo.
				p.read(`window.__scope.blips = []; document.querySelector('#radar-scope-probe .radar-toolbar-toggle').click(); document.querySelector('#radar-scope-probe [data-display=sweep]').click(); 'ok'`)
				p.waitFor(`document.querySelector('#radar-scope-probe [data-display=sweep]').getAttribute('aria-pressed') === 'false' && (` + scopeDrawing + `).bodies >= 7`)
				p.decode(scopeDrawing, &got)
				if got.Halos != 0 || len(got.BodyAlphas) != 1 || got.BodyAlphas[0] != 1 {
					t.Errorf("with Sweep off: %d halos, opacities %v; want none and only 1", got.Halos, got.BodyAlphas)
				}
				p.read(`window.__scopeStop(); 'ok'`)
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}
