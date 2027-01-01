//go:build browser

package browser

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// blipProbe records what the radar's scope draws in each frame of its own canvas (console-api.md, "A blip"): the filled
// and stroked arcs with their colour and opacity, the stroked paths, the hexagons, the texts with their boxes and
// colours, and the plates. The legend's and the card's glyphs are drawn on canvases of their own and are left out. It
// also wraps LabRadar.scope, so that the test reads the scope's blips, where each is drawn (position) and its groups,
// and keeps the rim's radius and the sector names drawn on the scope's static layer.
const blipProbe = `(() => {
  const proto = CanvasRenderingContext2D.prototype, orig = {};
  ['clearRect', 'arc', 'fill', 'stroke', 'moveTo', 'lineTo', 'closePath', 'beginPath', 'fillText', 'roundRect', 'fillRect'].forEach((k) => orig[k] = proto[k]);
  const fresh = () => ({ fills: [], strokes: [], hexes: [], texts: [], plates: [] });
  const main = (c) => c.canvas.isConnected && !!c.canvas.closest('.radar-scope');
  // The static layer is a canvas outside the page: the rim is its largest full circle round the centre (the runways
  // outside it are arcs).
  const layer = (c) => !c.canvas.isConnected && c.canvas.width === c.canvas.height;
  let path = [], last = null;
  window.__frame = fresh(); window.__layer = { rim: 0, names: [] };
  proto.clearRect = function (...a) {
    if (main(this)) window.__frame = fresh();
    if (layer(this)) window.__layer = { rim: 0, names: [] };
    return orig.clearRect.apply(this, a);
  };
  proto.beginPath = function () { if (main(this)) { path = []; last = null; } return orig.beginPath.apply(this, arguments); };
  proto.arc = function (x, y, r, ...a) {
    if (main(this)) last = { x, y, r };
    if (layer(this) && Math.abs(x - y) < 1e-9 && Math.abs(a[1] - a[0]) >= 6.28 && r > window.__layer.rim) window.__layer.rim = r;
    return orig.arc.call(this, x, y, r, ...a);
  };
  proto.moveTo = function (x, y) { if (main(this)) path = [[x, y]]; return orig.moveTo.apply(this, arguments); };
  proto.lineTo = function (x, y) { if (main(this)) path.push([x, y]); return orig.lineTo.apply(this, arguments); };
  proto.closePath = function () {
    if (main(this) && path.length === 6) {
      const x = path.reduce((s, p) => s + p[0], 0) / 6, y = path.reduce((s, p) => s + p[1], 0) / 6;
      window.__frame.hexes.push({ x, y, r: Math.hypot(path[0][0] - x, path[0][1] - y), alpha: this.globalAlpha });
    }
    return orig.closePath.apply(this, arguments);
  };
  proto.fill = function () {
    if (main(this) && last) window.__frame.fills.push(Object.assign({ style: String(this.fillStyle), alpha: this.globalAlpha }, last));
    return orig.fill.apply(this, arguments);
  };
  // A square provider mark (Codex) is a fill of radius 2 at its centre, with square set.
  proto.fillRect = function (x, y, w, h) {
    if (main(this)) window.__frame.fills.push({ style: String(this.fillStyle), alpha: this.globalAlpha, x: x + w / 2, y: y + h / 2, r: w / 2, square: true });
    return orig.fillRect.apply(this, arguments);
  };
  proto.stroke = function () {
    if (main(this)) window.__frame.strokes.push(Object.assign({ style: String(this.strokeStyle), alpha: this.globalAlpha, dash: this.getLineDash().length, pts: path.slice() }, last || {}));
    return orig.stroke.apply(this, arguments);
  };
  proto.roundRect = function (x, y, w, h, ...a) {
    if (main(this) && w > 20) window.__frame.plates.push({ x, y, w, h, stroke: String(this.strokeStyle) });
    return orig.roundRect.call(this, x, y, w, h, ...a);
  };
  proto.fillText = function (text, x, y, ...a) {
    if (main(this) || layer(this)) {
      const m = this.measureText(text), t = this.getTransform(), k = main(this) ? this.canvas.width / this.canvas.getBoundingClientRect().width : Math.min(2, window.devicePixelRatio || 1);
      const pts = [[x - m.actualBoundingBoxLeft, y - m.actualBoundingBoxAscent], [x + m.actualBoundingBoxRight, y - m.actualBoundingBoxAscent], [x - m.actualBoundingBoxLeft, y + m.actualBoundingBoxDescent], [x + m.actualBoundingBoxRight, y + m.actualBoundingBoxDescent]]
        .map(([px, py]) => ({ x: (t.a * px + t.c * py + t.e) / k, y: (t.b * px + t.d * py + t.f) / k }));
      const box = { text, style: String(this.fillStyle), left: Math.min(...pts.map((p) => p.x)), right: Math.max(...pts.map((p) => p.x)), top: Math.min(...pts.map((p) => p.y)), bottom: Math.max(...pts.map((p) => p.y)) };
      (main(this) ? window.__frame.texts : window.__layer.names).push(box);
    }
    return orig.fillText.call(this, text, x, y, ...a);
  };
  const create = LabRadar.scope;
  LabRadar.scope = function (opts) {
    const scope = create(opts), update = scope.update;
    window.__blipScope = scope;
    scope.update = function (blips, sectors) { window.__blipData = { blips, sectors }; return update.apply(scope, arguments); };
    return scope;
  };
  // The helpers below read the frame: the shape drawn at a blip's place, and the blips' and labels' geometry.
  window.__blipAt = (id) => window.__blipScope && window.__blipScope.position(id);
  window.__shapeOf = (id) => {
    const p = window.__blipAt(id), f = window.__frame;
    if (!p) return '';
    const at = (o) => Math.hypot(o.x - p.x, o.y - p.y) < 0.5;
    if (f.strokes.some((s) => at(s) && Math.abs(s.r - 15) < 0.01) && f.fills.some((s) => at(s) && Math.abs(s.r - 7.5) < 0.01)) return 'station';
    if (f.hexes.some((h) => at(h) && Math.abs(h.r - 5.2 * 1.12) < 0.01)) return 'hex';
    if (f.fills.some((s) => at(s) && Math.abs(s.r - 2.4) < 0.01)) return 'satellite';
    if (f.fills.some((s) => at(s) && Math.abs(s.r - 4.5) < 0.01)) return 'dot';
    return '?';
  };
  // providerAt is the colour of the provider's dot on the ring at a blip's top right.
  window.__providerAt = (id, ring) => {
    const p = window.__blipAt(id), dot = window.__frame.fills.find((s) => s.r === 2 && Math.hypot(s.x - p.x - Math.cos(-Math.PI / 4) * ring, s.y - p.y - Math.sin(-Math.PI / 4) * ring) < 0.5);
    return dot ? dot.style : '';
  };
  // providerShapeAt is the shape of that mark: 'square' for Codex, 'dot' for Claude Code.
  window.__providerShapeAt = (id, ring) => {
    const p = window.__blipAt(id), dot = window.__frame.fills.find((s) => s.r === 2 && Math.hypot(s.x - p.x - Math.cos(-Math.PI / 4) * ring, s.y - p.y - Math.sin(-Math.PI / 4) * ring) < 0.5);
    return dot ? (dot.square ? 'square' : 'dot') : '';
  };
  // bodyOf is how a blip's body is drawn: its fill, and whether its outline is dashed.
  // named says whether a handle is written on the scope, whole or cut.
  window.__named = (handle) => window.__frame.texts.some((x) => x.text.startsWith(handle.slice(0, 19)));
  // discs are the discs drawn now, each {id, x, y, r}: every blip that is not in a group (a satellite with its own),
  // and each group; null while one has no place yet.
  window.__discs = () => {
    const s = window.__blipScope, blips = window.__blipData.blips, many = blips.length > 300, out = [];
    for (const b of blips) {
      const p = s.position(b.id);
      if (!p) return null;
      if (!p.group) out.push({ id: b.id, x: p.x, y: p.y, r: LabRadar.blipReach(b, many) });
    }
    for (const g of s.groups()) {
      if (g.x === undefined) return null;
      out.push({ id: g.id, x: g.x, y: g.y, r: LabRadar.blipReach({ group: 1 }, many) });
    }
    return out;
  };
  // overlaps lists the pairs of discs that come within 3 px of each other ("A blip", No overlap).
  window.__overlaps = (discs) => {
    const bad = [];
    for (let i = 0; i < discs.length; i++) for (let j = i + 1; j < discs.length; j++) {
      const a = discs[i], b = discs[j], gap = Math.hypot(a.x - b.x, a.y - b.y) - a.r - b.r;
      if (gap < 3 - 0.05) bad.push(a.id + ' and ' + b.id + ' are ' + gap.toFixed(2) + ' px apart');
    }
    return bad;
  };
  // reticleAt says whether the frame draws the reticle round a point: four white brackets whose corners make a square
  // centred on it.
  window.__reticleAt = (x, y) => {
    const corners = __frame.strokes.filter((s) => s.style === '#ffffff' && s.pts.length === 3).map((s) => s.pts[1])
      .filter(([cx, cy]) => Math.abs(Math.abs(cx - x) - Math.abs(cy - y)) < 0.01 && Math.abs(cx - x) < 60);
    if (corners.length !== 4) return false;
    const rr = Math.abs(corners[0][0] - x);
    return corners.every(([cx, cy]) => Math.abs(Math.abs(cx - x) - rr) < 0.01) && new Set(corners.map(([cx, cy]) => Math.sign(cx - x) + ',' + Math.sign(cy - y))).size === 4;
  };
  // chosenRingAt says whether the frame draws the dashed ring of a chosen blip round a point, 4 px outside a disc of
  // radius r.
  window.__chosenRingAt = (x, y, r) => __frame.strokes.some((s) => s.dash > 0 && Math.hypot(s.x - x, s.y - y) < 0.5 && Math.abs(s.r - (r + 4)) < 0.01);
  window.__bodyOf = (id, r) => {
    const p = window.__blipAt(id), f = window.__frame, at = (o) => Math.hypot(o.x - p.x, o.y - p.y) < 0.5 && Math.abs(o.r - r) < 0.01;
    const fill = f.fills.find(at), stroke = f.strokes.find(at);
    return { fill: fill ? fill.style : '', alpha: fill ? fill.alpha : 0, dashed: !!(stroke && stroke.dash) };
  };
  // hexAlpha is the opacity a project role's hexagon is drawn with (0 when none is drawn at its place).
  window.__hexAlpha = (id) => {
    const p = window.__blipAt(id), h = p && window.__frame.hexes.find((o) => Math.hypot(o.x - p.x, o.y - p.y) < 0.5 && Math.abs(o.r - 5.2 * 1.12) < 0.01);
    return h ? h.alpha : 0;
  };
  return 'ok';
})()`

// blipWorld is the console with a fleet that shows every kind of blip: on machines alpha and beta, the project example
// (with a planner and a reviewer role) has a coordinator, the three workers it launched, a session nested under the
// first, a planner whose for_lane names a coordinator lane that is gone (the coordinator restarted after it launched)
// and a reviewer the owner launched, with no link; the project harbor has a coordinator, a done worker, a starting one and one that
// stalled. Claude Code and Codex alternate.
type blipWorld struct {
	*world
	cookie *network.Cookie
	lanes  map[string]store.Session
	colors map[string]string
}

func newBlipWorld(t *testing.T) *blipWorld {
	t.Helper()
	w := &blipWorld{world: newWorld(t), lanes: map[string]store.Session{}, colors: map[string]string{"example": "#a855f7", "harbor": "#2563eb"}}
	ctx, st := t.Context(), w.st
	machines, err := st.ListMachines(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	var alpha store.Machine
	for _, m := range machines {
		if m.Name == "alpha" {
			alpha = m
		}
	}
	w.beat(alpha, 40<<30, true)
	beta := w.registerMachine("beta")
	projects := map[string]store.Project{}
	for _, slug := range []string{"example", "harbor"} {
		p, err := st.CreateProject(ctx, store.NewProject{Slug: slug, Name: slug, Color: w.colors[slug], AllowedMachineIDs: []string{alpha.ID, beta.ID},
			Repositories: []store.NewRepository{{Slug: slug, RepoURL: "https://github.com/example/repo"}}}, "owner")
		if err != nil {
			t.Fatal(err)
		}
		projects[slug] = p
	}
	for _, role := range []string{"planner", "reviewer"} {
		if _, err := st.CreateRole(ctx, projects["example"].ID, store.NewRole{Slug: role, Name: role, Lifecycle: protocol.LifecycleStanding, HomeKind: protocol.HomeRepository,
			HomeID: *projects["example"].HomeRepositoryID}, "owner"); err != nil {
			t.Fatal(err)
		}
	}
	pid := 7000
	// The planner serves a coordinator lane that is gone: its link is stale.
	specs := map[string]string{"planner": `{"prompt":"x","for_lane":"01H00000000000000000000GONE"}`}
	launch := func(key string, m store.Machine, project, provider, role, coordinator, state string, done, total int, work string) {
		t.Helper()
		lane, _, err := st.CreateLaunch(ctx, store.LaunchRequest{LaunchID: st.NewID(), MachineID: m.ID, ProjectID: projects[project].ID, Provider: provider, Role: role,
			CoordinatorLaneID: w.lanes[coordinator].LaneID, Spec: json.RawMessage(cmp.Or(specs[key], `{"prompt":"x"}`)), RequestedBy: store.OwnerActor("owner")})
		if err != nil {
			t.Fatal(err)
		}
		w.lanes[key] = lane
		if state == "" {
			return // pending: a launch that has not started
		}
		pid++
		if lane, _, err = st.ApplyLaunchStarted(ctx, store.LaunchStarted{LaunchID: *lane.LaunchID, PID: pid, ProcessStartedAt: st.Now().Add(-time.Duration(pid-7000) * 9 * time.Minute).UnixMilli(),
			TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxTarget: fmt.Sprintf("example:@%d.%%%d", pid, pid)}); err != nil {
			t.Fatal(err)
		}
		if lane, _, err = st.SetSessionState(ctx, lane.LaneID, store.StateChange{To: state, Source: "registry"}); err != nil {
			t.Fatal(err)
		}
		if total > 0 {
			if lane, _, err = st.ReportProgress(ctx, lane.LaneID, store.Progress{Item: "example-" + key, State: work, Done: &done, Total: &total}); err != nil {
				t.Fatal(err)
			}
		}
		w.lanes[key] = lane
	}
	discover := func(key string, m store.Machine, project, parent, state string, stateAt time.Time) {
		t.Helper()
		pid++
		started := stateAt.UnixMilli()
		s, _, err := st.DiscoverSession(ctx, store.Discovered{MachineID: m.ID, ProjectID: projects[project].ID, ParentLaneID: w.lanes[parent].LaneID, Provider: store.ProviderClaude,
			State: state, StateSource: store.StateSourceRegistry, StateAt: started, PID: &pid, ProcessStartedAt: &started, CWD: "/home/user/" + project, Title: key})
		if err != nil {
			t.Fatal(err)
		}
		w.lanes[key] = s
	}
	launch("coordinator", alpha, "example", store.ProviderClaude, store.RoleCoordinator, "", store.StateWorking, 0, 0, "")
	launch("workerA", alpha, "example", store.ProviderClaude, store.RoleWorker, "coordinator", store.StateWorking, 1, 4, protocol.WorkInProgress)
	launch("workerB", beta, "example", store.ProviderCodex, store.RoleWorker, "coordinator", store.StateWorking, 2, 4, protocol.WorkInProgress)
	launch("workerC", alpha, "example", store.ProviderCodex, store.RoleWorker, "coordinator", store.StateIdle, 0, 0, "")
	launch("planner", beta, "example", store.ProviderCodex, "planner", "", store.StateIdle, 0, 0, "")
	launch("reviewer", alpha, "example", store.ProviderClaude, "reviewer", "", store.StateWaitingForInput, 0, 0, "")
	launch("harbor", beta, "harbor", store.ProviderCodex, store.RoleCoordinator, "", store.StateWorking, 0, 0, "")
	launch("done", beta, "harbor", store.ProviderClaude, store.RoleWorker, "harbor", store.StateWorking, 5, 5, protocol.WorkDone)
	launch("starting", alpha, "harbor", store.ProviderClaude, store.RoleWorker, "harbor", "", 0, 0, "")
	discover("nested", alpha, "example", "workerA", store.StateIdle, st.Now())
	discover("stalled", beta, "harbor", "", store.StateWorking, st.Now().Add(-20*time.Minute))
	c := w.signIn()
	w.cookie = &network.Cookie{Name: c.Name, Value: c.Value}
	return w
}

// openBlips opens the Sessions radar with nested sessions shown, the probe installed and the panel open, and waits for
// every session to be drawn and still.
func (w *blipWorld) openBlips(t *testing.T, path, size, scheme string) *terminalPage {
	t.Helper()
	p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, size, scheme, w.cookie)
	p.do(chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{
			{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}})
		return err
	}))
	p.navigate(w.base + "/#/")
	p.waitFor(`document.querySelector('.session-rows') && typeof LabRadar !== 'undefined'`)
	p.read(blipProbe)
	p.read(`String(__browserClick([...document.querySelectorAll('label')].find(l=>l.textContent.includes('Show nested')).querySelector('input')))`)
	p.waitFor(`document.querySelector('.session-rows').textContent.includes('nested')`)
	p.read(`String(__browserClick(document.querySelector('[data-view="radar"]')))`)
	lanes := []string{}
	for _, s := range w.lanes {
		lanes = append(lanes, s.LaneID)
	}
	p.waitFor(fmt.Sprintf(`document.fonts.status === 'loaded' && window.__blipScope && %s.every((id) => window.__blipAt(id)) && window.__frame.fills.length > 0`, mustJSON(lanes)))
	p.read(`(() => { const b = document.querySelector('.radar-panel-toggle'); if (b.getAttribute('aria-expanded') !== 'true') __browserClick(b); document.querySelector('.radar-items').open = true; return ''; })()`)
	p.waitFor(`!document.querySelector('.radar-panel').hidden`)
	return p
}

// The blip system (console-api.md, "A blip", "Session roles"), at a desk's and a phone's size in both schemes: the
// role is the shape (a station, a hexagon, a dot, a satellite beside its parent), the provider is a dot of its colour on
// the ring, the hollow states are hollow (and a lost one dashed), each coordinator is named on a plate of its project's
// colour even with Titles off, as the selected blip is named, and hovering (at a desk) or pinning a coordinator lights its
// project, a planner whose link is stale and a reviewer with none included: the rest dims and only those lit are named;
// with Light a coordinator's project off, nothing dims. The legend and the card draw the radar's own glyphs. A lost session's
// option names its flag. A satellite is selected and chosen as any blip is, by the keyboard and by the pointer.
func TestRadarBlipSystem(t *testing.T) {
	path := chromium(t)
	w := newBlipWorld(t)
	lane := func(key string) string { return w.lanes[key].LaneID }
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				p := w.openBlips(t, path, size, scheme)
				p.prefix = "radar-blips-" + size + "-" + scheme
				// Who: the shape.
				for key, want := range map[string]string{"coordinator": "station", "harbor": "station", "planner": "hex", "reviewer": "hex",
					"workerA": "dot", "workerB": "dot", "workerC": "dot", "done": "dot", "starting": "dot", "stalled": "dot", "nested": "satellite"} {
					p.waitFor(fmt.Sprintf(`window.__shapeOf(%s) === %s`, js(lane(key)), js(want)))
				}
				// The satellite orbits its parent, 4 px outside its parent's marks.
				p.waitFor(fmt.Sprintf(`(() => { const a = __blipAt(%s), b = __blipAt(%s), parent = __blipData.blips.find((x) => x.id === %s);
				  return Math.abs(Math.hypot(a.x - b.x, a.y - b.y) - (LabRadar.blipReach(parent, false) + 6.4)) < 0.5; })()`, js(lane("nested")), js(lane("workerA")), js(lane("workerA"))))
				// The provider: a mark of its colour on the ring (a dot for Claude Code, a square for Codex), at the top right; the ring of a dot, a hexagon and a station.
				for key, want := range map[string][2]string{"workerA": {"8", "#d97757"}, "workerB": {"8", "#a463f2"}, "planner": {"9.1", "#a463f2"},
					"reviewer": {"9.1", "#d97757"}, "coordinator": {"10.5", "#d97757"}, "harbor": {"10.5", "#a463f2"}} {
					p.waitFor(fmt.Sprintf(`window.__providerAt(%s, %s) === %s`, js(lane(key)), want[0], js(want[1])))
					shape := "dot"
					if want[1] == "#a463f2" {
						shape = "square"
					}
					p.waitFor(fmt.Sprintf(`window.__providerShapeAt(%s, %s) === %s`, js(lane(key)), want[0], js(shape)))
				}
				// How: starting, done and lost are hollow; a lost one is dashed; the others are solid.
				for key, want := range map[string]string{"starting": "hollow", "done": "hollow", "stalled": "dashed", "workerA": "solid", "workerC": "solid"} {
					p.waitFor(fmt.Sprintf(`(() => { const b = __bodyOf(%s, 4.5), want = %s; return !!b.fill && (want === 'solid' ? b.fill !== '#0b1424' && !b.dashed : b.fill === '#0b1424' && b.dashed === (want === 'dashed')); })()`, js(lane(key)), js(want)))
				}
				// Each coordinator is named on a plate edged in its project's colour, and keeps it with Titles off. A scope
				// under 520 px names the project in capitals.
				plates := func() {
					for _, key := range []string{"coordinator", "harbor"} {
						project := map[string]string{"coordinator": "example", "harbor": "harbor"}[key]
						p.waitFor(fmt.Sprintf(`(() => { const s = __blipData.blips.find((b) => b.id === %s), small = document.querySelector('.radar-scope canvas').getBoundingClientRect().width < 520;
						  const text = __frame.texts.find((x) => small ? x.text === %s.toUpperCase() : x.text.startsWith(s.label.slice(0, 19)));
						  return !!text && __frame.plates.some((r) => r.stroke === %s && text.left >= r.x && text.right <= r.x + r.w && text.top >= r.y && text.bottom <= r.y + r.h); })()`,
							js(lane(key)), js(project), js(w.colors[project])))
					}
				}
				plates()
				p.read(`(() => { const t = document.querySelector('.radar-toolbar-toggle'); if (t.getAttribute('aria-expanded') !== 'true') __browserClick(t); return ''; })()`)
				p.waitFor(`document.querySelector('[data-display="titles"]') && !document.querySelector('[data-display="teams"]')`)
				p.read(`String(__browserClick(document.querySelector('[data-display="titles"]')))`)
				p.waitFor(fmt.Sprintf(`document.querySelector('[data-display="titles"]').getAttribute('aria-pressed') === 'false' && !%s.some((h) => __named(h))`,
					mustJSON([]string{w.lanes["workerA"].Handle, w.lanes["workerB"].Handle, w.lanes["planner"].Handle, w.lanes["reviewer"].Handle})))
				plates()
				// The selected blip is named with Titles off.
				p.read(fmt.Sprintf(`String(__browserClick(document.querySelector('.radar-item[data-blip=%s]')))`, js(lane("workerA"))))
				p.waitFor(fmt.Sprintf(`__named(%s)`, js(w.lanes["workerA"].Handle)))
				p.read(`document.querySelector('.radar-scope').dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })), ''`)
				p.waitFor(fmt.Sprintf(`!document.querySelector('.radar-scope').getAttribute('aria-activedescendant') && !__named(%s)`, js(w.lanes["workerA"].Handle)))
				p.read(`String(__browserClick(document.querySelector('[data-display="titles"]')))`)
				p.read(`String(__browserClick(document.querySelector('.radar-toolbar-toggle')))`)
				p.waitFor(`document.querySelector('.radar-toolbar-controls').hidden`)
				p.shoot("blips")
				// The project's light: the coordinator's three workers, the nested session, the planner (whose for_lane is stale)
				// and the reviewer (with no link) stay lit and the team's three links show; harbor dims to 20% and is not named.
				lit := fmt.Sprintf(`(() => { const box = document.querySelector('.radar-scope');
				  return box.dataset.teamLit === %s && box.dataset.teamLight === '6' && box.dataset.teamLinks === '3' && __bodyOf(%s, 4.5).alpha <= 0.2 + 1e-6 && __bodyOf(%s, 4.5).alpha > 0.5 &&
				    __hexAlpha(%s) > 0.5 && __hexAlpha(%s) > 0.5 && !__named(%s) && !__frame.texts.some((x) => x.text === 'HARBOR'); })()`,
					js(lane("coordinator")), js(lane("stalled")), js(lane("workerA")), js(lane("planner")), js(lane("reviewer")), js(w.lanes["harbor"].Handle))
				if size == "desk" {
					var corner struct{ X, Y float64 }
					p.decode(`(() => { const c = document.querySelector('.radar-scope canvas'); c.scrollIntoView({block: 'center'}); const b = c.getBoundingClientRect(); return { x: b.left + 3, y: b.top + 3 }; })()`, &corner)
					// The station's point on the page, once it has stood still for three reads.
					p.read(`window.__still = {}, ''`)
					p.waitFor(fmt.Sprintf(`(() => { const s = window.__still, b = document.querySelector('.radar-scope canvas').getBoundingClientRect(), q = __blipAt(%s);
					  const k = q ? [b.left + q.x, b.top + q.y].join(',') : ''; s.n = k && s.k === k ? (s.n || 0) + 1 : 0; s.k = k; return s.n >= 2; })()`, js(lane("coordinator"))))
					var at struct{ X, Y float64 }
					p.decode(`(() => { const [x, y] = window.__still.k.split(',').map(Number); return { x, y }; })()`, &at)
					p.moveTo(at.X, at.Y)
					p.waitFor(lit)
					p.shoot("team-hover")
					p.moveTo(corner.X, corner.Y)
					p.waitFor(`document.querySelector('.radar-scope').dataset.teamLight === '0' && document.querySelector('.radar-scope').dataset.teamLit === ''`)
				}
				p.read(fmt.Sprintf(`String(__browserClick(document.querySelector('.radar-item[data-blip=%s]')))`, js(lane("coordinator"))))
				p.waitFor(lit)
				p.waitFor(`document.querySelector('.radar-card:not(.hidden) .rc-head canvas.radar-glyph')`)
				p.shoot("team-pinned")
				// Light a coordinator's project off: the pinned coordinator dims nothing, and the choice is stored; on again, it
				// lights its project.
				toggle := func(on bool) {
					p.read(`String(__browserClick(document.querySelector('.radar-toolbar-toggle')))`)
					p.waitFor(`!document.querySelector('.radar-toolbar-controls').hidden`)
					p.read(`String(__browserClick(document.querySelector('[data-display="team"]')))`)
					p.waitFor(fmt.Sprintf(`document.querySelector('[data-display="team"]').getAttribute('aria-pressed') === '%t' && document.querySelector('[data-display="team"]').textContent === "Light a coordinator's project" &&
					  Object.keys(localStorage).some((k) => /-radar$/.test(k) && JSON.parse(localStorage.getItem(k)).team === %t)`, on, on))
					p.read(`String(__browserClick(document.querySelector('.radar-toolbar-toggle')))`)
					p.waitFor(`document.querySelector('.radar-toolbar-controls').hidden`)
				}
				toggle(false)
				p.waitFor(fmt.Sprintf(`(() => { const box = document.querySelector('.radar-scope');
				  return box.dataset.teamLit === '' && box.dataset.teamLight === '0' && box.dataset.teamLinks === '3' && __bodyOf(%s, 4.5).alpha > 0.5 && __bodyOf(%s, 4.5).alpha > 0.5; })()`,
					js(lane("stalled")), js(lane("workerA"))))
				p.shoot("team-off")
				toggle(true)
				p.waitFor(lit)
				// Pinning a worker lights no team, and its link to its coordinator shows.
				p.read(fmt.Sprintf(`String(__browserClick(document.querySelector('.radar-item[data-blip=%s]')))`, js(lane("workerB"))))
				p.waitFor(`document.querySelector('.radar-scope').dataset.teamLight === '0' && document.querySelector('.radar-scope').dataset.teamLinks === '1'`)
				// The legend draws the radar's own glyphs: three roles, the satellite, the moons and a group; eight states (compacting
				// among them) and the beacon turning and still; three ring marks; the owner's three marks (G43).
				p.waitFor(`document.querySelectorAll('.radar-legend canvas.radar-glyph').length === 23 && document.querySelector('.radar-legend').textContent.includes('Compacting its context') && document.querySelector('.radar-legend').textContent.includes('Project role') && document.querySelector('.radar-legend').textContent.includes('A group')`)
				// A lost session's option says its state and the flag that draws it lost.
				p.waitFor(fmt.Sprintf(`/, working, (stalled|unreachable)/.test(document.getElementById(__blipData.blips.find((b) => b.id === %s).optionId).textContent)`, js(lane("stalled"))))
				satelliteMarks(p, lane("nested"), w.lanes["nested"].Handle)
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}

// satelliteMarks selects and chooses a satellite by the keyboard (the arrow keys and Space) and by the pointer (a click
// and a Shift-click), and checks each time that the frame draws the reticle round it and its label, the dashed chosen
// ring while it is chosen, and that the listbox says so (console-api.md, "A blip", Marks the owner adds).
func satelliteMarks(p *terminalPage, id, handle string) {
	p.t.Helper()
	option := fmt.Sprintf(`document.getElementById(__blipData.blips.find((b) => b.id === %s).optionId)`, js(id))
	active := fmt.Sprintf(`document.querySelector('.radar-scope').getAttribute('aria-activedescendant') === __blipData.blips.find((b) => b.id === %s).optionId && %s.getAttribute('aria-selected') === 'true'`, js(id), option)
	marked := func(chosen bool) string {
		return fmt.Sprintf(`(() => { const q = __blipAt(%s), o = %s; return %s && __reticleAt(q.x, q.y) && __named(%s) && __chosenRingAt(q.x, q.y, 3.4) === %t &&
		  (o.getAttribute('aria-checked') === 'true') === %t && o.textContent.endsWith(', chosen') === %t; })()`, js(id), option, active, js(handle), chosen, chosen, chosen)
	}
	p.read(`document.querySelector('.radar-scope').focus({ preventScroll: true }), ''`)
	for i := 0; i < 40 && p.read(`String(`+active+`)`) != "true"; i++ {
		p.keys(kb.ArrowRight)
	}
	p.waitFor(marked(false))
	p.keys(" ")
	p.waitFor(marked(true))
	p.keys(" ")
	p.waitFor(marked(false))
	p.keys(kb.Escape)
	p.waitFor(`!document.querySelector('.radar-scope').getAttribute('aria-activedescendant')`)
	// The first Space opened the composer on Chosen; the Escape that cleared the selection leaves it open, and the next
	// one closes it, so a plain click pins again.
	p.waitFor(`!!document.querySelector('.radar-composer .bc-text')`)
	p.keys(kb.Escape)
	p.waitFor(`!document.querySelector('.radar-composer .bc-text')`)
	// click presses the satellite where it is drawn, once that point has stood still for three reads and the canvas takes
	// a click there: what a press shows in the panel can move the page under the scope, so the wait brings the satellite back
	// into view (away from the top bar and the tab bar) whenever the page has moved it out.
	p.read(`document.querySelector('.radar-scope canvas').scrollIntoView({ block: 'center' }), ''`)
	click := func(mods ...chromedp.Modifier) {
		p.read(`window.__still = {}, ''`)
		p.waitFor(fmt.Sprintf(`(() => { const s = window.__still, c = document.querySelector('.radar-scope canvas'); let b = c.getBoundingClientRect(); const q = __blipAt(%s);
		  if (q && (b.top + q.y < 80 || b.top + q.y > innerHeight - 160)) { c.scrollIntoView({ block: 'center' }); b = c.getBoundingClientRect(); }
		  const x = q && b.left + q.x, y = q && b.top + q.y, k = q && document.elementFromPoint(x, y) === c ? [x, y].join(',') : '';
		  s.n = k && s.k === k ? (s.n || 0) + 1 : 0; s.k = k; return s.n >= 2; })()`, js(id)))
		var at struct{ X, Y float64 }
		p.decode(`(() => { const [x, y] = window.__still.k.split(',').map(Number); return { x, y }; })()`, &at)
		p.clickAt(at.X, at.Y, mods...)
	}
	click()
	p.waitFor(marked(false))
	click(chromedp.ModifierShift)
	p.waitFor(marked(true))
	click(chromedp.ModifierShift)
	p.waitFor(marked(false))
}

// crowdProbe draws a crowded sector on a scope of its own beside the page: n sessions on machine alpha of two, at a few
// distances with several at each, three coordinators with plates and long handles. It answers once the scope has drawn.
func crowdProbe(width, n int) string {
	return fmt.Sprintf(`(() => {
  const host = document.createElement('div'); host.id = 'radar-crowd'; host.style.cssText = 'position:absolute;top:80px;left:0;width:%dpx;z-index:20';
  document.body.appendChild(host);
  const scope = window.__crowd = LabRadar.scope({ label: 'Crowd', toolbar: { storageKey: 'radar-crowd' } });
  window.__blipScope = scope;
  host.appendChild(scope.node);
  const tones = ['ok', 'ok', 'warn', 'idle', 'ok', 'bad', 'info', 'idle'];
  const blips = Array.from({ length: %d }, (_, i) => {
    const station = i %% 13 === 0, hex = i %% 7 === 3, id = 'crowd-' + String(i).padStart(2, '0');
    return { id, sector: 'alpha', r: [0.675, 0.6, 0.45, 0.6, 0.325][i %% 5], tone: station ? 'ok' : tones[i %% tones.length],
      roleInfo: LabRadar.roleInfo(station ? 'coordinator' : hex ? 'reviewer' : 'worker'), ring: ['#a855f7', '#2563eb', '#16a34a'][i %% 3], marks: [i %% 2 ? '#a463f2' : '#d97757'],
      label: station ? 'example-coordinator-for-the-release-' + i : 'example-worker-with-a-long-handle-' + i, sub: 'example · ' + (i %% 4) + '/4', anchor: station ? 'example' : '' };
  });
  window.__blipData = { blips };
  scope.update(blips, [{ key: 'alpha', name: 'alpha · %d' }, { key: 'beta', name: 'beta · 0' }], 'Crowd');
  scope.attached();
  return 'ok';
})()`, width, n, n)
}

// apart checks the crowded scope: no two discs drawn overlap (3 px apart), no label covers another label, a plate,
// another blip's disc or the band outside the rim where the sector names are, and no plate covers another.
const apart = `(() => {
  const scope = document.querySelector('#radar-crowd .radar-scope canvas').getBoundingClientRect(), C = scope.width / 2, R = __layer.rim;
  if (!R || !__frame.texts.length) return { bad: ['nothing drawn yet'] };
  const drawn = __discs();
  if (!drawn) return { bad: ['a blip has no place'] };
  const bad = __overlaps(drawn), discs = drawn.map((d) => ({ id: d.id, p: d, r: d.r }));
  const meet = (a, b) => a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom;
  const texts = __frame.texts, plates = __frame.plates.map((r) => ({ left: r.x, right: r.x + r.w, top: r.y, bottom: r.y + r.h }));
  const corners = (r) => [[r.left, r.top], [r.right, r.top], [r.left, r.bottom], [r.right, r.bottom]];
  const covers = (r, d) => { const x = Math.max(r.left, Math.min(d.p.x, r.right)), y = Math.max(r.top, Math.min(d.p.y, r.bottom)); return Math.hypot(x - d.p.x, y - d.p.y) < d.r - 1; };
  texts.forEach((a, i) => {
    texts.forEach((b, j) => { if (j > i && meet(a, b)) bad.push('"' + a.text + '" covers "' + b.text + '"'); });
    if (corners(a).some(([x, y]) => Math.hypot(x - C, y - C) > R)) bad.push('"' + a.text + '" reaches past the rim');
    __layer.names.forEach((n) => { if (meet(a, n)) bad.push('"' + a.text + '" covers the sector name "' + n.text + '"'); });
    discs.forEach((d) => { if (covers(a, d)) bad.push('"' + a.text + '" covers the blip ' + d.id); });
  });
  plates.forEach((a, i) => {
    plates.forEach((b, j) => { if (j > i && meet(a, b)) bad.push('two plates meet'); });
    if (corners(a).some(([x, y]) => Math.hypot(x - C, y - C) > R)) bad.push('a plate reaches past the rim');
  });
  // A label of a lost blip is drawn in the scope's red.
  const pen = document.createElement('canvas').getContext('2d');
  pen.fillStyle = getComputedStyle(document.documentElement).getPropertyValue('--red-400').trim();
  return { bad: bad.slice(0, 8), labels: texts.length, plates: plates.length, lost: texts.filter((x) => x.style === pen.fillStyle).length };
})()`

// A crowded sector (console-api.md, "A blip", No overlap and Labels): 40 sessions on one machine of two at a desk's
// size, 32 at a phone's, with several at each distance and three coordinators. No two blips' discs overlap, and no label
// covers another label, another blip, or the sector names' band outside the rim. Labels go to those in trouble before
// the others, and the selected blip is named with its whole handle, on a phone too.
func TestRadarCrowdedBlipsStayApart(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	c := w.signIn()
	cookie := &network.Cookie{Name: c.Name, Value: c.Value}
	for _, run := range []struct {
		size         string
		width, count int
	}{{"desk", 600, 40}, {"phone", 356, 32}} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(run.size+"-"+scheme, func(t *testing.T) {
				p := (&terminalWorld{world: w}).openTerminalPage(t, path, run.size, scheme, cookie)
				p.prefix = "radar-crowd-" + run.size + "-" + scheme
				p.do(chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{
						{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}})
					return err
				}))
				p.navigate(w.base + "/#/")
				p.waitFor(`typeof LabRadar !== 'undefined' && document.querySelector('.session-list') && document.fonts.status === 'loaded'`)
				p.read(blipProbe)
				p.read(crowdProbe(run.width, run.count))
				p.waitFor(`window.__layer.rim > 0 && window.__frame.texts.length > 0 && window.__frame.plates.length > 0`)
				var got struct {
					Bad                  []string
					Labels, Plates, Lost int
				}
				p.decode(apart, &got)
				if len(got.Bad) > 0 {
					t.Fatalf("the crowded sector: %v", got.Bad)
				}
				if got.Labels < 3 {
					t.Errorf("only %d labels drawn", got.Labels)
				}
				if got.Lost == 0 {
					t.Errorf("no lost blip is named: labels go to those in trouble first")
				}
				p.shoot("crowd")
				// The selected worker is named with its whole handle, where the others are cut.
				var pick struct {
					ID, Label string
					X, Y      float64
				}
				p.decode(`(() => { const b = __blipData.blips.find((b) => b.roleInfo.role === 'worker' && b.tone === 'ok' && !__blipAt(b.id).group), q = __blipAt(b.id), c = document.querySelector('#radar-crowd .radar-scope canvas').getBoundingClientRect();
				  return { ID: b.id, Label: b.label, X: c.left + q.x, Y: c.top + q.y }; })()`, &pick)
				p.clickAt(pick.X, pick.Y)
				p.waitFor(fmt.Sprintf(`document.querySelector('#radar-crowd .radar-scope').getAttribute('aria-activedescendant') === __blipData.blips.find((b) => b.id === %s).optionId && __frame.texts.some((x) => x.text === %s)`, js(pick.ID), js(pick.Label)))
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}
