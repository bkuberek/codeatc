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

func TestProjectTrustOwnWorktreesSetting(t *testing.T) {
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
			}), chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/settings?section=workers")); err != nil {
				t.Fatal(err)
			}
			eval := func(js string) {
				t.Helper()
				if _, err := chromedp.Run(ctx, evaluate[any](js)); err != nil {
					t.Fatal(err)
				}
			}
			wait := bindPoll(ctx, t)
			// On by default (terminal.md, "First-run dialogs"); turned off and on again, the project keeps each.
			wait(`!!document.getElementById('trust-own-worktrees') && document.querySelector('.settings-nav [aria-current]')?.dataset.section==='workers'`)
			wait(`document.getElementById('trust-own-worktrees').checked`)
			for _, want := range []bool{false, true} {
				eval(`__browserClick(document.getElementById('trust-own-worktrees'));__browserClick(document.querySelector('.settings-save button[type="submit"]'))`)
				wait(`document.querySelector('.settings-save').classList.contains('hidden')`)
				waitStored := time.Now().Add(10 * time.Second)
				for {
					saved, err := w.st.GetProject(t.Context(), w.project.ID)
					if err != nil {
						t.Fatal(err)
					}
					if saved.TrustOwnWorktrees == want {
						break
					}
					if time.Now().After(waitStored) {
						t.Fatalf("trust_own_worktrees is %v, want %v", saved.TrustOwnWorktrees, want)
					}
					time.Sleep(20 * time.Millisecond)
				}
				wait(`document.getElementById('trust-own-worktrees').checked===` + map[bool]string{true: "true", false: "false"}[want])
			}
			wait(`(()=>{let field=document.getElementById('trust-own-worktrees');field.scrollIntoView({block:'center',behavior:'instant'});let r=field.getBoundingClientRect();return r.top>=0 && r.bottom<=innerHeight && document.documentElement.scrollWidth<=innerWidth})()`)
			if dir := os.Getenv(EnvShots); dir != "" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
				shot, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "x19-"+size.name+"-trust-own-worktrees.png"), shot, 0o644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
