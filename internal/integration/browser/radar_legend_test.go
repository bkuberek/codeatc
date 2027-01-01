//go:build browser

package browser

import (
	"fmt"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// G43 (console-api.md, "A blip", Compacting, and "Reading the radar"): a working session that compacts its context is
// drawn with two dashed rings of its colour round its ring, which no other blip has, and its option and card say
// "compacting"; the Sessions legend draws every mark, in four groups that are open at the desk and closed on a phone,
// where a tap opens one.
func TestRadarCompactingAndTheLegend(t *testing.T) {
	path := chromium(t)
	w := newBlipWorld(t)
	ctx, st := t.Context(), w.st
	worker := w.lanes["workerA"]
	if _, changed, err := st.SetSessionState(ctx, worker.LaneID, store.StateChange{To: store.StateWorking, Reason: protocol.StateReasonCompacting,
		Source: store.StateSourceProcess, At: worker.StateAt + 1}); err != nil || !changed {
		t.Fatalf("compacting: changed=%v err=%v", changed, err)
	}
	lane, other := js(worker.LaneID), js(w.lanes["workerB"].LaneID)
	// rings counts the dashed strokes in the working colour round a blip, outside its ring.
	const rings = `window.__compactRings = (id) => { const p = __blipAt(id); if (!p || !window.__frame) return -1;
	  return __frame.strokes.filter((s) => s.dash && s.style.toLowerCase() === '#4de3c1' && Math.hypot(s.x - p.x, s.y - p.y) < 0.5 && s.r > 7.5).length; }, ''`
	for _, c := range []struct{ size, scheme string }{{"desk", "dark"}, {"desk", "light"}, {"phone", "dark"}, {"phone", "light"}} {
		t.Run(c.size+"-"+c.scheme, func(t *testing.T) {
			p := w.openBlips(t, path, c.size, c.scheme)
			p.prefix = "radar-legend-" + c.size + "-" + c.scheme
			p.read(rings)
			// The compacting worker: two still rings (reduced motion), and none round a worker that only works.
			p.waitFor(fmt.Sprintf(`__compactRings(%s) === 2 && __compactRings(%s) === 0`, lane, other))
			p.waitFor(fmt.Sprintf(`/, working, compacting/.test(document.getElementById(__blipData.blips.find((b) => b.id === %s).optionId).textContent)`, lane))
			// The legend: every mark drawn, in four groups.
			legend := `document.querySelector('.radar-legend')`
			p.waitFor(legend + `.querySelectorAll('canvas.radar-glyph').length === 23 && [...` + legend + `.querySelectorAll('.rl-group > summary')].map((s) => s.textContent).join('|') === 'Who|How it is doing|Whose|Your marks'`)
			for _, words := range []string{"Compacting its context", "Beacon: a coordinator's four arcs turn while it works", "A still beacon", "Ended", "Unreachable or stalled", "Two bars: its project is paused", "Brackets: the blip you selected", "Dashed amber ring: a session you chose", "Beacon ring: context at 80% or more"} {
				p.waitFor(legend + `.textContent.includes(` + js(words) + `)`)
			}
			p.read(`document.querySelector('.radar-reading').open = true, ''`)
			if c.size == "desk" {
				p.waitFor(`[...document.querySelectorAll('.rl-group')].every((d) => d.open) && [...document.querySelectorAll('.rl-group canvas.radar-glyph')].every((g) => g.getClientRects().length > 0)`)
			} else {
				// On a phone the groups start closed, and a tap on one's summary opens it with its glyphs shown.
				p.waitFor(`[...document.querySelectorAll('.rl-group')].every((d) => !d.open)`)
				p.shoot("legend-closed")
				p.read(`document.querySelector('.rl-group[data-legend-group="how it is doing"] > summary').scrollIntoView({ block: 'center' }), ''`)
				p.read(`String(__browserClick(document.querySelector('.rl-group[data-legend-group="how it is doing"] > summary')))`)
				p.waitFor(`document.querySelector('.rl-group[data-legend-group="how it is doing"]').open && [...document.querySelectorAll('.rl-group[data-legend-group="how it is doing"] canvas.radar-glyph')].every((g) => g.getClientRects().length > 0)`)
			}
			p.read(`document.querySelector('.rl-group[data-legend-group="how it is doing"]').scrollIntoView({ block: 'start' }), ''`)
			p.shoot("legend")
			// The card says it too.
			p.read(fmt.Sprintf(`String(__browserClick(document.querySelector('.radar-item[data-blip=%s]')))`, lane))
			p.waitFor(`(() => { const c = document.querySelector('.radar-card:not(.hidden)'); return c && [...c.querySelectorAll('.rc-head .badge')].some((b) => b.textContent === 'Compacting'); })()`)
			p.shoot("card")
			if errs := p.errs(); len(errs) > 0 {
				t.Fatal(errs)
			}
		})
	}
}
