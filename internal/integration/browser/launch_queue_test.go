//go:build browser

package browser

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

func TestLaunchQueueInBrowser(t *testing.T) {
	path := chromium(t)
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 1000}, {"phone", 390, 844}} {
		t.Run(size.name, func(t *testing.T) {
			w := newWorkWorld(t)
			w.seed(t.TempDir())
			if _, err := w.st.SetAutonomy(t.Context(), w.project.ID, store.AutonomyAutonomous, "owner"); err != nil {
				t.Fatal(err)
			}
			workerCap := 0
			if _, err := w.st.SetWorkerCap(t.Context(), w.machine.ID, &workerCap, "owner"); err != nil {
				t.Fatal(err)
			}
			cookie := w.signIn()
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox, chromedp.WindowSize(int(size.width), int(size.height)))
			alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer cancelAlloc()
			browser, cancelBrowser := chromedp.NewContext(alloc)
			defer cancelBrowser()
			ctx, cancel := context.WithTimeout(browser, 90*time.Second)
			defer cancel()
			httpOnly := true
			if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
				_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			}), chromedp.Navigate(w.base+"/#/projects/"+w.project.ID), chromedp.WaitVisible(chromedp.CSS(".page-head button.primary"))); err != nil {
				t.Fatal(err)
			}
			eval := func(js string) {
				t.Helper()
				if _, err := chromedp.Run(ctx, chromedp.Evaluate[any](js)); err != nil {
					t.Fatal(err)
				}
			}
			waitFor := func(js string) {
				t.Helper()
				if err := chromedp.Do(ctx, chromedp.Poll[chromedp.Void](js)); err != nil {
					text, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`document.body.innerText`))
					t.Fatalf("wait %s: %v\n%s", js, err, text)
				}
			}
			shot := func(name string) {
				t.Helper()
				dir := os.Getenv(EnvShots)
				if dir == "" {
					return
				}
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := chromedp.Do(ctx, chromedp.Poll[chromedp.Void](`document.getAnimations().every(a => a.playState !== 'running')`)); err != nil {
					t.Fatal(err)
				}
				png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "queue-"+size.name+"-"+name+".png"), png, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			eval(`document.querySelector('.page-head button.primary').click()`)
			waitFor(`!!document.querySelector('dialog input[aria-label="Queue it if it cannot start now"]')`)
			eval(`(() => { const d=document.querySelector('dialog'); d.querySelector('select[name="mode"]').value='checkout'; d.querySelector('input[name="name"]').value='Example queued task'; d.querySelector('textarea[name="prompt"]').value='Implement a small change'; d.querySelector('input[aria-label="Queue it if it cannot start now"]').click(); d.querySelector('.launch-queue-option').scrollIntoView({block:'center'}); })()`)
			waitFor(`document.querySelector('select[aria-label="Queue TTL"]').disabled === false`)
			shot("form")
			eval(`document.querySelector('dialog button[type="submit"]').click()`)
			waitFor(`!document.querySelector('dialog') && Array.from(document.querySelectorAll('.panel')).some(p => p.innerText.includes('Queued launches') && p.innerText.includes('Example queued task'))`)
			eval(`(() => { const p=Array.from(document.querySelectorAll('.panel')).find(p => p.innerText.includes('Queued launches')); p.style.scrollMarginTop='80px'; p.scrollIntoView({block:'start'}); })()`)
			shot("project")
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/machines/"+w.machine.ID)); err != nil {
				t.Fatal(err)
			}
			waitFor(`Array.from(document.querySelectorAll('.panel')).some(p => p.innerText.includes('Queued launches') && p.innerText.includes('Example queued task'))`)
			eval(`(() => { const p=Array.from(document.querySelectorAll('.panel')).find(p => p.innerText.includes('Queued launches')); p.style.scrollMarginTop='80px'; p.scrollIntoView({block:'start'}); })()`)
			shot("machine")
			eval(`document.querySelector('button[aria-label="Cancel queued Example queued task"]').click()`)
			waitFor(`!document.querySelector('button[aria-label="Cancel queued Example queued task"]')`)
			entries, err := w.st.ListLaunchQueue(t.Context(), w.project.ID, "")
			if err != nil || len(entries) != 0 {
				t.Fatalf("cancel: %+v %v", entries, err)
			}
			// Exercise the refusal dialog's Queue it action as well as the opt-in field.
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects/"+w.project.ID), chromedp.WaitVisible(chromedp.CSS(".page-head button.primary"))); err != nil {
				t.Fatal(err)
			}
			eval(`document.querySelector('.page-head button.primary').click()`)
			waitFor(`!!document.querySelector('dialog select[name="mode"]')`)
			eval(`document.querySelector('dialog select[name="mode"]').value='checkout';document.querySelector('dialog button[type="submit"]').click()`)
			waitFor(`Array.from(document.querySelectorAll('dialog button')).some(b => b.textContent === 'Queue it')`)
			eval(`Array.from(document.querySelectorAll('dialog button')).find(b => b.textContent === 'Queue it').click()`)
			waitFor(`!document.querySelector('dialog')`)
			entries, err = w.st.ListLaunchQueue(t.Context(), w.project.ID, "")
			if err != nil || len(entries) != 1 {
				t.Fatalf("queue from refusal: %s", fmt.Sprint(entries, err))
			}
		})
	}
}
