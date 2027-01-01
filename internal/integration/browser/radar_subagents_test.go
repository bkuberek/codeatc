//go:build browser

package browser

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// moonProbe counts the moons the scope draws round a blip: the fills of a moon's size within reach of its place.
const moonProbe = `window.__moonsOf = (id) => { const p = __blipAt(id), b = __blipData.blips.find((x) => x.id === id); if (!p || !b) return -1;
  const orbit = LabRadar.blipReach(b, false) - LabRadar.MOON_SIZE - 0.5;
  return __frame.fills.filter((f) => Math.abs(f.r - LabRadar.MOON_SIZE) < 0.01 && Math.abs(Math.hypot(f.x - p.x, f.y - p.y) - orbit) < 0.5).length; };
window.__allMoons = () => __frame.fills.filter((f) => Math.abs(f.r - LabRadar.MOON_SIZE) < 0.01).length; ''`

// Subagents on the radar (console-api.md, "Display controls", "A blip", "The card"; session-discovery.md, "Subagents"):
// on by default (G43): each active subagent is a moon round its session; off, which the page remembers, the scope
// draws no moon and the card lists no subagent; on again, the discs still keep apart (a nested session's satellite
// orbits outside the moons), and the pinned session's card lists its subagents, active first; the owner's choice, on or
// off, outlives a reload.
func TestRadarSubagents(t *testing.T) {
	path := chromium(t)
	w := newBlipWorld(t)
	ctx, st := t.Context(), w.st
	now := st.Now()
	subagents := func(key string, list []protocol.Subagent) {
		t.Helper()
		raw, err := json.Marshal(list)
		if err != nil {
			t.Fatal(err)
		}
		n := len(list)
		if _, err := st.UpdateSession(ctx, w.lanes[key].LaneID, store.SessionUpdate{SubagentList: raw, Subagents: &n}); err != nil {
			t.Fatal(err)
		}
	}
	before := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	subagents("workerA", []protocol.Subagent{
		{ID: "a2", Type: "general-purpose", Task: "Read the discovery spec", StartedAt: before(90 * time.Second), LastActivityAt: before(5 * time.Second), Active: true},
		{ID: "a1", Type: "Explore", Task: "Find the radar tests", StartedAt: before(3 * time.Minute), LastActivityAt: before(10 * time.Second), Active: true},
		{ID: "a3", Type: "Plan", Task: "Outline the change", StartedAt: before(8 * time.Minute), LastActivityAt: before(4 * time.Minute)},
	})
	subagents("coordinator", []protocol.Subagent{{ID: "c1", Type: "Explore", Task: "Survey the board", StartedAt: before(time.Minute), LastActivityAt: before(time.Second), Active: true}})
	lane := func(key string) string { return w.lanes[key].LaneID }
	for _, c := range []struct{ size, scheme string }{{"desk", "dark"}, {"phone", "light"}} {
		t.Run(c.size+"-"+c.scheme, func(t *testing.T) {
			p := w.openBlips(t, path, c.size, c.scheme)
			p.prefix = "radar-subagents-" + c.size + "-" + c.scheme
			p.read(moonProbe)
			button := `document.querySelector('[data-display="subagents"]')`
			// On by default, with nothing stored: the moons are drawn.
			p.waitFor(button + ` && ` + button + `.getAttribute('aria-pressed') === 'true' && ` + button + `.textContent === 'Subagents'`)
			p.waitFor(fmt.Sprintf(`__moonsOf(%s) === 2 && __allMoons() === 3`, js(lane("workerA"))))
			p.shoot("default")

			toggle := func(on bool) {
				p.read(`String(__browserClick(document.querySelector('.radar-toolbar-toggle')))`)
				p.waitFor(`!document.querySelector('.radar-toolbar-controls').hidden`)
				p.read(`String(__browserClick(` + button + `))`)
				p.waitFor(fmt.Sprintf(button+`.getAttribute('aria-pressed') === '%t' && Object.keys(localStorage).some((k) => /-radar$/.test(k) && JSON.parse(localStorage.getItem(k)).subagents === %t)`, on, on))
				p.read(`String(__browserClick(document.querySelector('.radar-toolbar-toggle')))`)
				p.waitFor(`document.querySelector('.radar-toolbar-controls').hidden`)
			}
			// Off: no moon, and the pinned worker's card lists no subagent.
			toggle(false)
			p.read(fmt.Sprintf(`String(__browserClick(document.querySelector('.radar-item[data-blip=%s]')))`, js(lane("workerA"))))
			p.waitFor(`document.querySelector('.radar-card:not(.hidden) .rc-name')`)
			p.waitFor(`__allMoons() === 0 && !document.querySelector('.radar-card .rc-subagents')`)
			p.shoot("off")
			toggle(true)
			// On: a moon per active subagent, round its own session; the done one draws none.
			p.waitFor(fmt.Sprintf(`__moonsOf(%s) === 2 && __allMoons() === 3`, js(lane("workerA"))))
			p.waitFor(fmt.Sprintf(`__moonsOf(%s) === 1`, js(lane("coordinator"))))
			// The discs keep apart with the moons, and the nested session still orbits its parent as a satellite.
			p.waitFor(`(() => { const d = __discs(); return d && __overlaps(d).length === 0; })()`)
			p.waitFor(fmt.Sprintf(`window.__shapeOf(%s) === 'satellite'`, js(lane("nested"))))
			p.waitFor(fmt.Sprintf(`(() => { const s = __blipAt(%s), q = __blipAt(%s); const b = __blipData.blips.find((x) => x.id === %s);
			  return s && q && Math.hypot(s.x - q.x, s.y - q.y) >= LabRadar.blipReach(b, false) + 4; })()`, js(lane("nested")), js(lane("workerA")), js(lane("workerA"))))
			// The card lists the three, active first, read only.
			p.waitFor(`(() => { const rows = [...document.querySelectorAll('.radar-card .rc-subagents li')];
			  return rows.length === 3 && document.querySelector('.radar-card .rc-subagents h3').textContent === 'Subagents2 active' &&
			    rows[0].classList.contains('active') && rows[0].querySelector('.rc-subagent-type').textContent === 'general-purpose' &&
			    rows[0].querySelector('.rc-subagent-task').textContent === 'Read the discovery spec' && /^running \d+[sm]$/.test(rows[0].querySelector('.rc-subagent-time').textContent) &&
			    rows[1].querySelector('.rc-subagent-type').textContent === 'Explore' && /^running \d+m$/.test(rows[1].querySelector('.rc-subagent-time').textContent) &&
			    rows[2].classList.contains('done') && rows[2].querySelector('.rc-subagent-time').textContent === 'done' &&
			    !document.querySelector('.radar-card .rc-subagents button, .radar-card .rc-subagents a'); })()`)
			p.shoot("on")

			// The choice is remembered: the page opened again still has it on.
			p.read(`window.__beforeReload = true, setTimeout(() => location.reload(), 0), ''`)
			p.waitFor(`!window.__beforeReload && typeof LabRadar !== 'undefined' && ` + button + ` && ` + button + `.getAttribute('aria-pressed') === 'true'`)
			p.waitFor(`document.querySelector('.radar-scope')`)
			p.read(blipProbe)
			p.read(moonProbe)
			toggle(false)
			p.waitFor(`window.__frame && window.__frame.fills.length > 0 && __allMoons() === 0`)
			// Off is the owner's choice, and outlives a reload though the default is on.
			p.read(`window.__beforeReload = true, setTimeout(() => location.reload(), 0), ''`)
			p.waitFor(`!window.__beforeReload && typeof LabRadar !== 'undefined' && ` + button + ` && ` + button + `.getAttribute('aria-pressed') === 'false'`)
			p.waitFor(`document.querySelector('.radar-scope')`)
			p.read(blipProbe)
			p.read(moonProbe)
			// With reduced motion the scope draws once, maybe before the probe; pinning the worker draws a frame.
			p.waitFor(fmt.Sprintf(`document.querySelector('.radar-item[data-blip=%s]')`, js(lane("workerA"))))
			p.read(fmt.Sprintf(`String(__browserClick(document.querySelector('.radar-item[data-blip=%s]')))`, js(lane("workerA"))))
			p.waitFor(`document.querySelector('.radar-card:not(.hidden) .rc-name') && !document.querySelector('.radar-card .rc-subagents')`)
			p.waitFor(`window.__frame && window.__frame.fills.length > 0 && __allMoons() === 0`)
		})
	}
}
