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

func TestLinearTrackerSettings(t *testing.T) {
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
			ctx, cancel := context.WithTimeout(browser, 60*time.Second)
			defer cancel()
			httpOnly := true
			if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
				_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			}), chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/settings?section=tracker")); err != nil {
				t.Fatal(err)
			}
			eval := func(js string) {
				t.Helper()
				if _, err := chromedp.Run(ctx, evaluate[any](js)); err != nil {
					t.Fatal(err)
				}
			}
			wait := bindPoll(ctx, t)
			wait(`!!document.querySelector('#settings-tracker [aria-label="Tracker"]')`)
			eval(`var k=document.querySelector('#settings-tracker [aria-label="Tracker"]');k.value='linear';k.dispatchEvent(new Event('change',{bubbles:true}));`)
			wait(`!document.querySelector('.tracker-linear').classList.contains('hidden')`)
			eval(`function setLinear(label,value){let n=document.querySelector('[aria-label="'+label+'"]');n.value=value;n.dispatchEvent(new Event('input',{bubbles:true}));}setLinear('Linear team key','ENG');setLinear('Linear project UUID (optional)','00000000-0000-4000-8000-000000000001');setLinear('Linear key file on tracker machine','/srv/credentials/linear.toml');`)
			wait(`!document.querySelector('.settings-save').classList.contains('hidden')`)
			eval(`__browserClick(document.querySelector('.settings-save button[type="submit"]'))`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('[aria-label="Tracker"]').value==='linear'`)
			saved, err := w.st.GetProject(t.Context(), w.project.ID)
			if err != nil {
				t.Fatal(err)
			}
			var config map[string]any
			if err := json.Unmarshal(saved.TrackerConfig, &config); err != nil {
				t.Fatal(err)
			}
			if saved.TrackerKind != "linear" || saved.TrackerRef == nil || *saved.TrackerRef != "ENG" || config["token_file"] != "/srv/credentials/linear.toml" || config["project"] != "00000000-0000-4000-8000-000000000001" {
				t.Fatalf("settings not saved: kind=%s config=%v", saved.TrackerKind, config)
			}
			reloadPage(ctx, t)
			wait(`document.querySelector('[aria-label="Tracker"]')?.value==='linear' && document.querySelector('[aria-label="Linear team key"]')?.value==='ENG' && document.querySelector('[aria-label="Linear key file on tracker machine"]')?.value==='/srv/credentials/linear.toml'`)
			eval(`function setLinear(label,value){let n=document.querySelector('[aria-label="'+label+'"]');n.value=value;n.dispatchEvent(new Event('input',{bubbles:true}));}setLinear('Linear team key','');setLinear('Linear project UUID (optional)','');setLinear('Linear project UUIDs','00000000-0000-4000-8000-000000000001, 00000000-0000-4000-8000-000000000002');let scope=document.querySelector('[aria-label="Linear scope"]');scope.value='mine';scope.dispatchEvent(new Event('change',{bubbles:true}));let assigned=document.querySelector('[aria-label="Linear issues assigned to me"]');assigned.checked=true;assigned.dispatchEvent(new Event('change',{bubbles:true}));`)
			wait(`!document.querySelector('.settings-save').classList.contains('hidden')`)
			eval(`__browserClick(document.querySelector('.settings-save button[type="submit"]'))`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden')`)
			saved, err = w.st.GetProject(t.Context(), w.project.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err = json.Unmarshal(saved.TrackerConfig, &config); err != nil {
				t.Fatal(err)
			}
			if saved.TrackerRef != nil || config["scope"] != "mine" || config["assigned_to_me"] != true || len(config["projects"].([]any)) != 2 {
				t.Fatalf("mine settings not saved: %+v", saved)
			}
			reloadPage(ctx, t)
			wait(`document.querySelector('[aria-label="Linear scope"]')?.value==='mine' && document.querySelector('[aria-label="Linear issues assigned to me"]')?.checked && document.querySelector('[aria-label="Linear team key"]')?.value==='' && document.querySelector('[aria-label="Linear project UUIDs"]')?.value.includes('000000000002')`)
			wait(`document.documentElement.scrollWidth<=innerWidth+1`)
			eval(`document.querySelector('.tracker-linear').scrollIntoView({block:'center'})`)
			if dir := os.Getenv(EnvShots); dir != "" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
				image, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "e6-linear-settings-"+size.name+".png"), image, 0o644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
