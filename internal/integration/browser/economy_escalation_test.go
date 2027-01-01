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

// The Economy section's Escalation group shows who picks the higher tier and the review rounds at their defaults, and
// saves only what changed in the economy patch (console-api.md, "Project settings page"; coordinators.md,
// "Escalation").
func TestProjectEscalationSettings(t *testing.T) {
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
			wait(`!!document.querySelector('#economy-escalation')`)
			wait(`document.querySelector('#economy-escalation').value==='coordinator' && document.querySelector('#economy-escalate-rounds').value==='2' &&
				document.querySelectorAll('[data-economy-escalation] .economy-default').length===2`)
			// The owner picks the higher tier, after 3 rounds: one PATCH of those two keys.
			eval(`(()=>{const set=(id,v,ev)=>{const n=document.querySelector(id);n.value=v;n.dispatchEvent(new Event(ev,{bubbles:true}))};
				set('#economy-escalation','owner','change');set('#economy-escalate-rounds','3','input');
				__browserClick(document.querySelector('.settings-save button[type="submit"]'))})()`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('#economy-escalation').value==='owner' && document.querySelector('#economy-escalate-rounds').value==='3'`)
			saved, err := w.st.GetProject(t.Context(), w.project.ID)
			if err != nil {
				t.Fatal(err)
			}
			if e := saved.EconomySettings(); e.Escalation != store.EscalationOwner || e.EscalateAfterReviewRounds != 3 {
				t.Fatalf("the escalation settings did not persist: %+v (%s)", e.Escalating, saved.Economy)
			}
			if set := string(saved.Economy); strings.Contains(set, "tier") || strings.Contains(set, "digest_") {
				t.Fatalf("the save sent keys that did not change: %s", set)
			}
			// Every option's label fits the select, at the phone width too: none is cut off.
			wait(`(()=>{const s=document.querySelector('#economy-escalation'),cs=getComputedStyle(s),c=document.createElement('canvas').getContext('2d');c.font=cs.fontStyle+' '+cs.fontWeight+' '+cs.fontSize+' '+cs.fontFamily;
				return [...s.options].every(o=>c.measureText(o.text).width<=s.clientWidth-parseFloat(cs.paddingLeft)-parseFloat(cs.paddingRight)-24)})()`)
			wait(`(()=>{let field=document.querySelector('[data-economy-escalation]');field.scrollIntoView({block:'start',behavior:'instant'});return document.documentElement.scrollWidth<=innerWidth})()`)
			if dir := os.Getenv(EnvShots); dir != "" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
				shot, err := chromedp.Run(ctx, chromedp.Screenshot("[data-economy-escalation]", chromedp.NodeVisible))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "e3a-"+size.name+"-escalation-settings.png"), shot, 0o644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// An escalation's radar card says which attempt it escalated (coordinators.md, "Escalation").
func TestRadarCardShowsTheEscalation(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	project, err := w.st.GetProjectBySlug(t.Context(), "harbor")
	if err != nil {
		t.Fatal(err)
	}
	machines, err := w.st.ListMachines(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	launch := func(tier, from string) store.Session {
		t.Helper()
		s, _, err := w.st.CreateLaunch(t.Context(), store.LaunchRequest{LaunchID: w.st.NewID(), MachineID: machines[0].ID, ProjectID: project.ID, Provider: store.ProviderClaude,
			Role: store.RoleWorker, Spec: json.RawMessage(`{"model":"opus","effort":"high"}`), Tier: tier, EscalatedFromLaneID: from, RequestedBy: store.OwnerActor("owner")})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	failed := launch(protocol.TierStandard, "")
	if _, _, err := w.st.EndSession(t.Context(), failed.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	up := launch(protocol.TierDeep, failed.LaneID)
	if _, _, err := w.st.ApplyLaunchStarted(t.Context(), store.LaunchStarted{LaunchID: *up.LaunchID, PID: 8102, ProcessStartedAt: w.st.Now().UnixMilli(), TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxConsole: true, TmuxTarget: "atc-alpha:@1.%2"}); err != nil {
		t.Fatal(err)
	}
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		t.Run(size, func(t *testing.T) {
			p := (&terminalWorld{world: w}).openTerminalPage(t, path, size, "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			p.prefix = "e3a-radar-escalated-" + size
			p.navigate(w.base + "/#/")
			p.waitFor(`document.querySelector('[data-view="radar"]')`)
			p.read(`String(__browserClick(document.querySelector('[data-view="radar"]')))`)
			p.waitFor(`document.querySelector('.radar-item[data-blip="` + up.LaneID + `"]')`)
			p.read(`String(__browserClick(document.querySelector('.radar-item[data-blip="` + up.LaneID + `"]')))`)
			p.waitFor(`document.querySelector('.radar-card .rc-escalated')?.textContent==='escalated from ` + failed.Handle + `' &&
				document.querySelector('.radar-card .rc-tier').textContent==='deep · opus · high'`)
			p.shoot("card")
			if errs := p.errs(); len(errs) > 0 {
				t.Fatal(errs)
			}
		})
	}
}
