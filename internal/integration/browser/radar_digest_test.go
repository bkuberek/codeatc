//go:build browser

package browser

import (
	"encoding/json"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

// A coordinator whose project holds its notices shows "<n> held" with Deliver now on its radar card, and Deliver now
// sends them as one digest (messaging.md, "Digest"; console-api.md, "The radar").
func TestTheRadarCardDeliversAHeldDigest(t *testing.T) {
	path := chromium(t)
	for _, c := range []commandCase{guardCase, {name: "phone-normal-dark", size: "phone", scheme: "dark", mode: "normal", width: 390, height: 844, mobile: true}} {
		t.Run(c.name, func(t *testing.T) {
			w := newCommandWorld(t)
			ctx := t.Context()
			economy := json.RawMessage(`{"digest_hold_minutes": 30}`)
			if _, err := w.st.UpdateProject(ctx, w.project.ID, store.ProjectUpdate{Economy: &economy}, "owner"); err != nil {
				t.Fatal(err)
			}
			coord, worker := w.fleet["coordinator"], w.fleet["workerA"]
			for i, body := range []string{"rebased on main", "CI is green"} {
				m, _, err := w.st.CreateMessage(ctx, store.NewMessage{Address: "lane:" + coord.LaneID, ToLaneID: coord.LaneID,
					FromKind: store.FromSession, FromID: worker.LaneID, SenderSeq: int64(900 + i), Kind: store.MsgNotice, Body: body})
				if err != nil || m.DigestClass == nil {
					t.Fatalf("notice %d was not held: %+v, %v", i, m, err)
				}
			}
			r := startCommandRun(t, path, w, c)
			r.openRadar()
			r.p.read(guardProbes)
			r.pin("coordinator")
			r.p.waitFor(`document.querySelector('.rc .rc-held') && document.querySelector('.rc .rc-held span').textContent === '2 held'`)
			if r.p.shots != "" {
				r.p.read(`document.querySelector('.rc .rc-held').scrollIntoView({block: 'center', behavior: 'instant'}), ''`)
				r.p.shoot("e2-held")
			}
			r.pressExpr(`document.querySelector('.rc .rc-held button')`)
			if r.toasted("Delivered the held messages.") {
				t.Fatal("Deliver now showed an error")
			}
			r.p.waitFor(`!document.querySelector('.rc .rc-held')`)
			held, err := w.st.HeldDigestCounts(ctx)
			if err != nil || held[coord.LaneID] != 0 {
				t.Fatalf("still held after Deliver now: %v, %v", held, err)
			}
		})
	}
}
