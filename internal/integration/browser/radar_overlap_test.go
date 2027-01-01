//go:build browser

package browser

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// probeScope draws a scope of its own beside the page, width CSS pixels wide, with the blips a script builds on machines
// alpha and beta, and a command that chooses what a Shift-click, or Space, picks (window.__chosen). It needs blipProbe,
// which reads the scope's blips and frames.
func probeScope(width int, blips string) string {
	return fmt.Sprintf(`(() => {
  const host = document.createElement('div'); host.id = 'radar-probe'; host.style.cssText = 'position:absolute;top:80px;left:0;width:%dpx;z-index:20';
  document.body.appendChild(host);
  const chosen = window.__chosen = new Set();
  let scope = null;
  const command = { onToggle(id) { if (chosen.has(id)) chosen.delete(id); else chosen.add(id); scope.setMarks([...chosen], [], chosen.size > 0); },
    isChoosing: () => false, onMessage() {}, conversation: null };
  scope = LabRadar.scope({ label: 'Probe', toolbar: { storageKey: 'radar-probe' }, command });
  host.appendChild(scope.node);
  window.__probeBlips = %s;
  scope.update(window.__probeBlips(), [{ key: 'alpha', name: 'alpha' }, { key: 'beta', name: 'beta' }], 'Probe');
  scope.attached();
  return 'ok';
})()`, width, blips)
}

// openProbe opens a page with the probe's canvas recorder, at a desk's or a phone's size (a phone with touch), with
// reduced motion or without.
func openProbe(t *testing.T, w *world, cookie *network.Cookie, size, scheme string, reduce bool) *terminalPage {
	t.Helper()
	p := (&terminalWorld{world: w}).openTerminalPage(t, chromium(t), size, scheme, cookie)
	if size == "phone" {
		p.do(chromedp.EmulateViewport(390, 844, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(2)))
	}
	motion := "no-preference"
	if reduce {
		motion = "reduce"
	}
	p.do(chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{
			{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: motion}}})
		return err
	}))
	p.navigate(w.base + "/#/")
	p.waitFor(`typeof LabRadar !== 'undefined' && document.querySelector('.session-list') && document.fonts.status === 'loaded'`)
	p.read(blipProbe)
	return p
}

// probePoint answers where a point of the probe's canvas is on the page, once it has stood still for three reads where
// the canvas takes a press. at is a script answering {x, y} in the canvas.
func probePoint(p *terminalPage, at string) (x, y float64) {
	p.t.Helper()
	p.read(`window.__still = {}, ''`)
	p.waitFor(`(() => { const s = window.__still, c = document.querySelector('#radar-probe .radar-scope canvas'), b = c.getBoundingClientRect(), q = ` + at + `;
	  const x = q && b.left + q.x, y = q && b.top + q.y, k = q && document.elementFromPoint(x, y) === c ? [x, y].join(',') : '';
	  s.n = k && s.k === k ? (s.n || 0) + 1 : 0; s.k = k; return s.n >= 2; })()`)
	var pt struct{ X, Y float64 }
	p.decode(`(() => { const [x, y] = window.__still.k.split(',').map(Number); return { x, y }; })()`, &pt)
	return pt.X, pt.Y
}

// groupBlips are a full sector and a full centre: ring sessions at one distance on alpha, in several states with lost
// and waiting ones among them (no lost one once window.__noLost is set), and idle and working ones at the tower on beta.
func groupBlips(ring, centre int) string {
	return fmt.Sprintf(`() => {
  const tones = ['ok', 'idle', 'warn', 'ok', 'bad', 'info'], out = [];
  for (let i = 0; i < %d; i++) {
    const id = 'lane-' + String(i).padStart(3, '0'), tone = tones[i %% 6] === 'bad' && window.__noLost ? 'ok' : tones[i %% 6];
    out.push({ id, sector: 'alpha', r: 0.6, tone, roleInfo: LabRadar.roleInfo('worker'), ring: '#a855f7', marks: ['#d97757'], label: id, sub: 'example · alpha', text: id + ', Worker' });
  }
  for (let i = 0; i < %d; i++) {
    const id = 'tower-' + String(i).padStart(3, '0');
    out.push({ id, sector: 'beta', r: 0, tone: i %% 2 ? 'idle' : 'ok', roleInfo: LabRadar.roleInfo('worker'), ring: '#2563eb', marks: [], label: id, sub: 'harbor', text: id + ', Worker' });
  }
  return out;
}`, ring, centre)
}

// groupUrgency reads what a group says of the members that need the owner: groupName is the name a group's members
// give it ("Group of 5, 1 lost, 2 waiting"), toneColour a tone's colour as the canvas writes it, and pingsOf the rings
// of a ping round a group (radius 9) among a frame's strokes, each {r, style}.
const groupUrgency = `(() => {
  window.__groupName = (g) => {
    const n = { bad: 0, warn: 0 };
    g.ids.forEach((id) => { const t = __blipData.blips.find((b) => b.id === id).tone; if (t in n) n[t]++; });
    return ['Group of ' + g.ids.length].concat(n.bad ? [n.bad + ' lost'] : [], n.warn ? [n.warn + ' waiting'] : []).join(', ');
  };
  window.__toneColour = (name) => { const pen = document.createElement('canvas').getContext('2d'); pen.fillStyle = getComputedStyle(document.documentElement).getPropertyValue(name).trim(); return pen.fillStyle; };
  window.__pingsOf = (strokes, g) => strokes.filter((s) => !s.dash && Math.hypot(s.x - g.x, s.y - g.y) < 0.5 && s.r > 12 - 0.01 && s.r < 23 + 0.01).map((s) => ({ r: s.r, style: s.style }));
  return 'ok';
})()`

// pingRecorder keeps, for every frame the probe's scope draws while window.__record is true, the discs drawn and the
// strokes of the frame before (the frame's record is complete when the next one clears the canvas).
const pingRecorder = `(() => {
  const clear = CanvasRenderingContext2D.prototype.clearRect;
  window.__frames = [];
  CanvasRenderingContext2D.prototype.clearRect = function (...a) {
    const before = window.__frame, out = clear.apply(this, a);
    if (window.__record && this.canvas.isConnected && this.canvas.closest('#radar-probe .radar-scope')) { const d = __discs(); if (d) window.__frames.push({ discs: d, strokes: before.strokes }); }
    return out;
  };
  return 'ok';
})()`

// pinging samples the frames drawn while the probe's scope runs: no two discs overlap in any of them, the ring's group
// pings in a colour through at least three radii, and the centre's group never pings. The first record is left out: its
// strokes are of the frame drawn before the sampling began.
func pinging(t *testing.T, p *terminalPage, colour string) {
	t.Helper()
	p.read(`(window.__frames = [], window.__record = true, '')`)
	p.waitFor(`window.__frames.length >= 13`)
	p.read(`(window.__record = false, '')`)
	var got struct {
		Bad     []string
		Radii   int
		Colours []string
		Centre  int
	}
	p.decode(`(() => { const gs = __blipScope.groups(), ring = gs.find((g) => g.id === 'group:alpha'), centre = gs.find((g) => g.id === 'group:beta'), radii = new Set(), colours = new Set(), bad = [];
	  let still = 0;
	  window.__frames.slice(1).forEach((f, i) => { __overlaps(f.discs).forEach((b) => bad.push('frame ' + i + ': ' + b)); __pingsOf(f.strokes, ring).forEach((x) => { radii.add(x.r.toFixed(1)); colours.add(x.style); }); still += __pingsOf(f.strokes, centre).length; });
	  return { Bad: bad.slice(0, 8), Radii: radii.size, Colours: [...colours], Centre: still }; })()`, &got)
	want := p.read(`__toneColour(` + js(colour) + `)`)
	if len(got.Bad) > 0 || got.Radii < 3 || len(got.Colours) != 1 || got.Colours[0] != want || got.Centre != 0 {
		t.Fatalf("the ring's group pings in %s through %d radii (want 3 or more) in %v, the centre's group draws %d rings of a ping (want none), discs overlap: %v", want, got.Radii, got.Colours, got.Centre, got.Bad)
	}
}

type drawnGroup struct {
	ID   string
	X, Y float64
	IDs  []string
}

// A full sector and a full centre (console-api.md, "A blip", No overlap and Groups), at a desk's and a phone's size in
// both schemes: the blips with no free place are gathered into one group per sector, drawn with its count; no two discs
// drawn overlap; each member's option says it is in a group. A group with lost or waiting members pings in the most
// urgent one's colour, through the frames in motion, and its name counts them; one of idle and working members does not. Hovering over a group (with a mouse) lists its members, and
// a click or tap opens the list with the focus on it; picking a member selects it (the listbox, its row, the reticle on
// the group and its label), a Shift-click on a row chooses it (the chosen ring on the group, the row's check), Escape
// gives the focus back to the scope, and the keyboard reaches a member of the centre's group as any blip, showing its
// group's list with it pressed.
func TestRadarSaturatedSectorGroups(t *testing.T) {
	chromium(t)
	w := newWorld(t)
	c := w.signIn()
	cookie := &network.Cookie{Name: c.Name, Value: c.Value}
	for _, run := range []struct {
		size              string
		width, ring, done int
	}{{"desk", 600, 100, 150}, {"phone", 356, 70, 120}} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(run.size+"-"+scheme, func(t *testing.T) {
				p := openProbe(t, w, cookie, run.size, scheme, true)
				p.prefix = "radar-groups-" + run.size + "-" + scheme
				p.read(probeScope(run.width, groupBlips(run.ring, run.done)))
				p.waitFor(`(() => { const d = __discs(), g = __blipScope.groups(); return !!d && g.length === 2 &&
				  g.every((x) => __frame.texts.some((t) => t.text === '+' + x.ids.length && Math.hypot((t.left + t.right) / 2 - x.x, (t.top + t.bottom) / 2 - x.y) < 3)); })()`)
				var got struct {
					Bad    []string
					Groups []drawnGroup
				}
				p.decode(`({ Bad: __overlaps(__discs()), Groups: __blipScope.groups().map((g) => ({ ID: g.id, X: g.x, Y: g.y, IDs: g.ids })) })`, &got)
				if len(got.Bad) > 0 {
					t.Fatalf("discs overlap: %v", got.Bad)
				}
				groups := map[string]drawnGroup{}
				for _, g := range got.Groups {
					groups[g.ID] = g
				}
				ring, centre := groups["group:alpha"], groups["group:beta"]
				if len(ring.IDs) == 0 || len(centre.IDs) == 0 || !strings.HasPrefix(ring.IDs[0], "lane-") || !strings.HasPrefix(centre.IDs[0], "tower-") {
					t.Fatalf("want a group of the ring's sessions and one of the tower's: %+v", got.Groups)
				}
				// The ring's group has lost and waiting members: it pings in the lost one's red (two still rings with reduced
				// motion) and its name counts both; the centre's group, idle and working, neither pings nor counts.
				p.read(groupUrgency)
				p.waitFor(`(() => { const gs = __blipScope.groups(), ring = gs.find((g) => g.id === 'group:alpha'), centre = gs.find((g) => g.id === 'group:beta'), rings = __pingsOf(__frame.strokes, ring);
				  return ring.name === __groupName(ring) && /^Group of \d+, \d+ lost, \d+ waiting$/.test(ring.name) && rings.length === 2 && rings.every((x) => x.style === __toneColour('--red-400')) &&
				    centre.name === 'Group of ' + centre.ids.length && __pingsOf(__frame.strokes, centre).length === 0; })()`)
				p.waitFor(`__blipScope.groups().every((g) => g.ids.every((id) => document.getElementById(__blipData.blips.find((b) => b.id === id).optionId).textContent.endsWith(', in a group of ' + g.ids.length)))`)
				p.shoot("groups")
				// list says the group's list shows, named and headed as the group is, with a row for each member.
				list := func(g drawnGroup) string {
					return fmt.Sprintf(`(() => { const l = document.querySelector('#radar-probe .radar-group'), g = __blipScope.groups().find((x) => x.id === %s), name = __groupName(g);
					  return !l.hidden && g.name === name && l.getAttribute('aria-label') === name && l.querySelector('.radar-group-head').textContent === name && l.querySelectorAll('.radar-group-item').length === %d; })()`, js(g.ID), len(g.IDs))
				}
				closed := `document.querySelector('#radar-probe .radar-group').hidden`
				groupAt := fmt.Sprintf(`(__blipScope.groups().find((g) => g.id === %s))`, js(ring.ID))
				if run.size == "desk" {
					x, y := probePoint(p, groupAt)
					p.moveTo(x, y)
					p.waitFor(list(ring) + ` && __reticleAt(` + groupAt + `.x, ` + groupAt + `.y)`)
					p.moveTo(x+float64(run.width), y)
					p.waitFor(closed)
				}
				// A click, or a tap, opens the list with the focus on it, and selects nothing.
				x, y := probePoint(p, groupAt)
				if run.size == "phone" {
					p.tapAt(x, y)
				} else {
					p.clickAt(x, y)
				}
				p.waitFor(list(ring) + ` && document.activeElement.matches('#radar-probe .radar-group .radar-group-item') && !document.querySelector('#radar-probe .radar-scope').getAttribute('aria-activedescendant')`)
				p.shoot("group-list")
				// Picking a member selects it.
				member, other := ring.IDs[3], ring.IDs[4]
				row := func(id string) string { return `#radar-probe .radar-group-item[data-blip="` + id + `"]` }
				x, y = p.pointAt(row(member))
				if run.size == "phone" {
					p.tapAt(x, y)
				} else {
					p.clickAt(x, y)
				}
				p.waitFor(fmt.Sprintf(`(() => { const g = %s, scope = document.querySelector('#radar-probe .radar-scope');
				  return scope.getAttribute('aria-activedescendant') === __blipData.blips.find((b) => b.id === %s).optionId && document.querySelector(%s).getAttribute('aria-pressed') === 'true' &&
				    __reticleAt(g.x, g.y) && __frame.texts.some((t) => t.text === %s) && %s; })()`, groupAt, js(member), js(row(member)), js(member), list(ring)))
				// A Shift-click on a row chooses its session: the group wears the chosen ring, the row its check.
				x, y = p.pointAt(row(other))
				p.clickAt(x, y, chromedp.ModifierShift)
				p.waitFor(fmt.Sprintf(`(() => { const g = %s; return window.__chosen.has(%s) && __chosenRingAt(g.x, g.y, LabRadar.blipReach({ group: 1 }, false)) &&
				  !!document.querySelector(%s + ' .radar-item-check') && document.getElementById(__blipData.blips.find((b) => b.id === %s).optionId).getAttribute('aria-checked') === 'true'; })()`,
					groupAt, js(other), js(row(other)), js(other)))
				// Escape closes the list and gives the focus back to the scope.
				p.read(`document.querySelector(` + js(row(other)) + `).focus(), ''`)
				p.keys(kb.Escape)
				p.waitFor(closed + ` && document.activeElement === document.querySelector('#radar-probe .radar-scope')`)
				// The keyboard reaches a member of the centre's group as any blip: its list shows, with the member pressed.
				memberOf := `new Set(` + mustJSON(centre.IDs) + `)`
				activeID := `(document.querySelector('#radar-probe .radar-scope').getAttribute('aria-activedescendant') || '').length && __blipData.blips.find((b) => b.optionId === document.querySelector('#radar-probe .radar-scope').getAttribute('aria-activedescendant')).id`
				p.keys(kb.End)
				for i := 0; i < run.done && p.read(`String(`+memberOf+`.has(`+activeID+`))`) != "true"; i++ {
					p.keys(kb.ArrowLeft)
				}
				centreAt := fmt.Sprintf(`(__blipScope.groups().find((g) => g.id === %s))`, js(centre.ID))
				p.waitFor(fmt.Sprintf(`(() => { const g = %s, id = %s, pressed = document.querySelector('#radar-probe .radar-group-item[aria-pressed="true"]');
				  return %s.has(id) && %s && !!pressed && pressed.dataset.blip === id && document.activeElement === document.querySelector('#radar-probe .radar-scope') && __reticleAt(g.x, g.y); })()`,
					centreAt, activeID, memberOf, list(centre)))
				p.decode(`({ Bad: __overlaps(__discs()), Groups: [] })`, &got)
				if len(got.Bad) > 0 {
					t.Fatalf("discs overlap: %v", got.Bad)
				}
				// In motion the ring's group pings through the frames in red, then, with no lost member left, in Beacon, its
				// name counting only those waiting; the centre's group never pings, and no frame has two discs overlap.
				p.read(pingRecorder)
				p.do(chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{
						{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: "no-preference"}}})
					return err
				}))
				pinging(t, p, "--red-400")
				p.read(`(window.__noLost = true, __blipScope.update(window.__probeBlips(), [{ key: 'alpha', name: 'alpha' }, { key: 'beta', name: 'beta' }], 'Probe'), '')`)
				p.waitFor(`(() => { const ring = __blipScope.groups().find((g) => g.id === 'group:alpha'); return ring.name === __groupName(ring) && /^Group of \d+, \d+ waiting$/.test(ring.name); })()`)
				pinging(t, p, "--beacon-400")
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}

// frameRecorder keeps the discs of every frame the probe's scope draws while window.__record is true: they are read when
// the frame begins (the canvas is cleared), after the blips have moved for it.
const frameRecorder = `(() => {
  const clear = CanvasRenderingContext2D.prototype.clearRect;
  window.__frames = [];
  CanvasRenderingContext2D.prototype.clearRect = function (...a) {
    const out = clear.apply(this, a);
    if (window.__record && this.canvas.isConnected && this.canvas.closest('#radar-probe .radar-scope')) { const d = __discs(); if (d) window.__frames.push(d); }
    return out;
  };
  return 'ok';
})()`

// settled says the last three frames drew every disc in the same place.
const settled = `(() => { const f = window.__frames; if (f.length < 3) return false;
  const key = (d) => d.map((x) => x.id + ':' + x.x.toFixed(2) + ',' + x.y.toFixed(2)).join(';');
  return key(f[f.length - 1]) === key(f[f.length - 2]) && key(f[f.length - 2]) === key(f[f.length - 3]); })()`

// motionBlips are two ringed workers whose eased paths cross (lane-004 moves from 0.2 to window.__far, past lane-036 at
// 0.6), a row of others at 0.6 and a few at 0.85 that move in to window.__near, and, once window.__drift is a time, a
// working session drifting from 0.9 to 0.3 over four seconds through them, straight at a blip of the row whose angle is
// its own; once window.__creep is a time, one that creeps in at 0.3 px a second from 12 px outside another blip of the
// row on its own angle, so that its place, which keeps clear of that blip, would come too near it within a second.
const motionBlips = `() => {
  const blip = (id, r, extra) => Object.assign({ id, sector: 'alpha', r, tone: 'ok', roleInfo: LabRadar.roleInfo('worker'), ring: '#a855f7', marks: ['#d97757'], label: id }, extra || {});
  const alpha = LabRadar.sectors(['alpha', 'beta'])[0], path = LabRadar.angleIn(alpha, 'drifter');
  let block = 0;
  while (Math.abs(LabRadar.angleIn(alpha, 'block-' + block) - path) > 0.004) block++;
  const out = [blip('lane-004', window.__far || 0.2), blip('lane-036', 0.6), blip('block-' + block, 0.6)];
  for (let i = 0; i < 14; i++) out.push(blip('ring-' + String(i).padStart(2, '0'), 0.6));
  for (let i = 0; i < 6; i++) out.push(blip('out-' + i, i < 3 && window.__near ? window.__near : 0.85));
  if (window.__drift) { const t0 = window.__drift; out.push(blip('drifter', (now) => Math.max(0.3, 0.9 - 0.6 * (now - t0) / 4000), { drift: true })); }
  if (window.__creep) {
    const t0 = window.__creep, span = 280 - 14, own = LabRadar.angleIn(alpha, 'creeper');
    let wall = 0;
    while (Math.abs(LabRadar.angleIn(alpha, 'wall-' + wall) - own) > 0.004) wall++;
    out.push(blip('wall-' + wall, 0.45), blip('creeper', (now) => 0.45 + (12 - 0.3 * (now - t0) / 1000) / span, { drift: true }));
  }
  return out;
}`

// Blips in motion never overlap (console-api.md, "A blip", No overlap; "Motion"): the frames drawn while two blips'
// eased paths cross (lane-004 from 0.2 to 0.9 past lane-036 at 0.6, as others move in across the same row), and while a
// session drifts through the row, each keep every two discs 3 px apart. The scope is 612 px wide (a rim of 280 px).
func TestRadarMotionNeverOverlaps(t *testing.T) {
	chromium(t)
	w := newWorld(t)
	c := w.signIn()
	p := openProbe(t, w, &network.Cookie{Name: c.Name, Value: c.Value}, "desk", "dark", false)
	p.prefix = "radar-motion"
	p.read(frameRecorder)
	p.read(probeScope(612, motionBlips))
	p.read(`window.__record = true, ''`)
	p.waitFor(`window.__frames.length > 3 && ` + settled)
	update := `(__blipScope.update(window.__probeBlips(), [{ key: 'alpha', name: 'alpha' }, { key: 'beta', name: 'beta' }], 'Probe'), window.__frames = [], '')`
	check := func(what, id string) {
		t.Helper()
		var got struct {
			Frames int
			Bad    []string
			Moves  int
		}
		p.decode(`(() => { const bad = [], moves = new Set();
		  window.__frames.forEach((f, i) => { __overlaps(f).forEach((b) => bad.push('frame ' + i + ': ' + b)); const d = f.find((x) => x.id === `+js(id)+`); if (d) moves.add(d.x.toFixed(1) + ',' + d.y.toFixed(1)); });
		  return { Frames: window.__frames.length, Bad: bad.slice(0, 8), Moves: moves.size }; })()`, &got)
		t.Logf("%s: %d frames, %d places of the moving blip", what, got.Frames, got.Moves)
		if len(got.Bad) > 0 {
			t.Fatalf("%s: discs overlap in a frame drawn: %v", what, got.Bad)
		}
		if got.Moves < 3 {
			t.Fatalf("%s: the blip took %d places in %d frames; want it to move through some", what, got.Moves, got.Frames)
		}
	}
	// A crossing: lane-004 moves out past lane-036, and three blips move in across the row.
	p.read(`window.__far = 0.9, window.__near = 0.35, ''`)
	p.read(update)
	p.waitFor(`window.__frames.length > 10 && ` + settled)
	check("a crossing", "lane-004")
	// A drift through the row: the places are worked out again as it goes.
	var before int
	p.decode(`__blipScope.placements()`, &before)
	p.read(`window.__drift = Date.now(), ''`)
	p.read(update)
	p.waitFor(`Date.now() - window.__drift > 4200 && window.__frames.length > 30 && ` + settled)
	check("a drift", "drifter")
	var after int
	p.decode(`__blipScope.placements()`, &after)
	if after-before < 2 {
		t.Errorf("the drift worked out the places %d times; want it to work them out again as it goes", after-before)
	}
	// A creep into a blip at its side: the places are worked out again before it comes too near.
	p.decode(`__blipScope.placements()`, &before)
	p.read(`window.__creep = Date.now(), ''`)
	p.read(update)
	p.waitFor(`Date.now() - window.__creep > 3000 && window.__frames.length > 30`)
	check("a creep", "creeper")
	p.decode(`__blipScope.placements()`, &after)
	if after-before < 2 {
		t.Errorf("the creep worked out the places %d times; want it to work them out again before it comes too near", after-before)
	}
	p.read(`window.__record = false, ''`)
	if errs := p.errs(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

// satelliteBlips are a worker with twenty nested sessions on alpha, among sixteen other workers near it.
const satelliteBlips = `() => {
  const blip = (id, r, extra) => Object.assign({ id, sector: 'alpha', r, tone: 'ok', roleInfo: LabRadar.roleInfo('worker'), ring: '#a855f7', marks: ['#d97757'], label: id }, extra || {});
  const out = [blip('parent', 0.5)];
  for (let i = 0; i < 20; i++) out.push(blip('sat-' + String(i).padStart(2, '0'), 0.5, { satellite: true, parent: 'parent', tone: ['ok', 'idle', 'warn', 'info'][i % 4], ring: '', marks: [] }));
  for (let i = 0; i < 16; i++) out.push(blip('near-' + String(i).padStart(2, '0'), [0.45, 0.5, 0.55][i % 3]));
  return out;
}`

// Twenty satellites round one parent (console-api.md, "A blip", Shape and No overlap), at a desk's and a phone's size:
// they are drawn as satellites on an orbit grown for twenty, neighbours' discs 3 px apart, and no two discs drawn
// overlap; where the family has no room it is in one group, all of it.
func TestRadarManySatellites(t *testing.T) {
	chromium(t)
	w := newWorld(t)
	c := w.signIn()
	cookie := &network.Cookie{Name: c.Name, Value: c.Value}
	for _, run := range []struct {
		size, scheme string
		width        int
	}{{"desk", "light", 600}, {"phone", "dark", 356}} {
		t.Run(run.size+"-"+run.scheme, func(t *testing.T) {
			p := openProbe(t, w, cookie, run.size, run.scheme, true)
			p.prefix = "radar-satellites-" + run.size + "-" + run.scheme
			p.read(probeScope(run.width, satelliteBlips))
			p.waitFor(`!!__discs() && __frame.fills.length > 0`)
			var got struct {
				Bad     []string
				Grouped []string
				Orbit   float64
				Sats    []struct{ X, Y, R, Body float64 }
				Parent  struct{ X, Y float64 }
			}
			p.decode(`(() => { const parent = __blipData.blips[0], q = __blipAt('parent'), sats = __blipData.blips.filter((b) => b.satellite);
			  return { Bad: __overlaps(__discs()), Grouped: __blipData.blips.filter((b) => __blipAt(b.id).group).map((b) => b.id), Orbit: LabRadar.orbit(parent, 20, false), Parent: { X: q.x, Y: q.y },
			    Sats: sats.map((b) => { const s = __blipAt(b.id), body = __frame.fills.find((f) => Math.hypot(f.x - s.x, f.y - s.y) < 0.5 && Math.abs(f.r - 2.4) < 0.01); return { X: s.x, Y: s.y, R: Math.hypot(s.x - q.x, s.y - q.y), Body: body ? body.r : 0 }; }) }; })()`, &got)
			if len(got.Bad) > 0 {
				t.Fatalf("discs overlap: %v", got.Bad)
			}
			if len(got.Grouped) > 0 {
				if len(got.Grouped) != 21 || p.read(`String(__blipScope.groups().length === 1 && __blipScope.groups()[0].ids.length === 21)`) != "true" {
					t.Fatalf("a family with no room is grouped whole: %v", got.Grouped)
				}
				t.Logf("the family has no room at the %s's size and is in one group", run.size)
				return
			}
			if got.Orbit <= 20 {
				t.Fatalf("an orbit of %.1f px for twenty satellites", got.Orbit)
			}
			for i, s := range got.Sats {
				if math.Abs(s.R-got.Orbit) > 0.5 || s.Body != 2.4 {
					t.Fatalf("satellite %d is %.2f px from its parent (want %.2f), body %v", i, s.R, got.Orbit, s.Body)
				}
				for j := i + 1; j < len(got.Sats); j++ {
					if gap := math.Hypot(s.X-got.Sats[j].X, s.Y-got.Sats[j].Y) - 2*3.4; gap < 3-0.05 {
						t.Fatalf("satellites %d and %d are %.2f px apart", i, j, gap)
					}
				}
			}
			p.shoot("satellites")
			if errs := p.errs(); len(errs) > 0 {
				t.Fatal(errs)
			}
		})
	}
}

// projectSectorBlips are sessions at full progress (at the tower, where room is smallest) in three project sectors of
// uneven size, as the Sessions radar draws them with sectors by project: 21 in one, 7 in the next and 1 in the last.
const projectSectorBlips = `() => {
  const out = [];
  [['viral', 21], ['codeatc', 7], ['homelab', 1]].forEach(([key, n]) => {
    for (let i = 0; i < n; i++) {
      const id = key + '-' + String(i).padStart(2, '0');
      out.push({ id, sector: key, r: 0, tone: 'ok', roleInfo: LabRadar.roleInfo('worker'), ring: '#a855f7', marks: ['#d97757'], label: id, sub: 'example · ' + key, text: id + ', Worker' });
    }
  });
  return out;
}`

// With sectors by project, a session never leaves its project's sector (console-api.md, "A blip", No overlap), however
// crowded the centre is: the sessions of a big sector at full progress that find no free place in it gather in its
// group and are not drawn in the smaller sectors beside it (X168).
func TestRadarBlipsStayInTheirProjectSector(t *testing.T) {
	chromium(t)
	w := newWorld(t)
	c := w.signIn()
	cookie := &network.Cookie{Name: c.Name, Value: c.Value}
	p := openProbe(t, w, cookie, "desk", "dark", true)
	p.prefix = "radar-project-sectors"
	p.read(probeScope(600, projectSectorBlips))
	p.read(`(window.__probeKeys = ['viral', 'codeatc', 'homelab'], __blipScope.update(window.__probeBlips(), window.__probeKeys.map((k) => ({ key: k, name: k })), 'Probe'), '')`)
	p.waitFor(`!!__discs()`)
	var got struct{ Strays []string }
	p.decode(`(() => {
	  const secs = LabRadar.sectors(window.__probeKeys), box = document.querySelector('#radar-probe .radar-scope canvas').getBoundingClientRect(), TAU = Math.PI * 2, strays = [];
	  const cx = box.width / 2, cy = box.height / 2, groupOf = {};
	  __blipScope.groups().forEach((g) => g.ids.forEach((id) => { groupOf[id] = true; }));
	  const within = (sec, x, y) => { const a = Math.atan2(y - cy, x - cx), rel = (((a - sec.start) % TAU) + TAU) % TAU; return rel <= sec.width + 1e-6; };
	  __blipData.blips.forEach((b) => {
	    const p = __blipScope.position(b.id), sec = secs.find((s) => s.key === b.sector);
	    if (p && !p.group && !within(sec, p.x, p.y)) strays.push(b.id + ' is drawn outside the ' + b.sector + ' sector');
	  });
	  __blipScope.groups().forEach((g) => { const sec = secs.find((s) => s.key === g.id.replace('group:', '')); if (!within(sec, g.x, g.y)) strays.push(g.id + ' is drawn outside its sector'); });
	  return { Strays: strays };
	})()`, &got)
	p.shoot("project-sectors")
	if len(got.Strays) > 0 {
		t.Fatalf("blips left their project's sector: %v", got.Strays)
	}
	if errs := p.errs(); len(errs) > 0 {
		t.Fatal(errs)
	}
}
