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
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// TestTheProjectOverview proves a project's Overview (console-api.md, "The project page") at 1440×900 and 390×844 in
// both schemes: Needs you in its order (a missing coordinator, then a request at the owner) with its links; Work's stacked bar and a stream's row from the summary's streams; Crew with the missing
// coordinator's Start, the workers and the free places, and its Roles link to the Setup tab's Roles panel; Capacity,
// Spend with the daily cap, Rules and Recent; two columns on a desk and one on a phone; and the Sessions tab's radar
// with the Machines and Streams sector modes. It keeps a screenshot of each with ATC_BROWSER_SHOTS set.
func TestTheProjectOverview(t *testing.T) {
	path := chromium(t)
	shots := os.Getenv(EnvShots)
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 900}, {"phone", 390, 844}} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size.name+"-"+scheme, func(t *testing.T) {
				w := newWorkWorldConfigured(t, nil, []coordinators.Option{coordinators.WithSupervisorStopped()})
				w.seed(t.TempDir())
				seedOverview(t, w)
				cookie := w.signIn()
				opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
				alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
				defer stopAlloc()
				browser, stopBrowser := chromedp.NewContext(alloc)
				defer stopBrowser()
				ctx, cancel := context.WithTimeout(browser, 90*time.Second)
				defer cancel()
				httpOnly := true
				if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					if _, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
						Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}}); err != nil {
						return err
					}
					_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
						Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
					return err
				}), chromedp.Navigate(w.base+"/#/projects/"+w.project.ID)); err != nil {
					t.Fatal(err)
				}
				wait := bindPoll(ctx, t)
				eval := func(js string) {
					t.Helper()
					if _, err := chromedp.Run(ctx, evaluate[any](js)); err != nil {
						t.Fatalf("%s: %v", js, err)
					}
				}
				read := func(js string) string {
					t.Helper()
					out, err := chromedp.Run(ctx, evaluate[string](js))
					if err != nil {
						t.Fatalf("%s: %v", js, err)
					}
					return out
				}
				shot := func(name string) {
					t.Helper()
					if shots == "" {
						return
					}
					if err := os.MkdirAll(shots, 0o755); err != nil {
						t.Fatal(err)
					}
					wait(`document.fonts.status === 'loaded' && !document.getAnimations().some(a => a.playState === 'running' && a.effect?.getComputedTiming().iterations !== Infinity)`)
					png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(shots, "project-overview-"+name+"-"+size.name+"-"+scheme+".png"), png, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				phone := size.name == "phone"

				// Needs you: the missing coordinator first, then the request, the launch approval and the held launch.
				wait(`document.querySelectorAll('.pneeds [data-need]').length === 2 && !!document.querySelector('.pguard') && !!document.querySelector('.pstream[data-stream="web"]')`)
				if got := read(`[...document.querySelectorAll('.pneeds [data-need]')].map(n => n.dataset.need).join(',')`); got != "coordinator,request" {
					t.Errorf("Needs you = %s", got)
				}
				if got := read(`document.querySelector('.pneeds .psec-sub').textContent + '|' + [...document.querySelectorAll('.pneeds .psec-links > *')].map(n => n.textContent).join(',')`); got != "2 items|Requests (1)" {
					t.Errorf("Needs you's head = %q", got)
				}
				if got := read(`(n => n.querySelector('.preq-kind').textContent + '|' + n.querySelector('.pitem').textContent + '|' + n.querySelector('.pneed-title').textContent + '|' + n.querySelector('.pneed-when').classList.contains('soon'))(document.querySelector('.pneeds [data-need="request"]'))`); got != "Approval|A5-work|Ship the overview?|true" {
					t.Errorf("the request's row = %q", got)
				}
				if got := read(`document.querySelector('.pneeds [data-need="coordinator"] button').textContent`); got != "Start coordinator" {
					t.Errorf("the coordinator's row offers %q", got)
				}

				// Work: the stacked bar in the Work page's order and the stream's own bar and cap.
				if got := read(`[...document.querySelectorAll('.pwork-sec .pworkbar.big .pwb')].map(n => n.className.replace('pwb pwb-', '') + n.style.flexGrow).join(',')`); got != "in_progress2,ready1,todo1,blocked1,done3" {
					t.Errorf("the work bar = %s", got)
				}
				if got := read(`(n => n.querySelector('.pstream-main').textContent + '|' + [...n.querySelectorAll('.pwb')].map(b => b.className.replace('pwb pwb-', '')).join('+') + '|' + n.querySelector('.pstream-cap').textContent)(document.querySelector('.pstream[data-stream="web"]'))`); got != "Weblabel web · web/|in_progress+ready|0 / 2" {
					t.Errorf("the stream's row = %q", got)
				}

				// Crew: the missing coordinator's Start, the three workers, the free places.
				if got := read(`(n => n.textContent.includes('coordinator:lab-console') + '|' + n.querySelector('button').textContent)(document.querySelector('.pcrew [data-crew="coordinator"]'))`); got != "true|Start" {
					t.Errorf("the coordinator's row = %q", got)
				}
				if got := read(`document.querySelectorAll('.pcrew [data-crew="worker"]').length + '|' + document.querySelector('.pcrew [data-crew="free"]').textContent`); got != "4|3 free worker places of 6 · paused: nothing launches" {
					t.Errorf("the crew = %q", got)
				}
				if got := read(`(n => n.querySelector('.pitem').textContent + '|' + n.querySelector('.pmember-title').textContent + '|' + n.querySelector('.pmember-link').getAttribute('href').startsWith('#/sessions/'))([...document.querySelectorAll('.pcrew [data-crew="worker"]')].find(n => n.querySelector('.pitem')))`); got != "A5-work|PR #61 open|true" {
					t.Errorf("a worker's row = %q", got)
				}

				// The side column: capacity with the machine, spend with the daily cap, rules and recent.
				if got := read(`document.querySelector('.pcapacity .pbignum').textContent + '|' + document.querySelector('.pcapacity .pmachine').textContent`); got != "3 of 6 workers|alpha4" {
					t.Errorf("capacity = %q", got)
				}
				if got := read(`document.querySelector('.pguard .sub').textContent`); !strings.HasSuffix(got, " of $100 cap") {
					t.Errorf("the daily cap = %q", got)
				}
				if got := read(`document.querySelector('.prules dd').textContent`); got != "Supervised" {
					t.Errorf("the rules = %q", got)
				}
				if got := read(`String(document.querySelectorAll('.precent .ptimeline li').length >= 1)`); got != "true" {
					t.Errorf("Recent is empty")
				}

				// Two columns on a desk, one on a phone; nothing scrolls sideways.
				layout := read(`(() => { const m = document.querySelector('.pov-main').getBoundingClientRect(), s = document.querySelector('.pov-side').getBoundingClientRect(); return s.left >= m.right ? 'columns' : s.top >= m.bottom ? 'stacked' : 'overlap'; })()`)
				if phone && layout != "stacked" || !phone && layout != "columns" {
					t.Errorf("the Overview's layout = %s", layout)
				}
				if got := read(`String(document.documentElement.scrollWidth <= innerWidth)`); got != "true" {
					t.Errorf("the Overview scrolls sideways")
				}
				shot("top")
				eval(`document.querySelector('.pcrew-sec').scrollIntoView({block: 'start'}); window.scrollBy(0, -110)`)
				shot("crew")

				// Crew's Roles link opens Setup at the Roles panel.
				eval(`__browserClick([...document.querySelectorAll('.pcrew-sec .psec-link')].find(b => b.textContent === 'Roles'))`)
				wait(`document.querySelector('.project-tab[data-tab="setup"]').getAttribute('aria-selected') === 'true' && location.hash.endsWith('?tab=setup') && !!document.querySelector('.psetup-tab > .psetup-roles .role-card') && document.querySelector('.psetup-tab').firstElementChild.classList.contains('psetup-roles')`)

				// The Sessions tab: the list, and the radar with the project's sector modes.
				eval(`__browserClick(document.querySelector('.project-tab[data-tab="sessions"]'))`)
				wait(`!!document.querySelector('.project-tab-panel .session-list [data-view="radar"]')`)
				eval(`__browserClick(document.querySelector('.project-tab-panel .session-list [data-view="radar"]'))`)
				wait(`!!document.querySelector('.project-tab-panel .radar-layout canvas') && document.querySelectorAll('[data-sectors]').length > 0`)
				if got := read(`[...document.querySelectorAll('[data-sectors]')].map(b => b.dataset.sectors).join(',')`); got != "machines,streams" {
					t.Errorf("the project's radar sectors = %s", got)
				}
				shot("radar")
				if size.name == "desk" && scheme == "light" {
					// The supervisor is held, so approvals and queue fixtures survive every read.
					lead, _, err := w.st.CreateLaunch(t.Context(), store.LaunchRequest{LaunchID: w.st.NewID(), MachineID: w.machine.ID, ProjectID: w.project.ID, Provider: store.ProviderCodex,
						Role: store.RoleCoordinator, Spec: json.RawMessage(`{"prompt":"x"}`), RequestedBy: store.OwnerActor("owner")})
					if err != nil {
						t.Fatal(err)
					}
					if _, made, err := w.st.CreateApproval(t.Context(), store.NewApproval{ProjectID: w.project.ID, RequestedByLaneID: lead.LaneID,
						LaunchID: w.st.NewID(), Provider: "codex", Request: json.RawMessage(`{"provider":"codex"}`)}); err != nil || !made {
						t.Fatalf("approval: %v, %v", made, err)
					}
					if _, _, err := w.st.CreateMessage(t.Context(), store.NewMessage{Address: protocol.AddressOwner, FromKind: store.FromSession, FromID: lead.LaneID,
						SenderSeq: 1, Kind: store.MsgInstruction, Body: "Which item comes next?"}); err != nil {
						t.Fatal(err)
					}
					if _, err := w.st.QueueLaunch(t.Context(), store.QueuedLaunch{LaunchID: w.st.NewID(), ProjectID: w.project.ID,
						RequestedByKind: store.FromOwner, RequestedByID: "owner", Request: json.RawMessage(`{"provider":"codex"}`), ExpiresAt: w.st.Now().Add(time.Hour).UnixMilli()}); err != nil {
						t.Fatal(err)
					}

					eval(`window.overviewWatch = LabLive.watch; LabLive.watch = function(o, f) { if (o.types && o.types.includes('launch.') && o.every === 30000) window.overviewRefresh = f; return window.overviewWatch(o, f); }; location.hash = '#/projects'`)
					wait(`!document.querySelector('.poverview')`)
					eval(`location.hash = '#/projects/` + w.project.ID + `?tab=overview'`)
					wait(`document.querySelector('.pneeds .psec-sub')?.textContent === '5 items'`)
					if got := read(`[...document.querySelectorAll('.pneeds [data-need]')].map(n => n.dataset.need).join(',')`); got != "coordinator,request,approval,thread" {
						t.Errorf("all attention = %s", got)
					}
					wait(`document.querySelector('.pneeds').textContent.includes('+ 1 more') && document.querySelector('.pneeds').textContent.includes('Approvals (2)') && document.querySelector('.pneeds').textContent.includes('Inbox (1)')`)
					eval(`__browserClick([...document.querySelectorAll('.pneeds button')].find(n => n.textContent === '+ 1 more'))`)
					wait(`document.querySelector('.project-tab[data-tab="approvals"]').getAttribute('aria-selected') === 'true' && !!document.querySelector('.launch-queue-rows')`)
					eval(`__browserClick(document.querySelector('.project-tab[data-tab="overview"]'))`)
					wait(`!!document.querySelector('.pneeds [data-need="thread"]')`)
					eval(`__browserClick([...document.querySelectorAll('.pneeds button')].find(n => n.textContent === 'Inbox (1)'))`)
					wait(`document.querySelector('.project-tab[data-tab="inbox"]').getAttribute('aria-selected') === 'true'`)
					if _, err := w.st.SetAutonomy(t.Context(), w.project.ID, store.AutonomyManual, "owner"); err != nil {
						t.Fatal(err)
					}
					eval(`location.hash = '#/projects'`)
					wait(`!document.querySelector('.poverview')`)
					eval(`location.hash = '#/projects/` + w.project.ID + `?tab=overview'`)
					wait(`!!document.querySelector('.pneeds [data-need="queued"]')`)
					if got := read(`[...document.querySelectorAll('.pneeds [data-need]')].map(n => n.dataset.need).join(',')`); got != "request,thread,queued" {
						t.Errorf("manual attention = %s", got)
					}
					// A failed refresh must replace attention with an error, never a calm empty queue.
					eval(`__browserClick(document.querySelector('.project-tab[data-tab="overview"]'))`)
					wait(`!!document.querySelector('.pneeds [data-need="request"]')`)
					for _, method := range []string{"requests", "inbox"} {
						eval(`window.overviewRead = LabAPI.` + method + `; LabAPI.` + method + ` = () => Promise.reject(new Error('Attention read failed'))`)
						eval(`window.overviewRefresh(); true`)
						wait(`!!document.querySelector('main .error') && !document.querySelector('.pneeds') && !document.body.textContent.includes('Nothing waits for you')`)
						eval(`LabAPI.` + method + ` = window.overviewRead`)
						eval(`window.overviewRefresh(); true`)
						wait(`!!document.querySelector('.pneeds [data-need="request"]') && !document.querySelector('main .error')`)
					}
				}
			})
		}
	}
}

// seedOverview makes the work world's project supervised and paused with no coordinator, a stream, a daily cap and a summary of
// its work, and gives it a request at the owner.
func seedOverview(t *testing.T, w *workWorld) {
	t.Helper()
	ctx := t.Context()
	if _, err := w.st.SetAutonomy(ctx, w.project.ID, store.AutonomySupervised, "owner"); err != nil {
		t.Fatal(err)
	}
	economy, six := json.RawMessage(`{"budget_guard": true, "daily_spend_cap_usd": 100}`), 6
	if _, err := w.st.UpdateProject(ctx, w.project.ID, store.ProjectUpdate{Economy: &economy, MaxWorkers: &six}, "owner"); err != nil {
		t.Fatal(err)
	}
	two := 2
	if _, err := w.st.CreateStream(ctx, w.project.ID, store.NewStream{Slug: "web", Name: "Web", ScopeKind: protocol.StreamScopeLabel, ScopeRef: "web",
		Paths: []string{"web/"}, MaxWorkers: &two}, store.OwnerActor("owner")); err != nil {
		t.Fatal(err)
	}
	summary := json.RawMessage(`{"counts":{"in_progress":2,"todo":2,"blocked":1,"done":3},"ready":1,"unknown":0,"dropped":0,"total":8,` +
		`"streams":{"web":{"counts":{"in_progress":1,"todo":1},"ready":1}}}`)
	if _, _, err := w.st.PutProjectWork(ctx, store.ProjectWork{ProjectID: w.project.ID, MachineID: &w.machine.ID, Summary: summary}); err != nil {
		t.Fatal(err)
	}
	asker, _, err := w.st.CreateLaunch(ctx, store.LaunchRequest{LaunchID: w.st.NewID(), MachineID: w.machine.ID, ProjectID: w.project.ID, Provider: store.ProviderCodex,
		Role: store.RoleDriven, Spec: json.RawMessage(`{"prompt":"x"}`), RequestedBy: store.OwnerActor("owner")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.CreateRequest(ctx, store.NewRequest{ID: w.st.NewID(), AskerLaneID: asker.LaneID, AskerGeneration: asker.Generation, ProjectID: w.project.ID,
		Kind: protocol.RequestApproval, Item: "A5-work", Question: "Ship the overview?", Options: []string{"Ship", "Wait"},
		ExpiresAt: w.st.Now().Add(30 * time.Minute).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.SetPaused(ctx, w.project.ID, true, "owner"); err != nil {
		t.Fatal(err)
	}
}
