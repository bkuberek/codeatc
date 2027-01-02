//go:build browser

package browser

import (
	"testing"

	"github.com/chromedp/cdproto/network"

	"github.com/bkuberek/codeatc/internal/store"
)

// The Sessions radar offers Streams beside Machines and Projects while a shown session has a stream: a sector per
// project and stream, the project's streams in order and then its sessions without one (console-api.md, "The radar").
func TestSessionsRadarStreamSectors(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	ctx := w.t.Context()
	harbor, err := w.st.GetProjectBySlug(ctx, "harbor")
	if err != nil {
		t.Fatal(err)
	}
	billing, err := w.st.CreateStream(ctx, harbor.ID, store.NewStream{Name: "Billing", Paths: []string{"services/api/billing/"}}, store.OwnerActor("owner"))
	if err != nil {
		t.Fatal(err)
	}
	web, err := w.st.CreateStream(ctx, harbor.ID, store.NewStream{Name: "Web", Paths: []string{"services/web/"}}, store.OwnerActor("owner"))
	if err != nil {
		t.Fatal(err)
	}
	live, err := w.st.ListSessions(ctx, store.SessionFilter{ProjectID: harbor.ID, Live: true})
	if err != nil || len(live) != 7 {
		t.Fatalf("harbor's sessions = %d, %v", len(live), err)
	}
	// Three in Billing, two in Web, two in no stream.
	for i, s := range live[:5] {
		stream := billing.ID
		if i >= 3 {
			stream = web.ID
		}
		if err := w.st.RawExec(ctx, "UPDATE sessions SET stream_id = $2 WHERE lane_id = $1", s.LaneID, stream); err != nil {
			t.Fatal(err)
		}
	}
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				p := (&terminalWorld{world: w}).openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "w2-" + size + "-" + scheme
				p.navigate(w.base + "/#/")
				p.waitFor(`document.querySelector('.session-rows') && document.querySelectorAll('.session-rows tbody tr').length===8`)
				p.read(`String(__browserClick(document.querySelector('[data-view="radar"]')))`)
				p.waitFor(`document.querySelectorAll('.radar-scope [role=option]').length===8`)
				p.read(`(()=>{const b=document.querySelector('.radar-toolbar-toggle');if(b.getAttribute('aria-expanded')==='false')__browserClick(b);return 'ok';})()`)
				p.waitFor(`!document.querySelector('.radar-toolbar-controls').hidden && !document.querySelector('[data-sectors="streams"]').hidden`)
				p.read(`String(__browserClick(document.querySelector('[data-sectors="streams"]')))`)
				p.waitFor(`document.querySelector('[data-sectors="streams"][aria-pressed="true"]') && document.querySelector('.radar-sectors').getAttribute('aria-label')==='Stream sectors' &&
					document.querySelectorAll('.radar-sectors li').length===4 && document.querySelector('.radar-caption').textContent.includes('across 4 projects and streams')`)
				p.waitFor(`(()=>{const items=[...document.querySelectorAll('.radar-sectors li')].map(li=>li.textContent);
					return items[0].includes('harbor · billing: 3 sessions') && items[1].includes('harbor · web: 2 sessions') && items[2].includes('harbor: 2 sessions') && items[3].includes('No project: 1 session');})()`)
				p.shoot("radar-streams")
				// With no shown session in a stream, Streams is not offered and the sectors are the projects'.
				p.read(`(()=>{const q=document.querySelector('input[type=search]');q.value='missing-example-session';q.dispatchEvent(new Event('input'));return 'ok';})()`)
				p.waitFor(`document.querySelector('[data-sectors="streams"]').hidden && document.querySelector('[data-sectors="projects"][aria-pressed="true"]') && document.querySelector('.radar-sectors').getAttribute('aria-label')==='Project sectors'`)
				p.read(`(()=>{const q=document.querySelector('input[type=search]');q.value='';q.dispatchEvent(new Event('input'));return 'ok';})()`)
				p.waitFor(`document.querySelector('[data-sectors="streams"][aria-pressed="true"]') && document.querySelectorAll('.radar-sectors li').length===4`)
				// The choice is remembered: the page comes back in Streams.
				p.navigate(w.base + "/#/machines")
				p.waitFor(`!document.querySelector('.session-list')`)
				p.navigate(w.base + "/#/")
				p.waitFor(`document.querySelector('[data-sectors="streams"][aria-pressed="true"]') && document.querySelectorAll('.radar-sectors li').length===4`)
				p.read(`String(__browserClick(document.querySelector('[data-sectors="machines"]')))`)
				p.waitFor(`document.querySelector('.radar-sectors').getAttribute('aria-label')==='Machine sectors'`)
				if errors := p.errs(); len(errors) > 0 {
					t.Fatal(errors)
				}
			})
		}
	}
}
