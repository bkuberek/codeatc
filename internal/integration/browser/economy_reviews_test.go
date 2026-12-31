//go:build browser

package browser

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// The Economy section's Reviews group shows review sizing off by default, and saves only that key when the owner turns
// it on (console-api.md, "Project settings page"; coordinators.md, "Review sizing").
func TestProjectReviewSizingSetting(t *testing.T) {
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
			}), chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/settings?section=economy")); err != nil {
				t.Fatal(err)
			}
			wait := bindPoll(ctx, t)
			wait(`!!document.querySelector('#economy-review-sizing')`)
			wait(`!document.querySelector('#economy-review-sizing').checked &&
				document.querySelector('[data-economy-reviews] .economy-default').textContent==='Default: off'`)
			if _, err := chromedp.Run(ctx, evaluate[any](`(()=>{const box=document.querySelector('#economy-review-sizing');box.checked=true;
				box.dispatchEvent(new Event('change',{bubbles:true}));__browserClick(document.querySelector('.settings-save button[type="submit"]'))})()`)); err != nil {
				t.Fatal(err)
			}
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('#economy-review-sizing').checked`)
			saved, err := w.st.GetProject(t.Context(), w.project.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !saved.EconomySettings().ReviewSizing {
				t.Fatalf("review sizing did not persist: %s", saved.Economy)
			}
			if set := string(saved.Economy); strings.Contains(set, "tier") || strings.Contains(set, "digest_") {
				t.Fatalf("the save sent keys that did not change: %s", set)
			}
			wait(`(()=>{document.querySelector('[data-economy-reviews]').scrollIntoView({block:'start',behavior:'instant'});return document.documentElement.scrollWidth<=innerWidth})()`)
			if dir := os.Getenv(EnvShots); dir != "" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
				shot, err := chromedp.Run(ctx, chromedp.Screenshot("[data-economy-reviews]", chromedp.NodeVisible))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "e3b-"+size.name+"-review-sizing.png"), shot, 0o644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
