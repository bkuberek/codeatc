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
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/version"
)

// TestTheCreditsPage proves that the desk footer links to the Credits page, and that the page credits the author with
// a UTM-tagged link and lists the sponsor links, every link opening in a new tab without a referrer (console-api.md,
// "Web UI", Credits). It keeps a screenshot in each theme with ATC_BROWSER_SHOTS set.
func TestTheCreditsPage(t *testing.T) {
	path := chromium(t)
	old := version.Version
	version.Version = "0.6.0"
	t.Cleanup(func() { version.Version = old })
	w := newWorld(t)
	shots := os.Getenv(EnvShots)
	cookie := w.signIn()
	for _, scheme := range []string{"light", "dark"} {
		t.Run(scheme, func(t *testing.T) {
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
			alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer cancelAlloc()
			ctx, cancel := chromedp.NewContext(alloc)
			defer cancel()
			read := func(js string) string {
				t.Helper()
				out, err := chromedp.Run(ctx, chromedp.Evaluate[string](js))
				if err != nil {
					t.Fatalf("%s: %v", js, err)
				}
				return out
			}
			waitFor := func(js string) {
				t.Helper()
				deadline := time.Now().Add(20 * time.Second)
				for read(`String(Boolean(`+js+`))`) != "true" {
					if time.Now().After(deadline) {
						t.Fatalf("waiting for %s", js)
					}
					time.Sleep(100 * time.Millisecond)
				}
			}
			httpOnly := true
			if err := chromedp.Do(ctx, chromedp.EmulateViewport(1280, 900), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
				if _, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
					Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}}}); err != nil {
					return err
				}
				_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
					Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			}), chromedp.Navigate(w.base+"/#/machines")); err != nil {
				t.Fatal(err)
			}
			waitFor(`document.querySelector('.app-footer a.credits-link')`)
			if err := chromedp.Do(ctx, chromedp.Click(`.app-footer a.credits-link`)); err != nil {
				t.Fatal(err)
			}
			waitFor(`location.hash === '#/credits' && document.querySelector('a.credits-author')`)
			author := read(`document.querySelector('a.credits-author').href`)
			if want := "https://bkuberek.com/?utm_source=codeatc-app&utm_medium=referral&utm_campaign=codeatc-app&utm_content=credits"; author != want {
				t.Errorf("author link = %s, want %s", author, want)
			}
			if got := read(`[...document.querySelectorAll('a.btn.sponsor')].map(a => a.href).join(' ')`); got != "https://github.com/sponsors/bkuberek https://ko-fi.com/bkuberek" {
				t.Errorf("sponsor links = %s", got)
			}
			if got := read(`String([...document.querySelectorAll('main a[target]')].every(a => a.target === '_blank' && a.rel === 'noopener noreferrer' && a.referrerPolicy === 'no-referrer'))`); got != "true" {
				t.Errorf("a link leaves without the new tab or with a referrer")
			}
			if shots != "" {
				buf, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err == nil {
					_ = os.MkdirAll(shots, 0o755)
					err = os.WriteFile(filepath.Join(shots, "credits-desk-"+scheme+".png"), buf, 0o644)
				}
				if err != nil {
					t.Error(err)
				}
			}
		})
	}
}
