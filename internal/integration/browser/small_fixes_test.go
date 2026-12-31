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
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	daemonwork "github.com/bkuberek/codeatc/internal/daemon/work"
	"github.com/bkuberek/codeatc/internal/store"
)

// TestSmallWebFixesInBrowser covers the small web UI fixes that need a real page: a Test connection answer that is not
// the latest is dropped, Settings keeps an edit and its refusal across a refresh and refuses a cap it cannot read, the
// inbox badge ignores an older failed read, the Work page follows the project's autonomy and a hidden tab opens no stream.
// With ATC_BROWSER_SHOTS set it keeps a screenshot of the Settings page after its refusal.
func TestSmallWebFixesInBrowser(t *testing.T) {
	binary := chromium(t)
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 1000}, {"phone", 390, 844}} {
		t.Run(size.name, func(t *testing.T) {
			w := newWorkWorld(t)
			w.seed(t.TempDir())
			daemonCtx, stopDaemon := context.WithCancel(t.Context())
			t.Cleanup(stopDaemon)
			w.labd(daemonCtx, daemonwork.Env{})
			cookie := w.signIn()
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(binary), chromedp.NoSandbox)
			alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer stopAlloc()
			browser, stopBrowser := chromedp.NewContext(alloc)
			defer stopBrowser()
			ctx, cancel := context.WithTimeout(browser, 90*time.Second)
			defer cancel()
			httpOnly := true
			if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
				_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			}), chromedp.Navigate(w.base+"/#/projects")); err != nil {
				t.Fatal(err)
			}
			eval := func(js string) {
				t.Helper()
				if _, err := chromedp.Run(ctx, evaluate[any](js)); err != nil {
					t.Fatal(err)
				}
			}
			value := func(js string) string {
				t.Helper()
				v, err := chromedp.Run(ctx, evaluate[string](js))
				if err != nil {
					t.Fatal(err)
				}
				return v
			}
			wait := bindPoll(ctx, t)
			wait(`!!document.querySelector('.nav, .tabbar') && !!window.LabAPI && !!window.LabLive`)

			// The inbox badge: a read that fails after a newer one succeeded leaves the count the page shows.
			eval(`window.inboxReads = []; LabAPI.inbox = function () { return new Promise(function (resolve, reject) { window.inboxReads.push({ resolve: resolve, reject: reject }); }); };
				window.inboxBadges = function () { return Array.from(document.querySelectorAll('a[href="#/inbox"] .nav-badge')).filter(function (b) { return !b.classList.contains('hidden'); }).map(function (b) { return b.textContent; }).join(','); };
				window.dispatchEvent(new Event('atc:inbox-read'))`)
			wait(`window.inboxReads.length >= 1`)
			// The second read must begin at a later millisecond than the first.
			eval(`window.firstRead = window.inboxReads.length - 1; (function () { var t = Date.now(); while (Date.now() === t) {} })(); window.dispatchEvent(new Event('atc:inbox-read'))`)
			wait(`window.inboxReads.length >= window.firstRead + 2`)
			eval(`window.inboxReads[window.firstRead + 1].resolve({ unread: 7, awaiting: 0, messages: [] })`)
			wait(`window.inboxBadges() === '7' || window.inboxBadges() === '7,7'`)
			eval(`window.inboxReads[window.firstRead].reject(new Error('the console did not answer'))`)
			wait(`document.title.indexOf('7') >= 0`)
			if got := value(`window.inboxBadges()`); got != "7" && got != "7,7" {
				t.Errorf("after the older read failed the inbox badges show %q, want 7", got)
			}

			// Test connection: the answer of the earlier test, arriving last, does not replace the later one's.
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/settings?section=tracker")); err != nil {
				t.Fatal(err)
			}
			wait(`!!document.querySelector('.tracker-field')`)
			// testsSettled counts the answers whose handlers have run: the page's handler is on the promise it gets back, and
			// the count is three hops of the microtask queue behind it.
			eval(`window.trackerTests = []; window.testsSettled = 0; LabAPI.workTest = function () { var q = new Promise(function (resolve) { window.trackerTests.push(resolve); }).then(function (v) { return v; });
					q.then(function () {}).then(function () {}).then(function () { window.testsSettled++; }); return q; };
				var press = function () { var b = [].filter.call(document.querySelectorAll('.tracker-field button'), function (b) { return b.textContent === 'Test connection'; })[0]; b.click(); };
				press(); press();`)
			wait(`window.trackerTests.length === 2`)
			eval(`window.trackerTests[1]({ ok: false, machine: 'alpha', error: { code: 'tracker_unreadable', message: 'The reference is wrong.' } })`)
			wait(`window.testsSettled === 1 && !!document.querySelector('.tracker-test .error')`)
			eval(`window.trackerTests[0]({ ok: true, machine: 'alpha', total: 500, counts: { todo: 500 }, samples: [], states: [] })`)
			wait(`window.testsSettled === 2`)
			if got := value(`document.querySelector('.tracker-test').textContent`); !strings.Contains(got, "The reference is wrong.") || strings.Contains(got, "500 items") {
				t.Errorf("Test connection shows %q after the earlier test answered last", got)
			}

			// Settings: a refused edit and its message survive a refresh; a cap text cannot be read is refused.
			eval(`window.originalWatch = LabLive.watch; LabLive.watch = function (opts, fn) { if (opts.types.indexOf('console.settings_changed') >= 0) window.settingsRefresh = fn; return window.originalWatch(opts, fn); };
				window.settingsReads = 0; var read = LabAPI.settings; LabAPI.settings = function () { window.settingsReads++; return read.apply(this, arguments); };
				window.capSaves = []; LabAPI.setWorkerCap = function (id, cap) { window.capSaves.push(cap); return Promise.resolve({}); };
				LabAPI.updateSettings = function () { return Promise.reject(new Error('time_zone: Mars/Phobos is not a time zone')); };
				location.hash = '#/settings'`)
			wait(`!!document.querySelector('input[data-focus-key="zone"]') && !!window.settingsRefresh && !!document.querySelector('input[data-focus-key^="cap-"]')`)
			eval(`window.zoneInput = document.querySelector('input[data-focus-key="zone"]'); window.zoneInput.value = 'Mars/Phobos'; window.zoneInput.dispatchEvent(new Event('input', { bubbles: true }));
				__browserClick(Array.from(document.querySelectorAll('button')).find(function (b) { return b.textContent === 'Save'; }))`)
			wait(`document.querySelector('.form-error').textContent.indexOf('Mars/Phobos') >= 0`)
			// The refresh is the page's own load: it is done when the promise it answers is, whether it read and drew or left the page alone.
			eval(`window.refreshed = false; window.settingsRefresh().then(function () { window.refreshed = true; })`)
			wait(`window.refreshed`)
			if got := value(`JSON.stringify([document.querySelector('input[data-focus-key="zone"]') === window.zoneInput, document.querySelector('input[data-focus-key="zone"]').value, document.querySelector('.form-error').textContent])`); got != `[true,"Mars/Phobos","time_zone: Mars/Phobos is not a time zone"]` {
				t.Errorf("after a refresh the zone field and its refusal are %s", got)
			}
			shot := func(name string) {
				t.Helper()
				dir := os.Getenv(EnvShots)
				if dir == "" {
					return
				}
				wait(`document.fonts.status==='loaded'`)
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				image, err := chromedp.Run(ctx, chromedp.FullScreenshot(90))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "x109-"+size.name+"-"+name+".png"), image, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			shot("settings-refused")
			// A cap of text the field cannot parse reads as empty: the save is refused, not sent as "the default".
			if err := chromedp.Do(ctx, chromedp.Focus(`input[data-focus-key^="cap-"]`), chromedp.KeyEvent("e")); err != nil {
				t.Fatal(err)
			}
			wait(`document.querySelector('input[data-focus-key^="cap-"]').validity.badInput`)
			eval(`__browserClick(document.querySelector('input[data-focus-key^="cap-"]').closest('.btn-row').querySelector('button'))`)
			wait(`!!document.querySelector('.toast') && document.querySelector('.toast').textContent.indexOf('whole number') >= 0`)
			if got := value(`JSON.stringify(window.capSaves)`); got != "[]" {
				t.Errorf("a cap of text was sent: %s", got)
			}

			// The Work page: the ready queue follows the project's autonomy without a reload.
			if _, err := w.st.SetAutonomy(ctx, w.project.ID, store.AutonomyManual, "owner"); err != nil {
				t.Fatal(err)
			}
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/work")); err != nil {
				t.Fatal(err)
			}
			wait(`!!document.querySelector('.work-filters') && document.querySelectorAll('.work-ready, .work-ready-list').length > 0`)
			if _, err := w.st.SetAutonomy(ctx, w.project.ID, store.AutonomySupervised, "owner"); err != nil {
				t.Fatal(err)
			}
			wait(`document.querySelectorAll('.work-ready, .work-ready-list').length === 0`)

			// A Work page opened in a hidden tab opens no stream until the tab is shown.
			eval(`location.hash = '#/projects'`)
			wait(`!document.querySelector('.work-filters')`)
			eval(`window.streams = 0; var Source = window.EventSource; window.EventSource = function (url) { window.streams++; return new Source(url); }; window.EventSource.CLOSED = Source.CLOSED;
				Object.defineProperty(document, 'hidden', { configurable: true, get: function () { return true; } });
				location.hash = '#/projects/` + w.project.ID + `/work'`)
			// The page puts the panel in and calls show() in the same task, which opens the stream: the panel in view means open() has run.
			wait(`!!document.querySelector('.work-page')`)
			if got := value(`String(window.streams)`); got != "0" {
				t.Errorf("a hidden tab opened %s Work streams", got)
			}
			eval(`Object.defineProperty(document, 'hidden', { configurable: true, get: function () { return false; } }); document.dispatchEvent(new Event('visibilitychange'))`)
			wait(`window.streams === 1`)
		})
	}
}
