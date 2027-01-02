//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// ownerCall is a request of the owner's browser session from Go: the session cookie and the console's origin.
func (w *world) ownerCall(cookie *http.Cookie, method, path string, body any) (int, string) {
	t := w.t
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, "http://"+w.addr+path, strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = strings.TrimPrefix(w.base, "http://")
	req.Header.Set("Content-Type", protocol.MediaJSON)
	req.Header.Set("Origin", w.base)
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

// beat records a heartbeat of the machine with free memory and capacity as given.
func (w *world) beat(m store.Machine, freeBytes int64, capacity bool) {
	t := w.t
	t.Helper()
	reasons := []string{}
	if !capacity {
		reasons = []string{protocol.ReasonMemoryLow}
	}
	report, err := json.Marshal(protocol.ResourceReport{
		IntervalMs: 10000,
		Machine: protocol.MachineReport{Cores: 8, MachineLoad: protocol.MachineLoad{Load1: 1, MemoryTotalBytes: 64 << 30,
			MemoryAvailableBytes: freeBytes, MemoryPressure: protocol.PressureNormal}},
		Capacity: protocol.Capacity{Available: capacity, Reasons: reasons},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.RecordHeartbeat(t.Context(), m.ID, store.Heartbeat{Epoch: m.Epoch, Report: report, CapacityAvailable: &capacity}); err != nil {
		t.Fatal(err)
	}
}

// The owner's relaunch on a machine short of memory, in a real browser: the console refuses it naming the safety, a
// dialog over the form says so with "Relaunch anyway", and that sends it again over the safety. And the inbox: a
// notice of the console has Reply off, a session's message has, and a refresh keeps the older pages loaded.
func TestTheOverrideDialogAndTheInboxInABrowser(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	ctx := t.Context()
	cookie := w.signIn()

	// beta: a labd that takes an override, healthy while the owner launches a worker there, which then ends.
	now := w.st.Now()
	grant, err := w.st.CreateJoinGrant(ctx, store.JoinGrant{ID: w.st.NewID(), SecretDigest: "s-beta", MachineName: "beta", CreatedBy: "owner",
		ExpiresAt: now.Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	beta, err := w.st.RegisterMachine(ctx, store.Registration{GrantID: grant.ID, SecretDigest: "s-beta", MachineID: w.st.NewID(), Name: "beta",
		OS: "linux", Arch: "amd64", LabdVersion: "0.2.30", CredentialDigest: "c-beta"})
	if err != nil {
		t.Fatal(err)
	}
	manifest := json.RawMessage(`{"hostname":"beta","os":"linux","arch":"amd64","tmux":{"present":true},"providers":[],"features":["owner_override"]}`)
	if beta, err = w.st.OpenMachineSession(ctx, beta.ID, store.SessionOpen{Protocol: protocol.Version, LabdVersion: "0.2.30", Manifest: manifest}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.CreateProject(ctx, store.NewProject{Slug: "demo", Name: "Demo", AllowedMachineIDs: []string{beta.ID},
		Repositories: []store.NewRepository{{Slug: "demo", RepoURL: "git@github.com:example/demo.git"}}}, "owner"); err != nil {
		t.Fatal(err)
	}
	w.beat(beta, 40<<30, true)
	if status, body := w.ownerCall(cookie, http.MethodPut, "/v1/projects/demo/repositories/demo/checkouts/beta",
		map[string]string{"path": "/home/user/src/demo"}); status != http.StatusOK {
		t.Fatalf("checkout = %d %s", status, body)
	}
	status, body := w.ownerCall(cookie, http.MethodPost, "/v1/launches", map[string]any{
		"machine": "beta", "project": "demo", "provider": "claude", "mode": "directory", "directory": "/home/user/work", "name": "fix-login",
	})
	if status != http.StatusCreated {
		t.Fatalf("launch = %d %s", status, body)
	}
	var launched struct {
		LaneID string `json:"lane_id"`
		Handle string `json:"handle"`
	}
	if err := json.Unmarshal([]byte(body), &launched); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.st.EndSession(ctx, launched.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	w.beat(beta, 2<<30, false)

	// The inbox: a notice of the console, and 250 messages of the session that asked the seeded request, more than the
	// Inbox's page of 200. The seeded request's own message is Approvals' (it leaves the inbox while approvals_in_inbox
	// is off, its default), so it is taken out: the count below is the same with or without that rule.
	if err := w.st.RawExec(ctx, "DELETE FROM messages WHERE address = 'owner'"); err != nil {
		t.Fatal(err)
	}
	asker, err := w.st.ListSessions(ctx, store.SessionFilter{Kind: store.KindObserved, Limit: 1})
	if err != nil || len(asker) != 1 {
		t.Fatalf("the asking session: %v %v", asker, err)
	}
	send := func(kind, from, body string) {
		t.Helper()
		if err := w.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
			seq, err := tx.NextSenderSeq(ctx, kind, from)
			if err != nil {
				return err
			}
			msgKind := store.MsgNotice
			if kind == store.FromSession {
				msgKind = protocol.MessageInstruction
			}
			_, _, err = tx.CreateMessage(ctx, store.NewMessage{Address: protocol.AddressOwner, FromKind: kind, FromID: from, SenderSeq: seq,
				Kind: msgKind, Body: body})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 250 {
		send(store.FromSession, asker[0].LaneID, fmt.Sprintf("question %03d from the session", i))
	}
	send(store.FromSystem, store.SystemActor.ID, "a notice of the console")
	// An hour old, each card says "1h" ago through every redraw below, so a card whose message did not change is not
	// drawn again only because a second passed between two reads.
	if err := w.st.RawExec(ctx, "UPDATE messages SET created_at = created_at - 3600000"); err != nil {
		t.Fatal(err)
	}

	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox, chromedp.WindowSize(1280, 1000))
	alloc, cancelAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelAlloc()
	bctx, cancel := chromedp.NewContext(alloc)
	defer cancel()
	var mu sync.Mutex
	var errs []string
	if err := chromedp.Listen(bctx, func(ev any) {
		if e, ok := ev.(*runtime.EventExceptionThrown); ok {
			mu.Lock()
			errs = append(errs, e.ExceptionDetails.Text)
			mu.Unlock()
		}
	}); err != nil {
		t.Fatal(err)
	}
	httpOnly := true
	if err := chromedp.Do(bctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
			Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
		return err
	})); err != nil {
		t.Fatal(err)
	}
	eval := func(js string) string {
		t.Helper()
		got, err := chromedp.Run(bctx, evaluate[string](js))
		if err != nil {
			t.Fatalf("%s: %v", js, err)
		}
		return got
	}
	click := func(dialogText, button string) {
		t.Helper()
		js := fmt.Sprintf(`(function(){var d=[].filter.call(document.querySelectorAll('dialog[open]'),function(d){return d.textContent.indexOf(%q)>=0;}).pop();
			if(!d)return 'no dialog';var b=[].filter.call(d.querySelectorAll('button'),function(b){return (b.getAttribute('aria-label') || b.textContent)===%q;})[0];
			if(!b)return 'no button';return __browserClick(b,true,true) ? 'ok' : 'not ready';})()`, dialogText, button)
		checkPoll(bctx, t, `(`+js+`) === 'ok'`)
	}

	// The session's page: Relaunch, refused, the dialog that names the safety, Relaunch anyway.
	if err := chromedp.Do(bctx, chromedp.Navigate(w.base+"/#/sessions/"+launched.Handle), poll(`document.querySelector(".btn.primary") !== null`)); err != nil {
		t.Fatal(err)
	}
	if got := eval(`(function(){var b=[].filter.call(document.querySelectorAll('button'),function(b){return (b.getAttribute('aria-label') || b.textContent)==='Relaunch';})[0];if(!b)return 'none';__browserClick(b);return 'ok';})()`); got != "ok" {
		t.Fatalf("Relaunch button: %s", got)
	}
	click("Starts generation 2", "Relaunch")
	click("A machine safety blocks this", "Relaunch anyway")
	// The session history is the app's signal that the relaunch committed and the view redrew.
	checkPoll(bctx, t, `document.body.textContent.includes('launched over: memory low')`)
	relaunched, err := w.st.GetSession(ctx, launched.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	var item protocol.LaunchItem
	if err := json.Unmarshal(relaunched.LaunchSpec, &item); err != nil || relaunched.Generation != 2 || !item.OwnerOverride || relaunched.State != store.StatePending {
		t.Errorf("the relaunch over the safety: generation %d, state %s, item %+v, %v", relaunched.Generation, relaunched.State, item, err)
	}

	// The Inbox: a conversation for each of the session's messages, the open one with a composer that replies, and the
	// console's notice in the digest, whose Reply is off since it names no session.
	// The first page is 200 messages, newest first: the notice and 199 questions.
	if err := chromedp.Do(bctx, chromedp.Navigate(w.base+"/#/inbox"), poll(`document.querySelectorAll('.ib-row').length === 199 && !!document.querySelector('.ib-thread .ib-input') && !!document.querySelector('.ib-more button')`)); err != nil {
		t.Fatal(err)
	}
	if got := eval(`String(!document.querySelector('.ib-thread .ib-input').disabled && !document.querySelector('.ib-thread .ib-send').disabled)`); got != "true" {
		t.Errorf("the open conversation's composer is off")
	}
	eval(`__browserClick(document.querySelector('.ib-digest-head')); 'ok'`)
	checkPoll(bctx, t, `(function(){var n=[].filter.call(document.querySelectorAll('li.ib-notice'),function(li){return li.textContent.indexOf('a notice of the console')>=0;})[0];
		var b=n&&n.querySelector('button[aria-label="Reply"]');return !!b&&b.disabled;})()`)
	// Older conversations reads the rest: the 250 questions, and no next page.
	eval(`__browserClick(document.querySelector('.ib-more button')); 'ok'`)
	checkPoll(bctx, t, `document.querySelectorAll('.ib-row').length === 250 && !document.querySelector('.ib-more button')`)
	// Open the oldest conversation, from the older page, then refresh (Mark all read; a live event and the fallback
	// timer call the same read): the older page stays, and so do the open conversation and its row.
	oldest := `[].filter.call(document.querySelectorAll('.ib-row'),function(r){return r.textContent.indexOf('question 000 from the session')>=0;})[0]`
	eval(`(function(){var r=` + oldest + `;r.scrollIntoView({block:'center'});window.oldest=r.getAttribute('data-thread');__browserClick(r);return 'ok';})()`)
	checkPoll(bctx, t, `document.querySelector('.ib-thread').getAttribute('data-thread') === window.oldest && location.hash === '#/inbox?thread=' + window.oldest`)
	markAllRead := `(function(){var m=document.querySelector('.ib-filterbar .ib-menu');m.open=true;__browserClick([].filter.call(m.querySelectorAll('.ib-menu-item'),function(b){return b.textContent==='Mark all read';})[0]);return 'ok';})()`
	refreshMark := w.rec.count()
	eval(`window.inboxReadMark = performance.getEntriesByType('resource').filter(r=>new URL(r.name).pathname==='/v1/inbox').length; 'ok'`)
	eval(markAllRead)
	checkPoll(bctx, t, `document.querySelector('.ib-lede').textContent.endsWith(' 0 unread') && document.querySelectorAll('.ib-row').length === 250 && document.querySelector('.ib-row.active').getAttribute('data-thread') === window.oldest && document.querySelector('.ib-thread').getAttribute('data-thread') === window.oldest`,
		`performance.getEntriesByType('resource').filter(r=>new URL(r.name).pathname==='/v1/inbox').length > window.inboxReadMark`)
	if !inboxReadSince(w, refreshMark) {
		t.Error("the Inbox was not read again after Mark all read")
	}
	// Dismiss far down the list, from the open conversation's menu: the list stays where it was, and the row stops
	// waiting. Safari has no scroll anchoring, which hid such jumps in Chromium: it is turned off here as Safari has it.
	eval(`document.querySelector('.ib-list').style.overflowAnchor = 'none'; 'ok'`)
	reads := `performance.getEntriesByType('resource').filter(r=>new URL(r.name).pathname==='/v1/inbox').length`
	before := eval(`(function(){var rows=document.querySelectorAll('.ib-row.waiting');var x=rows[Math.floor(rows.length/2)];if(!x)return 'none';
		x.scrollIntoView({block:'center'});window.dismissed=x.getAttribute('data-thread');__browserClick(x);return String(Math.round(document.querySelector('.ib-list').scrollTop));})()`)
	if before == "none" || before == "0" {
		t.Fatalf("no waiting row far down the Inbox (scrollTop %s)", before)
	}
	checkPoll(bctx, t, `document.querySelector('.ib-thread').getAttribute('data-thread') === window.dismissed`)
	mark := w.rec.count()
	eval(`window.inboxReadMark = ` + reads + `; 'ok'`)
	eval(`(function(){var m=document.querySelector('.ib-thread .ib-menu');m.open=true;var b=[].filter.call(m.querySelectorAll('.ib-menu-item'),function(b){return b.textContent==='Dismiss';})[0];__browserClick(b);return 'ok';})()`)
	checkPoll(bctx, t, `(function(){var r=document.querySelector('.ib-row[data-thread="'+window.dismissed+'"]');return !!r && !r.classList.contains('waiting');})()`, reads+` > window.inboxReadMark`)
	if !inboxReadSince(w, mark) {
		t.Error("the Inbox was not read again after Dismiss")
	}
	if after := eval(`String(Math.round(document.querySelector('.ib-list').scrollTop))`); after != before {
		t.Errorf("after Dismiss the list is at scrollTop %s, want %s", after, before)
	}
	// Selection mode: a waiting conversation's box selects its messages, the bar names the session, and Done leaves.
	eval(`(function(){var m=document.querySelector('.ib-filterbar .ib-menu');m.open=true;__browserClick(m.querySelectorAll('.ib-menu-item')[0]);return 'ok';})()`)
	checkPoll(bctx, t, `!!document.querySelector('.ib-row.waiting input.ib-pick') && !document.querySelector('.select-bar').classList.contains('hidden')`)
	eval(`__browserClick(document.querySelector('.ib-row.waiting')); 'ok'`)
	checkPoll(bctx, t, `/^1 selected from /.test(document.querySelector('.select-bar .select-count').textContent) && !!document.querySelector('.ib-row.picked input.ib-pick:checked')`)
	eval(`__browserClick(document.querySelector('.select-bar .select-clear')); 'ok'`)
	checkPoll(bctx, t, `document.querySelector('.select-bar').classList.contains('hidden') && !document.querySelector('.ib-pick')`)
	// Select two conversations of the older page, refresh, and answer them together: the selection survives the
	// refresh, and one answer to the session closes both.
	eval(`(function(){var m=document.querySelector('.ib-filterbar .ib-menu');m.open=true;__browserClick(m.querySelectorAll('.ib-menu-item')[0]);return 'ok';})()`)
	pickRow := func(text string) {
		t.Helper()
		eval(`(function(){var r=[].filter.call(document.querySelectorAll('.ib-row'),function(r){return r.textContent.indexOf(` + jsString(text) + `)>=0;})[0];r.scrollIntoView({block:'center'});__browserClick(r);return 'ok';})()`)
	}
	pickRow("question 001 from the session")
	checkPoll(bctx, t, `/^1 selected from /.test(document.querySelector('.select-bar .select-count').textContent)`)
	pickRow("question 002 from the session")
	checkPoll(bctx, t, `/^2 selected from /.test(document.querySelector('.select-bar .select-count').textContent)`)
	refreshMark = w.rec.count()
	eval(`window.inboxReadMark = performance.getEntriesByType('resource').filter(r=>new URL(r.name).pathname==='/v1/inbox').length; 'ok'`)
	eval(markAllRead)
	checkPoll(bctx, t, `/^2 selected from /.test(document.querySelector('.select-bar .select-count').textContent) && document.querySelectorAll('.ib-row.picked').length === 2 && document.querySelectorAll('.ib-row').length === 250`,
		`performance.getEntriesByType('resource').filter(r=>new URL(r.name).pathname==='/v1/inbox').length > window.inboxReadMark`)
	if !inboxReadSince(w, refreshMark) {
		t.Error("the selected Inbox was not read again")
	}
	// Answer together opens on both, from the older page (this world's session cannot take a message, so the answer's
	// own submission is TestAnswerTogetherInTheInboxInABrowser's); Cancel keeps the selection.
	eval(`__browserClick(document.querySelector('.select-bar .btn.primary')); 'ok'`)
	checkPoll(bctx, t, `(function(){var d=[].filter.call(document.querySelectorAll('dialog[open]'),function(d){return d.textContent.indexOf('Answer 2 messages')>=0;})[0];
		return !!d && /question 001 from the session/.test(d.textContent) && /question 002 from the session/.test(d.textContent);})()`)
	click("Answer 2 messages", "Cancel")
	checkPoll(bctx, t, `!document.querySelector('dialog[open]') && /^2 selected from /.test(document.querySelector('.select-bar .select-count').textContent)`)
	mu.Lock()
	defer mu.Unlock()
	if len(errs) > 0 {
		t.Errorf("errors in the page: %q", errs)
	}
}

// inboxReadSince checks the server-side completion evidence after a DOM predicate has observed the redraw.
func inboxReadSince(w *world, mark int) bool {
	for _, request := range w.rec.since(mark) {
		if request.Method == http.MethodGet && request.Path == "/v1/inbox" {
			return true
		}
	}
	return false
}
