//go:build browser

package browser

import (
	"fmt"
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// Normal landscape is deliberately separate from the native fullscreen contract: the frame is immersive and Beside with the bar a
// rail at the square's left, the shell and the page's heading are compact, and the radar's labels stay inside the square.
func TestRadarShortLandscape(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	w.labd(t.Context())
	cookie := w.signIn()
	for _, size := range []struct{ width, height int64 }{{844, 390}, {915, 412}} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(fmt.Sprintf("%dx%d-%s", size.width, size.height, scheme), func(t *testing.T) {
				p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, "phone", scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				if err := chromedp.Do(p.ctx, chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3))); err != nil {
					t.Fatal(err)
				}
				p.prefix = fmt.Sprintf("g24-%dx%d-%s", size.width, size.height, scheme)
				for _, page := range []string{"sessions", "work"} {
					url, toggle := w.base+"/#/", `[data-view=radar]`
					if page == "work" {
						url = w.base + "/#/projects/" + w.project.ID + "/work"
						toggle = `[data-mode=radar]`
					}
					p.navigate(url)
					p.waitFor(`document.querySelector('` + toggle + `')`)
					p.read(`__browserClick(document.querySelector('` + toggle + `')); 'ok'`)
					p.waitFor(`document.querySelector('.radar-immersive.radar-beside .radar-scope [role=option]') && document.fonts.status==='loaded'`)
					// The square is the one the rule gives an immersive frame (the window's height less 8 px, or the width left), wholly in
					// the window once the page has scrolled the top bar away.
					p.waitFor(radarRuleHolds(page))
					p.waitFor(`(() => {
      const frame=document.querySelector('.radar-frame'),s=frame.querySelector('.radar-scope').getBoundingClientRect(),a=frame.querySelector('.radar-actions').getBoundingClientRect(),panel=frame.querySelector('.radar-panel'),r=panel.getBoundingClientRect();
      return !panel.hidden && a.left>=0 && a.right<=s.left+0.5 && Math.abs(s.right+16-r.left)<2 && Math.abs(r.height-s.height)<2 && (s.width<=240.5 || (s.top>=0 && s.bottom<=innerHeight)) && r.right<=innerWidth && getComputedStyle(panel).overflowY==='auto' && document.documentElement.scrollWidth<=innerWidth && document.querySelector('.topbar').getBoundingClientRect().height<=46;
     })()`)
					p.shoot(page)
					// Read actual glyph bounds after transforms, including rotated sector names.
					// Reset per canvas frame so stale positions during a resize cannot pass.
					p.read(`(() => {
      const fill=CanvasRenderingContext2D.prototype.fillText,clear=CanvasRenderingContext2D.prototype.clearRect,arc=CanvasRenderingContext2D.prototype.arc,paint=CanvasRenderingContext2D.prototype.fill;
      window.__shortDraws=new Map();window.__shortBodies=[];let last=null;
      const own=(c)=>window.__shortProbe&&c===window.__shortProbe.node.querySelector('.radar-scope canvas');
      CanvasRenderingContext2D.prototype.clearRect=function(...args){window.__shortDraws.set(this.canvas,[]);if(own(this.canvas))window.__shortBodies=[];return clear.apply(this,args);};
      CanvasRenderingContext2D.prototype.arc=function(x,y,r,...rest){if(own(this.canvas))last={x,y,r};return arc.call(this,x,y,r,...rest);};
      CanvasRenderingContext2D.prototype.fill=function(...args){if(own(this.canvas)&&last)window.__shortBodies.push(last);return paint.apply(this,args);};
      CanvasRenderingContext2D.prototype.fillText=function(text,x,y,...rest){
       const scope=window.__shortProbe?.node.querySelector('.radar-scope');
       if(!scope || (this.canvas.isConnected && !scope.contains(this.canvas)))return fill.call(this,text,x,y,...rest);
       const s=scope.getBoundingClientRect(),m=this.measureText(text),a=this.getTransform(),scale=s.width/this.canvas.width;
       const points=[[x-m.actualBoundingBoxLeft,y-m.actualBoundingBoxAscent],[x+m.actualBoundingBoxRight,y-m.actualBoundingBoxAscent],[x-m.actualBoundingBoxLeft,y+m.actualBoundingBoxDescent],[x+m.actualBoundingBoxRight,y+m.actualBoundingBoxDescent]].map(([px,py])=>({x:(a.a*px+a.c*py+a.e)*scale,y:(a.b*px+a.d*py+a.f)*scale}));
       if(!window.__shortDraws.has(this.canvas))window.__shortDraws.set(this.canvas,[]);
       window.__shortDraws.get(this.canvas).push({text,inside:points.every(p=>p.x>=0&&p.y>=0&&p.x<=s.width&&p.y<=s.height)});
       return fill.call(this,text,x,y,...rest);
      };
      window.__shortRestore=()=>{CanvasRenderingContext2D.prototype.fillText=fill;CanvasRenderingContext2D.prototype.clearRect=clear;CanvasRenderingContext2D.prototype.arc=arc;CanvasRenderingContext2D.prototype.fill=paint;};
      const old=document.querySelector('figure.radar'); old.hidden=true;
      const probe=window.__shortProbe=LabRadar.scope({label:'Edge fixture',toolbar:{storageKey:'short-edge-fixture'}});
      old.parentNode.appendChild(probe.node);
      const keys=['alpha','beta','gamma','delta'];
      probe.update(Array.from({length:12},(_,i)=>({id:'edge-'+i,sector:keys[i%4],r:1,tone:'warn',roleInfo:{coordinator:true},label:i===0?'alpha-coordinator-with-a-very-long-handle-that-exceeds-the-entire-plot':'alpha-coordinator-'+i,sub:'example/repo'})),keys.map(key=>({key,name:key+' sector with a long name'})),'Edge fixture');
      probe.attached();
      window.__shortCleanup=()=>{probe.stop();probe.node.remove();old.hidden=false;window.__shortRestore();};
      return 'ok';
     })()`)
					// A coordinator's plate is drawn where it fits inside the rim and left out where it does not (console-api.md, "A blip",
					// Plates): the Sessions page's square has room for some; the Work page's, beside its panel, may have none. Every
					// station is drawn, with its plate or without.
					named := "true"
					if page == "sessions" {
						named = `Array.from(window.__shortDraws.values()).flat().some(d=>d.text.startsWith('alpha-co'))`
					}
					stations := `Array.from({length:12},(_,i)=>'edge-'+i).every(id=>{const q=window.__shortProbe.position(id);return q&&!q.group&&window.__shortBodies.some(b=>Math.hypot(b.x-q.x,b.y-q.y)<0.5&&Math.abs(b.r-7.5)<0.01);})`
					p.waitFor(named + ` && ` + stations + ` && JSON.parse(window.__shortProbe.node.querySelector('.radar-scope').getAttribute('data-sector-names')||'[]').some(n=>/^(ALPHA|BETA|GAMMA|DELTA)/.test(n))`)
					if got := p.read(`JSON.stringify(Array.from(window.__shortDraws.values()).flat().filter(d=>!d.inside))`); got != "[]" {
						t.Fatal("canvas labels outside plot:", got)
					}
					p.shoot(page + "-labels")
					p.read(`window.__shortCleanup(); 'ok'`)
				}
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}
