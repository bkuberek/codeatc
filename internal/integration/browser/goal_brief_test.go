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

func TestProjectGoalAndBriefSettings(t *testing.T) {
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
			}), chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/settings?section=general")); err != nil {
				t.Fatal(err)
			}
			eval := func(js string) {
				t.Helper()
				if _, err := chromedp.Run(ctx, chromedp.Evaluate[any](js)); err != nil {
					t.Fatal(err)
				}
			}
			wait := func(js string) {
				t.Helper()
				if err := chromedp.Do(ctx, chromedp.Poll[chromedp.Void](js)); err != nil {
					t.Fatalf("%s: %v", js, err)
				}
			}

			wait(`!!document.querySelector('#settings-general [name="coordinator_brief"]') && document.querySelector('.settings-nav [aria-current]')?.dataset.section==='general'`)
			eval(`var goal=document.querySelector('[name="coordinator_brief"]');goal.value='Help teams plan work. Focus on reliable handoffs.';goal.dispatchEvent(new Event('input',{bubbles:true}));document.querySelector('.settings-save button[type="submit"]').click()`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('[name="coordinator_brief"]').value==='Help teams plan work. Focus on reliable handoffs.'`)
			saved, err := w.st.GetProject(t.Context(), w.project.ID)
			if err != nil || saved.CoordinatorBrief != "Help teams plan work. Focus on reliable handoffs." {
				t.Fatalf("goal not persisted: %v", err)
			}
			shot := func(panel string) {
				t.Helper()
				if dir := os.Getenv(EnvShots); dir != "" {
					if err := os.MkdirAll(dir, 0o755); err != nil {
						t.Fatal(err)
					}
					wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
					image, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, "p5-"+size.name+"-"+panel+".png"), image, 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			eval(`var goal=document.querySelector('[name="coordinator_brief"]');goal.value='';goal.dispatchEvent(new Event('input',{bubbles:true}));document.querySelector('.settings-save button[type="submit"]').click()`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('[name="coordinator_brief"]').value===''`)
			saved, err = w.st.GetProject(t.Context(), w.project.ID)
			if err != nil || saved.CoordinatorBrief != "" {
				t.Fatalf("goal not cleared: %v", err)
			}
			eval(`var goal=document.querySelector('[name="coordinator_brief"]');goal.value='Help teams plan work. Focus on reliable handoffs.';goal.dispatchEvent(new Event('input',{bubbles:true}));document.querySelector('.settings-save button[type="submit"]').click()`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('[name="coordinator_brief"]').value==='Help teams plan work. Focus on reliable handoffs.'`)
			shot("general")
			if size.name == "phone" {
				wait(`(()=>{let field=document.querySelector('[name="coordinator_brief"]');field.scrollIntoView({block:'center',behavior:'instant'});let r=field.getBoundingClientRect();return r.top>=0 && r.bottom<=innerHeight})()`)
				shot("general-goal")
			}
			eval(`document.querySelector('.settings-nav [data-section="coordinator"]').click()`)
			wait(`document.querySelector('.settings-nav [aria-current]')?.dataset.section==='coordinator'`)
			wait(`document.querySelector('#settings-coordinator').textContent.includes('The goal and rules are not sent.') && !!document.querySelector('[aria-label="Custom opening prompt (replaces the brief)"]')`)
			eval(`var prompt=document.querySelector('[aria-label="Custom opening prompt (replaces the brief)"]');prompt.value='Use this custom opening.';prompt.dispatchEvent(new Event('input',{bubbles:true}));document.querySelector('.settings-save button[type="submit"]').click()`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('[aria-label="Custom opening prompt (replaces the brief)"]').value==='Use this custom opening.'`)
			wait(`(()=>{let field=document.querySelector('[aria-label="Custom opening prompt (replaces the brief)"]');field.scrollIntoView({block:'center',behavior:'instant'});let r=field.getBoundingClientRect();return r.top>=0 && r.bottom<=innerHeight})()`)
			wait(`(()=>{let field=document.querySelector('[aria-describedby="custom-opening-prompt-warning"]');return field?.tagName==='TEXTAREA' && document.getElementById(field.getAttribute('aria-describedby')).textContent.includes('The goal and rules are not sent.')})()`)
			shot("coordinator")
			eval(`window.originalProjectBrief=LabAPI.projectBrief;LabAPI.projectBrief=function(){return Promise.reject(new Error('Preview unavailable'))};Array.from(document.querySelectorAll('#settings-coordinator button')).find(b=>b.textContent==='Preview brief').click()`)
			wait(`document.querySelector('.toast')?.textContent==='The brief could not be loaded.' && !document.querySelector('dialog[open]') && !!document.querySelector('#settings-coordinator')`)
			eval(`LabAPI.projectBrief=window.originalProjectBrief`)
			eval(`Array.from(document.querySelectorAll('#settings-coordinator button')).find(b=>b.textContent==='Preview brief').click()`)
			wait(`!!document.querySelector('dialog[open][aria-label="Brief preview"] .md') && document.querySelector('dialog[open]').textContent.includes('Help teams plan work. Focus on reliable handoffs.')`)
			wait(`!document.querySelector('dialog[open] .md').textContent.includes('Use this custom opening.') && document.documentElement.scrollWidth<=innerWidth`)
			wait(`document.querySelector('dialog[open]').textContent.includes('Save changes first') && document.querySelector('dialog[open]').scrollTop===0 && document.querySelector('dialog[open] h2').getBoundingClientRect().top>=0`)
			shot("brief-preview")
			eval(`document.querySelector('dialog[open] button').click();location.hash='#/projects/` + w.project.ID + `'`)
			wait(`Array.from(document.querySelectorAll('.panel')).some(p=>p.querySelector('h2')?.textContent==='Settings' && p.textContent.includes('Help teams plan work. Focus on reliable handoffs.'))`)
		})
	}
}
