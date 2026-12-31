//go:build browser

package browser

import (
	"fmt"
	"testing"
)

// tapTarget measures a row of Items where it stands: the point 4 px above the middle of its bottom edge, and whether that
// point lies on the row. It also starts a record of the row the next click lands on (window.__tapClick).
const tapTarget = `((sel) => { const el = document.querySelector(sel); if (!el) return {x: 0, y: 0, ok: false};
  window.__tapClick = null;
  if (!window.__tapClickHooked) {
    window.__tapClickHooked = true;
    document.addEventListener('click', (e) => { const row = e.target.closest && e.target.closest('.radar-item');
      if (window.__tapClick === null) window.__tapClick = row ? row.getAttribute('data-blip') : e.target.tagName.toLowerCase() + '.' + e.target.className; }, true);
  }
  const b = el.getBoundingClientRect(), x = b.x + b.width / 2, y = b.bottom - 4, hit = document.elementFromPoint(x, y);
  return {x: x, y: y, ok: b.height > 8 && y > 0 && y < innerHeight && !!hit && el.contains(hit)}; })`

// tapRowTyping focuses a text field of the panel, shrinks the window as a phone's keyboard does, and taps the lower part
// of the row of a session in Items without leaving the field first. It checks that the tap's click landed on that row.
func (r *commandRun) tapRowTyping(field, key string, keyboard int64) {
	r.t.Helper()
	p := r.p
	p.waitFor(`document.querySelector(` + js(field) + `) && !document.querySelector(` + js(field) + `).disabled`)
	r.focusField(field)
	r.emulate(keyboard)
	p.waitFor(fmt.Sprintf(`innerHeight === %d && document.activeElement === document.querySelector(%s)`, keyboard, js(field)))
	p.frames()
	// The row is measured once it has stopped moving, with the field still focused.
	p.pointAt(r.item(key))
	var at struct {
		X, Y float64
		OK   bool
	}
	p.decode(tapTarget+`(`+js(r.item(key))+`)`, &at)
	if !at.OK {
		r.t.Fatalf("the lower part of the row of %s is not under the point %+v", key, at)
	}
	p.tapAt(at.X, at.Y)
	p.waitFor(`window.__tapClick !== null`)
	if got := p.read(`window.__tapClick`); got != r.lane(key) {
		r.t.Errorf("a tap at %.0f,%.0f on the row of %s while typing in %s clicked %s, want the row %s", at.X, at.Y, key, field, got, r.lane(key))
	}
}

// A tap on a row of Items while a text field of the panel has the focus lands on the row under the finger (console-api.md,
// "The radar", "Typing on a phone"). The field takes the focus and the window shrinks as a phone's keyboard shrinks it;
// the tap lands on the lower part of a row, without leaving the field first. The tap takes the focus from the field before
// its click lands, and the frame keeps the layout it held until the click has landed, so the click lands on the row the
// finger touched and pins that row and no other, three times on rows of different groups. A phone upright at 360x640
// shrunk to 360x340 and one on its side at 1040x420 shrunk to 1040x200.
func TestRadarTapWhileTypingLandsOnTheRow(t *testing.T) {
	path := chromium(t)
	for _, k := range []struct {
		c        commandCase
		keyboard int64 // the window's height while the keyboard is up
	}{
		{commandCase{name: "tap-typing-phone-360x640", size: "phone", scheme: "light", mode: "normal", width: 360, height: 640, mobile: true}, 340},
		{commandCase{name: "tap-typing-side-1040x420", size: "landscape", scheme: "dark", mode: "normal", width: 1040, height: 420, mobile: true}, 200},
	} {
		t.Run(k.c.name, func(t *testing.T) {
			r := startCommandRun(t, path, newCommandWorld(t), k.c)
			p := r.p
			r.openRadar()
			r.pin("coordinator")
			for _, key := range []string{"reviewer", "workerB", "workerA"} {
				r.conversationSettled()
				r.tapRowTyping(".conv-text", key, k.keyboard)
				lane := r.lane(key)
				p.waitFor(`document.activeElement !== document.querySelector('.conv-text') && document.querySelectorAll('.radar-item[aria-pressed=true]').length === 1`)
				if got := p.read(`JSON.stringify([...document.querySelectorAll('.radar-item[aria-pressed=true]')].map((n) => n.getAttribute('data-blip')))`); got != mustJSON([]string{lane}) {
					t.Errorf("a tap on the row of %s while typing pinned %s, want [%s]", key, got, lane)
				}
				if got := p.read(`document.querySelector('.radar-scope').getAttribute('aria-activedescendant') === __blips.find((b) => b.id === ` + js(lane) + `).optionId ? 'yes' : 'no'`); got != "yes" {
					t.Errorf("a tap on the row of %s while typing left the scope on another session", key)
				}
				// The keyboard closes.
				r.emulate(k.c.height)
				p.waitFor(fmt.Sprintf(`innerHeight === %d`, k.c.height))
			}
			if errs := p.errs(); len(errs) > 0 {
				t.Fatal(errs)
			}
		})
	}
}
