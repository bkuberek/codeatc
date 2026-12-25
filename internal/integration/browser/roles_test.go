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
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// roleWorld is the folder world with roles: a live coordinator, a standing planner the console launched, and an
// on-demand reviewer the coordinator launched for a worker.
type roleWorld struct {
	*folderWorld
}

func newRoleWorld(t *testing.T) *roleWorld {
	t.Helper()
	w := &roleWorld{folderWorld: newFolderWorld(t)}
	ctx, st, p := t.Context(), w.st, w.project
	if _, err := st.UpdateProject(ctx, p.ID, store.ProjectUpdate{CoordinatorProvider: ptr("claude"), MergePolicy: ptr("coordinator_after_review")}, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetAutonomy(ctx, p.ID, store.AutonomyAutonomous, "owner"); err != nil {
		t.Fatal(err)
	}
	pid := 4000
	launch := func(role, coordinator, provider string) store.Session {
		t.Helper()
		pid++
		s, _, err := st.CreateLaunch(ctx, store.LaunchRequest{LaunchID: st.NewID(), MachineID: w.machine.ID, ProjectID: p.ID, Provider: provider,
			Role: role, Spec: json.RawMessage(`{}`), RequestedBy: store.SystemActor, CoordinatorLaneID: coordinator})
		if err != nil {
			t.Fatal(err)
		}
		if s, _, err = st.ApplyLaunchStarted(ctx, store.LaunchStarted{LaunchID: *s.LaunchID, PID: pid, ProcessStartedAt: st.Now().UnixMilli(),
			TmuxSocket: "/tmp/tmux-1000/lab-console", TmuxConsole: true, TmuxTarget: "lab-x:@1.%1"}); err != nil {
			t.Fatal(err)
		}
		return s
	}
	coordinator := launch(store.RoleCoordinator, "", store.ProviderClaude)
	if err := st.SetProjectCoordinator(ctx, p.ID, coordinator.LaneID, false, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	home := *p.HomeRepositoryID
	planner, err := st.CreateRole(ctx, p.ID, store.NewRole{Slug: "planner", Name: "Planner", Lifecycle: protocol.LifecycleStanding,
		HomeKind: protocol.HomeRepository, HomeID: home, Description: "Plans any task larger than one worker's, and answers with the plan."}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateRole(ctx, p.ID, store.NewRole{Slug: "reviewer", Name: "Reviewer", Lifecycle: protocol.LifecycleOnDemand,
		HomeKind: protocol.HomeRepository, HomeID: home, Mode: protocol.ModeWorktree, Provider: protocol.ProviderOther, Reviews: true, MaxSessions: 2,
		Description: "Reviews a worker's pull request as the provider that did not write it."}, "owner"); err != nil {
		t.Fatal(err)
	}
	plannerLane := launch("planner", "", store.ProviderClaude)
	if err := st.SetRoleLane(ctx, planner.ID, plannerLane.LaneID, false, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	launch(store.RoleWorker, coordinator.LaneID, store.ProviderClaude)
	launch("reviewer", coordinator.LaneID, store.ProviderCodex)
	return w
}

func ptr[T any](v T) *T { return &v }

// The Roles panel at a desk's and a phone's size: the coordinator's card first, a card per role with its live
// sessions, adding a folder manager from its template (which makes it the folder's manager), editing and deleting it,
// and the launch dialog of an on-demand role.
func TestTheRolesPanelInABrowser(t *testing.T) {
	path := chromium(t)
	w := newRoleWorld(t)
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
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
			eval := func(js string) {
				t.Helper()
				if _, err := chromedp.Run(ctx, chromedp.Evaluate[any](js)); err != nil {
					t.Fatal(err)
				}
			}
			wait := func(sel string) {
				t.Helper()
				wctx, cancel := context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
				if err := chromedp.Do(wctx, chromedp.WaitVisible(chromedp.CSS(sel))); err != nil {
					text, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`(document.querySelector('main') || document.body).innerText.slice(0, 3000)`))
					mu.Lock()
					t.Fatalf("waiting for %s: %v\npage: %s\nerrors: %q", sel, err, text, errs)
				}
			}
			gone := func(sel string) {
				t.Helper()
				wctx, cancel := context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
				if err := chromedp.Do(wctx, chromedp.WaitNotPresent(chromedp.CSS(sel))); err != nil {
					t.Fatalf("waiting for %s to go: %v", sel, err)
				}
			}
			settle := func() {
				t.Helper()
				wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				if err := chromedp.Do(wctx, chromedp.Poll[chromedp.Void](`document.getAnimations().every(function (a) { return a.playState !== 'running'; })`)); err != nil {
					t.Fatal(err)
				}
			}
			shot := func(name string) {
				t.Helper()
				if shots == "" {
					return
				}
				settle()
				png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(shots, "roles-"+size.name+"-"+name+".png"), png, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			scrollTo := func(sel string) {
				// Below the bars that stick to the top (the top bar, and the sections on a desk), so the panel's head shows,
				// whichever element scrolls.
				eval(`(function(){ var n = document.querySelector(` + jsString(sel) + `); var bottom = 0;
					document.querySelectorAll('.topbar, .nav').forEach(function (b) { var r = b.getBoundingClientRect(); if (r.height && r.top < 120) bottom = Math.max(bottom, r.bottom); });
					n.style.scrollMarginTop = (bottom + 12) + 'px'; n.scrollIntoView({block: 'start'}); })()`)
			}
			click := func(scope, text string) {
				t.Helper()
				eval(`(function(){ var b = [].filter.call(document.querySelectorAll(` + jsString(scope+" button") + `), function (b) { return (b.getAttribute('aria-label') || b.textContent) === ` + jsString(text) + `; })[0]; b.scrollIntoView({block: 'center'}); b.click(); })()`)
			}

			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects/"+w.project.ID)); err != nil {
				t.Fatal(err)
			}
			wait(`.role-card[data-role="planner"]`)
			type panel struct {
				Cards    []string `json:"cards"`
				Sessions []string `json:"sessions"`
				Buttons  []string `json:"buttons"`
				Sideways bool     `json:"sideways"`
				Narrow   bool     `json:"narrow"`
			}
			got, err := chromedp.Run(ctx, chromedp.Evaluate[panel](`(function(){
				function texts(sel) { return [].map.call(document.querySelectorAll(sel), function (n) { return (n.getAttribute('aria-label') || n.textContent).trim().replace(/\s+/g, ' '); }); }
				var se = document.scrollingElement;
				var cards = document.querySelectorAll('.role-card');
				var narrow = [].every.call(cards, function (c) { return c.getBoundingClientRect().right <= window.innerWidth + 1; });
				return { cards: texts('.role-card .folder-title'), sessions: texts('.role-card[data-role="reviewer"] .role-sessions li'),
					buttons: texts('.role-card[data-role="planner"] .btn-row button'), sideways: se.scrollWidth > se.clientWidth + 1, narrow: narrow };
			})()`))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got.Cards, []string{"Coordinator coordinator:lab-console", "Planner planner:lab-console", "Reviewer reviewer:lab-console"}) ||
				got.Sideways || !got.Narrow {
				t.Fatalf("panel = %+v", got)
			}
			if len(got.Sessions) != 1 || !strings.Contains(got.Sessions[0], "by coordinator") || !slices.Equal(got.Buttons, []string{"Release", "Message", "Edit", "Delete"}) {
				t.Errorf("reviewer sessions %q, planner buttons %q", got.Sessions, got.Buttons)
			}
			scrollTo(".roles-panel")
			shot("panel")

			// Add a folder manager from its template: the role, and the folder's manager.
			slug := "keeper-" + size.name
			click(".roles-panel .panel-head", "Add role")
			wait("dialog.modal form")
			eval(`(function(){ var s = document.querySelector('dialog.modal [name="template"]'); s.value = 'manager'; })()`)
			eval(`document.querySelector('dialog.modal button[type="submit"]').click()`)
			wait(`dialog.modal [name="manages"]`)
			eval(`(function(){ var d = document.querySelector('dialog.modal'); var n = d.querySelector('[name="slug"]'); n.value = ` + jsString(slug) + `; })()`)
			choice, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`(function(){ var s=document.querySelector('dialog.modal [name="machine"]'); return s.options[0].value === '' && s.options[1].value === 'choose' && s.options[1].textContent === 'Coordinator chooses'; })()`))
			if err != nil || !choice {
				t.Fatalf("machine choices = %v, %v", choice, err)
			}
			eval(`document.querySelector('dialog.modal [name="machine"]').value = 'choose'`)
			shot("dialog")
			eval(`document.querySelector('dialog.modal [name="machine"]').scrollIntoView({block:"center"})`)
			shot("machine-choice")
			eval(`document.querySelector('dialog.modal button[type="submit"]').click()`)
			wait(`.role-card[data-role="` + slug + `"]`)
			role, err := w.st.FindRole(t.Context(), w.project.ID, slug)
			if err != nil || role.HomeKind != protocol.HomeFolder || role.Mode != protocol.ModeDirectory || role.Lifecycle != protocol.LifecycleStanding || role.MachineChoice != "choose" || role.MachineID != nil {
				t.Fatalf("stored role = %+v, %v", role, err)
			}
			folder, err := w.st.GetFolder(t.Context(), role.HomeID)
			if err != nil || folder.ManagerRoleID == nil || *folder.ManagerRoleID != role.ID {
				t.Fatalf("its folder's manager = %+v, %v", folder, err)
			}

			// Edit it: another description.
			click(`.role-card[data-role="`+slug+`"]`, "Edit")
			wait("dialog.modal form")
			eval(`(function(){ var n = document.querySelector('dialog.modal [name="description"]'); n.value = 'Keeps the data folder committed.'; })()`)
			eval(`document.querySelector('dialog.modal button[type="submit"]').click()`)
			gone("dialog.modal")
			wctx, cancelWait := context.WithTimeout(ctx, 10*time.Second)
			if err := chromedp.Do(wctx, chromedp.Poll[chromedp.Void](`(function(){ var c = document.querySelector('.role-card[data-role="`+slug+`"]'); return !!c && c.textContent.indexOf('Keeps the data folder committed.') >= 0; })()`)); err != nil {
				cancelWait()
				t.Fatalf("the edit did not show: %v", err)
			}
			cancelWait()

			// Provider choice is editable on a phone as well as a desk, and only on-demand roles show delegation.
			click(`.role-card[data-role="`+slug+`"]`, "Edit")
			wait(`dialog.modal [name="provider"]`)
			hidden, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`!document.querySelector('dialog.modal [name="provider"] option[value="coordinator"]')`))
			if err != nil || !hidden {
				t.Fatalf("a standing role offers Coordinator chooses: %v %v", hidden, err)
			}
			eval(`(function(){ var d = document.querySelector('dialog.modal'); var lifecycle = d.querySelector('[name="lifecycle"]'); lifecycle.value = 'on_demand'; lifecycle.dispatchEvent(new Event('change')); var p = d.querySelector('[name="provider"]'); p.value = 'coordinator'; p.dispatchEvent(new Event('change')); })()`)
			func() {
				pctx, cancelPoll := context.WithTimeout(ctx, 10*time.Second)
				defer cancelPoll()
				if err := chromedp.Do(pctx, chromedp.Poll[chromedp.Void](`!!document.querySelector('dialog.modal [name="provider"] option[value="coordinator"]')`)); err != nil {
					t.Fatalf("waiting for !!document.querySelector('dialog.modal [name=\"provider\"] option[value=\"coordinator\"]'): %v", err)
				}
			}()
			modelHidden, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`(function(){ var m = document.querySelector('dialog.modal [name="model"]'); var f = m.closest('.field'); return m.getClientRects().length === 0 && (!f || f.getClientRects().length === 0); })()`))
			if err != nil || !modelHidden {
				t.Fatalf("the model field shows under Coordinator chooses: %v %v", modelHidden, err)
			}
			eval(`document.querySelector('dialog.modal [name="provider"]').scrollIntoView({block: 'center'})`)
			narrowChoice, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`(function(){ var d = document.querySelector('dialog.modal'); return d.scrollWidth <= d.clientWidth + 1; })()`))
			if err != nil || !narrowChoice {
				t.Fatalf("role dialog overflows: %v %v", narrowChoice, err)
			}
			shot("provider-choice")
			eval(`document.querySelector('dialog.modal button[type="submit"]').click()`)
			gone("dialog.modal")
			choiceCtx, cancelChoice := context.WithTimeout(ctx, 10*time.Second)
			if err := chromedp.Do(choiceCtx, chromedp.Poll[chromedp.Void](`document.querySelector('.role-card[data-role="`+slug+`"]').textContent.includes('The coordinator chooses the provider and model')`)); err != nil {
				cancelChoice()
				t.Fatal(err)
			}
			cancelChoice()
			role, err = w.st.FindRole(t.Context(), w.project.ID, slug)
			if err != nil || !role.CoordinatorChooses || role.Provider != "other" || role.Model != "" {
				t.Fatalf("provider choice = %+v %v", role, err)
			}
			click(`.role-card[data-role="`+slug+`"]`, "Edit")
			func() {
				pctx, cancelPoll := context.WithTimeout(ctx, 10*time.Second)
				defer cancelPoll()
				if err := chromedp.Do(pctx, chromedp.Poll[chromedp.Void](`document.querySelector('dialog.modal [name="provider"]') && document.querySelector('dialog.modal [name="provider"]').value === 'coordinator'`)); err != nil {
					t.Fatalf("waiting for document.querySelector('dialog.modal [name=\"provider\"]') && document.querySelector('dialog.modal [name=\"provider\"]').value === 'coordinator': %v", err)
				}
			}()
			eval(`(function(){ var s = document.querySelector('dialog.modal [name="lifecycle"]'); s.value = 'standing'; s.dispatchEvent(new Event('change')); })()`)
			hidden, err = chromedp.Run(ctx, chromedp.Evaluate[bool](`(function(){ var p = document.querySelector('dialog.modal [name="provider"]'); return !p.querySelector('option[value="coordinator"]') && p.value === 'claude' && document.querySelector('dialog.modal [name="model"]').getClientRects().length > 0; })()`))
			if err != nil || !hidden {
				t.Fatalf("standing did not clear Coordinator chooses: %v %v", hidden, err)
			}
			eval(`document.querySelector('dialog.modal button[type="submit"]').click()`)
			gone("dialog.modal")
			role, err = w.st.FindRole(t.Context(), w.project.ID, slug)
			if err != nil || role.CoordinatorChooses || !role.Standing() {
				t.Fatalf("standing choice = %+v %v", role, err)
			}

			// The launch dialog of the reviewer offers the sessions it may serve.
			click(`.role-card[data-role="reviewer"]`, "Launch")
			wait(`dialog.modal [name="for_lane"]`)
			options, err := chromedp.Run(ctx, chromedp.Evaluate[[]string](`[].map.call(document.querySelectorAll('dialog.modal [name="for_lane"] option'), function (o) { return o.textContent; })`))
			if err != nil || len(options) < 3 {
				t.Errorf("for_lane options = %q, %v", options, err)
			}
			shot("launch")
			eval(`document.querySelector('dialog.modal').close()`)
			gone("dialog.modal")

			// Delete the new role.
			click(`.role-card[data-role="`+slug+`"]`, "Delete")
			wait("dialog.modal form")
			eval(`document.querySelector('dialog.modal button[type="submit"]').click()`)
			gone(`.role-card[data-role="` + slug + `"]`)

			mu.Lock()
			defer mu.Unlock()
			if len(errs) > 0 {
				t.Errorf("page errors: %q", errs)
			}
		})
	}
}
