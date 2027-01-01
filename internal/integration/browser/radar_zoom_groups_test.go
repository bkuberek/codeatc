//go:build browser

package browser

import (
	"fmt"
	"testing"

	"github.com/chromedp/cdproto/network"
)

// zoomKey presses a zoom key on the probe's scope: '+' zooms in a step, '0' fits the radar ("Zoom and pan").
func zoomKey(p *terminalPage, key string) {
	p.t.Helper()
	p.read(`(() => { const s = document.querySelector('#radar-probe .radar-scope'); s.focus({ preventScroll: true }); s.dispatchEvent(new KeyboardEvent('keydown', { key: ` + js(key) + `, bubbles: true })); return 'ok'; })()`)
}

// Groups follow the zoom (console-api.md, "Zoom and pan", Groups follow the zoom; G51): a full sector and a full centre
// draw a group each at 1x; zooming in gives their members room, so they are drawn as blips of their own, each at its
// own place and none overlapping another on the screen; fitting the radar gathers the same members into the same groups
// again. A member selected from its group's list stays selected through the split and the merge, its group's list
// closing when the group dissolves and showing again, with it pressed, when the group returns. With motion, no frame
// of the split or the merge has two discs overlap. It fails on the code before G51, whose groups were decided at 1x
// and stayed groups at any zoom.
func TestRadarGroupsSplitOnZoom(t *testing.T) {
	chromium(t)
	w := newWorld(t)
	c := w.signIn()
	cookie := &network.Cookie{Name: c.Name, Value: c.Value}
	for _, run := range []struct {
		name, size     string
		width, ring    int
		centre         int
		reduce, motion bool
	}{
		{"desk", "desk", 600, 100, 150, true, false},
		{"phone", "phone", 356, 70, 90, true, false},
		{"desk-motion", "desk", 600, 100, 150, false, true},
	} {
		t.Run(run.name, func(t *testing.T) {
			p := openProbe(t, w, cookie, run.size, "dark", run.reduce)
			p.prefix = "radar-zoom-groups-" + run.name
			p.read(probeScope(run.width, groupBlips(run.ring, run.centre)))
			p.waitFor(`(() => { const d = __discs(), g = __blipScope.groups(); return !!d && g.length === 2 && g.every((x) => x.x !== undefined); })()`)
			var before []drawnGroup
			p.decode(`__blipScope.groups().map((g) => ({ ID: g.id, X: g.x, Y: g.y, IDs: g.ids }))`, &before)
			var ring drawnGroup
			for _, g := range before {
				if g.ID == "group:alpha" {
					ring = g
				}
			}
			if len(ring.IDs) < 5 {
				t.Fatalf("want a group of the ring's sessions at 1x: %+v", before)
			}
			p.shoot("1x")
			// Pick a member from its group's list: it is selected, the list shows with it pressed.
			groupAt := `(__blipScope.groups().find((g) => g.id === 'group:alpha'))`
			x, y := probePoint(p, groupAt)
			if run.size == "phone" {
				p.tapAt(x, y)
			} else {
				p.clickAt(x, y)
			}
			member := ring.IDs[3]
			row := `#radar-probe .radar-group-item[data-blip="` + member + `"]`
			p.waitFor(`!!document.querySelector(` + js(row) + `)`)
			x, y = p.pointAt(row)
			if run.size == "phone" {
				p.tapAt(x, y)
			} else {
				p.clickAt(x, y)
			}
			selected := fmt.Sprintf(`(document.querySelector('#radar-probe .radar-scope').getAttribute('aria-activedescendant') === __blipData.blips.find((b) => b.id === %s).optionId)`, js(member))
			p.waitFor(selected + ` && document.querySelector(` + js(row) + `).getAttribute('aria-pressed') === 'true'`)
			if run.motion {
				// Record every frame's discs while the scope moves: none may overlap.
				p.read(`(() => { window.__zoomBad = []; window.__zoomFrames = 0; const tick = () => { const d = __discs(); if (d) { window.__zoomFrames++; const bad = __overlaps(d); if (bad.length) window.__zoomBad.push(bad[0]); } if (!window.__zoomStop) requestAnimationFrame(tick); }; requestAnimationFrame(tick); return 'ok'; })()`)
			}
			// Zoom in to 4x: every member of both groups has room and is drawn on its own.
			for range 4 {
				zoomKey(p, "+")
			}
			p.waitFor(`__blipScope.view().z === 4 && __blipScope.groups().length === 0`)
			p.waitFor(`(() => { const d = __discs(); return !!d && __overlaps(d).length === 0 && __blipData.blips.every((b) => __blipScope.position(b.id).group === ''); })()`)
			p.waitFor(selected + ` && document.querySelector('#radar-probe .radar-group').hidden`)
			p.shoot("4x")
			// Fit the radar: the same groups return with the same members, and the selected member's list shows again.
			zoomKey(p, "0")
			p.waitFor(`__blipScope.view().z === 1 && __blipScope.groups().length === 2`)
			var after []drawnGroup
			p.decode(`__blipScope.groups().map((g) => ({ ID: g.id, X: g.x, Y: g.y, IDs: g.ids }))`, &after)
			if mustJSON(groupMembers(after)) != mustJSON(groupMembers(before)) {
				t.Fatalf("fitting the radar gathers the same groups: before %v, after %v", groupMembers(before), groupMembers(after))
			}
			p.waitFor(selected + ` && !document.querySelector('#radar-probe .radar-group').hidden && document.querySelector(` + js(row) + `).getAttribute('aria-pressed') === 'true'`)
			p.waitFor(`(() => { const d = __discs(); return !!d && __overlaps(d).length === 0; })()`)
			if run.motion {
				var rec struct {
					Frames int
					Bad    []string
				}
				p.decode(`(() => { window.__zoomStop = true; return { Frames: window.__zoomFrames, Bad: window.__zoomBad }; })()`, &rec)
				if rec.Frames < 3 || len(rec.Bad) > 0 {
					t.Fatalf("frames of the split and the merge: %d recorded, overlaps %v", rec.Frames, rec.Bad)
				}
			}
			p.shoot("back-1x")
		})
	}
}

// groupMembers answers each group's members by its ID.
func groupMembers(gs []drawnGroup) map[string][]string {
	out := map[string][]string{}
	for _, g := range gs {
		out[g.ID] = g.IDs
	}
	return out
}
