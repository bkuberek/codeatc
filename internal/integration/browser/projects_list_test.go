//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/console/work"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// projectCard is a card of the Projects list as the test reads it.
type projectCard struct {
	Name     string   `json:"name"`
	Chip     string   `json:"chip"`
	ChipHref string   `json:"chipHref"`
	Tags     []string `json:"tags"`
	Lead     string   `json:"lead"`
	Count    string   `json:"count"`
	Slots    int      `json:"slots"`
	Work     string   `json:"work"`
	Bars     int      `json:"bars"`
	Days     int      `json:"days"`
	Money    string   `json:"money"`
	Estimate string   `json:"estimate"`
	Paused   bool     `json:"paused"`
	Waits    bool     `json:"waits"`
	Left     float64  `json:"left"`
	Top      float64  `json:"top"`
	Width    float64  `json:"width"`
}

const projectCardsJS = `JSON.stringify([].map.call(document.querySelectorAll('.pl-card'), function (c) {
	var text = function (sel) { var n = c.querySelector(sel); return n ? n.textContent.trim() : ''; };
	var chip = c.querySelector('.pl-chip'), r = c.getBoundingClientRect();
	return { name: text('.pl-card-title strong'), chip: chip ? chip.textContent.trim() : '', chipHref: chip ? chip.getAttribute('href') : '',
		tags: [].map.call(c.querySelectorAll('.pl-tag'), function (t) { return t.textContent.trim(); }), lead: text('.pl-crew-name') + ' · ' + text('.pl-crew-sub'),
		count: text('.pl-crew-count'), slots: c.querySelectorAll('.pl-slot').length, work: text('.pl-work-link'), bars: c.querySelectorAll('.pl-wb').length,
		days: c.querySelectorAll('.pl-spark-col').length, money: text('.pl-money'), estimate: text('.pl-estimate'),
		paused: c.classList.contains('paused'), waits: c.classList.contains('waits'), left: r.left, top: r.top, width: r.width };
}))`

// TestTheProjectsListInABrowser proves the Projects list (console-api.md, "The Projects list") at 1440 by 900 and 390
// by 844 in both schemes: the head's line with what waits, the filters and their counts (kept in the browser), the
// search, a card's chip of what waits with its target, tags, crew, work line and bar, and a week of spend labelled as
// an estimate; a paused manual project with no tracker; three cards to a row on a desk and one on a phone with no
// sideways scroll; and that the show_project_spend setting takes the spend off the cards while the page is open. With
// ATC_BROWSER_SHOTS set it keeps a screenshot of the list.
func TestTheProjectsListInABrowser(t *testing.T) {
	path := chromium(t)
	w := newMetricsWorld(t, work.New())
	w.seedStats(w.url)
	ctx := t.Context()
	p := w.project
	now := w.st.Now().UnixMilli()
	// What waits on the owner: a launch approval and a request at the owner.
	lane := ""
	if err := storetest.Scan(t, w.url, `SELECT lane_id FROM sessions WHERE project_id = $1 LIMIT 1`, []any{p.ID}, &lane); err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, w.url, `INSERT INTO approvals (id, project_id, kind, launch_id, request, state, created_at, expires_at)
		VALUES ($1, $2, 'launch', $1, '{}', 'pending', $3::bigint, $3::bigint + 7200000)`, w.st.NewID(), p.ID, now)
	storetest.Exec(t, w.url, `INSERT INTO owner_requests (id, asker_lane_id, asker_generation, project_id, kind, question, options, state, created_at, expires_at, updated_at)
		VALUES ($1, $2, 1, $3, 'decision', 'Ship it?', '["Yes","No"]', 'at_owner', $4::bigint, $4::bigint + 3600000, $4::bigint)`, w.st.NewID(), lane, p.ID, now)
	// Its tracker's last read.
	if _, _, err := w.st.PutProjectWork(ctx, store.ProjectWork{ProjectID: p.ID, ChangedAt: now,
		Summary: json.RawMessage(`{"counts":{"in_progress":2,"todo":5,"blocked":1,"done":4},"ready":3,"total":12}`)}); err != nil {
		t.Fatal(err)
	}
	// A paused, manual project with no tracker, and a third for the desk's row.
	paused, err := w.st.CreateProject(ctx, store.NewProject{Slug: "example", Name: "Example", Autonomy: store.AutonomyManual, TrackerKind: "none",
		Repositories: []store.NewRepository{{Slug: "repo", RepoURL: "git@github.com:example/repo.git"}}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.SetPaused(ctx, paused.ID, true, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.CreateProject(ctx, store.NewProject{Slug: "sample", Name: "Sample", Autonomy: store.AutonomySupervised,
		Repositories: []store.NewRepository{{Slug: "sample", RepoURL: "git@github.com:example/sample.git"}}}, "owner"); err != nil {
		t.Fatal(err)
	}
	// The seed's project and Sample have a tracker; only the first was read.
	storetest.Exec(t, w.url, `UPDATE projects SET tracker_kind = 'files', tracker_ref = 'odd/tasks/*.md' WHERE slug IN ('codeatc', 'sample')`)
	cookie := w.signIn()
	// The seeded tracker row stays as it is: the scheduled tracker reads of slice P4 would replace it with a read that
	// finds no tracker machine.
	if code, body := w.ownerCall(cookie, "PATCH", "/v1/settings", map[string]any{store.SettingWorkSummariesAutoRefresh: false}); code != 200 {
		t.Fatalf("auto refresh off: %d %s", code, body)
	}
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, size := range []struct {
		name          string
		width, height int64
		mobile        bool
	}{{"desk", 1440, 900, false}, {"phone", 390, 844, true}} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size.name+"-"+scheme, func(t *testing.T) {
				opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox,
					chromedp.WindowSize(int(size.width), int(size.height)))
				alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
				defer cancelAlloc()
				ctx, cancel := chromedp.NewContext(alloc)
				defer cancel()
				var mu sync.Mutex
				var errs []string
				if err := chromedp.Listen(ctx, func(ev any) {
					if e, ok := ev.(*runtime.EventExceptionThrown); ok {
						mu.Lock()
						errs = append(errs, e.ExceptionDetails.Text)
						mu.Unlock()
					}
				}); err != nil {
					t.Fatal(err)
				}
				read := func(js string) string {
					t.Helper()
					out, err := chromedp.Run(ctx, evaluate[string](js))
					if err != nil {
						t.Fatalf("%s: %v", js, err)
					}
					return out
				}
				waitFor := bindPoll(ctx, t)
				viewport := chromedp.EmulateViewport(size.width, size.height)
				if size.mobile {
					viewport = chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile, chromedp.EmulateScale(2))
				}
				httpOnly := true
				if err := chromedp.Do(ctx, viewport, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					if _, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{
						{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}}); err != nil {
						return err
					}
					_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
						Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
					return err
				}), chromedp.Navigate(w.base+"/#/projects")); err != nil {
					t.Fatal(err)
				}
				waitFor(`document.querySelectorAll('.pl-card').length === 3 && !!document.querySelector('.pl-card[data-project="codeatc"] .pl-card-foot') && document.fonts.status === 'loaded'`)

				if got := read(`document.querySelector('.pl-lede').textContent`); !strings.HasPrefix(got, "3 projects · ") || !strings.HasSuffix(got, " · 2 wait for you") {
					t.Errorf("the head's line = %q", got)
				}
				if got := read(`[].map.call(document.querySelectorAll('.pl-filter'), function (b) { return b.textContent; }).join('|')`); got != "All3|Needs you2|Working1|Paused1" {
					t.Errorf("the filters = %q", got)
				}
				var cards []projectCard
				if err := json.Unmarshal([]byte(read(projectCardsJS)), &cards); err != nil {
					t.Fatal(err)
				}
				if names := []string{cards[0].Name, cards[1].Name, cards[2].Name}; !slices.Equal(names, []string{"CodeATC", "Example", "Sample"}) {
					t.Fatalf("the cards = %v, want by name", names)
				}
				c, e, s := cards[0], cards[1], cards[2]
				if c.Chip != "2 wait for you" || c.ChipHref != "#/approvals" || !c.Waits || c.Paused {
					t.Errorf("the chip of what waits = %q %q, waits %v", c.Chip, c.ChipHref, c.Waits)
				}
				if c.Work != "2 in progress · 3 ready · 1 blocked" || c.Bars != 5 {
					t.Errorf("the work = %q with %d parts", c.Work, c.Bars)
				}
				if c.Days != 7 || !strings.HasPrefix(c.Money, "$") || c.Money == "$0" || c.Estimate != "API-equivalent (estimate)" {
					t.Errorf("the spend = %d days, %q, %q", c.Days, c.Money, c.Estimate)
				}
				if !slices.Equal(e.Tags, []string{"Manual", "Paused"}) || !e.Paused || e.Lead != "You drive it · manual" || e.Work != "No tracker" || e.Chip != "" {
					t.Errorf("the paused manual project = %+v", e)
				}
				if s.Chip != "No coordinator" || s.Lead != "No coordinator · none running" || s.Count != "0 / 3 workers" || s.Slots != 3 || s.Money != "$0" || s.Work != "Not read yet" {
					t.Errorf("the project with no coordinator = %+v", s)
				}
				if got := read(`String(document.documentElement.scrollWidth <= window.innerWidth)`); got != "true" {
					t.Errorf("the page scrolls sideways")
				}
				if size.mobile {
					if c.Top >= e.Top || c.Left != e.Left || c.Width < float64(size.width)-48 {
						t.Errorf("a phone's cards are not one column: %+v %+v", c, e)
					}
					if got := read(`getComputedStyle(document.querySelector('.pl-new-text')).display`); got != "none" {
						t.Errorf("New project on a phone shows its text: %s", got)
					}
				} else if c.Top != e.Top || e.Top != s.Top || c.Width < 380 {
					t.Errorf("a desk's row is not three cards: %+v %+v %+v", c, e, s)
				}

				if shots != "" {
					waitFor(`document.fonts.status === 'loaded'`)
					png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
					if err == nil {
						err = os.WriteFile(filepath.Join(shots, fmt.Sprintf("projects-%s-%s.png", size.name, scheme)), png, 0o644)
					}
					if err != nil {
						t.Fatal(err)
					}
				}

				// A filter narrows the cards, and the choice is kept; the search narrows them by name or slug.
				read(`String(__browserClick(document.querySelector('.pl-filter[data-filter="paused"]')))`)
				waitFor(`document.querySelectorAll('.pl-card').length === 1 && document.querySelector('.pl-card').dataset.project === 'example' && localStorage.getItem('lab-ui-projects-filter') === 'paused'`)
				read(`String(__browserClick(document.querySelector('.pl-filter[data-filter="needs"]')))`)
				waitFor(`[].map.call(document.querySelectorAll('.pl-card'), function (c) { return c.dataset.project; }).join() === 'codeatc,sample'`)
				read(`String(__browserClick(document.querySelector('.pl-filter[data-filter="all"]')))`)
				read(`(function () { var s = document.querySelector('.pl-search input'); s.value = 'SAMP'; s.dispatchEvent(new Event('input', { bubbles: true })); return ''; })()`)
				waitFor(`document.querySelectorAll('.pl-card').length === 1 && document.querySelector('.pl-card').dataset.project === 'sample'`)
				read(`(function () { var s = document.querySelector('.pl-search input'); s.value = 'nothing'; s.dispatchEvent(new Event('input', { bubbles: true })); return ''; })()`)
				waitFor(`!document.querySelector('.pl-card') && document.querySelector('.pl-empty').textContent === 'No project matches “nothing”'`)
				read(`(function () { var s = document.querySelector('.pl-search input'); s.value = ''; s.dispatchEvent(new Event('input', { bubbles: true })); return ''; })()`)
				waitFor(`document.querySelectorAll('.pl-card').length === 3`)

				// The setting takes the spend off every card while the page is open, and puts it back.
				if size.name == "desk" && scheme == "light" {
					if code, body := w.ownerCall(cookie, "PATCH", "/v1/settings", map[string]any{store.SettingShowProjectSpend: false}); code != 200 {
						t.Fatalf("spend off: %d %s", code, body)
					}
					waitFor(`document.querySelectorAll('.pl-card').length === 3 && !document.querySelector('.pl-card-foot')`)
					if code, body := w.ownerCall(cookie, "PATCH", "/v1/settings", map[string]any{store.SettingShowProjectSpend: nil}); code != 200 {
						t.Fatalf("spend on: %d %s", code, body)
					}
					waitFor(`!!document.querySelector('.pl-card[data-project="codeatc"] .pl-card-foot')`)
				}
				// The card opens the project.
				read(`String(__browserClick(document.querySelector('.pl-card[data-project="example"] .pl-card-link')))`)
				waitFor(`location.hash === '#/projects/` + paused.ID + `'`)
				mu.Lock()
				defer mu.Unlock()
				if len(errs) > 0 {
					t.Errorf("script errors: %v", errs)
				}
			})
		}
	}
}
