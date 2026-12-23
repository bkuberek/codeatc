//go:build browser

package browser

import (
	"context"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// TestAMachinesPageEditsItsWorkerCap proves that a machine's page sets and clears its worker cap in place
// (console-api.md, the Settings page's paragraph): Enter saves a number, and an empty field goes back to the default.
func TestAMachinesPageEditsItsWorkerCap(t *testing.T) {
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
		out, err := chromedp.Run(ctx, chromedp.Evaluate[string](js))
		if err != nil {
			t.Fatalf("%s: %v", js, err)
		}
		return out
	}
	waitFor := func(js string) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for read(`String(Boolean(`+js+`))`) != "true" {
			if time.Now().After(deadline) {
				t.Fatalf("waiting for %s", js)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	stored := func() string {
		t.Helper()
		m, err := w.st.GetMachine(context.Background(), alpha.ID)
		if err != nil {
			t.Fatal(err)
		}
		if m.WorkerCap == nil {
			return "default"
		}
		return strconv.Itoa(*m.WorkerCap)
	}
	httpOnly := true
	if err := chromedp.Do(ctx, chromedp.EmulateViewport(1280, 900), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
			Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
		return err
	}), chromedp.Navigate(w.base+"/#/machines/"+alpha.ID)); err != nil {
		t.Fatal(err)
	}
	const field = `input[aria-label="Worker cap of alpha"]`
	waitFor(`document.querySelector('` + field + `')`)
	if got := read(`document.querySelector('` + field + `').value`); got != "" {
		t.Fatalf("a machine with no cap of its own shows %q", got)
	}

	// A number and Enter save it.
	if err := chromedp.Do(ctx, chromedp.SendKeys(field, "3"), chromedp.KeyEvent(kb.Enter)); err != nil {
		t.Fatal(err)
	}
	waitFor(`document.querySelector('` + field + `') && document.querySelector('` + field + `').value === '3' && /effective 3/.test(document.querySelector('` + field + `').parentNode.textContent)`)
	if got := stored(); got != "3" {
		t.Errorf("stored cap = %s, want 3", got)
	}

	// An empty field and Save go back to the default.
	if err := chromedp.Do(ctx, chromedp.Clear(field), chromedp.Click(`.facts .btn-row button`)); err != nil {
		t.Fatal(err)
	}
	waitFor(`document.querySelector('` + field + `') && document.querySelector('` + field + `').value === '' && /the default/.test(document.querySelector('` + field + `').parentNode.textContent)`)
	if got := stored(); got != "default" {
		t.Errorf("stored cap = %s, want the default", got)
	}
}
