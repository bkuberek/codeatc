//go:build browser

package browser

import (
	"testing"

	"github.com/chromedp/cdproto/network"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestNestedSessionsListAndRadar(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	rows, err := w.st.ListSessions(t.Context(), store.SessionFilter{Live: true, Kind: store.KindManaged})
	if err != nil || len(rows) == 0 {
		t.Fatalf("parents: %v", err)
	}
	parent := rows[0]
	now, pid := w.st.Now().UnixMilli(), 9001
	child, _, err := w.st.DiscoverSession(t.Context(), store.Discovered{
		MachineID: parent.MachineID, ProjectID: *parent.ProjectID, ParentLaneID: parent.LaneID,
		Provider: store.ProviderClaude, State: store.StateIdle, StateReason: "no_transcript", StateSource: store.StateSourceProcess,
		PID: &pid, ProcessStartedAt: &now, Title: "Nested verification", CWD: "/tmp/example",
	})
	if err != nil {
		t.Fatal(err)
	}
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		t.Run(size, func(t *testing.T) {
			p := (&terminalWorld{world: w}).openTerminalPage(t, path, size, "dark", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			p.prefix = "nested-" + size
			p.navigate(w.base + "/#/")
			p.waitFor(`document.querySelector('.session-rows')`)
			p.waitFor(`![...document.querySelectorAll('.session-rows a')].some(a=>a.textContent==='Nested verification')`)
			p.shoot("list-off")
			p.read(`String(__browserClick([...document.querySelectorAll('label')].find(l=>l.textContent.includes('Show nested')).querySelector('input')))`)
			p.waitFor(`document.querySelector('.session-rows').textContent.includes('Nested verification') && document.querySelector('.session-rows').textContent.includes('started by ` + parent.Handle + `') && document.querySelector('.session-rows').textContent.includes('No transcript')`)
			p.waitFor(`(() => {const rows=[...document.querySelectorAll('.session-rows tbody tr')];const i=rows.findIndex(r=>r.textContent.includes('Nested verification'));return i>0 && rows[i-1].textContent.includes('` + parent.Handle + `');})()`)
			p.shoot("list-on")
			p.read(`String(__browserClick(document.querySelector('[data-view="radar"]')))`)
			p.waitFor(`document.querySelector('.radar-item[data-blip="` + child.LaneID + `"]')`)
			p.read(`String(__browserClick(document.querySelector('.radar-item[data-blip="` + child.LaneID + `"]')))`)
			p.waitFor(`document.querySelector('.radar-card').textContent.includes('started by ` + parent.Handle + `')`)
			p.shoot("radar-on")
			p.read(`(()=>{const b=document.querySelector('.radar-toolbar-toggle');if(b.getAttribute('aria-expanded')==='false')__browserClick(b);return 'ok';})()`)
			p.read(`String(__browserClick([...document.querySelectorAll('label')].find(l=>l.textContent.includes('Show nested')).querySelector('input')))`)
			p.waitFor(`!document.querySelector('.radar-item[data-blip="` + child.LaneID + `"]')`)
			p.shoot("radar-off")
			if errors := p.errs(); len(errors) > 0 {
				t.Fatal(errors)
			}
		})
	}
}
