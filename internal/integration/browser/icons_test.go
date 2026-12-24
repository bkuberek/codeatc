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

// Icon actions keep their accessible names, native keyboard behavior, and confirmations on both sizes.
func TestConsoleIconActions(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	daemon, stop := context.WithCancel(t.Context())
	defer stop()
	w.labd(daemon)
	cookie := w.signIn()
	for _, size := range []struct {
		name          string
		width, height int64
		mobile        bool
	}{
		{"desk", 1440, 1000, false}, {"phone", 390, 844, true},
	} {
		t.Run(size.name, func(t *testing.T) {
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
			alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer stopAlloc()
			browser, stopBrowser := chromedp.NewContext(alloc)
			defer stopBrowser()
			ctx, cancel := context.WithTimeout(browser, 90*time.Second)
			defer cancel()
			viewport := chromedp.EmulateViewport(size.width, size.height)
			if size.mobile {
				viewport = chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile)
			}
			httpOnly := true
			if err := chromedp.Do(ctx, viewport, chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
				_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			})); err != nil {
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
			shot := func(name string) {
				t.Helper()
				if dir := os.Getenv(EnvShots); dir != "" {
					if err := os.MkdirAll(dir, 0o755); err != nil {
						t.Fatal(err)
					}
					wait(`document.fonts.status === 'loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations !== Infinity)`)
					png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, "g8-"+size.name+"-"+name+".png"), png, 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			project := "#/projects/" + w.project.ID
			for _, page := range []struct{ name, route, ready string }{
				{"sessions", "#/", `.icon-btn[aria-label="Rename"]`},
				{"project", project, `.icon-btn[aria-label="Settings"]`},
				{"repositories", project + "/settings?section=repositories", `#settings-repositories .icon-btn[aria-label="Edit"]`},
				{"folders", project + "/settings?section=folders", `#settings-folders .icon-btn[aria-label="Add folder"]`},
				{"work", project + "/work", `.icon-btn[aria-label="Refresh"]`},
				{"machine", "#/machines/" + w.machine.ID, `.page-head h1`},
				{"inbox", "#/inbox", `.page-head h1`},
				{"settings", "#/settings", `.settings-form`},
			} {
				if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/"+page.route), chromedp.WaitVisible(chromedp.CSS(page.ready))); err != nil {
					t.Fatalf("%s: %v", page.name, err)
				}
				if page.name == "repositories" || page.name == "folders" {
					wait(`document.querySelector('.settings-nav [aria-current]')?.dataset.section === '` + page.name + `'`)
				}
				ok, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`Array.from(document.querySelectorAll('.icon-btn')).every(b => b.getAttribute('aria-label') && b.title && b.querySelector('svg[aria-hidden="true"] > *') && !b.textContent.trim() && (!b.getClientRects().length || (b.getBoundingClientRect().width >= (matchMedia('(pointer: coarse)').matches ? 44 : 38) && b.getBoundingClientRect().height >= (matchMedia('(pointer: coarse)').matches ? 44 : 38)))) && document.documentElement.scrollWidth <= innerWidth`))
				if err != nil || !ok {
					t.Fatalf("%s: icon names, drawings, target sizes, or overflow: %v, %v", page.name, ok, err)
				}
				if page.name == "project" {
					if err := chromedp.Do(ctx, chromedp.Focus(`.icon-btn[aria-label="Settings"]`), chromedp.KeyEvent(kb.Enter)); err != nil {
						t.Fatal(err)
					}
					wait(`!!document.querySelector('#settings-general')`)
					eval(`location.hash = '` + project + `'`)
					wait(`!!document.querySelector('.icon-btn[aria-label="Stop workers"]')`)
					eval(`document.querySelector('.icon-btn[aria-label="Stop workers"]').click()`)
					wait(`!!document.querySelector('dialog.modal[open] button[type="submit"].danger')`)
					eval(`document.querySelector('dialog.modal').close()`)
				}
				if page.name == "repositories" {
					eval(`document.querySelector('#settings-repositories .icon-btn[aria-label="Edit"]').click()`)
					wait(`!!document.querySelector('dialog.modal form [name="repo_url"]')`)
					eval(`document.querySelector('dialog.modal').close()`)
				}
				shot(page.name)
				if page.name == "sessions" {
					eval(`document.querySelector('table.rows td.main a[href^="#/sessions/"]').click()`)
					wait(`!!document.querySelector('.page-head .icon-btn[aria-label="Rename"]')`)
					shot("session")
				}
			}
		})
	}
}
