//go:build browser

package browser

import (
	"context"
	"fmt"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

func TestTerminalLinks(t *testing.T) {
	path := chromium(t)
	w := newTerminalWorld(t, `"terminals"`)
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				p := w.openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "terminal-links-" + size + "-" + scheme
				if err := chromedp.Do(p.ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: `
      Object.defineProperty(window, 'Terminal', {configurable:true, set(C) {
        Object.defineProperty(window, 'Terminal', {value: class extends C { constructor(...args) {super(...args); window.linkTerm=this;} }});
      }});
      window.opened=[]; window.open=(...args)=>window.opened.push(args);`})
					return err
				})); err != nil {
					t.Fatal(err)
				}
				for _, mode := range []string{"", "&ro=1"} {
					p.navigate(w.base + "/terminal?lane=" + w.session.LaneID + mode)
					p.waitFor(`document.querySelector('.term-title')`)

					p.waitFor(`window.linkTerm && window.linkTerm.element && document.querySelector('.term-title').textContent.includes('beta')`)
					p.read(`String(linkTerm.write('\x1b[2J\x1b[Hhttps://example.test/pr/42\r\n\x1b]8;;https://example.test/review\x07Review changes\x1b]8;;\x07\r\nwww.example.test\r\n\x1b]8;;javascript:alert(1)\x07Unsafe\x1b]8;;\x07',()=>window.linksReady=true))`)
					p.waitFor(`window.linksReady`)
					for i, want := range []string{"https://example.test/pr/42", "https://example.test/review", "https://www.example.test/"} {
						// Resolve and activate through xterm's real linkifier at the center of the second cell.
						script := fmt.Sprintf(`(() => { const el=linkTerm.element.querySelector('.xterm-screen'), b=el.getBoundingClientRect();
       window.linkPoint={x:b.left+b.width/linkTerm.cols*1.5,y:b.top+b.height/linkTerm.rows*(%d+0.5)};
       el.dispatchEvent(new MouseEvent('mousemove',{bubbles:true,clientX:linkPoint.x,clientY:linkPoint.y})); return 'ok'; })()`, i)
						p.read(script)
						p.waitFor(`linkTerm.element.querySelector('.xterm-screen').classList.contains('xterm-cursor-pointer')`)
						if size == "desk" {
							p.read(`(() => { for (const type of ['mousedown','mouseup']) linkTerm.element.querySelector('.xterm-screen').dispatchEvent(new MouseEvent(type,{bubbles:true,clientX:linkPoint.x,clientY:linkPoint.y,button:0})); return 'ok'; })()`)
						} else {
							p.read(`(() => { const el=linkTerm.element, t=new Touch({identifier:1,target:el,clientX:linkPoint.x,clientY:linkPoint.y}); el.dispatchEvent(new TouchEvent('touchstart',{bubbles:true,touches:[t],changedTouches:[t]})); window.linkTouch=t; return 'ok'; })()`)
							// A held finger remains a link; wait on an observed duration rather than a fixed sleep.
							if i == 1 {
								p.read(`String(window.heldAt=Date.now())`)
								p.waitFor(`Date.now()-window.heldAt >= 550`)
							}
							p.read(`String(linkTerm.element.dispatchEvent(new TouchEvent('touchend',{bubbles:true,cancelable:true,touches:[],changedTouches:[window.linkTouch]})))`)
						}
						p.waitFor(fmt.Sprintf(`opened.length === %d`, i+1))
						if got := p.read(fmt.Sprintf(`opened[%d].join('|')`, i)); got != want+"|_blank|noopener,noreferrer" {
							t.Fatal(got)
						}
					}
					p.shoot(map[bool]string{true: "readonly", false: "control"}[mode != ""])
					if errs := p.errs(); len(errs) > 0 {
						t.Fatal(errs)
					}
				}
			})
		}
	}
}
