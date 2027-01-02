//go:build browser

package browser

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A console with a long approval history (owner-requests.md, "The Approvals page", "What the queue reads"): the Decided
// tab shows the latest launch decision, though more than a page of older ones came before it; a launch approval
// decided long ago opens from its address, on a desk and on a phone; and an address of something the console does not
// know says Not found instead of staying on Loading.
func TestApprovalsPageOnABusyConsole(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	ctx := w.t.Context()
	harbor, err := w.st.GetProjectBySlug(ctx, "harbor")
	if err != nil {
		t.Fatal(err)
	}
	live, err := w.st.ListSessions(ctx, store.SessionFilter{ProjectID: harbor.ID, Live: true})
	if err != nil || len(live) == 0 {
		t.Fatalf("harbor's sessions = %d, %v", len(live), err)
	}
	const history = 110
	ids := make([]string, 0, history+1)
	for i := 0; i <= history; i++ {
		request, err := json.Marshal(map[string]any{"machine": "alpha", "provider": "claude", "prompt": "Launch number " + strconv.Itoa(i),
			"machine_id": live[0].MachineID, "machine_name": "alpha", "project_id": harbor.ID, "coordinator_lane_id": live[0].LaneID})
		if err != nil {
			t.Fatal(err)
		}
		a, _, err := w.st.CreateApproval(ctx, store.NewApproval{ProjectID: harbor.ID, RequestedByLaneID: live[0].LaneID, LaunchID: w.st.NewID(),
			Request: request, Provider: "claude", MachineID: live[0].MachineID})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := w.st.DecideApproval(ctx, a.ID, store.Decision{By: "owner", Note: "no"}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, a.ID)
	}
	// Approvals are read oldest first by default: each was created, and decided, a second after the one before, the first
	// 20 days ago, outside the week the Decided tab shows.
	now := time.Now().UnixMilli()
	for i, id := range ids {
		at := now - int64(history-i)*1000
		if i == 0 {
			at -= int64(20 * 24 * time.Hour / time.Millisecond)
		}
		if err := w.st.RawExec(ctx, "UPDATE approvals SET created_at = $1, decided_at = $1 WHERE id = $2", at, id); err != nil {
			t.Fatal(err)
		}
	}
	old, latest := ids[0], ids[len(ids)-1]
	cookie := w.signIn()
	unknown := protocol.NewULID()

	for _, size := range []string{"desk", "phone"} {
		t.Run(size, func(t *testing.T) {
			p := (&terminalWorld{world: w}).openTerminalPage(t, path, size, "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			p.prefix = "g53-s2-busy-" + size

			// The latest decision is the first of Decided, after a hundred and nine older ones.
			p.navigate(w.base + "/#/approvals?show=decided")
			p.waitFor(`document.querySelectorAll('.apv-row').length === ` + strconv.Itoa(history))
			if got := p.read(`document.querySelector('.apv-row').getAttribute('data-request')`); got != latest {
				t.Errorf("the first decided row is %s, want the latest, %s", got, latest)
			}
			if got := p.read(`document.querySelector('.apv-seg-btn[data-tab="decided"] .apv-count').textContent`); got != strconv.Itoa(history) {
				t.Errorf("the Decided count = %s, want %d", got, history)
			}

			// The one decided 20 days ago is not listed, and its address opens it.
			if got := p.read(`String(!!document.querySelector('.apv-row[data-request="` + old + `"]'))`); got != "false" {
				t.Errorf("a launch approval of 20 days ago is in the week's list")
			}
			if size == "desk" {
				p.navigate(w.base + "/#/approvals?approval=" + old)
				p.waitFor(`!!document.querySelector('.apv-decision[data-entry="` + old + `"] .apv-outcome')`)
				p.shoot("old-launch")
			} else {
				p.navigate(w.base + "/#/approvals/" + old)
				p.waitFor(`!!document.querySelector('.apv-decision.page[data-entry="` + old + `"] .apv-outcome')`)
				p.shoot("old-launch")
			}
			if got := p.read(`document.querySelector('.apv-question').textContent`); got != "Launch a Claude Code worker on alpha" {
				t.Errorf("the old launch approval's question = %q", got)
			}

			// An entry the console does not know says so, and is never Loading for good.
			if size == "desk" {
				p.navigate(w.base + "/#/approvals?request=" + unknown)
				p.waitFor(`/Not found/.test((document.querySelector('.apv-split-pane') || {}).textContent || '')`)
			} else {
				p.navigate(w.base + "/#/approvals/" + unknown)
				p.waitFor(`/Not found/.test((document.querySelector('.apv-page') || {}).textContent || '')`)
				if got := p.read(`String(/Loading/.test(document.querySelector('.apv-page').textContent))`); got != "false" {
					t.Errorf("an unknown decision stays on Loading")
				}
			}
			p.shoot("not-found")
			if errs := p.errs(); len(errs) > 0 {
				t.Errorf("the page threw: %q", errs)
			}
		})
	}
}
