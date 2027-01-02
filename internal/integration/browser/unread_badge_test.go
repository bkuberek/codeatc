//go:build browser

package browser

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// badgeSpy records the page's Badging API calls in window.badges (a set is its count, a clear 0), so the test sees
// them whether or not the browser shows a badge.
const badgeSpy = `Object.defineProperty(Navigator.prototype, 'setAppBadge', {configurable: true, value: function (n) { (window.badges = window.badges || []).push(n); return Promise.resolve(); }});
Object.defineProperty(Navigator.prototype, 'clearAppBadge', {configurable: true, value: function () { (window.badges = window.badges || []).push(0); return Promise.resolve(); }});`

// TestTheUnreadCountShowsOnTheTabAndIcon proves that the tab's title, the favicon and the app badge follow the inbox's
// unread count, that the unread_badge setting turns all three off and on again from Settings, and that reading the
// inbox clears them (console-api.md, "Web UI"; notifications.md, "The unread count outside the page"). With
// ATC_BROWSER_SHOTS set it keeps screenshots of the Settings row and of the favicon with its dot in both schemes.
func TestTheUnreadCountShowsOnTheTabAndIcon(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	for i := range 12 {
		if err := w.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
			seq, err := tx.NextSenderSeq(ctx, store.FromSystem, store.SystemActor.ID)
			if err != nil {
				return err
			}
			_, _, err = tx.CreateMessage(ctx, store.NewMessage{Address: protocol.AddressOwner, FromKind: store.FromSystem,
				FromID: store.SystemActor.ID, SenderSeq: seq, Kind: store.MsgNotice, Body: fmt.Sprintf("Notice %d about example/repo.", i+1)})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	unread, err := w.st.CountInboxUnread(ctx)
	if err != nil || unread < 12 {
		t.Fatalf("unread = %d, %v", unread, err)
	}
	n := strconv.Itoa(unread)
	cookie := w.signIn()
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
	alloc, cancelAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelAlloc()
	browser, cancelBrowser := chromedp.NewContext(alloc)
	defer cancelBrowser()
	bctx, cancel := context.WithTimeout(browser, 90*time.Second)
	defer cancel()
	scheme := func(name string) chromedp.Action[chromedp.Void] {
		return chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
			_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
				Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: name}}})
			return err
		})
	}
	httpOnly := true
	if err := chromedp.Do(bctx, chromedp.EmulateViewport(1280, 900), scheme("light"), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		if _, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: badgeSpy}); err != nil {
			return err
		}
		_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
			Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
		return err
	}), chromedp.Navigate(w.base+"/#/")); err != nil {
		t.Fatal(err)
	}
	wait := bindPoll(bctx, t)
	run := func(js string) {
		t.Helper()
		if _, err := chromedp.Run(bctx, evaluate[any](js)); err != nil {
			t.Fatalf("%s: %v", js, err)
		}
	}
	// icons is true when every icon link shows the dot with text (a data: SVG), or its own file for "".
	icons := func(text string) string {
		if text == "" {
			return `(()=>{const l=[...document.querySelectorAll('link[rel~="icon"]')]; return l.length===2 && l[0].getAttribute('href')==='/ui/brand/favicon.svg' && l[0].type==='image/svg+xml' && l[1].getAttribute('href')==='/ui/brand/favicon-32.png' && l[1].type==='image/png' && l[1].getAttribute('sizes')==='32x32'})()`
		}
		return `(()=>{const l=[...document.querySelectorAll('link[rel~="icon"]')]; return l.length===2 && l.every(x=>x.type==='image/svg+xml' && !x.hasAttribute('sizes') && x.href.startsWith('data:image/svg+xml,') && decodeURIComponent(x.href.slice(19)).includes('>` + text + `</text></svg>'))})()`
	}
	lastBadge := func(v int) string { return fmt.Sprintf(`(window.badges||[]).at(-1)===%d`, v) }
	box := `document.querySelector('input[data-focus-key="unread-badge"]')`
	// toggle flips the box and saves in one task, so a redraw of the panel between the two (a live refresh of Settings)
	// cannot drop the change.
	toggle := `(()=>{const b=` + box + `; b.click(); [...b.closest('.panel').querySelectorAll('button.btn.primary')].find(x=>x.textContent==='Save').click()})()`

	// On: the title leads with the count, the favicon has the dot (9+ past 9) and the app badge has the count.
	wait(`document.title===` + jsQuoted("("+n+") Sessions · CodeATC"))
	wait(icons("9+"))
	wait(lastBadge(unread))
	if shots != "" {
		for _, s := range []string{"light", "dark"} {
			if err := chromedp.Do(bctx, scheme(s)); err != nil {
				t.Fatal(err)
			}
			run(`(()=>{document.getElementById('shot-icon')?.remove(); const i=new Image(256,256); i.id='shot-icon'; i.style.cssText='position:fixed;top:24px;right:24px;z-index:99;background:Canvas;padding:16px;border:1px solid GrayText;border-radius:12px';
				i.src=document.querySelector('link[rel~="icon"]').href; document.body.appendChild(i)})()`)
			wait(`document.getElementById('shot-icon').complete && document.getElementById('shot-icon').naturalWidth>0`)
			png, err := chromedp.Run(bctx, chromedp.Screenshot(chromedp.CSS("#shot-icon")))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(shots, "unread-favicon-"+s+".png"), png, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		run(`document.getElementById('shot-icon').remove()`)
		if err := chromedp.Do(bctx, scheme("light")); err != nil {
			t.Fatal(err)
		}
	}

	// Off from Settings: no count in the title, the plain favicon and no badge, though the inbox is still unread.
	run(`location.hash='#/settings'`)
	wait(box + `?.checked===true`)
	wait(`document.title===` + jsQuoted("("+n+") Settings · CodeATC"))
	if shots != "" {
		run(box + `.closest('.field').scrollIntoView({block:'center',behavior:'instant'})`)
		png, err := chromedp.Run(bctx, chromedp.CaptureScreenshot())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(shots, "unread-setting.png"), png, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run(toggle)
	wait(`document.title==='Settings · CodeATC'`)
	wait(icons(""))
	wait(lastBadge(0))
	wait(box + `?.checked===false`)
	if s, err := w.st.GetSettings(ctx); err != nil || s.UnreadBadge {
		t.Fatalf("stored setting = %+v, %v; want off", s, err)
	}

	// On again: all three come back.
	run(toggle)
	wait(`document.title===` + jsQuoted("("+n+") Settings · CodeATC"))
	wait(icons("9+"))
	wait(lastBadge(unread))

	// The console's notices hidden from the Inbox (notices_in_inbox off): the count leaves them out, though they stay
	// unread; shown again, they count.
	notices := `document.querySelector('input[data-focus-key="notices-in-inbox"]')`
	flip := `(()=>{const b=` + notices + `; b.click(); [...b.closest('.panel').querySelectorAll('button.btn.primary')].find(x=>x.textContent==='Save').click()})()`
	wait(notices + `?.checked===true`)
	run(flip)
	// Only what is not a notice of the console still counts.
	shown := unread - 12
	if shown == 0 {
		wait(`document.title==='Settings · CodeATC'`)
		wait(icons(""))
	} else {
		wait(`document.title===` + jsQuoted("("+strconv.Itoa(shown)+") Settings · CodeATC"))
	}
	if left, err := w.st.CountInboxUnread(ctx); err != nil || left != unread {
		t.Fatalf("unread in the store with the notices hidden = %d, %v; want %d", left, err, unread)
	}
	wait(notices + `?.checked===false`)
	run(flip)
	wait(`document.title===` + jsQuoted("("+n+") Settings · CodeATC"))
	wait(icons("9+"))

	// Reading the inbox clears them: the notices are read once their digest opens.
	run(`location.hash='#/inbox'`)
	wait(`!!document.querySelector('.ib-digest-head')`)
	run(`__browserClick(document.querySelector('.ib-digest-head'))`)
	wait(`document.title.endsWith(' · CodeATC') && !document.title.startsWith('(') && document.title.startsWith('Inbox')`)
	wait(icons(""))
	wait(lastBadge(0))
	if left, err := w.st.CountInboxUnread(ctx); err != nil || left != 0 {
		t.Fatalf("unread after reading = %d, %v", left, err)
	}
}
