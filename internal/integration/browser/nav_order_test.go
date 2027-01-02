//go:build browser

package browser

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// TestApprovalsComeBeforeMachines proves the order of the sections (console-api.md, "Web UI"): on a desk Approvals
// sits immediately before Machines; on a phone the tab bar is Sessions, Projects, Inbox, Approvals and More, Approvals
// carries its pending count, Machines leads the More sheet, and More is the active tab on the Machines page. It keeps a
// screenshot of each with ATC_BROWSER_SHOTS set.
func TestApprovalsComeBeforeMachines(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cookie := w.signIn()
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
					out, err := chromedp.Run(ctx, evaluate[string](js))
					if err != nil {
						t.Fatalf("%s: %v", js, err)
					}
					return out
				}
				waitFor := bindPoll(ctx, t)
				shoot := func(name string) {
					if shots == "" {
						return
					}
					buf, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
					if err == nil {
						err = os.WriteFile(filepath.Join(shots, fmt.Sprintf("nav-%s-%s-%s.png", size.name, name, scheme)), buf, 0o644)
					}
					if err != nil {
						t.Error(err)
					}
				}
				httpOnly := true
				open := func(hash string) {
					t.Helper()
					if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/"+hash)); err != nil {
						t.Fatal(err)
					}
				}
				if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					if _, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
						Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}}}); err != nil {
						return err
					}
					_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
						Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
					return err
				})); err != nil {
					t.Fatal(err)
				}
				open("approvals")
				waitFor(`!!document.querySelector('.topbar .nav a.active')`)

				// labels of a row of links, each by its visible name.
				labels := func(sel string) string {
					return read(`[...document.querySelectorAll('` + sel + `')].map((a) => a.querySelector('.nav-label, .tab-label').textContent).join()`)
				}
				if !size.mobile {
					if got, want := labels(".topbar .nav a"), "Sessions,Projects,Approvals,Machines,Inbox,Schedules,Usage,Switches,Settings"; got != want {
						t.Errorf("the desk's sections = %s, want %s", got, want)
					}
					waitFor(`!!document.querySelector('.topbar .nav a[href="#/approvals"] .nav-badge:not(.hidden)')`)
					if got := read(`document.querySelector('.topbar .nav a[href="#/approvals"]').title`); got == "Approvals" || got == "" {
						t.Errorf("the desk's Approvals tooltip = %q, want the count", got)
					}
					shoot("approvals")
					return
				}

				if got, want := labels(".tabbar .tab-item"), "Sessions,Projects,Inbox,Approvals,More"; got != want {
					t.Errorf("the tab bar = %s, want %s", got, want)
				}
				waitFor(`!!document.querySelector('.tabbar a[href="#/approvals"] .tab-badge:not(.hidden)')`)
				if got := read(`document.querySelector('.tabbar a[href="#/approvals"] .tab-badge').textContent`); got != "1" {
					t.Errorf("the Approvals tab's badge = %q, want 1", got)
				}
				if got := read(`document.querySelector('.tabbar a[href="#/approvals"]').title`); got != "1 pending" {
					t.Errorf("the Approvals tab's title = %q", got)
				}
				if got := read(`String(!!document.querySelector('.tabbar .tab-item[aria-haspopup] .tab-badge:not(.hidden)'))`); got != "false" {
					t.Errorf("the More tab carries a badge")
				}
				if got := read(`document.querySelector('.tabbar .tab-item.active .tab-label').textContent`); got != "Approvals" {
					t.Errorf("the active tab on Approvals = %q", got)
				}
				shoot("approvals")

				// Machines is in More, first, and More is the active tab on its page.
				open("machines")
				waitFor(`document.querySelector('.tabbar .tab-item.active .tab-label') && document.querySelector('.tabbar .tab-item.active .tab-label').textContent === 'More'`)
				if got := read(`String(!!document.querySelector('.tabbar a[href="#/machines"]'))`); got != "false" {
					t.Errorf("Machines is still a tab")
				}
				if err := chromedp.Do(ctx, clickButton(`.tab-item[aria-haspopup]`)); err != nil {
					t.Fatal(err)
				}
				waitFor(`!!document.querySelector('.sheet-list')`)
				if got, want := read(`[...document.querySelectorAll('.sheet-list a')].map((a) => a.textContent).join()`), "Machines,Broadcasts,Threads,Schedules,Usage,Switches,Settings"; got != want {
					t.Errorf("the More sheet = %s, want %s", got, want)
				}
				shoot("more")
			})
		}
	}
}
