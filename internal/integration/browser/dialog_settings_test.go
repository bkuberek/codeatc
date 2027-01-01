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

	"github.com/bkuberek/codeatc/internal/testwait"
)

// TestTheFirstRunDialogSettingsSaveFromSettings proves that Settings shows "atcd answers Claude's first-run dialogs to
// match the console's permission mode" on and the owner's grace period at its default of 5 minutes, and that the
// owner turns the first off and sets the second from there (terminal.md, "First-run dialogs"). With ATC_BROWSER_SHOTS
// set it keeps screenshots of the two rows on a desktop and a phone.
func TestTheFirstRunDialogSettingsSaveFromSettings(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	cookie := w.signIn()
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
	alloc, cancelAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelAlloc()
	browser, cancelBrowser := chromedp.NewContext(alloc)
	defer cancelBrowser()
	bctx, cancel := context.WithTimeout(browser, 90*time.Second)
	defer cancel()
	httpOnly := true
	if err := chromedp.Do(bctx, chromedp.EmulateViewport(1280, 900), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
			Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
		return err
	}), chromedp.Navigate(w.base+"/#/settings")); err != nil {
		t.Fatal(err)
	}
	wait := bindPoll(bctx, t)
	run := func(js string) {
		t.Helper()
		if _, err := chromedp.Run(bctx, evaluate[any](js)); err != nil {
			t.Fatalf("%s: %v", js, err)
		}
	}
	box := `document.querySelector('input[data-focus-key="answer-dialogs"]')`
	grace := `document.querySelector('input[data-focus-key="dialog-grace"]')`
	wait(box + `?.checked===true && ` + grace + `?.value==='5'`)
	wait(`[...document.querySelectorAll('.field.setting label')].some(l=>l.textContent.includes("atcd answers Claude's first-run dialogs to match the console's permission mode"))`)
	shot := func(name string) {
		t.Helper()
		if shots == "" {
			return
		}
		run(box + `.closest('.field').scrollIntoView({block:'center'})`)
		png, err := chromedp.Run(bctx, chromedp.Screenshot(chromedp.CSS(".settings-form")))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(shots, name+".png"), png, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	shot("dialog-settings-desktop")
	// Change both and save in one task, so a live redraw of the panel between them cannot drop a change.
	run(`(()=>{const b=` + box + `, g=` + grace + `; b.click(); g.value='2'; [...b.closest('.panel').querySelectorAll('button.btn.primary')].find(x=>x.textContent==='Save').click()})()`)
	if !testwait.Until(10*time.Second, 10*time.Millisecond, func() bool {
		s, err := w.st.GetSettings(ctx)
		return err == nil && !s.AnswerFirstRunDialogs && s.DialogOwnerGraceMinutes == 2
	}) {
		s, err := w.st.GetSettings(ctx)
		t.Fatalf("settings after save = %+v, %v", s, err)
	}
	wait(box + `?.checked===false && ` + grace + `?.value==='2'`)
	if err := chromedp.Do(bctx, chromedp.EmulateViewport(390, 844)); err != nil {
		t.Fatal(err)
	}
	// On a phone the rows fit the screen: no control runs past the form.
	wait(`(()=>{const f=document.querySelector('.settings-form').getBoundingClientRect(); return [` + box + `, ` + grace + `].every(c=>c.getBoundingClientRect().right<=f.right+1)})()`)
	shot("dialog-settings-phone")
}
