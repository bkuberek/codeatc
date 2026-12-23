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
	"github.com/chromedp/chromedp/kb"

	"github.com/bkuberek/codeatc/internal/version"
)

// TestTheVersionShowsInTheApp proves that the console's version shows in a quiet footer on a desk, in the More menu on
// a phone and on Settings, as a link to its release page that opens in a new tab, and that the Machines page flags an
// atcd older than the console, in both themes (console-api.md, "Web UI", Versions). It keeps a screenshot of each with
// ATC_BROWSER_SHOTS set.
func TestTheVersionShowsInTheApp(t *testing.T) {
	path := chromium(t)
	old := version.Version
	version.Version = "0.4.2"
	t.Cleanup(func() { version.Version = old })
	w := newWorld(t) // its machine, alpha, runs atcd 0.1.0
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cookie := w.signIn()
	const release = "https://github.com/bkuberek/codeatc/releases/tag/v0.4.2"
	for _, size := range []struct {
		name          string
		width, height int64
		mobile        bool
	}{{"desk", 1280, 800, false}, {"phone", 390, 844, true}} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size.name+"-"+scheme, func(t *testing.T) {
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
				shoot := func(name string) {
					if shots == "" {
						return
					}
					buf, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
					if err == nil {
						err = os.WriteFile(filepath.Join(shots, "version-"+name+"-"+size.name+"-"+scheme+".png"), buf, 0o644)
					}
					if err != nil {
						t.Error(err)
					}
				}
				viewport := chromedp.EmulateViewport(size.width, size.height)
				if size.mobile {
					viewport = chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile, chromedp.EmulateScale(2))
				}
				httpOnly := true
				if err := chromedp.Do(ctx, viewport, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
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

				// Machines: alpha's atcd is behind the console's.
				waitFor(`document.querySelector('td .badge-warn, .table .badge-warn')`)
				if got := read(`document.querySelector('.badge-warn').textContent`); got != "update available" {
					t.Errorf("the badge = %q", got)
				}
				shoot("machines")

				if size.mobile {
					if err := chromedp.Do(ctx, chromedp.Click(`.tab-item[aria-haspopup]`)); err != nil {
						t.Fatal(err)
					}
					waitFor(`document.querySelector('.sheet-account a.version')`)
					if got := read(`getComputedStyle(document.querySelector('.app-footer')).display`); got != "none" {
						t.Errorf("the desk footer shows on a phone: %s", got)
					}
					shoot("more")
				} else {
					waitFor(`document.querySelector('.app-footer a.version')`)
				}
				sel := map[bool]string{true: `.sheet-account a.version`, false: `.app-footer a.version`}[size.mobile]
				if got := read(`document.querySelector('` + sel + `').href`); got != release {
					t.Errorf("the link = %s, want %s", got, release)
				}
				if got := read(`document.querySelector('` + sel + `').target + ' ' + document.querySelector('` + sel + `').rel`); got != "_blank noopener noreferrer" {
					t.Errorf("the link opens as %q", got)
				}

				if size.mobile { // close the More menu
					if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Escape)); err != nil {
						t.Fatal(err)
					}
					waitFor(`!document.querySelector('.sheet-account')`)
				}
				// Settings: the version links too, and the build line shows.
				if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/settings")); err != nil {
					t.Fatal(err)
				}
				waitFor(`document.querySelector('.facts a.version')`)
				if got := read(`document.querySelector('.facts a.version').href`); got != release {
					t.Errorf("settings link = %s", got)
				}
				if err := chromedp.Do(ctx, chromedp.ScrollIntoView(`.facts a.version`), chromedp.Sleep(400*time.Millisecond)); err != nil {
					t.Fatal(err)
				}
				shoot("settings")
			})
		}
	}
}
