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
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// TestTheThemeFollowsTheSystemScheme proves that the UI follows prefers-color-scheme (console-api.md, "Themes and the
// brand"): under an emulated dark scheme the page is Night, the text is light, the top bar shows the wordmark for a dark
// background and the brand's fonts load; under a light one the page is Paper. The terminal page's screen is Night in
// both, and the sign-in page follows the scheme too. With ATC_BROWSER_SHOTS set it keeps a screenshot of each.
func TestTheThemeFollowsTheSystemScheme(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cookie := w.signIn()
	want := map[string]struct{ page, ink, wordmark string }{
		"light": {page: "rgb(244, 246, 251)", ink: "rgb(11, 18, 32)", wordmark: "wordmark-on-light.svg"},
		"dark":  {page: "rgb(7, 11, 20)", ink: "rgb(232, 237, 247)", wordmark: "wordmark-on-dark.svg"},
	}
	for _, scheme := range []string{"light", "dark"} {
		t.Run(scheme, func(t *testing.T) {
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox, chromedp.WindowSize(1440, 900))
			alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer cancelAlloc()
			ctx, cancel := chromedp.NewContext(alloc)
			defer cancel()
			emulate := chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
				_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
					Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}},
				})
				return err
			})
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
			shoot := func(name string) {
				if shots == "" {
					return
				}
				buf, err := chromedp.Run(ctx, chromedp.Screenshot(chromedp.CSS("body")))
				if err == nil {
					err = os.WriteFile(filepath.Join(shots, "theme-"+name+"-"+scheme+".png"), buf, 0o644)
				}
				if err != nil {
					t.Error(err)
				}
			}

			// The sign-in page, before the cookie.
			if err := chromedp.Do(ctx, emulate, chromedp.Navigate(w.base+"/sign-in")); err != nil {
				t.Fatal(err)
			}
			if got := read(`getComputedStyle(document.body).backgroundColor`); got != want[scheme].page {
				t.Errorf("the sign-in page = %s, want %s", got, want[scheme].page)
			}
			shoot("sign-in")

			httpOnly := true
			if err := chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
				_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
					Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			}), chromedp.Navigate(w.base+"/#/approvals")); err != nil {
				t.Fatal(err)
			}
			waitFor(`document.querySelector('.topbar .brand-name img') && document.querySelector('.topbar .brand-name img').currentSrc`)
			waitFor(`document.fonts.check('16px "Inter Variable"') && document.fonts.status === 'loaded'`)
			if got := read(`getComputedStyle(document.body).backgroundColor`); got != want[scheme].page {
				t.Errorf("the page = %s, want %s", got, want[scheme].page)
			}
			if got := read(`getComputedStyle(document.body).color`); got != want[scheme].ink {
				t.Errorf("the text = %s, want %s", got, want[scheme].ink)
			}
			if got := read(`getComputedStyle(document.documentElement).colorScheme`); got != scheme {
				t.Errorf("color-scheme = %q, want %q", got, scheme)
			}
			if got := read(`document.querySelector('.topbar .brand-name img').currentSrc`); !strings.HasSuffix(got, want[scheme].wordmark) {
				t.Errorf("the wordmark = %s, want %s", got, want[scheme].wordmark)
			}
			if got := read(`getComputedStyle(document.body).fontFamily`); !strings.HasPrefix(got, `"Inter Variable"`) {
				t.Errorf("the text's font = %s, want Inter first", got)
			}
			if got := read(`[...document.fonts].filter((f) => f.status === 'loaded').map((f) => f.family).join(',')`); !strings.Contains(got, "Inter Variable") {
				t.Errorf("the fonts loaded = %q, want Inter", got)
			}
			waitFor(`document.querySelector('.request-card')`)
			shoot("approvals")

			// The terminal page: its bars follow the scheme, its screen is Night in both.
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/terminal?lane=none")); err != nil {
				t.Fatal(err)
			}
			waitFor(`document.querySelector('.term-bar')`)
			if got := read(`getComputedStyle(document.body).backgroundColor`); got != "rgb(7, 11, 20)" {
				t.Errorf("the terminal's screen = %s, want Night", got)
			}
			bar := map[string]string{"light": "rgb(255, 255, 255)", "dark": "rgb(17, 26, 44)"}[scheme]
			if got := read(`getComputedStyle(document.querySelector('.term-bar')).backgroundColor`); got != bar {
				t.Errorf("the terminal's bar = %s, want %s", got, bar)
			}
		})
	}
}
