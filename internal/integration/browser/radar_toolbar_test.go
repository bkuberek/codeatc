//go:build browser

package browser

import (
	"fmt"
	"slices"
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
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

// The controls in the scope's top-right corner cover none of the text the canvas draws: the sector names outside the rim,
// and the label of a blip near the top of the circle, which stays inside the rim (console-api.md, "A blip", Labels). A
// blip at the rim itself is drawn, and its label is drawn inside the rim clear of the controls, or left out.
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
   if(/^(sector |corner )/i.test(text)){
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
 window.__cornerId=id;
 probe.update([{id,sector:'alpha',r:.75,tone:'warn',label:'corner agent',sub:'corner detail'}],keys.map(k=>({key:k,name:'sector '+k})), 'Corner fixture');
 probe.attached();
 window.__overlayStop=()=>{probe.stop();host.remove();CanvasRenderingContext2D.prototype.fillText=original;};return 'ok';
})()`)
			p.waitFor(`window.__overlayDraws.some(d=>d.text==='corner agent') && window.__overlayDraws.filter(d=>/^sector /i.test(d.text)).length>=8`)
			// The sectors' names are drawn in upper case, whatever case the page gives them.
			if got := p.read(`JSON.stringify(window.__overlayDraws.filter(d=>/^sector /i.test(d.text) && d.text!==d.text.toUpperCase()).map(d=>d.text))`); got != "[]" {
				t.Fatal("sector names not in upper case:", got)
			}
			if got := p.read(`(() => {
 const host=document.querySelector('#radar-overlay-probe'),scope=host.querySelector('.radar-scope').getBoundingClientRect(),controls=host.querySelector('.radar-actions').getBoundingClientRect();
 return String(window.__overlayDraws.every(d=>d.right<=controls.left-scope.left || d.left>=controls.right-scope.left || d.bottom<=controls.top-scope.top || d.top>=controls.bottom-scope.top));
})()`); got != "true" {
				t.Fatal("corner controls overlap a drawn sector name or blip label")
			}
			// The same blip at the rim (r 1): once it has stood still, a frame draws its body, and its label only inside the
			// rim and clear of the controls.
			p.read(`(() => {
 const host=document.querySelector('#radar-overlay-probe'),canvas=host.querySelector('.radar-scope canvas'),proto=CanvasRenderingContext2D.prototype,arc=proto.arc,fill=proto.fill,clear=proto.clearRect;
 let last=null;window.__edge={frame:0,fills:[]};
 proto.clearRect=function(...a){if(this.canvas===canvas){window.__edge={frame:window.__edge.frame+1,fills:[]};window.__overlayDraws.splice(0,window.__overlayDraws.length,...window.__overlayDraws.filter(d=>d.text!=='corner agent'));}return clear.apply(this,a);};
 proto.arc=function(x,y,r,...a){if(this.canvas===canvas)last={x,y,r};return arc.call(this,x,y,r,...a);};
 proto.fill=function(...a){if(this.canvas===canvas&&last)window.__edge.fills.push(last);return fill.apply(this,a);};
 const stop=window.__overlayStop;window.__overlayStop=()=>{proto.arc=arc;proto.fill=fill;proto.clearRect=clear;stop();};
 const keys=['alpha','beta','gamma','delta','epsilon','zeta','eta','theta'];
 window.__overlayProbe.update([{id:window.__cornerId,sector:'alpha',r:1,tone:'warn',label:'corner agent',sub:'corner detail'}],keys.map(k=>({key:k,name:'sector '+k})),'Edge fixture');
 window.__still={};return 'ok';
})()`)
			p.waitFor(`(() => { const s=window.__still,q=window.__overlayProbe.position(window.__cornerId),k=q?q.x.toFixed(2)+','+q.y.toFixed(2):''; s.n=k&&s.k===k?(s.n||0)+1:0; s.k=k; s.f=window.__edge.frame; return s.n>=3; })()`)
			p.waitFor(`window.__edge.frame>=window.__still.f+2 && window.__edge.fills.some(f=>{const q=window.__overlayProbe.position(window.__cornerId);return Math.hypot(f.x-q.x,f.y-q.y)<0.5&&Math.abs(f.r-4.5)<0.01;})`)
			if got := p.read(`(() => {
 const host=document.querySelector('#radar-overlay-probe'),scope=host.querySelector('.radar-scope').getBoundingClientRect(),controls=host.querySelector('.radar-actions').getBoundingClientRect();
 const q=window.__overlayProbe.position(window.__cornerId),C=scope.width/2,R=Math.hypot(q.x-C,q.y-C)+0.5,labels=window.__overlayDraws.filter(d=>d.text==='corner agent');
 const clear=(d)=>d.right<=controls.left-scope.left||d.left>=controls.right-scope.left||d.bottom<=controls.top-scope.top||d.top>=controls.bottom-scope.top;
 const inside=(d)=>[[d.left,d.top],[d.right,d.top],[d.left,d.bottom],[d.right,d.bottom]].every(([x,y])=>Math.hypot(x-C,y-C)<=R);
 return labels.every(d=>clear(d)&&inside(d))?'ok':JSON.stringify(labels);
})()`); got != "ok" {
				t.Fatal("the label of a blip at the rim runs past the rim or under the controls:", got)
			}
			p.read(`window.__overlayStop(); 'ok'`)
			if errors := p.errs(); len(errors) > 0 {
				t.Fatal(errors)
			}
		})
	}
}

// optionsFit reads how the open options sit: inside the frame and the visible viewport, with no control past an edge of
// them, and the last toggle (Sector names) in full view once the options have scrolled to it.
const optionsFit = `(() => {
 const pop = document.querySelector('.radar-toolbar-controls'), bad = [];
 if (!pop || pop.hidden) return {bad: ['the options are not open']};
 const vv = window.visualViewport, vw = vv ? vv.width : innerWidth, vh = vv ? vv.offsetTop + vv.height : innerHeight;
 const p = pop.getBoundingClientRect(), frame = document.querySelector('.radar-frame').getBoundingClientRect();
 if (p.left < frame.left - 1 || p.right > frame.right + 1 || p.left < -1 || p.right > vw + 1) bad.push('the options leave the frame or the screen');
 if (pop.scrollWidth > pop.clientWidth + 1) bad.push('the options scroll sideways');
 for (const el of pop.querySelectorAll('*')) {
   const r = el.getBoundingClientRect();
   if (r.width === 0 || r.height === 0) continue;
   if (r.left < p.left - 1 || r.right > p.right + 1 || r.left < -1 || r.right > vw + 1) bad.push((el.getAttribute('aria-label') || el.className || el.tagName) + ' runs past the options');
 }
 const last = pop.querySelector('[data-display=sectors]');
 last.scrollIntoView({block: 'nearest'});
 const l = last.getBoundingClientRect(), q = pop.getBoundingClientRect();
 if (l.top < q.top - 1 || l.bottom > q.bottom + 1 || l.left < q.left - 1 || l.right > q.right + 1 || l.top < -1 || l.bottom > vh + 1) bad.push('Sector names is not in full view');
 const first = pop.querySelector('input[type=search]'); first.scrollIntoView({block: 'nearest'});
 return {bad: bad.slice(0, 5), scrolls: pop.scrollHeight > pop.clientHeight + 1};
})()`

// The options of the radar fit the frame and the visible viewport of a phone, upright and on its side, in normal and
// full-screen mode, in both schemes, on the Sessions and Work radars: no control runs past an edge, and the last toggle
// is in full view (the options scroll inside when the room is short). With ATC_BROWSER_SHOTS set it keeps a screenshot
// of each.
func TestRadarOptionsFitTheScreen(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	w.labd(t.Context())
	cookie := w.signIn()
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"portrait", 390, 844}, {"landscape", 844, 390}} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size.name+"-"+scheme, func(t *testing.T) {
				p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, "phone", scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				if err := chromedp.Do(p.ctx, chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3))); err != nil {
					t.Fatal(err)
				}
				p.prefix = "radar-options-" + size.name + "-" + scheme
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
							p.enterRadarFullscreen(false)
							p.waitFor(`document.querySelector('.radar-max')`)
						}
						p.read(`(() => { const t = document.querySelector('.radar-toolbar-toggle'); if (t.getAttribute('aria-expanded') === 'false') __browserClick(t); return ''; })()`)
						p.waitFor(`document.querySelector('.radar-toolbar-controls') && !document.querySelector('.radar-toolbar-controls').hidden`)
						var got struct {
							Bad     []string
							Scrolls bool
						}
						p.waitFor(`(` + optionsFit + `).bad.length === 0`)
						p.decode(optionsFit, &got)
						p.read(`document.querySelector('.radar-toolbar-controls').scrollTop = 0, window.scrollTo(0, 0), ''`)
						p.shoot(page + "-" + state)
						if full {
							p.read(`String(__browserClick(document.querySelector('.radar-full')))`)
							p.waitFor(`!document.querySelector('.radar-max')`)
						}
					}
				}
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}

// installRim records the circle of the scope: the radius of its largest full circle, the rim (the runways outside
// it are arcs), and its centre, which the rings' layer draws again whenever the circle changes.
const installRim = `(() => {
  const arc = CanvasRenderingContext2D.prototype.arc, clear = CanvasRenderingContext2D.prototype.clearRect;
  CanvasRenderingContext2D.prototype.arc = function (x, y, r, ...rest) {
    if (x === y && x > 30 && r > 30 && rest[1] - rest[0] >= 6.28 && (!window.__rim || r > window.__rim.r)) window.__rim = { x: x, r: r };
    return arc.call(this, x, y, r, ...rest);
  };
  CanvasRenderingContext2D.prototype.clearRect = function (...args) {
    if (!this.canvas.isConnected) window.__rim = null;
    return clear.apply(this, args);
  };
  return 'ok';
})()`

// controlsAndCircle says which frame controls meet the circle (the nearest point of each button's rectangle to the
// circle's centre is inside it), and where Filters stands.
const controlsAndCircle = `(() => {
 const rim = window.__rim, canvas = document.querySelector('.radar-scope canvas');
 if (!rim) return {bad: ['the circle is not drawn yet']};
 const box = canvas.getBoundingClientRect(), cx = box.left + rim.x, cy = box.top + rim.x, bad = [];
 const short = document.querySelector('.radar-frame').classList.contains('radar-short');
 const buttons = [...document.querySelectorAll('.radar-actions button')];
 for (const b of buttons) {
   const r = b.getBoundingClientRect(), nx = Math.max(r.left, Math.min(cx, r.right)), ny = Math.max(r.top, Math.min(cy, r.bottom));
   if (short && r.left < box.right && r.right > box.left && r.top < box.bottom && r.bottom > box.top) bad.push((b.getAttribute('aria-label') || b.className) + ' meets the plotting square');
   if (Math.hypot(cx - nx, cy - ny) < rim.r) bad.push((b.getAttribute('aria-label') || b.className) + ' meets the circle');
 }
 const filters = document.querySelector('.radar-toolbar-toggle').getBoundingClientRect(), others = buttons.filter((b) => !b.classList.contains('radar-toolbar-toggle')).map((b) => b.getBoundingClientRect());
 return {bad, short, split: document.querySelector('.radar-frame').classList.contains('radar-controls-split'),
   filtersAlone: others.every((o) => filters.right <= o.left) && filters.right <= cx, order: buttons.map((b) => b.getAttribute('aria-label') || b.className)};
})()`

// The frame controls keep off the scope's circle: at a desk, phone upright and phone on its side, in normal and full-screen
// mode, on the Sessions and Work radars, no button's rectangle meets the circle, and where the right corner's group would
// reach it Filters stands alone in the left corner. In normal short landscape, all controls stay outside the plotting
// square without a split. The others keep the order of the tab. With ATC_BROWSER_SHOTS set it
// keeps a screenshot of each, with the options closed and open.
func TestRadarControlsClearTheCircle(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	w.labd(t.Context())
	cookie := w.signIn()
	for _, size := range []struct {
		name          string
		width, height int64
		mobile, split bool
	}{{"desk", 1440, 900, false, false}, {"portrait", 390, 844, true, true}, {"landscape", 844, 390, true, true}} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size.name+"-"+scheme, func(t *testing.T) {
				kind := "desk"
				viewport := chromedp.EmulateViewport(size.width, size.height)
				if size.mobile {
					kind = "phone"
					viewport = chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3))
				}
				p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, kind, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				if err := chromedp.Do(p.ctx, viewport); err != nil {
					t.Fatal(err)
				}
				p.prefix = "radar-controls-" + size.name + "-" + scheme
				for _, page := range []string{"sessions", "work"} {
					url, mode := w.base+"/#/", `[data-view="radar"]`
					if page == "work" {
						url = w.base + "/#/projects/" + w.project.ID + "/work"
						mode = `[data-mode="radar"]`
					}
					p.navigate(url)
					p.waitFor(`document.querySelector('` + mode + `')`)
					p.read(installRim)
					p.read(`String(__browserClick(document.querySelector('` + mode + `')))`)
					p.waitFor(`document.querySelector('.radar-scope [role=option]') && window.__rim`)
					for _, full := range []bool{false, true} {
						state := "normal"
						if full {
							state = "full"
							p.read(`window.__rim = null, ''`)
							// Resolve focus in the page so no protocol node ID survives a live redraw.
							p.read(`document.querySelector('.radar-full').focus(); ''`)
							if err := chromedp.Do(p.ctx, chromedp.KeyEvent(kb.Enter)); err != nil {
								t.Fatal(err)
							}
							p.waitFor(`document.querySelector('.radar-max') && window.__rim`)
						}
						for _, open := range []bool{false, true} {
							want := "closed"
							if open {
								want = "open"
							}
							p.read(fmt.Sprintf(`(() => { const t = document.querySelector('.radar-toolbar-toggle'); if (t.getAttribute('aria-expanded') !== %q) __browserClick(t); return ''; })()`, fmt.Sprint(open)))
							p.waitFor(fmt.Sprintf(`document.querySelector('.radar-toolbar-toggle').getAttribute('aria-expanded') === '%v'`, open))
							var got struct {
								Bad          []string
								Split        bool
								Short        bool
								FiltersAlone bool
								Order        []string
							}
							p.waitFor(`(` + controlsAndCircle + `).bad.length === 0`)
							p.decode(controlsAndCircle, &got)
							short := size.mobile && size.width > size.height && size.height <= 500 && !full
							if got.Short != short {
								t.Errorf("%s %s: short mode %v (want %v)", page, state, got.Short, short)
							}
							wantSplit := size.split && !short
							if got.Split != wantSplit || (got.Split && !got.FiltersAlone) {
								t.Errorf("%s %s options %s: split %v (want %v), Filters alone on the left %v", page, state, want, got.Split, wantSplit, got.FiltersAlone)
							}
							if page == "sessions" && !slices.Equal(got.Order[:3], []string{"Filters", "Message sessions", "Details"}) {
								t.Errorf("the controls are in the order %v", got.Order)
							}
							p.read(`window.scrollTo(0, 0), ''`)
							p.shoot(page + "-" + state + "-" + want)
						}
						if full {
							p.read(`String(__browserClick(document.querySelector('.radar-full')))`)
							p.waitFor(`!document.querySelector('.radar-max')`)
						}
					}
				}
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}
