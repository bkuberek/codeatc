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

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/testwait"
)

// TestApprovalsShowOnTheApprovalsPageAndNotInTheInbox shows a launch approval and an owner request on the Approvals
// page and nowhere in the Inbox, with the Approvals badge counting them and the Inbox badge not (X172); the Settings
// page's "Also show approvals in the Inbox" then brings their messages to the Inbox, and turning it off moves them off.
func TestApprovalsShowOnTheApprovalsPageAndNotInTheInbox(t *testing.T) {
	path := chromium(t)
	w := newRoleWorld(t)
	ctx0 := t.Context()
	project, err := w.st.GetProject(ctx0, w.project.ID)
	if err != nil {
		t.Fatal(err)
	}
	coordinator, err := w.st.GetSession(ctx0, *project.CoordinatorLaneID)
	if err != nil {
		t.Fatal(err)
	}
	if _, created, err := w.st.CreateApproval(ctx0, store.NewApproval{ProjectID: w.project.ID, RequestedByLaneID: coordinator.LaneID,
		LaunchID: w.st.NewID(), Provider: "codex", IssueRef: "cfg-1", Request: json.RawMessage(`{"provider":"codex","issue":"cfg-1","machine":"alpha","model":"example-model","repository":"docs","role":"reviewer","for_lane":"worker:example","permission_mode":"read-only:on-request","inherited_stream":"Billing","add_dirs":["/srv/example/docs"],"codex_config":{"project_root_markers":[".git","go.mod"]}}`)}); err != nil || !created {
		t.Fatalf("CreateApproval: created=%v err=%v", created, err)
	}
	ask := func(question string) string {
		t.Helper()
		id := w.st.NewID()
		if _, err := w.st.CreateRequest(ctx0, store.NewRequest{ID: id, AskerLaneID: coordinator.LaneID, AskerGeneration: coordinator.Generation,
			Kind: protocol.RequestDecision, Question: question, Options: []string{"Yes", "No"},
			ExpiresAt: w.st.Now().UnixMilli() + time.Hour.Milliseconds()}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ask("Ship the plan?")

	cookie := w.signIn()
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
	alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
	defer cancelAlloc()
	ctx, cancel := chromedp.NewContext(alloc)
	defer cancel()
	waitFor := bindPoll(ctx, t)
	httpOnly := true
	if err := chromedp.Do(ctx, chromedp.EmulateViewport(1280, 900), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
			Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
		return err
	}), chromedp.Navigate(w.base+"/#/approvals")); err != nil {
		t.Fatal(err)
	}

	// Both wait on the Approvals page, which the badge of its entry counts: two rows. The launch approval's decision lists
	// its facts, among them the stream its role inherits.
	const cards = `document.querySelectorAll('.apv-row')`
	waitFor(cards + `.length === 2 && document.body.innerText.includes('Ship the plan?')`)
	waitFor(`(() => { const launch = [...document.querySelectorAll('.apv-row')].find(r => r.getAttribute('data-request') !== null && r.textContent.includes('Launch')); if (launch && !document.querySelector('.apv-decision .apv-facts')) __browserClick(launch); const pane = document.querySelector('.apv-decision .apv-facts'); return !!pane && ['reviewer', 'worker:example', 'read-only:on-request', 'Billing (inherited from the session it serves)', 'alpha', 'Codex', 'example-model', '/srv/example/docs', 'project_root_markers = .git, go.mod'].every(text => pane.innerText.includes(text)); })()`)
	if dir := os.Getenv(EnvShots); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "approvals-facts.png"), png, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const navBadge = `(a => a ? a.textContent : '')(document.querySelector('a[href="#/approvals"] .nav-badge:not(.hidden)'))`
	waitFor(navBadge + ` === '2'`)

	// The Inbox holds neither, and its badge counts nothing.
	if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/inbox")); err != nil {
		t.Fatal(err)
	}
	waitFor(`document.querySelector('.page-head h1')?.textContent === 'Inbox' && !document.querySelector('.view article.message')`)
	waitFor(`!document.querySelector('a[href="#/inbox"] .nav-badge:not(.hidden)')`)

	// The setting brings the messages of new approvals and requests to the Inbox.
	if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/settings")); err != nil {
		t.Fatal(err)
	}
	const box = `document.querySelector('input[data-focus-key="approvals-in-inbox"]')`
	waitFor(box + ` && ` + box + `.checked === false`)
	waitFor(box + `.closest('.field').textContent.includes('Also show approvals in the Inbox')`)
	toggle := func(on bool) {
		t.Helper()
		save := `(() => {
 const input = ` + box + `;
 input.focus(); input.checked = ` + map[bool]string{true: "true", false: "false"}[on] + `; input.dispatchEvent(new Event('change', {bubbles:true}));
 [...input.closest('.panel').querySelectorAll('button.btn.primary')].find(b => b.textContent === 'Save').click();
 })()`
		if err := chromedp.Do(ctx, evaluate[chromedp.Void](save)); err != nil {
			t.Fatal(err)
		}
		if !testwait.Until(10*time.Second, 20*time.Millisecond, func() bool {
			s, err := w.st.GetSettings(context.Background())
			return err == nil && s.ApprovalsInInbox == on
		}) {
			t.Fatalf("the setting was not stored as %v", on)
		}
	}
	toggle(true)
	ask("Use the queue?")
	if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/inbox")); err != nil {
		t.Fatal(err)
	}
	waitFor(`document.querySelectorAll('.view article.message').length === 1 && document.body.innerText.includes('Use the queue?')`)
	if n, err := w.st.CountInboxAwaiting(ctx0); err != nil || n != 1 {
		t.Fatalf("waiting for an answer = %d, %v", n, err)
	}

	// Off again: the message no longer waits in the Inbox, and the request waits on the Approvals page.
	if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/settings")); err != nil {
		t.Fatal(err)
	}
	waitFor(box + ` && ` + box + `.checked === true`)
	toggle(false)
	// The PATCH settles the copies after it stores the setting: wait for the count, not for the time.
	if !testwait.Until(10*time.Second, 20*time.Millisecond, func() bool {
		n, err := w.st.CountInboxAwaiting(ctx0)
		return err == nil && n == 0
	}) {
		t.Fatal("the message still waits in the Inbox after the setting was turned off")
	}
	if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/approvals")); err != nil {
		t.Fatal(err)
	}
	waitFor(cards + `.length === 3`)
	waitFor(navBadge + ` === '3'`)
}
