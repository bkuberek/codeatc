//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/console/logins"
	"github.com/bkuberek/codeatc/internal/store"
)

// TestTheBudgetGuardInABrowser turns a project's budget guard on in Settings and sees what it shows (coordinators.md,
// "Budget guard"): the group's settings behind its switch, the pace mark on the Usage page's and the Subscriptions
// panel's window bars, and the window it flags in the radar's Needs attention.
func TestTheBudgetGuardInABrowser(t *testing.T) {
	path := chromium(t)
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 1000}, {"phone", 390, 844}} {
		t.Run(size.name, func(t *testing.T) {
			w := newWorkWorld(t)
			w.seed(t.TempDir())
			cookie := w.signIn()
			// A weekly window at 75% a day before its reset: past soft, for a project whose guard is on.
			reset := time.Now().Add(24 * time.Hour).UnixMilli()
			minutes := 10080
			if stored, err := w.st.RecordProviderWindow(t.Context(), store.ProviderWindow{MachineID: w.machine.ID, Provider: store.ProviderClaude,
				WindowName: "weekly", UsedPct: 75, ObservedAt: time.Now().UnixMilli(), ResetsAt: &reset, WindowMinutes: &minutes,
				Source: store.SourceStatusline}); err != nil || !stored {
				t.Fatalf("reading stored %t: %v", stored, err)
			}
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
			alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer stopAlloc()
			browser, stopBrowser := chromedp.NewContext(alloc)
			defer stopBrowser()
			ctx, cancel := context.WithTimeout(browser, 60*time.Second)
			defer cancel()
			httpOnly := true
			if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
				_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			}), chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/settings?section=economy")); err != nil {
				t.Fatal(err)
			}
			eval := func(js string) {
				t.Helper()
				if _, err := chromedp.Run(ctx, evaluate[any](js)); err != nil {
					t.Fatal(err)
				}
			}
			wait := bindPoll(ctx, t)
			// shoot keeps a screenshot of the viewport, or of the whole page when full is set.
			shoot := func(name string, full bool) {
				t.Helper()
				dir := os.Getenv(EnvShots)
				if dir == "" {
					return
				}
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
				var shot []byte
				var err error
				if !full {
					shot, err = chromedp.Run(ctx, chromedp.CaptureScreenshot())
				} else {
					// The settings page positions itself on its section, so the whole page is kept.
					shot, err = chromedp.Run(ctx, chromedp.FullScreenshot(90))
				}
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "e4-"+size.name+"-"+name+".png"), shot, 0o644); err != nil {
					t.Fatal(err)
				}
			}

			// Off by default: the switch is unchecked and the settings behind it are hidden, each with its default.
			wait(`!!document.querySelector('#economy-budget-guard') && !document.querySelector('#economy-budget-guard').checked && document.querySelector('[data-guard-settings]').hidden`)
			wait(`document.querySelector('#economy-soft').value==='70' && document.querySelector('#economy-hard').value==='90' && document.querySelector('#economy-pace').checked && document.querySelector('#economy-pace-margin').value==='10' && document.querySelector('#economy-headroom').checked && document.querySelector('#economy-spend-cap').value==='' && document.querySelectorAll('[data-budget-guard] .economy-default').length===7`)
			// Turn it on, set soft to 60 and a cap of $12.50: one PATCH of the keys that changed.
			eval(`var on=document.querySelector('#economy-budget-guard');on.checked=true;on.dispatchEvent(new Event('change',{bubbles:true}));''`)
			wait(`!document.querySelector('[data-guard-settings]').hidden && !document.querySelector('.settings-save').classList.contains('hidden')`)
			eval(`var soft=document.querySelector('#economy-soft');soft.value='60';soft.dispatchEvent(new Event('input',{bubbles:true}));var cap=document.querySelector('#economy-spend-cap');cap.value='12.5';cap.dispatchEvent(new Event('input',{bubbles:true}));''`)
			wait(`(() => { const g = document.querySelector('[data-budget-guard]'); g.scrollIntoView({block:'center',behavior:'instant'}); const r = g.getBoundingClientRect(); return r.top < innerHeight && r.bottom > 0 && document.documentElement.scrollWidth <= innerWidth; })()`)
			shoot("settings", true)
			eval(`__browserClick(document.querySelector('.settings-save button[type="submit"]'))`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && document.querySelector('#economy-budget-guard').checked && document.querySelector('#economy-soft').value==='60' && document.querySelector('#economy-spend-cap').value==='12.5'`)
			saved, err := w.st.GetProject(t.Context(), w.project.ID)
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]json.RawMessage
			if err := json.Unmarshal(saved.Economy, &doc); err != nil {
				t.Fatal(err)
			}
			if g := saved.EconomySettings().BudgetGuard; !g.Enabled || g.SoftPct != 60 || g.HardPct != 90 || g.DailySpendCapUSD == nil || *g.DailySpendCapUSD != 12.5 || len(doc) != 3 {
				t.Fatalf("the guard did not persist, or the save sent keys that did not change: %s", saved.Economy)
			}

			// The Usage page's window card gains the pace mark and the pace after the reading.
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/usage")); err != nil {
				t.Fatal(err)
			}
			wait(`(() => { const m = document.querySelector('.limit .limit-pace'); if (!m) return false; const card = m.closest('.limit'); return /Pace 86%, 11 points behind/.test(card.textContent) && m.getBoundingClientRect().width > 0; })()`)
			eval(`document.querySelector('.limit .limit-pace').closest('.limit').scrollIntoView({block:'center',behavior:'instant'});''`)
			shoot("usage", false)

			// The radar's Needs attention lists the window past soft, linked to Usage.
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/")); err != nil {
				t.Fatal(err)
			}
			wait(`!!document.querySelector('.seg-btn[data-view="radar"]')`)
			eval(`__browserClick(document.querySelector('.seg-btn[data-view="radar"]'))`)
			wait(`(() => { const row = document.querySelector('.radar-attention-owner[data-owner="guard:alpha:claude:weekly"]'); return !!row && /Claude weekly window on alpha is past the soft threshold at 75%/.test(row.textContent); })()`)
			eval(`document.querySelector('.radar-attention-owner[data-owner="guard:alpha:claude:weekly"]').scrollIntoView({block:'center',behavior:'instant'});''`)
			// What shows, not only the text: the sentence wraps rather than being cut, so a phone shows the level and the
			// use, and the row stays inside the viewport.
			wait(`(() => { const row = document.querySelector('.radar-attention-owner[data-owner="guard:alpha:claude:weekly"]'); const name = row.querySelector('.radar-attention-name');
				const r = row.getBoundingClientRect(), n = name.getBoundingClientRect();
				return name.scrollWidth <= name.clientWidth && name.scrollHeight <= name.clientHeight + 1 && n.right <= r.right && r.left >= 0 && r.right <= innerWidth; })()`)
			shoot("radar", false)
		})
	}
}

// TestTheSubscriptionsPanelShowsThePace draws each window's pace on a machine's Subscriptions panel while a project's
// budget guard is on (coordinators.md, "Budget guard"; console-api.md, "Subscriptions in the UI").
func TestTheSubscriptionsPanelShowsThePace(t *testing.T) {
	path := chromium(t)
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 1000}, {"phone", 390, 844}} {
		t.Run(size.name, func(t *testing.T) {
			w := newWorld(t, logins.New())
			cookie := w.signIn()
			alpha, err := w.st.GetLiveMachineByName(t.Context(), "alpha")
			if err != nil {
				t.Fatal(err)
			}
			w.seedAccounts(alpha) // Codex at 34% of five hours and 86% of the week, both resetting in two hours
			if _, err := w.st.CreateProject(t.Context(), store.NewProject{Slug: "example", Name: "Example", AllowedMachineIDs: []string{alpha.ID},
				Economy: json.RawMessage(`{"budget_guard": true}`)}, "owner"); err != nil {
				t.Fatal(err)
			}
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
			alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer stopAlloc()
			browser, stopBrowser := chromedp.NewContext(alloc)
			defer stopBrowser()
			ctx, cancel := context.WithTimeout(browser, 45*time.Second)
			defer cancel()
			httpOnly := true
			if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
				_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			}), chromedp.Navigate(w.base+"/#/machines/"+alpha.ID)); err != nil {
				t.Fatal(err)
			}
			wait := bindPoll(ctx, t)
			wait(`(() => { const marks = [...document.querySelectorAll('.account-card[data-provider="codex"] .account-windows .meter-pace')]; if (marks.length !== 2) return false;
				const lines = marks.map(m => m.closest('li').textContent);
				return /Five hours 34% .*Pace 60%, 26 points behind/.test(lines[0]) && /Weekly 86% .*Pace 99%, 13 points behind/.test(lines[1]) && marks.every(m => m.getBoundingClientRect().height > 0); })()`)
			if dir := os.Getenv(EnvShots); dir != "" {
				if _, err := chromedp.Run(ctx, evaluate[any](`document.querySelector('.account-card[data-provider="codex"]').scrollIntoView({block:'center',behavior:'instant'});''`)); err != nil {
					t.Fatal(err)
				}
				wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
				shot, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "e4-"+size.name+"-subscriptions.png"), shot, 0o644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
