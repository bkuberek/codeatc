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

func TestUsageDisplayZoneChangesAfterCountingAndLabelsLegacyDays(t *testing.T) {
	path := chromium(t)
	w := newMetricsWorld(t)
	w.machineNamed("alpha")
	machines, err := w.st.ListMachines(t.Context(), false)
	if err != nil || len(machines) != 1 {
		t.Fatalf("machines: %v", err)
	}
	machine := machines[0]
	loc, _ := time.LoadLocation("Europe/Paris")
	now := time.Now()
	start := time.UnixMilli(store.DayStart(now.AddDate(0, 0, -2), "Europe/Paris")).In(loc)
	cutover := start.AddDate(0, 0, 1).UnixMilli()
	if err := w.st.RawExec(t.Context(), `INSERT INTO usage_legacy_day(day,time_zone,from_ms,to_ms) VALUES($1::date,'Europe/Paris',$2,$3)`, start.Format(time.DateOnly), start.UnixMilli(), cutover); err != nil {
		t.Fatal(err)
	}
	if err := w.st.RawExec(t.Context(), `INSERT INTO usage_slot_cutover(id,time_zone,cutover_at,legacy_days,rolled_at) VALUES(1,'Europe/Paris',$1,1,$2)`, cutover, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := w.st.UpsertUsageDaily(t.Context(), store.UsageDaily{MachineID: machine.ID, Provider: "claude", Model: "example", Day: start.Format(time.DateOnly), Source: store.SourceRollup, InputTokens: 40}); err != nil {
		t.Fatal(err)
	}
	if err := w.st.AddUsageMinute(t.Context(), store.UsageMinute{MachineID: machine.ID, Provider: "claude", Model: "example", MinuteAt: now.Truncate(time.Minute).UnixMilli(), InputTokens: 60}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.RollupUsageDaily(t.Context()); err != nil {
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
	if err := chromedp.Do(ctx, chromedp.EmulateViewport(1440, 1000), chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
		_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
		return err
	}), chromedp.Navigate(w.base+"/#/settings"), chromedp.WaitVisible(chromedp.CSS(`input[data-focus-key="zone"]`))); err != nil {
		t.Fatal(err)
	}
	wait := bindPoll(ctx, t)
	eval := func(js string) {
		t.Helper()
		if _, err := chromedp.Run(ctx, evaluate[any](js)); err != nil {
			t.Fatal(err)
		}
	}
	wait(`document.querySelector('.settings-form').textContent.includes('change it freely')`)
	for _, zone := range []string{"Asia/Kathmandu", "UTC"} {
		eval(`window.u2ZoneInput=document.querySelector('input[data-focus-key="zone"]');window.u2ZoneInput.value='` + zone + `'; document.querySelector('.settings-form button.primary').click()`)
		wait(`document.querySelector('input[data-focus-key="zone"]').value==='` + zone + `' && document.querySelector('input[data-focus-key="zone"]') !== window.u2ZoneInput`)
		settings, err := w.st.GetSettings(t.Context())
		if err != nil || settings.TimeZone != zone {
			t.Fatalf("stored zone = %s, %v", settings.TimeZone, err)
		}
	}
	shot := func(name string) {
		t.Helper()
		dir := os.Getenv(EnvShots)
		if dir == "" {
			return
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		wait(`document.fonts.status==='loaded'`)
		png, err := chromedp.Run(ctx, chromedp.FullScreenshot(90))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "usage-utc-"+name+".png"), png, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	shot("settings")
	eval(`localStorage.setItem('lab-usage',JSON.stringify({tab:'history',range:'30d',provider:'',machine:'',project:'',lane:''}));location.hash='#/usage'`)
	wait(`document.querySelector('.usage-content')?.textContent.includes('Legacy days') && document.querySelector('.usage-content').textContent.includes('Europe/Paris')`)
	shot("legacy-history")
	rows, err := w.st.ListUsageDaily(t.Context(), store.UsageDailyFilter{Source: store.SourceRollup})
	var total int64
	for _, r := range rows {
		total += r.InputTokens
	}
	if err != nil || total != 100 || len(rows) != 2 {
		t.Fatalf("zone change altered history: %+v, %v", rows, err)
	}
}
