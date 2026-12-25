//go:build browser

package browser

import (
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// The expanded controls reserve their own row, including when a narrow or short frame uses a drawer.
const toolbarClearOfCaption = `(() => {
 const toolbar=document.querySelector('.radar-toolbar-controls'), panel=document.querySelector('.radar-panel'), caption=document.querySelector('.radar-caption');
 if(!toolbar || toolbar.hidden || panel.hidden) return false;
 const a=toolbar.getBoundingClientRect(),b=caption.getBoundingClientRect(),scope=document.querySelector('.radar-scope').getBoundingClientRect();
 return a.width>0 && a.height>0 && b.height>0 && a.left>=0 && a.right<=innerWidth &&
   scope.top>=a.bottom && (a.bottom<=b.top || b.bottom<=a.top || a.right<=b.left || b.right<=a.left);
})()`

func TestRadarToolbarDoesNotCoverCaption(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	w.labd(t.Context())
	cookie := w.signIn()
	for _, run := range []struct {
		name          string
		width, height int64
		mobile        bool
	}{
		{"desk", 1440, 1000, false}, {"phone-below", 390, 1300, true}, {"phone-drawer", 390, 650, true}, {"desk-drawer", 900, 600, false}, {"short", 756, 210, false},
	} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(run.name+"-"+scheme, func(t *testing.T) {
				size := "desk"
				if run.mobile {
					size = "phone"
				}
				p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				viewport := chromedp.EmulateViewport(run.width, run.height)
				if run.mobile {
					viewport = chromedp.EmulateViewport(run.width, run.height, chromedp.EmulateMobile, chromedp.EmulateScale(2))
				}
				if err := chromedp.Do(p.ctx, viewport); err != nil {
					t.Fatal(err)
				}
				p.prefix = "radar-toolbar-" + run.name + "-" + scheme
				for _, page := range []string{"sessions", "work"} {
					url, mode := w.base+"/#/", `[data-view="radar"]`
					if page == "work" {
						url = w.base + "/#/projects/" + w.project.ID + "/work"
						mode = `[data-mode="radar"]`
					}
					p.navigate(url)
					p.waitFor(`document.querySelector('` + mode + `')`)
					p.read(`String(document.querySelector('` + mode + `').click())`)
					p.waitFor(`document.querySelector('.radar-scope [role=option]')`)
					for _, full := range []bool{false, true} {
						state := "normal"
						if full {
							state = "full"
							p.read(`String(document.querySelector('.radar-full').click())`)
							p.waitFor(`document.querySelector('.radar-max')`)
						}
						p.read(`(()=>{const panel=document.querySelector('.radar-panel-toggle');if(panel.getAttribute('aria-expanded')==='false')panel.click();
       const toolbar=document.querySelector('.radar-toolbar-toggle');if(toolbar.getAttribute('aria-expanded')==='false')toolbar.click();
       document.querySelector('.radar-panel').scrollTop=0;return 'ok';})()`)
						p.waitFor(toolbarClearOfCaption)
						p.shoot(page + "-" + state)
						// Closing controls returns the reserved height, and reopening still leaves the caption clear.
						p.read(`String(document.querySelector('.radar-toolbar-toggle').click())`)
						p.waitFor(`document.querySelector('.radar-toolbar-controls').hidden`)
						p.read(`String(document.querySelector('.radar-toolbar-toggle').click())`)
						p.waitFor(toolbarClearOfCaption)
					}
					p.read(`String(document.querySelector('.radar-full').click())`)
					p.waitFor(`!document.querySelector('.radar-max')`)
				}
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}
