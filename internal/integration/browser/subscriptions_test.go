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
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestUsageSubscriptionsAndNamingInABrowser(t *testing.T) {
	path := chromium(t)
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 1000}, {"phone", 390, 844}} {
		t.Run(size.name, func(t *testing.T) {
			w := newStatsWorld(t)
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
				if err := w.st.DetectSubscription(t.Context(), m.ID, "codex", key, "pro"); err != nil {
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
				_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			}), chromedp.Navigate(w.base+"/#/usage")); err != nil {
				t.Fatal(err)
			}
			wait := func(js string) {
				t.Helper()
				if err := chromedp.Do(ctx, chromedp.Poll[chromedp.Void](js)); err != nil {
					t.Fatal(err)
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
			shot := func(name string) {
				t.Helper()
				dir := os.Getenv(EnvShots)
				if dir == "" {
					return
				}
				if err := os.MkdirAll(dir, 0755); err != nil {
					t.Fatal(err)
				}
				wait(`document.fonts.status==='loaded' && document.documentElement.scrollWidth<=innerWidth`)
				png, err := chromedp.Run(ctx, chromedp.FullScreenshot(90))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "u1-"+name+"-"+size.name+".png"), png, 0644); err != nil {
					t.Fatal(err)
				}
			}
			wait(`document.querySelectorAll('.subscription-chart').length===3 && document.querySelector('.subscription-segment') && document.body.textContent.includes('Codex subscription 1')`)
			shot("usage")
			eval(`Array.from(document.querySelectorAll('.usage-tabs button')).find(b=>b.textContent==='Subscriptions').click()`)
			wait(`document.querySelectorAll('.subscription-editor').length===2 && document.querySelectorAll('.subscription-form').length>=4`)
			shot("naming")
			eval(fmt.Sprintf(`(()=>{var f=document.querySelector('[data-subscription-id=%q] form');f.querySelector('input').value='Personal <subscription>';f.requestSubmit()})()`, firstID))
			wait(`document.querySelector('.subscription-editor h3')?.textContent.includes('Personal <subscription>') && !document.querySelector('.subscription-editor subscription')`)
			if err := chromedp.Do(ctx, chromedp.Reload()); err != nil {
				t.Fatal(err)
			}
			wait(`document.querySelector('.subscription-editor h3')?.textContent.includes('Personal <subscription>')`)
			// Move the other subscription into the named one, including its history.
			eval(fmt.Sprintf(`(()=>{var c=Array.from(document.querySelectorAll('.subscription-editor')).find(c=>c.dataset.subscriptionId!==%q);var f=c.querySelectorAll('form')[1];f.querySelector('select').value=%q;f.requestSubmit()})()`, firstID, firstID))
			wait(`document.querySelectorAll('.subscription-editor').length===1`)
			subs, err := w.st.ListSubscriptions(t.Context())
			if err != nil || len(subs) != 1 || subs[0].Name != "Personal <subscription>" {
				t.Fatal("rename/merge did not persist", err)
			}
			eval(`Array.from(document.querySelectorAll('.usage-tabs button')).find(b=>b.textContent==='Subscription windows').click()`)
			wait(`document.querySelectorAll('.limit').length===1 && document.querySelector('.chart canvas, .chart .uplot')`)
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

		})
	}
}
