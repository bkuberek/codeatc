//go:build browser

package browser

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/serviceworker"
	"github.com/chromedp/chromedp"
)

// TestAnAlertFetchesItsIconAndBadge proves that the browser fetches the notification's icon and badge for the
// service worker: the worker's policy must allow images from the console, or Chrome skips both and Android draws a
// grey tile with a letter (notifications.md, "Installed app"). It delivers a push to the real worker through the
// protocol and waits for the console to answer both files.
func TestAnAlertFetchesItsIconAndBadge(t *testing.T) {
	path := chromium(t)
	if filepath.Base(path) == "chrome-headless-shell" {
		t.Skip("the headless shell has no notification service, so it never fetches an alert's images: run with Chrome or Chromium")
	}
	w := newWorld(t)
	cookie := w.signIn()
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
	alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
	defer cancelAlloc()
	browser, cancelBrowser := chromedp.NewContext(alloc)
	defer cancelBrowser()
	bctx, cancel := context.WithTimeout(browser, 90*time.Second)
	defer cancel()

	var mu sync.Mutex
	var registration serviceworker.RegistrationID
	if err := chromedp.Listen(bctx, func(ev any) {
		if e, ok := ev.(*serviceworker.EventWorkerRegistrationUpdated); ok {
			mu.Lock()
			defer mu.Unlock()
			for _, r := range e.Registrations {
				if !r.IsDeleted && strings.HasPrefix(r.ScopeURL, w.base) {
					registration = r.RegistrationID
				}
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	httpOnly := true
	if err := chromedp.Do(bctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		if _, err := cdp.Call(ctx, tg, serviceworker.Enable, cdp.Empty{}); err != nil {
			return err
		}
		if _, err := cdp.Call(ctx, tg, cdpbrowser.SetPermission, cdpbrowser.SetPermissionParams{
			Permission: &cdpbrowser.PermissionDescriptor{Name: "notifications"}, Setting: cdpbrowser.PermissionSettingGranted, Origin: w.base}); err != nil {
			return err
		}
		_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
			Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
		return err
	}), chromedp.Navigate(w.base+"/#/")); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Run(bctx, evaluate[any](`void navigator.serviceWorker.ready.then(r => { window.workerState = r.active.state; r.active.addEventListener('statechange', e => { window.workerState = e.target.state; }); })`)); err != nil {
		t.Fatal(err)
	}
	wait := bindPoll(bctx, t)
	wait(`window.workerState === 'activated'`)
	for {
		mu.Lock()
		id := registration
		mu.Unlock()
		if id != "" {
			break
		}
		select {
		case <-bctx.Done():
			t.Fatal("the browser never reported the worker's registration")
		case <-time.After(20 * time.Millisecond):
		}
	}

	// The badge is nobody's but the worker's alert, so its request is the alert's. The icon is also the manifest's.
	before := w.rec.count()
	mu.Lock()
	id := registration
	mu.Unlock()
	if err := chromedp.Do(bctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, serviceworker.DeliverPushMessage, serviceworker.DeliverPushMessageParams{
			Origin: w.base, RegistrationID: id, Data: `{"id":"alpha","body":"codeatc · coordinator · message · hello","url":"/"}`})
		return err
	})); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(30 * time.Second)
	for {
		got := map[string]int{}
		for _, s := range w.rec.since(before) {
			got[s.Path] = s.Status
		}
		if got["/ui/brand/badge-96.png"] == 200 && got["/ui/brand/icon-192.png"] == 200 {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("after a push, the browser's requests were %v; want the icon and the badge answered 200", got)
		case <-bctx.Done():
			t.Fatalf("the browser closed: %v", bctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}
