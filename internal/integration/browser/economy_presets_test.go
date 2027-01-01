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
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/store"
)

// The Models and tiers panel's presets (console-api.md, "Project settings page", "Economy presets"): Economy fills
// every field once, an edited cell makes it "Economy, edited", Save persists both through a reload, and Defaults
// restores the defaults. The console's Defaults for new projects panel takes the same presets. Desk and phone, light
// and dark.
func TestModelsAndTiersPresets(t *testing.T) {
	path := chromium(t)
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, run := range []struct {
		name          string
		width, height int64
		mobile        bool
		scheme        string
	}{{"desk-light", 1440, 1000, false, "light"}, {"desk-dark", 1440, 1000, false, "dark"}, {"phone-light", 390, 844, true, "light"}, {"phone-dark", 390, 844, true, "dark"}} {
		t.Run(run.name, func(t *testing.T) {
			w := newWorkWorld(t)
			w.seed(t.TempDir())
			cookie := w.signIn()
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
			alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer stopAlloc()
			browser, stopBrowser := chromedp.NewContext(alloc)
			defer stopBrowser()
			ctx, cancel := context.WithTimeout(browser, 90*time.Second)
			defer cancel()
			emulate := chromedp.EmulateViewport(run.width, run.height)
			if run.mobile {
				emulate = chromedp.EmulateViewport(run.width, run.height, chromedp.EmulateMobile, chromedp.EmulateScale(2))
			}
			httpOnly := true
			if err := chromedp.Do(ctx, emulate, chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
				if _, err := cdp.Call(ctx, target, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
					Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: run.scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}}); err != nil {
					return err
				}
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
			shoot := func(name, selector string) {
				t.Helper()
				if shots == "" {
					return
				}
				wait(`(()=>{let el=document.querySelector(` + jsString(selector) + `);el.scrollIntoView({block:'start',behavior:'instant'});return document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)})()`)
				shot, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(shots, "e6-"+run.name+"-"+name+".png"), shot, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			project := func() store.Project {
				t.Helper()
				p, err := w.st.GetProject(t.Context(), w.project.ID)
				if err != nil {
					t.Fatal(err)
				}
				return p
			}
			status := `document.querySelector('[data-economy-presets] [data-preset-status]')?.textContent`
			save := `__browserClick(document.querySelector('.settings-save button[type="submit"]'))`
			saved := `document.querySelector('.settings-save').classList.contains('hidden')`
			idle := `document.querySelector('[name="stop_idle_workers_after_minutes"]').value`

			// A new project is at the defaults; the panel is titled Models and tiers and the Coordinator panel shows its tier.
			wait(status + `==='Defaults' && document.querySelector('#settings-economy h2, #settings-economy h3')?.textContent.includes('Models and tiers')`)
			wait(`document.querySelector('[data-coordinator-tier]').textContent==='Claude sonnet, medium · Codex the CLI’s default model, low'`)
			// Economy fills every field once and saves nothing yet.
			eval(`__browserClick(document.querySelector('[data-economy-presets] [data-preset="economy"]'))`)
			wait(status + `==='Economy' && document.querySelector('#tier-deep-claude-model').value==='opus' && document.querySelector('#tier-standard-claude-effort').value==='high' && document.querySelector('#tier-light-codex-effort').value==='low' && document.querySelector('#economy-compact-above').value==='150000' && document.querySelector('#economy-reuse-below').value==='100000' && document.querySelector('#economy-digest-hold').value==='30' && document.querySelector('#economy-review-sizing').checked && !document.querySelector('#economy-budget-guard').checked && ` + idle + `==='10' && !document.querySelector('.settings-save').classList.contains('hidden')`)
			if p := project(); string(p.Economy) != "{}" && string(p.Economy) != "" {
				t.Fatalf("applying a preset saved: %s", p.Economy)
			}
			// One cell edited: Economy, edited.
			eval(`var m=document.querySelector('#tier-light-claude-model');m.value='haiku';m.dispatchEvent(new Event('input',{bubbles:true}))`)
			wait(status + `==='Economy, edited'`)
			shoot("presets", "#settings-economy")
			eval(save)
			wait(saved)
			p := project()
			e := p.EconomySettings()
			if e.Preset != store.PresetEconomy || e.Entry("light", "claude").Model != "haiku" || e.Entry("deep", "claude").Model != "opus" || e.CoordinatorCompactAboveTokens != 150000 ||
				e.ReuseBelowTokens != 100000 || !e.ReviewSizing || e.Enabled || p.StopIdleWorkersAfterMinutes != 10 {
				t.Fatalf("Economy did not persist: %s, idle %d", p.Economy, p.StopIdleWorkersAfterMinutes)
			}
			// A reload keeps the values and the status.
			reloadPage(ctx, t)
			wait(status + `==='Economy, edited' && document.querySelector('#tier-light-claude-model').value==='haiku' && ` + idle + `==='10'`)
			shoot("tiers", "[data-economy-tiers]")
			wait(`document.querySelector('[data-coordinator-tier]').textContent.startsWith('Claude sonnet, medium')`)
			shoot("coordinator", "#settings-coordinator")
			// Defaults restores every field, and the idle stop.
			eval(`__browserClick(document.querySelector('[data-economy-presets] [data-preset="defaults"]'))`)
			wait(status + `==='Defaults' && document.querySelector('#tier-light-claude-model').value==='' && document.querySelector('#tier-deep-claude-model').value==='' && document.querySelector('#economy-compact-above').value==='0' && ` + idle + `==='30'`)
			eval(save)
			wait(saved + ` && ` + status + `==='Defaults'`)
			p = project()
			got, want := p.EconomySettings(), store.ParseEconomy(nil)
			got.Preset = ""
			a, _ := json.Marshal(got)
			b, _ := json.Marshal(want)
			if string(a) != string(b) || p.EconomySettings().Preset != store.PresetDefaults || p.StopIdleWorkersAfterMinutes != 30 {
				t.Fatalf("Defaults did not restore the defaults: %s, idle %d", p.Economy, p.StopIdleWorkersAfterMinutes)
			}
			wait(`document.documentElement.scrollWidth<=innerWidth`)

			// The console's Defaults for new projects: the same panel, its own Save.
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/settings")); err != nil {
				t.Fatal(err)
			}
			panel := `document.querySelector('[data-new-project-defaults]')`
			wait(panel + `?.querySelector('[data-preset-status]')?.textContent==='Defaults'`)
			eval(`__browserClick(` + panel + `.querySelector('[data-preset="economy"]'))`)
			wait(panel + `.querySelector('[data-preset-status]').textContent==='Economy' && document.querySelector('#new-project-idle').value==='10' && !` + panel + `.querySelector('[data-save-defaults]').disabled`)
			shoot("new-projects", "[data-new-project-defaults]")
			eval(`__browserClick(` + panel + `.querySelector('[data-save-defaults]'))`)
			// The panel is drawn anew once the save is answered: no unsaved change is counted.
			wait(panel + `.querySelector('[data-preset-status]').textContent==='Economy' && ` + panel + `.querySelector('[data-unsaved-count]').textContent==='' && ` + panel + `.querySelector('[data-save-defaults]').disabled`)
			s, err := w.st.GetSettings(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if e := store.ParseEconomy(json.RawMessage(s.NewProjectEconomy)); e.Preset != store.PresetEconomy || e.CoordinatorCompactAboveTokens != 150000 || s.NewProjectStopIdleMinutes != 10 {
				t.Fatalf("the defaults for new projects = %s, idle %d", s.NewProjectEconomy, s.NewProjectStopIdleMinutes)
			}
			wait(`document.documentElement.scrollWidth<=innerWidth`)

			// Unsaved defaults survive a refresh of the page, which still redraws the rest; Discard returns them.
			eval(`__browserClick(` + panel + `.querySelector('[data-preset="defaults"]'))`)
			wait(panel + `.querySelector('[data-preset-status]').textContent==='Defaults' && ` + panel + `.querySelector('[data-unsaved-count]').textContent!==''`)
			eval(`window.__capBefore=document.querySelector('[data-focus-key="cap"]');window.__panelBefore=` + panel + `;var c=window.__capBefore;c.value='5';c.dispatchEvent(new Event('input',{bubbles:true}));__browserClick(c.closest('.settings-form').querySelector('.btn.primary'))`)
			wait(`document.querySelector('[data-focus-key="cap"]')!==window.__capBefore && document.querySelector('[data-focus-key="cap"]').value==='5'`)
			wait(panel + `===window.__panelBefore && ` + panel + `.querySelector('[data-preset-status]').textContent==='Defaults' && ` + panel + `.querySelector('[data-unsaved-count]').textContent!==''`)
			shoot("new-projects-unsaved", "[data-new-project-defaults]")
			eval(`__browserClick(` + panel + `.querySelector('[data-discard-defaults]'))`)
			wait(panel + `.querySelector('[data-preset-status]').textContent==='Economy' && ` + panel + `.querySelector('[data-unsaved-count]').textContent==='' && ` + panel + `.querySelector('[data-save-defaults]').disabled && ` + panel + `.querySelector('[data-discard-defaults]').disabled`)
			wait(`document.documentElement.scrollWidth<=innerWidth`)
		})
	}
}
