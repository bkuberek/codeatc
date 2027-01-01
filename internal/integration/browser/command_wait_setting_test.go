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

// TestCommandWaitNoticeSettingInBrowser shows the wait notice's bound on the Settings page with its default, and saves
// a change of it (X165).
func TestCommandWaitNoticeSettingInBrowser(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	cookie := w.signIn()
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
	alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
	defer cancelAlloc()
	ctx, cancel := chromedp.NewContext(alloc)
	defer cancel()
	waitFor := bindPoll(ctx, t)
	httpOnly := true
	if err := chromedp.Do(ctx, chromedp.EmulateViewport(1280, 900), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
			Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
		return err
	}), chromedp.Navigate(w.base+"/#/settings")); err != nil {
		t.Fatal(err)
	}
	const field = `document.querySelector('input[data-focus-key="command-wait"]')`
	waitFor(field + `?.value === '10'`)
	waitFor(field + `.closest('.field').textContent.includes('The default is 10.')`)
	if shots := os.Getenv("ATC_SCREENSHOT_DIR"); shots != "" {
		if err := chromedp.Do(ctx, evaluate[chromedp.Void](field+`.closest('.field').scrollIntoView({block:'center',behavior:'instant'})`)); err != nil {
			t.Fatal(err)
		}
		png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(shots, "command-wait-setting.png"), png, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// One task sets the field and saves, so a live refresh of the panel between the two cannot drop the change.
	save := `(() => {
 const input = ` + field + `;
 input.focus(); input.value = '25'; input.dispatchEvent(new Event('input', {bubbles:true}));
 [...input.closest('.panel').querySelectorAll('button.btn.primary')].find(b => b.textContent === 'Save').click();
 })()`
	if err := chromedp.Do(ctx, evaluate[chromedp.Void](save)); err != nil {
		t.Fatal(err)
	}
	waitFor(field + `?.value === '25'`)
	if !testwait.Until(10*time.Second, 20*time.Millisecond, func() bool {
		s, err := w.st.GetSettings(context.Background())
		return err == nil && s.CommandWaitNoticeMinutes == 25
	}) {
		t.Fatal("the setting was not stored")
	}

	// Text the field cannot read as a number is refused beside it, and nothing is sent.
	if err := chromedp.Do(ctx, evaluate[chromedp.Void](field+`.value = ''`), chromedp.SendKeys(`input[data-focus-key="command-wait"]`, "-")); err != nil {
		t.Fatal(err)
	}
	waitFor(field + `.validity.badInput`)
	clickSave := `[...` + field + `.closest('.panel').querySelectorAll('button.btn.primary')].find(b => b.textContent === 'Save').click()`
	if err := chromedp.Do(ctx, evaluate[chromedp.Void](clickSave)); err != nil {
		t.Fatal(err)
	}
	waitFor(field + `.closest('.field').querySelector('.form-error').textContent.includes('a whole number of minutes from 0 to 1440')`)
	if s, err := w.st.GetSettings(context.Background()); err != nil || s.CommandWaitNoticeMinutes != 25 {
		t.Fatalf("the refused field changed the setting: %d, %v", s.CommandWaitNoticeMinutes, err)
	}
}
