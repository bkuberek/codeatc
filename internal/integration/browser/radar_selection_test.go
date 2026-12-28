//go:build browser

package browser

import (
	"context"
	"encoding/binary"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestRadarClickPinsSelection(t *testing.T) {
	path := chromium(t)
	// The radar places a blip at an angle the hash of its ID fixes. With random lane IDs, the sessions radar drew its
	// three blips within 45 px of each other in about one run in a hundred on a phone, and the test had no two blips
	// to tell apart. The same IDs in every run draw the same radar.
	w := newWorkWorld(t, store.WithIDGenerator(fixedIDs()))
	w.seed(t.TempDir())
	w.labd(t.Context())
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		for _, page := range []string{"sessions", "work"} {
			t.Run(size+"-"+page, func(t *testing.T) {
				p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, size, "dark", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "g14-" + size + "-" + page
				if err := chromedp.Do(p.ctx, chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
					_, err := cdp.Call(ctx, target, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: "reduce"}, {Name: "prefers-color-scheme", Value: "dark"}}})
					return err
				})); err != nil {
					t.Fatal(err)
				}
				url, toggle := w.base+"/#/", `[data-view="radar"]`
				if page == "work" {
					url = w.base + "/#/projects/" + w.project.ID + "/work"
					toggle = `[data-mode="radar"]`
				}
				p.navigate(url)
				p.waitFor(`document.querySelector('` + toggle + `')`)
				// Capture the page's adapter data, then use its stable reduced-motion geometry.
				p.read(`(()=>{const arc=CanvasRenderingContext2D.prototype.arc,clear=CanvasRenderingContext2D.prototype.clearRect;CanvasRenderingContext2D.prototype.arc=function(x,y,r,...rest){if(x===y&&x>30&&r>30&&rest[1]-rest[0]>=6.28&&(!window.__rim||r>window.__rim.r))window.__rim={x:x,r:r};return arc.call(this,x,y,r,...rest);};CanvasRenderingContext2D.prototype.clearRect=function(...args){if(!this.canvas.isConnected)window.__rim=null;return clear.apply(this,args);};const create=LabRadar.scope;LabRadar.scope=function(opts){const scope=create(opts),update=scope.update;window.__radarScope=scope;scope.update=function(blips){window.__radarBlips=blips;return update.apply(scope,arguments);};return scope;};return 'ok';})()`)
				p.read(`String(__browserClick(document.querySelector('` + toggle + `')))`)
				p.waitFor(`window.__radarBlips && window.__rim && document.querySelectorAll('.radar-scope [role=option]').length>1`)
				if got := p.read(`(()=>{
      // Each blip where the scope draws it, clear of the others (console-api.md, "A blip", No overlap).
      const canvas=document.querySelector('.radar-scope canvas'),c=__rim.x;
      const points=__radarBlips.map(b=>{const q=__radarScope.position(b.id);return q&&{id:b.id,x:q.x,y:q.y};}).filter(Boolean);
      const a=points.find(p=>Math.hypot(p.x-c,p.y-c)>40),b=a&&points.find(p=>Math.hypot(p.x-a.x,p.y-a.y)>45);window.__points=[a,b];window.__initialHash=location.hash;
      if(!b)return 'no two blips 45 px apart: '+JSON.stringify(points);
      window.__fire=function(index,type,pointer='mouse'){const rect=canvas.getBoundingClientRect(),p=index<0?{x:2,y:2}:__radarScope.position(__points[index].id)||__points[index],init={bubbles:true,clientX:rect.left+p.x,clientY:rect.top+p.y,pointerType:pointer};canvas.dispatchEvent(type==='click'?new MouseEvent(type,init):new PointerEvent(type,init));};
      // Session options say handles rather than lane IDs; use the adapter's option ID instead.
      window.__selected=function(index){return document.querySelector('.radar-scope').getAttribute('aria-activedescendant')===__radarBlips.find(b=>b.id===__points[index].id).optionId;};
      return 'ok';
    })()`); got != "ok" {
					t.Fatal(got)
				}
				p.read(`__fire(0,'pointermove'); 'ok'`)
				p.waitFor(`__selected(0) && !document.querySelector('.radar-card').classList.contains('hidden')`)
				p.read(`__fire(-1,'pointerleave'); 'ok'`)
				p.waitFor(`!document.querySelector('.radar-scope').hasAttribute('aria-activedescendant') && document.querySelector('.radar-card').classList.contains('hidden')`)
				pointer := "mouse"
				if size == "phone" {
					pointer = "touch"
				}
				p.read(`__fire(0,'pointerdown','` + pointer + `'); __fire(0,'click','` + pointer + `'); 'ok'`)
				p.waitFor(`__selected(0) && location.hash===__initialHash && !document.querySelector('dialog[open]')`)
				p.read(`__fire(0,'click','` + pointer + `'); __fire(1,'pointermove'); __fire(-1,'pointerleave'); 'ok'`)
				p.waitFor(`__selected(0) && location.hash===__initialHash && !document.querySelector('dialog[open]')`)
				p.shoot("pinned")
				p.read(`__fire(1,'click','` + pointer + `'); 'ok'`)
				p.waitFor(`__selected(1) && location.hash===__initialHash && !document.querySelector('dialog[open]')`)
				p.read(`__fire(-1,'click'); 'ok'`)
				p.waitFor(`!document.querySelector('.radar-scope').hasAttribute('aria-activedescendant') && !document.querySelector('.radar-scope [aria-selected=true]')`)
				p.read(`__fire(0,'click'); document.querySelector('.radar-scope').dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true})); 'ok'`)
				p.waitFor(`!document.querySelector('.radar-scope').hasAttribute('aria-activedescendant')`)
				p.read(`__fire(0,'pointermove'); 'ok'`)
				p.waitFor(`__selected(0)`)
				p.read(`__fire(0,'click'); document.querySelector('.radar-scope').dispatchEvent(new KeyboardEvent('keydown',{key:' ',bubbles:true}));document.querySelector('.radar-scope').dispatchEvent(new KeyboardEvent('keyup',{key:' ',bubbles:true})); 'ok'`)
				p.waitFor(`location.hash===__initialHash && !document.querySelector('dialog[open]')`)
				p.read(`String(__browserClick(document.querySelector('.radar-open')))`)
				if page == "work" {
					p.waitFor(`document.querySelector('dialog.work-sheet[open]')`)
					p.read(`document.querySelector('dialog.work-sheet').close(); 'ok'`)
					p.read(`(()=>{const scope=document.querySelector('.radar-scope');scope.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',bubbles:true}));scope.dispatchEvent(new KeyboardEvent('keyup',{key:'Enter',bubbles:true}));return 'ok';})()`)
					p.waitFor(`document.querySelector('dialog.work-sheet[open]')`)
				} else {
					p.waitFor(`location.hash.startsWith('#/sessions/') && !document.querySelector('.radar-scope')`)
				}
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}

// fixedIDs returns a store's ID generator that gives the same ULIDs in every run, in the order they are made: the nth
// is stamped n milliseconds after a fixed time, with entropy mixed from n (splitmix64), so that the hashes of
// consecutive IDs, and the angles of their blips, are not neighbours.
func fixedIDs() func() string {
	var mu sync.Mutex
	var n uint64
	at := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		n++
		z := n * 0x9e3779b97f4a7c15
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		z ^= z >> 31
		var entropy [protocol.ULIDEntropy]byte
		binary.BigEndian.PutUint64(entropy[protocol.ULIDEntropy-8:], z)
		return protocol.EncodeULID(at+int64(n), entropy)
	}
}
