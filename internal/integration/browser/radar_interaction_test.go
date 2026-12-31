//go:build browser

package browser

import (
	"fmt"
	"testing"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// installInteraction gives the page a scope of its own over the page, as wide as the window, with the command of the
// Sessions radar stubbed: window.__calls records the conversations it opens and the sessions chosen. Its argument is
// the storage key; window.__mk(id, sector, r, state) makes a blip, window.__secs are the sectors, and
// window.__probe.stop() takes it away.
const installInteraction = `((key) => {
  localStorage.removeItem(key);
  const host = document.createElement('div'); host.id = 'radar-interaction-probe';
  host.style.cssText = 'position:absolute;top:0;left:0;width:100%;z-index:20;background:#070b14';
  document.body.appendChild(host);
  window.__calls = { conv: [], toggles: [] };
  const s = LabRadar.scope({ label: 'Interaction fixture', toolbar: { storageKey: key }, itemGroups: [['working', 'Working'], ['idle', 'Idle']], command: {
    conversation(b) { __calls.conv.push(b.id); return { node: document.createElement('div'), start() {}, stop() {} }; },
    onToggle(id) { __calls.toggles.push(id); }, onMessage() {}, isChoosing() { return false; } } });
  host.appendChild(s.node);
  s.attached();
  window.__mk = (id, sector, r, state) => ({ id, sector, r, tone: state === 'idle' ? 'idle' : 'ok', state, label: id, text: id, markLabels: ['Claude Code · ' + state],
    card() { const d = document.createElement('div'); d.innerHTML = '<div class="rc-name"></div><p>title</p><p>note</p><dl><dt>Machine</dt><dd>alpha</dd></dl>'; d.firstChild.textContent = id; return d; } });
  window.__secs = ['alpha', 'beta', 'gamma', 'delta', 'epsilon', 'zeta', 'eta', 'theta'].map((name, i) => ({ key: 's' + i, name }));
  window.__probe = { scope: s, stop() { s.stop(); host.remove(); } };
  return 'ok';
})`

// pinnedJS is the handle of the pinned blip: the text of the scope's active option, or empty with none.
const pinnedJS = `(() => { const id = document.querySelector('#radar-interaction-probe .radar-scope').getAttribute('aria-activedescendant'); const o = id && document.getElementById(id); return o ? o.textContent.split(',')[0] : ''; })()`

// showItems opens the probe's panel if the layout hid it, and its Items.
const showItems = `(() => { const r = document.querySelector('#radar-interaction-probe');
  const b = r.querySelector('.radar-panel-toggle'); if (b.getAttribute('aria-expanded') !== 'true') b.click();
  r.querySelector('.radar-items').open = true; return ''; })()`

// The radar's pointer, keyboard and memory across its updates (console-api.md, "The radar"), at a desk's and a phone's
// size. Each case is one of the Q4 hunt's radar findings: a group's list goes when its group dissolves; a row chosen with
// Shift is not pinned by the next update that moves it; a mouse resting on a row of a one-column panel moves nothing, so the
// click lands on that row; an Escape the radar used leaves the broadcast composer and its text; building the radar stores
// no panel choice; and a Shift-press that ends off its row leaves the keyboard selecting rows.
func TestRadarInteraction(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	live := w.seedRadar()
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		open := func(t *testing.T) *terminalPage {
			p := (&terminalWorld{world: w}).openTerminalPage(t, path, size, "dark", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			p.prefix = "radar-interaction-" + size
			p.navigate(w.base + "/#/")
			p.waitFor(`typeof LabRadar !== 'undefined' && document.querySelector('.session-list') && document.fonts.status === 'loaded'`)
			return p
		}
		done := func(t *testing.T, p *terminalPage) {
			t.Helper()
			if errs := p.errs(); len(errs) > 0 {
				t.Fatal(errs)
			}
		}

		// Q4 #9: a group's list that shows closes when its group dissolves.
		t.Run(size+"-group-dissolves", func(t *testing.T) {
			p := open(t)
			p.read(installInteraction + `('x107-group')`)
			p.read(`(() => { window.__crowd = []; for (let i = 0; i < 160; i++) __crowd.push(__mk('a' + String(i).padStart(3, '0'), 's0', 0.9, 'working'));
			  window.__rest = ['b1', 'b2', 'b3'].map((id) => __mk(id, 's1', 0.5, 'working'));
			  __probe.scope.update(__crowd.concat(__rest), __secs, 'c', {}); return ''; })()`)
			p.waitFor(`__probe.scope.groups().length > 0 && __probe.scope.groups()[0].x !== undefined`)
			p.read(`document.querySelector('#radar-interaction-probe .radar-scope canvas').scrollIntoView({block: 'center'}), ''`)
			var at struct{ X, Y float64 }
			p.decode(`(() => { const g = __probe.scope.groups()[0], r = document.querySelector('#radar-interaction-probe .radar-scope canvas').getBoundingClientRect(); return { x: r.left + g.x, y: r.top + g.y }; })()`, &at)
			p.moveTo(at.X, at.Y)
			p.clickAt(at.X, at.Y)
			p.waitFor(`!document.querySelector('#radar-interaction-probe .radar-group').hidden && document.querySelectorAll('#radar-interaction-probe .radar-group-item').length > 1`)
			p.shoot("group-open")
			// The crowd thins out: the group dissolves, and its list goes with it.
			p.read(`__probe.scope.update(__crowd.slice(0, 3).concat(__rest), __secs, 'c', {}), ''`)
			p.waitFor(`__probe.scope.groups().length === 0`)
			if got := p.read(`String(document.querySelector('#radar-interaction-probe .radar-group').hidden)`); got != "true" {
				t.Errorf("the list of a dissolved group still shows: %s rows, head %q", p.read(`String(document.querySelectorAll('#radar-interaction-probe .radar-group-item').length)`),
					p.read(`document.querySelector('#radar-interaction-probe .radar-group-head').textContent`))
			}
			p.shoot("group-dissolved")
			p.read(`__probe.stop(), ''`)
			done(t, p)
		})

		// Q4 #10: a row chosen with Shift is not pinned by an update that moves its row.
		t.Run(size+"-shift-row-not-pinned", func(t *testing.T) {
			p := open(t)
			p.read(installInteraction + `('x107-rowpin')`)
			p.read(`__probe.scope.update([__mk('P', 's0', 0.3, 'working'), __mk('A', 's0', 0.6, 'working'), __mk('B', 's0', 0.8, 'working')], __secs, 'c', {}), ''`)
			p.read(showItems)
			p.waitFor(`document.querySelectorAll('#radar-interaction-probe .radar-item').length === 3`)
			p.read(`document.querySelector('#radar-interaction-probe .radar-item[data-blip="P"]').click(), ''`)
			p.waitFor(pinnedJS + ` === 'P'`)
			x, y := p.pointAt(`#radar-interaction-probe .radar-item[data-blip="A"]`)
			p.clickAt(x, y, chromedp.ModifierShift)
			p.waitFor(`__calls.toggles.join() === 'A'`)
			if got := p.read(pinnedJS); got != "P" {
				t.Fatalf("a Shift-click on A's row pinned %q, want P still", got)
			}
			// The pointer leaves; A goes idle, and its row moves to Idle with the focus on it.
			p.moveTo(1, 1)
			p.read(`(__calls.conv = [], __probe.scope.update([__mk('P', 's0', 0.3, 'working'), __mk('A', 's0', 0.6, 'idle'), __mk('B', 's0', 0.8, 'working')], __secs, 'c', {}), '')`)
			p.waitFor(`!!document.querySelector('#radar-interaction-probe [data-state=idle] .radar-item[data-blip="A"]')`)
			if got := p.read(pinnedJS + ` + ' ' + JSON.stringify(__calls.conv)`); got != "P []" {
				t.Errorf("after an update that moved A's row the pin and the conversations opened are %s, want P []", got)
			}
			p.read(`__probe.stop(), ''`)
			done(t, p)
		})

		// Q4 #11: in a one-column panel a mouse resting on a row moves nothing, and the click pins the row it lands on.
		t.Run(size+"-hover-row-click", func(t *testing.T) {
			p := open(t)
			p.read(installInteraction + `('x107-hover')`)
			p.read(`__probe.scope.update(['s1', 's2', 's3', 's4', 's5', 's6'].map((id, i) => __mk(id, 's0', 0.2 + i * 0.12, 'working')), __secs, 'c', {}), ''`)
			p.read(showItems)
			p.waitFor(`document.querySelectorAll('#radar-interaction-probe .radar-item').length === 6`)
			if p.read(`String(document.querySelector('#radar-interaction-probe .radar-panel').classList.contains('radar-panel-wide'))`) != "false" {
				t.Fatal("the probe's panel has two columns; this case needs one")
			}
			target := p.read(`[...document.querySelectorAll('#radar-interaction-probe .radar-item')].pop().dataset.blip`)
			sel := `#radar-interaction-probe .radar-item[data-blip="` + target + `"]`
			x, y := p.pointAt(sel)
			p.moveTo(x, y)
			// The pointerover has run when the row shows the pointer over it.
			p.waitFor(`!!document.querySelector('#radar-interaction-probe .radar-item:hover')`)
			if got := p.read(pinnedJS); got != "" {
				t.Errorf("a mouse resting on %s's row selected %q", target, got)
			}
			p.clickAt(x, y)
			p.waitFor(pinnedJS + ` !== ''`)
			if got := p.read(pinnedJS); got != target {
				t.Errorf("a click where %s's row was pinned %q", target, got)
			}
			p.shoot("hover-click")
			p.read(`__probe.stop(), ''`)
			done(t, p)
		})

		// Q4 #27: building the radar stores no panel choice; the owner's Details press does.
		t.Run(size+"-panel-default-not-stored", func(t *testing.T) {
			p := open(t)
			// The radar's own toggle handlers run before the ones added here, in the task that follows the build.
			p.read(`(() => { localStorage.removeItem('x107-panel');
			  const host = document.createElement('div'); host.style.cssText = 'position:absolute;top:0;width:0px'; document.body.appendChild(host);
			  const s = LabRadar.scope({ label: 'Panel fixture', toolbar: { storageKey: 'x107-panel' } }); host.appendChild(s.node); s.attached();
			  window.__toggled = 0; s.node.querySelectorAll('.radar-reading, .radar-items').forEach((d) => d.addEventListener('toggle', () => { __toggled++; }));
			  window.__panelProbe = { s, host }; return ''; })()`)
			p.waitFor(`__toggled === 2`)
			if got := p.read(`String('panel' in JSON.parse(localStorage.getItem('x107-panel') || '{}'))`); got != "false" {
				t.Errorf("building the radar stored the panel: %s", p.read(`localStorage.getItem('x107-panel')`))
			}
			// The frame gets its width and its layout's default; that is still no choice.
			p.read(`(__panelProbe.host.style.width = '900px', __panelProbe.s.attached(), '')`)
			if got := p.read(`String('panel' in JSON.parse(localStorage.getItem('x107-panel') || '{}'))`); got != "false" {
				t.Errorf("the first fit stored the panel: %s", p.read(`localStorage.getItem('x107-panel')`))
			}
			// The owner's press is.
			was := p.read(`__panelProbe.s.node.querySelector('.radar-panel-toggle').getAttribute('aria-expanded')`)
			p.read(`(__panelProbe.s.node.querySelector('.radar-panel-toggle').click(), '')`)
			want := fmt.Sprint(was != "true")
			if got := p.read(`String(JSON.parse(localStorage.getItem('x107-panel') || '{}').panel)`); got != want {
				t.Errorf("after the owner's Details press the stored panel is %s, want %s", got, want)
			}
			p.read(`(__panelProbe.s.stop(), __panelProbe.host.remove(), '')`)
			done(t, p)
		})

		// Q4 #28: a Shift-press that ends off its row leaves focus selecting rows.
		t.Run(size+"-aborted-press", func(t *testing.T) {
			p := open(t)
			p.read(installInteraction + `('x107-press')`)
			p.read(`__probe.scope.update(['s1', 's2', 's3', 's4', 's5', 's6'].map((id, i) => __mk(id, 's0', 0.2 + i * 0.12, 'working')), __secs, 'c', {}), ''`)
			p.read(showItems)
			p.waitFor(`document.querySelectorAll('#radar-interaction-probe .radar-item').length === 6`)
			// The last row is pinned first, so that the pointer resting on a row selects nothing.
			p.read(`document.querySelectorAll('#radar-interaction-probe .radar-item')[5].click(), ''`)
			p.waitFor(pinnedJS + ` === document.querySelectorAll('#radar-interaction-probe .radar-item')[5].dataset.blip`)
			third := p.read(`document.querySelectorAll('#radar-interaction-probe .radar-item')[2].dataset.blip`)
			x, y := p.pointAt(`#radar-interaction-probe .radar-item[data-blip="` + third + `"]`)
			p.do(chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x, y, chromedp.ButtonModifiers(chromedp.ModifierShift)),
				chromedp.MouseEvent(input.DispatchMouseEventTypeMousePressed, x, y, chromedp.ButtonLeft, chromedp.ClickCount(1), chromedp.ButtonModifiers(chromedp.ModifierShift)),
				chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, 1, 1, chromedp.ButtonModifiers(chromedp.ModifierShift), func(e *input.DispatchMouseEventParams) { e.Buttons = 1 }),
				chromedp.MouseEvent(input.DispatchMouseEventTypeMouseReleased, 1, 1, chromedp.ButtonLeft, chromedp.ClickCount(1), chromedp.ButtonModifiers(chromedp.ModifierShift)))
			if got := p.read(`__calls.toggles.join()`); got != "" {
				t.Fatalf("a press released off the row chose %q", got)
			}
			// The keyboard again: the focus on the second row, then Tab to the next.
			first := p.read(`document.querySelectorAll('#radar-interaction-probe .radar-item')[1].dataset.blip`)
			p.read(`document.querySelectorAll('#radar-interaction-probe .radar-item')[1].focus(), ''`)
			if got := p.read(pinnedJS); got != first {
				t.Errorf("focusing the second row %s after the aborted press pinned %q", first, got)
			}
			p.keys(kb.Tab)
			p.waitFor(`document.activeElement.matches('#radar-interaction-probe .radar-item')`)
			if got, want := p.read(pinnedJS), p.read(`document.activeElement.dataset.blip`); got != want {
				t.Errorf("Tab to the row of %s pinned %q", want, got)
			}
			p.read(`__probe.stop(), ''`)
			done(t, p)
		})

		// Q4 #18: an Escape the radar used leaves the broadcast composer open with its text; the next one closes it.
		t.Run(size+"-escape-keeps-composer", func(t *testing.T) {
			p := open(t)
			p.waitFor(`document.querySelector('.view-toggle [data-view=list][aria-pressed=true]') && document.querySelector('.session-rows')`)
			p.read(`__browserClick(document.querySelector('.view-toggle [data-view=radar]')), ''`)
			p.waitFor(fmt.Sprintf(`document.querySelectorAll('.radar-scope [role=option]').length === %d`, live))
			p.read(`__browserClick(document.querySelector('.radar-message-toggle')), ''`)
			p.waitFor(`!!document.querySelector('.radar-composer .bc-text')`)
			p.read(`(() => { const t = document.querySelector('.radar-composer .bc-text'); t.value = 'Stand by for the release.'; t.dispatchEvent(new Event('input', {bubbles: true})); return ''; })()`)
			p.read(`document.querySelector('.radar-scope').focus({preventScroll: true}), ''`)
			p.keys(kb.ArrowRight)
			p.waitFor(`document.querySelector('.radar-scope').hasAttribute('aria-activedescendant')`)
			p.keys(kb.Escape)
			p.waitFor(`!document.querySelector('.radar-scope').hasAttribute('aria-activedescendant')`)
			if got := p.read(`(document.querySelector('.radar-composer .bc-text') || {}).value || ''`); got != "Stand by for the release." {
				t.Errorf("the Escape that cleared the selection left the composer's text %q", got)
			}
			p.shoot("escape-composer")
			// Nothing on the radar is left to clear: Escape closes the composer.
			p.keys(kb.Escape)
			p.waitFor(`!document.querySelector('.radar-composer .bc-text')`)
			done(t, p)
		})
	}
}
