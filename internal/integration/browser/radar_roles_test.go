//go:build browser

package browser

import (
	"encoding/json"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/chromedp/cdproto/network"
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
				// Keep a frame-local record of real canvas calls so assertions observe rendering.
				p.read(`(()=>{
      const proto=CanvasRenderingContext2D.prototype,clear=proto.clearRect,text=proto.fillText,stroke=proto.stroke,arc=proto.arc;
      window.__roleFrames=[];window.__roleStrokes=[];window.__roleArcs=[];
      const create=LabRadar.scope;LabRadar.scope=function(opts){const scope=create(opts),update=scope.update;window.__roleScope=scope;scope.update=function(blips,sectors,caption,environment){window.__roleData={blips,sectors,caption,environment};return update.apply(scope,arguments);};return scope;};
      function main(c){return c.canvas===document.querySelector('.radar-scope canvas');}
      proto.clearRect=function(...args){if(main(this)){__roleFrames=[];__roleStrokes=[];__roleArcs=[];}return clear.apply(this,args);};
      proto.fillText=function(text,x,y,...args){if(main(this))__roleFrames.push({text,x,y,width:this.measureText(text).width,align:this.textAlign});return Reflect.apply(textFn,this,[text,x,y,...args]);};
      const textFn=text;
      proto.stroke=function(...args){if(main(this))__roleStrokes.push({color:this.strokeStyle,alpha:this.globalAlpha,dash:this.getLineDash().length});return stroke.apply(this,args);};
      proto.arc=function(x,y,r,...args){if(main(this))__roleArcs.push({x,y,r});return arc.call(this,x,y,r,...args);};
      return 'ok';
    })()`)
				p.read(`String(__browserClick(document.querySelector('[data-view="radar"]')))`)
				p.waitFor(`document.querySelectorAll('.radar-scope [role=option]').length===4`)
				p.read(`(()=>{__browserClick(document.querySelector('.radar-toolbar-toggle'));const details=document.querySelector('.radar-panel-toggle');if(details.getAttribute('aria-expanded')==='false')__browserClick(details);__browserClick(document.querySelector('[data-display="teams"]'));__browserClick(document.querySelector('[data-sectors="projects"]'));return 'ok';})()`)
				p.waitFor(`__roleFrames.some(c=>c.text==='P') && __roleFrames.some(c=>c.text==='R') && __roleFrames.some(c=>c.text.includes('example-coordinator')) && __roleStrokes.some(s=>s.color==='#a855f7' && s.alpha===.22 && s.dash===0)`)
				p.waitFor(`__roleArcs.some(a=>a.r===13) && __roleArcs.some(a=>a.r===17)`)
				p.waitFor(`['Coordinator','Planner','Reviewer','Worker'].every(role=>[...document.querySelectorAll('.radar-scope [role=option]')].some(o=>o.textContent.includes(role)))`)
				p.waitFor(`document.querySelector('.radar-legend').textContent.includes('Planner: P') && document.querySelector('.radar-legend').textContent.includes('Reviewer: R')`)
				// The coordinator always has a label, even with ordinary titles disabled.
				p.read(`String(__browserClick(document.querySelector('[data-display="titles"]')))`)
				p.waitFor(`__roleFrames.some(c=>c.text.includes('example-coordinator')) && !__roleFrames.some(c=>c.text.includes('example-planner')||c.text.includes('example-reviewer')||c.text.includes('example-worker'))`)
				p.read(`String(__browserClick(document.querySelector('[data-display="titles"]')))`)
				p.waitFor(`__roleFrames.some(c=>c.text==='P') && __roleFrames.some(c=>c.text==='R')`)
				p.read(`String(__browserClick(document.querySelector('.radar-toolbar-toggle')))`)
				p.waitFor(`document.querySelector('.radar-toolbar-controls').hidden`)
				p.shoot("roles-project-links")
				p.read(`String(__browserClick([...document.querySelectorAll('.radar-item')].find(row=>row.textContent.includes('example-coordinator'))))`)
				p.waitFor(`document.querySelector('.radar-card').textContent.includes('Coordinator')`)
				p.shoot("coordinator-card")
				p.read(`(()=>{const source=__roleData.blips.find(b=>b.roleInfo.coordinator),sectors=__roleData.sectors;
                  const blips=[1,2,3,4,5,6].map(n=>Object.assign({},source,{id:'coord-'+n,label:'example-coordinator-'+n,sub:'',r:.45}));
                  __roleScope.update(blips,sectors,'Six coordinators',{});return 'ok';})()`)
				p.waitFor(`(() => {const labels=__roleFrames.filter(c=>/^example-coordinator-[1-6]$/.test(c.text));if(labels.length!==6)return false;
                  return labels.every((a,i)=>labels.every((b,j)=>i===j || a.x+a.width+4<=b.x || b.x+b.width+4<=a.x || Math.abs(a.y-b.y)>=14));})()`)
				p.shoot("coordinator-labels")

				if errors := p.errs(); len(errors) > 0 {
					t.Fatal(errors)
				}
			})
		}
	}
}
