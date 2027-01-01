//go:build browser

package browser

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/testwait"
)

// settingsRenders reads how many times the Settings page has drawn itself (data-settings-render).
const settingsRenders = "Number(document.querySelector('[data-settings-render]')?.dataset.settingsRender || 0)"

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
	before, err := chromedp.Run(ctx, evaluate[float64](settingsRenders))
	if err != nil {
		t.Fatal(err)
	}
	save := `(() => {
 const input = ` + field + `;
 input.focus(); input.value = '25'; input.dispatchEvent(new Event('input', {bubbles:true}));
 [...input.closest('.panel').querySelectorAll('button.btn.primary')].find(b => b.textContent === 'Save').click();
 })()`
	if err := chromedp.Do(ctx, evaluate[chromedp.Void](save)); err != nil {
		t.Fatal(err)
	}
	// The draw the save asked for is done before the test types: the field is the new one, holding the stored value.
	waitFor(settingsRenders + ` > ` + strconv.FormatFloat(before, 'f', -1, 64) + ` && ` + field + `?.value === '25'`)
	if !testwait.Until(10*time.Second, 20*time.Millisecond, func() bool {
		s, err := w.st.GetSettings(context.Background())
		return err == nil && s.CommandWaitNoticeMinutes == 25
	}) {
		t.Fatal("the setting was not stored")
	}

	// Text the field cannot read as a number is refused beside it, and nothing is sent.
	typeBadValue(ctx, t, field)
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

// typeBadValue empties the field and types '-' into it with a key event, as the owner would: the focus and the empty
// value hold the page from the moment they are set, so no refresh replaces the field before the key lands.
func typeBadValue(ctx context.Context, t *testing.T, field string) {
	t.Helper()
	if err := chromedp.Do(ctx, evaluate[chromedp.Void](`(() => { const input = `+field+`; input.focus(); input.value = ''; })()`)); err != nil {
		t.Fatal(err)
	}
	if focused, err := chromedp.Run(ctx, evaluate[bool](`document.activeElement === `+field)); err != nil || !focused {
		t.Fatalf("the notice field does not have the focus: %v", err)
	}
	if err := chromedp.Do(ctx, chromedp.KeyEvent("-")); err != nil {
		t.Fatal(err)
	}
}

// TestCommandWaitDraftSurvivesARefreshInBrowser types a value the notice field cannot read while a refresh of the
// Settings page is in flight, and checks that the refresh's answer leaves the field, its draft and its message alone
// (X165): a live refresh never replaces a field the owner is editing.
func TestCommandWaitDraftSurvivesARefreshInBrowser(t *testing.T) {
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

	// The Settings page's next read of the settings (not the unread badge's, in app.js) waits until the test lets it
	// go, so the refresh is in flight while the owner types.
	hold := `(() => {
 window.__heldReads = [];
 const read = LabAPI.settings;
 LabAPI.settings = function () {
   if (!String(new Error().stack).includes("settings.js")) return read();
   return new Promise((resolve, reject) => window.__heldReads.push(() => read().then(resolve, reject)));
 };
 ` + field + `.__original = true;
 })()`
	if err := chromedp.Do(ctx, evaluate[chromedp.Void](hold)); err != nil {
		t.Fatal(err)
	}
	// A change made elsewhere asks the page to refresh over the live feed.
	if code, out := w.ownerCall(cookie, http.MethodPatch, "/v1/settings", map[string]any{"unread_badge": false}); code != http.StatusOK {
		t.Fatalf("PATCH /v1/settings: %d %s", code, out)
	}
	waitFor(`window.__heldReads.length > 0`)

	typeBadValue(ctx, t, field)
	waitFor(field + `.validity.badInput`)
	clickSave := `[...` + field + `.closest('.panel').querySelectorAll('button.btn.primary')].find(b => b.textContent === 'Save').click()`
	if err := chromedp.Do(ctx, evaluate[chromedp.Void](clickSave)); err != nil {
		t.Fatal(err)
	}
	const message = `.closest('.field').querySelector('.form-error').textContent.includes('a whole number of minutes from 0 to 1440')`
	waitFor(field + message)

	// The refresh's answer comes back during the edit: the page keeps it undrawn (a draw would replace the field).
	const kept = "Number(document.querySelector('[data-settings-kept]')?.dataset.settingsKept || 0)"
	drawn, err := chromedp.Run(ctx, evaluate[float64](settingsRenders))
	if err != nil {
		t.Fatal(err)
	}
	if err := chromedp.Do(ctx, evaluate[chromedp.Void](`window.__heldReads.splice(0).forEach(go => go())`)); err != nil {
		t.Fatal(err)
	}
	waitFor(kept + ` > 0 || ` + settingsRenders + ` > ` + strconv.FormatFloat(drawn, 'f', -1, 64))
	still, err := chromedp.Run(ctx, evaluate[bool](field+`.__original === true && document.activeElement === `+field+` && `+field+`.validity.badInput && `+field+message))
	if err != nil {
		t.Fatal(err)
	}
	if !still {
		t.Fatal("the refresh replaced the field, or dropped its draft, focus or message")
	}
}
