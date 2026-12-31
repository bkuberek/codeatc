//go:build browser

package browser

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/chromedp/cdproto/network"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestRadarRolesAndProjectTeamColors(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	machines, err := w.st.ListMachines(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	machine := machines[0]
	w.beat(machine, 40<<30, true)
	project, err := w.st.CreateProject(t.Context(), store.NewProject{Slug: "example", Name: "Example", Color: "#a855f7", AllowedMachineIDs: []string{machine.ID}, Repositories: []store.NewRepository{{Slug: "example", RepoURL: "https://github.com/example/repo"}}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"planner", "reviewer"} {
		if _, err := w.st.CreateRole(t.Context(), project.ID, store.NewRole{Slug: role, Name: role, Lifecycle: protocol.LifecycleStanding, HomeKind: protocol.HomeRepository, HomeID: *project.HomeRepositoryID}, "owner"); err != nil {
			t.Fatal(err)
		}
	}
	coordinator := ""
	for i, role := range []string{"coordinator", "planner", "reviewer", "worker"} {
		provider := store.ProviderClaude
		if i%2 == 1 {
			provider = store.ProviderCodex
		}
		lane, _, err := w.st.CreateLaunch(t.Context(), store.LaunchRequest{LaunchID: w.st.NewID(), MachineID: machine.ID, ProjectID: project.ID, Provider: provider, Role: role, CoordinatorLaneID: coordinator, Spec: json.RawMessage(`{"prompt":"x"}`), RequestedBy: store.OwnerActor("owner")})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			coordinator = lane.LaneID
		}
		if _, _, err := w.st.ApplyLaunchStarted(t.Context(), store.LaunchStarted{LaunchID: *lane.LaunchID, PID: 5000 + i, ProcessStartedAt: w.st.Now().UnixMilli(), TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxTarget: "example:@1.%1"}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := w.st.SetSessionState(t.Context(), lane.LaneID, store.StateChange{To: store.StateWorking, Source: "registry"}); err != nil {
			t.Fatal(err)
		}
		done, total := (i+1)%4, 4
		if _, _, err := w.st.ReportProgress(t.Context(), lane.LaneID, store.Progress{Item: "example-task", State: protocol.WorkInProgress, Done: &done, Total: &total}); err != nil {
			t.Fatal(err)
		}
	}
	// A project with only its coordinator: pinned, it lights itself and dims the rest.
	lone, err := w.st.CreateProject(t.Context(), store.NewProject{Slug: "lone", Name: "Lone", Color: "#2563eb", AllowedMachineIDs: []string{machine.ID}, Repositories: []store.NewRepository{{Slug: "lone", RepoURL: "https://github.com/example/repo"}}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	loneLane, _, err := w.st.CreateLaunch(t.Context(), store.LaunchRequest{LaunchID: w.st.NewID(), MachineID: machine.ID, ProjectID: lone.ID, Provider: store.ProviderClaude, Role: "coordinator", Spec: json.RawMessage(`{"prompt":"x"}`), RequestedBy: store.OwnerActor("owner")})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.st.ApplyLaunchStarted(t.Context(), store.LaunchStarted{LaunchID: *loneLane.LaunchID, PID: 5100, ProcessStartedAt: w.st.Now().UnixMilli(), TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxTarget: "lone:@1.%1"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.st.SetSessionState(t.Context(), loneLane.LaneID, store.StateChange{To: store.StateWorking, Source: "registry"}); err != nil {
		t.Fatal(err)
	}
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				p := (&terminalWorld{world: w}).openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "g15-" + size + "-" + scheme
				p.navigate(w.base + "/#/")
				p.waitFor(`document.querySelector('select[aria-label="All projects"]')`)
				p.read(`(()=>{const s=document.querySelector('select[aria-label="All projects"]');s.value=[...s.options].find(o=>o.text==='example').value;s.dispatchEvent(new Event('change'));return 'ok';})()`)
				p.waitFor(`document.querySelectorAll('.session-rows tbody tr').length===4`)
				// Record the scope's real canvas calls, so that the assertions observe what is drawn.
				p.read(blipProbe)
				p.read(`String(__browserClick(document.querySelector('[data-view="radar"]')))`)
				p.waitFor(`document.querySelectorAll('.radar-scope [role=option]').length===4`)
				p.read(`(()=>{__browserClick(document.querySelector('.radar-toolbar-toggle'));const details=document.querySelector('.radar-panel-toggle');if(details.getAttribute('aria-expanded')==='false')__browserClick(details);__browserClick(document.querySelector('[data-sectors="projects"]'));return 'ok';})()`)
				// The role is the shape: the coordinator a station, the planner and the reviewer hexagons, the worker a dot.
				// There are no letter badges, and no Teams toggle.
				p.waitFor(`document.querySelector('[data-display="titles"]') && !document.querySelector('[data-display="teams"]')`)
				p.waitFor(`(() => { const want = {coordinator: 'station', planner: 'hex', reviewer: 'hex', worker: 'dot'};
				  return __blipData.blips.length === 4 && __blipData.blips.every((b) => __shapeOf(b.id) === want[b.roleInfo.role]) && !__frame.texts.some((x) => x.text === 'P' || x.text === 'R'); })()`)
				p.waitFor(`['Coordinator','Planner','Reviewer','Worker'].every(role=>[...document.querySelectorAll('.radar-scope [role=option]')].some(o=>o.textContent.includes(role)))`)
				p.waitFor(`(() => { const l = document.querySelector('.radar-legend'); return l.textContent.includes('Project role: planner, reviewer') && l.querySelectorAll('canvas.radar-glyph').length >= 13; })()`)
				// The coordinator is named on a plate of its project's colour, even with ordinary titles disabled.
				plate := `(() => { const c = __blipData.blips.find((b) => b.roleInfo.coordinator), small = document.querySelector('.radar-scope canvas').getBoundingClientRect().width < 520;
				  const text = __frame.texts.find((x) => small ? x.text === 'EXAMPLE' : x.text.startsWith(c.label.slice(0, 19)));
				  return !!text && __frame.plates.some((r) => r.stroke === '#a855f7' && text.left >= r.x && text.right <= r.x + r.w); })()`
				p.waitFor(plate)
				p.read(`String(__browserClick(document.querySelector('[data-display="titles"]')))`)
				p.waitFor(`(` + plate + `) && !__blipData.blips.some((b) => !b.roleInfo.coordinator && __named(b.label))`)
				p.read(`String(__browserClick(document.querySelector('[data-display="titles"]')))`)
				p.waitFor(`__blipData.blips.some((b) => b.roleInfo.role === 'worker' && __named(b.label))`)
				p.read(`String(__browserClick(document.querySelector('.radar-toolbar-toggle')))`)
				p.waitFor(`document.querySelector('.radar-toolbar-controls').hidden`)
				p.shoot("roles-project-links")
				// Pinning the coordinator lights its project: the worker it launched keeps its light and its link in the
				// project's colour, and the planner and the reviewer, which serve no lane here, keep their light too.
				p.read(`String(__browserClick([...document.querySelectorAll('.radar-item')].find(row=>row.textContent.includes('example-coordinator'))))`)
				p.waitFor(`document.querySelector('.radar-card').textContent.includes('Coordinator') && document.querySelector('.radar-card .rc-head canvas.radar-glyph')`)
				p.waitFor(`(() => { const box = document.querySelector('.radar-scope'), worker = __blipData.blips.find((b) => b.roleInfo.role === 'worker');
				  return box.dataset.teamLight === '3' && box.dataset.teamLinks === '1' && __frame.strokes.some((s) => s.style === '#a855f7' && s.alpha === .22 && s.dash === 0) &&
				    __bodyOf(worker.id, 4.5).alpha > 0.5 && __blipData.blips.filter((b) => b.roleInfo.role === 'planner' || b.roleInfo.role === 'reviewer').every((b) => __hexAlpha(b.id) > 0.5); })()`)
				p.shoot("coordinator-card")
				// Six coordinators in one project: each plate finds a place of its own or is left out, never piled on another.
				p.read(`(()=>{const source=__blipData.blips.find(b=>b.roleInfo.coordinator),sectors=__blipData.sectors;
                  const blips=[1,2,3,4,5,6].map(n=>Object.assign({},source,{id:'coord-'+n,label:'example-coordinator-'+n,sub:'',r:.45}));
                  __blipScope.update(blips,sectors,'Six coordinators',{});return 'ok';})()`)
				p.waitFor(`(() => { const plates = __frame.plates, small = document.querySelector('.radar-scope canvas').getBoundingClientRect().width < 520;
                  if (plates.length < (small ? 3 : 6) || !['coord-1','coord-2','coord-3','coord-4','coord-5','coord-6'].every((id) => __shapeOf(id) === 'station')) return false;
                  return plates.every((a, i) => plates.every((b, j) => i === j || a.x + a.w <= b.x || b.x + b.w <= a.x || a.y + a.h <= b.y || b.y + b.h <= a.y)); })()`)
				p.shoot("coordinator-labels")
				// Last, since a new filter loads the sessions again and the reply redraws the real blips.
				// Every project shown: the lone coordinator, pinned, lights itself and dims the four of example (and a driven session with no project).
				p.read(`(()=>{const s=document.querySelector('select[aria-label="All projects"]');s.value='';s.dispatchEvent(new Event('change'));return 'ok';})()`)
				p.waitFor(`__blipData.blips.length === 6`)
				p.read(fmt.Sprintf(`String(__browserClick(document.querySelector('.radar-item[data-blip=%s]')))`, js(loneLane.LaneID)))
				p.waitFor(fmt.Sprintf(`(() => { const box = document.querySelector('.radar-scope'), worker = __blipData.blips.find((b) => b.roleInfo.role === 'worker');
				  return box.dataset.teamLit === %s && box.dataset.teamLight === '0' && __bodyOf(worker.id, 4.5).alpha <= 0.2 + 1e-6 &&
				    __blipData.blips.filter((b) => b.roleInfo.role === 'planner' || b.roleInfo.role === 'reviewer').every((b) => __hexAlpha(b.id) > 0 && __hexAlpha(b.id) <= 0.2 + 1e-6); })()`, js(loneLane.LaneID)))
				p.shoot("lone-coordinator")

				if errors := p.errs(); len(errors) > 0 {
					t.Fatal(errors)
				}
			})
		}
	}
}
