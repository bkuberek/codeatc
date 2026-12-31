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
)

func TestProjectEconomySettings(t *testing.T) {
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
			}), chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/settings?section=economy")); err != nil {
				t.Fatal(err)
			}
			eval := func(js string) {
				t.Helper()
				if _, err := chromedp.Run(ctx, evaluate[any](js)); err != nil {
					t.Fatal(err)
				}
			}
			wait := bindPoll(ctx, t)
			// The Economy panel shows each setting at its default, with the default beside it (proposal 0011, "Settings and UI").
			wait(`!!document.querySelector('#economy-digest-hold') && document.querySelector('.settings-nav [aria-current]')?.dataset.section==='economy'`)
			wait(`document.querySelector('#economy-digest-hold').value==='0' && document.querySelector('#economy-digest-max').value==='10' && document.querySelectorAll('.economy-classes input:checked').length===6 && document.querySelectorAll('[data-economy] .economy-default').length===5 && document.querySelector('#economy-compact-above').value==='0' && document.querySelector('#economy-reuse-below').value==='0'`)
			// Hold 30 minutes and wake on launch starts: one PATCH of the keys that changed.
			eval(`var hold=document.querySelector('#economy-digest-hold');hold.value='30';hold.dispatchEvent(new Event('input',{bubbles:true}));var box=document.querySelector('#economy-class-launch_started');box.checked=false;box.dispatchEvent(new Event('change',{bubbles:true}));__browserClick(document.querySelector('.settings-save button[type="submit"]'))`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('#economy-digest-hold').value==='30' && !document.querySelector('#economy-class-launch_started').checked`)
			saved, err := w.st.GetProject(t.Context(), w.project.ID)
			if err != nil {
				t.Fatal(err)
			}
			if e := saved.EconomySettings(); e.DigestHoldMinutes != 30 || e.DigestMaxItems != 10 || len(e.DigestClasses) != 5 || slices.Contains(e.DigestClasses, "launch_started") {
				t.Fatalf("economy did not persist: %+v (%s)", e, saved.Economy)
			}
			if set := string(saved.Economy); !strings.Contains(set, "digest_hold_minutes") || strings.Contains(set, "digest_max_items") {
				t.Fatalf("the save sent keys that did not change: %s", set)
			}
			// Short contexts (coordinators.md, "Compaction"): compact above 150,000 tokens and reuse below 100,000, in a
			// second PATCH that leaves the digest settings as they are.
			eval(`for (const [id, v] of [['#economy-compact-above','150000'],['#economy-reuse-below','100000']]) {var f=document.querySelector(id);f.value=v;f.dispatchEvent(new Event('input',{bubbles:true}))};__browserClick(document.querySelector('.settings-save button[type="submit"]'))`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('#economy-compact-above').value==='150000' && document.querySelector('#economy-reuse-below').value==='100000'`)
			saved, err = w.st.GetProject(t.Context(), w.project.ID)
			if err != nil {
				t.Fatal(err)
			}
			if e := saved.EconomySettings(); e.CoordinatorCompactAboveTokens != 150000 || e.ReuseBelowTokens != 100000 || e.DigestHoldMinutes != 30 || len(e.DigestClasses) != 5 {
				t.Fatalf("short contexts did not persist: %+v (%s)", e, saved.Economy)
			}
			// A field left blank saves its default, never 0: the hold goes back to its default.
			eval(`var hold=document.querySelector('#economy-digest-hold');hold.value='';hold.dispatchEvent(new Event('input',{bubbles:true}));__browserClick(document.querySelector('.settings-save button[type="submit"]'))`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('#economy-digest-hold').value==='0'`)
			if saved, err = w.st.GetProject(t.Context(), w.project.ID); err != nil {
				t.Fatal(err)
			}
			if set := string(saved.Economy); strings.Contains(set, "digest_hold_minutes") || !strings.Contains(set, "digest_classes") {
				t.Fatalf("a blank hold did not save its default: %s", set)
			}
			wait(`(()=>{let field=document.querySelector('[data-economy]');field.scrollIntoView({block:'center',behavior:'instant'});return document.documentElement.scrollWidth<=innerWidth})()`)
			if dir := os.Getenv(EnvShots); dir != "" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
				shot, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "e2-"+size.name+"-economy-settings.png"), shot, 0o644); err != nil {
					t.Fatal(err)
				}
				wait(`(()=>{document.querySelector('#economy-compact-above').scrollIntoView({block:'center',behavior:'instant'});let r=document.querySelector('#economy-compact-above').getBoundingClientRect();return r.top>=0 && r.bottom<=innerHeight})()`)
				shot, err = chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "e5-"+size.name+"-short-contexts.png"), shot, 0o644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
