//go:build browser

package browser

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/chromedp/cdproto/network"
)

func TestWorkLanes(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	checkout := t.TempDir()
	w.seed(checkout)
	ledger := `# Work ledger

## alpha

| Unit | State |
|---|---|
| **L1** Build the parser | building |
| **L2** Review the parser | in review |
| **L3** Wait for data | blocked |

## beta

| Unit | State |
|---|---|
| **L4** Build the cache | building |
`
	if err := os.WriteFile(filepath.Join(checkout, "lanes.md"), []byte(ledger), 0o644); err != nil {
		t.Fatal(err)
	}
	ref, config := "lanes.md", json.RawMessage(`{"layout":"table"}`)
	if _, err := w.st.UpdateProject(t.Context(), w.project.ID, store.ProjectUpdate{TrackerRef: &ref, TrackerConfig: &config}, "owner"); err != nil {
		t.Fatal(err)
	}
	w.labd(t.Context())
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "work-lanes-" + size + "-" + scheme
				p.navigate(w.base + "/#/projects/" + w.project.ID + "/work")
				p.waitFor(`document.querySelector('[aria-label="Any lane"]')`)
				for _, mode := range []string{"board", "list"} {
					p.read(`String(__browserClick(document.querySelector('[data-mode="` + mode + `"]')))`)
					p.waitFor(`document.querySelectorAll('.work-lane').length===3`)
					p.waitFor(`document.querySelector('[data-lane="assigned:alpha"] .work-lane-counts').textContent==='1 in progress · 1 in review · 1 blocked'`)
					p.waitFor(`document.querySelector('[data-lane="unassigned"] .empty')`)
					p.shoot(mode)
					p.read(`(()=>{let s=document.querySelector('[aria-label="Any lane"]');s.value='assigned:alpha';s.dispatchEvent(new Event('change'));return 'ok';})()`)
					p.waitFor(`document.querySelectorAll('.work-lane').length===1 && document.querySelector('[data-lane="assigned:alpha"]')`)
					p.read(`(()=>{let s=document.querySelector('[aria-label="Any state"]');s.value='done';s.dispatchEvent(new Event('change'));return 'ok';})()`)
					p.waitFor(`document.querySelector('[data-lane="assigned:alpha"] .empty')`)
					p.read(`(()=>{for(const label of ['Any state','Any lane']){let s=document.querySelector('[aria-label="'+label+'"]');s.value='';s.dispatchEvent(new Event('change'));}return 'ok';})()`)
				}
				p.read(`(()=>{let s=document.querySelector('[aria-label="Any lane"]');s.value='assigned:beta';s.dispatchEvent(new Event('change'));return 'ok';})()`)
				p.navigate(w.base + "/#/projects/" + w.project.ID + "/work")
				p.waitFor(`document.querySelector('[aria-label="Any lane"]')?.value==='assigned:beta' && document.querySelectorAll('.work-lane').length===1`)
				p.read(`String(__browserClick(document.querySelector('[data-mode="radar"]')))`)
				p.waitFor(`document.querySelectorAll('.radar-scope [role=option]').length===1 && document.querySelector('.radar-scope [role=option]').textContent.includes('L4')`)
				p.shoot("radar-filtered")
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}
