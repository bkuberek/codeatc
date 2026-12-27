//go:build browser

package browser

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"
)

func TestWorkOlderItems(t *testing.T) {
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
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "work-older-" + size + "-" + scheme
				p.navigate(w.base + "/#/projects/" + w.project.ID + "/work")
				p.waitFor(`document.querySelector('#work-show-older')`)
				for _, mode := range []string{"list", "board", "radar"} {
					p.read(`String(__browserClick(document.querySelector('[data-mode="` + mode + `"]')))`)
					shown := `document.querySelector('` + map[string]string{"list": ".work-list .work-id", "board": ".work-card[data-item=\"G3-old\"]", "radar": ".radar-options [role=option]"}[mode] + `')`
					if mode == "list" {
						shown = `[...document.querySelectorAll('.work-list .work-id')].some(n=>n.textContent==='G3-old')`
					}
					if mode == "radar" {
						shown = `[...document.querySelectorAll('.radar-scope [role=option]')].some(n=>n.textContent.includes('G3-old'))`
					}
					p.waitFor(`!(` + shown + `)`)
					p.shoot(mode + "-recent")
					p.read(`String(__browserClick(document.querySelector('#work-show-older')))`)
					p.waitFor(shown)
					p.shoot(mode + "-all")
					p.read(`String(__browserClick(document.querySelector('#work-show-older')))`)
					p.waitFor(`!(` + shown + `)`)
				}
				p.read(`String(__browserClick(document.querySelector('#work-show-older')))`)
				p.navigate(w.base + "/#/projects/" + w.project.ID + "/work")
				p.waitFor(`document.querySelector('#work-show-older')?.checked`)
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}
