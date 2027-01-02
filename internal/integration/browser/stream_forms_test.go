//go:build browser

package browser

import (
	"encoding/json"
	"testing"

	"github.com/chromedp/cdproto/network"

	"github.com/bkuberek/codeatc/internal/store"
)

// The forms that take a stream (slice W2 of proposal 0012): the broadcast form offers the chosen project's streams,
// hides the field for a project without, clears the stream when the project changes and drops a remembered stream the
// project no longer has (messaging.md, "Owner broadcasts"); the approval card names the stream it asks for; the
// Launch dialog offers the streams, and a schedule's Launch tab does not, since a scheduled launch takes none
// (schedules.md, "Actions").
func TestStreamForms(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	ctx := w.t.Context()
	harbor, err := w.st.GetProjectBySlug(ctx, "harbor")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Billing", "Web"} {
		if _, err := w.st.CreateStream(ctx, harbor.ID, store.NewStream{Name: name, Paths: []string{"services/" + name + "/"}}, store.OwnerActor("owner")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.st.CreateProject(ctx, store.NewProject{Slug: "dock", Name: "Dock", AllowedMachineIDs: harbor.AllowedMachineIDs,
		Repositories: []store.NewRepository{{Slug: "dock", RepoURL: "git@github.com:example/repo.git"}}}, "owner"); err != nil {
		t.Fatal(err)
	}
	live, err := w.st.ListSessions(ctx, store.SessionFilter{ProjectID: harbor.ID, Live: true})
	if err != nil || len(live) == 0 {
		t.Fatalf("harbor's sessions = %d, %v", len(live), err)
	}
	request, err := json.Marshal(map[string]any{"machine": "alpha", "provider": "claude", "stream": "billing", "prompt": "Fix the invoice total.",
		"machine_id": live[0].MachineID, "machine_name": "alpha", "project_id": harbor.ID, "coordinator_lane_id": live[0].LaneID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.st.CreateApproval(ctx, store.NewApproval{ProjectID: harbor.ID, RequestedByLaneID: live[0].LaneID, LaunchID: w.st.NewID(),
		Request: request, Provider: "claude", MachineID: live[0].MachineID}); err != nil {
		t.Fatal(err)
	}
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		t.Run(size, func(t *testing.T) {
			p := (&terminalWorld{world: w}).openTerminalPage(t, path, size, "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			p.prefix = "w2-forms-" + size

			// Broadcast: a remembered stream the project lacks falls back to any stream.
			p.navigate(w.base + "/#/")
			p.waitFor(`document.querySelector('.session-rows')`)
			p.read(`(()=>{localStorage.setItem('lab-ui-broadcast-filter', JSON.stringify({project:'harbor', stream:'gone'}));return 'ok';})()`)
			p.navigate(w.base + "/#/machines")
			p.waitFor(`!document.querySelector('.session-rows')`)
			p.navigate(w.base + "/#/")
			p.waitFor(`document.querySelector('.session-rows') && [...document.querySelectorAll('button')].some(b=>b.textContent==='Broadcast')`)
			p.read(`String(__browserClick([...document.querySelectorAll('button')].find(b=>b.textContent==='Broadcast')))`)
			p.waitFor(`(()=>{const s=document.querySelector('select[aria-label="Stream"]');return s && document.querySelector('select[aria-label="Project"]').value==='harbor' &&
				s.value==='' && !s.closest('label').classList.contains('hidden') && [...s.options].map(o=>o.value).join()===',billing,web' &&
				JSON.parse(localStorage.getItem('lab-ui-broadcast-filter')).stream===''})()`)
			// A stream is chosen; another project clears it, and one without streams hides the field.
			p.read(`(()=>{const s=document.querySelector('select[aria-label="Stream"]');s.value='billing';s.dispatchEvent(new Event('change'));return 'ok';})()`)
			p.waitFor(`document.querySelector('select[aria-label="Stream"]').value==='billing' && JSON.parse(localStorage.getItem('lab-ui-broadcast-filter')).stream==='billing'`)
			p.shoot("broadcast-stream")
			p.read(`(()=>{const s=document.querySelector('select[aria-label="Project"]');s.value='dock';s.dispatchEvent(new Event('change'));return 'ok';})()`)
			p.waitFor(`(()=>{const s=document.querySelector('select[aria-label="Stream"]');return s.closest('label').classList.contains('hidden') && s.value==='' &&
				JSON.parse(localStorage.getItem('lab-ui-broadcast-filter')).stream===''})()`)
			p.read(`(()=>{const s=document.querySelector('select[aria-label="Project"]');s.value='harbor';s.dispatchEvent(new Event('change'));return 'ok';})()`)
			p.waitFor(`(()=>{const s=document.querySelector('select[aria-label="Stream"]');return !s.closest('label').classList.contains('hidden') && s.value===''})()`)
			p.read(`(()=>{document.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true}));const d=document.querySelector('dialog[open]');if(d)d.close();return 'ok';})()`)

			// The approval card names the stream.
			p.navigate(w.base + "/#/approvals")
			// The launch approval is a decision of the queue (owner-requests.md, "The Approvals page"): open it to read its facts.
			p.waitFor(`(()=>{if(document.querySelector('.apv-decision .apv-facts'))return true;const k=document.querySelector('.apv-row .apv-kind-launch');if(k)__browserClick(k.closest('.apv-row'));return false})()`)
			p.waitFor(`(()=>{const dt=[...document.querySelectorAll('dl.facts dt')].find(d=>d.textContent==='Stream');return dt && dt.nextElementSibling.textContent==='billing'})()`)
			p.shoot("approval-stream")

			// The Launch dialog offers the streams; a schedule's Launch tab does not.
			p.navigate(w.base + "/#/")
			p.waitFor(`[...document.querySelectorAll('button')].some(b=>b.textContent==='Launch')`)
			// The page reads its projects on its own: a dialog opened before they arrive has none, so it is opened again.
			p.waitFor(`(()=>{const d=document.querySelector('dialog[open]');
				if(!d){__browserClick([...document.querySelectorAll('button')].find(b=>b.textContent==='Launch'));return false;}
				const s=d.querySelector('select[name="stream"]');if(!d.querySelector('select[name="project"]')){d.close();return false;}
				return !!s && [...s.options].map(o=>o.textContent).join('|')==='No stream|harbor / Billing (billing)|harbor / Web (web)'})()`)
			p.read(`(()=>{document.querySelector('dialog[open]').close();return 'ok';})()`)
			p.waitFor(`!document.querySelector('dialog[open]')`)
			p.navigate(w.base + "/#/schedules")
			p.waitFor(`[...document.querySelectorAll('button')].some(b=>b.textContent==='New schedule')`)
			p.read(`String(__browserClick([...document.querySelectorAll('button')].find(b=>b.textContent==='New schedule')))`)
			p.waitFor(`document.querySelector('.sched-tab[id$="-launch"]')`)
			p.read(`String(__browserClick(document.querySelector('.sched-tab[id$="-launch"]')))`)
			p.waitFor(`(()=>{const panel=document.querySelector('[id^="sched-panel-"][id$="-launch"]');return panel && !panel.hidden && [...(panel.querySelector('select[name$="project"]')||{options:[]}).options].some(o=>o.value==='harbor') &&
				!panel.querySelector('select[name$="stream"]') && ![...panel.querySelectorAll('label span, label')].some(l=>l.textContent.trim()==='Stream')})()`)
			p.shoot("schedule-launch")
			if errs := p.errs(); len(errs) > 0 {
				t.Fatal(errs)
			}
		})
	}
}
