//go:build browser

package browser

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/notifications"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

func TestNotificationsSettingsAndDevices(t *testing.T) {
	path := chromium(t)
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 1000}, {"phone", 390, 844}} {
		t.Run(size.name, func(t *testing.T) {
			w := newWorld(t, notifications.New())
			cookie := w.signIn()
			var deliveries atomic.Int32
			fake := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, r *http.Request) {
				deliveries.Add(1)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"event_id":"$example"}`))
			}))
			t.Cleanup(fake.Close)
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox, chromedp.WindowSize(int(size.width), int(size.height)))
			alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer cancelAlloc()
			browser, cancelBrowser := chromedp.NewContext(alloc)
			defer cancelBrowser()
			ctx, cancel := context.WithTimeout(browser, 60*time.Second)
			defer cancel()
			httpOnly := true
			err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
				_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			}), chromedp.Navigate(w.base+"/#/settings"), chromedp.WaitVisible(chromedp.CSS(".notifications h2")))
			if err != nil {
				t.Fatal(err)
			}
			eval := func(js string) {
				t.Helper()
				if _, err := chromedp.Run(ctx, chromedp.Evaluate[any](js)); err != nil {
					t.Fatal(err)
				}
			}
			wait := func(js string) {
				t.Helper()
				if err := chromedp.Do(ctx, chromedp.Poll[chromedp.Void](js)); err != nil {
					body, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`document.body.innerText`))
					t.Fatalf("%v\n%s", err, body)
				}
			}
			// Fill the public typed form and send Test to the local fake destination only.
			eval(`Array.from(document.querySelectorAll('.notifications button')).find(b=>(b.getAttribute('aria-label') || b.textContent)==='Add destination').click()`)
			wait(`!!document.querySelector('.notification-editor') && !Array.from(document.querySelectorAll('.notification-editor label')).find(l=>l.textContent==='Include console link').querySelector('input').checked && document.querySelector('.notification-editor').textContent.includes('shares its hostname')`)
			secret := make([]byte, 32)
			if _, err := rand.Read(secret); err != nil {
				t.Fatal(err)
			}
			eval(fmt.Sprintf(`(()=>{const f=document.querySelector('.notification-editor');f.querySelector('[aria-label="Destination label"]').value='Example bridge';const p=f.querySelector('select');p.value='webhook';p.dispatchEvent(new Event('change'));f.querySelector('[aria-label="Destination URL"]').value=%q;f.querySelector('[aria-label="Signing secret"]').value=%q;Array.from(f.querySelectorAll('label')).find(l=>l.textContent.includes('Allow this host')).querySelector('input').checked=true;f.requestSubmit()})()`, fake.URL, base64.RawURLEncoding.EncodeToString(secret)))
			wait(`Array.from(document.querySelectorAll('.notification-destination h3')).some(e=>e.textContent==='Example bridge')`)
			eval(`document.querySelector('.notification-destination').scrollIntoView({block:'center'});Array.from(document.querySelectorAll('.notification-destination button')).find(b=>(b.getAttribute('aria-label') || b.textContent)==='Test').click()`)
			wait(`document.body.innerText.includes('Test accepted by provider')`)
			if deliveries.Load() != 1 {
				t.Fatalf("fake deliveries=%d", deliveries.Load())
			}
			// Register a generated fake browser subscription. No permission or real push service is used.
			pushKey, err := ecdh.P256().GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			auth := make([]byte, 16)
			if _, err := rand.Read(auth); err != nil {
				t.Fatal(err)
			}
			eval(fmt.Sprintf(`fetch('/v1/notifications/devices',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({label:'Example phone',subscription:{endpoint:'https://fcm.googleapis.com/fcm/send/example-alpha',keys:{p256dh:%q,auth:%q}}})}).then(r=>{if(!r.ok)throw new Error('device registration failed');location.hash='#/settings';LabNotifications.render(document.querySelector('.notifications').parentElement);document.querySelector('.notifications').remove()})`, base64.RawURLEncoding.EncodeToString(pushKey.PublicKey().Bytes()), base64.RawURLEncoding.EncodeToString(auth)))
			wait(`Array.from(document.querySelectorAll('.notification-device strong')).some(e=>e.textContent==='Example phone')`)
			wait(`document.documentElement.scrollWidth<=innerWidth+1`)
			shot := func(name, selector string) {
				t.Helper()
				dir := os.Getenv("ATC_N3_SHOTS")
				if dir == "" {
					dir = os.Getenv("ATC_N2_SHOTS")
				}
				if dir == "" {
					return
				}
				if err := os.MkdirAll(dir, 0755); err != nil {
					t.Fatal(err)
				}
				eval(`document.querySelector(` + fmt.Sprintf("%q", selector) + `).scrollIntoView({block:'start'})`)
				wait(`document.getAnimations().every(a=>a.playState!=='running') && !document.querySelector('.toast')`)
				png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(filepath.Join(dir, "notifications-"+size.name+"-"+name+".png"), png, 0644); err != nil {
					t.Fatal(err)
				}
			}
			shot("settings", ".notifications")
			shot("devices", ".notification-devices")
			for _, provider := range []string{"pushover", "gotify", "matrix", "email"} {
				eval(`Array.from(document.querySelectorAll('.notifications button')).find(b=>(b.getAttribute('aria-label')||b.textContent)==='Add destination').click()`)
				eval(fmt.Sprintf(`(()=>{const f=document.querySelector('.notification-editor'),p=f.querySelector('select'); p.value=%q;p.dispatchEvent(new Event('change'));f.querySelector('[aria-label="Destination label"]').value='Example '+p.value;})()`, provider))
				wait(`!!document.querySelector('.notification-editor [role="status"]') && document.documentElement.scrollWidth<=innerWidth+1 && Array.from(document.querySelectorAll('.notification-editor [hidden]')).every(e=>getComputedStyle(e).display==='none')`)
				shot(provider+"-editor", ".notification-editor")
				eval(fmt.Sprintf(`(()=>{const f=document.querySelector('.notification-editor');f.querySelector('[aria-label="Destination URL"]').value=%q;f.querySelector('[aria-label="Access token"]').value='example-token';const set=(key,value)=>f.querySelector('[aria-label="'+key+'"]').value=value;
                if(%q==='pushover'){f.querySelector('[aria-label="Destination URL"]').value='';set('Pushover user / group key','example-user')}
                if(%q==='matrix')set('Matrix room ID','!alpha:example.com');
                if(%q==='email'){set('SMTP username','example');set('SMTP app password','example-app-password');set('Sender mailbox','alerts@example.com');set('Recipient mailbox','owner@example.com');f.querySelector('[aria-label="Destination URL"]').value='smtp://smtp.example.com:587'}
                if(['gotify','matrix'].includes(%q)){const input=Array.from(f.querySelectorAll('label')).find(l=>l.textContent.includes('Allow this host')).querySelector('input');input.checked=true;input.dispatchEvent(new Event('change'))}
                f.requestSubmit()})()`, fake.URL, provider, provider, provider, provider))
				wait(fmt.Sprintf(`!document.querySelector('.notification-editor') && Array.from(document.querySelectorAll('.notification-destination h3')).some(e=>e.textContent===%q)`, "Example "+provider))
				if provider == "gotify" || provider == "matrix" {
					eval(fmt.Sprintf(`(()=>{const article=Array.from(document.querySelectorAll('.notification-destination')).find(a=>a.querySelector('h3').textContent===%q);article.scrollIntoView({block:'center'});Array.from(article.querySelectorAll('button')).find(b=>(b.getAttribute('aria-label')||b.textContent)==='Test').click()})()`, "Example "+provider))
					wait(fmt.Sprintf(`Array.from(document.querySelectorAll('.notification-destination')).find(a=>a.querySelector('h3').textContent===%q).innerText.includes('Last result: accepted')`, "Example "+provider))
				}
				eval(fmt.Sprintf(`(()=>{const article=Array.from(document.querySelectorAll('.notification-destination')).find(a=>a.querySelector('h3').textContent===%q);Array.from(article.querySelectorAll('button')).find(b=>(b.getAttribute('aria-label')||b.textContent)==='Edit').click()})()`, "Example "+provider))
				wait(`Array.from(document.querySelectorAll('.notification-editor input[type="password"]')).every(i=>i.value==='')`)
				eval(`Array.from(document.querySelectorAll('.notification-editor button')).find(b=>(b.getAttribute('aria-label')||b.textContent)==='Cancel').click()`)
			}
			shot("channels", ".notifications")
			eval(`Array.from(document.querySelectorAll('.notification-device button')).find(b=>(b.getAttribute('aria-label') || b.textContent)==='Revoke device').click()`)
			wait(`document.body.innerText.includes('No devices registered.')`)
			// Exercise recovery presentation and both confirmation outcomes without touching real services.
			eval(`window.originalNotificationRequest=LabAPI.notificationRequest;window.resetCalls=0;window.confirmReset=false;window.confirm=()=>window.confirmReset;LabAPI.notificationRequest=function(method,suffix,body){if(suffix==='/reset'){if(body.confirm!==true)throw new Error('confirmation missing');window.resetCalls++;return Promise.resolve({})}return window.originalNotificationRequest(method,suffix,body).then(state=>{if(method==='GET'&&suffix==='')state.key_unavailable=window.resetCalls===0;return state})};var panel=document.querySelector('.notifications'),parent=panel.parentElement;panel.remove();LabNotifications.render(parent)`)
			wait(`document.querySelector('.notifications [role="alert"]')?.textContent.includes('key_unavailable') && !document.querySelector('.notification-editor')`)
			shot("key-unavailable", ".notifications")
			eval(`Array.from(document.querySelectorAll('.notifications button')).find(b=>b.textContent==='Reset notifications').click()`)
			wait(`window.resetCalls===0 && document.querySelector('.notifications [role="alert"]')?.textContent.includes('key_unavailable')`)
			eval(`window.confirmReset=true;Array.from(document.querySelectorAll('.notifications button')).find(b=>b.textContent==='Reset notifications').click()`)
			wait(`window.resetCalls===1 && !document.querySelector('.notifications [role="alert"]') && Array.from(document.querySelectorAll('.notifications button')).some(b=>(b.getAttribute('aria-label')||b.textContent)==='Add destination')`)

		})
	}
}
