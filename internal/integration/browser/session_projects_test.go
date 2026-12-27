//go:build browser

package browser

import (
	"testing"

	"github.com/chromedp/cdproto/network"
)

func TestSessionsProjectFilterAndSectors(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				p := (&terminalWorld{world: w}).openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "g13-" + size + "-" + scheme
				p.navigate(w.base + "/#/")
				p.waitFor(`document.querySelector('.session-rows') && document.querySelector('select[aria-label="All projects"] option:nth-child(3)')`)
				p.read(`(()=>{const s=document.querySelector('select[aria-label="All projects"]');s.value=[...s.options].find(o=>o.text==='harbor').value;s.dispatchEvent(new Event('change'));return 'ok';})()`)
				p.waitFor(`document.querySelectorAll('.session-rows tbody tr').length===7`)
				p.shoot("list-project-filter")
				p.read(`String(__browserClick(document.querySelector('[data-view="radar"]')))`)
				p.waitFor(`document.querySelectorAll('.radar-scope [role=option]').length===7 && document.querySelector('.radar-caption').textContent.includes('7 of 8 shown')`)
				p.read(`(()=>{const b=document.querySelector('.radar-toolbar-toggle');if(b.getAttribute('aria-expanded')==='false')__browserClick(b);return 'ok';})()`)
				p.waitFor(`!document.querySelector('.radar-toolbar-controls').hidden`)
				p.waitFor(`document.querySelector('.radar-toolbar-toggle').getAttribute('aria-label')==='Filters, 1 active'`)
				p.shoot("radar-machines")
				p.read(`String(__browserClick(document.querySelector('[data-sectors="projects"]')))`)
				p.waitFor(`document.querySelector('.radar-sectors').getAttribute('aria-label')==='Project sectors' && document.querySelector('.radar-caption').textContent.includes('1 project') && document.querySelectorAll('.radar-sectors li').length===1`)
				p.shoot("radar-projects")
				p.waitFor(`(() => {
                  const ctx={machines:[{id:'alpha',name:'alpha'}],projects:[{id:'example',slug:'example',color:'#2563eb',paused:true}],projectsById:{example:{id:'example',slug:'example',color:'#2563eb',paused:true}},handsOff:true};
                  const sessions=[{lane_id:'worker',handle:'example-worker',machine_id:'alpha',machine_name:'alpha',project_id:'example',provider:'codex',state:'working',role:'worker',coordinator_lane_id:'coordinator'}];
                  const machine=LabSessions.radarBlips(sessions,ctx,'machines'),project=LabSessions.radarBlips(sessions,ctx,'projects');
                  return !!machine.sectors[0].runway && !project.sectors[0].runway && project.sectors[0].color==='#2563eb' &&
                    project.blips[0].sector==='example' && machine.blips[0].sector==='alpha' && project.blips[0].team[0]==='coordinator' &&
                    project.blips[0].paused && project.caption.includes('ground stop') && project.blips[0].text.includes('on alpha');
                })()`)

				p.navigate(w.base + "/#/machines")
				p.waitFor(`!document.querySelector('.session-list')`)
				p.navigate(w.base + "/#/")
				p.waitFor(`document.querySelector('[data-sectors="projects"][aria-pressed="true"]') && document.querySelectorAll('.radar-scope [role=option]').length===7`)
				p.read(`(()=>{const s=document.querySelector('select[aria-label="All projects"]');s.value='no-project';s.dispatchEvent(new Event('change'));return 'ok';})()`)
				p.waitFor(`document.querySelectorAll('.radar-scope [role=option]').length===1 && document.querySelector('.radar-caption').textContent.includes('1 of 8 shown') && document.querySelector('.radar-sectors').textContent.includes('No project: 1 session')`)
				p.read(`String(__browserClick(document.querySelector('[data-view="list"]')))`)
				p.waitFor(`document.querySelectorAll('.session-rows tbody tr').length===1 && document.querySelector('.session-rows').textContent.includes('No project')`)
				p.read(`String(__browserClick(document.querySelector('[data-view="radar"]')))`)
				p.waitFor(`document.querySelector('[data-sectors="projects"][aria-pressed="true"]') && document.querySelectorAll('.radar-scope [role=option]').length===1`)
				p.read(`(()=>{const q=document.querySelector('input[type=search]');q.value='missing-example-session';q.dispatchEvent(new Event('input'));return 'ok';})()`)
				p.waitFor(`document.querySelectorAll('.radar-scope [role=option]').length===0 && document.querySelector('.radar-caption').textContent.includes('0 sessions across 0 projects')`)
				p.read(`(()=>{const q=document.querySelector('input[type=search]');q.value='';q.dispatchEvent(new Event('input'));return 'ok';})()`)

				p.read(`(()=>{const s=document.querySelector('select[aria-label="All projects"]');s.value='';s.dispatchEvent(new Event('change'));return 'ok';})()`)
				p.waitFor(`document.querySelectorAll('.radar-scope [role=option]').length===8 && document.querySelector('.radar-caption').textContent.includes('2 projects')`)
				if errors := p.errs(); len(errors) > 0 {
					t.Fatal(errors)
				}
			})
		}
	}
}
