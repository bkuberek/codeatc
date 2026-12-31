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

// The Economy section's Tiers group shows each tier at its default, and saves only what changed in the economy patch
// (console-api.md, "Project settings page"; coordinators.md, "Tiers").
func TestProjectTierSettings(t *testing.T) {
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
			// Every tier at its default: light empty, the coordinator Claude sonnet at medium; the coordinator chooses,
			// standard by default, bugs first.
			wait(`!!document.querySelector('#tier-light-claude-model')`)
			wait(`document.querySelector('#tier-light-claude-model').value==='' && document.querySelector('#tier-coordinator-claude-model').value==='sonnet' &&
				document.querySelector('#tier-coordinator-claude-effort').value==='medium' && document.querySelector('#tier-coordinator-codex-effort').value==='low' &&
				document.querySelector('#economy-tier-choice').value==='coordinator' && document.querySelector('#economy-default-tier').value==='standard' &&
				document.querySelector('#economy-bugs-first').checked && document.querySelector('#economy-bug-labels').value==='bug, regression' &&
				document.querySelector('#economy-risk-deep').value==='design, migration, security' &&
				document.querySelectorAll('[data-economy-tiers] .economy-default').length===14`)
			// Light runs Claude haiku at low effort, bugs no longer first, db is deep: one PATCH of the keys that changed.
			eval(`(()=>{const set=(id,v,ev)=>{const n=document.querySelector(id);n.value=v;n.dispatchEvent(new Event(ev,{bubbles:true}))};
				set('#tier-light-claude-model','haiku','input');set('#tier-light-claude-effort','low','change');set('#economy-risk-deep','design, migration, security, db','input');
				const box=document.querySelector('#economy-bugs-first');box.checked=false;box.dispatchEvent(new Event('change',{bubbles:true}));
				__browserClick(document.querySelector('.settings-save button[type="submit"]'))})()`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('#tier-light-claude-model').value==='haiku' && !document.querySelector('#economy-bugs-first').checked`)
			saved, err := w.st.GetProject(t.Context(), w.project.ID)
			if err != nil {
				t.Fatal(err)
			}
			e := saved.EconomySettings()
			if l := e.Entry(protocol.TierLight, protocol.ProviderClaude); l.Model != "haiku" || l.Effort != "low" || e.BugsFirst || e.RiskLabels["db"] != protocol.TierDeep {
				t.Fatalf("the tiers did not persist: %+v (%s)", e.Tiering, saved.Economy)
			}
			if set := string(saved.Economy); strings.Contains(set, "tier_choice") || strings.Contains(set, "default_tier") || strings.Contains(set, "digest_") {
				t.Fatalf("the save sent keys that did not change: %s", set)
			}
			// The stored tiers name only the cell the owner changed, so the defaults (the coordinator tier among them)
			// stay defaults.
			var stored struct {
				Tiers map[string]map[string]store.TierEntry `json:"tiers"`
			}
			if err := json.Unmarshal(saved.Economy, &stored); err != nil {
				t.Fatal(err)
			}
			if len(stored.Tiers) != 1 || len(stored.Tiers["light"]) != 1 || stored.Tiers["light"]["claude"].Model != "haiku" {
				t.Fatalf("the save pinned cells the owner left at their default: %s", saved.Economy)
			}
			// The table scrolls inside its own box; the page never scrolls sideways.
			wait(`(()=>{let field=document.querySelector('[data-economy-tiers]');field.scrollIntoView({block:'start',behavior:'instant'});return document.documentElement.scrollWidth<=innerWidth})()`)
			if dir := os.Getenv(EnvShots); dir != "" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
				shot, err := chromedp.Run(ctx, chromedp.Screenshot("[data-economy-tiers]", chromedp.NodeVisible))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "e1-"+size.name+"-tier-settings.png"), shot, 0o644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// A session's radar card says the tier it was launched at, with its model and effort (coordinators.md, "Tiers").
func TestRadarCardShowsTheTier(t *testing.T) {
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
	s, _, err := w.st.CreateLaunch(t.Context(), store.LaunchRequest{LaunchID: w.st.NewID(), MachineID: machines[0].ID, ProjectID: project.ID, Provider: store.ProviderClaude,
		Role: store.RoleWorker, Spec: json.RawMessage(`{"model":"haiku","effort":"low"}`), Tier: protocol.TierLight, TierReason: "a doc fix", RequestedBy: store.OwnerActor("owner")})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.st.ApplyLaunchStarted(t.Context(), store.LaunchStarted{LaunchID: *s.LaunchID, PID: 8101, ProcessStartedAt: w.st.Now().UnixMilli(), TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxConsole: true, TmuxTarget: "atc-alpha:@1.%1"}); err != nil {
		t.Fatal(err)
	}
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		t.Run(size, func(t *testing.T) {
			p := (&terminalWorld{world: w}).openTerminalPage(t, path, size, "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			p.prefix = "e1-radar-tier-" + size
			p.navigate(w.base + "/#/")
			p.waitFor(`document.querySelector('[data-view="radar"]')`)
			p.read(`String(__browserClick(document.querySelector('[data-view="radar"]')))`)
			p.waitFor(`document.querySelector('.radar-item[data-blip="` + s.LaneID + `"]')`)
			p.read(`String(__browserClick(document.querySelector('.radar-item[data-blip="` + s.LaneID + `"]')))`)
			p.waitFor(`document.querySelector('.radar-card .rc-tier')?.textContent==='light · haiku · low' && document.querySelector('.radar-card .rc-tier').title==='a doc fix'`)
			p.shoot("card")
			if errs := p.errs(); len(errs) > 0 {
				t.Fatal(errs)
			}
		})
	}
}
