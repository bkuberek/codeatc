//go:build browser

package browser

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/store"
)

// touchPath moves fingers over the screen: each step is where every finger is, 50 ms after the one before; the first
// step touches them down, and the fingers rest at the last for 400 ms before they lift, so that the gesture ends still:
// a gesture that ends moving flings, and the browser keeps the tap that stops a fling from clicking.
func (p *terminalPage) touchPath(steps ...[][2]float64) {
	p.t.Helper()
	p.do(chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		at := float64(time.Now().UnixMilli()) / 1000
		send := func(kind input.DispatchTouchEventType, step [][2]float64, when float64) error {
			points := make([]*input.TouchPoint, len(step))
			for k, xy := range step {
				id := float64(k + 1)
				points[k] = &input.TouchPoint{X: xy[0], Y: xy[1], ID: &id}
			}
			_, err := cdp.Call(ctx, tg, input.DispatchTouchEvent, input.DispatchTouchEventParams{Type: kind, TouchPoints: points, Timestamp: input.TimeSinceEpoch(when)})
			return err
		}
		for i, step := range steps {
			kind := input.DispatchTouchEventTypeTouchMove
			if i == 0 {
				kind = input.DispatchTouchEventTypeTouchStart
			}
			if err := send(kind, step, at+0.05*float64(i)); err != nil {
				return err
			}
		}
		end := at + 0.05*float64(len(steps)-1)
		for k := 1; k <= 4; k++ {
			if err := send(input.DispatchTouchEventTypeTouchMove, steps[len(steps)-1], end+0.1*float64(k)); err != nil {
				return err
			}
		}
		return send(input.DispatchTouchEventTypeTouchEnd, nil, end+0.45)
	}))
}

// mouseDrag presses the mouse at a point, moves it in steps to another and lets go there.
func (p *terminalPage) mouseDrag(x0, y0, x1, y1 float64) {
	p.t.Helper()
	acts := []chromedp.Action[chromedp.Void]{chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x0, y0),
		chromedp.MouseEvent(input.DispatchMouseEventTypeMousePressed, x0, y0, chromedp.ButtonLeft, chromedp.ClickCount(1))}
	for i := 1; i <= 8; i++ {
		f := float64(i) / 8
		acts = append(acts, chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x0+(x1-x0)*f, y0+(y1-y0)*f, chromedp.ButtonLeft))
	}
	acts = append(acts, chromedp.MouseEvent(input.DispatchMouseEventTypeMouseReleased, x1, y1, chromedp.ButtonLeft, chromedp.ClickCount(1)))
	p.do(acts...)
}

// TestRadarZoomAndPan zooms and pans the Sessions radar on a desk and a phone (console-api.md, "The radar", "Zoom and
// pan"): the controls sit in the square's bottom-left corner for a fine pointer and a coarse one has none (the keys zoom it here), zoom in steps about the centre and keep the blips where the
// view puts them; a drag (the mouse, one finger) pans, clamped so that the scope never leaves its square, and the click
// that ends it selects nothing; a click or tap at zoom selects the blip under it; the keys (+, −, 0), Ctrl and the wheel
// and a pinch zoom; the view is kept for the page when the owner leaves it and comes back, and fit (0) goes back to 1x. With ATC_BROWSER_SHOTS
// set it keeps a screenshot of the zoomed radar.
func TestRadarZoomAndPan(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t, store.WithIDGenerator(fixedIDs()))
	w.seed(t.TempDir())
	w.labd(t.Context())
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		t.Run(size, func(t *testing.T) {
			p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, size, "dark", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			p.prefix = "g44-" + size
			if err := chromedp.Do(p.ctx, chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
				_, err := cdp.Call(ctx, target, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: "reduce"}, {Name: "prefers-color-scheme", Value: "dark"}}})
				return err
			})); err != nil {
				t.Fatal(err)
			}
			hook := `(() => { const create = LabRadar.scope; LabRadar.scope = function (opts) { const s = create(opts), update = s.update; window.__zs = s; s.update = function (blips) { window.__zb = blips; return update.apply(s, arguments); }; return s; }; return 'ok'; })()`
			p.navigate(w.base + "/#/")
			p.waitFor(`document.querySelector('[data-view="radar"]')`)
			p.read(hook)
			p.read(`String(__browserClick(document.querySelector('[data-view="radar"]')))`)
			p.waitFor(`window.__zs && window.__zb && document.querySelectorAll('.radar-scope [role=option]').length > 1 && __zs.position(__zb[0].id)`)

			// The controls: for a fine pointer a row in the square's bottom-left corner, 10 px in, at 1x zoom in and zoom out,
			// which is off; a coarse pointer has none (it pinches and drags), so it zooms with the keys here.
			var place struct{ Left, Bottom, Count float64 }
			p.decode(`(() => { const s = document.querySelector('.radar-scope').getBoundingClientRect(), g = document.querySelector('.radar-zoom').getBoundingClientRect();
				return { Left: g.left - s.left, Bottom: s.bottom - g.bottom, Count: Array.from(document.querySelectorAll('.radar-zoom button')).filter((b) => b.getClientRects().length > 0).length }; })()`, &place)
			coarse := p.read(`String(matchMedia('(pointer: coarse)').matches)`) == "true"
			if !coarse && (math.Abs(place.Left-10) > 0.6 || math.Abs(place.Bottom-10) > 0.6 || place.Count != 2) {
				t.Fatalf("zoom controls at %+v, want a row of 2, 10 px in from the square's left and bottom", place)
			}
			if coarse && place.Count != 0 {
				t.Fatalf("%v zoom buttons show for a coarse pointer, want none", place.Count)
			}
			p.waitFor(`document.querySelector('.radar-zoom-out').getAttribute('aria-disabled') === 'true' && document.querySelector('.radar-zoom-fit').hidden && document.querySelector('.radar-scope').dataset.zoom === '1'`)
			// Where each blip is at 1x.
			p.read(`window.__at1 = Object.fromEntries(__zb.map((b) => [b.id, __zs.position(b.id)]).filter((e) => e[1])), window.__side = document.querySelector('.radar-scope canvas').getBoundingClientRect().width, 'ok'`)

			// press clicks or taps a zoom button; a coarse pointer, which has none, presses its key on the scope.
			keys := map[string]string{".radar-zoom-in": "+", ".radar-zoom-fit": "0"}
			press := func(selector string) {
				if coarse {
					p.read(`(() => { const s = document.querySelector('.radar-scope'); s.focus(); s.dispatchEvent(new KeyboardEvent('keydown', { key: ` + js(keys[selector]) + `, bubbles: true })); return 'ok'; })()`)
					return
				}
				x, y := p.pointAt(selector)
				if size == "phone" {
					p.tapAt(x, y)
				} else {
					p.clickAt(x, y)
				}
			}
			press(".radar-zoom-in")
			p.waitFor(`document.querySelector('.radar-scope').dataset.zoom === '1.5'`)
			press(".radar-zoom-in")
			p.waitFor(`document.querySelector('.radar-scope').dataset.zoom === '2'`)
			// Zoomed about the centre: each blip is drawn at c + (x − c) × 2, at its own size.
			follows := `(() => { const v = __zs.view(), c = __side / 2; return Object.keys(__at1).every((id) => { const a = __at1[id], q = __zs.position(id);
				return q && Math.abs(q.x - (c + v.x + (a.x - c) * v.z)) < 0.01 && Math.abs(q.y - (c + v.y + (a.y - c) * v.z)) < 0.01 && Math.abs(q.reach - a.reach) < 0.01; }); })()`
			p.waitFor(`(() => { const v = __zs.view(); return v.z === 2 && v.x === 0 && v.y === 0; })() && ` + follows)
			p.waitFor(`document.querySelector('.radar-zoom-out').getAttribute('aria-disabled') === 'false' && !document.querySelector('.radar-zoom-fit').hidden && document.querySelector('.radar-scope').classList.contains('radar-zoomed')`)
			p.shoot("zoomed")

			// A drag pans; a long one stops where the scope's edge meets the square's (|pan| ≤ side/2 × (z − 1)).
			var box struct{ X, Y, W float64 }
			p.decode(`(() => { const r = document.querySelector('.radar-scope canvas').getBoundingClientRect(); return { X: r.left, Y: r.top, W: r.width }; })()`, &box)
			cx, cy := box.X+box.W/2, box.Y+box.W/2
			if size == "phone" {
				p.touchPath([][2]float64{{cx, cy}}, [][2]float64{{cx + 20, cy + 10}}, [][2]float64{{cx + 60, cy + 30}})
			} else {
				p.mouseDrag(cx, cy, cx+60, cy+30)
			}
			p.waitFor(`(() => { const v = __zs.view(); return Math.abs(v.x - 60) < 0.01 && Math.abs(v.y - 30) < 0.01; })() && ` + follows)
			// The press that ended the drag selected nothing.
			p.waitFor(`!document.querySelector('.radar-scope').hasAttribute('aria-activedescendant')`)
			x0, y0, x1, y1 := box.X+box.W-20, box.Y+box.W-20, box.X+10, box.Y+10
			if size == "phone" {
				p.touchPath([][2]float64{{x0, y0}}, [][2]float64{{x0 - 40, y0 - 40}}, [][2]float64{{x1, y1}})
			} else {
				p.mouseDrag(x0, y0, x1, y1)
			}
			p.waitFor(`(() => { const v = __zs.view(), room = __side / 2; return Math.abs(v.x + room) < 0.01 && Math.abs(v.y + room) < 0.01; })() && ` + follows)
			p.shoot("panned")

			// A click or tap on a blip in view selects it.
			var target struct {
				ID   string
				X, Y float64
			}
			p.decode(`(() => { const zr = document.querySelector('.radar-zoom').getBoundingClientRect(), cr = document.querySelector('.radar-scope canvas').getBoundingClientRect();
				const bar = Array.from(document.querySelectorAll('.radar-bar > *')).map((e) => e.getBoundingClientRect());
				const free = (x, y) => [zr].concat(bar).every((r) => x < r.left - 16 || x > r.right + 16 || y < r.top - 16 || y > r.bottom + 16);
				const ps = __zb.map((b) => ({ ID: b.id, q: __zs.position(b.id) })).filter((o) => o.q && !o.q.group);
				const t = ps.find((o) => o.q.x > 30 && o.q.y > 30 && o.q.x < __side - 30 && o.q.y < __side - 30 && free(cr.left + o.q.x, cr.top + o.q.y) && ps.every((u) => u === o || Math.hypot(u.q.x - o.q.x, u.q.y - o.q.y) > 30));
				return t ? { ID: t.ID, X: cr.left + t.q.x, Y: cr.top + t.q.y } : { ID: '' }; })()`, &target)
			if target.ID == "" {
				// The pan to the corner may leave no blip in view: fit, zoom about the centre, and look again.
				p.read(`(() => { const s = document.querySelector('.radar-scope'); s.focus(); s.dispatchEvent(new KeyboardEvent('keydown', { key: '0', bubbles: true })); s.dispatchEvent(new KeyboardEvent('keydown', { key: '+', bubbles: true })); return 'ok'; })()`)
				p.waitFor(`document.querySelector('.radar-scope').dataset.zoom === '1.5'`)
				p.decode(`(() => { const cr = document.querySelector('.radar-scope canvas').getBoundingClientRect(), zr = document.querySelector('.radar-zoom').getBoundingClientRect();
					const bar = Array.from(document.querySelectorAll('.radar-bar > *')).map((e) => e.getBoundingClientRect());
					const free = (x, y) => [zr].concat(bar).every((r) => x < r.left - 16 || x > r.right + 16 || y < r.top - 16 || y > r.bottom + 16);
					const ps = __zb.map((b) => ({ ID: b.id, q: __zs.position(b.id) })).filter((o) => o.q && !o.q.group);
					const t = ps.find((o) => o.q.x > 30 && o.q.y > 30 && o.q.x < __side - 30 && o.q.y < __side - 30 && free(cr.left + o.q.x, cr.top + o.q.y) && ps.every((u) => u === o || Math.hypot(u.q.x - o.q.x, u.q.y - o.q.y) > 30));
					return t ? { ID: t.ID, X: cr.left + t.q.x, Y: cr.top + t.q.y } : { ID: '' }; })()`, &target)
				if target.ID == "" {
					t.Fatal("no blip in view at zoom to select")
				}
			}
			if size == "phone" {
				p.tapAt(target.X, target.Y)
			} else {
				p.clickAt(target.X, target.Y)
			}
			p.waitFor(fmt.Sprintf(`document.querySelector('.radar-scope').getAttribute('aria-activedescendant') === __zb.find((b) => b.id === %s).optionId`, js(target.ID)))
			p.shoot("selected")

			// The view is kept for the page: leaving it and coming back brings it back on a square of the same side.
			var before struct{ Z, X, Y float64 }
			p.decode(`__zs.view()`, &before)
			p.read(`window.__zs = null, location.hash = '#/machines', 'ok'`)
			p.waitFor(`!document.querySelector('.radar-scope')`)
			p.read(`location.hash = '#/', 'ok'`)
			p.waitFor(`window.__zs && window.__zb && document.querySelector('.radar-scope') && __zs.position(__zb[0].id)`)
			p.waitFor(fmt.Sprintf(`(() => { const v = __zs.view(); return Math.abs(v.z - %g) < 0.001 && Math.abs(v.x - %g) < 0.5 && Math.abs(v.y - %g) < 0.5; })()`, before.Z, before.X, before.Y))

			// Fit goes back to 1x; the keys step; the wheel zooms only with Ctrl.
			press(".radar-zoom-fit")
			p.waitFor(`(() => { const v = __zs.view(); return v.z === 1 && v.x === 0 && v.y === 0; })() && document.querySelector('.radar-scope').dataset.zoom === '1' && document.querySelector('.radar-zoom-fit').hidden`)
			p.read(`(() => { const s = document.querySelector('.radar-scope'); s.focus(); s.dispatchEvent(new KeyboardEvent('keydown', { key: '+', bubbles: true })); return 'ok'; })()`)
			p.waitFor(`__zs.view().z === 1.5`)
			p.read(`(() => { const s = document.querySelector('.radar-scope'); s.dispatchEvent(new KeyboardEvent('keydown', { key: '-', bubbles: true })); return 'ok'; })()`)
			p.waitFor(`__zs.view().z === 1`)
			p.read(`(() => { const c = document.querySelector('.radar-scope canvas'), r = c.getBoundingClientRect(), at = { clientX: r.left + r.width / 2, clientY: r.top + r.height / 2, deltaY: -200, bubbles: true, cancelable: true };
				window.__plain = c.dispatchEvent(new WheelEvent('wheel', at)); window.__plainZoom = __zs.view().z;
				window.__ctrl = c.dispatchEvent(new WheelEvent('wheel', Object.assign({ ctrlKey: true }, at))); return 'ok'; })()`)
			p.waitFor(`window.__plain === true && window.__plainZoom === 1 && window.__ctrl === false && Math.abs(__zs.view().z - Math.E) < 0.001`)
			p.read(`(() => { const s = document.querySelector('.radar-scope'); s.dispatchEvent(new KeyboardEvent('keydown', { key: '0', bubbles: true })); return 'ok'; })()`)
			p.waitFor(`__zs.view().z === 1`)
			if size == "phone" {
				p.read(`(() => { const s = document.querySelector('.radar-scope'); s.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })); return 'ok'; })()`)
				p.waitFor(`!document.querySelector('.radar-scope').hasAttribute('aria-activedescendant')`)
				// Two fingers spread from 40 px to 120 px apart about the centre: the zoom follows the spread, 3x.
				p.decode(`(() => { const r = document.querySelector('.radar-scope canvas').getBoundingClientRect(); return { X: r.left, Y: r.top, W: r.width }; })()`, &box)
				cx, cy = box.X+box.W/2, box.Y+box.W/2
				p.touchPath([][2]float64{{cx - 20, cy}, {cx + 20, cy}}, [][2]float64{{cx - 40, cy}, {cx + 40, cy}}, [][2]float64{{cx - 60, cy}, {cx + 60, cy}})
				p.waitFor(`Math.abs(__zs.view().z - 3) < 0.05 && !document.querySelector('.radar-scope').hasAttribute('aria-activedescendant')`)
				p.shoot("pinched")
			}
			if errs := p.errs(); len(errs) > 0 {
				t.Fatal(errs)
			}
		})
	}
}
