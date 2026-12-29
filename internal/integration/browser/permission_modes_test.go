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

func TestProjectPermissionModeSettings(t *testing.T) {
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
			wait(`!!document.querySelector('[name="codex_permission_mode"]')`)
			wait(`document.querySelector('.settings-nav [aria-current]')?.dataset.section==='workers'`)
			wait(`Array.from(document.querySelector('[name="claude_permission_mode"]').options).map(o=>o.value).join(',')==='default,acceptEdits,auto,manual,dontAsk,plan,bypassPermissions'`)
			for _, mode := range []string{"auto"} {
				eval(`var input=document.querySelector('[name="claude_permission_mode"]');input.value='` + mode + `';input.dispatchEvent(new Event('change',{bubbles:true}));__browserClick(document.querySelector('.settings-save button[type="submit"]'))`)
				wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('[name="claude_permission_mode"]').value==='` + mode + `'`)
				saved, err := w.st.GetProject(t.Context(), w.project.ID)
				if err != nil || saved.ClaudePermissionMode != mode {
					t.Fatalf("saved Claude mode = %q, %v", saved.ClaudePermissionMode, err)
				}
			}
			wait(`Array.from(document.querySelector('[name="codex_permission_mode"]').options).map(o=>o.value).join(',')==='default,full_auto,bypass,approve_for_me,custom'`)
			for _, mode := range []string{"approve_for_me", "custom"} {
				eval(`var input=document.querySelector('[name="codex_permission_mode"]');input.value='` + mode + `';input.dispatchEvent(new Event('change',{bubbles:true}));`)
				want := mode
				if mode == "custom" {
					eval(`var s=document.querySelector('[name="codex_permission_mode_sandbox"]');s.value='danger-full-access';s.dispatchEvent(new Event('change',{bubbles:true}));var a=document.querySelector('[name="codex_permission_mode_approval"]');a.value='never';a.dispatchEvent(new Event('change',{bubbles:true}));`)
					want = "danger-full-access:never"
				}
				eval(`__browserClick(document.querySelector('.settings-save button[type="submit"]'))`)
				wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('[name="codex_permission_mode"]').value==='` + mode + `'`)
				saved, err := w.st.GetProject(t.Context(), w.project.ID)
				if err != nil || saved.CodexPermissionMode != want {
					t.Fatalf("saved Codex mode = %q, want %q, %v", saved.CodexPermissionMode, want, err)
				}
			}

			if dir := os.Getenv(EnvShots); dir != "" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				eval(`document.querySelector('#settings-workers').scrollIntoView({block:'start'})`)
				wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
				shot, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "p8-"+size.name+"-permission-modes.png"), shot, 0o644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
