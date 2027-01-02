//go:build browser

package browser

import (
	"testing"

	"github.com/chromedp/cdproto/network"

	"github.com/bkuberek/codeatc/internal/console/work"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// TestTheProjectsListChipReachesAnAnswer proves that the chip of what waits on a project's card opens a page where
// the owner answers (console-api.md, "The Projects list"): a request at the owner, and the answer controls of its
// card on the Approvals page, at a desk and on a phone. Answering takes the request from the owner.
func TestTheProjectsListChipReachesAnAnswer(t *testing.T) {
	path := chromium(t)
	for _, size := range []string{"desk", "phone"} {
		t.Run(size, func(t *testing.T) {
			w := newMetricsWorld(t, work.New())
			w.seedStats(w.url)
			lane := ""
			if err := storetest.Scan(t, w.url, `SELECT lane_id FROM sessions WHERE project_id = $1 LIMIT 1`, []any{w.project.ID}, &lane); err != nil {
				t.Fatal(err)
			}
			now := w.st.Now().UnixMilli()
			asked := w.st.NewID()
			storetest.Exec(t, w.url, `INSERT INTO owner_requests (id, asker_lane_id, asker_generation, project_id, kind, question, options, state, created_at, expires_at, updated_at)
				VALUES ($1, $2, 1, $3, 'decision', 'Ship it?', '["Yes","No"]', 'at_owner', $4::bigint, $4::bigint + 3600000, $4::bigint)`, asked, lane, w.project.ID, now)
			cookie := w.signIn()
			p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, size, "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			p.navigate(w.base + "/#/projects")
			const chip = `document.querySelector('.pl-card[data-project="codeatc"] .pl-chip-waits')`
			p.waitFor(`!!` + chip + ` && ` + chip + `.textContent === '1 waits for you'`)
			p.read(`String(__browserClick(` + chip + `))`)
			if size == "phone" {
				// On a phone the Approvals page opens on its queue; the decision is a page of its own.
				row := `document.querySelector('.apv-row[data-request="` + asked + `"]')`
				p.waitFor(`location.hash.indexOf('#/approvals') === 0 && !!` + row)
				p.read(`String(__browserClick(` + row + `))`)
			}
			card := `document.querySelector('.apv-decision[data-entry="` + asked + `"]')`
			p.waitFor(`location.hash.indexOf('#/approvals') === 0 && !!` + card + ` && !!` + card + `.querySelector('.apv-option') && ` + card + `.querySelector('.apv-option').offsetParent !== null`)
			p.read(`String(__browserClick(` + card + `.querySelector('.apv-option[data-option="0"]')))`)
			p.waitFor(`!!` + card + ` && !!` + card + `.querySelector('.apv-outcome') && ` + card + `.querySelector('.apv-outcome').textContent.indexOf('Answered: Yes') >= 0`)
			var state string
			if err := storetest.Scan(t, w.url, `SELECT state FROM owner_requests WHERE id = $1`, []any{asked}, &state); err != nil || state != "answered" {
				t.Errorf("the request answered from the chip is %q (%v), want answered", state, err)
			}
			if errs := p.errs(); len(errs) > 0 {
				t.Errorf("script errors: %v", errs)
			}
		})
	}
}
