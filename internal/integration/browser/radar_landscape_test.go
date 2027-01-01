//go:build browser

package browser

import (
	"fmt"
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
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
						p.read(`__browserClick(document.querySelector('` + toggle + `')); 'ok'`)
						p.waitFor(`document.querySelector('.radar-scope [role=option]') && document.fonts.status==='loaded'`)
						p.read(`window.__landscapeRim=null; (()=>{const arc=CanvasRenderingContext2D.prototype.arc; CanvasRenderingContext2D.prototype.arc=function(x,y,r,...rest){if(x===y && x>100 && r>100 && rest[1]-rest[0]>=6.28 && (!window.__landscapeRim || r>window.__landscapeRim.r))window.__landscapeRim={x,y,r};return arc.call(this,x,y,r,...rest);};})(); 'ok'`)
						if fallback {
							p.read(`document.querySelector('.radar-frame').requestFullscreen=undefined; 'ok'`)
						}
						p.read(`window.__landscapeRim=null; 'ok'`)
						p.enterRadarFullscreen(false)
						p.waitFor(`document.querySelector('.radar-max')`)
						if fallback {
							p.waitFor(`!document.fullscreenElement && document.documentElement.classList.contains('radar-maxed')`)
						} else {
							p.waitFor(`document.fullscreenElement===document.querySelector('.radar-max')`)
						}
						for _, details := range []bool{false, true} {
							p.read(fmt.Sprintf(`(()=>{const b=document.querySelector('.radar-panel-toggle');if(b.getAttribute('aria-expanded')!==%q)__browserClick(b);document.querySelector('.radar-scope').focus();return 'ok';})()`, fmt.Sprint(details)))
							p.waitFor(fmt.Sprintf(`document.querySelector('.radar-panel').hidden===%t`, !details))
							p.waitFor(radarRuleHolds(page))
							// The frame is Beside, with the bar a rail of 48 px a column at the safe left edge, wholly outside the square (two
							// columns where the rule gives them, which radarRule checks); the square is the full available height from the safe
							// top edge and starts at the rail's right edge, with Details shown or hidden.
							p.waitFor(`(() => {
        const f=document.querySelector('.radar-frame'),s=document.querySelector('.radar-scope').getBoundingClientRect(),b=document.querySelector('.radar-bar').getBoundingClientRect(),css=getComputedStyle(f);
        const top=parseFloat(css.paddingTop),bottom=parseFloat(css.paddingBottom),left=parseFloat(css.paddingLeft),rail=f.classList.contains('radar-rail-split')?96:48;
        return f.classList.contains('radar-dock-side') && Math.abs(b.width-rail)<1 && Math.abs(b.left-left)<1 && Math.abs(b.height-s.height)<2 && b.right<=s.left+0.5 &&
          Math.abs(s.height-(innerHeight-top-bottom))<2 && Math.abs(s.width-s.height)<2 && Math.abs(s.top-top)<2 && Math.abs(s.left-(left+rail))<2;
       })()`)
							// The circle is half the square's side less 26 px (20 px under 420 px), whatever the bar does.
							p.waitFor(`(() => {const rim=window.__landscapeRim,s=document.querySelector('.radar-scope').getBoundingClientRect();return !!rim && Math.abs(rim.r-(s.width/2-(s.width<420?20:26)))<0.5;})()`)
							p.waitFor(`document.querySelector('.radar-beside') && matchMedia('(pointer: coarse)').matches && devicePixelRatio===3`)
							if details {
								p.waitFor(`(() => {
         const s=document.querySelector('.radar-scope').getBoundingClientRect(),panel=document.querySelector('.radar-panel'),p=panel.getBoundingClientRect();
         return Math.abs(p.left-s.right-16)<2 && Math.abs(p.right-innerWidth)<2 && Math.abs(p.height-s.height)<2 && getComputedStyle(panel).fontSize==='12px' && getComputedStyle(panel.querySelector('.radar-panel-title')).fontSize==='15px';
        })()`)
							}
							p.shoot(fmt.Sprintf("%s-details-%t", page, details))
						}
						// A narrower remaining width is a Drawer, whose square keeps the 390 px height.
						if err := chromedp.Do(p.ctx, chromedp.EmulateViewport(650, 390, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3))); err != nil {
							t.Fatal(err)
						}
						p.waitFor(`document.querySelector('.radar-drawer') && document.querySelector('.radar-scope').getBoundingClientRect().height===390`)
						// Inject nonzero resolved safe-area padding (top 8, right 24, bottom 12, left 20); headless Chromium has no physical
						// notch. The drawer's rail has two columns, which take nothing from its square: the square starts 116 px from the
						// left (the inset and the rail) and 8 px from the top, and is 370 px tall.
						p.read(`document.querySelector('.radar-frame').style.padding='8px 24px 12px 20px'; dispatchEvent(new Event('resize')); 'ok'`)
						p.waitFor(`(() => {const r=document.querySelector('.radar-scope').getBoundingClientRect();return r.left===116 && r.top===8 && r.height===370 && !!document.querySelector('.radar-rail-split');})()`)
						p.waitFor(radarRuleHolds(page))
						p.read(`document.querySelector('.radar-frame').style.padding=''; __browserClick(document.querySelector('.radar-full')); 'ok'`)
						p.waitFor(`!document.querySelector('.radar-max')`)
						if err := chromedp.Do(p.ctx, chromedp.EmulateViewport(frame.width, frame.height, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3))); err != nil {
							t.Fatal(err)
						}
						p.settleAfterFullscreen(frame.width, frame.height)
						if page == "work" && frame.width == 844 && scheme == "light" && !fallback {
							p.enterRadarFullscreen(true)
							p.waitFor(`document.fullscreenElement===document.querySelector('.radar-max')`)
							p.read(`__browserClick(document.querySelector('.radar-full')); 'ok'`)
							p.waitFor(`!document.querySelector('.radar-max') && !document.fullscreenElement`)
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

// radarFullscreenStarted says that the radar's full screen has started. lift() replaces the frame with a placeholder
// before requestFullscreen settles, so the frame under <body> counts as started too: a late success cannot be toggled off.
const radarFullscreenStarted = `!!document.querySelector('.radar-max') || document.querySelector('.radar-frame')?.parentElement === document.body || !!document.fullscreenElement`

// enterRadarFullscreen preserves browser hit testing and transient user activation. It presses once: the page must be
// settled before the call, and a press that does not start full screen fails the test.
// View/font readiness alone does not settle the radar's animation-frame resize.
func (p *terminalPage) enterRadarFullscreen(keyboard bool) {
	p.t.Helper()
	if p.read(`String(`+radarFullscreenStarted+`)`) == "true" {
		return
	}
	p.read(`String(window.__fullscreenProbe = {})`)
	p.waitFor(`(() => {
  const state = window.__fullscreenProbe, b = document.querySelector('.radar-full');
  if (!b || b.disabled) { state.box = null; return false; }
  const r = b.getBoundingClientRect(), box = [r.x, r.y, r.width, r.height];
  const x = r.x+r.width/2, y = r.y+r.height/2, hit = document.elementFromPoint(x,y);
  const same = state.button === b && state.box && box.every((v,i) => v === state.box[i]);
  state.button = b; state.box = box; state.stable = same ? state.stable+1 : 0;
  state.point = {X:x,Y:y};
  return state.stable >= 2 && r.width > 0 && r.height > 0 && hit && b.contains(hit);
 })()`)
	point, err := chromedp.Run(p.ctx, evaluate[struct{ X, Y float64 }](`window.__fullscreenProbe.point`))
	if err != nil {
		p.t.Fatal(err)
	}
	if keyboard {
		err = chromedp.Do(p.ctx, chromedp.Focus(`.radar-full`), chromedp.KeyEvent(kb.Enter))
	} else {
		err = chromedp.Do(p.ctx, nativeButtonClickAt(point.X, point.Y))
	}
	if err != nil {
		p.t.Fatal(err)
	}
	p.waitFor(radarFullscreenStarted)
}

// settleAfterFullscreen waits, once the radar has left full screen and the window is back to width × height, until the
// page holds still: at that size, out of full screen, with a scroll position unchanged over two animation frames (the
// wait runs once a frame). Leaving full screen ends at the page's next layout, where Chrome puts back the scroll
// position from before full screen (an immersive frame had scrolled the frame to the window's top). A page opened
// before that layout takes it over: the scroll position changes in the middle of the new page's first layout, or of a
// hover update it starts, and Chrome's main thread then waits for a commit that its compositor never finishes, so the
// page answers nothing more (X164).
func (p *terminalPage) settleAfterFullscreen(width, height int64) {
	p.t.Helper()
	p.read(`window.__settled = null; 'ok'`)
	p.waitFor(fmt.Sprintf(`(() => {
  const s = window.__settled ||= {frames: 0}, now = [innerWidth, innerHeight, scrollX, scrollY].join();
  s.frames = s.last === now ? s.frames + 1 : 0; s.last = now;
  return !document.fullscreenElement && innerWidth === %d && innerHeight === %d && s.frames >= 2;
 })()`, width, height))
}
