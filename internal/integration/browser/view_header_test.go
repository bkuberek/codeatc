//go:build browser

package browser

import (
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

func TestViewTogglesInPageHeaders(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	w.labd(t.Context())
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "g16-" + size + "-" + scheme
				for _, page := range []string{"sessions", "work"} {
					url, attribute := w.base+"/#/", "data-view"
					if page == "work" {
						url = w.base + "/#/projects/" + w.project.ID + "/work"
						attribute = "data-mode"
					}
					p.navigate(url)
					p.waitFor(`document.querySelector('.page-head .view-toggle [` + attribute + `="radar"]')`)
					p.waitFor(`(() => {const h=document.querySelector('.page-head'),g=h.querySelector('.view-toggle'),a=h.querySelector('.page-head-actions');return !!g.closest('[role=group]') && a.contains(g) && !document.querySelector('.session-list .session-view-controls') && !document.querySelector('.work-head [data-mode]');})()`)
					if size == "phone" && page == "work" {
						p.waitFor(`(() => {const h=document.querySelector('.page-head h1').getBoundingClientRect(),g=document.querySelector('.page-head .view-toggle').getBoundingClientRect();return h.width>40 && h.height>10 && Math.abs((h.top+h.bottom-g.top-g.bottom)/2)<8 && document.documentElement.scrollWidth<=innerWidth;})()`)
					}
					// On a phone the Sessions page leaves its title to the top bar: the heading stays for screen readers, visually hidden,
					// and the toggles sit at the row's right.
					if size == "phone" && page == "sessions" {
						p.waitFor(`(() => {const h=document.querySelector('.page-head h1'),r=h.getBoundingClientRect(),g=document.querySelector('.page-head .page-head-actions').getBoundingClientRect(),bar=document.querySelector('.bar-title');return h.textContent==='Sessions' && r.width<=1 && r.height<=1 && bar.textContent==='Sessions' && bar.getBoundingClientRect().width>40 && Math.abs(g.right-document.querySelector('.page-head').getBoundingClientRect().right)<1 && document.documentElement.scrollWidth<=innerWidth;})()`)
					}
					p.shoot(page + "-header")
					p.read(`window.__headerButton=document.querySelector('.page-head [` + attribute + `="radar"]');__headerButton.focus(); 'ok'`)
					if err := chromedp.Do(p.ctx, chromedp.KeyEvent(kb.Enter)); err != nil {
						t.Fatal(err)
					}
					p.waitFor(`document.querySelector('.radar-scope') && document.querySelector('.page-head [` + attribute + `="radar"]').getAttribute('aria-pressed')==='true' && document.activeElement===__headerButton`)
					p.shoot(page + "-radar-header")
					if page == "work" {
						p.read(`window.__focusedScope=document.querySelector('.radar-scope');__focusedScope.focus();const filter=document.querySelector('.work-filters [aria-label="Any state"]');filter.value='in_review';filter.dispatchEvent(new Event('change')); 'ok'`)
						if got := p.read(`String(document.activeElement===__focusedScope)`); got != "true" {
							t.Fatal("radar loses keyboard focus when Work redraws")
						}
						p.read(`(()=>{const filter=document.querySelector('.work-filters [aria-label="Any state"]');filter.value='';filter.dispatchEvent(new Event('change'));return 'ok';})()`)
					}

					p.navigate(url)
					p.waitFor(`document.querySelector('.radar-scope') && document.querySelector('.page-head [` + attribute + `="radar"][aria-pressed="true"]')`)
					p.read(`String(__browserClick(document.querySelector('.page-head [` + attribute + `="list"]')))`)
					p.waitFor(`document.querySelector('.page-head [` + attribute + `="list"][aria-pressed="true"]') && !document.querySelector('.session-list.as-radar') && !document.querySelector('.work-as-radar')`)
					if page == "work" {
						p.read(`String(__browserClick(document.querySelector('.page-head [data-mode="board"]')))`)
						p.waitFor(`document.querySelector('.page-head [data-mode="board"][aria-pressed="true"]') && document.querySelector('.work-board')`)
					}
					if size == "phone" {
						if err := chromedp.Do(p.ctx, chromedp.EmulateViewport(320, 700, chromedp.EmulateMobile, chromedp.EmulateScale(2))); err != nil {
							t.Fatal(err)
						}
						p.waitFor(`document.documentElement.scrollWidth<=innerWidth && [...document.querySelectorAll('.page-head .seg-btn')].every(b=>b.getBoundingClientRect().width>=38 && b.getBoundingClientRect().height>=38)`)
						p.shoot(page + "-narrow-header")
						if err := chromedp.Do(p.ctx, chromedp.EmulateViewport(390, 844, chromedp.EmulateMobile, chromedp.EmulateScale(2))); err != nil {
							t.Fatal(err)
						}
					}
				}
				if errors := p.errs(); len(errors) > 0 {
					t.Fatal(errors)
				}
			})
		}
	}
}
