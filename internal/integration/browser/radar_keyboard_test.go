//go:build browser

package browser

import (
	"fmt"
	"testing"

	"github.com/chromedp/chromedp"
)

// frameHold reads what a keyboard must leave as it was: the page's scroll, the top bar's place and position, whether the
// frame is immersive, how many times the page scrolled for the frame (window.__frameScrolls) and the panel's tail.
const frameHold = `(() => {
 const top = document.querySelector('.topbar'), f = document.querySelector('.radar-frame');
 return {scrollY: Math.round(scrollY), barTop: Math.round(top.getBoundingClientRect().top), barPosition: getComputedStyle(top).position,
   immersive: f.classList.contains('radar-immersive'), frameScrolls: window.__frameScrolls, tail: f.style.getPropertyValue('--radar-panel-tail'),
   focused: document.activeElement === document.querySelector('.conv-text')};
})()`

type frameHoldState struct {
	ScrollY, BarTop, FrameScrolls int
	BarPosition, Tail             string
	Immersive, Focused            bool
}

// A keyboard never makes the radar's frame immersive or ends it (console-api.md, "Size and full screen", "Typing on a
// phone"): with a text field of the panel focused, a window shrunk the way an on-screen keyboard shrinks it keeps the frame's
// immersive state, the page's scroll and the top bar as they were, and the page does not scroll for the frame. A desk window
// of 1024x768 shrunk to 1024x400 and a phone upright at 360x640 shrunk to 360x340 stay as they are, not immersive; a phone on
// its side at 1040x420 shrunk to 1040x200 stays immersive without scrolling again. When the keyboard closes and the field
// loses the focus, the frame lays out by the rule again.
func TestRadarKeyboardKeepsTheFrame(t *testing.T) {
	path := chromium(t)
	for _, k := range []struct {
		c         commandCase
		keyboard  int64 // the window's height while the keyboard is up
		immersive bool
	}{
		{commandCase{name: "keyboard-desk-1024x768", size: "desk", scheme: "light", mode: "normal", width: 1024, height: 768}, 400, false},
		{commandCase{name: "keyboard-phone-360x640", size: "phone", scheme: "light", mode: "normal", width: 360, height: 640, mobile: true}, 340, false},
		{commandCase{name: "keyboard-side-1040x420", size: "landscape", scheme: "dark", mode: "normal", width: 1040, height: 420, mobile: true}, 200, true},
	} {
		t.Run(k.c.name, func(t *testing.T) {
			r := startCommandRun(t, path, newCommandWorld(t), k.c)
			p := r.p
			r.openRadar()
			p.waitFor(radarRuleHolds("sessions"))
			r.pin("coordinator")
			r.conversationSettled()
			p.waitFor(`document.querySelector('.conv-text') && !document.querySelector('.conv-text').disabled`)
			r.focusField(".conv-text")
			// Every scroll of the page for the frame from now on is counted.
			p.read(`(() => { if (!window.__frameScrollsHooked) { const into = Element.prototype.scrollIntoView;
				Element.prototype.scrollIntoView = function (...args) { if (this.classList && this.classList.contains('radar-frame')) window.__frameScrolls++; return into.apply(this, args); };
				window.__frameScrollsHooked = true; } window.__frameScrolls = 0; return ''; })()`)
			afterFrames := func() {
				t.Helper()
				if got, err := chromedp.Run(p.ctx, chromedp.Evaluate[bool](`new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => requestAnimationFrame(() => resolve(true)))))`, chromedp.EvalAwaitPromise)); err != nil || !got {
					t.Fatal(err)
				}
			}
			afterFrames()
			var before frameHoldState
			p.decode(frameHold, &before)
			if before.Immersive != k.immersive || !before.Focused {
				t.Fatalf("before the keyboard: %+v", before)
			}
			// The keyboard: the window is shorter at the same width, and the frame has laid out for it.
			r.emulate(k.keyboard)
			p.waitFor(fmt.Sprintf(`innerHeight === %d`, k.keyboard))
			afterFrames()
			var typing frameHoldState
			p.decode(frameHold, &typing)
			if typing != before {
				t.Errorf("the keyboard changed the page from %+v to %+v", before, typing)
			}
			p.read(`window.__frameScrolls = 0, ''`)
			// The keyboard closes and the field loses the focus: the frame lays out by the rule, in the state it had.
			r.emulate(k.c.height)
			p.waitFor(fmt.Sprintf(`innerHeight === %d`, k.c.height))
			p.read(`document.activeElement.blur(), ''`)
			p.waitFor(radarRuleHolds("sessions"))
			afterFrames()
			var after frameHoldState
			p.decode(frameHold, &after)
			if after.Immersive != k.immersive || after.FrameScrolls != 0 || after.ScrollY != before.ScrollY || after.BarPosition != before.BarPosition {
				t.Errorf("after the keyboard: %+v, before it %+v", after, before)
			}
			if errs := p.errs(); len(errs) > 0 {
				t.Fatal(errs)
			}
		})
	}
}
