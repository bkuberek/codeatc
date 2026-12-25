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
)

func TestProjectIdleWorkerSettings(t *testing.T) {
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
			ctx, cancel := context.WithTimeout(browser, 45*time.Second)
			defer cancel()
			httpOnly := true
			if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
				_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			}), chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/settings?section=limits")); err != nil {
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
					t.Fatalf("%s: %v", js, err)
				}
			}
			wait(`!!document.querySelector('[name="stop_idle_workers_after_minutes"]') && document.querySelector('.settings-nav [aria-current]')?.dataset.section==='limits'`)
			wait(`document.querySelector('[name="stop_idle_workers_after_minutes"]').value==='30'`)
			for _, value := range []string{"45", "0"} {
				eval(`var input=document.querySelector('[name="stop_idle_workers_after_minutes"]');input.value='` + value + `';input.dispatchEvent(new Event('input',{bubbles:true}));document.querySelector('.settings-save button[type="submit"]').click()`)
				wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('[name="stop_idle_workers_after_minutes"]').value==='` + value + `'`)
				saved, err := w.st.GetProject(t.Context(), w.project.ID)
				if err != nil || saved.StopIdleWorkersAfterMinutes != map[string]int{"45": 45, "0": 0}[value] {
					t.Fatalf("idle setting did not persist: %v", err)
				}
			}
			wait(`(()=>{let field=document.querySelector('[name="stop_idle_workers_after_minutes"]');field.scrollIntoView({block:'center',behavior:'instant'});let r=field.getBoundingClientRect();return r.top>=0 && r.bottom<=innerHeight && document.documentElement.scrollWidth<=innerWidth})()`)
			if dir := os.Getenv(EnvShots); dir != "" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
				shot, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "c1-"+size.name+"-idle-workers.png"), shot, 0o644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
