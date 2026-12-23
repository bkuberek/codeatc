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

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// TestTheHeaderIsOneRowOnADesk proves that the brand, the sections and the account share one row of the top bar (56px)
// at 1440, 1280 and 1024 px, that the labels collapse to icons with titles below 1400 px, and that the active section,
// the badges and keyboard focus survive, in both themes (console-api.md, "Web UI"). It keeps a screenshot of each with
// ATC_BROWSER_SHOTS set.
func TestTheHeaderIsOneRowOnADesk(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cookie := w.signIn()
	for _, width := range []int64{1440, 1280, 1024} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(fmt.Sprintf("%d-%s", width, scheme), func(t *testing.T) {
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
				if err := chromedp.Do(ctx, chromedp.EmulateViewport(width, 700), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					if _, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
						Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}}}); err != nil {
						return err
					}
					_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
						Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
					return err
				}), chromedp.Navigate(w.base+"/#/approvals")); err != nil {
					t.Fatal(err)
				}
				waitFor(`document.querySelector('.topbar .nav a.active') && document.querySelector('.nav-badge:not(.hidden)')`)
				if got := read(`String(Math.round(document.querySelector('.topbar').getBoundingClientRect().height))`); got != "56" {
					t.Errorf("the header is %spx tall, want 56", got)
				}
				// The nav is inside the bar, on its row, after the brand and before the account.
				if got := read(`(() => { const b = document.querySelector('.topbar'), r = b.getBoundingClientRect(); return ['.brand', '.nav', '.login', '.signout'].map((s) => { const e = b.querySelector(s).getBoundingClientRect(); return e.top >= r.top && e.bottom <= r.bottom + 1; }).join(); })()`); got != "true,true,true,true" {
					t.Errorf("parts inside the one row: %s", got)
				}
				if got := read(`(() => { const q = (s) => document.querySelector(s).getBoundingClientRect(); return String(q('.brand').right <= q('.nav').left + 1 && q('.nav').right <= q('.login').left + 1); })()`); got != "true" {
					t.Errorf("the order of brand, nav and account is wrong")
				}
				labels := read(`String(getComputedStyle(document.querySelector('.nav a .nav-label')).position !== 'absolute')`)
				if want := map[bool]string{true: "true", false: "false"}[width >= 1400]; labels != want {
					t.Errorf("labels shown = %s at %d, want %s", labels, width, want)
				}
				if got := read(`document.querySelector('.nav a.active .nav-label').textContent`); got != "Approvals" {
					t.Errorf("active = %q", got)
				}
				if got := read(`document.querySelector('.nav a[href="#/machines"]').title`); got != "Machines" {
					t.Errorf("tooltip = %q", got)
				}
				if got := read(`String(document.querySelector('.nav').scrollWidth <= document.querySelector('.nav').clientWidth)`); got != "true" {
					t.Errorf("the nav scrolls at %d", width)
				}
				// Keyboard focus: Tab from the brand reaches the first section, with a visible outline.
				if err := chromedp.Do(ctx, chromedp.Focus(`.brand`), chromedp.KeyEvent(kb.Tab)); err != nil {
					t.Fatal(err)
				}
				if got := read(`document.activeElement.getAttribute('href')`); got != "#/" {
					t.Errorf("focus after the brand = %q", got)
				}
				if got := read(`getComputedStyle(document.activeElement).outlineStyle`); got == "none" {
					t.Errorf("the focused section has no outline")
				}
				if shots != "" {
					buf, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
					if err == nil {
						err = os.WriteFile(filepath.Join(shots, fmt.Sprintf("header-%d-%s.png", width, scheme)), buf, 0o644)
					}
					if err != nil {
						t.Error(err)
					}
				}
			})
		}
	}
}
