//go:build browser

package browser

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// radarRule reads how the radar sits and says what differs from the rule of "Layout and panel" (console-api.md, "The
// radar"): the frame's layout, the bar's place and the square's side must be those LabRadar.layoutFrame gives for the
// frame's measured width W and height H (H is the room under the frame's top in the page, which scrolling does not change;
// for an immersive frame the window's height less 8 px and the tab bar), within 1 px, with the bar's place given to the rule
// as its memory, so that the place must be one the rule keeps at these measures; the square must sit after the frame's
// padding and its bar (a row above it, a rail at its left), and each place must look as it is described: over the corners,
// the readout 10 px in from the top and left edges and the controls 10 px in from the top and right edges; a row, one line B
// tall and as wide as the square, wholly above it, the readout's first count 8 px in from its left and the controls 6 px in from
// its right, both centred in the line; a rail, B wide a column and as tall as the square, wholly at its left, with the controls above the readout in
// one column or the controls' column at the left of the readout's in two. page is "sessions" or "work", whose readouts
// differ. It answers {bad: [what differs], layout, dock, size, columns}.
func radarRule(page string) string {
	return `(() => {
 const f = document.querySelector('.radar-frame'), panel = document.querySelector('.radar-panel'), scope = document.querySelector('.radar-scope'), bar = document.querySelector('.radar-bar');
 if (!f || !panel || !scope || !bar || typeof LabRadar === 'undefined') return {bad: ['the radar is not on the page']};
 const full = f.classList.contains('radar-max'), cs = getComputedStyle(f), r = f.getBoundingClientRect(), bad = [];
 const pad = (k) => full ? parseFloat(cs['padding' + k]) || 0 : 0;
 const width = r.width - pad('Left') - pad('Right');
 const tabbar = document.querySelector('.tabbar'), tb = tabbar && tabbar.getBoundingClientRect(), tcs = tabbar && getComputedStyle(tabbar);
 const tab = !full && tb && tb.height > 0 && tcs.display !== 'none' && tcs.visibility !== 'hidden' && tb.top < innerHeight ? Math.ceil(innerHeight - tb.top) : 0;
 const immersive = f.classList.contains('radar-immersive');
 const height = Math.max(0, innerHeight - (full ? pad('Top') + pad('Bottom') : immersive ? 8 + tab : Math.max(0, r.top + scrollY) + 20));
 const coarse = matchMedia('(pointer: coarse)').matches, B = coarse ? 48 : 44;
 if (immersive !== (!full && innerWidth > innerHeight && innerHeight <= 500)) bad.push('immersive is ' + immersive + ' at ' + innerWidth + 'x' + innerHeight);
 const layout = ['below', 'beside', 'drawer'].find((k) => f.classList.contains('radar-' + k)), dock = ['over', 'top', 'side'].find((k) => f.classList.contains('radar-dock-' + k));
 const fit = LabRadar.layoutFrame({width, height, coarse, rem: parseFloat(getComputedStyle(document.documentElement).fontSize) || 16,
   words: LabRadar.READOUT.` + page + `.map((s) => s[1]), controls: document.querySelectorAll('.radar-actions button').length, panelShown: !panel.hidden, dock, upright: innerHeight > innerWidth});
 const s = scope.getBoundingClientRect(), b = bar.getBoundingClientRect(), hud = document.querySelector('.radar-hud').getBoundingClientRect(), act = document.querySelector('.radar-actions').getBoundingClientRect();
 const near = (a, c, tol = 1.5) => Math.abs(a - c) <= tol;
 if (layout !== fit.layout) bad.push('layout ' + layout + ', the rule gives ' + fit.layout + ' for ' + width + 'x' + height);
 if (dock !== fit.dock) bad.push('the bar is ' + dock + ', the rule gives ' + fit.dock + ' for ' + width + 'x' + height);
 if (!near(s.width, fit.size) || !near(s.height, fit.size)) bad.push('the square is ' + s.width + 'x' + s.height + ', the rule gives ' + fit.size + ' for ' + width + 'x' + height);
 if (!near(s.left, r.left + pad('Left') + fit.rail) || !near(s.top, r.top + pad('Top') + fit.bar)) bad.push('the square is at ' + s.left + ',' + s.top + ', not after the padding, the rail and the row');
 if (dock === 'over' && !(near(hud.left, s.left + 10) && near(hud.top, s.top + 10) && near(act.right, s.right - 10) && near(act.top, s.top + 10))) bad.push('the groups are not 10 px in from the corners');
 const lead = [...document.querySelectorAll('.radar-hud > .radar-hud-attention, .radar-hud > .radar-hud-item')].find((e) => !e.hidden), first = lead ? lead.getBoundingClientRect() : hud;
 if (dock === 'top' && !(near(b.height, B) && near(fit.bar, B) && near(b.width, s.width) && b.bottom <= s.top + 0.5 && near(b.left, s.left) && near(first.left + document.querySelector('.radar-hud').scrollLeft, s.left + 8) && near(act.right, s.right - 6) &&
   near(hud.top + hud.height / 2, b.top + B / 2, 2.5) && near(act.top + act.height / 2, b.top + B / 2, 2.5) && hud.right <= act.left + 0.5)) bad.push('the row is not one line B tall above the square with the readout 8 px in from its left and the controls 6 px in from its right');
 const split = f.classList.contains('radar-rail-split');
 if (dock === 'side' && split !== (fit.columns === 2)) bad.push('the rail has ' + (split ? 2 : 1) + ' columns, the rule gives ' + fit.columns);
 if (dock === 'side' && !(near(b.width, fit.rail) && near(b.height, s.height) && b.right <= s.left + 0.5 && near(b.top, s.top) && near(act.left + act.width / 2, b.left + B / 2, 2.5) &&
   (split ? near(hud.left + hud.width / 2, b.left + 1.5 * B, 2.5) && hud.top >= b.top - 0.5 : act.bottom <= hud.top + 0.5))) bad.push('the rail is not B a column at the left of the square with the controls above or beside the readout');
 return {bad: bad.slice(0, 4), layout, dock, size: s.width, columns: fit.columns};
})()`
}

// radarRuleHolds waits on radarRule: nothing differs.
func radarRuleHolds(page string) string { return "(" + radarRule(page) + ").bad.length === 0" }

// barClearOfCircle lists the rectangles of the bar (the readout and each count, the controls' group and each control) that
// come within 8 px of the circle, which is half the square less 26 px (20 px under 420 px): the bar never lies on it.
const barClearOfCircle = `(() => {
 const s = document.querySelector('.radar-scope').getBoundingClientRect(), cx = s.left + s.width / 2, cy = s.top + s.height / 2, rim = s.width / 2 - (s.width < 420 ? 20 : 26), bad = [];
 for (const e of document.querySelectorAll('.radar-hud, .radar-hud-item:not([hidden]), .radar-hud-attention:not([hidden]), .radar-actions, .radar-actions button')) {
   const r = e.getBoundingClientRect();
   if (r.width === 0 || r.height === 0) continue;
   const nx = Math.max(r.left, Math.min(cx, r.right)), ny = Math.max(r.top, Math.min(cy, r.bottom));
   if (Math.hypot(cx - nx, cy - ny) < rim + 8 - 0.5) bad.push((e.getAttribute('aria-label') || e.className) + ' comes within 8 px of the rim');
 }
 return bad;
})()`

// radarControlSizes lists the controls and counts of the bar that are not the size they should be: every shown control 32x32 px
// (40x40 for a coarse pointer) with an aria-label and a title, every count at least 28 px high (36), and each with a hit area of at
// least 32 px square (44).
const radarControlSizes = `(() => {
 const coarse = matchMedia('(pointer: coarse)').matches, side = coarse ? 40 : 32, count = coarse ? 36 : 28, floor = coarse ? 44 : 32, hit = ` + hitArea + `, bad = [];
 for (const b of document.querySelectorAll('.radar-actions button:not([hidden]), .radar-hud-item:not([hidden]), .radar-hud-attention:not([hidden]), .radar-hud-more:not([hidden])')) {
   const a = hit(b); if (b.getClientRects().length && (a.w < floor - 0.5 || a.h < floor - 0.5)) bad.push((b.getAttribute('aria-label') || b.className) + ' hits ' + a.w + 'x' + a.h);
 }
 for (const b of document.querySelectorAll('.radar-actions button:not([hidden])')) {
   const r = b.getBoundingClientRect();
   if (!b.getAttribute('aria-label') || !b.title) bad.push('a control has no name or title');
   if (Math.abs(r.width - side) > 0.5 || Math.abs(r.height - side) > 0.5) bad.push((b.getAttribute('aria-label') || b.className) + ' is ' + r.width + 'x' + r.height);
 }
 for (const b of document.querySelectorAll('.radar-hud-item:not([hidden]), .radar-hud-attention:not([hidden])')) {
   if (b.getBoundingClientRect().height < count - 0.5) bad.push(b.getAttribute('aria-label') + ' is ' + b.getBoundingClientRect().height + ' high');
 }
 return bad;
})()`

// The options lie inside the square, clear of the controls; a panel beside or below never intersects them (a drawer lies
// under them, drawerUnderOptions). The panel's head is at its top,
// inside its border, and the options do not meet it; the caption is the screen reader's: a 1x1 px box that is the figure's last
// child, outside the panel, and the scope's description.
const toolbarClearOfPanelHead = `(() => {
 const toolbar=document.querySelector('.radar-toolbar-controls'), panel=document.querySelector('.radar-panel'), caption=document.querySelector('.radar-caption'), head=panel && panel.querySelector('.radar-panel-head');
 if(!toolbar || toolbar.hidden || panel.hidden) return false;
 const a=toolbar.getBoundingClientRect(),b=panel.getBoundingClientRect(),h=head.getBoundingClientRect(),c=caption.getBoundingClientRect(),scope=document.querySelector('.radar-scope').getBoundingClientRect(),act=document.querySelector('.radar-actions').getBoundingClientRect();
 const clearOfControls = a.bottom<=act.top || act.bottom<=a.top || a.right<=act.left || act.right<=a.left;
 const figure=document.querySelector('figure.radar'), drawer=document.querySelector('.radar-frame').classList.contains('radar-drawer');
 const headAtTop = h.height>0 && h.top>=b.top-0.5 && h.top<=b.top+1.5 && (drawer || a.bottom<=h.top || h.bottom<=a.top || a.right<=h.left || h.right<=a.left);
 const captionHidden = c.width<=1 && c.height<=1 && caption.textContent.trim().length>0 && !panel.contains(caption) && caption.parentNode===figure && caption===figure.lastElementChild &&
   document.querySelector('.radar-scope').getAttribute('aria-describedby')===caption.id;
 return a.width>0 && a.height>0 && b.height>0 && headAtTop && captionHidden && a.left>=scope.left && a.right<=scope.right && a.top>=scope.top && a.bottom<=scope.bottom && clearOfControls &&
   (drawer || a.bottom<=b.top || b.bottom<=a.top || a.right<=b.left || b.right<=a.left);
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

// stageBoxes reads where the square, the bar and the panel (beside, below, or a drawer) stand: opening or closing the
// options leaves them all where they are.
const stageBoxes = `(() => {
 const q = (s) => { const r = document.querySelector(s).getBoundingClientRect(); return [r.x, r.y, r.width, r.height].map((v) => Math.round(v * 10) / 10); };
 return JSON.stringify([q('.radar-scope'), q('.radar-bar'), q('.radar-panel')]);
})()`

// drawerUnderOptions says the drawer, when the frame has one, keeps its place under the open options: it starts 8 px below
// the square's top (B + 8 px under a bar over the corners), and what shows at its middle is the options.
const drawerUnderOptions = `(() => {
 if (!document.querySelector('.radar-frame').classList.contains('radar-drawer')) return true;
 const frame = document.querySelector('.radar-frame'), s = document.querySelector('.radar-scope').getBoundingClientRect(), p = document.querySelector('.radar-panel').getBoundingClientRect();
 const top = frame.classList.contains('radar-dock-over') ? parseFloat(getComputedStyle(frame).getPropertyValue('--radar-b')) + 8 : 8;
 const hit = document.elementFromPoint(p.left + p.width / 2, p.top + Math.min(p.height, 40) / 2);
 return Math.abs(p.top - s.top - top) <= 1 && p.height > 0 && !!hit && !!hit.closest('.radar-toolbar-controls');
})()`

// The options never cover the panel's head, the card or the panel's rows, in normal and full-screen mode on both radars: with the
// options open and Details shown they lie inside the square, clear of the controls, and never meet the panel; a drawer starts
// beneath them; and collapsing and expanding them leaves the square, the bar and a panel beside or below where they are.
// At each size the square, the layout and the bar's place are those the rule gives for the frame's measured width and height,
// and no part of the bar lies on the circle.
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
		layout        string // the layout of the normal frame
	}{
		{"desk", 1440, 1000, false, "beside"}, {"phone-below", 390, 1300, true, "below"}, {"phone-short", 390, 650, true, "below"},
		{"desk-medium", 900, 600, false, "beside"}, {"short", 756, 210, false, "beside"}, {"desk-drawer", 700, 500, false, "drawer"},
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
					p.waitFor(radarRuleHolds(page))
					p.waitFor(`document.querySelector('.radar-` + run.layout + `')`)
					for _, full := range []bool{false, true} {
						state := "normal"
						if full {
							state = "full"
							p.read(`String(__browserClick(document.querySelector('.radar-full')))`)
							p.waitFor(`document.querySelector('.radar-max')`)
						}
						p.waitFor(radarRuleHolds(page))
						p.waitFor("(" + barClearOfCircle + ").length === 0")
						p.shoot(page + "-" + state + "-collapsed")
						p.read(`(()=>{const panel=document.querySelector('.radar-panel-toggle');if(panel.getAttribute('aria-expanded')==='false')__browserClick(panel);
       const toolbar=document.querySelector('.radar-toolbar-toggle');if(toolbar.getAttribute('aria-expanded')==='false')__browserClick(toolbar);
       document.querySelector('.radar-panel').scrollTop=0;return 'ok';})()`)
						p.waitForToolbarLayout("(" + toolbarClearOfPanelHead + ") && " + drawerUnderOptions + " && " + radarRuleHolds(page))
						p.waitFor("(" + barClearOfCircle + ").length === 0")
						p.shoot(page + "-" + state)
						// The head stays at the panel's top while the panel scrolls. At the desk size, in normal mode, the panel beside the
						// square must scroll, so the check there always runs.
						if scrolls := p.read(`(()=>{const panel=document.querySelector('.radar-panel');window.__panelScrolls=panel.scrollHeight>panel.clientHeight+40;if(window.__panelScrolls)panel.scrollTop=120;return String(window.__panelScrolls);})()`); scrolls != "true" && run.name == "desk" && !full {
							t.Fatalf("the %s panel at %dx%d does not scroll, so its head's stickiness is not tested", page, run.width, run.height)
						}
						p.waitFor(`!window.__panelScrolls || (()=>{const panel=document.querySelector('.radar-panel');return panel.scrollTop>0 && Math.abs(panel.querySelector('.radar-panel-head').getBoundingClientRect().top-(panel.getBoundingClientRect().top+panel.clientTop))<=1.5;})()`)
						p.read(`document.querySelector('.radar-panel').scrollTop=0;'ok'`)
						// Closing or reopening filters leaves the square, the bar and the panel beside or below unchanged.
						// Exercise the same pending fit as a Work snapshot without relying on its arrival time.
						if page == "work" && !full {
							p.read(`__browserClick(document.querySelector('[data-mode="radar"]')); 'ok'`)
						}
						// Capture and activate atomically, so a redraw cannot fall between them.
						p.waitForToolbarLayout("(" + toolbarClearOfPanelHead + `) && (() => {
                            window.__scopeSide=document.querySelector('.radar-scope').getBoundingClientRect().width;
                            window.__stageBoxes=` + stageBoxes + `;
                            __browserClick(document.querySelector('.radar-toolbar-toggle')); return true;
                        })()`)
						p.waitForToolbarLayout(`document.querySelector('.radar-toolbar-controls').hidden && Math.abs(document.querySelector('.radar-scope').getBoundingClientRect().width-window.__scopeSide)<1 && ` + stageBoxes + ` === window.__stageBoxes`)
						p.read(`String(__browserClick(document.querySelector('.radar-toolbar-toggle')))`)
						p.waitForToolbarLayout("(" + toolbarClearOfPanelHead + `) && ` + drawerUnderOptions + ` && Math.abs(document.querySelector('.radar-scope').getBoundingClientRect().width-window.__scopeSide)<1 && ` + stageBoxes + ` === window.__stageBoxes`)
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

// barRectsJS are the rectangles the canvas's names and labels must keep clear of, in the scope's own coordinates, as the rule of
// "The bar" takes them: over the corners, the readout at its widest (every state of the page present) and the controls, each
// with a 4 px margin; none for a row or a rail, which lie outside the square. The zoom controls in the square's bottom-left
// corner ("Zoom and pan") are one more in every place of the bar, as they lie on the page.
const barRectsJS = `(() => {
 const frame = host.querySelector('.radar-frame'), scope = host.querySelector('.radar-scope').getBoundingClientRect();
 const z = host.querySelector('.radar-zoom').getBoundingClientRect(), zoom = [{left: z.left - scope.left, right: z.right - scope.left, top: z.top - scope.top, bottom: z.bottom - scope.top}];
 if (!frame.classList.contains('radar-dock-over')) return zoom;
 const model = LabRadar.barModel(matchMedia('(pointer: coarse)').matches, LabRadar.READOUT.sessions.map((s) => s[1]), host.querySelectorAll('.radar-actions button').length);
 return LabRadar.cornerRects(scope.width, model).map((r) => ({left: r.x - 4, right: r.x + r.w + 4, top: r.y - 4, bottom: r.y + r.h + 4})).concat(zoom);
})()`

// The bar covers none of the text the canvas draws: the sector names outside the rim, and the label of a blip near the top of the
// circle, which stays inside the rim (console-api.md, "A blip", Labels). A blip at the rim itself is drawn, and its label is drawn
// inside the rim clear of the bar, or left out. The bar lies on the scope only over the corners of a large square, which the
// "wide" probe is (1,100 px in a tall window): there the readout's column and the controls' group are in two corners, and no
// name or label crosses either.
func TestRadarCornerControlsAvoidCanvasLabels(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone", "wide"} {
		t.Run(size, func(t *testing.T) {
			kind := size
			if size == "wide" {
				kind = "desk"
			}
			p := (&terminalWorld{world: w}).openTerminalPage(t, path, kind, "dark", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			if size == "phone" {
				if err := chromedp.Do(p.ctx, chromedp.EmulateViewport(390, 844, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(2))); err != nil {
					t.Fatal(err)
				}
			}
			// Four sectors put the names of two at the diagonals, where the corners' groups are: the wide probe's names must keep clear.
			probeWidth, keyCount := "356", "8"
			if size == "wide" {
				probeWidth, keyCount = "1200", "4"
				if err := chromedp.Do(p.ctx, chromedp.EmulateViewport(1400, 1600)); err != nil {
					t.Fatal(err)
				}
			}
			p.navigate(w.base + "/#/")
			p.waitFor(`typeof LabRadar !== 'undefined' && document.querySelector('.session-list')`)
			p.read(strings.ReplaceAll(strings.ReplaceAll(`(() => {
 const host=document.createElement('div'); host.id='radar-overlay-probe';host.style.cssText='position:fixed;top:80px;left:0;width:__WIDTH__px;z-index:20';document.body.appendChild(host);
 const original=CanvasRenderingContext2D.prototype.fillText, wipe=CanvasRenderingContext2D.prototype.clearRect, draws=window.__overlayDraws=[];
 // A sector name is drawn glyph by glyph on the static layer, a canvas outside the page; each drawing of it replaces the last.
 CanvasRenderingContext2D.prototype.clearRect=function(...a){if(!this.canvas.isConnected)draws.splice(0,draws.length,...draws.filter(d=>!d.glyph));return wipe.apply(this,a);};
 CanvasRenderingContext2D.prototype.fillText=function(text,x,y,...rest){
   const glyph=!this.canvas.isConnected&&this.canvas.width===host.querySelector('.radar-scope canvas').width;
   if(glyph||/^corner /i.test(text)){
     const m=this.measureText(text),transform=this.getTransform(),factor=host.querySelector('.radar-scope').getBoundingClientRect().width/this.canvas.width;
     const points=[[x-m.actualBoundingBoxLeft,y-m.actualBoundingBoxAscent],[x+m.actualBoundingBoxRight,y-m.actualBoundingBoxAscent],[x-m.actualBoundingBoxLeft,y+m.actualBoundingBoxDescent],[x+m.actualBoundingBoxRight,y+m.actualBoundingBoxDescent]].map(([px,py])=>({x:(transform.a*px+transform.c*py+transform.e)*factor,y:(transform.b*px+transform.d*py+transform.f)*factor}));
     draws.push({text,glyph,left:Math.min(...points.map(p=>p.x)),right:Math.max(...points.map(p=>p.x)),top:Math.min(...points.map(p=>p.y)),bottom:Math.max(...points.map(p=>p.y))});
   }
   return original.call(this,text,x,y,...rest);
 };
 const probe=window.__overlayProbe=LabRadar.scope({label:'Corner labels',toolbar:{storageKey:'corner-probe'}});
 host.appendChild(probe.node);
 const keys=['alpha','beta','gamma','delta','epsilon','zeta','eta','theta'].slice(0,__KEYS__), sectors=LabRadar.sectors(keys);
 let id='';for(let i=0;i<10000;i++){const candidate='corner-'+i,angle=LabRadar.angleIn(sectors[0],candidate);if(angle>-1.45&&angle<-1.25){id=candidate;break;}}
 if(!id)throw new Error('No corner fixture');
 window.__cornerId=id;
 probe.update([{id,sector:'alpha',r:.75,tone:'warn',label:'corner agent',sub:'corner detail'}],keys.map(k=>({key:k,name:'sector '+k})), 'Corner fixture');
 probe.attached();
 window.__overlayStop=()=>{probe.stop();host.remove();CanvasRenderingContext2D.prototype.fillText=original;CanvasRenderingContext2D.prototype.clearRect=wipe;};return 'ok';
})()`, "__WIDTH__", probeWidth), "__KEYS__", keyCount))
			// The bar is over the corners on the wide probe, a row above the square on the narrow ones.
			p.waitFor(`document.querySelector('#radar-overlay-probe .radar-frame').classList.contains('radar-dock-over') === ` + fmt.Sprint(size == "wide"))
			p.waitFor(`window.__overlayDraws.some(d=>d.text==='corner agent') && window.__overlayDraws.some(d=>d.glyph) && JSON.parse(document.querySelector('#radar-overlay-probe .radar-scope').getAttribute('data-sector-names')||'[]').filter(n=>/^sector /i.test(n)).length>=` + keyCount)
			// The sectors' names are drawn in upper case, whatever case the page gives them.
			if got := p.read(`JSON.stringify(JSON.parse(document.querySelector('#radar-overlay-probe .radar-scope').getAttribute('data-sector-names')||'[]').filter(n=>n!==n.toUpperCase()))`); got != "[]" {
				t.Fatal("sector names not in upper case:", got)
			}
			if got := p.read(`(() => {
 const host=document.querySelector('#radar-overlay-probe'),groups=` + barRectsJS + `;
 return String(window.__overlayDraws.every(d=>groups.every((g)=>d.right<=g.left || d.left>=g.right || d.bottom<=g.top || d.top>=g.bottom)));
})()`); got != "true" {
				t.Fatal("the bar overlaps a drawn sector name or blip label")
			}
			// The same blip at the rim (r 1): once it has stood still, a frame draws its body, and its label only inside the
			// rim and clear of the controls.
			p.read(strings.ReplaceAll(`(() => {
 const host=document.querySelector('#radar-overlay-probe'),canvas=host.querySelector('.radar-scope canvas'),proto=CanvasRenderingContext2D.prototype,arc=proto.arc,fill=proto.fill,clear=proto.clearRect;
 let last=null;window.__edge={frame:0,fills:[]};
 proto.clearRect=function(...a){if(this.canvas===canvas){window.__edge={frame:window.__edge.frame+1,fills:[]};window.__overlayDraws.splice(0,window.__overlayDraws.length,...window.__overlayDraws.filter(d=>d.text!=='corner agent'));}return clear.apply(this,a);};
 proto.arc=function(x,y,r,...a){if(this.canvas===canvas)last={x,y,r};return arc.call(this,x,y,r,...a);};
 proto.fill=function(...a){if(this.canvas===canvas&&last)window.__edge.fills.push(last);return fill.apply(this,a);};
 const stop=window.__overlayStop;window.__overlayStop=()=>{proto.arc=arc;proto.fill=fill;proto.clearRect=clear;stop();};
 const keys=['alpha','beta','gamma','delta','epsilon','zeta','eta','theta'].slice(0,__KEYS__);
 window.__overlayProbe.update([{id:window.__cornerId,sector:'alpha',r:1,tone:'warn',label:'corner agent',sub:'corner detail'}],keys.map(k=>({key:k,name:'sector '+k})),'Edge fixture');
 window.__still={};return 'ok';
})()`, "__KEYS__", keyCount))
			p.waitFor(`(() => { const s=window.__still,q=window.__overlayProbe.position(window.__cornerId),k=q?q.x.toFixed(2)+','+q.y.toFixed(2):''; s.n=k&&s.k===k?(s.n||0)+1:0; s.k=k; s.f=window.__edge.frame; return s.n>=3; })()`)
			p.waitFor(`window.__edge.frame>=window.__still.f+2 && window.__edge.fills.some(f=>{const q=window.__overlayProbe.position(window.__cornerId);return Math.hypot(f.x-q.x,f.y-q.y)<0.5&&Math.abs(f.r-4.5)<0.01;})`)
			if got := p.read(`(() => {
 const host=document.querySelector('#radar-overlay-probe'),scope=host.querySelector('.radar-scope').getBoundingClientRect(),groups=` + barRectsJS + `;
 const q=window.__overlayProbe.position(window.__cornerId),C=scope.width/2,R=Math.hypot(q.x-C,q.y-C)+0.5,labels=window.__overlayDraws.filter(d=>d.text==='corner agent');
 const clear=(d)=>groups.every((g)=>d.right<=g.left||d.left>=g.right||d.bottom<=g.top||d.top>=g.bottom);
 const inside=(d)=>[[d.left,d.top],[d.right,d.top],[d.left,d.bottom],[d.right,d.bottom]].every(([x,y])=>Math.hypot(x-C,y-C)<=R);
 return labels.every(d=>clear(d)&&inside(d))?'ok':JSON.stringify(labels);
})()`); got != "ok" {
				t.Fatal("the label of a blip at the rim runs past the rim or under the bar:", got)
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

// barAndCircle checks the bar against the circle the scope's canvas draws: its radius is half the square's side less 26 px
// (20 px under 420 px), within 0.5 px; no rectangle of the bar (the readout, each count, the controls' group and each control)
// comes within 8 px of the rim; a row and a rail lie wholly outside the square. It answers the bar's place and the
// controls' order too.
const barAndCircle = `(() => {
 const rim = window.__rim, canvas = document.querySelector('.radar-scope canvas');
 if (!rim) return {bad: ['the circle is not drawn yet']};
 const box = canvas.getBoundingClientRect(), cx = box.left + rim.x, cy = box.top + rim.x, bad = [];
 const s = document.querySelector('.radar-scope').getBoundingClientRect(), want = s.width / 2 - (s.width < 420 ? 20 : 26);
 if (Math.abs(rim.r - want) > 0.5) bad.push('the circle is ' + rim.r + ' px, the rule gives ' + want);
 for (const e of document.querySelectorAll('.radar-hud, .radar-hud-item:not([hidden]), .radar-hud-attention:not([hidden]), .radar-actions, .radar-actions button')) {
   const r = e.getBoundingClientRect();
   if (r.width === 0 || r.height === 0) continue;
   const nx = Math.max(r.left, Math.min(cx, r.right)), ny = Math.max(r.top, Math.min(cy, r.bottom));
   if (Math.hypot(cx - nx, cy - ny) < rim.r + 8 - 0.5) bad.push((e.getAttribute('aria-label') || e.className) + ' comes within 8 px of the rim');
 }
 const f = document.querySelector('.radar-frame'), dock = ['over', 'top', 'side'].find((k) => f.classList.contains('radar-dock-' + k)), b = document.querySelector('.radar-bar').getBoundingClientRect();
 if (dock === 'top' && b.bottom > s.top + 0.5) bad.push('the row is not above the square');
 if (dock === 'side' && b.right > s.left + 0.5) bad.push('the rail is not at the left of the square');
 const buttons = [...document.querySelectorAll('.radar-actions button:not([hidden])')];
 return {bad: bad.slice(0, 4), dock, order: buttons.map((b) => (b.getAttribute('aria-label') || b.className).replace(/,.*/, '')), group: document.querySelectorAll('.radar-actions').length};
})()`

// tabOrder presses Tab from the scope through the readout's counts, the more cue while it shows, and the controls, and says what
// each key landed on: "count" for a state's count, "more" for the cue, a control by its name, and "attention" for the attention
// count, the readout's first, whose name follows the rows of Needs attention. The order is the one the bar shows: the counts and the cue, then the controls,
// except on a rail, which has the controls above or beside the counts.
func (p *terminalPage) tabOrder() []string {
	p.t.Helper()
	counts, err := strconv.Atoi(p.read(`String(document.querySelectorAll('.radar-hud-item:not([hidden]), .radar-hud-attention:not([hidden])').length)`))
	if err != nil {
		p.t.Fatal(err)
	}
	controls, err := strconv.Atoi(p.read(`String(document.querySelectorAll('.radar-actions button:not([hidden])').length + document.querySelectorAll('.radar-hud-more:not([hidden])').length)`))
	if err != nil {
		p.t.Fatal(err)
	}
	p.read(`document.querySelector('.radar-scope').focus(); ''`)
	p.waitFor(`document.activeElement === document.querySelector('.radar-scope')`)
	var got []string
	for range counts + controls {
		p.read(`window.__tabFrom = document.activeElement, ''`)
		if err := chromedp.Do(p.ctx, chromedp.KeyEvent(kb.Tab)); err != nil {
			p.t.Fatal(err)
		}
		p.waitFor(`document.activeElement !== window.__tabFrom`)
		landed := p.read(`(() => { const a = document.activeElement; return a.classList.contains('radar-attention-toggle') ? 'attention' : a.classList.contains('radar-hud-item') ? 'count' : a.classList.contains('radar-hud-more') ? 'more' : a.closest('.radar-actions') ? (a.getAttribute('aria-label') || '').replace(/,.*/, '') : a.className; })()`)
		got = append(got, landed)
	}
	return got
}

// The bar keeps off the scope's circle: at a desk, phone upright and phone on its side, in normal and full-screen mode, on the
// Sessions and Work radars, with the options closed and open, the circle's radius is half the square's side less 26 px (20 px
// under 420 px) and no rectangle of the bar comes within 8 px of the rim. The bar is over the corners at 2560x1440, a row above
// the square at 390x844, and a rail at its left at 844x390 and at 1440x900, where the corners cannot hold the readout's full
// column clear of the circle; the row and the rail lie wholly outside the square. The controls are one group in the order Filters,
// Message sessions (Sessions Radar), Details and Full screen, the attention count leads the readout, and the tab order runs from the scope through the bar in the order it
// shows: the readout's counts and then the controls, or on a rail the controls and then the counts. With ATC_BROWSER_SHOTS set it keeps a screenshot of each, with the options closed and open.
func TestRadarControlsClearTheCircle(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	w.labd(t.Context())
	cookie := w.signIn()
	for _, size := range []struct {
		name          string
		width, height int64
		mobile        bool
		dock          string // the bar's place in normal mode, on Sessions
	}{{"wide", 2560, 1440, false, "over"}, {"desk", 1440, 900, false, "side"}, {"portrait", 390, 844, true, "top"}, {"landscape", 844, 390, true, "side"}} {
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
								Bad   []string
								Dock  string
								Order []string
								Group int
							}
							p.waitFor(`(` + barAndCircle + `).bad.length === 0 && ` + radarRuleHolds(page))
							p.waitFor("(" + radarControlSizes + ").length === 0")
							p.decode(barAndCircle, &got)
							if !full && page == "sessions" && got.Dock != size.dock {
								t.Errorf("%s %s: the bar is %s (want %s)", page, state, got.Dock, size.dock)
							}
							wantOrder := []string{"Filters", "Message sessions", "Details"}
							if page == "work" {
								wantOrder = []string{"Filters", "Details"}
							}
							// The group ends with Full screen; the attention count is not a control but the readout's first count.
							order := slices.Clone(got.Order)
							if n := len(order); got.Group != 1 || n != len(wantOrder)+1 || !slices.Equal(order[:len(wantOrder)], wantOrder) || !strings.HasSuffix(order[n-1], "ull screen") {
								t.Errorf("%s %s: the controls are %d group(s) in the order %v", page, state, got.Group, got.Order)
							}
							if !open {
								tabs := p.tabOrder()
								var more []string
								if slices.Contains(tabs, "more") {
									more = []string{"more"}
								}
								var lead []string
								if slices.Contains(tabs, "attention") {
									lead = []string{"attention"}
								}
								counts := slices.Concat(lead, slices.Repeat([]string{"count"}, len(tabs)-len(order)-len(more)-len(lead)))
								want := slices.Concat(counts, more, order)
								if got.Dock == "side" {
									want = slices.Concat(order, counts, more)
								}
								if len(counts) < 1 || !slices.Equal(tabs, want) {
									t.Errorf("%s %s: Tab from the scope lands on %v, not on %v, in the order the %s bar shows", page, state, tabs, want, got.Dock)
								}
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

// optionsFill reads how the open options fill the square: their top 8 px below the square's (B + 8 px under a bar over the
// corners), their height the square's less that and 8 px, or the room left in view below their top less 12 px (never under
// 120 px) when that is less; 10 px in from the square's sides; whether they scroll; and the contrast of their text over
// their translucent Night composited on Night.
const optionsFill = `(() => {
 const frame = document.querySelector('.radar-frame'), pop = document.querySelector('.radar-toolbar-controls');
 if (!pop || pop.hidden) return {bad: ['the options are not open']};
 const s = document.querySelector('.radar-scope').getBoundingClientRect(), o = pop.getBoundingClientRect(), bad = [];
 const top = frame.classList.contains('radar-dock-over') ? parseFloat(getComputedStyle(frame).getPropertyValue('--radar-b')) + 8 : 8;
 const vv = window.visualViewport, bottom = vv ? vv.offsetTop + vv.height : innerHeight;
 const want = Math.min(s.height - top - 8, Math.max(120, Math.floor(bottom - o.top - 12)));
 if (Math.abs(o.top - s.top - top) > 1) bad.push('top ' + (o.top - s.top) + ' px below the square, want ' + top);
 if (Math.abs(o.height - want) > 1) bad.push('height ' + o.height + ', want ' + want);
 if (Math.abs(o.left - s.left - 10) > 1 || Math.abs(s.right - o.right - 10) > 1) bad.push('not 10 px in from the square\'s sides');
 const bg = getComputedStyle(pop).backgroundColor.match(/[\d.]+/g).map(Number), alpha = bg.length > 3 ? bg[3] : 1;
 const night = [7, 11, 20], ink = getComputedStyle(pop).color.match(/[\d.]+/g).map(Number).slice(0, 3);
 const lum = (c) => c.map((v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); }).reduce((t, v, i) => t + [0.2126, 0.7152, 0.0722][i] * v, 0);
 // The scope's brightest stroke under the sheet: the sweep's teal, which the blur spreads; the text must read over it too.
 const over = (under) => under.map((v, i) => alpha * bg[i] + (1 - alpha) * v), contrast = (a, b) => (Math.max(lum(a), lum(b)) + 0.05) / (Math.min(lum(a), lum(b)) + 0.05);
 return {bad, translucent: alpha < 0.9 && alpha >= 0.6, contrast: Math.min(contrast(ink, over(night)), contrast(ink, over([77, 227, 193]))),
   scrolls: pop.scrollHeight > pop.clientHeight + 1, focused: document.activeElement === pop};
})()`

// The open options are an overlay that fills the square (G41), on a desk and a phone upright and on its side, light and
// dark, on the Sessions and Work radars: they take the focus when opened, fill the square's height (or the room left in
// view) and width, show the scope through a translucent Night with their text at AA contrast or more, and scroll only when
// their content is taller; on the Work radar on a desk an opened State list fits inside them without their scrolling; Escape closes
// the list first and then the options, and gives the focus back to Filters.
func TestRadarOptionsFillTheSquare(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	w.labd(t.Context())
	cookie := w.signIn()
	for _, run := range []struct {
		name          string
		width, height int64
		mobile        bool
	}{{"desk", 1440, 900, false}, {"portrait", 480, 860, true}, {"landscape", 1040, 420, true}} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(run.name+"-"+scheme, func(t *testing.T) {
				size := "desk"
				if run.mobile {
					size = "phone"
				}
				p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				viewport := chromedp.EmulateViewport(run.width, run.height)
				if run.mobile {
					viewport = chromedp.EmulateViewport(run.width, run.height, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3))
				}
				if err := chromedp.Do(p.ctx, viewport); err != nil {
					t.Fatal(err)
				}
				p.prefix = "radar-options-fill-" + run.name + "-" + scheme
				for _, page := range []string{"sessions", "work"} {
					url, mode := w.base+"/#/", `[data-view="radar"]`
					if page == "work" {
						url = w.base + "/#/projects/" + w.project.ID + "/work"
						mode = `[data-mode="radar"]`
					}
					p.navigate(url)
					p.waitFor(`document.querySelector('` + mode + `')`)
					p.read(`String(__browserClick(document.querySelector('` + mode + `')))`)
					p.waitFor(`document.querySelector('.radar-scope [role=option]') && document.fonts.status === 'loaded'`)
					p.read(`(() => { const t = document.querySelector('.radar-toolbar-toggle'); if (t.getAttribute('aria-expanded') === 'true') __browserClick(t); return ''; })()`)
					p.waitFor(`document.querySelector('.radar-toolbar-controls').hidden`)
					p.read(`String(__browserClick(document.querySelector('.radar-toolbar-toggle')))`)
					p.waitForToolbarLayout(`(` + optionsFill + `).bad.length === 0`)
					var got struct {
						Bad         []string
						Translucent bool
						Contrast    float64
						Scrolls     bool
						Focused     bool
					}
					p.decode(optionsFill, &got)
					if !got.Focused || !got.Translucent || got.Contrast < 4.5 {
						t.Errorf("%s: focused %v, translucent %v, text at %.2f:1; want the focus in the options, a translucent sheet, AA text", page, got.Focused, got.Translucent, got.Contrast)
					}
					// On a desk the options' content is shorter than the square: no scroll inside.
					if run.name == "desk" && got.Scrolls {
						t.Errorf("%s: the options scroll on a desk, where their content fits the square", page)
					}
					p.shoot(page)
					if page == "work" && run.name == "desk" {
						// The State list opens inside the options, which hold it without scrolling (on a phone the list opens in
						// place, taller than the square, and the options scroll as they should).
						p.read(`String(__browserClick(document.querySelector('.radar-toolbar-controls [data-filter=state] summary')))`)
						p.waitFor(`document.querySelector('.radar-toolbar-controls [data-filter=state]').open`)
						if got := p.read(`(() => { const pop = document.querySelector('.radar-toolbar-controls'), o = pop.getBoundingClientRect(), l = pop.querySelector('[data-filter=state] .multi-select-pop').getBoundingClientRect();
							return String(l.bottom <= o.bottom + 1 && l.top >= o.top - 1 && pop.scrollHeight <= pop.clientHeight + 1); })()`); got != "true" {
							t.Errorf("the open State list does not fit inside the options without their scrolling")
						}
						p.shoot("work-state-list")
						p.read(`document.querySelector('.radar-toolbar-controls [data-filter=state] summary').focus(), ''`)
						p.keys("\x1b")
						p.waitFor(`!document.querySelector('.radar-toolbar-controls [data-filter=state]').open && !document.querySelector('.radar-toolbar-controls').hidden`)
					}
					// Escape inside the options closes them and gives the focus back to Filters, which opened them.
					p.read(`document.querySelector('.radar-toolbar-controls').focus(), ''`)
					p.keys("\x1b")
					p.waitFor(`document.querySelector('.radar-toolbar-controls').hidden && document.activeElement === document.querySelector('.radar-toolbar-toggle') && document.querySelector('.radar-toolbar-toggle').getAttribute('aria-expanded') === 'false'`)
				}
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}
