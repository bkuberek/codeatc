//go:build browser

package browser

import (
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// Both overlay layers stay inside the scope; an open panel never intersects the toolbar.
const controlsOnScope = `(() => {
 const a=document.querySelector('.radar-actions').getBoundingClientRect(),s=document.querySelector('.radar-scope').getBoundingClientRect();
 return a.left>=s.left && a.right<=s.right && a.top>=s.top && a.bottom<=s.bottom && a.right>=s.right-8 && a.top<=s.top+8;
})()`

const toolbarClearOfCaption = `(() => {
 const toolbar=document.querySelector('.radar-toolbar-controls'), panel=document.querySelector('.radar-panel'), caption=document.querySelector('.radar-caption');
 if(!toolbar || toolbar.hidden || panel.hidden) return false;
 const a=toolbar.getBoundingClientRect(),b=panel.getBoundingClientRect(),c=caption.getBoundingClientRect(),scope=document.querySelector('.radar-scope').getBoundingClientRect();
 return a.width>0 && a.height>0 && b.height>0 && c.height>0 && a.left>=scope.left && a.right<=scope.right && a.top>=scope.top && a.bottom<=scope.bottom &&
   (a.bottom<=b.top || b.bottom<=a.top || a.right<=b.left || b.right<=a.left);
})()`

// In height-constrained frames the old row's entire 52/58 pixels now belong to the square.
const scopeReclaimsControlRow = `(() => {
 const f=document.querySelector('.radar-frame'),s=document.querySelector('.radar-scope').getBoundingClientRect(),r=f.getBoundingClientRect(),full=f.classList.contains('radar-max');
 const inset=full?12:0,available=innerHeight-Math.max(0,r.top)-24-inset,width=r.width-2*inset;
 const panel=document.querySelector('.radar-panel'),panelWidth=f.classList.contains('radar-beside')&&!panel.hidden ? 22*parseFloat(getComputedStyle(document.documentElement).fontSize)+16:0;
 const limit=width-panelWidth,row=matchMedia('(pointer: coarse)').matches?58:52;
 if(available>=limit || available<240) return true;
 const oldSide=Math.floor(Math.max(Math.min(240,width),Math.min(available-row,limit)));
 return s.width>=oldSide+row-2 && s.top<=r.top+inset+1;
})()`

// A Work redraw measures once before moving its replacement filters into the
// overlay, then fits again on RAF. Caption separation alone accepts that first
// fit. Sample unchanged geometry over consecutive frames before asserting it.
func (p *terminalPage) waitForToolbarLayout(condition string) {
	p.t.Helper()
	p.read(`window.__toolbarLayout = {}; 'ok'`)
	const settled = `(() => {
  const state=window.__toolbarLayout,frame=document.querySelector('.radar-frame'),scope=document.querySelector('.radar-scope');
  if(!frame || !scope) return false;
  const f=frame.getBoundingClientRect(),s=scope.getBoundingClientRect(),toolbar=document.querySelector('.radar-toolbar-controls');
  const box=[innerWidth,innerHeight,f.x,f.y,f.width,f.height,s.x,s.y,s.width,s.height];
  const same=state.frame===frame && state.scope===scope && state.box && box.every((value,i)=>value===state.box[i]);
  state.samples=(state.samples||0)+1; state.previous=state.box;
  state.stable=same ? state.stable+1 : 0; state.frame=frame; state.scope=scope; state.box=box;
  state.last={hidden:toolbar.hidden,baseline:window.__scopeSide,width:s.width,height:s.height,frame:f,viewport:[innerWidth,innerHeight],fonts:document.fonts.status,stable:state.stable,samples:state.samples,previous:state.previous,box};
  return document.fonts.status==='loaded' && s.width>0 && state.stable>=2;
 })()`
	if err := chromedp.Do(p.ctx, poll("("+settled+") && ("+condition+")")); err != nil {
		p.t.Fatal(err, "toolbar layout:", p.read(`JSON.stringify(window.__toolbarLayout.last)`))
	}
}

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
					viewport = chromedp.EmulateViewport(run.width, run.height, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(2))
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
					p.read(`String(__browserClick(document.querySelector('` + mode + `')))`)
					p.waitFor(`document.querySelector('.radar-scope [role=option]')`)
					for _, full := range []bool{false, true} {
						state := "normal"
						if full {
							state = "full"
							p.read(`String(__browserClick(document.querySelector('.radar-full')))`)
							p.waitFor(`document.querySelector('.radar-max')`)
						}
						p.waitFor(controlsOnScope)
						p.waitFor(scopeReclaimsControlRow)
						p.shoot(page + "-" + state + "-collapsed")
						p.read(`(()=>{const panel=document.querySelector('.radar-panel-toggle');if(panel.getAttribute('aria-expanded')==='false')__browserClick(panel);
       const toolbar=document.querySelector('.radar-toolbar-toggle');if(toolbar.getAttribute('aria-expanded')==='false')__browserClick(toolbar);
       document.querySelector('.radar-panel').scrollTop=0;return 'ok';})()`)
						p.waitForToolbarLayout(toolbarClearOfCaption)
						p.shoot(page + "-" + state)
						// Closing or reopening filters leaves the square unchanged and the caption clear.
						// Exercise the same pending fit as a Work snapshot without relying on its arrival time.
						if page == "work" && !full {
							p.read(`__browserClick(document.querySelector('[data-mode="radar"]')); 'ok'`)
						}
						// Capture and activate atomically, so a redraw cannot fall between them.
						p.waitForToolbarLayout("(" + toolbarClearOfCaption + `) && (() => {
                            window.__scopeSide=document.querySelector('.radar-scope').getBoundingClientRect().width;
                            __browserClick(document.querySelector('.radar-toolbar-toggle')); return true;
                        })()`)
						p.waitForToolbarLayout(`document.querySelector('.radar-toolbar-controls').hidden && Math.abs(document.querySelector('.radar-scope').getBoundingClientRect().width-window.__scopeSide)<1`)
						p.read(`String(__browserClick(document.querySelector('.radar-toolbar-toggle')))`)
						p.waitForToolbarLayout("(" + toolbarClearOfCaption + `) && Math.abs(document.querySelector('.radar-scope').getBoundingClientRect().width-window.__scopeSide)<1`)
					}
					p.read(`String(__browserClick(document.querySelector('.radar-full')))`)
					p.waitFor(`!document.querySelector('.radar-max')`)
				}
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}

func TestRadarCornerControlsAvoidCanvasLabels(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		t.Run(size, func(t *testing.T) {
			p := (&terminalWorld{world: w}).openTerminalPage(t, path, size, "dark", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			if size == "phone" {
				if err := chromedp.Do(p.ctx, chromedp.EmulateViewport(390, 844, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(2))); err != nil {
					t.Fatal(err)
				}
			}
			p.navigate(w.base + "/#/")
			p.waitFor(`typeof LabRadar !== 'undefined' && document.querySelector('.session-list')`)
			p.read(`(() => {
 const host=document.createElement('div'); host.id='radar-overlay-probe';host.style.cssText='position:fixed;top:80px;left:0;width:356px;z-index:20';document.body.appendChild(host);
 const original=CanvasRenderingContext2D.prototype.fillText, draws=window.__overlayDraws=[];
 CanvasRenderingContext2D.prototype.fillText=function(text,x,y,...rest){
   if(/^(sector |corner )/.test(text)){
     const m=this.measureText(text),transform=this.getTransform(),factor=host.querySelector('.radar-scope').getBoundingClientRect().width/this.canvas.width;
     const points=[[x-m.actualBoundingBoxLeft,y-m.actualBoundingBoxAscent],[x+m.actualBoundingBoxRight,y-m.actualBoundingBoxAscent],[x-m.actualBoundingBoxLeft,y+m.actualBoundingBoxDescent],[x+m.actualBoundingBoxRight,y+m.actualBoundingBoxDescent]].map(([px,py])=>({x:(transform.a*px+transform.c*py+transform.e)*factor,y:(transform.b*px+transform.d*py+transform.f)*factor}));
     draws.push({text,left:Math.min(...points.map(p=>p.x)),right:Math.max(...points.map(p=>p.x)),top:Math.min(...points.map(p=>p.y)),bottom:Math.max(...points.map(p=>p.y))});
   }
   return original.call(this,text,x,y,...rest);
 };
 const probe=window.__overlayProbe=LabRadar.scope({label:'Corner labels',toolbar:{storageKey:'corner-probe'}});
 host.appendChild(probe.node);
 const keys=['alpha','beta','gamma','delta','epsilon','zeta','eta','theta'], sectors=LabRadar.sectors(keys);
 let id='';for(let i=0;i<10000;i++){const candidate='corner-'+i,angle=LabRadar.angleIn(sectors[0],candidate);if(angle>-1.45&&angle<-1.25){id=candidate;break;}}
 if(!id)throw new Error('No corner fixture');
 probe.update([{id,sector:'alpha',r:1,tone:'warn',label:'corner agent',sub:'corner detail'}],keys.map(k=>({key:k,name:'sector '+k})), 'Corner fixture');
 probe.attached();
 window.__overlayStop=()=>{probe.stop();host.remove();CanvasRenderingContext2D.prototype.fillText=original;};return 'ok';
})()`)
			p.waitFor(`window.__overlayDraws.some(d=>d.text==='corner agent') && window.__overlayDraws.filter(d=>d.text.startsWith('sector ')).length>=8`)
			if got := p.read(`(() => {
 const host=document.querySelector('#radar-overlay-probe'),scope=host.querySelector('.radar-scope').getBoundingClientRect(),controls=host.querySelector('.radar-actions').getBoundingClientRect();
 return String(window.__overlayDraws.every(d=>d.right<=controls.left-scope.left || d.left>=controls.right-scope.left || d.bottom<=controls.top-scope.top || d.top>=controls.bottom-scope.top));
})()`); got != "true" {
				t.Fatal("corner controls overlap a drawn sector name or blip label")
			}
			p.read(`window.__overlayStop(); 'ok'`)
			if errors := p.errs(); len(errors) > 0 {
				t.Fatal(errors)
			}
		})
	}
}
