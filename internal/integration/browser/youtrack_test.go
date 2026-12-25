//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

func TestYouTrackSettings(t *testing.T) {
	path := chromium(t)
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 1000}, {"phone", 390, 844}} {
		t.Run(size.name, func(t *testing.T) {
			w := newWorkWorld(t)
			w.seed(t.TempDir())
			cookie := w.signIn()
			options := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
			alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), options...)
			defer stopAlloc()
			browser, stopBrowser := chromedp.NewContext(alloc)
			defer stopBrowser()
			ctx, cancel := context.WithTimeout(browser, 45*time.Second)
			defer cancel()
			httpOnly := true
			if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
				_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			}), chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/settings?section=tracker")); err != nil {
				t.Fatal(err)
			}
			wait := func(js string) {
				t.Helper()
				if err := chromedp.Do(ctx, chromedp.Poll[chromedp.Void](js)); err != nil {
					t.Fatalf("%s: %v", js, err)
				}
			}
			eval := func(js string) {
				t.Helper()
				if _, err := chromedp.Run(ctx, chromedp.Evaluate[any](js)); err != nil {
					t.Fatal(err)
				}
			}
			wait(`!!document.querySelector('#settings-tracker select[aria-label="Tracker"]')`)
			eval(`var kind=document.querySelector('select[aria-label="Tracker"]');kind.value='youtrack';kind.dispatchEvent(new Event('change',{bubbles:true}));for(var entry of [['YouTrack project','PRJ'],['YouTrack instance URL','https://tracker.example.com/youtrack'],['YouTrack token file','/config/youtrack.toml']]){var field=document.querySelector('[aria-label="'+entry[0]+'"]');field.value=entry[1];field.dispatchEvent(new Event('input',{bubbles:true}));}`)
			wait(`!document.querySelector('.tracker-youtrack').classList.contains('hidden') && document.querySelector('.tracker-files').classList.contains('hidden') && document.querySelector('.tracker-youtrack').textContent.includes('read-only account')`)
			eval(`document.querySelector('.settings-save button[type="submit"]').click()`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('select[aria-label="Tracker"]').value==='youtrack'`)
			saved, err := w.st.GetProject(t.Context(), w.project.ID)
			if err != nil {
				t.Fatal(err)
			}
			var config struct {
				URL       string `json:"url"`
				TokenFile string `json:"token_file"`
			}
			if err := json.Unmarshal(saved.TrackerConfig, &config); err != nil {
				t.Fatal(err)
			}
			if saved.TrackerKind != "youtrack" || saved.TrackerRef == nil || *saved.TrackerRef != "PRJ" || config.URL != "https://tracker.example.com/youtrack" || config.TokenFile != "/config/youtrack.toml" {
				t.Fatal("YouTrack settings did not persist")
			}
			if err := chromedp.Do(ctx, chromedp.Reload()); err != nil {
				t.Fatal(err)
			}
			wait(`document.querySelector('[aria-label="YouTrack project"]')?.value==='PRJ' && document.querySelector('[aria-label="YouTrack instance URL"]')?.value==='https://tracker.example.com/youtrack' && document.querySelector('[aria-label="YouTrack token file"]')?.value==='/config/youtrack.toml'`)
			wait(`document.documentElement.scrollWidth<=innerWidth && document.fonts.status==='loaded'`)
			if dir := os.Getenv(EnvShots); dir != "" {
				if err := os.MkdirAll(dir, 0755); err != nil {
					t.Fatal(err)
				}
				wait(`(()=>{document.querySelector('.tracker-youtrack').scrollIntoView({block:'center',behavior:'instant'});return !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)})()`)
				screenshot, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "e3-youtrack-"+size.name+".png"), screenshot, 0644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
