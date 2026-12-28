//go:build browser

package browser

import (
	"context"
	"fmt"
	"slices"

	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// TestWorktreeRootsInBrowser saves a machine override and the console default.
func TestWorktreeRootsInBrowser(t *testing.T) {
	path := chromium(t)
	w := newWorld(t) // its machine, alpha
	machines, err := w.st.ListMachines(t.Context(), false)
	if err != nil || len(machines) != 1 {
		t.Fatalf("machines = %+v, %v", machines, err)
	}
	alpha := machines[0]
	cookie := w.signIn()
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
	alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
	defer cancelAlloc()
	ctx, cancel := chromedp.NewContext(alloc)
	defer cancel()
	read := func(js string) string {
		t.Helper()
		out, err := chromedp.Run(ctx, evaluate[string](js))
		if err != nil {
			t.Fatalf("%s: %v", js, err)
		}
		return out
	}
	waitFor := bindPoll(ctx, t)
	stored := func() string {
		t.Helper()
		m, err := w.st.GetMachine(context.Background(), alpha.ID)
		if err != nil {
			t.Fatal(err)
		}
		if m.WorktreeRoot == nil {
			return "default"
		}
		return *m.WorktreeRoot
	}
	httpOnly := true
	if err := chromedp.Do(ctx, chromedp.EmulateViewport(1280, 900), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
			Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
		return err
	}), chromedp.Navigate(w.base+"/#/machines/"+alpha.ID)); err != nil {
		t.Fatal(err)
	}
	const field = `input[aria-label="Worktree root of alpha"]`
	waitFor(`document.querySelector('` + field + `')`)
	if got := read(`document.querySelector('` + field + `').value`); got != "" {
		t.Fatalf("a machine with no root of its own shows %q", got)
	}

	// One browser action cannot retain a protocol node across a live refresh.
	setRoot := func(value string) {
		t.Helper()
		script := fmt.Sprintf(`(() => {
 document.querySelectorAll('.toast').forEach(e => e.remove());
 const input = document.querySelector('input[aria-label="Worktree root of alpha"]');
 input.focus(); input.value = %q; input.dispatchEvent(new Event('input', {bubbles:true}));
 input.parentNode.querySelector('button').click();
 })()`, value)
		if err := chromedp.Do(ctx, evaluate[chromedp.Void](script)); err != nil {
			t.Fatal(err)
		}
	}
	setRoot("/srv/trees")
	waitFor(`document.querySelector('input[aria-label="Worktree root of alpha"]').value === '/srv/trees'`)
	waitFor(`Array.from(document.querySelectorAll('.toast')).some(e => /Worktree root saved/.test(e.textContent))`)
	if got := stored(); got != "/srv/trees" {
		t.Fatalf("stored root = %q", got)
	}
	setRoot("")
	waitFor(`document.querySelector('input[aria-label="Worktree root of alpha"]').value === ''`)
	// The API response and rendering signal that the save completed.
	waitFor(`Array.from(document.querySelectorAll('.toast')).some(e => /Worktree root saved/.test(e.textContent))`)
	if got := stored(); got != "default" {
		t.Fatalf("reset root = %q", got)
	}
	if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/settings"), chromedp.WaitVisible(chromedp.CSS(`input[aria-label="Default worktree root"]`))); err != nil {
		t.Fatal(err)
	}
	if err := chromedp.Do(ctx, evaluate[chromedp.Void](`(() => { const field = document.querySelector('input[aria-label="Default worktree root"]'); field.focus(); field.value = "~/trees"; field.dispatchEvent(new Event("input", {bubbles:true})); document.querySelector('.settings-form button.btn.primary').click(); })()`)); err != nil {
		t.Fatal(err)
	}
	waitFor(`Array.from(document.querySelectorAll('.toast')).some(e => /Settings saved/.test(e.textContent))`)
	settings, err := w.st.GetSettings(t.Context())
	if err != nil || settings.DefaultWorktreeRoot != "~/trees" {
		t.Fatalf("default root = %q, %v", settings.DefaultWorktreeRoot, err)
	}

	// A cleared field resets the default, once the page shows the saved one with its Reset link.
	const defaultField = `document.querySelector('input[aria-label="Default worktree root"]')`
	waitFor(defaultField + `.value === '~/trees' && !!` + defaultField + `.closest('.setting').querySelector('a.reset')`)
	if err := chromedp.Do(ctx, evaluate[chromedp.Void](`(() => { document.querySelectorAll('.toast').forEach(e => e.remove()); const field = `+defaultField+`; field.focus(); field.value = ""; field.dispatchEvent(new Event("input", {bubbles:true})); document.querySelector('.settings-form button.btn.primary').click(); })()`)); err != nil {
		t.Fatal(err)
	}
	waitFor(`Array.from(document.querySelectorAll('.toast')).some(e => /Settings saved/.test(e.textContent))`)
	settings, set, err := w.st.SettingsState(t.Context())
	if err != nil || settings.DefaultWorktreeRoot != "~/development/.worktrees" || slices.Contains(set, "default_worktree_root") {
		t.Fatalf("default root after clearing the field = %q (set %v), %v", settings.DefaultWorktreeRoot, set, err)
	}
	waitFor(defaultField + `.value === '~/development/.worktrees'`)
}
