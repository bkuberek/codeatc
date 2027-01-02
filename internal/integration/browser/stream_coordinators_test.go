//go:build browser

package browser

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The Roles panel shows a standing stream's coordinator card after the project's coordinator, at a desk's and a
// phone's size: Start launches the stream's coordinator, the card then offers Release and Message, and Release lets it
// go (roles.md, "UI"; coordinators.md, "Streams").
func TestTheStreamCoordinatorCardInABrowser(t *testing.T) {
	path := chromium(t)
	w := newRoleWorld(t)
	ctx0, st, p := t.Context(), w.st, w.project
	if _, err := st.UpdateProject(ctx0, p.ID, store.ProjectUpdate{CoordinatorMachineID: ptr(w.machine.ID)}, "owner"); err != nil {
		t.Fatal(err)
	}
	// alpha reports capacity, so the owner's start passes the machine's safeties.
	if _, err := st.RecordHeartbeat(ctx0, w.machine.ID, store.Heartbeat{Epoch: w.machine.Epoch, CapacityAvailable: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateStream(ctx0, p.ID, store.NewStream{Name: "Billing", Slug: "billing", Paths: []string{"services/api/billing/"},
		Lead: protocol.StreamLeadStanding}, store.OwnerActor("owner")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateStream(ctx0, p.ID, store.NewStream{Name: "Web", Slug: "web", Paths: []string{"services/web/"}}, store.OwnerActor("owner")); err != nil {
		t.Fatal(err)
	}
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
				if _, err := chromedp.Run(ctx, evaluate[any](js)); err != nil {
					t.Fatal(err)
				}
			}
			wait := func(cond string) {
				t.Helper()
				checkPoll(ctx, t, cond)
			}
			shot := func(name string) {
				t.Helper()
				if shots == "" {
					return
				}
				wait(`document.getAnimations().every(a => a.playState !== "running" || a.effect?.getComputedTiming().iterations === Infinity)`)
				png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(shots, "stream-coordinator-"+size.name+"-"+name+".png"), png, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			const card = `.stream-coordinator-card[data-stream="billing"]`
			buttons := `[].map.call(document.querySelectorAll('` + card + ` .btn-row button'), function (b) { return (b.getAttribute('aria-label') || b.textContent).trim(); }).join(',')`
			click := func(text string) {
				t.Helper()
				eval(`(function(){ var b = [].filter.call(document.querySelectorAll('` + card + ` .btn-row button'), function (b) { return b.textContent === ` + jsString(text) + `; })[0]; b.scrollIntoView({block: 'center'}); __browserClick(b); })()`)
			}

			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects/"+p.ID+"?tab=setup")); err != nil {
				t.Fatal(err)
			}
			wait(`!!document.querySelector('` + card + `')`)
			type panel struct {
				Cards    []string `json:"cards"`
				Sideways bool     `json:"sideways"`
			}
			got, err := chromedp.Run(ctx, evaluate[panel](`(function(){
				var se = document.scrollingElement;
				return { cards: [].map.call(document.querySelectorAll('.role-card .folder-title'), function (n) { return n.textContent.trim().replace(/\s+/g, ' '); }),
					sideways: se.scrollWidth > se.clientWidth + 1 };
			})()`))
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Cards) < 2 || got.Cards[0] != "Coordinator coordinator:"+p.Slug || got.Cards[1] != "Coordinator of Billing coordinator:"+p.Slug+"/billing" || got.Sideways {
				t.Fatalf("panel = %+v", got)
			}
			if slices.Contains(got.Cards, "Coordinator of Web coordinator:"+p.Slug+"/web") {
				t.Fatal("a stream without a standing lead has a coordinator card")
			}
			wait(buttons + ` === 'Start,Adopt'`)
			eval(`document.querySelector('` + card + `').scrollIntoView({block: 'center'})`)
			shot("none")

			// Start: the stream's coordinator is launched and recorded, and the card offers Release and Message.
			click("Start")
			wait(`!!document.querySelector('dialog.modal form')`)
			shot("start")
			eval(`__browserClick(document.querySelector('dialog.modal button[type="submit"]'))`)
			wait(`!document.querySelector('dialog.modal')`)
			wait(buttons + ` === 'Release,Message'`)
			s, err := st.FindStream(t.Context(), p.ID, "billing")
			if err != nil || s.CoordinatorLaneID == nil || s.CoordinatorAdopted {
				t.Fatalf("stream after Start = %+v, %v", s, err)
			}
			lane, err := st.GetSession(t.Context(), *s.CoordinatorLaneID)
			if err != nil || lane.Role != store.RoleCoordinator || deref(lane.StreamID) != s.ID {
				t.Fatalf("the stream's coordinator = %+v, %v", lane, err)
			}
			eval(`document.querySelector('` + card + `').scrollIntoView({block: 'center'})`)
			shot("running")

			// Release lets it go: the card offers Start and Adopt again.
			click("Release")
			wait(`!!document.querySelector('dialog.modal form')`)
			eval(`__browserClick(document.querySelector('dialog.modal button[type="submit"]'))`)
			wait(`!document.querySelector('dialog.modal')`)
			wait(buttons + ` === 'Start,Adopt'`)
			if s, err := st.FindStream(t.Context(), p.ID, "billing"); err != nil || s.CoordinatorLaneID != nil {
				t.Fatalf("stream after Release = %+v, %v", s, err)
			}
			if released, err := st.GetSession(t.Context(), lane.LaneID); err != nil || released.Role != store.RoleWorker {
				t.Fatalf("released = %+v, %v", released, err)
			}
			// Stop the released lane, so the next size starts from a stream with no session.
			if _, _, err := st.EndSession(t.Context(), lane.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
				t.Fatal(err)
			}

			mu.Lock()
			defer mu.Unlock()
			if len(errs) > 0 {
				t.Errorf("page errors: %q", errs)
			}
		})
	}
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
