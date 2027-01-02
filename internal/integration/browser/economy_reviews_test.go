//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The Economy section's Reviews group shows review sizing off by default, and saves only that key when the owner turns
// it on (console-api.md, "Project settings page"; coordinators.md, "Review sizing").
func TestProjectReviewSizingSetting(t *testing.T) {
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
			wait := bindPoll(ctx, t)
			wait(`!!document.querySelector('#economy-review-sizing')`)
			wait(`!document.querySelector('#economy-review-sizing').checked &&
				document.querySelector('[data-economy-reviews] .economy-default').textContent==='Default: off'`)
			if _, err := chromedp.Run(ctx, evaluate[any](`(()=>{const box=document.querySelector('#economy-review-sizing');box.checked=true;
				box.dispatchEvent(new Event('change',{bubbles:true}));__browserClick(document.querySelector('.settings-save button[type="submit"]'))})()`)); err != nil {
				t.Fatal(err)
			}
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('#economy-review-sizing').checked`)
			saved, err := w.st.GetProject(t.Context(), w.project.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !saved.EconomySettings().ReviewSizing {
				t.Fatalf("review sizing did not persist: %s", saved.Economy)
			}
			if set := string(saved.Economy); strings.Contains(set, "tier") || strings.Contains(set, "digest_") {
				t.Fatalf("the save sent keys that did not change: %s", set)
			}
			wait(`(()=>{document.querySelector('[data-economy-reviews]').scrollIntoView({block:'start',behavior:'instant'});return document.documentElement.scrollWidth<=innerWidth})()`)
			if dir := os.Getenv(EnvShots); dir != "" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
				shot, err := chromedp.Run(ctx, chromedp.Screenshot("[data-economy-reviews]", chromedp.NodeVisible))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "e3b-"+size.name+"-review-sizing.png"), shot, 0o644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// The reviewer's launch dialog says that a review is sized to the work it serves, names the tier, and lets the owner
// pick another; the start it sends names that tier only when the owner picks one (coordinators.md, "Review sizing";
// console-api.md, "Project settings page").
func TestReviewStartDialogShowsTheSizedTier(t *testing.T) {
	path := chromium(t)
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 1000}, {"phone", 390, 844}} {
		t.Run(size.name, func(t *testing.T) {
			w := newRoleWorld(t)
			ctx0, st, p := t.Context(), w.st, w.project
			economy := json.RawMessage(`{"review_sizing": true}`)
			if _, err := st.UpdateProject(ctx0, p.ID, store.ProjectUpdate{Economy: &economy}, "owner"); err != nil {
				t.Fatal(err)
			}
			reviewer, err := st.FindRole(ctx0, p.ID, "reviewer")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.UpdateRole(ctx0, reviewer.ID, store.RoleUpdate{Tier: ptr(protocol.TierDeep)}, "owner"); err != nil {
				t.Fatal(err)
			}
			author, _, err := st.CreateLaunch(ctx0, store.LaunchRequest{LaunchID: st.NewID(), MachineID: w.machine.ID, ProjectID: p.ID, Provider: store.ProviderClaude,
				Role: store.RoleWorker, Spec: json.RawMessage(`{}`), RequestedBy: store.SystemActor, Tier: protocol.TierLight})
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err = st.ApplyLaunchStarted(ctx0, store.LaunchStarted{LaunchID: *author.LaunchID, PID: 4900, ProcessStartedAt: st.Now().UnixMilli(),
				TmuxSocket: "/tmp/tmux-1000/lab-console", TmuxConsole: true, TmuxTarget: "lab-x:@9.%9"}); err != nil {
				t.Fatal(err)
			}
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
			}), chromedp.Navigate(w.base+"/#/projects/"+p.ID+"?tab=setup")); err != nil {
				t.Fatal(err)
			}
			wait := bindPoll(ctx, t)
			run := func(js string) {
				t.Helper()
				if _, err := chromedp.Run(ctx, evaluate[any](js)); err != nil {
					t.Fatal(err)
				}
			}
			wait(`!!document.querySelector('.role-card[data-role="reviewer"]')`)
			run(`(()=>{const b=[...document.querySelectorAll('.role-card[data-role="reviewer"] button')].find(b=>b.textContent==='Launch');b.scrollIntoView({block:'center'});__browserClick(b)})()`)
			wait(`!!document.querySelector('dialog.modal [name="tier"]') && !!document.querySelector('dialog.modal [data-review-tier]')`)
			// No session chosen yet: the role's own tier, and the rule.
			wait(`document.querySelector('dialog.modal [data-review-tier]').textContent.includes('Reviews are sized to the work') &&
				document.querySelector('dialog.modal [name="tier"] option[value=""]').textContent==='Its own: Deep'`)
			run(`(()=>{const s=document.querySelector('dialog.modal [name="for_lane"]');s.value=[...s.options].find(o=>o.value===` + jsString(author.Handle) + `||o.value===` + jsString(author.LaneID) + `).value;s.dispatchEvent(new Event('change'))})()`)
			wait(`document.querySelector('dialog.modal [data-review-tier]').dataset.reviewTier==='light' &&
				document.querySelector('dialog.modal [data-review-tier]').textContent.includes('runs at Light, the tier of') &&
				document.querySelector('dialog.modal [name="tier"] option[value=""]').textContent==='The work\u2019s tier: Light'`)
			wait(`document.querySelector('dialog.modal').scrollWidth<=document.querySelector('dialog.modal').clientWidth+1 && document.documentElement.scrollWidth<=innerWidth`)
			if dir := os.Getenv(EnvShots); dir != "" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				run(`document.querySelector('dialog.modal [name="tier"]').scrollIntoView({block:'center',behavior:'instant'})`)
				wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
				shot, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "e3b-"+size.name+"-review-start-dialog.png"), shot, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			// The owner overrides the tier: the start names it.
			run(`(()=>{window.__starts=[];LabAPI.startRole=function(p,r,req){window.__starts.push(req);return Promise.resolve({lane_id:'x'})};
				const s=document.querySelector('dialog.modal [name="tier"]');s.value='standard';s.dispatchEvent(new Event('change'));
				__browserClick(document.querySelector('dialog.modal button[type="submit"]'))})()`)
			wait(`window.__starts.length===1 && window.__starts[0].tier==='standard' && !!window.__starts[0].for_lane && !document.querySelector('dialog.modal')`)
		})
	}
}
