//go:build browser

package browser

import (
	"context"
	"fmt"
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

	"github.com/bkuberek/codeatc/internal/store"
)

// subscriptionEmail is long on purpose: it has to wrap, never clip or scroll the page sideways.
const subscriptionEmail = "alice.example.subscriptions@example.com"

// TestUsageSubscriptionsAndNamingInABrowser drives the Usage page's subscriptions at a desk's and a phone's size in
// both themes (metrics.md, "Subscription names"): a detected subscription shows its account's email in the totals and
// on the limit card, a subscription without one its generated name, and a rename gives the owner's name with the
// email beside it until Use the email takes the name back. The page never scrolls sideways. With ATC_BROWSER_SHOTS
// set it keeps a screenshot of each step.
func TestUsageSubscriptionsAndNamingInABrowser(t *testing.T) {
	path := chromium(t)
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 1000}, {"phone", 390, 844}} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size.name+"-"+scheme, func(t *testing.T) {
				// The stats world's thirty days of usage are not needed: the test stores what it reads.
				w := newMetricsWorld(t)
				w.machineNamed("alpha")
				w.machineNamed("beta")
				machines, err := w.st.ListMachines(t.Context(), false)
				if err != nil {
					t.Fatal(err)
				}
				var firstID string
				now := time.Now().UnixMilli()
				minute := now / 60000 * 60000
				for i, m := range machines {
					key := strings.Repeat("ab", 32)
					if i > 0 {
						key = strings.Repeat("cd", 32)
					}
					email := ""
					if i == 0 {
						email = subscriptionEmail
					}
					if err := w.st.DetectSubscription(t.Context(), m.ID, "codex", key, "pro", email); err != nil {
						t.Fatal(err)
					}
					id, err := w.st.ResolveSubscription(t.Context(), m.ID, "codex", key, "pro")
					if err != nil {
						t.Fatal(err)
					}
					if firstID == "" {
						firstID = *id
					}
					lane, _, err := w.st.DiscoverSession(t.Context(), store.Discovered{MachineID: m.ID, Provider: "codex", ProviderSessionID: fmt.Sprintf("subscription-session-%d", i), State: store.StateIdle, StateSource: store.StateSourceRegistry, CWD: "/home/user/development/example/repo", Title: "Subscription usage"})
					if err != nil {
						t.Fatal(err)
					}
					estimate := float64(i+1) * 1.25
					if err := w.st.AddUsageMinute(t.Context(), store.UsageMinute{LaneID: &lane.LaneID, CostUSD: &estimate, MachineID: m.ID, Provider: "codex", MinuteAt: minute, InputTokens: 100000 * int64(i+1), SubscriptionID: id}); err != nil {
						t.Fatal(err)
					}
					reset := now + 3600000
					if _, err := w.st.RecordProviderWindow(t.Context(), store.ProviderWindow{MachineID: m.ID, Provider: "codex", WindowName: "weekly", ObservedAt: now, UsedPct: float64(20 + i*10), ResetsAt: &reset, Source: store.SourceCodexTokenCount, SubscriptionID: id}); err != nil {
						t.Fatal(err)
					}
				}
				cookie := w.signIn()
				opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
				alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
				defer cancelAlloc()
				browser, cancelBrowser := chromedp.NewContext(alloc)
				defer cancelBrowser()
				ctx, cancel := context.WithTimeout(browser, 90*time.Second)
				defer cancel()
				httpOnly := true
				if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
					if _, err := cdp.Call(ctx, target, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{
						{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}}); err != nil {
						return err
					}
					_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
					return err
				}), chromedp.Navigate(w.base+"/#/usage")); err != nil {
					t.Fatal(err)
				}
				wait := func(js string) {
					t.Helper()
					pollCtx, stop := context.WithTimeout(ctx, 30*time.Second)
					defer stop()
					if err := chromedp.Do(pollCtx, chromedp.Poll[chromedp.Void](js)); err != nil {
						t.Fatalf("waiting for %s: %v", js, err)
					}
				}
				eval := func(js string) {
					t.Helper()
					if err := chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
						_, err := chromedp.Evaluate[any](js)(ctx, target)
						return err
					})); err != nil {
						t.Fatal(err)
					}
				}
				read := func(js string) string {
					t.Helper()
					out, err := chromedp.Run(ctx, chromedp.Evaluate[string](js))
					if err != nil {
						t.Fatalf("%s: %v", js, err)
					}
					return out
				}
				// fits fails the test when the page scrolls sideways, whether or not screenshots are kept. It waits for the
				// layout to settle, and names the widest element when it does not.
				fits := func(step string) {
					t.Helper()
					const check = `String(document.documentElement.scrollWidth <= window.innerWidth)`
					deadline := time.Now().Add(10 * time.Second)
					for read(check) != "true" {
						if time.Now().After(deadline) {
							t.Fatalf("%s: the page scrolls sideways: %s", step, read(`(() => { var wide = [...document.querySelectorAll('body *')].filter(e => e.getBoundingClientRect().right > window.innerWidth + 1).slice(0, 3).map(e => e.tagName + '.' + e.className); return document.documentElement.scrollWidth + ' > ' + window.innerWidth + ' ' + wide.join(' ') })()`))
						}
						time.Sleep(50 * time.Millisecond)
					}
				}
				shot := func(step string) {
					t.Helper()
					fits(step)
					dir := os.Getenv(EnvShots)
					if dir == "" {
						return
					}
					if err := os.MkdirAll(dir, 0755); err != nil {
						t.Fatal(err)
					}
					wait(`document.fonts.status==='loaded'`)
					png, err := chromedp.Run(ctx, chromedp.FullScreenshot(90))
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, "u1-"+step+"-"+size.name+"-"+scheme+".png"), png, 0644); err != nil {
						t.Fatal(err)
					}
				}
				// The detected email names the subscription in the totals and on the limit card, which is read as rendered:
				// a capitalized "Alice" would fail. The subscription without an email keeps its generated name.
				wait(`document.querySelectorAll('.subscription-chart').length===3 && document.querySelector('.subscription-segment') && [...document.querySelectorAll('.subscription-legend')].some(e => e.innerText.includes(` + fmt.Sprintf("%q", subscriptionEmail) + `))`)
				wait(`[...document.querySelectorAll('.limit-name')].some(e => e.innerText.includes(` + fmt.Sprintf("%q", subscriptionEmail) + `))`)
				if got := read(`[...document.querySelectorAll('.limit-name')].map(e => e.innerText).join('|')`); !strings.Contains(got, " · "+subscriptionEmail+" · ") ||
					!strings.Contains(got, "Codex subscription 2") {
					t.Errorf("limit cards = %q", got)
				}
				if got := read(`[...document.querySelectorAll('.subscription-legend')].map(e => e.innerText).join('|')`); !strings.Contains(got, subscriptionEmail) ||
					!strings.Contains(got, "Codex subscription 2") || strings.Contains(got, "Codex subscription 1") {
					t.Errorf("totals legend = %q", got)
				}
				shot("usage")
				eval(`Array.from(document.querySelectorAll('.usage-tabs button')).find(b=>b.textContent==='Subscriptions').click()`)
				wait(`document.querySelectorAll('.subscription-editor').length===2 && document.querySelectorAll('.subscription-form').length>=4`)
				heading := fmt.Sprintf(`document.querySelector('[data-subscription-id=%q] h3')`, firstID)
				// A detected subscription is shown by its email, with no owner's name to clear and no second line.
				if got := read(heading + `.textContent`); !strings.HasPrefix(got, subscriptionEmail) {
					t.Errorf("the heading = %q", got)
				}
				if got := read(`String(document.querySelectorAll('.subscription-email, .subscription-reset').length)`); got != "0" {
					t.Errorf("a detected subscription shows %s email notes and reset actions", got)
				}
				shot("naming")
				eval(fmt.Sprintf(`(()=>{var f=document.querySelector('[data-subscription-id=%q] form');f.querySelector('input').value='Personal <subscription>';f.requestSubmit()})()`, firstID))
				// The owner's name wins, and the email is said under it.
				named := `(` + heading + `?.textContent || '').includes('Personal <subscription>') && !document.querySelector('.subscription-editor subscription')`
				wait(named + ` && document.querySelector('.subscription-email')`)
				if got := read(`document.querySelector('.subscription-email').textContent`); got != "Signed in as "+subscriptionEmail {
					t.Errorf("the email note = %q", got)
				}
				fits("renamed")
				if err := chromedp.Do(ctx, chromedp.Reload()); err != nil {
					t.Fatal(err)
				}
				wait(`(` + heading + `?.textContent || '').includes('Personal <subscription>') && document.querySelector('.subscription-email')`)
				shot("renamed")
				// Use the email gives the subscription back to detection: its heading shows the email again.
				resetButton := fmt.Sprintf(`[data-subscription-id=%q] .subscription-reset button`, firstID)
				if got := read(`document.querySelector(` + fmt.Sprintf("%q", resetButton) + `)?.textContent || 'none'`); got != "Use the email" {
					t.Errorf("the reset action = %q", got)
				}
				if err := chromedp.Do(ctx, chromedp.Click(resetButton)); err != nil {
					t.Fatal(err)
				}
				wait(`(` + heading + `?.textContent || '').startsWith(` + fmt.Sprintf("%q", subscriptionEmail) + `) && !document.querySelector('.subscription-email, .subscription-reset')`)
				if subs, err := w.st.ListSubscriptions(t.Context()); err != nil || len(subs) != 2 {
					t.Fatalf("subscriptions = %+v, %v", subs, err)
				} else {
					for _, sub := range subs {
						if sub.ID == firstID && (sub.OwnerNamed || sub.Name != subscriptionEmail) {
							t.Fatalf("the reset left %+v", sub)
						}
					}
				}
				shot("reset")
				eval(fmt.Sprintf(`(()=>{var f=document.querySelector('[data-subscription-id=%q] form');f.querySelector('input').value='Personal <subscription>';f.requestSubmit()})()`, firstID))
				wait(named + ` && document.querySelector('.subscription-email')`)
				// Move the other subscription into the named one, including its history.
				eval(fmt.Sprintf(`(()=>{var c=Array.from(document.querySelectorAll('.subscription-editor')).find(c=>c.dataset.subscriptionId!==%q);var f=c.querySelectorAll('form')[1];f.querySelector('select').value=%q;f.requestSubmit()})()`, firstID, firstID))
				wait(`document.querySelectorAll('.subscription-editor').length===1`)
				subs, err := w.st.ListSubscriptions(t.Context())
				if err != nil || len(subs) != 1 || subs[0].Name != "Personal <subscription>" {
					t.Fatal("rename/merge did not persist", err)
				}
				eval(`Array.from(document.querySelectorAll('.usage-tabs button')).find(b=>b.textContent==='Subscription windows').click()`)
				wait(`document.querySelectorAll('.limit').length===1 && document.querySelector('.chart canvas, .chart .uplot')`)
				if got := read(`document.querySelector('.limit-name').innerText`); !strings.Contains(got, "Personal <subscription>") {
					t.Errorf("the limit card = %q", got)
				}
				shot("windows")
				eval(`Array.from(document.querySelectorAll('.usage-tabs button')).find(b=>b.textContent==='Subscriptions').click()`)
				wait(`document.querySelectorAll('.subscription-editor').length===1`)
				eval(`(()=>{var f=Array.from(document.querySelectorAll('.subscription-form')).find(f=>f.querySelector('h3')?.textContent==='Create a subscription');f.querySelector('select').value='codex';f.querySelector('input').value='Team subscription';f.requestSubmit()})()`)
				wait(`document.querySelectorAll('.subscription-editor').length===2 && document.body.textContent.includes('Team subscription')`)
				subs, err = w.st.ListSubscriptions(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				splitID := ""
				for _, s := range subs {
					if s.Name == "Team subscription" {
						splitID = s.ID
					}
				}
				eval(fmt.Sprintf(`(()=>{var f=Array.from(document.querySelectorAll('.subscription-form')).find(f=>f.querySelector('h3')?.textContent==='Assign a machine');var picks=f.querySelectorAll('select');picks[1].value='codex';picks[1].dispatchEvent(new Event('change'));picks[2].value=%q;f.requestSubmit()})()`, splitID))
				wait(`Array.from(document.querySelectorAll('.subscription-editor h3')).some(h=>h.textContent.includes('Team subscription')&&h.textContent.includes('(manual)'))`)
				assignments, err := w.st.MachineSubscriptions(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, a := range assignments {
					if a.Manual && a.SubscriptionID != nil && *a.SubscriptionID == splitID {
						found = true
					}
				}
				if !found {
					t.Fatal("manual split did not persist")
				}
				eval(`(()=>{var f=Array.from(document.querySelectorAll('.subscription-form')).find(f=>f.querySelector('h3')?.textContent==='Assign a machine');var picks=f.querySelectorAll('select');picks[1].value='codex';picks[1].dispatchEvent(new Event('change'));picks[2].value='';f.requestSubmit()})()`)
				wait(`!Array.from(document.querySelectorAll('.subscription-editor h3')).some(h=>h.textContent.includes('(manual)'))`)
				fits("assigned")
			})
		}
	}
}
