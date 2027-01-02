//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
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

	// The inbox: a notice of the console, and 60 messages of the session that asked the seeded request.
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
	for i := range 60 {
		send(store.FromSession, asker[0].LaneID, fmt.Sprintf("question %02d from the session", i))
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

	// The inbox: Reply on a session's message; on the console's notice, which names no session, Reply is off.
	if err := chromedp.Do(bctx, chromedp.Navigate(w.base+"/#/inbox"), poll(`document.querySelector("article.message") !== null`)); err != nil {
		t.Fatal(err)
	}
	replies := `(function(){var out=[];[].forEach.call(document.querySelectorAll('article.message'),function(a){
		var b=[].filter.call(a.querySelectorAll('button'),function(b){return (b.getAttribute('aria-label') || b.textContent)==='Reply';})[0];
		var r=!b?'none':b.disabled?'off':'on';
		if(a.textContent.indexOf('a notice of the console')>=0)out.push('notice:'+r);
		if(a.textContent.indexOf('question 59 from the session')>=0)out.push('session:'+r);});return out.join(',');})()`
	if got := eval(replies); got != "session:on,notice:off" && got != "notice:off,session:on" {
		t.Errorf("Reply on the inbox's cards = %q", got)
	}
	count := `String(document.querySelectorAll('article.message').length)`
	if got := eval(count); got != "50" {
		t.Errorf("the inbox's first page holds %s messages, want 50", got)
	}
	if got := eval(`(function(){var b=[].filter.call(document.querySelectorAll('button'),function(b){return (b.getAttribute('aria-label') || b.textContent)==='Older messages';})[0];if(!b)return 'none';__browserClick(b);return 'ok';})()`); got != "ok" {
		t.Fatalf("Older messages: %s", got)
	}
	// 61: the 60 questions and the notice; the seeded request stays on the Approvals page (approvals_in_inbox is off by default).
	checkPoll(bctx, t, `document.querySelectorAll('article.message').length === 61`)

	if got := eval(count); got != "61" {
		t.Fatalf("after Older messages the inbox holds %s messages, want 61", got)
	}
	// A refresh of the view (here after "Mark all read"; a live event and the fallback timer call the same load)
	// reads again as many messages as it has loaded, so the older page stays (it showed the first 50 only before).
	reads := `performance.getEntriesByType('resource').filter(r=>new URL(r.name).pathname==='/v1/inbox').length`
	mark := w.rec.count()
	eval(`window.inboxReadMark = ` + reads + `; 'ok'`)
	if got := eval(`(function(){var b=[].filter.call(document.querySelectorAll('button'),function(b){return (b.getAttribute('aria-label') || b.textContent)==='Mark all read';})[0];if(!b)return 'none';__browserClick(b);return 'ok';})()`); got != "ok" {
		t.Fatalf("Mark all read: %s", got)
	}
	// A completed inbox resource is the app signal; the title proves the redraw.
	checkPoll(bctx, t, `!/ new\)/.test(document.querySelector('.page-head h1').textContent)`, reads+` > window.inboxReadMark`)
	refreshed := inboxReadSince(w, mark)

	if got := eval(count); !refreshed || got != "61" {
		t.Errorf("after a refresh the inbox holds %s messages (refreshed %t), want 61", got, refreshed)
	}
	// Dismiss far down the list keeps the page where it was: the list is rebuilt in place, not from the top. Safari
	// has no scroll anchoring, which hid this in Chromium: it is turned off here as Safari has it.
	eval(`document.documentElement.style.overflowAnchor = 'none'; document.body.style.overflowAnchor = 'none'; 'ok'`)
	before := eval(`(function(){var b=[].filter.call(document.querySelectorAll('article.message button'),function(b){return (b.getAttribute('aria-label') || b.textContent)==='Dismiss';});
		var x=b[Math.floor(b.length/2)];if(!x)return 'none';x.scrollIntoView({block:'center'});return String(Math.round(window.scrollY));})()`)
	if before == "none" || before == "0" {
		t.Fatalf("no Dismiss far down the inbox (scrollY %s)", before)
	}
	// The cards that did not change are kept, not rebuilt: mark the first one and find it again after the redraw.
	eval(`document.querySelector('article.message').dataset.kept = 'yes'; 'ok'`)
	mark = w.rec.count()
	eval(`window.inboxReadMark = ` + reads + `; 'ok'`)
	target := eval(`(function(){var b=[].filter.call(document.querySelectorAll('article.message button'),function(b){return (b.getAttribute('aria-label') || b.textContent)==='Dismiss';});
		var x=b[Math.floor(b.length/2)];var card=x.closest('article.message');var body=card.querySelector('.body').textContent;
		if(!card.classList.contains('unread'))return 'not new: '+body;
		var r=x.getBoundingClientRect();__browserClick(document.elementFromPoint(r.left+r.width/2,r.top+r.height/2));return body;})()`)
	if strings.HasPrefix(target, "not new: ") {
		t.Fatalf("the card to dismiss is not drawn as new: %s", target)
	}

	// Wait for the redraw itself: the dismissed card says so and has lost its new ring and needs-answer border.
	settled := `(function(){var c=[].filter.call(document.querySelectorAll('article.message'),function(a){return a.querySelector('.body').textContent===` + strconv.Quote(target) + `;})[0];
		return String(!!c && c.textContent.indexOf('dismissed')>=0 && !c.classList.contains('unread') && !c.classList.contains('needs-answer'));})()`
	checkPoll(bctx, t, `(`+settled+`) === 'true'`, reads+` > window.inboxReadMark`)
	reread := inboxReadSince(w, mark)

	after := eval(`String(Math.round(window.scrollY))`)
	if !reread || after == "0" || after != before {
		t.Errorf("after Dismiss the page is at scrollY %s (reread %t), want %s", after, reread, before)
	}
	// The dismissed card loses its new ring and its needs-answer border at once, not after a reload.
	if got := eval(`(function(){var c=[].filter.call(document.querySelectorAll('article.message'),function(a){return a.querySelector('.body').textContent===` + strconv.Quote(target) + `;})[0];
		return c ? c.className : 'missing';})()`); got == "missing" || strings.Contains(got, "unread") || strings.Contains(got, "needs-answer") {
		t.Errorf("the dismissed card's classes = %q, want neither unread nor needs-answer", got)
	}
	if got := eval(`String(!!document.querySelector('article.message[data-kept="yes"]'))`); got != "true" {
		t.Errorf("after Dismiss the unchanged cards were rebuilt")
	}
	if got := eval(count); got != "61" {
		t.Errorf("after Dismiss the inbox holds %s messages, want 61", got)
	}
	// Select a card, then Clear: the card is drawn again from the selection, unticked; the same for a card that was
	// drawn selected and is then unticked before Clear.
	pickState := `(function(){var a=document.querySelectorAll('article.message input.pick')[0].closest('article.message');
		return JSON.stringify({checked:a.querySelector('input.pick').checked, selected:a.classList.contains('selected'), bar:!document.querySelector('.select-bar').classList.contains('hidden')});})()`
	clickPick := `(function(){__browserClick(document.querySelectorAll('article.message input.pick')[0]);return 'ok';})()`
	clickClear := `(function(){var b=document.querySelector('.select-bar .select-clear');if(!b)return 'none';__browserClick(b);return 'ok';})()`
	eval(clickPick)
	if got := eval(pickState); got != `{"checked":true,"selected":true,"bar":true}` {
		t.Fatalf("after ticking a card: %s", got)
	}
	if got := eval(clickClear); got != "ok" {
		t.Fatalf("Clear: %s", got)
	}
	if got := eval(pickState); got != `{"checked":false,"selected":false,"bar":false}` {
		t.Errorf("after Clear the ticked card = %s, want unticked and the bar hidden", got)
	}
	// A card drawn selected: tick it and let the list be read and drawn again (Mark all read), then untick it, tick
	// another so the bar stays, and Clear.
	eval(clickPick)
	mark = w.rec.count()
	eval(`window.inboxReadMark = ` + reads + `; 'ok'`)
	eval(`(function(){var b=[].filter.call(document.querySelectorAll('button'),function(b){return (b.getAttribute('aria-label') || b.textContent)==='Mark all read';})[0];__browserClick(b);return 'ok';})()`)
	checkPoll(bctx, t, `(`+pickState+`) === '{"checked":true,"selected":true,"bar":true}'`, reads+` > window.inboxReadMark`)
	if !inboxReadSince(w, mark) {
		t.Fatal("the selected inbox was not read again")
	}

	eval(clickPick)
	eval(`(function(){__browserClick(document.querySelectorAll('article.message input.pick')[1]);return 'ok';})()`)
	if got := eval(clickClear); got != "ok" {
		t.Fatalf("Clear: %s", got)
	}
	if got := eval(`String([].some.call(document.querySelectorAll('article.message'),function(a){return a.classList.contains('selected')||(a.querySelector('input.pick')||{}).checked;}))`); got != "false" {
		t.Errorf("after the second Clear a card is still drawn selected")
	}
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
