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

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/serviceworker"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/testwait"
)

// TestAnAlertsButtonsAnswerThroughTheWorker drives the real service worker (notifications.md, "Answering from an
// alert"): a push with an answer shows Approve and Deny where the browser shows two buttons, a press (a
// notificationclick the test dispatches in the worker, since no protocol command presses a notification's button)
// answers through the owner's route with the session cookie, and the alert is replaced with the outcome. It denies a
// launch approval, approves a two-option approval request, presses a stale alert, presses with the
// notification_actions setting off, and shows that an alert without an answer, which is what the console sends with the
// setting off, has no buttons. It logs the browser's Notification.maxActions.
func TestAnAlertsButtonsAnswerThroughTheWorker(t *testing.T) {
	path := chromium(t)
	if filepath.Base(path) == "chrome-headless-shell" {
		const reason = "chrome-headless-shell has no notification service; use full Chrome or Chromium through ATC_BROWSER_PATH"
		if os.Getenv("ATC_BROWSER_TESTS") == "1" {
			t.Fatal(reason)
		}
		t.Log(reason)
		t.Skip(reason)
	}
	w := newWorld(t)
	ctx0 := t.Context()
	p, err := w.st.CreateProject(ctx0, store.NewProject{Slug: "example", Name: "Example", Repositories: []store.NewRepository{{Slug: "repo", RepoURL: "https://github.com/example/repo.git"}}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	approval := func(launch string) store.Approval {
		t.Helper()
		a, created, err := w.st.CreateApproval(ctx0, store.NewApproval{ProjectID: p.ID, LaunchID: launch, Request: json.RawMessage(`{"name":"prototype","machine_name":"alpha","prompt":"private launch instructions"}`)})
		if err != nil || !created {
			t.Fatalf("CreateApproval: created=%v err=%v", created, err)
		}
		return a
	}
	denied := approval("example-launch-1")

	cookie := w.signIn()
	// Chrome shows the alerts in its own notification center, where they stay until closed: handed to the desktop's
	// notification service, they expire after a few seconds and leave getNotifications.
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox,
		chromedp.Flag("disable-features", "Translate,BlinkGenPropertyTrees,NativeNotifications,SystemNotifications"))
	alloc, cancelAlloc := chromedp.NewExecAllocator(ctx0, opts...)
	defer cancelAlloc()
	browser, cancelBrowser := chromedp.NewContext(alloc)
	defer cancelBrowser()
	bctx, cancel := context.WithTimeout(browser, 120*time.Second)
	defer cancel()

	var mu sync.Mutex
	var registration serviceworker.RegistrationID
	if err := chromedp.Listen(bctx, func(ev any) {
		if e, ok := ev.(*serviceworker.EventWorkerRegistrationUpdated); ok {
			mu.Lock()
			defer mu.Unlock()
			for _, r := range e.Registrations {
				if !r.IsDeleted && strings.HasPrefix(r.ScopeURL, w.base) {
					registration = r.RegistrationID
				}
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	httpOnly := true
	if err := chromedp.Do(bctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		if _, err := cdp.Call(ctx, tg, serviceworker.Enable, cdp.Empty{}); err != nil {
			return err
		}
		if _, err := cdp.Call(ctx, tg, cdpbrowser.SetPermission, cdpbrowser.SetPermissionParams{
			Permission: &cdpbrowser.PermissionDescriptor{Name: "notifications"}, Setting: cdpbrowser.PermissionSettingGranted, Origin: w.base}); err != nil {
			return err
		}
		_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
			Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
		return err
	}), chromedp.Navigate(w.base+"/#/")); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Run(bctx, evaluate[any](`void navigator.serviceWorker.ready.then(r => { window.workerState = r.active.state; r.active.addEventListener('statechange', e => { window.workerState = e.target.state; }); })`)); err != nil {
		t.Fatal(err)
	}
	bindPoll(bctx, t)(`window.workerState === 'activated'`)
	var id serviceworker.RegistrationID
	until(bctx, t, "the browser to report the worker's registration", func() bool {
		mu.Lock()
		defer mu.Unlock()
		id = registration
		return id != ""
	})
	var swID target.ID
	until(bctx, t, "the worker's target", func() bool {
		targets, err := chromedp.Targets(bctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, info := range targets {
			if info.Type == "service_worker" && strings.HasPrefix(info.URL, w.base+"/sw.js") {
				swID = info.TargetID
				return true
			}
		}
		return false
	})
	sw, cancelSW := chromedp.NewContext(bctx, chromedp.WithTargetID(swID), chromedp.WithDetachOnCancel())
	defer cancelSW()
	// inWorker evaluates an expression in the worker that resolves to a value, and decodes its JSON.
	inWorker := func(expression string, out any) {
		t.Helper()
		if err := chromedp.Do(sw, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
			awaited, byValue := true, true
			r, err := cdp.Call(ctx, tg, runtime.Evaluate, runtime.EvaluateParams{Expression: "Promise.resolve(" + expression + ").then(v => JSON.stringify(v === undefined ? null : v))", AwaitPromise: &awaited, ReturnByValue: &byValue})
			if err != nil {
				return err
			}
			if r.ExceptionDetails != nil {
				return fmt.Errorf("%s: %s", r.ExceptionDetails.Text, describe(r.ExceptionDetails.Exception))
			}
			var raw string
			if err := json.Unmarshal(r.Result.Value, &raw); err != nil {
				return fmt.Errorf("the worker answered %s: %w", r.Result.Value, err)
			}
			return json.Unmarshal([]byte(raw), out)
		})); err != nil {
			t.Fatalf("in the worker, %s: %v", expression, err)
		}
	}
	// The test watches what the worker shows by wrapping the registration's showNotification: each alert it resolved,
	// with its tag, body and buttons. It reads getNotifications only to press an alert already shown, because that
	// call reconciles the alerts with what Chrome displays, and a show or a replacement in flight meanwhile can drop out
	// of the list under load.
	var watching bool
	inWorker(`(() => {
		self.__shown = [];
		const show = self.registration.showNotification.bind(self.registration);
		self.registration.showNotification = (title, o) => show(title, o).then(v => {
			self.__shown.push({ tag: o.tag, body: o.body, actions: (o.actions || []).map(a => a.action) });
			return v;
		});
		return true;
	})()`, &watching)
	var maxActions float64
	inWorker(`self.Notification ? Notification.maxActions : -1`, &maxActions)
	t.Logf("Notification.maxActions = %v", maxActions)
	wantActions := []string{}
	if maxActions >= 2 {
		wantActions = []string{"approve", "deny"}
	}

	type shown struct {
		Body    string   `json:"body"`
		Actions []string `json:"actions"`
	}
	// alert waits for the worker to show an alert with tag whose body starts with prefix, and answers it.
	alert := func(tag, prefix string) shown {
		t.Helper()
		var got shown
		inWorker(fmt.Sprintf(`(async () => {
			const deadline = Date.now() + 30000;
			for (;;) {
				const s = self.__shown.filter(s => s.tag === %q && s.body.startsWith(%q)).pop();
				if (s) return s;
				if (Date.now() > deadline) throw new Error('no alert ' + %q + ': the worker showed ' + JSON.stringify(self.__shown.map(s => [s.tag, s.body])));
				await new Promise(r => setTimeout(r, 20));
			}
		})()`, tag, prefix, tag), &got)
		return got
	}
	deliver := func(data map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(data)
		if err := chromedp.Do(bctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
			_, err := cdp.Call(ctx, tg, serviceworker.DeliverPushMessage, serviceworker.DeliverPushMessageParams{Origin: w.base, RegistrationID: id, Data: string(raw)})
			return err
		})); err != nil {
			t.Fatal(err)
		}
	}
	// press dispatches the button's notificationclick to the worker's own listener. An event the test dispatches is not
	// trusted, so its own waitUntil would throw: the test's waitUntil keeps the listener's work instead, and the
	// evaluation waits for it, so the worker stays busy until the answer is in and a failure of the work is reported.
	press := func(tag, action string) {
		t.Helper()
		var got string
		inWorker(fmt.Sprintf(`self.registration.getNotifications().then(list => {
			const n = list.find(n => n.tag === %q);
			if (!n) return 'no alert';
			const event = new NotificationEvent('notificationclick', { notification: n, action: %q });
			let work = null;
			Object.defineProperty(event, 'waitUntil', { value: p => { work = p; } });
			self.dispatchEvent(event);
			return work ? work.then(() => 'answered') : 'no work';
		})`, tag, action), &got)
		if got != "answered" {
			t.Fatalf("press %s on %s: %s", action, tag, got)
		}
	}
	decided := func(id string) map[string]any {
		t.Helper()
		evs, err := w.st.EventsForSubject(ctx0, store.Subject{Kind: store.SubjectApproval, ID: id}, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range evs {
			if e.Type == "approval.decided" {
				var data map[string]any
				if err := json.Unmarshal(e.Data, &data); err != nil {
					t.Fatal(err)
				}
				return data
			}
		}
		return nil
	}

	// A launch approval: render the current source metadata through the real worker, then Deny.
	text, sender, active, err := w.st.NotificationSource(ctx0, store.NotificationJob{Kind: "approval", SourceID: denied.ID})
	if err != nil || !active {
		t.Fatalf("launch notification source: active=%v err=%v", active, err)
	}
	deliver(map[string]any{"id": "approval-alert", "body": p.Slug + " · " + sender + " · approval · " + text, "answer": map[string]string{"kind": "approval", "id": denied.ID}})
	if got := alert("approval-alert", "example"); !slices.Equal(got.Actions, wantActions) {
		t.Fatalf("the approval's alert has %v; want %v", got.Actions, wantActions)
	}
	if got := alert("approval-alert", "example"); got.Body != "example · coordinator · approval · Launch prototype for example on alpha is waiting for approval" {
		t.Fatalf("launch alert = %q; want worker, project and machine without the prompt", got.Body)
	}
	press("approval-alert", "deny")
	alert("approval-alert", "Denied · example")
	until(bctx, t, "the approval denied from the alert", func() bool {
		a, err := w.st.GetApproval(ctx0, denied.ID)
		return err == nil && a.State == store.ApprovalDenied
	})
	if data := decided(denied.ID); data["source"] != "notification" {
		t.Fatalf("approval.decided = %v; want source notification", data)
	}

	// A request of kind approval with Yes and No: Approve answers Yes.
	deliver(map[string]any{"id": "request-alert", "body": "session · request · Does the prototype look right?", "answer": map[string]string{"kind": "request", "id": w.request}})
	if got := alert("request-alert", "session"); !slices.Equal(got.Actions, wantActions) {
		t.Fatalf("the request's alert has %v; want %v", got.Actions, wantActions)
	}
	press("request-alert", "approve")
	alert("request-alert", "Approved · session")
	until(bctx, t, "the request answered from the alert", func() bool {
		r, err := w.st.GetRequest(ctx0, w.request)
		return err == nil && r.State == store.RequestAnswered && r.AnswerIndex != nil && *r.AnswerIndex == 0
	})

	// A stale alert of the same request changes nothing.
	deliver(map[string]any{"id": "stale-alert", "body": "session · request · Does the prototype look right?", "answer": map[string]string{"kind": "request", "id": w.request}})
	alert("stale-alert", "session")
	press("stale-alert", "deny")
	alert("stale-alert", "Already answered or expired. Nothing changed.")
	if r, err := w.st.GetRequest(ctx0, w.request); err != nil || r.AnswerIndex == nil || *r.AnswerIndex != 0 {
		t.Fatalf("a stale alert changed the answer: %+v, %v", r.AnswerIndex, err)
	}

	// With the setting off, an older alert's button is refused and the approval stays pending.
	if _, err := w.st.ChangeSettings(ctx0, map[string]any{store.SettingNotificationActions: false}, "owner", nil); err != nil {
		t.Fatal(err)
	}
	pending := approval("example-launch-2")
	deliver(map[string]any{"id": "off-alert", "body": "example · coordinator · approval", "answer": map[string]string{"kind": "approval", "id": pending.ID}})
	alert("off-alert", "example")
	press("off-alert", "approve")
	alert("off-alert", "Not answered: answering from notifications is off")
	if a, err := w.st.GetApproval(ctx0, pending.ID); err != nil || a.State != store.ApprovalPending {
		t.Fatalf("the approve with the setting off moved the approval to %v, %v", a.State, err)
	}
	// What the console sends with the setting off: no answer, so no buttons.
	deliver(map[string]any{"id": "plain-alert", "body": "example · coordinator · approval"})
	if got := alert("plain-alert", "example"); len(got.Actions) != 0 {
		t.Fatalf("an alert without an answer has %v", got.Actions)
	}
}

// until waits for a condition of the console or the browser, checking every 20 ms.
func until(ctx context.Context, t *testing.T, what string, ok func() bool) {
	t.Helper()
	guard := 60 * time.Second
	if deadline, set := ctx.Deadline(); set {
		guard = time.Until(deadline)
	}
	if !testwait.Until(guard, 20*time.Millisecond, ok) {
		t.Fatalf("waiting for %s: it never happened", what)
	}
}

// describe is an exception's description, or nothing.
func describe(o *runtime.RemoteObject) string {
	if o == nil {
		return ""
	}
	return o.Description
}

// TestAnswerFromNotificationsInSettings turns the notification_actions setting off and on again from Settings →
// Console, "Answer from notifications", on a desk and a phone viewport.
func TestAnswerFromNotificationsInSettings(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	ctx0 := t.Context()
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
	}{{"desk", 1280, 900}, {"phone", 390, 844}} {
		t.Run(size.name, func(t *testing.T) {
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
			alloc, cancelAlloc := chromedp.NewExecAllocator(ctx0, opts...)
			defer cancelAlloc()
			browser, cancelBrowser := chromedp.NewContext(alloc)
			defer cancelBrowser()
			bctx, cancel := context.WithTimeout(browser, 90*time.Second)
			defer cancel()
			httpOnly := true
			if err := chromedp.Do(bctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
				_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
					Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			}), chromedp.Navigate(w.base+"/#/settings")); err != nil {
				t.Fatal(err)
			}
			wait := bindPoll(bctx, t)
			run := func(js string) {
				t.Helper()
				if _, err := chromedp.Run(bctx, evaluate[any](js)); err != nil {
					t.Fatalf("%s: %v", js, err)
				}
			}
			box := `document.querySelector('input[data-focus-key="notification-actions"]')`
			// toggle marks the box, flips it and saves in one task, so a live redraw of Settings between the two cannot drop
			// it. Settings draws the panel anew once the save's answer is in: drawn is a box without the mark, so the next
			// toggle compares with the saved value, not the one before the save.
			toggle := `(()=>{const b=` + box + `; b.dataset.toggled="1"; b.click(); [...b.closest('.panel').querySelectorAll('button.btn.primary')].find(x=>x.textContent==='Save').click()})()`
			setting := func(want bool) {
				t.Helper()
				until(bctx, t, fmt.Sprintf("notification_actions %v", want), func() bool {
					s, err := w.st.GetSettings(ctx0)
					return err == nil && s.NotificationActions == want
				})
			}
			wait(box + `?.checked===true`)
			wait(box + `.closest('.field').textContent.includes('Answer from notifications') && ` + box + `.closest('.field').textContent.includes('lock screen')`)
			if shots != "" {
				run(box + `.closest('.field').scrollIntoView({block:'center',behavior:'instant'})`)
				png, err := chromedp.Run(bctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(shots, "answer-from-notifications-"+size.name+".png"), png, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			drawn := func(checked bool) string {
				return fmt.Sprintf(`(b => !!b && !b.dataset.toggled && b.checked===%v)(%s)`, checked, box)
			}
			run(toggle)
			setting(false)
			wait(drawn(false))
			run(toggle)
			setting(true)
			wait(drawn(true))
		})
	}
}
