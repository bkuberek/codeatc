//go:build browser

package browser

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/testwait"
)

// The Work page archives done items (work.md, "The Work page", Archived done items): by default the ones older than 7
// days, left out of List, Columns and Radar with a line "N archived · Show" that reveals them (and is remembered); the
// lane heading and the Done column count them. A change of the project's settings archives more on the next open: with
// "Show at most 0 done items", every done item is archived, on the radar too.
func TestWorkArchivedItems(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	checkout := t.TempDir()
	w.seed(checkout)
	old := filepath.Join(checkout, "odd", "tasks", "G3-old.md")
	if err := os.WriteFile(old, []byte("# G3 Old completed work\n\nStatus: done\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(old, changed, changed); err != nil {
		t.Fatal(err)
	}
	w.labd(t.Context())
	cookie := w.signIn()
	work := w.base + "/#/projects/" + w.project.ID + "/work"
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				// Each run starts from the defaults and shows nothing archived.
				days, items := 7, 20
				if _, err := w.st.UpdateProject(t.Context(), w.project.ID, store.ProjectUpdate{DoneKeepDays: &days, DoneMaxItems: &items}, "owner"); err != nil {
					t.Fatal(err)
				}
				p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "work-archive-" + size + "-" + scheme
				p.navigate(work)
				p.waitFor(`!!document.querySelector('[data-mode="list"]')`)
				shownIn := map[string]func(id string) string{
					"list": func(id string) string {
						return `[...document.querySelectorAll('.work-list .work-id')].some(n=>n.textContent==='` + id + `')`
					},
					"board": func(id string) string { return `!!document.querySelector('.work-card[data-item="` + id + `"]')` },
					"radar": func(id string) string {
						return `[...document.querySelectorAll('.radar-scope [role=option]')].some(n=>n.textContent.includes('` + id + `'))`
					},
				}
				line := map[string]string{"list": `.work-lane[data-lane="unassigned"] .work-archived`, "board": `.work-lane[data-lane="unassigned"] .work-archived`, "radar": `.radar-panel-action .work-archived`}
				for _, mode := range []string{"list", "board", "radar"} {
					p.read(`String(__browserClick(document.querySelector('[data-mode="` + mode + `"]')))`)
					sel := line[mode]
					// G3-old (8 days) is archived; A4 (done today) is not.
					p.waitFor(`document.querySelector('` + sel + `')?.textContent==='1 archived · Show' && ` + shownIn[mode]("A4-stats") + ` && !(` + shownIn[mode]("G3-old") + `)`)
					if mode != "radar" {
						p.waitFor(`document.querySelector('.work-lane[data-lane="unassigned"] .work-lane-counts').textContent.endsWith(' · 1 archived')`)
					} else {
						p.waitFor(`!document.querySelector('.radar-panel-action').hidden`)
					}
					if mode == "board" {
						p.waitFor(`[...document.querySelectorAll('.work-lane[data-lane="unassigned"] .work-col h3')].some(h=>h.textContent==='Done 1 · 1 archived')`)
					}
					p.shoot(mode + "-archived")
					p.read(`String(__browserClick(document.querySelector('` + sel + ` button')))`)
					p.waitFor(`document.querySelector('` + sel + `')?.textContent==='1 archived · Hide' && ` + shownIn[mode]("G3-old"))
					p.shoot(mode + "-shown")
					p.read(`String(__browserClick(document.querySelector('` + sel + ` button')))`)
					p.waitFor(`document.querySelector('` + sel + `')?.textContent==='1 archived · Show' && !(` + shownIn[mode]("G3-old") + `)`)
				}
				// Show is remembered when the page opens again, as the older Show older was.
				p.read(`String(__browserClick(document.querySelector('` + line["radar"] + ` button')))`)
				p.navigate(w.base + "/#/projects")
				p.waitFor(`!document.querySelector('.work-page')`)
				p.navigate(work)
				p.waitFor(`document.querySelector('` + line["radar"] + `')?.textContent==='1 archived · Hide' && ` + shownIn["radar"]("G3-old"))
				p.read(`String(__browserClick(document.querySelector('` + line["radar"] + ` button')))`)
				p.waitFor(`!(` + shownIn["radar"]("G3-old") + `)`)

				// Settings → Work: show at most 0 done items, so both are archived.
				p.navigate(w.base + "/#/projects/" + w.project.ID + "/settings?section=work")
				p.waitFor(`document.querySelector('.settings-nav [aria-current]')?.dataset.section==='work' && document.querySelector('[name="done_keep_days"]')?.value==='7' && document.querySelector('[name="done_max_items"]')?.value==='20'`)
				p.read(`(() => { const f = document.querySelector('[name="done_max_items"]'); f.value = '0'; f.dispatchEvent(new Event('input', {bubbles: true})); return ''; })()`)
				p.waitFor(`!document.querySelector('.settings-save').classList.contains('hidden')`)
				p.shoot("settings")
				p.read(`String(__browserClick(document.querySelector('.settings-save button[type="submit"]')))`)
				p.waitFor(`document.querySelector('.settings-save').classList.contains('hidden')`)
				var saved store.Project
				var readErr error
				if !testwait.Until(10*time.Second, 20*time.Millisecond, func() bool {
					saved, readErr = w.st.GetProject(t.Context(), w.project.ID)
					return readErr != nil || saved.DoneMaxItems == 0 && saved.DoneKeepDays == 7
				}) {
					t.Fatalf("the project keeps %d days and %d items, want 7 and 0", saved.DoneKeepDays, saved.DoneMaxItems)
				}
				if readErr != nil {
					t.Fatal(readErr)
				}
				p.navigate(work)
				p.waitFor(`document.querySelector('` + line["radar"] + `')?.textContent==='2 archived · Show' && !(` + shownIn["radar"]("A4-stats") + `) && !(` + shownIn["radar"]("G3-old") + `)`)
				p.shoot("radar-cap")
				p.read(`String(__browserClick(document.querySelector('[data-mode="board"]')))`)
				p.waitFor(`document.querySelector('` + line["board"] + `')?.textContent==='2 archived · Show' && !(` + shownIn["board"]("A4-stats") + `)`)
				// Hide done still works on top: nothing done passes, so nothing is left to reveal.
				p.read(`String(__browserClick(document.querySelector('#work-hide-done')))`)
				p.waitFor(`document.querySelector('#work-hide-done').checked && !document.querySelector('.work-archived')`)
				p.read(`String(__browserClick(document.querySelector('#work-hide-done')))`)
				p.waitFor(`!document.querySelector('#work-hide-done').checked && !!document.querySelector('` + line["board"] + `')`)
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}
