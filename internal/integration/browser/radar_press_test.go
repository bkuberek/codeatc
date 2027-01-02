//go:build browser

package browser

import (
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// pressAcross holds the mouse down on the element, runs the script that redraws the page, waits for two animation frames
// (the radar lays out again by the next one) and lets the mouse go. A page without a radar has no square to compare. The browser drops the click of a press whose element,
// or an ancestor or a child of it, is taken out of the page and put back in between.
func (p *terminalPage) pressAcross(selector, redraw string) {
	p.t.Helper()
	x, y := p.pointAt(selector)
	p.read(`(() => { window.__touched = 0; window.__watch = new MutationObserver((records) => { window.__touched += records.length; });
        window.__watch.observe(document.body, {childList: true, subtree: true}); window.__frames = 0; return ''; })()`)
	p.do(chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x, y),
		chromedp.MouseEvent(input.DispatchMouseEventTypeMousePressed, x, y, chromedp.ButtonLeft, chromedp.ClickCount(1)))
	// The redraw leaves the radar's square as it was, in the same task: what it gives up until the next frame would show.
	p.read(`(() => { const square = () => { const s = document.querySelector('.radar-scope'); return s ? s.getBoundingClientRect().width : 0; }; const before = square();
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
	pages := []struct{ name, url, toggle, redraw, redrawn, attention, attentionRedraw string }{
		// A filter that changes re-reads the controls and the radar.
		{"work", w.base + "/#/projects/" + w.project.ID + "/work", `[data-mode=radar]`,
			`(() => { const c = document.querySelector('#work-ready-only'); c.checked = true; c.dispatchEvent(new Event('change', {bubbles: true})); return ''; })()`,
			`document.querySelector('#work-ready-only').checked`,
			// The blocked item's row in Needs attention, across a change of the state filter that leaves it listed: it is first before and after, so
			// neither replaced nor moved, and the click selects its blip.
			`.radar-attention-item[data-blip="B2-sqlite"]`,
			workFilterJS("state", "blocked")},
		{"sessions", w.base + "/#/", `[data-view=radar]`,
			`(() => { const c = [...document.querySelectorAll('.filter-row .toggle input')].find((i) => i.parentNode.textContent.includes('nested')); c.checked = true; c.dispatchEvent(new Event('change', {bubbles: true})); return ''; })()`,
			`[...document.querySelectorAll('.filter-row .toggle input')].find((i) => i.parentNode.textContent.includes('nested')).checked`,
			// The Inbox row of Needs attention, across the same redraw: the click follows its link.
			`.radar-attention-owner[data-owner=inbox]`, ``},
	}
	for _, page := range pages {
		for _, button := range []string{"full-screen", "filters", "attention"} {
			t.Run(page.name+"-"+button, func(t *testing.T) {
				if button == "attention" && page.name == "sessions" {
					// The Inbox row needs a message that waits for the owner: a request of a session, as an ask through labd would store it,
					// with the setting that puts a request's message in the Inbox on.
					if _, err := w.st.ChangeSettings(t.Context(), map[string]any{store.SettingApprovalsInInbox: true}, "owner", nil); err != nil {
						t.Fatal(err)
					}
					sessions, err := w.st.ListSessions(t.Context(), store.SessionFilter{})
					if err != nil || len(sessions) == 0 {
						t.Fatalf("the sessions = %v, %v", sessions, err)
					}
					if _, err := w.st.CreateRequest(t.Context(), store.NewRequest{ID: w.st.NewID(), AskerLaneID: sessions[0].LaneID, AskerGeneration: sessions[0].Generation,
						Kind: protocol.RequestApproval, Question: "Does the example look right?", Options: []string{"Yes", "No"}, ExpiresAt: w.st.Now().Add(time.Hour).UnixMilli()}); err != nil {
						t.Fatal(err)
					}
				}
				p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, "desk", "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.navigate(page.url)
				p.waitFor(`document.querySelector('` + page.toggle + `')`)
				p.read(`__browserClick(document.querySelector('` + page.toggle + `')); 'ok'`)
				p.waitFor(`document.querySelector('.radar-scope [role=option]') && document.fonts.status === 'loaded'`)
				switch button {
				case "attention":
					p.waitFor(`document.querySelector('` + page.attention + `')`)
					p.read(`window.__row = document.querySelector('` + page.attention + `'), window.__first = window.__row === document.querySelector('.radar-attention').firstElementChild, ''`)
					if page.name == "work" {
						p.pressAcross(page.attention, page.attentionRedraw)
						p.waitFor(workFilterIsJS("state", "blocked") + ` && document.querySelectorAll('.radar-scope [role=option]').length === 1`)
						p.waitFor(`(() => { const row = document.querySelector('` + page.attention + `'), o = document.getElementById(document.querySelector('.radar-scope').getAttribute('aria-activedescendant') || 'none');
							return row === window.__row && window.__first && row === document.querySelector('.radar-attention').firstElementChild && !!o && o.textContent.startsWith('B2-sqlite') && row.getAttribute('aria-pressed') === 'true'; })()`)
					} else {
						p.pressAcross(page.attention, page.redraw)
						p.waitFor(`location.hash.indexOf('#/inbox') === 0`)
					}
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
