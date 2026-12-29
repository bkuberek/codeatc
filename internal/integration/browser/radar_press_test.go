//go:build browser

package browser

import (
	"strings"
	"testing"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// pressAcross holds the mouse down on the element, runs the script that redraws the page, waits for two animation frames
// (the radar lays out again by the next one) and lets the mouse go. The browser drops the click of a press whose element,
// or an ancestor or a child of it, is taken out of the page and put back in between.
func (p *terminalPage) pressAcross(selector, redraw string) {
	p.t.Helper()
	x, y := p.pointAt(selector)
	p.read(`(() => { window.__touched = 0; window.__watch = new MutationObserver((records) => { window.__touched += records.length; });
        window.__watch.observe(document.body, {childList: true, subtree: true}); window.__frames = 0; return ''; })()`)
	p.do(chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x, y),
		chromedp.MouseEvent(input.DispatchMouseEventTypeMousePressed, x, y, chromedp.ButtonLeft, chromedp.ClickCount(1)))
	// The redraw leaves the radar's square as it was, in the same task: what it gives up until the next frame would show.
	p.read(`(() => { const square = () => document.querySelector('.radar-scope').getBoundingClientRect().width; const before = square();
        ` + redraw + `; window.__squares = [before, square()]; return ''; })()`)
	p.read(`requestAnimationFrame(() => requestAnimationFrame(() => { window.__frames = 2; })), ''`)
	p.waitFor(`window.__frames === 2`)
	if touched := p.read(`window.__watch.disconnect(), String(window.__touched)`); touched == "0" {
		p.t.Fatalf("the redraw of %s changed nothing in the page", selector)
	}
	if got := p.read(`String(window.__squares[0] === window.__squares[1]) + ' ' + window.__squares`); !strings.HasPrefix(got, "true ") {
		p.t.Errorf("the redraw changed the radar's square (before, after): %s", got)
	}
	p.do(chromedp.MouseEvent(input.DispatchMouseEventTypeMouseReleased, x, y, chromedp.ButtonLeft, chromedp.ClickCount(1)))
}

// A press that a redraw of the page falls into still clicks (console-api.md, "Tests of the UI"). The Work page redraws on
// each snapshot, filter change and closed sheet, the Sessions page on each read and filter change, and each redraw gives
// the radar its filter controls and count again: the radar stays in the page, and its buttons keep their icons and badges.
func TestARadarPressSurvivesARedraw(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	w.labd(t.Context())
	cookie := w.signIn()
	pages := []struct{ name, url, toggle, redraw, redrawn string }{
		// A filter that changes re-reads the controls and the radar.
		{"work", w.base + "/#/projects/" + w.project.ID + "/work", `[data-mode=radar]`,
			`(() => { const c = document.querySelector('#work-ready-only'); c.checked = true; c.dispatchEvent(new Event('change', {bubbles: true})); return ''; })()`,
			`document.querySelector('#work-ready-only').checked`},
		{"sessions", w.base + "/#/", `[data-view=radar]`,
			`(() => { const c = [...document.querySelectorAll('.filter-row .toggle input')].find((i) => i.parentNode.textContent.includes('nested')); c.checked = true; c.dispatchEvent(new Event('change', {bubbles: true})); return ''; })()`,
			`[...document.querySelectorAll('.filter-row .toggle input')].find((i) => i.parentNode.textContent.includes('nested')).checked`},
	}
	for _, page := range pages {
		for _, button := range []string{"full-screen", "filters"} {
			t.Run(page.name+"-"+button, func(t *testing.T) {
				p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, "desk", "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.navigate(page.url)
				p.waitFor(`document.querySelector('` + page.toggle + `')`)
				p.read(`__browserClick(document.querySelector('` + page.toggle + `')); 'ok'`)
				p.waitFor(`document.querySelector('.radar-scope [role=option]') && document.fonts.status === 'loaded'`)
				switch button {
				case "full-screen":
					p.pressAcross(".radar-full", page.redraw)
					p.waitFor(page.redrawn)
					p.waitFor(radarFullscreenStarted)
				case "filters":
					// No filter is on: the badge is there, hidden, and the redraw gives it its count where it is.
					p.waitFor(`(() => { const n = document.querySelector('.radar-toolbar-toggle .radar-filter-count'); return !!n && n.hidden && getComputedStyle(n).display === 'none'; })()`)
					p.read(`window.__expanded = document.querySelector('.radar-toolbar-toggle').getAttribute('aria-expanded'), ''`)
					p.pressAcross(".radar-toolbar-toggle", page.redraw)
					p.waitFor(page.redrawn)
					// The press toggled the options, and the badge shows the count.
					p.waitFor(`(() => { const b = document.querySelector('.radar-toolbar-toggle'), n = b.querySelector('.radar-filter-count');
            return b.getAttribute('aria-expanded') === String(window.__expanded !== 'true') && !!n && !n.hidden && n.textContent === '1' && !!b.querySelector('svg'); })()`)
				}
			})
		}
	}
}
