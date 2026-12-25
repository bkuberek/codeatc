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

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

func TestLaunchEffortAndCoordinatorDirectoryInBrowser(t *testing.T) {
	path := chromium(t)
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 1000}, {"phone", 390, 844}} {
		t.Run(size.name, func(t *testing.T) {
			w := newFolderWorld(t)
			st := w.st
			manifest := json.RawMessage(`{"hostname":"alpha","os":"linux","arch":"amd64","tmux":{"present":true},"features":["folders","roles","launch_options","launch_effort"]}`)
			before, err := st.GetMachine(t.Context(), w.machine.ID)
			if err != nil {
				t.Fatal(err)
			}
			opened, err := st.OpenMachineSession(t.Context(), w.machine.ID, store.SessionOpen{Protocol: protocol.Version, LabdVersion: "0.10.0", Manifest: manifest})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.RecordHeartbeat(t.Context(), w.machine.ID, store.Heartbeat{Epoch: opened.Epoch, Report: before.LastReport, CapacityAvailable: ptr(true)}); err != nil {
				t.Fatal(err)
			}
			if _, err := st.UpdateProject(t.Context(), w.project.ID, store.ProjectUpdate{CoordinatorProvider: ptr("claude"), CoordinatorModel: ptr("claude-sonnet-5-5"), CoordinatorEffort: ptr("high"), CoordinatorMachineID: &w.machine.ID}, "owner"); err != nil {
				t.Fatal(err)
			}
			if _, err := st.SetAutonomy(t.Context(), w.project.ID, store.AutonomyAutonomous, "owner"); err != nil {
				t.Fatal(err)
			}
			if err := st.SetRepositoryCheckout(t.Context(), *w.project.HomeRepositoryID, w.machine.ID, "/srv/example", "owner"); err != nil {
				t.Fatal(err)
			}
			if _, err := st.CreateRole(t.Context(), w.project.ID, store.NewRole{Slug: "planner", Name: "Planner", Lifecycle: protocol.LifecycleStanding, HomeKind: protocol.HomeRepository, HomeID: *w.project.HomeRepositoryID}, "owner"); err != nil {
				t.Fatal(err)
			}
			cookie := w.signIn()
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox, chromedp.WindowSize(int(size.width), int(size.height)))
			alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer stopAlloc()
			ctx, stop := chromedp.NewContext(alloc)
			defer stop()
			ctx, timeout := context.WithTimeout(ctx, 90*time.Second)
			defer timeout()
			httpOnly := true
			if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
				_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			})); err != nil {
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
				c, cancel := context.WithTimeout(ctx, 15*time.Second)
				defer cancel()
				if err := chromedp.Do(c, chromedp.Poll[chromedp.Void](js)); err != nil {
					body, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`document.body.innerText`))
					t.Fatalf("wait %s: %v\n%s", js, err, body)
				}
			}
			click := func(text string) {
				t.Helper()
				eval(`Array.from((document.querySelector('dialog[open]')||document).querySelectorAll('button')).find(b=>b.textContent.trim()===` + jsString(text) + `).click()`)
			}
			change := func(name, value string) {
				t.Helper()
				eval(`(()=>{var n=document.querySelector('[name="` + name + `"]');n.value=` + jsString(value) + `;n.dispatchEvent(new Event('change',{bubbles:true}));n.dispatchEvent(new Event('input',{bubbles:true}));})()`)
			}
			shot := func(name string) {
				t.Helper()
				dir := os.Getenv(EnvShots)
				if dir == "" {
					return
				}
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := chromedp.Do(ctx, chromedp.Poll[chromedp.Void](`document.getAnimations().every(a=>a.playState!=='running')`)); err != nil {
					t.Fatal(err)
				}
				png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "effort-"+size.name+"-"+name+".png"), png, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/settings?section=coordinator")); err != nil {
				t.Fatal(err)
			}
			wait(`document.querySelector('[name="coordinator_effort"]')?.value==='high'`)
			wait(`document.querySelector('[name="coordinator_model"]')?.list?.options.length===4`)
			shot("settings")
			change("coordinator_provider", "codex")
			wait(`Array.from(document.querySelector('[name="coordinator_effort"]').options).some(o=>o.value==='ultra')`)
			change("coordinator_effort", "ultra")
			change("coordinator_model", "gpt-6.3-astra")
			click("Save")
			wait(`document.querySelector('.settings-save')?.classList.contains('hidden')`)
			eval(`location.hash='#/projects/` + w.project.ID + `?tab=roles'`)
			wait(`Array.from(document.querySelectorAll('button')).some(b=>(b.getAttribute('aria-label') || b.textContent)==='Start a new coordinator')`)
			click("Start a new coordinator")
			wait(`document.querySelector('dialog [name="directory"]')?.placeholder==='/srv/example'`)
			wait(`document.querySelector('dialog [name="effort"]')?.value==='ultra'`)
			if required, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`document.querySelector('dialog [name="directory"]').required`)); err != nil || required {
				t.Fatalf("directory required: %v %v", required, err)
			}
			change("provider", "claude")
			wait(`!Array.from(document.querySelector('dialog [name="effort"]').options).some(o=>o.value==='ultra')`)
			change("effort", "max")
			change("model", "claude-opus-5-5")
			eval(`document.querySelector('#start-save-settings').checked=true`)
			shot("coordinator-start")
			click("Start")
			wait(`!document.querySelector('dialog')`)
			p, err := st.GetProject(t.Context(), w.project.ID)
			if err != nil || p.CoordinatorLaneID == nil {
				t.Fatalf("start: %+v %v", p, err)
			}
			lane, err := st.GetSession(t.Context(), *p.CoordinatorLaneID)
			if err != nil {
				t.Fatal(err)
			}
			var item protocol.LaunchItem
			if err := json.Unmarshal(lane.LaunchSpec, &item); err != nil {
				t.Fatal(err)
			}
			if item.Mode != protocol.ModeCheckout || item.Project.CheckoutPath != "/srv/example" || item.Effort != "max" || p.CoordinatorEffort == nil || *p.CoordinatorEffort != "max" {
				t.Fatalf("start/settings: %+v %+v", item, p)
			}
			if _, err := st.BindProviderSession(t.Context(), lane.LaneID, lane.Generation, "11111111-1111-4111-8111-111111111111"); err != nil {
				t.Fatal(err)
			}
			if _, _, err := st.RequestStop(t.Context(), lane.LaneID, store.StopRequest{Mode: protocol.StopGraceful, By: store.OwnerActor("owner")}); err != nil {
				t.Fatal(err)
			}
			if err := chromedp.Do(ctx, chromedp.Reload()); err != nil {
				t.Fatal(err)
			}
			wait(`Array.from(document.querySelectorAll('button')).some(b=>(b.getAttribute('aria-label') || b.textContent)==='Restart the coordinator')`)
			click("Restart the coordinator")
			wait(`document.querySelector('dialog [name="directory"]')?.placeholder==='/srv/example'`)
			eval(`(()=>{var n=document.querySelector('#start-resume');n.checked=true;n.dispatchEvent(new Event('change'));})()`)
			wait(`document.querySelector('dialog [name="provider"]').disabled`)
			eval(`(()=>{var n=document.querySelector('#start-resume');n.checked=false;n.dispatchEvent(new Event('change'));})()`)
			wait(`!document.querySelector('dialog [name="provider"]').disabled`)
			change("directory", "")
			click("Restart")
			wait(`!document.querySelector('dialog')`)
			lane, err = st.GetSession(t.Context(), lane.LaneID)
			if err != nil {
				t.Fatal(err)
			}
			if lane.Generation != 2 {
				t.Fatalf("blank directory refused: generation %d", lane.Generation)
			}
			if err := json.Unmarshal(lane.LaunchSpec, &item); err != nil {
				t.Fatal(err)
			}
			if item.Mode != protocol.ModeCheckout || item.Project.CheckoutPath != "/srv/example" || item.Effort != "max" {
				t.Fatalf("blank restart lost launch: %+v", item)
			}
			// A blank new start uses the home checkout without browser validation refusing it.
			if _, _, err := st.RequestStop(t.Context(), lane.LaneID, store.StopRequest{Mode: protocol.StopGraceful, By: store.OwnerActor("owner")}); err != nil {
				t.Fatal(err)
			}
			if err := st.SetProjectCoordinator(t.Context(), w.project.ID, "", false, store.OwnerActor("owner")); err != nil {
				t.Fatal(err)
			}
			if err := chromedp.Do(ctx, chromedp.Reload()); err != nil {
				t.Fatal(err)
			}
			wait(`Array.from(document.querySelectorAll('button')).some(b=>(b.getAttribute('aria-label') || b.textContent)==='Start a new coordinator')`)
			click("Start a new coordinator")
			wait(`document.querySelector('dialog [name="directory"]')?.placeholder==='/srv/example'`)
			change("directory", "")
			click("Start")
			wait(`!document.querySelector('dialog')`)
			p, err = st.GetProject(t.Context(), w.project.ID)
			if err != nil || p.CoordinatorLaneID == nil {
				t.Fatalf("blank new start: %+v %v", p, err)
			}
			blank, err := st.GetSession(t.Context(), *p.CoordinatorLaneID)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(blank.LaunchSpec, &item); err != nil {
				t.Fatal(err)
			}
			if item.Mode != protocol.ModeCheckout || item.Project.CheckoutPath != "/srv/example" {
				t.Fatalf("blank new start: %+v", item)
			}

			// Shared launch fields also power a schedule's launch tab.
			eval(`LabUI.form({title:'Launch controls',fields:LabSessions.launchFields({machines:[{id:'alpha',name:'alpha',reachable:true}],projects:[{id:'example',slug:'example',name:'Example'}]},{}),onSubmit:()=>true})`)
			wait(`document.querySelector('dialog [name="effort"]')`)
			change("provider", "codex")
			change("effort", "ultra")
			wait(`document.querySelector('dialog [name="effort"]').value==='ultra'`)
			click("Cancel")
			wait(`!document.querySelector('dialog')`)
			// Existing role edit uses the same controls.
			eval(`Array.from(document.querySelectorAll('.role-card button')).find(b=>(b.getAttribute('aria-label') || b.textContent)==='Edit')?.click()`)
			wait(`document.querySelector('dialog [name="effort"]')`)
			change("provider", "codex")
			wait(`Array.from(document.querySelector('dialog [name="effort"]').options).some(o=>o.value==='ultra') && !Array.from(document.querySelector('dialog [name="effort"]').options).some(o=>o.value==='persistent')`)
			change("effort", "ultra")
			click("Save")
			wait(`!document.querySelector('dialog')`)
		})
	}
}
