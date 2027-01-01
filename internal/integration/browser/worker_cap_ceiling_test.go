//go:build browser

package browser

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/store"
)

// TestTheWorkerCapCeilingSetting proves X166 in the pages (console-api.md, "Settings" and "Project settings page"):
// Settings edits "Most workers a project may allow" (project_worker_cap_max), showing a refusal beside the field; the
// project's Concurrent workers then takes 50 under a ceiling of 60; once the ceiling drops to 10 the cap stays,
// its help says it is above the ceiling, the project's other fields still save, and a new value above the ceiling
// is refused beside the field with a message that names the setting. With ATC_BROWSER_SHOTS set it keeps screenshots.
func TestTheWorkerCapCeilingSetting(t *testing.T) {
	path := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	cookie := w.signIn()
	shots := os.Getenv(EnvShots)
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
	alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
	defer stopAlloc()
	browser, stopBrowser := chromedp.NewContext(alloc)
	defer stopBrowser()
	ctx, cancel := context.WithTimeout(browser, 90*time.Second)
	defer cancel()
	httpOnly := true
	if err := chromedp.Do(ctx, chromedp.EmulateViewport(1440, 1000), chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
		_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
		return err
	}), chromedp.Navigate(w.base+"/#/settings")); err != nil {
		t.Fatal(err)
	}
	eval := func(js string) {
		t.Helper()
		if _, err := chromedp.Run(ctx, evaluate[any](js)); err != nil {
			t.Fatal(err)
		}
	}
	wait := bindPoll(ctx, t)
	shot := func(name string) {
		t.Helper()
		if shots == "" {
			return
		}
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
		wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
		png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(shots, "x166-"+name+".png"), png, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ceiling := func() int {
		t.Helper()
		s, err := w.st.GetSettings(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return s.ProjectWorkerCapMax
	}

	// Settings: the field shows the default, a refused value stays with the console's message beside it, and a valid
	// one saves.
	const capMax = `document.querySelector('input[name="project_worker_cap_max"]')`
	const capMaxRow = capMax + `.closest('.field')`
	wait(capMax + `?.value==='20' && /default/.test(` + capMaxRow + `.querySelector('label').textContent)`)
	saveConsole := func(value string) {
		eval(`(()=>{const f=` + capMax + `;f.value='` + value + `';f.dispatchEvent(new Event('input',{bubbles:true}));` +
			`[...f.closest('.panel').querySelectorAll('button.btn.primary')].find(b=>b.textContent==='Save').click()})()`)
	}
	saveConsole("0")
	wait(`/project_worker_cap_max is an integer from 1 to 1000/.test(` + capMaxRow + `.querySelector('.form-error').textContent)`)
	if got := ceiling(); got != 20 {
		t.Fatalf("a refused ceiling was stored: %d", got)
	}
	saveConsole("60")
	wait(capMax + `?.value==='60' && /Reset/.test(` + capMaxRow + `.querySelector('label').textContent)`)
	if got := ceiling(); got != 60 {
		t.Fatalf("ceiling = %d, want 60", got)
	}
	eval(capMax + `.scrollIntoView({block:'center',behavior:'instant'})`)
	shot("settings")

	// The project's Concurrent workers takes 50 under a ceiling of 60.
	const field = `document.querySelector('[name="max_workers"]')`
	const help = field + `.closest('.field').querySelector('.help').textContent`
	const saveBar = `document.querySelector('.settings-save')`
	save := `__browserClick(document.querySelector('.settings-save button[type="submit"]'))`
	set := func(selector, value string) string {
		return `(()=>{const f=` + selector + `;f.value='` + value + `';f.dispatchEvent(new Event('input',{bubbles:true}))})();`
	}
	eval(`location.hash='#/projects/` + w.project.ID + `/settings?section=limits'`)
	wait(`!!` + field + ` && /at most 60 /.test(` + help + `)`)
	// A spy on the page's PATCH requests to the project, so a refusal can be told from one the console made: the
	// console's own refusal carries the same words, but only the page's refuses before sending.
	eval(`window.projectPatches = []; (() => { const real = window.fetch; window.fetch = function (url, init) {
		if (init && init.method === 'PATCH' && String(url).endsWith('/v1/projects/` + w.project.ID + `')) window.projectPatches.push(JSON.parse(init.body));
		return real.apply(this, arguments); }; })()`)
	patches := func() string {
		t.Helper()
		out, err := chromedp.Run(ctx, evaluate[string](`JSON.stringify(window.projectPatches)`))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	eval(set(field, "50") + save)
	wait(saveBar + `.classList.contains('hidden') && ` + field + `.value==='50'`)
	if p, err := w.st.GetProject(t.Context(), w.project.ID); err != nil || p.MaxWorkers != 50 {
		t.Fatalf("stored cap = %d, %v, want 50", p.MaxWorkers, err)
	}

	// The owner lowers the ceiling: the cap stays 50, its help says it is above the ceiling, and the other fields save.
	if _, err := w.st.ChangeSettings(t.Context(), map[string]any{store.SettingProjectWorkerCapMax: 10}, "owner", nil); err != nil {
		t.Fatal(err)
	}
	eval(`location.hash='#/projects';`)
	wait(`location.hash==='#/projects' && !document.querySelector('[name="max_workers"]')`)
	eval(`location.hash='#/projects/` + w.project.ID + `/settings?section=limits'`)
	wait(`!!` + field + ` && ` + field + `.value==='50' && /50 is above that ceiling: it stays until you change it, and a new value must be at most 10/.test(` + help + `)`)
	eval(field + `.scrollIntoView({block:'center',behavior:'instant'})`)
	shot("project-above-ceiling")
	eval(set(`document.querySelector('[name="name"]')`, "Example 2") + save)
	wait(saveBar + `.classList.contains('hidden') && document.querySelector('[name="name"]').value==='Example 2'`)
	if p, err := w.st.GetProject(t.Context(), w.project.ID); err != nil || p.MaxWorkers != 50 || p.Name != "Example 2" {
		t.Fatalf("after saving the name = %+v, %v", p, err)
	}

	// A new value above the ceiling is refused beside the field, before anything is sent.
	eval(set(field, "40") + save)
	wait(`/max_workers is at most 10, the project_worker_cap_max setting/.test(` + field + `.closest('.field').querySelector('.field-error')?.textContent||'')`)
	shot("project-refused")
	if p, err := w.st.GetProject(t.Context(), w.project.ID); err != nil || p.MaxWorkers != 50 {
		t.Fatalf("a refused cap was stored: %d, %v", p.MaxWorkers, err)
	}
	// The PATCH that carried 50 and the one that carried the name went out; the refused 40 sent none.
	if got, want := patches(), `[{"max_workers":50},{"name":"Example 2"}]`; got != want {
		t.Fatalf("PATCH requests after the refusal = %s, want %s", got, want)
	}
	eval(set(field, "10") + save)
	wait(saveBar + `.classList.contains('hidden') && ` + field + `.value==='10'`)
	if p, err := w.st.GetProject(t.Context(), w.project.ID); err != nil || p.MaxWorkers != 10 {
		t.Fatalf("stored cap = %d, %v, want 10", p.MaxWorkers, err)
	}
	if got, want := patches(), `[{"max_workers":50},{"name":"Example 2"},{"max_workers":10}]`; got != want {
		t.Fatalf("PATCH requests at the end = %s, want %s", got, want)
	}
}
