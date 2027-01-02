//go:build browser

package browser

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The Streams section of a project's Settings shows the four lead settings, marks a stream whose lead is on demand,
// and says beside it that leads are off while the project does not allow them; turning them on and saving takes the
// note away. The approval card of a lead's launch says it is a lead of the stream (coordinators.md, "Leads").
func TestStreamSettingsShowLeads(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	ctx := w.t.Context()
	harbor, err := w.st.GetProjectBySlug(ctx, "harbor")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.CreateStream(ctx, harbor.ID, store.NewStream{Name: "Billing", Paths: []string{"services/billing/"}, Lead: protocol.StreamLeadOnDemand},
		store.OwnerActor("owner")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.CreateStream(ctx, harbor.ID, store.NewStream{Name: "Web", Paths: []string{"services/web/"}}, store.OwnerActor("owner")); err != nil {
		t.Fatal(err)
	}
	live, err := w.st.ListSessions(ctx, store.SessionFilter{ProjectID: harbor.ID, Live: true})
	if err != nil || len(live) == 0 {
		t.Fatalf("harbor's sessions = %d, %v", len(live), err)
	}
	request, err := json.Marshal(map[string]any{"machine": "alpha", "provider": "claude", "stream": "billing", "lead": true, "prompt": "Take the batch.",
		"machine_id": live[0].MachineID, "machine_name": "alpha", "project_id": harbor.ID, "coordinator_lane_id": live[0].LaneID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.st.CreateApproval(ctx, store.NewApproval{ProjectID: harbor.ID, RequestedByLaneID: live[0].LaneID, LaunchID: w.st.NewID(),
		Request: request, Provider: "claude", MachineID: live[0].MachineID}); err != nil {
		t.Fatal(err)
	}
	cookie := w.signIn()
	for _, view := range []struct{ size, scheme string }{{"desk", "light"}, {"phone", "light"}, {"phone", "dark"}} {
		size := view.size
		t.Run(size+"-"+view.scheme, func(t *testing.T) {
			off := false
			if _, err := w.st.UpdateProject(ctx, harbor.ID, store.ProjectUpdate{LeadsAllowed: &off}, "owner"); err != nil {
				t.Fatal(err)
			}
			p := (&terminalWorld{world: w}).openTerminalPage(t, path, size, view.scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			p.prefix = "w4a-leads-" + size + "-" + view.scheme

			p.navigate(w.base + "/#/projects/" + harbor.ID + "/settings?section=streams")
			p.waitFor(`(()=>{const s=document.querySelector('#settings-streams');return s && !s.querySelector('#leads-allowed').checked &&
				s.querySelector('input[name="lead_depth"]').value==='2' && s.querySelector('input[name="max_leads"]').value==='3' &&
				s.querySelector('input[name="max_leads_per_stream"]').value==='1'})()`)
			p.waitFor(`(()=>{const b=document.querySelector('[data-stream="billing"]'), web=document.querySelector('[data-stream="web"]');
				return b && web && b.textContent.includes('lead on demand') && b.querySelector('.leads-off')?.textContent.startsWith('Leads are off') &&
				!web.querySelector('.leads-off') && !web.textContent.includes('lead on demand')})()`)
			p.shoot("settings-off")

			// Allow leads and save: the note goes.
			p.read(`String(__browserClick(document.querySelector('#leads-allowed')))`)
			p.waitFor(`document.querySelector('#leads-allowed').checked && !document.querySelector('.settings-save').classList.contains('hidden')`)
			p.read(`String(__browserClick([...document.querySelectorAll('.settings-save button')].find(b=>b.textContent==='Save')))`)
			p.waitFor(`document.querySelector('[data-stream="billing"]') && !document.querySelector('[data-stream="billing"] .leads-off') && document.querySelector('#leads-allowed').checked`)
			if got, err := w.st.GetProject(ctx, harbor.ID); err != nil || !got.LeadsAllowed {
				t.Fatalf("leads_allowed after Save = %v, %v", got.LeadsAllowed, err)
			}
			// The checkbox's label stays on one line beside the box, and its help sits under it, not in a narrow column
			// beside it (the phone wrapped the label one word a line).
			p.waitFor(`(()=>{const f=document.querySelector('#leads-allowed').closest('.field'), label=f.querySelector('label'), help=f.querySelector('.help');
				label.scrollIntoView({block:'center',behavior:'instant'});const r=document.createRange();r.selectNodeContents(label);
				return r.getClientRects().length===1 && help.getBoundingClientRect().top>=label.getBoundingClientRect().bottom-1 && document.documentElement.scrollWidth<=innerWidth})()`)
			if dir := os.Getenv(EnvShots); dir != "" && size == "phone" {
				p.waitFor(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
				shot, err := chromedp.Run(p.ctx, chromedp.CaptureScreenshot())
				if err == nil {
					err = os.WriteFile(filepath.Join(dir, "i15-phone-"+view.scheme+"-leads-settings.png"), shot, 0o644)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			p.shoot("settings-on")

			// The approval card says the launch is the stream's lead.
			p.navigate(w.base + "/#/approvals")
			// The launch approval is a decision of the queue (owner-requests.md, "The Approvals page"): open it to read its facts.
			p.waitFor(`(()=>{if(document.querySelector('.apv-decision .apv-facts'))return true;const k=document.querySelector('.apv-row .apv-kind-launch');if(k)__browserClick(k.closest('.apv-row'));return false})()`)
			p.waitFor(`(()=>{const dt=[...document.querySelectorAll('dl.facts dt')].find(d=>d.textContent==='Stream');return dt && dt.nextElementSibling.textContent==='billing (a lead of the stream)'})()`)
			p.shoot("approval")
			if errs := p.errs(); len(errs) > 0 {
				t.Fatal(errs)
			}
		})
	}
}
