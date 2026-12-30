//go:build browser

package browser

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/bkuberek/codeatc/internal/store"
)

// openSessionsRadar opens the Sessions page of a radar world in a browser of the given size, switches it to Radar and waits for
// the frame to lay out by the rule, with the banners the console holds in the page (not rendered while the radar shows).
func (w *world) openSessionsRadar(t *testing.T, path string, width, height int64) *terminalPage {
	t.Helper()
	cookie := w.signIn()
	p := (&terminalWorld{world: w}).openTerminalPage(t, path, "desk", "dark", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	p.resize(width, height)
	p.navigate(w.base + "/#/")
	p.waitFor(`document.querySelector('[data-view="radar"]')`)
	p.read(`String(__browserClick(document.querySelector('[data-view="radar"]')))`)
	p.waitFor(`document.querySelector('.radar-scope [role=option]') && document.fonts.status === 'loaded'`)
	p.read(`window.__banners = null; Promise.all([fetch('/v1/inbox?limit=1').then((r) => r.json()), fetch('/v1/approvals?state=pending').then((r) => r.json())])
        .then(([inbox, approvals]) => { window.__banners = (inbox.awaiting > 0 ? 1 : 0) + ((approvals.approvals || []).length > 0 ? 1 : 0); }); ''`)
	p.waitFor(`window.__banners !== null && document.querySelectorAll('.banner').length === window.__banners`)
	p.frames()
	p.waitFor(radarRuleHolds("sessions"))
	return p
}

// resize emulates a window of the size.
func (p *terminalPage) resize(width, height int64) {
	p.t.Helper()
	if err := chromedp.Do(p.ctx, chromedp.EmulateViewport(width, height)); err != nil {
		p.t.Fatal(err)
	}
}

// frames waits for two animation frames, so that what a task prompted for the next frame has run.
func (p *terminalPage) frames() {
	p.t.Helper()
	p.read(`window.__stageFrames = 0, requestAnimationFrame(() => requestAnimationFrame(() => { window.__stageFrames = 2; })), ''`)
	p.waitFor(`window.__stageFrames === 2`)
}

const (
	scopeSide = `document.querySelector('.radar-scope').getBoundingClientRect().width`
	barDock   = `['over', 'top', 'side'].find((k) => document.querySelector('.radar-frame').classList.contains('radar-dock-' + k))`
)

// number reads a number out of the page.
func (p *terminalPage) number(expr string) int {
	p.t.Helper()
	n, err := strconv.ParseFloat(p.read(`String(`+expr+`)`), 64)
	if err != nil {
		p.t.Fatal(err)
	}
	return int(n + 0.5)
}

// above puts a block of the height in the page above the radar (where a banner or a page head would be), before the banners'
// place so that the banners stay hidden (they hide only next to the radar), and answers it as removable: its ID says which.
func (p *terminalPage) above(id string, height int) {
	p.t.Helper()
	p.read(fmt.Sprintf(`(() => { const block = document.createElement('div'); block.id = %q; block.style.height = '%dpx';
        const above = document.querySelector('.session-notices') || document.querySelector('.session-list'); above.parentNode.insertBefore(block, above); return ''; })()`, id, height))
}

func (p *terminalPage) removeAbove(id string) {
	p.t.Helper()
	p.read(fmt.Sprintf(`document.getElementById(%q).remove(), ''`, id))
}

// The bar's place does not flap (console-api.md, "The bar"). At 2560x1300 on Sessions the corners need a square of about
// 1,080 px and the window leaves little more, so a banner above the radar (a 52 px block stands in) used to move the bar to a
// rail and back as it came and went. The bar leaves the corners when they no longer hold it and goes back only when they hold it
// with 64 px to spare: a banner appearing and going leaves the bar where it was, and a large change of room moves it.
func TestRadarBarKeepsItsPlace(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	p := w.openSessionsRadar(t, path, 2560, 1300)
	p.waitFor(`document.querySelector('.radar-dock-over')`)
	// T is the smallest square whose corners hold the bar clear; the window gives this one `spare` px more.
	const smallest = `(() => { const m = LabRadar.barModel(matchMedia('(pointer: coarse)').matches, LabRadar.READOUT.sessions.map((s) => s[1]), document.querySelectorAll('.radar-actions button').length);
        for (let s = LabRadar.BAR_OVER; s < 4000; s++) if (LabRadar.cornersHold(s, m)) return s; return 0; })()`
	const spare, banner = 16, 52
	need := p.number(smallest)
	open := p.number(scopeSide)
	if open < need+spare {
		t.Fatalf("the square is %d px and the corners need %d: the window leaves less than %d px to spare", open, need, spare)
	}
	atSquare := func(side int, dock string) {
		t.Helper()
		p.waitFor(fmt.Sprintf(`Math.abs(%s - %d) < 1.5`, scopeSide, side))
		p.waitFor(radarRuleHolds("sessions"))
		p.frames()
		if got := p.read(`String(` + barDock + `)`); got != dock {
			t.Fatalf("at a square of %d px the bar is %s, want %s", side, got, dock)
		}
		p.waitFor("(" + barClearOfCircle + ").length === 0")
	}
	atSquare(open, "over")
	// A block that leaves the corners 16 px of spare room: the bar is over them.
	if open > need+spare {
		p.above("stage-spacer", open-need-spare)
	}
	atSquare(need+spare, "over")
	// A banner takes 52 px: the corners no longer hold the bar, which leaves them. It goes: the bar stays on its rail, as
	// the corners take it back only on a square 64 px larger than they need. Again and again.
	for round := 0; round < 3; round++ {
		p.above("stage-banner", banner)
		atSquare(need+spare-banner, "side")
		p.removeAbove("stage-banner")
		atSquare(need+spare, "side")
	}
	// A real change of room moves it. 250 px of height give the corners their room; back at the first height the bar keeps
	// them (they still hold it); 300 px less takes them away.
	p.resize(2560, 1300+250)
	atSquare(need+spare+250, "over")
	p.resize(2560, 1300)
	atSquare(need+spare, "over")
	p.resize(2560, 1300-300)
	atSquare(need+spare-300, "side")
	if errs := p.errs(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

// The readout stays inside the model its place was decided from (console-api.md, "The bar"). Over the corners it is at most as
// wide as the model (the page's longest word at 6.5 px a character): a larger font than the stylesheet's, as a fallback font
// or a minimum font size gives, cuts the words with an ellipsis, and every count's title names its word whole, so the readout
// never reaches the circle.
func TestRadarReadoutStaysInItsModel(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	p := w.openSessionsRadar(t, path, 2560, 1300)
	p.waitFor(`document.querySelector('.radar-dock-over')`)
	const model = `(() => { const m = LabRadar.barModel(matchMedia('(pointer: coarse)').matches, LabRadar.READOUT.sessions.map((s) => s[1]), document.querySelectorAll('.radar-actions button').length); return m.readout.w; })()`
	width := p.number(model)
	inside := fmt.Sprintf(`(() => { const hud = document.querySelector('.radar-hud').getBoundingClientRect();
        return hud.width <= %d + 0.5 && [...document.querySelectorAll('.radar-hud-item:not([hidden])')].every((b) => b.getBoundingClientRect().right <= hud.right + 0.5); })()`, width)
	// At the stylesheet's size the readout fits the model and no word is cut.
	p.waitFor(inside)
	if got := p.read(`String([...document.querySelectorAll('.radar-hud-word')].some((e) => e.scrollWidth > e.clientWidth))`); got != "false" {
		t.Fatal("a word is cut at the stylesheet's size")
	}
	// A 28 px font (a minimum font size or a wide fallback font) makes the words wider than the model.
	p.read(`(() => { for (const e of document.querySelectorAll('.radar-hud-item, .radar-hud-n, .radar-hud-word')) e.style.setProperty('font-size', '28px', 'important'); return ''; })()`)
	p.waitFor(`[...document.querySelectorAll('.radar-hud-word')].some((e) => e.scrollWidth > e.clientWidth)`)
	p.waitFor(inside)
	p.waitFor("(" + barClearOfCircle + ").length === 0")
	if got := p.read(`String([...document.querySelectorAll('.radar-hud-item:not([hidden])')].every((b) => getComputedStyle(b.querySelector('.radar-hud-word')).textOverflow === 'ellipsis' && /^Spotlight the .+ ones$/.test(b.title)))`); got != "true" {
		t.Fatal("a count does not cut its word with an ellipsis and name it in its title")
	}
	// The readout's own box does not grow past the circle's clearance either: the corners still hold it as the model says.
	p.waitFor(radarRuleHolds("sessions"))
	if errs := p.errs(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

// Scrolling never moves the square (console-api.md, "Layout and panel", Measures). H is the room under the frame's top in the
// page, not in the window: the page overflows a little even in Beside, and a refit at the bottom of the page (any update, a
// resize) used to measure from the frame's top in the window, a taller square each time.
func TestRadarScrollKeepsTheSquare(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	p := w.openSessionsRadar(t, path, 1440, 900)
	first := p.number(scopeSide)
	// The page overflows, so that it can scroll to a place where the frame's top in the window is above its top in the page.
	p.waitFor(`document.documentElement.scrollHeight > innerHeight`)
	p.read(`window.scrollTo(0, document.documentElement.scrollHeight), ''`)
	p.waitFor(`scrollY > 0 && scrollY === document.documentElement.scrollHeight - innerHeight`)
	for i := 0; i < 3; i++ {
		// Any refit: a resize event runs the layout, as an update of the radar does.
		p.read(`dispatchEvent(new Event('resize')), ''`)
		p.frames()
		if got := p.number(scopeSide); got != first {
			t.Fatalf("a refit scrolled to the bottom of the page changed the square from %d to %d px (scrolled %s px)", first, got, p.read(`String(scrollY)`))
		}
	}
	p.waitFor(radarRuleHolds("sessions"))
	// Back at the top the square is the same.
	p.read(`window.scrollTo(0, 0), ''`)
	p.waitFor(`scrollY === 0`)
	p.read(`dispatchEvent(new Event('resize')), ''`)
	p.frames()
	if got := p.number(scopeSide); got != first {
		t.Fatalf("the square is %d px at the top of the page, was %d", got, first)
	}
	if errs := p.errs(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

// Escape ends a spotlight where the focus is on a count, and a count that goes hands its focus on (console-api.md, "The
// readout"). On the window-cover fallback of full screen, with a count pressed and the focus on it, Escape ends the spotlight
// and leaves full screen only on the next press; when the state of the focused count has no blip left, the focus moves to the
// first count left, or to the bar's first control when there is none.
func TestRadarCountsKeepTheKeyboard(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	waiting, err := w.st.ListSessions(t.Context(), store.SessionFilter{States: []string{store.StateWaitingForInput}, Live: true})
	if err != nil || len(waiting) != 1 {
		t.Fatalf("the waiting sessions = %v, %v", waiting, err)
	}
	setState := func(to string) {
		t.Helper()
		if _, _, err := w.st.SetSessionState(t.Context(), waiting[0].LaneID, store.StateChange{To: to, Source: "registry"}); err != nil {
			t.Fatal(err)
		}
	}
	p := w.openSessionsRadar(t, path, 1440, 900)
	const count = `document.querySelector('.radar-hud-item[data-tone=warn]')`
	const focused = `document.activeElement === ` + count
	press := func(key string) {
		t.Helper()
		if err := chromedp.Do(p.ctx, chromedp.KeyEvent(key)); err != nil {
			t.Fatal(err)
		}
	}

	// Full screen over the window (the fallback that iOS Safari takes), a count pressed with the keyboard.
	p.read(`document.querySelector('.radar-frame').requestFullscreen = undefined, ''`)
	p.enterRadarFullscreen(false)
	p.waitFor(`document.querySelector('.radar-max') && !document.fullscreenElement && document.documentElement.classList.contains('radar-maxed')`)
	p.waitFor(radarRuleHolds("sessions"))
	// Entering full screen put the focus on the scope, which selected its first session: Escape on the scope clears that.
	p.waitFor(`document.activeElement === document.querySelector('.radar-scope') && !!document.querySelector('.radar-scope').getAttribute('aria-activedescendant')`)
	press(kb.Escape)
	p.waitFor(`!document.querySelector('.radar-scope').getAttribute('aria-activedescendant') && !!document.querySelector('.radar-max')`)
	p.read(count + `.focus(), ''`)
	p.waitFor(focused)
	press(kb.Enter)
	p.waitFor(count + `.getAttribute('aria-pressed') === 'true' && document.querySelector('.radar-scope').dataset.spotlight === 'warn' && ` + focused)
	// The first Escape ends the spotlight; the frame stays full screen and the focus stays on the count.
	press(kb.Escape)
	p.waitFor(count + `.getAttribute('aria-pressed') === 'false' && document.querySelector('.radar-scope').dataset.spotlight === ''`)
	p.frames()
	if got := p.read(`String(!!document.querySelector('.radar-max') && ` + focused + `)`); got != "true" {
		t.Fatal("Escape on a pressed count left full screen or moved the focus, instead of ending the spotlight")
	}
	// The second leaves full screen.
	press(kb.Escape)
	p.waitFor(`!document.querySelector('.radar-max')`)
	p.waitFor(radarRuleHolds("sessions"))

	// The pressed count's state empties: the waiting session goes idle. The focus goes to the first count left.
	p.read(count + `.focus(), ''`)
	p.waitFor(focused)
	press(kb.Enter)
	p.waitFor(count + `.getAttribute('aria-pressed') === 'true'`)
	setState(store.StateIdle)
	p.waitFor(`!` + count + `|| ` + count + `.hidden`)
	p.waitFor(`document.activeElement === document.querySelector('.radar-hud-item:not([hidden])') && document.activeElement.classList.contains('radar-hud-item')`)
	p.waitFor(`document.querySelector('.radar-scope').dataset.spotlight === ''`)
	if got := p.read(`document.activeElement.dataset.tone`); got == "warn" || got == "" {
		t.Fatalf("the focus went to the count %q", got)
	}

	// No count is left: every session is filtered away. The focus goes to the bar's first control.
	p.read(`document.querySelector('.radar-hud-item:not([hidden])').focus(), ''`)
	p.waitFor(`document.activeElement.classList.contains('radar-hud-item')`)
	p.read(`(() => { const q = document.querySelector('input[type=search][aria-label=Search]'); q.value = 'no such session'; q.dispatchEvent(new Event('input', {bubbles: true})); return ''; })()`)
	p.waitFor(`document.querySelectorAll('.radar-hud-item:not([hidden])').length === 0`)
	p.waitFor(`document.activeElement === document.querySelector('.radar-actions button') && document.activeElement.classList.contains('radar-toolbar-toggle')`)
	p.read(`(() => { const q = document.querySelector('input[type=search][aria-label=Search]'); q.value = ''; q.dispatchEvent(new Event('input', {bubbles: true})); return ''; })()`)
	p.waitFor(`document.querySelectorAll('.radar-hud-item:not([hidden])').length > 0`)
	if errs := p.errs(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

// Radar, List, Radar on the Work page keeps one set of the filters (work.md, "Filters"): the radar moves the page's filter
// controls into its options, and gives them back, or drops them, when the view changes, so that no round trip leaves a copy of
// them, or a second element with the same ID, behind.
func TestRadarWorkModesKeepOneSetOfFilters(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	w.labd(t.Context())
	cookie := w.signIn()
	p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, "desk", "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	p.navigate(w.base + "/#/projects/" + w.project.ID + "/work")
	p.waitFor(`document.querySelector('[data-mode="radar"]') && document.querySelector('.work-filters')`)
	// copies says how many filter sets and ready-only checkboxes the page holds, where each is, and whether every ID is unique.
	const copies = `(() => { const ids = [...document.querySelectorAll('[id]')].map((e) => e.id), where = (e) => e.closest('.radar-toolbar-controls') ? 'options' : e.closest('.work-body') ? 'page' : 'elsewhere';
        return JSON.stringify({filters: [...document.querySelectorAll('.work-filters')].map(where), ready: [...document.querySelectorAll('#work-ready-only')].map(where), unique: new Set(ids).size === ids.length}); })()`
	view := func(mode, where string) {
		t.Helper()
		p.read(fmt.Sprintf(`String(__browserClick(document.querySelector('[data-mode=%q]')))`, mode))
		if mode == "radar" {
			p.waitFor(`document.querySelector('.work-as-radar') && document.querySelector('.radar-scope [role=option]')`)
		} else {
			p.waitFor(`!document.querySelector('.work-as-radar') && !document.querySelector('.radar-scope')`)
		}
		p.frames()
		want := fmt.Sprintf(`{"filters":[%q],"ready":[%q],"unique":true}`, where, where)
		if got := p.read(copies); got != want {
			t.Fatalf("in %s view the page holds %s, want %s", mode, got, want)
		}
	}
	view("list", "page")
	for round := 0; round < 3; round++ {
		view("radar", "options")
		view("list", "page")
	}
	// A filter set in one view is the one in the next: the copy that comes back is the page's own.
	view("radar", "options")
	p.read(`(() => { const c = document.querySelector('#work-ready-only'); c.checked = true; c.dispatchEvent(new Event('change', {bubbles: true})); return ''; })()`)
	p.waitFor(`document.querySelector('#work-ready-only').checked`)
	view("list", "page")
	p.waitFor(`document.querySelector('#work-ready-only').checked`)
	view("radar", "options")
	p.waitFor(`document.querySelector('#work-ready-only').checked`)
	if errs := p.errs(); len(errs) > 0 {
		t.Fatal(errs)
	}
}
