//go:build browser

package browser

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp/kb"

	"github.com/bkuberek/codeatc/internal/store"
)

// workFilterJS sets a multi-value Work filter (lane, state, label or assignee) to exactly the given values the way the
// owner does: it opens the checklist from its button, clicks each checkbox that differs, and closes it again. Each
// click redraws the page, so the control is found anew every time. It answers ”.
func workFilterJS(key string, values ...string) string {
	if values == nil {
		values = []string{}
	}
	want, _ := json.Marshal(values)
	return `(() => { const want = new Set(` + string(want) + `), q = () => document.querySelector('.work-filters [data-filter="` + key + `"]');
  if (!q().open) q().querySelector('summary').click();
  for (const value of [...q().querySelectorAll('input[type=checkbox]')].map((i) => i.value)) {
    const box = [...q().querySelectorAll('input[type=checkbox]')].find((i) => i.value === value);
    if (box.checked !== want.has(value)) box.click();
  }
  if (q().open) q().querySelector('summary').click();
  return ''; })()`
}

// workFilterIsJS says a multi-value Work filter holds exactly the given values, in the options' order.
func workFilterIsJS(key string, values ...string) string {
	if values == nil {
		values = []string{}
	}
	want, _ := json.Marshal(values)
	return `JSON.stringify([...document.querySelectorAll('.work-filters [data-filter="` + key + `"] input[type=checkbox]:checked')].map((i) => i.value)) === ` + jsString(string(want))
}

func TestWorkMultiSelectFilters(t *testing.T) {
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
| **L5** Ship the cache | done |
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
	url := w.base + "/#/projects/" + w.project.ID + "/work"
	const cards = `[...document.querySelectorAll('.work-card .work-id')].map((e) => e.textContent).sort().join(',')`
	const state = `.work-filters [data-filter="state"]`
	const focusKey = `(document.activeElement && document.activeElement.getAttribute('data-focus-key'))`
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "work-multiselect-" + size + "-" + scheme
				// reload loads the page again; window.__before is true until the new page runs.
				reload := func() { t.Helper(); p.read(`window.__before = true, location.reload(), ''`) }
				p.navigate(url)
				p.waitFor(`document.querySelector('` + state + `')`)
				// A filter saved by an earlier version as one value reads as a one-value choice.
				p.read(`localStorage.setItem('lab-ui-project-work', JSON.stringify({mode: 'board', state: 'blocked'})), ''`)
				reload()
				p.waitFor(`!window.__before && document.querySelector('` + state + ` .multi-select-value')?.textContent === 'Blocked' && ` + cards + ` === 'L3'`)
				p.read(workFilterJS("state"))
				p.waitFor(`document.querySelector('` + state + ` .multi-select-value').textContent === 'Any state' && ` + cards + ` === 'L1,L2,L3,L4,L5'`)

				// The button opens the checklist; a checked box applies at once and the checklist stays open with its focus.
				if got := p.read(`String(__browserClick(document.querySelector('` + state + ` > summary'), false, true))`); got != "true" {
					t.Fatalf("the state filter's button is not pressable: %s", got)
				}
				p.waitFor(`document.querySelector('` + state + `').open && document.querySelector('` + state + ` .multi-select-pop').getClientRects().length > 0`)
				if got := p.read(`String(__browserClick(document.querySelector('` + state + ` input[value="in_review"]'), false, true))`); got != "true" {
					t.Fatalf("the In review box is not pressable: %s", got)
				}
				p.waitFor(`document.querySelector('` + state + `').open && ` + workFilterIsJS("state", "in_review") + ` && ` + focusKey + ` === 'work-state:in_review' && ` + cards + ` === 'L2'`)
				// The arrow keys move between the boxes and Space checks one: two states show both columns' items.
				p.keys(kb.ArrowUp)
				p.waitFor(focusKey + ` === 'work-state:blocked'`)
				p.keys(" ")
				p.waitFor(`document.querySelector('` + state + `').open && ` + workFilterIsJS("state", "blocked", "in_review") + ` && ` + focusKey + ` === 'work-state:blocked' && ` + cards + ` === 'L2,L3' &&
					document.querySelector('` + state + ` .multi-select-value').textContent === '2 states'`)
				if size == "phone" {
					// On a phone the checklist opens in the row, inside the screen, with rows a finger can press.
					p.waitFor(`(() => { const pop = document.querySelector('` + state + ` .multi-select-pop').getBoundingClientRect();
						return pop.left >= 0 && pop.right <= innerWidth && [...document.querySelectorAll('` + state + ` .multi-select-option, ` + state + ` > summary')].every((r) => r.getBoundingClientRect().height >= 44); })()`)
				}
				p.shoot("checklist")
				// Escape closes the checklist and gives the focus back to its button.
				p.keys(kb.Escape)
				p.waitFor(`!document.querySelector('` + state + `').open && ` + focusKey + ` === 'work-state' && ` + workFilterIsJS("state", "blocked", "in_review"))
				// A press outside the checklist closes it.
				p.read(`String(__browserClick(document.querySelector('` + state + ` > summary'), false, true))`)
				p.waitFor(`document.querySelector('` + state + `').open`)
				rect := p.read(`(() => { const r = document.querySelector('.work-lane-head h2').getBoundingClientRect(); return (r.x + 4) + ',' + (r.y + r.height / 2); })()`)
				var x, y float64
				if _, err := fmt.Sscanf(rect, "%f,%f", &x, &y); err != nil {
					t.Fatal(err)
				}
				p.clickAt(x, y)
				p.waitFor(`!document.querySelector('` + state + `').open`)

				// Two lanes show only those lanes; the state filter still applies within them.
				p.read(workFilterJS("lane", "assigned:alpha", "assigned:beta"))
				p.waitFor(`[...document.querySelectorAll('.work-lane')].map((l) => l.getAttribute('data-lane')).join(',') === 'assigned:alpha,assigned:beta' && ` + cards + ` === 'L2,L3' &&
					!!document.querySelector('[data-lane="assigned:beta"] .empty') && document.querySelector('.work-filters [data-filter="lane"] .multi-select-value').textContent === '2 lanes'`)
				// Canceled shows as a column when the state filter includes it.
				p.read(workFilterJS("state", "in_progress", "canceled"))
				p.waitFor(cards + ` === 'L1,L4' && [...document.querySelectorAll('[data-lane="assigned:alpha"] .work-col')].map((c) => c.getAttribute('aria-label')).includes('Canceled')`)
				p.read(workFilterJS("state", "in_progress", "in_review"))
				p.waitFor(cards + ` === 'L1,L2,L4' && ![...document.querySelectorAll('.work-col')].some((c) => c.getAttribute('aria-label') === 'Canceled')`)

				// The choice survives a reload, saved as arrays.
				reload()
				p.waitFor(`!window.__before && document.querySelectorAll('.work-lane').length === 2 && ` + cards + ` === 'L1,L2,L4' && ` + workFilterIsJS("lane", "assigned:alpha", "assigned:beta") + ` && ` + workFilterIsJS("state", "in_progress", "in_review") + ` &&
					JSON.stringify(JSON.parse(localStorage.getItem('lab-ui-project-work')).state) === '["in_progress","in_review"]'`)
				p.shoot("filtered")

				// The radar shows the same items; its Filters badge counts the two filters, not the four values.
				p.read(`String(__browserClick(document.querySelector('[data-mode="radar"]')))`)
				p.waitFor(`document.querySelectorAll('.radar-scope [role=option]').length === 3 && document.querySelector('.radar-toolbar-toggle').getAttribute('aria-label') === 'Filters, 2 active'`)
				p.read(`String(__browserClick(document.querySelector('[data-mode="board"]')))`)

				// None clears a filter.
				p.read(`String(__browserClick(document.querySelector('.work-filters [data-filter="lane"] > summary'), false, true))`)
				p.read(`String(__browserClick(document.querySelector('.work-filters [data-filter="lane"] .multi-select-actions button:last-child'), false, true))`)
				p.waitFor(`document.querySelectorAll('.work-lane').length === 3 && ` + workFilterIsJS("lane") + ` && document.querySelector('.work-filters [data-filter="lane"]').open`)
				p.read(workFilterJS("state"))
				p.waitFor(cards + ` === 'L1,L2,L3,L4,L5'`)
				// Hide done is the state filter without Done: checking it leaves every other state chosen, ticking Done clears it.
				const hideDone = `document.querySelector('#work-hide-done')`
				p.waitFor(`!` + hideDone + `.checked`)
				p.read(`String(__browserClick(` + hideDone + `, false, true))`)
				p.waitFor(hideDone + `.checked && ` + cards + ` === 'L1,L2,L3,L4' && ` + workFilterIsJS("state", "backlog", "todo", "in_progress", "blocked", "in_review", "unknown") + ` && ![...document.querySelectorAll('.work-col')].some((c) => c.getAttribute('aria-label') === 'Canceled')`)
				p.read(workFilterJS("state", "backlog", "todo", "in_progress", "blocked", "in_review", "done", "unknown"))
				p.waitFor(`!` + hideDone + `.checked && ` + cards + ` === 'L1,L2,L3,L4,L5'`)
				p.read(`String(__browserClick(` + hideDone + `, false, true))`)
				p.waitFor(hideDone + `.checked && ` + cards + ` === 'L1,L2,L3,L4'`)
				// It works in Radar too, where the controls sit in its options.
				p.read(`String(__browserClick(document.querySelector('[data-mode="radar"]')))`)
				p.waitFor(`document.querySelectorAll('.radar-scope [role=option]').length === 4 && ` + hideDone + `.checked`)
				p.read(`(() => { const c = ` + hideDone + `; c.click(); return ''; })()`)
				p.waitFor(`document.querySelectorAll('.radar-scope [role=option]').length === 5 && !` + hideDone + `.checked && ` + workFilterIsJS("state"))
				p.read(`String(__browserClick(document.querySelector('[data-mode="board"]')))`)
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}
