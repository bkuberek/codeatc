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
	"github.com/chromedp/cdproto/network"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/store"
)

// A project page opened by its slug (as the Files tab, a Work item's file link and Open in Files address it) shows the
// project's sessions, its coordinator and its pending approvals, as the page opened by its ID does, and offers no
// second coordinator. The Files tab writes the slug into the address; a reload there is the same page.
func TestTheProjectPageBySlugInABrowser(t *testing.T) {
	path := chromium(t)
	w := newRoleWorld(t)
	ctx0 := t.Context()
	coordinator, err := w.st.GetProject(ctx0, w.project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, created, err := w.st.CreateApproval(ctx0, store.NewApproval{ProjectID: w.project.ID, RequestedByLaneID: *coordinator.CoordinatorLaneID,
		LaunchID: w.st.NewID(), Provider: "codex", IssueRef: "cfg-1", Request: json.RawMessage(`{"provider":"codex","issue":"cfg-1"}`)}); err != nil || !created {
		t.Fatalf("CreateApproval: created=%v err=%v", created, err)
	}
	cookie := w.signIn()
	for _, size := range []struct {
		name          string
		width, height int64
		mobile        bool
	}{{"desk", 1440, 1000, false}, {"phone", 390, 844, true}} {
		t.Run(size.name, func(t *testing.T) {
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox,
				chromedp.WindowSize(int(size.width), int(size.height)))
			alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer cancelAlloc()
			ctx, cancel := chromedp.NewContext(alloc)
			defer cancel()
			var mu sync.Mutex
			var errs []string
			if err := chromedp.Listen(ctx, func(ev any) {
				if e, ok := ev.(*cdpruntime.EventExceptionThrown); ok {
					mu.Lock()
					d := e.ExceptionDetails
					text := d.Text
					if d.Exception != nil {
						text += " " + d.Exception.Description
					}
					errs = append(errs, fmt.Sprintf("%s:%d %s", d.URL, d.LineNumber, text))
					mu.Unlock()
				}
			}); err != nil {
				t.Fatal(err)
			}
			httpOnly := true
			emulate := chromedp.EmulateViewport(size.width, size.height)
			if size.mobile {
				emulate = chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile, chromedp.EmulateScale(2))
			}
			if err := chromedp.Do(ctx, emulate, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
				_, err := cdp.Call(ctx, t, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
					Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			})); err != nil {
				t.Fatal(err)
			}
			type page struct {
				Address     string `json:"address"`
				Coordinator string `json:"coordinator"`
				Lane        string `json:"lane"`
				Start       bool   `json:"start"`
				NoSessions  bool   `json:"noSessions"`
				Approvals   bool   `json:"approvals"`
			}
			// The Overview is drawn once the Crew's coordinator row is: the live coordinator's row, or a missing one's offer.
			drawn := `!!document.querySelector('.poverview .pmember[data-crew="coordinator"]')`
			read := func() page {
				t.Helper()
				checkPoll(ctx, t, drawn)
				got, err := chromedp.Run(ctx, evaluate[page](`(function(){
					var buttons = [].map.call(document.querySelectorAll('main button'), function (b) { return b.textContent.trim(); });
					var heads = [].map.call(document.querySelectorAll('main h2'), function (n) { return n.textContent.trim(); });
					var lead = document.querySelector('.poverview .pmember[data-crew="coordinator"]');
					return { address: location.hash, coordinator: lead && lead.dataset.lane ? lead.textContent : '', lane: lead ? lead.dataset.lane : '',
						start: buttons.some(function (b) { return /^(Start|Restart)( coordinator)?$/.test(b); }),
						noSessions: document.body.textContent.indexOf('No live session in this project.') >= 0,
						approvals: heads.indexOf('Needs you') >= 0 && !!document.querySelector('.pneeds [data-need="approval"]') };
				})()`))
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			check := func(when string, got page) {
				t.Helper()
				if got.Start || got.NoSessions || !got.Approvals || got.Lane != *coordinator.CoordinatorLaneID || !strings.Contains(got.Coordinator, "Coordinator") {
					t.Errorf("%s (%s): start offered %v, no sessions %v, approvals %v, coordinator card %q", when, got.Address, got.Start, got.NoSessions, got.Approvals, got.Coordinator)
				}
			}

			// Opened by its slug.
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects/"+w.project.Slug)); err != nil {
				t.Fatal(err)
			}
			checkPoll(ctx, t, drawn)
			check("by slug", read())
			// The Sessions tab's list reads on its own: its rows, or its empty note.
			if _, err := chromedp.Run(ctx, evaluate[bool](`__browserClick(document.querySelector('.project-tab[data-tab="sessions"]')), true`)); err != nil {
				t.Fatal(err)
			}
			checkPoll(ctx, t, `!!document.querySelector(".project-tab-panel tbody tr") || document.body.textContent.indexOf("No live session in this project.") >= 0`)
			if none, err := chromedp.Run(ctx, evaluate[bool](`document.body.textContent.indexOf("No live session in this project.") >= 0`)); err != nil || none {
				t.Errorf("by slug: the Sessions tab lists no session (%v)", err)
			}
			if shots := os.Getenv(EnvShots); shots != "" {
				if err := os.MkdirAll(shots, 0o755); err != nil {
					t.Fatal(err)
				}
				checkPoll(ctx, t, `document.getAnimations().every(a => a.playState !== "running" || a.effect?.getComputedTiming().iterations === Infinity)`)
				png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(shots, "project-by-slug-"+size.name+".png"), png, 0o644); err != nil {
					t.Fatal(err)
				}
			}

			// The address the Files tab writes (browse.js, keep()), as a reload or a phone back from the background opens
			// it: the slug, with the tab.
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects/"+w.project.Slug+"?tab=files")); err != nil {
				t.Fatal(err)
			}
			if err := chromedp.Do(ctx, chromedp.Reload()); err != nil {
				t.Fatal(err)
			}
			// The Files tab is shown; the Overview then tells the coordinator and the approvals of the project the slug names.
			checkPoll(ctx, t, `document.querySelector('.project-tab[data-tab="files"]')?.getAttribute('aria-selected') === 'true' && !!document.querySelector('.project-tab-panel .ptab-panel')`)
			if _, err := chromedp.Run(ctx, evaluate[bool](`__browserClick(document.querySelector('.project-tab[data-tab="overview"]')), true`)); err != nil {
				t.Fatal(err)
			}
			checkPoll(ctx, t, drawn)
			check("Files tab", read())

			mu.Lock()
			defer mu.Unlock()
			if len(errs) > 0 {
				t.Errorf("page errors: %v", errs)
			}
		})
	}
}
