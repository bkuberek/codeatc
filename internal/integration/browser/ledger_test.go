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

// TestTheUsagePerTaskTabShowsTheLedger seeds a project with a delivered item (two attempts and a review), its
// coordinator's counters and messages, and opens the Usage page's Per task tab at a desk's and a phone's size
// (metrics.md, "Spend per task").
func TestTheUsagePerTaskTabShowsTheLedger(t *testing.T) {
	path := chromium(t)
	w := newMetricsWorld(t)
	alpha := w.machineNamed("alpha")
	p, err := w.st.CreateProject(t.Context(), store.NewProject{Slug: "example", Name: "Example",
		Repositories: []store.NewRepository{{Slug: "example", RepoURL: "git@github.com:example/repo.git"}}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := w.st.RawExec(t.Context(), sql, args...); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
	now := time.Now()
	hour := time.Hour.Milliseconds()
	at := func(hours int64) int64 { return now.UnixMilli() - hours*hour }
	session := func(lane, handle, role, state, issue, spec, work string, started, ended int64) {
		t.Helper()
		var issueArg, workArg, endedArg, workAt, reason any
		if issue != "" {
			issueArg = issue
		}
		if work != "" {
			workArg, workAt = work, ended-1000
		}
		if ended != 0 {
			endedArg, reason = ended, "stopped"
		}
		exec(`INSERT INTO sessions (lane_id, handle, handle_set_at, machine_id, project_id, provider, kind, role, state,
  state_at, generation, issue_ref, launch_spec, work_state, work_at, started_at, ended_at, end_reason, model, effort,
  created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, 'claude', 'managed', $6, $7, $3, 1, $8, $9::jsonb, $10, $11, $3, $12, $13,
  'claude-opus-5-5', 'high', $3, $3)`, lane, handle, started, alpha.ID, p.ID, role, state, issueArg, spec, workArg, workAt, endedArg, reason)
	}
	usage := func(lane string, taken, tokens int64, cost float64) {
		t.Helper()
		exec(`INSERT INTO session_usage (lane_id, generation, taken_at, provider, machine_id, project_id, model,
  input_tokens, cost_usd, source) VALUES ($1, 1, $2, 'claude', $3, $4, 'claude-opus-5-5', $5, $6, 'transcript')`,
			lane, taken, alpha.ID, p.ID, tokens, cost)
	}
	session("COORD", "example-coordinator-1", "coordinator", "idle", "", `{}`, "", at(300), 0)
	session("W1", "example-worker-1", "worker", "ended", "bd-1", `{}`, "blocked", at(30), at(29))
	session("W2", "example-worker-2", "worker", "ended", "bd-1", `{}`, "in_review", at(20), at(18))
	session("REV", "example-reviewer-1", "reviewer", "ended", "", `{"for_lane": "W2"}`, "", at(17), at(16))
	session("W3", "example-worker-3", "worker", "working", "bd-2", `{}`, "", at(2), 0)
	usage("W1", at(29), 1_200_000, 1.25)
	usage("W2", at(18), 2_400_000, 2.5)
	usage("REV", at(16), 600_000, 0.75)
	usage("COORD", at(200), 9_000_000, 9) // before the 7 days: the range takes 12 - 9
	usage("COORD", at(1), 12_000_000, 12)
	for i, m := range []struct{ from, fromID, kind, state, notice string }{
		{"owner", "owner", "instruction", "admitted", ""},
		{"session", "W2", "answer", "replied", ""},
		{"session", "W2", "notice", "admitted", ""},
		{"system", "console", "notice", "admitted", ""},
	} {
		exec(`INSERT INTO messages (id, address, to_lane_id, to_generation, thread_id, from_kind, from_id, sender_seq,
  kind, body, created_at, stale_at, expires_at, state, updated_at, notice_kind)
VALUES ($1, 'lane:COORD', 'COORD', 1, $1, $2, $3, $4, $5, 'a message', $6, $6, $6, $7, $6, $8)`,
			"msg-"+string(rune('1'+i)), m.from, m.fromID, i+1, m.kind, at(19), m.state, m.notice)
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
	}), chromedp.Navigate(w.base+"/#/settings")); err != nil {
		t.Fatal(err)
	}
	wait := bindPoll(ctx, t)
	eval := func(js string) {
		t.Helper()
		if _, err := chromedp.Run(ctx, evaluate[any](js)); err != nil {
			t.Fatal(err)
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
		if err := os.WriteFile(filepath.Join(dir, "usage-per-task-"+name+".png"), png, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	wait(`document.readyState==='complete'`)
	eval(`localStorage.setItem('lab-usage',JSON.stringify({tab:'tasks',range:'7d',provider:'',machine:'',project:'',lane:''}));location.hash='#/usage'`)
	content := `(document.querySelector('.usage-content')?.textContent||'')`
	wait(content + `.includes('bd-1') && ` + content + `.includes('Window points per dollar') && ` + content + `.includes('example-coordinator-1')`)
	for _, want := range []string{
		"delivered (in_review)", "2 attempts · 1 review · 1 same-tier retry", "open", "1 attempt · 0 reviews",
		"$7.50", "$3.00", "40%", "API-equivalent (estimate)", "No subscription window has two readings",
	} {
		wait(content + `.includes(` + jsString(want) + `)`)
	}
	// The Per task tab is the active one, among the page's tabs.
	wait(`[...document.querySelectorAll('.usage-tabs .tab.active')].map(b=>b.textContent).join()==='Per task'`)
	// The ledger reads every provider and machine, so the tab shows only the filters it applies.
	filterLabels := `[...document.querySelectorAll('.usage-filters .filter > span')].map(s=>s.textContent).join()`
	wait(filterLabels + `==='Range,Project'`)
	shot("desk")
	if err := chromedp.Do(ctx, chromedp.EmulateViewport(390, 844, chromedp.EmulateMobile)); err != nil {
		t.Fatal(err)
	}
	wait(`document.documentElement.clientWidth<=390`)
	shot("phone")
}
