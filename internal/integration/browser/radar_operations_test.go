//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"

	"github.com/chromedp/cdproto/network"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestRadarOperations(t *testing.T) {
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
	machine := machines[0]
	launch := func(role, coordinator string, pid int) store.Session {
		s, _, err := w.st.CreateLaunch(t.Context(), store.LaunchRequest{LaunchID: w.st.NewID(), MachineID: machine.ID, ProjectID: project.ID, Provider: store.ProviderClaude, Role: role,
			CoordinatorLaneID: coordinator, Spec: json.RawMessage(`{}`), RequestedBy: store.OwnerActor("owner")})
		if err != nil {
			t.Fatal(err)
		}
		s, _, err = w.st.ApplyLaunchStarted(t.Context(), store.LaunchStarted{LaunchID: *s.LaunchID, PID: pid, ProcessStartedAt: w.st.Now().UnixMilli(), TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxConsole: true, TmuxTarget: "atc-alpha:@1.%1"})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	coordinator := launch(store.RoleCoordinator, "", 8001)
	worker := launch(store.RoleWorker, coordinator.LaneID, 8002)
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				if _, err := w.st.SetPaused(t.Context(), project.ID, false, "owner"); err != nil {
					t.Fatal(err)
				}
				if err := w.st.SetHandsOff(t.Context(), false, "owner"); err != nil {
					t.Fatal(err)
				}
				p := (&terminalWorld{world: w}).openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "radar-operations-" + size + "-" + scheme
				p.navigate(w.base + "/#/")
				p.waitFor(`document.querySelector('main')`)

				p.waitFor(`document.querySelector('[data-view="radar"]')`)
				p.read(`String(__browserClick(document.querySelector('[data-view="radar"]')))`)
				p.waitFor(`document.querySelector('.radar-sectors')?.textContent.includes('workers')`)
				p.waitFor(`document.querySelector('.radar-scope').dataset.teamLinks==='0'`)
				p.read(`String(__browserClick(document.querySelector('.radar-item[data-blip="` + worker.LaneID + `"]')))`)
				p.waitFor(`document.querySelector('.radar-scope').dataset.teamLinks==='1'`)
				p.read(`String(__browserClick(document.querySelector('.radar-toolbar-toggle')))`)
				// Radio is a display toggle; the team lines need none: they show for the selected blip, and a pinned coordinator lights its project.
				p.waitFor(`document.querySelector('[data-display="radio"]').getAttribute('aria-pressed')==='true' && !document.querySelector('[data-display="teams"]')`)
				p.read(`String(__browserClick(document.querySelector('.radar-item[data-blip="` + coordinator.LaneID + `"]')))`)
				// The coordinator lights its project: every other harbor session shown, its worker among them.
				p.waitFor(`(() => { const box = document.querySelector('.radar-scope'), harbor = [...box.querySelectorAll('[role=option]')].filter((o) => o.textContent.includes(', project harbor,')).length;
				  return box.dataset.teamLinks === '1' && box.dataset.teamLit === '` + coordinator.LaneID + `' && harbor > 2 && box.dataset.teamLight === String(harbor - 1); })()`)
				// Send through the owner API: the normal live SSE feed supplies only message metadata to the scope.
				p.read(`(()=>{LabAPI.send('lane:` + worker.LaneID + `','Radio test body stays outside radar').then(()=>window.radioSent=true);return 'sending';})()`)
				p.waitFor(`window.radioSent && document.querySelector('.radar-radio-log [data-radio]')`)
				p.waitFor(`!document.querySelector('.radar-radio-log').textContent.includes('Radio test body')`)
				p.shoot("radio-teams-runways")
				p.waitFor(`!document.querySelector('.radar-radio-log [data-radio]')`)
				p.read(`(()=>{LabAPI.send('project:harbor','Broadcast radio check');return 'sending';})()`)
				p.waitFor(`document.querySelectorAll('.radar-radio-log [data-radio]').length>=2`)
				p.shoot("broadcast")
				p.read(`String(__browserClick(document.querySelector('[data-display="radio"]')))`)
				p.waitFor(`document.querySelector('.radar-radio-log').textContent===''`)
				p.read(`String(__browserClick(document.querySelector('[data-display="radio"]')))`)
				if err := chromedp.Do(p.ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}})
					return err
				})); err != nil {
					t.Fatal(err)
				}
				p.read(`(()=>{LabAPI.send('lane:` + worker.LaneID + `','Still radio check');return 'sending';})()`)
				p.waitFor(`document.querySelector('.radar-radio-log [data-radio]')`)
				p.shoot("reduced-motion")
				p.waitFor(`!document.querySelector('.radar-radio-log [data-radio]')`)
				p.read(`(()=>{LabAPI.pauseProject('` + project.ID + `').then(()=>LabAPI.setHandsOff(true));return 'switching';})()`)
				p.waitFor(`document.querySelector('.radar-scope').dataset.handsOff==='true' && document.querySelector('.radar-caption').textContent.includes('paused project')`)
				p.waitFor(`document.querySelector('.radar-options').textContent.includes('paused')`)
				p.shoot("ground-stop")
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}
