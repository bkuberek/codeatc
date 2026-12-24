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

func TestProjectReviewPolicySettings(t *testing.T) {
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
			}), chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/settings?section=autonomy")); err != nil {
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
			wait(`!!document.querySelector('[name="review_policy"]') && document.querySelector('.settings-nav [aria-current]')?.dataset.section === 'autonomy'`)
			wait(`document.querySelector('[name="review_policy"]').value==='reviewer_role' && !document.querySelector('[name="review_policy"]').getClientRects().length`)
			eval(`var merge=document.querySelector('[name="merge_policy"]');merge.value='coordinator_after_review';merge.dispatchEvent(new Event('change',{bubbles:true}));`)
			wait(`document.querySelector('[name="review_policy"]').getClientRects().length > 0`)
			aligned, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`(()=>{let m=document.querySelector('[name="merge_policy"]').getBoundingClientRect(),r=document.querySelector('[name="review_policy"]').getBoundingClientRect();return r.top>m.bottom && (innerWidth<=720 || Math.abs(r.left-m.left)<1) && document.documentElement.scrollWidth<=innerWidth})()`))
			if err != nil || !aligned {
				t.Fatalf("review field placement = %v, %v", aligned, err)
			}
			for _, policy := range []string{"reviewer_role", "coordinator_chooses", "other_provider"} {
				eval(`var input=document.querySelector('[name="review_policy"]');input.value='` + policy + `';input.dispatchEvent(new Event('change',{bubbles:true}));document.querySelector('.settings-save button[type="submit"]').click()`)
				wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('[name="review_policy"]').value === '` + policy + `'`)
				saved, err := w.st.GetProject(t.Context(), w.project.ID)
				if err != nil || saved.ReviewPolicy != policy || saved.MergePolicy != "coordinator_after_review" {
					t.Fatalf("saved policy = %+v, %v", saved, err)
				}
			}
			eval(`var m=document.querySelector('[name="merge_policy"]');m.value='owner';m.dispatchEvent(new Event('change',{bubbles:true}));`)
			wait(`!document.querySelector('[name="review_policy"]').getClientRects().length && document.querySelector('[name="review_policy"]').value==='other_provider'`)
			eval(`document.querySelector('.settings-save button[type="submit"]').click()`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('[name="merge_policy"]').value==='owner'`)
			saved, err := w.st.GetProject(t.Context(), w.project.ID)
			if err != nil || saved.ReviewPolicy != "other_provider" {
				t.Fatalf("hidden saved policy = %q, %v", saved.ReviewPolicy, err)
			}
			eval(`var m=document.querySelector('[name="merge_policy"]');m.value='coordinator_after_review';m.dispatchEvent(new Event('change',{bubbles:true}));document.querySelector('.settings-save button[type="submit"]').click()`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('[name="review_policy"]').getClientRects().length>0`)
			if dir := os.Getenv(EnvShots); dir != "" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				eval(`document.querySelector('#settings-autonomy').scrollIntoView({block:'start'})`)
				wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
				shot, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "p3-"+size.name+"-review-policy.png"), shot, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			eval(`location.hash='#/projects/` + w.project.ID + `'`)
			wait(`!!document.querySelector('.icon-btn[aria-label="Edit project settings"]')`)
			wait(`document.querySelector('.icon-btn[aria-label="Edit project settings"]').closest('.panel').textContent.includes('approval from the other provider')`)
		})
	}
}
