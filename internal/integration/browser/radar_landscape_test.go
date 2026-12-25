//go:build browser

package browser

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

func TestRadarPhoneLandscape(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	w.labd(t.Context())
	cookie := w.signIn()
	for _, frame := range []struct{ width, height int64 }{{844, 390}, {915, 412}, {1040, 480}, {1280, 590}} {
		for _, scheme := range []string{"light", "dark"} {
			for _, fallback := range []bool{false, true} {
				t.Run(fmt.Sprintf("%dx%d-%s-fallback-%t", frame.width, frame.height, scheme, fallback), func(t *testing.T) {
					p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, "phone", scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
					t.Cleanup(func() {
						if !t.Failed() {
							return
						}
						ctx, cancel := context.WithTimeout(p.ctx, 2*time.Second)
						defer cancel()
						state, err := chromedp.Run(ctx, chromedp.Evaluate[string](`JSON.stringify({url: location.href, title: document.title, text: document.body?.innerText.slice(0, 2000)})`))
						t.Logf("page after failure: %s (%v); JavaScript errors: %v", state, err, p.errs())
						p.shoot("failure")
					})
					if err := chromedp.Do(p.ctx, chromedp.EmulateViewport(frame.width, frame.height, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3))); err != nil {
						t.Fatal(err)
					}
					p.prefix = fmt.Sprintf("landscape-%dx%d-%s-fallback-%t", frame.width, frame.height, scheme, fallback)
					for _, page := range []string{"sessions", "work"} {
						url, toggle := w.base+"/#/", `[data-view=radar]`
						if page == "work" {
							url = w.base + "/#/projects/" + w.project.ID + "/work"
							toggle = `[data-mode=radar]`
						}
						p.navigate(url)
						p.waitFor(`document.querySelector('` + toggle + `')`)
						p.read(`document.querySelector('` + toggle + `').click(); 'ok'`)
						p.waitFor(`document.querySelector('.radar-scope [role=option]') && document.fonts.status==='loaded'`)
						p.read(`window.__landscapeRim=null; (()=>{const arc=CanvasRenderingContext2D.prototype.arc; CanvasRenderingContext2D.prototype.arc=function(x,y,r,...rest){if(x===y && x>100 && r>100 && (!window.__landscapeRim || r>window.__landscapeRim.r))window.__landscapeRim={x,y,r};return arc.call(this,x,y,r,...rest);};})(); 'ok'`)
						if fallback {
							p.read(`document.querySelector('.radar-frame').requestFullscreen=undefined; 'ok'`)
						}
						p.read(`window.__landscapeRim=null; 'ok'`)
						// This test measures layout after viewport changes. Activate the
						// control itself so a relayout between mouse press and release
						// cannot turn its coordinate click into a click on the canvas.
						if _, err := chromedp.Run(p.ctx, chromedp.Evaluate[any](`document.querySelector('.radar-full').click()`, func(p *runtime.EvaluateParams) {
							gesture := true
							p.UserGesture = &gesture
						})); err != nil {
							t.Fatal(err)
						}
						p.waitFor(`document.querySelector('.radar-max')`)
						if fallback {
							p.waitFor(`!document.fullscreenElement && document.documentElement.classList.contains('radar-maxed')`)
						} else {
							p.waitFor(`document.fullscreenElement===document.querySelector('.radar-max')`)
						}
						for _, details := range []bool{false, true} {
							p.read(fmt.Sprintf(`(()=>{const b=document.querySelector('.radar-panel-toggle');if(b.getAttribute('aria-expanded')!==%q)b.click();document.querySelector('.radar-scope').focus();return 'ok';})()`, fmt.Sprint(details)))
							p.waitFor(fmt.Sprintf(`document.querySelector('.radar-panel').hidden===%t`, !details))
							p.waitFor(controlsOnScope)
							p.waitFor(`(() => {const rim=window.__landscapeRim,s=document.querySelector('.radar-scope').getBoundingClientRect(),c=document.querySelector('.radar-actions').getBoundingClientRect();if(!rim)return false;const x=s.left+rim.x,y=s.top+rim.y,dx=Math.max(c.left-x,0,x-c.right),dy=Math.max(c.top-y,0,y-c.bottom);return Math.hypot(dx,dy)-rim.r>=8;})()`)
							p.waitFor(`(() => {
        const f=document.querySelector('.radar-frame'),s=document.querySelector('.radar-scope').getBoundingClientRect(),css=getComputedStyle(f);
        const top=parseFloat(css.paddingTop),bottom=parseFloat(css.paddingBottom),left=parseFloat(css.paddingLeft);
        return Math.abs(s.height-(innerHeight-top-bottom))<2 && Math.abs(s.width-s.height)<2 && Math.abs(s.top-top)<2 && Math.abs(s.left-left)<2;
       })()`)
							p.waitFor(`document.querySelector('.radar-beside') && matchMedia('(pointer: coarse)').matches && devicePixelRatio===3`)
							if details {
								p.waitFor(`(() => {
         const s=document.querySelector('.radar-scope').getBoundingClientRect(),panel=document.querySelector('.radar-panel'),p=panel.getBoundingClientRect();
         return Math.abs(p.left-s.right-16)<2 && Math.abs(p.right-innerWidth)<2 && Math.abs(p.height-s.height)<2 && getComputedStyle(panel).fontSize==='12px' && getComputedStyle(panel.querySelector('.radar-caption')).fontSize==='12px';
        })()`)
							}
							p.shoot(fmt.Sprintf("%s-details-%t", page, details))
						}
						// A narrower remaining width uses a drawer without reducing the height-sized scope.
						if err := chromedp.Do(p.ctx, chromedp.EmulateViewport(650, 390, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3))); err != nil {
							t.Fatal(err)
						}
						p.waitFor(`document.querySelector('.radar-drawer') && document.querySelector('.radar-scope').getBoundingClientRect().height===390`)
						// Inject nonzero resolved safe-area padding; headless Chromium has no physical notch.
						p.read(`document.querySelector('.radar-frame').style.padding='8px 24px 12px 20px'; dispatchEvent(new Event('resize')); 'ok'`)
						p.waitFor(`(() => {const r=document.querySelector('.radar-scope').getBoundingClientRect();return r.left===20 && r.top===8 && r.height===370;})()`)
						p.waitFor(controlsOnScope)
						p.read(`document.querySelector('.radar-frame').style.padding=''; document.querySelector('.radar-full').click(); 'ok'`)
						p.waitFor(`!document.querySelector('.radar-max')`)
						if err := chromedp.Do(p.ctx, chromedp.EmulateViewport(frame.width, frame.height, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3))); err != nil {
							t.Fatal(err)
						}
					}
					if errs := p.errs(); len(errs) > 0 {
						t.Fatal(errs)
					}
				})
			}
		}
	}
}
