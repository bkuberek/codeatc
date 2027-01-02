//go:build browser

package browser

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// TestTheProjectPageFrame proves a project's page frame (console-api.md, "The project page") at 1440×900 and 390×844
// in both schemes: the header with its tag, state line, actions and menu; the tab bar's order, its sticky place under
// the top bar, ?tab= and the tab kept for the project, the arrow keys; Activity's History in the owner's words; and
// Setup's checkouts matrix and cards. It keeps a screenshot of each tab with ATC_BROWSER_SHOTS set.
func TestTheProjectPageFrame(t *testing.T) {
	path := chromium(t)
	shots := os.Getenv(EnvShots)
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 900}, {"phone", 390, 844}} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size.name+"-"+scheme, func(t *testing.T) {
				w := newWorkWorld(t)
				w.seed(t.TempDir())
				if _, err := w.st.SetPaused(t.Context(), w.project.ID, true, "owner"); err != nil {
					t.Fatal(err)
				}
				if _, err := w.st.SetPaused(t.Context(), w.project.ID, false, "owner"); err != nil {
					t.Fatal(err)
				}
				cookie := w.signIn()
				opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
				alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
				defer stopAlloc()
				browser, stopBrowser := chromedp.NewContext(alloc)
				defer stopBrowser()
				ctx, cancel := context.WithTimeout(browser, 90*time.Second)
				defer cancel()
				httpOnly := true
				project := w.base + "/#/projects/" + w.project.ID
				if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					if _, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
						Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}}); err != nil {
						return err
					}
					_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
						Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
					return err
				}), chromedp.Navigate(project)); err != nil {
					t.Fatal(err)
				}
				wait := bindPoll(ctx, t)
				eval := func(js string) {
					t.Helper()
					if _, err := chromedp.Run(ctx, evaluate[any](js)); err != nil {
						t.Fatalf("%s: %v", js, err)
					}
				}
				read := func(js string) string {
					t.Helper()
					out, err := chromedp.Run(ctx, evaluate[string](js))
					if err != nil {
						t.Fatalf("%s: %v", js, err)
					}
					return out
				}
				shot := func(name string) {
					t.Helper()
					if shots == "" {
						return
					}
					if err := os.MkdirAll(shots, 0o755); err != nil {
						t.Fatal(err)
					}
					wait(`document.fonts.status === 'loaded' && !document.getAnimations().some(a => a.playState === 'running' && a.effect?.getComputedTiming().iterations !== Infinity)`)
					png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(shots, "project-frame-"+name+"-"+size.name+"-"+scheme+".png"), png, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				phone := size.name == "phone"

				// The header: the name, the autonomy's tag, the state line, Pause, Launch and the menu.
				wait(`document.querySelector('.phead h1')?.textContent === 'Lab Console' && document.querySelector('.phead-line')?.textContent.startsWith('You coordinate · ')`)
				if got := read(`document.querySelector('.phead .ptag').textContent`); got != "Manual" {
					t.Errorf("the autonomy tag = %q", got)
				}
				if got := read(`document.querySelector('.phead-line').textContent`); !strings.Contains(got, " workers") && !strings.Contains(got, " worker") {
					t.Errorf("the state line = %q", got)
				}
				if got := read(`[...document.querySelectorAll('.phead-actions > *')].map(b => b.getAttribute('aria-label')).join('|')`); got != "Pause|Launch a worker|More actions" {
					t.Errorf("the header's actions = %q", got)
				}
				// On a phone the crumbs hide, Launch says "Launch" and fills the row; on a desk it says "Launch a worker".
				launch := read(`document.querySelector('.phead-launch').innerText.trim()`)
				crumbs := read(`String(!!document.querySelector('.phead .crumbs').getClientRects().length)`)
				if phone && (launch != "Launch" || crumbs != "false") || !phone && (launch != "Launch a worker" || crumbs != "true") {
					t.Errorf("Launch reads %q and the crumbs show %s", launch, crumbs)
				}
				if got := read(`String(document.documentElement.scrollWidth <= innerWidth)`); got != "true" {
					t.Errorf("the page scrolls sideways")
				}

				// The tab bar: its order, Overview chosen by default, Work a link to its page.
				if got := read(`[...document.querySelectorAll('.project-tabs [data-tab]')].map(b => b.dataset.tab).join(',')`); got != "overview,sessions,inbox,approvals,files,work,activity,setup" {
					t.Errorf("the tabs = %s", got)
				}
				wait(`document.querySelector('.project-tab[data-tab="overview"]').getAttribute('aria-selected') === 'true' && !!document.querySelector('.project-tab-panel .poverview')`)
				if got := read(`document.querySelector('.project-tab[data-tab="work"]').getAttribute('href')`); got != "#/projects/"+w.project.ID+"/work" {
					t.Errorf("the Work tab's link = %s", got)
				}
				if got := read(`location.hash`); got != "#/projects/"+w.project.ID {
					t.Errorf("the Overview's address = %s", got)
				}
				shot("overview")

				// The bar stays under the top bar while the page scrolls.
				eval(`(() => { const d = document.createElement('div'); d.className = 'frame-spacer'; d.style.height = '3000px'; document.querySelector('.project-tab-panel').appendChild(d); window.scrollTo(0, 1200); })()`)
				wait(`Math.abs(document.querySelector('.project-tabs').getBoundingClientRect().top - document.querySelector('.topbar').getBoundingClientRect().bottom) <= 1 && window.scrollY > 600`)
				eval(`document.querySelector('.frame-spacer').remove(); window.scrollTo(0, 0)`)

				// Activity: a click writes ?tab=, then the Stats panel and the History in the owner's words, newest first.
				eval(`__browserClick(document.querySelector('.project-tab[data-tab="activity"]'))`)
				wait(`location.hash === '#/projects/` + w.project.ID + `?tab=activity' && document.querySelector('.project-tab[data-tab="activity"]').getAttribute('aria-selected') === 'true' && !!document.querySelector('.project-tab-panel .stats-panel')`)
				wait(`document.querySelectorAll('.phistory .ptimeline li').length >= 3`)
				if got := read(`[...document.querySelectorAll('.phistory .ptl-text')].map(n => n.textContent).join('|')`); !strings.HasPrefix(got, "You resumed the project|You paused the project|") || !strings.HasSuffix(got, "|You created the project") {
					t.Errorf("the history = %q", got)
				}
				if phone {
					// The bar scrolls sideways and keeps the chosen tab in view.
					wait(`(() => { const bar = document.querySelector('.project-tabs'), b = bar.querySelector('[aria-selected="true"]').getBoundingClientRect(), r = bar.getBoundingClientRect(); return bar.scrollWidth > bar.clientWidth && b.left >= r.left - 1 && b.right <= r.right + 1; })()`)
				}
				shot("activity")

				// The tab is kept for the project: its own address opens on it, and a reload of ?tab= too.
				if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/machines")); err != nil {
					t.Fatal(err)
				}
				wait(`location.hash === '#/machines'`)
				if err := chromedp.Do(ctx, chromedp.Navigate(project)); err != nil {
					t.Fatal(err)
				}
				wait(`document.querySelector('.project-tab[data-tab="activity"]')?.getAttribute('aria-selected') === 'true' && !!document.querySelector('.project-tab-panel .stats-panel')`)

				// The arrow keys move between the tabs: from Activity, right is Setup.
				if err := chromedp.Do(ctx, chromedp.Focus(`.project-tab[data-tab="activity"]`), chromedp.KeyEvent(kb.ArrowRight)); err != nil {
					t.Fatal(err)
				}
				wait(`document.querySelector('.project-tab[data-tab="setup"]').getAttribute('aria-selected') === 'true' && document.activeElement === document.querySelector('.project-tab[data-tab="setup"]') && location.hash.endsWith('?tab=setup')`)

				// Setup: the matrix of repositories against machines, then a card per Settings section, each a link.
				wait(`!!document.querySelector('.pcheckouts tbody tr[data-repository="lab-console"]')`)
				if got := read(`[...document.querySelectorAll('.pcheckouts thead th')].map(n => n.textContent).join('|')`); got != "Repository|alpha" {
					t.Errorf("the matrix's head = %q", got)
				}
				if got := read(`document.querySelector('.pcheckouts tbody th').textContent`); got != "lab-consolehome" {
					t.Errorf("the matrix's row = %q", got)
				}
				if got := read(`document.querySelector('.pcheckouts td[data-machine="alpha"] .pco').getAttribute('aria-label')`); !strings.HasPrefix(got, "lab-console on alpha: ") {
					t.Errorf("the cell's name = %q", got)
				}
				if got := read(`[...document.querySelectorAll('.psetup-card')].map(a => a.dataset.section).join(',')`); got != "general,autonomy,limits,coordinator,economy,workers,tracker,work,streams,memory,notifications" {
					t.Errorf("the cards = %s", got)
				}
				if got := read(`String([...document.querySelectorAll('.psetup-card')].every(a => a.getAttribute('href') === '#/projects/` + w.project.ID + `/settings?section=' + a.dataset.section && !a.querySelector('a, button')))`); got != "true" {
					t.Errorf("a card does not link to its section, or holds a control")
				}
				wait(`document.querySelector('.psetup-card[data-section="tracker"]').textContent.includes('Task files · odd/tasks/*.md')`)
				if got := read(`String(document.documentElement.scrollWidth <= innerWidth)`); got != "true" {
					t.Errorf("Setup scrolls the page sideways")
				}
				shot("setup")

				// Files from the bar writes its own address, not the last tab's.
				eval(`__browserClick(document.querySelector('.project-tab[data-tab="files"]'))`)
				wait(`document.querySelector('.project-tab[data-tab="files"]').getAttribute('aria-selected') === 'true' && location.hash.startsWith('#/projects/` + w.project.ID + `?tab=files') && !!document.querySelector('.project-tab-panel .ptab-panel')`)

				// The menu: Settings, Open in Usage and Stop workers, which asks to confirm.
				eval(`__browserClick(document.querySelector('.phead-more'))`)
				wait(`!!document.querySelector('dialog.menu-sheet[open]')`)
				if got := read(`[...document.querySelectorAll('dialog.menu-sheet[open] .sheet-item')].map(n => n.textContent).join('|')`); got != "Settings|Open in Usage|Stop workers" {
					t.Errorf("the menu = %q", got)
				}
				if got := read(`document.querySelector('dialog.menu-sheet[open] a.sheet-item[href*="usage"]').getAttribute('href')`); got != "#/usage?project=lab-console" {
					t.Errorf("Open in Usage = %s", got)
				}
				shot("menu")
				eval(`__browserClick(document.querySelector('dialog.menu-sheet[open] button.sheet-item.danger-text'))`)
				wait(`!document.querySelector('dialog.menu-sheet') && !!document.querySelector('dialog.modal[open] button[type="submit"].danger')`)
				eval(`document.querySelector('dialog.modal[open]').close()`)
				wait(`!document.querySelector('dialog[open]') && !document.querySelector('main .error')`)
			})
		}
	}
}
