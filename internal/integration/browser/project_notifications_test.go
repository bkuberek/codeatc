//go:build browser

package browser

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

func TestProjectNotificationsBelongToSettings(t *testing.T) {
	path := chromium(t)
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 1000}, {"phone", 390, 844}} {
		t.Run(size.name, func(t *testing.T) {
			w := newWorkWorld(t)
			w.seed(t.TempDir())
			cookie := w.signIn()
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
			alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer stopAlloc()
			browser, stopBrowser := chromedp.NewContext(alloc)
			defer stopBrowser()
			ctx, cancel := context.WithTimeout(browser, 60*time.Second)
			defer cancel()
			httpOnly := true
			if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
				_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			}), chromedp.Navigate(w.base+"/#/projects/"+w.project.ID)); err != nil {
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
				pollCtx, stopPoll := context.WithTimeout(ctx, 15*time.Second)
				defer stopPoll()
				if err := chromedp.Do(pollCtx, chromedp.Poll[chromedp.Void](js)); err != nil {
					state, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`JSON.stringify({hash:location.hash,name:document.querySelector('[name="name"]')?.value,original:window.projectName,save:document.querySelector('.settings-save')?.className,current:document.querySelector('.settings-nav [aria-current]')?.dataset.section,inheritance:document.querySelector('.notification-inheritance')?.textContent,notification:document.querySelector('#settings-notifications')?.getBoundingClientRect().toJSON()})`))
					t.Fatalf("%s: %v; %s", js, err, state)
				}
			}
			wait(`document.querySelector('.notification-summary')?.textContent === 'global defaults' && !document.querySelector('main .notifications')`)
			eval(`document.querySelector('.notification-summary').click()`)
			wait(`document.querySelector('#settings-notifications .notification-inheritance')?.textContent === 'Inherits global defaults.' && document.querySelector('.settings-nav [aria-current]')?.dataset.section === 'notifications'`)
			layout, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`(()=>{let p=document.querySelector('#settings-notifications'),f=p.querySelector('.settings-form');return p.classList.contains('panel') && p.querySelector('h2').textContent==='Notifications' && !!p.querySelector('.help') && !p.querySelector('form') && f.closest('form').classList.contains('project-settings-form') && getComputedStyle(f).gridTemplateColumns.split(' ').length===(innerWidth<=720?1:2) && document.documentElement.scrollWidth<=innerWidth && (innerWidth>720 || (()=>{let a=document.querySelector('.settings-nav [aria-current]').getBoundingClientRect(),n=document.querySelector('.settings-nav').getBoundingClientRect();return a.left>=n.left && a.right<=n.right})())})()`))
			if err != nil || !layout {
				t.Fatalf("notification panel layout = %v, %v", layout, err)
			}
			eval(`var n=document.querySelector('.project-settings-form [name="name"]');window.projectName=n.value;n.value='Example draft';n.dispatchEvent(new Event('input',{bubbles:true}));var label=Array.from(document.querySelectorAll('#settings-notifications label')).find(l=>l.textContent.includes('Operational notices'));label.querySelector('input').checked=true;label.querySelector('input').dispatchEvent(new Event('change',{bubbles:true}));Array.from(document.querySelectorAll('#settings-notifications button')).find(b=>b.textContent==='Save notification choices').click()`)
			wait(`document.querySelector('#settings-notifications .notification-inheritance')?.textContent === 'Custom choices for this project.'`)
			wait(`document.querySelector('[name="name"]').value==='Example draft' && document.querySelector('.settings-save [role="status"]').textContent === '1 unsaved change'`)
			eval(`document.querySelector('#settings-notifications .notification-content').addEventListener('keydown',function(e){if(e.key==='Enter')window.notificationEnterPrevented=e.defaultPrevented})`)
			if err := chromedp.Do(ctx, chromedp.Focus(`#settings-notifications [aria-label="Quiet hours time zone"]`), chromedp.KeyEvent(kb.Enter)); err != nil {
				t.Fatal(err)
			}
			wait(`window.notificationEnterPrevented === true && document.querySelector('.settings-save [role="status"]').textContent === '1 unsaved change'`)
			rules, err := w.st.NotificationRules(t.Context())
			if err != nil || !slices.Contains(rules[w.project.ID].Kinds, "notice") {
				t.Fatalf("saved notification rule = %+v, %v", rules[w.project.ID], err)
			}
			saved, err := w.st.GetProject(t.Context(), w.project.ID)
			if err != nil || saved.Name == "Example draft" {
				t.Fatal("notification save changed General fields")
			}
			eval(`document.querySelector('.settings-save button[type="button"]').click()`)
			wait(`document.querySelector('[name="name"]').value===window.projectName && document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('#settings-notifications .notification-inheritance')?.textContent==='Custom choices for this project.' && document.querySelector('.settings-nav [aria-current]')?.dataset.section==='notifications'`)
			if dir := os.Getenv(EnvShots); dir != "" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
				image, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "p4-"+size.name+"-settings-notifications.png"), image, 0o644); err != nil {
					t.Fatal(err)
				}
				if size.name == "phone" {
					eval(`document.querySelector('#settings-notifications .btn-row').scrollIntoView({block:'center'})`)
					image, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, "p4-phone-settings-notifications-actions.png"), image, 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			eval(`location.hash='#/projects/` + w.project.ID + `'`)
			wait(`document.querySelector('.notification-summary')?.textContent==='custom' && !document.querySelector('main .notifications') && !document.querySelector('main .error')`)
			count, err := chromedp.Run(ctx, chromedp.Evaluate[int](`Array.from(document.querySelectorAll('main dt')).filter(n=>n.textContent==='Notifications').length`))
			if err != nil || count != 1 {
				t.Fatalf("notification summary lines = %d, %v", count, err)
			}
			eval(`document.querySelector('.notification-summary').click()`)
			wait(`document.querySelector('#settings-notifications .notification-inheritance')?.textContent==='Custom choices for this project.'`)
			eval(`var n=document.querySelector('[name="name"]');n.value='Example draft';n.dispatchEvent(new Event('input',{bubbles:true}));Array.from(document.querySelectorAll('#settings-notifications button')).find(b=>b.textContent==='Use global defaults').click()`)
			wait(`document.querySelector('#settings-notifications .notification-inheritance')?.textContent==='Inherits global defaults.' && document.querySelector('[name="name"]').value==='Example draft'`)
			eval(`document.querySelector('.settings-save button[type="button"]').click()`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden')`)
			eval(`location.hash='#/projects/` + w.project.ID + `'`)
			wait(`document.querySelector('.notification-summary')?.textContent==='global defaults' && !document.querySelector('main .notifications')`)
			// A late rules response must not restore Settings after navigation away.
			eval(`LabAPI.notificationRequest('GET','').then(function(state){window.notificationSnapshot=state})`)
			wait(`!!window.notificationSnapshot`)
			eval(`window.originalNotificationRequest=LabAPI.notificationRequest;window.holdNextNotificationRead=true;LabAPI.notificationRequest=function(method,suffix,body){if(method==='GET' && suffix==='' && window.holdNextNotificationRead){window.holdNextNotificationRead=false;return new Promise(function(resolve){window.resumeNotifications=function(){resolve(window.notificationSnapshot)}})}return window.originalNotificationRequest(method,suffix,body)};location.hash='#/projects/` + w.project.ID + `/settings?section=notifications'`)
			wait(`!!document.querySelector('#settings-notifications') && typeof window.resumeNotifications === 'function'`)
			eval(`location.hash='#/projects/` + w.project.ID + `';window.resumeNotifications()`)
			wait(`location.hash==='#/projects/` + w.project.ID + `' && !document.querySelector('.project-settings-form') && document.querySelector('.notification-summary')?.textContent==='global defaults'`)
			eval(`LabAPI.notificationRequest=window.originalNotificationRequest`)
		})
	}
}
