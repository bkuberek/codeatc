//go:build browser

package browser

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// seatMore stores one more live session of project demo on alpha, as a discovered session that can receive when it
// has a pane, and keeps it in the fleet under the key.
func (w *commandWorld) seatMore(key, title string, pane bool) store.Session {
	w.t.Helper()
	w.late++
	pid, started := 7000+w.late, w.stamp.Add(-time.Duration(w.late)*time.Minute).UnixMilli()
	d := store.Discovered{MachineID: w.fleet["workerA"].MachineID, Provider: store.ProviderClaude, Role: store.RoleWorker, State: store.StateWorking,
		StateSource: store.StateSourceRegistry, PID: &pid, ProcessStartedAt: &started, CWD: "/home/user/demo", Title: title,
		ProviderSessionID: fmt.Sprintf("psid-late-%d", w.late), ProjectID: w.project.ID}
	if pane {
		d.TmuxSocket, d.TmuxTarget = "/tmp/tmux-1000/default", fmt.Sprintf("demo:@%d.%%%d", 100+w.late, 100+w.late)
	}
	s, _, err := w.st.DiscoverSession(w.t.Context(), d)
	if err != nil {
		w.t.Fatal(err)
	}
	w.fleet[key] = s
	w.live++
	return s
}

// A desk's radar in the light scheme, which the tests of the composer's guards share.
var guardCase = commandCase{name: "desk-normal-light", size: "desk", scheme: "light", mode: "normal", width: 1440, height: 900}

// guardProbes put the page's own calls where the test can see and steer them: the composer's previews can be frozen at
// the last answer (a preview that has gone stale, which the console is not asked to produce) or held back, each broadcast the page
// sends is noted with its ID and recipients, and the toasts the page shows are noted as they appear.
const guardProbes = `(() => {
  const API = LabAPI, preview = API.broadcastPreview, send = API.sendBroadcast;
  let last = null;
  window.__frozen = false; window.__sent = []; window.__toasts = []; window.__hold = false; window.__held = 0;
  // While held, a read of the preview does not answer until __release is called.
  API.broadcastPreview = function () {
    if (window.__hold) {
      const args = arguments; window.__held++;
      return new Promise((resolve) => { window.__release = () => { window.__hold = false; resolve(preview.apply(API, args).then((r) => (last = r))); }; });
    }
    if (window.__frozen && last) return Promise.resolve(last);
    return preview.apply(API, arguments).then((r) => (last = r));
  };
  // A refusal for changed recipients ends the frozen preview, as the next read would.
  API.sendBroadcast = function (req) {
    window.__sent.push({ id: req.id, recipients: req.recipients.length, body: req.body });
    return send.apply(API, arguments).catch((e) => { if (e && e.code === 'recipients_changed') window.__frozen = false; throw e; });
  };
  new MutationObserver((ms) => { for (const m of ms) for (const n of m.addedNodes) if (n.nodeType === 1 && n.classList.contains('toast')) window.__toasts.push({ text: n.firstChild.textContent, error: n.classList.contains('error') }); })
    .observe(document.documentElement, { childList: true, subtree: true });
  return 'ok';
})()`

// openComposer opens the composer by filter with the Message sessions control, once the radar is up.
func (r *commandRun) openComposer() {
	r.t.Helper()
	r.pressAndWait(".radar-message-toggle", "the composer to open", `document.querySelector('.radar-panel.radar-composing') && document.querySelector('.bc-source [data-source=filter][aria-pressed=true]')`)
}

// typeMessage puts text in the composer's message.
func (r *commandRun) typeMessage(text string) {
	r.t.Helper()
	r.focusField(".bc-text")
	r.p.keys(text)
	r.p.waitFor(fmt.Sprintf(`document.querySelector('.bc-text').value === %s`, js(text)))
}

// toasted waits for a toast with this text to have been shown, and answers whether it was an error's.
func (r *commandRun) toasted(text string) bool {
	r.t.Helper()
	cond := fmt.Sprintf(`window.__toasts.some((t) => t.text === %s)`, js(text))
	r.p.waitFor(cond)
	return r.p.read(fmt.Sprintf(`String(window.__toasts.find((t) => t.text === %s).error)`, js(text))) == "true"
}

// The composer's guards against what the console can refuse and what the page can get wrong (messaging.md, "Owner
// broadcasts"; console-api.md, "The radar"): Send waits for the preview of a changed selection; a send refused with
// recipients_changed shows the fresh preview and goes again with the same ID; a refused 429 shows the rate line and
// keeps Send off.
func TestRadarBroadcastGuards(t *testing.T) {
	path := chromium(t)

	t.Run("Send waits for the preview of a changed selection", func(t *testing.T) {
		r := startCommandRun(t, path, newCommandWorld(t), guardCase)
		p := r.p
		r.openRadar()
		p.read(guardProbes)
		r.openComposer()
		r.typeMessage("Pause new launches.")
		p.waitFor(`document.querySelector('.bc-send').getAttribute('aria-label') === 'Send to 4 sessions' && !document.querySelector('.bc-send').disabled`)
		// The change and what follows it happen in one task: the preview of the new selection is not asked for yet, so
		// Send is off and a submit confirms nothing.
		var got struct {
			Disabled bool
			Label    string
			Confirm  bool
		}
		p.decode(`(() => {
      const s = document.querySelector('.bc-filter select[aria-label=Role]');
      s.value = 'coordinators'; s.dispatchEvent(new Event('change'));
      const b = document.querySelector('.bc-send'), disabled = b.disabled;
      __browserClick(b); document.querySelector('.bc-form').requestSubmit();
      return { disabled: disabled, label: b.getAttribute('aria-label'), confirm: !!document.querySelector('dialog.bc-confirm[open]') };
    })()`, &got)
		if !got.Disabled || got.Confirm {
			r.t.Errorf("right after the selection changed: Send disabled %v, a confirmation open %v (label %q)", got.Disabled, got.Confirm, got.Label)
		}
		p.waitFor(`document.querySelector('.bc-send').getAttribute('aria-label') === 'Send to 1 session' && !document.querySelector('.bc-send').disabled && document.querySelector('.bc-count').textContent === '1 session'`)
		if p.read(`String(!!document.querySelector('dialog.bc-confirm[open]'))`) != "false" {
			t.Error("a confirmation opened for a send the owner never pressed")
		}
		if errs := p.errs(); len(errs) > 0 {
			t.Fatal(errs)
		}
	})

	t.Run("a refresh the live feed asks for leaves Send on", func(t *testing.T) {
		w := newCommandWorld(t)
		r := startCommandRun(t, path, w, guardCase)
		p := r.p
		r.openRadar()
		p.read(guardProbes)
		r.openComposer()
		r.typeMessage("Pause new launches.")
		p.waitFor(`document.querySelector('.bc-send').getAttribute('aria-label') === 'Send to 4 sessions' && !document.querySelector('.bc-send').disabled`)
		// A session joins; the read the live feed asks for is held, and Send stays on for the preview that shows.
		p.read(`window.__hold = true, ''`)
		w.seatMore("late", "Late worker", true)
		p.waitFor(`window.__held >= 1`)
		if got := p.read(`document.querySelector('.bc-send').getAttribute('aria-label') + '|' + document.querySelector('.bc-send').disabled`); got != "Send to 4 sessions|false" {
			t.Errorf("Send while the refresh is read = %s", got)
		}
		p.read(`window.__release(), ''`)
		p.waitFor(`document.querySelector('.bc-count').textContent === '5 sessions' && document.querySelector('.bc-send').getAttribute('aria-label') === 'Send to 5 sessions' && !document.querySelector('.bc-send').disabled`)
		if errs := p.errs(); len(errs) > 0 {
			t.Fatal(errs)
		}
	})

	t.Run("recipients changed shows the fresh preview, and the retry keeps its ID", func(t *testing.T) {
		w := newCommandWorld(t)
		r := startCommandRun(t, path, w, guardCase)
		p := r.p
		r.openRadar()
		p.read(guardProbes)
		r.openComposer()
		noRoute, pending := w.skipped("noroute", reasonNoRoute), w.skipped("pending", reasonNotStarted)
		r.recipients(4, w.ordered("coordinator", "reviewer", "workerA", "workerB"), []string{noRoute, pending})
		r.typeMessage("Check in with a one-line status.")
		p.waitFor(`document.querySelector('.bc-send').getAttribute('aria-label') === 'Send to 4 sessions' && !document.querySelector('.bc-send').disabled`)

		// A session joins while the owner holds a preview of four: the page's preview goes stale, and the console
		// resolves the selection again at the send.
		p.read(`window.__frozen = true, ''`)
		w.seatMore("late", "Late worker", true)
		r.pressAndWait(".bc-send", "the confirmation", `document.querySelector('dialog.bc-confirm[open]')`)
		if got := p.read(`document.querySelector('dialog.bc-confirm h2').textContent`); got != "Send to 4 sessions?" {
			t.Errorf("the confirmation = %q", got)
		}
		r.pressAndWait("dialog.bc-confirm button[type=submit]", "the refusal to show the fresh preview",
			`document.querySelector('.bc-error')?.textContent === 'The recipients changed. Check them and send again.' && document.querySelector('.bc-count').textContent === '5 sessions'`)
		r.recipients(5, w.ordered("coordinator", "reviewer", "workerA", "workerB", "late"), []string{noRoute, pending})
		p.waitFor(`document.querySelector('.bc-send').getAttribute('aria-label') === 'Send to 5 sessions' && !document.querySelector('.bc-send').disabled`)
		if got := p.read(`document.querySelector('.bc-text').value`); got != "Check in with a one-line status." {
			t.Errorf("the refusal took the text: %q", got)
		}
		var list struct {
			Broadcasts []struct{ ID string } `json:"broadcasts"`
		}
		w.get("/v1/broadcasts", &list)
		if len(list.Broadcasts) != 0 {
			t.Fatalf("a refused send stored %+v", list.Broadcasts)
		}

		// Sent again after looking at the five, it goes with the ID the first try had.
		r.pressAndWait(".bc-send", "the confirmation of the five", `document.querySelector('dialog.bc-confirm[open]')`)
		if got := p.read(`document.querySelector('dialog.bc-confirm h2').textContent`); got != "Send to 5 sessions?" {
			t.Errorf("the second confirmation = %q", got)
		}
		r.pressAndWait("dialog.bc-confirm button[type=submit]", "the confirmation to close", `!document.querySelector('dialog.bc-confirm[open]')`)
		id := r.sentBroadcast("Sent to 5 sessions.")
		var sent []struct {
			ID         string
			Recipients int
		}
		p.decode(`window.__sent`, &sent)
		if len(sent) != 2 || sent[0].ID != id || sent[1].ID != id || sent[0].Recipients != 4 || sent[1].Recipients != 5 || !protocol.ValidULID(id) {
			t.Errorf("the page sent %+v, want two tries of %s naming 4 and then 5 recipients", sent, id)
		}
		b := w.broadcast(id)
		r.checkRows(b, []string{"coordinator", "reviewer", "workerA", "workerB", "late"}, "Check in with a one-line status.")
		w.get("/v1/broadcasts", &list)
		if len(list.Broadcasts) != 1 || list.Broadcasts[0].ID != id {
			t.Errorf("the broadcasts = %+v, want only %s", list.Broadcasts, id)
		}
		if errs := p.errs(); len(errs) > 0 {
			t.Fatal(errs)
		}
	})

	// holdBroadcast keeps the next POST of a broadcast in flight until release is called, and waits for it to arrive.
	holdBroadcast := func(w *commandWorld) (arrived <-chan struct{}, release func()) {
		in, out := make(chan struct{}), make(chan struct{})
		var once sync.Once
		hold := func(req *http.Request) {
			if req.Method != http.MethodPost || req.URL.Path != "/v1/broadcasts" {
				return
			}
			once.Do(func() { close(in) })
			select {
			case <-out:
			case <-req.Context().Done():
			case <-t.Context().Done():
			}
		}
		w.rec.hold.Store(&hold)
		return in, func() { w.rec.hold.Store(nil); close(out) }
	}
	await := func(t *testing.T, ch <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(20 * time.Second):
			t.Fatalf("waiting for %s", what)
		}
	}

	t.Run("text typed while a send is in flight stays", func(t *testing.T) {
		w := newCommandWorld(t)
		r := startCommandRun(t, path, w, guardCase)
		p := r.p
		r.openRadar()
		p.read(guardProbes)
		r.openComposer()
		r.typeMessage("Report in.")
		p.waitFor(`document.querySelector('.bc-send').getAttribute('aria-label') === 'Send to 4 sessions' && !document.querySelector('.bc-send').disabled`)
		arrived, release := holdBroadcast(w)
		r.pressAndWait(".bc-send", "the confirmation", `document.querySelector('dialog.bc-confirm[open]')`)
		r.press("dialog.bc-confirm button[type=submit]")
		await(t, arrived, "the broadcast to reach the console")
		// The owner goes on typing while the console holds the send.
		r.pressAndWait(".bc-text", "the message to take the focus", `document.activeElement === document.querySelector('.bc-text') && document.querySelector('.bc-send').disabled`)
		p.keys(" And the branch.")
		p.waitFor(`document.querySelector('.bc-text').value === 'Report in. And the branch.'`)
		release()
		r.sentBroadcast("Sent to 4 sessions.")
		p.waitFor(`document.querySelector('.bc-last') && !document.querySelector('.bc-last').classList.contains('hidden')`)
		if got := p.read(`document.querySelector('.bc-text').value`); got != "Report in. And the branch." {
			t.Errorf("the text after the send = %q: what the owner typed meanwhile was cleared", got)
		}
		if errs := p.errs(); len(errs) > 0 {
			t.Fatal(errs)
		}
	})

	t.Run("a send in flight when the dialog is cancelled still completes", func(t *testing.T) {
		w := newCommandWorld(t)
		r := startCommandRun(t, path, w, guardCase)
		p := r.p
		p.navigate(w.base + "/#/")
		p.waitFor(`document.querySelector('.view-toggle [data-view=list][aria-pressed=true]') && document.querySelector('.session-rows')`)
		p.read(guardProbes)
		r.pressExpr(`[...document.querySelectorAll('.page-head-actions .btn')].find((b) => b.textContent === 'Broadcast')`)
		p.waitFor(`document.querySelector('dialog.broadcast-dialog[open] .bc-count')?.textContent === '4 sessions'`)
		r.pressAndWait("dialog.broadcast-dialog .bc-text", "the message to take the focus", `document.activeElement === document.querySelector('dialog.broadcast-dialog .bc-text')`)
		p.keys("Stand by.")
		p.waitFor(`document.querySelector('dialog.broadcast-dialog .bc-send').getAttribute('aria-label') === 'Send to 4 sessions' && !document.querySelector('dialog.broadcast-dialog .bc-send').disabled`)
		arrived, release := holdBroadcast(w)
		r.pressAndWait("dialog.broadcast-dialog .bc-send", "the confirmation", `document.querySelector('dialog.bc-confirm[open]')`)
		r.press("dialog.bc-confirm button[type=submit]")
		await(t, arrived, "the broadcast to reach the console")
		r.pressAndWait("dialog.broadcast-dialog .bc-actions button", "the dialog to close", `!document.querySelector('dialog.broadcast-dialog')`)
		release()
		id := r.sentBroadcast("Sent to 4 sessions.")
		r.checkRows(w.broadcast(id), []string{"coordinator", "reviewer", "workerA", "workerB"}, "Stand by.")
		if errs := p.errs(); len(errs) > 0 {
			t.Fatal(errs)
		}
	})

	t.Run("a rate limit shows its line and keeps Send off", func(t *testing.T) {
		w := newCommandWorld(t)
		ctx := t.Context()
		sentEvent := func() {
			t.Helper()
			id := w.st.NewID()
			if _, err := w.st.AppendEvent(ctx, store.NewEvent{Type: protocol.EventMessageBroadcastSent, Actor: store.OwnerActor("owner"),
				Subject: store.Subject{Kind: store.SubjectMessage, ID: id},
				Data:    protocol.BroadcastSent{Recipients: []string{}, MessageIDs: []string{}, Kind: protocol.MessageInstruction}}); err != nil {
				t.Fatal(err)
			}
		}
		// 29 broadcasts in the last hour leave room for one.
		for range protocol.MaxBroadcastsPerWindow - 1 {
			sentEvent()
		}
		r := startCommandRun(t, path, w, guardCase)
		p := r.p
		r.openRadar()
		p.read(guardProbes)
		r.openComposer()
		r.typeMessage("The thirtieth.")
		p.waitFor(`document.querySelector('.bc-send').getAttribute('aria-label') === 'Send to 4 sessions' && !document.querySelector('.bc-send').disabled`)
		if got := p.read(`String(document.querySelector('.bc-info').textContent.includes('broadcasts in the last hour'))`); got != "false" {
			t.Error("the preview names a limit that is not reached")
		}

		// Another window sends the thirtieth first; this page's preview still says there is room.
		p.read(`window.__frozen = true, ''`)
		sentEvent()
		r.pressAndWait(".bc-send", "the confirmation", `document.querySelector('dialog.bc-confirm[open]')`)
		r.pressAndWait("dialog.bc-confirm button[type=submit]", "the rate line", `document.querySelector('.bc-error')?.textContent.startsWith('You sent 30 broadcasts')`)
		line := regexp.MustCompile(`^You sent 30 broadcasts in the last hour\. The next can go at ((Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) \d+, )?\d\d:\d\d\.$`)
		if got := p.read(`document.querySelector('.bc-error').textContent`); !line.MatchString(got) {
			t.Errorf("the rate line under Send = %q", got)
		}
		if got := p.read(`[...document.querySelectorAll('.bc-info p')].map((n) => n.textContent).find((t) => t.startsWith('You sent')) || ''`); !line.MatchString(got) {
			t.Errorf("the rate line in the preview = %q", got)
		}
		p.waitFor(`document.querySelector('.bc-send').disabled`)
		if got := p.read(`document.querySelector('.bc-text').value`); got != "The thirtieth." {
			t.Errorf("the refusal took the text: %q", got)
		}
		if p.read(`String(window.__toasts.some((t) => t.text.startsWith('Sent to')))`) != "false" {
			t.Error("a refused broadcast was announced as sent")
		}
		if errs := p.errs(); len(errs) > 0 {
			t.Fatal(errs)
		}
	})
}

// A read of the sessions that fails (the console unreachable for a while) leaves the radar, the composer and what the
// owner typed in it; the error shows as one toast for the run of failures; only leaving Radar view closes the composer.
func TestRadarKeepsTheComposerThroughAFailedRead(t *testing.T) {
	path := chromium(t)
	w := newCommandWorld(t)
	r := startCommandRun(t, path, w, guardCase)
	p := r.p
	r.openRadar()
	p.read(guardProbes)
	p.read(`(() => {
    const real = LabAPI.sessions;
    window.__offline = false; window.__failed = 0;
    LabAPI.sessions = function () {
      if (window.__offline) { window.__failed++; return Promise.reject(new TypeError('Failed to fetch')); }
      return real.apply(LabAPI, arguments);
    };
    return '';
  })()`)
	r.openComposer()
	r.typeMessage("Keep this text.")
	p.waitFor(`document.querySelector('.bc-send').getAttribute('aria-label') === 'Send to 4 sessions' && !document.querySelector('.bc-send').disabled`)
	p.read(`document.querySelector('.bc-text').__kept = 1, document.querySelector('.radar-scope').__kept = 1, ''`)
	shown := w.live

	p.read(`window.__offline = true, ''`)
	w.seatMore("late1", "First late worker", true)
	p.waitFor(`window.__failed >= 1`)
	if !r.toasted("Failed to fetch") {
		t.Error("the failed read did not show as an error toast")
	}
	w.seatMore("late2", "Second late worker", true)
	p.waitFor(`window.__failed >= 2`)
	if got := p.read(`JSON.stringify({composing: !!document.querySelector('.radar-panel.radar-composing'), text: document.querySelector('.bc-text')?.value, kept: document.querySelector('.bc-text')?.__kept === 1,
    scope: document.querySelector('.radar-scope')?.__kept === 1, options: document.querySelectorAll('.radar-scope [role=option]').length, errors: window.__toasts.filter((t) => t.error).length})`); got !=
		fmt.Sprintf(`{"composing":true,"text":"Keep this text.","kept":true,"scope":true,"options":%d,"errors":1}`, shown) {
		t.Errorf("after the failed reads: %s", got)
	}

	// The console comes back: the radar shows the sessions, and the same composer is still there.
	p.read(`window.__offline = false, ''`)
	w.seatMore("late3", "Third late worker", true)
	p.waitFor(fmt.Sprintf(`document.querySelectorAll('.radar-scope [role=option]').length === %d`, w.live))
	if got := p.read(`String(document.querySelector('.bc-text')?.__kept === 1 && document.querySelector('.bc-text').value === 'Keep this text.')`); got != "true" {
		t.Error("the composer was replaced when the sessions came back")
	}

	// Leaving Radar view for the list closes it.
	r.pressAndWait(`.view-toggle [data-view=list]`, "the list", `document.querySelector('.view-toggle [data-view=list][aria-pressed=true]') && document.querySelector('.session-rows')`)
	p.waitFor(`!document.querySelector('.radar-composing') && !document.querySelector('.bc-text')`)
	if errs := p.errs(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

// The chosen sessions' rows and the source buttons are updated in place, so a redraw keeps the focus and the element a
// press lands on; a removed row hands its focus on; the composer's Close returns the focus to what opened it.
func TestRadarComposerKeepsTheFocus(t *testing.T) {
	path := chromium(t)
	w := newCommandWorld(t)
	r := startCommandRun(t, path, w, guardCase)
	p := r.p
	r.openRadar()
	p.read(`(() => { window.__reads = 0; const real = LabAPI.sessions; LabAPI.sessions = function () { window.__reads++; return real.apply(LabAPI, arguments); }; return ''; })()`)
	// A Shift-click on a row of Items opens the composer, which takes the place of the Items; Space chooses the others.
	// Hovering a row pins it and shows its card, which moves the rows: the owner's pointer rests on the row first.
	r.pin("workerA")
	r.press(r.item("workerA"), chromedp.ModifierShift)
	r.chosen("workerA")
	p.read(`document.querySelector('.radar-scope').focus(), ''`)
	for i, k := range []string{"workerB", "reviewer"} {
		for range w.live {
			if p.read(fmt.Sprintf(`String(document.querySelector('.radar-scope').getAttribute('aria-activedescendant') === __blips.find((b) => b.id === %s).optionId)`, js(r.lane(k)))) == "true" {
				break
			}
			p.keys(kb.ArrowRight)
		}
		p.keys(" ")
		r.chosen([]string{"workerA", "workerB", "reviewer"}[:i+2]...)
	}

	// A redraw from the live feed (a session joins and the radar reads again) leaves the rows and the focus where they are.
	p.read(`(() => {
    const buttons = [...document.querySelectorAll('.bc-chosen-list .bc-row button')];
    buttons.forEach((b, i) => { b.__kept = i + 1; });
    document.querySelectorAll('.bc-source button').forEach((b, i) => { b.__kept = 10 + i; });
    buttons[1].focus();
    window.__mark = window.__reads;
    return '';
  })()`)
	w.seatMore("late", "Late worker", true)
	p.waitFor(fmt.Sprintf(`window.__reads > window.__mark && document.querySelectorAll('.radar-scope [role=option]').length === %d`, w.live))
	if got, err := chromedp.Run(p.ctx, chromedp.Evaluate[string](`new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve(JSON.stringify({
    rows: [...document.querySelectorAll('.bc-chosen-list .bc-row button')].map((b) => b.__kept),
    source: [...document.querySelectorAll('.bc-source button')].map((b) => b.__kept),
    focus: document.activeElement.__kept })))))`, chromedp.EvalAwaitPromise)); err != nil || got != `{"rows":[1,2,3],"source":[10,11],"focus":2}` {
		t.Errorf("a redraw replaced what the owner was using: %s, %v", got, err)
	}

	// A press on a Remove button lands, though the rows redraw around it.
	r.pressAndWait(".bc-chosen-list .bc-row:nth-child(3) button", "the third session to leave", `document.querySelectorAll('.bc-chosen-list .bc-row').length === 2`)
	p.waitFor(`document.querySelector('.bc-count').textContent === '2 sessions'`) // the preview of the two marks the rows
	r.chosen("workerA", "workerB")

	// A removed row hands the focus to the next one, and the last to the Chosen button.
	handle := func(k string) string { return w.fleet[k].Handle }
	p.read(`document.querySelector('.bc-chosen-list .bc-row button').focus(), ''`)
	p.keys(kb.Enter)
	p.waitFor(fmt.Sprintf(`document.querySelectorAll('.bc-chosen-list .bc-row').length === 1 && document.activeElement.getAttribute('aria-label') === %s`, js("Remove "+handle("workerB"))))
	p.keys(kb.Enter)
	p.waitFor(`document.querySelectorAll('.bc-chosen-list .bc-row').length === 0 && document.activeElement === document.querySelector('.bc-source [data-source=chosen]')`)

	// Close returns the focus to what opened the composer: the control when a row of Items did, the control or the scope.
	focused := func() string {
		return p.read(`document.activeElement.classList.contains('radar-message-toggle') ? 'toggle' : document.activeElement.classList.contains('radar-scope') ? 'scope' : document.activeElement.tagName + '.' + document.activeElement.className`)
	}
	r.pressAndWait(".radar-composer .bc-head button", "the composer to close", `!document.querySelector('.radar-composing')`)
	if got := focused(); got != "toggle" {
		t.Errorf("Close after a row of Items opened the composer left the focus on %s", got)
	}
	r.openComposer()
	r.pressAndWait(".radar-composer .bc-head button", "the composer to close", `!document.querySelector('.radar-composing')`)
	if got := focused(); got != "toggle" {
		t.Errorf("Close after the control opened the composer left the focus on %s", got)
	}
	p.read(`document.querySelector('.radar-scope').focus(), ''`)
	p.keys("m")
	p.waitFor(`document.querySelector('.radar-composing')`)
	r.pressAndWait(".radar-composer .bc-head button", "the composer to close", `!document.querySelector('.radar-composing')`)
	if got := focused(); got != "scope" {
		t.Errorf("Close after M opened the composer left the focus on %s", got)
	}
	if errs := p.errs(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

// visibleToast says that the toast with this text is on the screen and not under anything: with the toasts' pointer
// events on for a moment, the topmost element at the middle of the toast is the toast.
func visibleToast(text string) string {
	return fmt.Sprintf(`(() => {
  const host = document.querySelector('.toasts'), t = [...document.querySelectorAll('.toast')].find((n) => n.firstChild.textContent === %s);
  if (!t) return false;
  const was = host.style.pointerEvents; host.style.pointerEvents = 'auto';
  const r = t.getBoundingClientRect(), hit = document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2);
  host.style.pointerEvents = was;
  return r.width > 0 && r.bottom <= innerHeight && r.right <= innerWidth && !!hit && t.contains(hit);
})()`, js(text))
}

// The toasts of the radar's command center show above the radar in full screen, where only the full-screen element is
// drawn: the cap's refusal "At most 50 sessions." and "Sent to <n> sessions." (console-api.md, "The radar"). The 51st
// session chosen with Space is refused, the 50 chosen go in one broadcast, and the toast host goes back to the page
// when full screen ends.
func TestRadarToastsShowInFullScreen(t *testing.T) {
	path := chromium(t)
	for _, mode := range []string{"normal", "full"} {
		t.Run(mode, func(t *testing.T) {
			w := newCommandWorld(t)
			for i := range 46 {
				w.seatMore(fmt.Sprintf("many%02d", i), fmt.Sprintf("Worker %02d", i), true)
			}
			var err error
			if w.live, err = w.st.CountSessions(t.Context(), store.SessionFilter{Live: true}); err != nil || w.live < 52 {
				t.Fatalf("live sessions = %d, %v", w.live, err)
			}
			c := guardCase
			c.name, c.mode = "desk-"+mode+"-light", mode
			r := startCommandRun(t, path, w, c)
			p := r.p
			p.prefix = "radar-toasts-" + c.name
			r.openRadar()
			p.read(guardProbes)
			// Space chooses the active session, and the arrow moves to the next: 50 are chosen, and the 51st is refused.
			p.read(`document.querySelector('.radar-scope').focus(), ''`)
			p.keys(strings.Repeat(kb.ArrowRight+" ", 50))
			p.waitFor(`document.querySelector('.bc-source [data-source=chosen]')?.textContent === 'Chosen (50)'`)
			p.keys(kb.ArrowRight + " ")
			const capText = "At most 50 sessions."
			if !r.toasted(capText) {
				t.Error("the cap's refusal was not an error toast")
			}
			p.waitFor(visibleToast(capText))
			p.waitFor(`document.querySelector('.bc-source [data-source=chosen]').textContent === 'Chosen (50)'`)
			native := p.read(`String(!!document.fullscreenElement)`) == "true"
			where := p.read(`document.querySelector('.toasts').parentElement === document.body ? 'body' : document.querySelector('.toasts').parentElement.className`)
			if mode == "full" && native && !strings.Contains(where, "radar-max") {
				t.Errorf("in native full screen the toasts live in %q", where)
			}
			t.Logf("mode %s: native full screen %v, toasts in %s", mode, native, where)
			r.shoot("cap")

			// The 50 chosen go in one broadcast, and its toast shows too.
			r.typeMessage("Check in with a one-line status.")
			p.waitFor(`/^Send to \d+ sessions?$/.test(document.querySelector('.bc-send').getAttribute('aria-label')) && !document.querySelector('.bc-send').disabled`)
			r.pressAndWait(".bc-send", "the confirmation", `document.querySelector('dialog.bc-confirm[open]')`)
			r.pressAndWait("dialog.bc-confirm button[type=submit]", "the confirmation to close", `!document.querySelector('dialog.bc-confirm[open]')`)
			p.waitFor(`window.__toasts.some((t) => /^Sent to \d+ sessions\.$/.test(t.text))`)
			sentText := p.read(`window.__toasts.find((t) => /^Sent to \d+ sessions\.$/.test(t.text)).text`)
			p.waitFor(visibleToast(sentText))
			r.shoot("sent")

			if mode == "full" {
				// Leaving full screen puts the toast host back in the page.
				r.pressAndWait(".radar-full", "full screen to end", `!document.querySelector('.radar-max') && !document.fullscreenElement`)
				p.waitFor(`document.querySelector('.toasts').parentElement === document.body`)
			}
			if errs := p.errs(); len(errs) > 0 {
				t.Fatal(errs)
			}
		})
	}
}

// Markup in what sessions and the owner write is shown as text wherever the command center shows it: a session's
// title (the card, the Items, the sessions list), the body of its messages (the conversation) and the text of a
// broadcast (the conversation, the broadcast's page, the list of broadcasts). An img with onerror, a script and a
// javascript: link make no element and run nothing.
func TestRadarShowsHostileMarkupAsText(t *testing.T) {
	path := chromium(t)
	w := newCommandWorld(t)
	const title = `<img src=x onerror="window.__pwn=1"> <b>Hostile</b>`
	const theirs = `<img src=x onerror="window.__pwn=2"> [click](javascript:window.__pwn=3) <script>window.__pwn=4</script> https://example.com/fine`
	const mine = `<img src=x onerror="window.__pwn=5"> [open](javascript:window.__pwn=6) <b>bold</b>`
	hostile := w.seatMore("hostile", title, true)
	w.fromSession(hostile, store.MsgNotice, theirs, "")
	r := startCommandRun(t, path, w, guardCase)
	p := r.p
	r.openRadar()
	p.read(guardProbes)

	// inert says that nothing in the page came of the markup: nothing ran, and no element was made from it.
	inert := func(what string) {
		t.Helper()
		if got := p.read(`JSON.stringify({ran: window.__pwn !== undefined, imgs: document.querySelectorAll('img[src="x"]').length, bold: document.querySelectorAll('.rc-name b, .conv-body b, .body b, table.rows b, .title-link b').length,
      scripts: document.querySelectorAll('.rc-name script, .conv-body script, .body script, table.rows script, .title-link script').length, js: document.querySelectorAll('a[href^="javascript:" i]').length})`); got != `{"ran":false,"imgs":0,"bold":0,"scripts":0,"js":0}` {
			t.Errorf("%s: %s", what, got)
		}
	}

	// The title, on the card and in the Items, and the message of the session in the conversation.
	r.pin("hostile")
	p.waitFor(fmt.Sprintf(`document.querySelector('.radar-card .rc-title')?.textContent === %s`, js(title)))
	p.waitFor(fmt.Sprintf(`document.querySelector('.conv-msg.theirs .conv-body')?.textContent.includes(%s)`, js(`<img src=x onerror="window.__pwn=2">`)))
	if got := p.read(`JSON.stringify({text: document.querySelector('.conv-msg.theirs .conv-body').textContent, links: [...document.querySelectorAll('.conv-msg.theirs .conv-body a')].map((a) => a.getAttribute('href'))})`); !strings.Contains(got, "javascript:window.__pwn=3") || !strings.Contains(got, `"links":["https://example.com/fine"]`) {
		t.Errorf("the session's message in the conversation = %s", got)
	}
	inert("the card and the conversation")

	// The owner's text goes to the session as a broadcast, and shows as text in the conversation, on the broadcast's
	// page and in the list of broadcasts.
	r.press(r.item("hostile"), chromedp.ModifierShift)
	r.chosen("hostile")
	r.typeMessage(mine)
	p.waitFor(`document.querySelector('.bc-send').getAttribute('aria-label') === 'Send to 1 session' && !document.querySelector('.bc-send').disabled`)
	r.pressAndWait(".bc-send", "the confirmation", `document.querySelector('dialog.bc-confirm[open]')`)
	r.pressAndWait("dialog.bc-confirm button[type=submit]", "the confirmation to close", `!document.querySelector('dialog.bc-confirm[open]')`)
	id := r.sentBroadcast("Sent to 1 session.")
	r.pressAndWait(".radar-composer .bc-head button", "the composer to close", `!document.querySelector('.radar-composing')`)
	p.waitFor(fmt.Sprintf(`[...document.querySelectorAll('.conv-msg.mine .conv-body')].some((n) => n.textContent.includes(%s))`, js(`<img src=x onerror="window.__pwn=5">`)))
	inert("the owner's broadcast in the conversation")
	p.navigate(w.base + "/#/broadcasts/" + id)
	p.waitFor(fmt.Sprintf(`document.querySelector('.panel .body')?.textContent === %s`, js(mine)))
	inert("the broadcast's page")
	p.navigate(w.base + "/#/broadcasts")
	p.waitFor(fmt.Sprintf(`[...document.querySelectorAll('table.rows tbody td')].some((n) => n.textContent === %s)`, js(strings.Join(strings.Fields(mine), " "))))
	inert("the list of broadcasts")

	// The title in the sessions list.
	p.navigate(w.base + "/#/")
	p.waitFor(`document.querySelector('.view-toggle [data-view=radar]') && document.querySelector('.view-toggle [data-view=radar][aria-pressed=true]')`)
	r.pressAndWait(`.view-toggle [data-view=list]`, "the list", `document.querySelector('.view-toggle [data-view=list][aria-pressed=true]') && document.querySelector('.session-rows')`)
	p.waitFor(fmt.Sprintf(`[...document.querySelectorAll('.session-rows .title-link')].some((a) => a.textContent === %s)`, js(title)))
	inert("the sessions list")
	if errs := p.errs(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestRadarDesktopBroadcastPanel(t *testing.T) {
	path := chromium(t)
	for _, size := range []struct{ width, height int64 }{{1920, 1080}, {2560, 1300}} {
		t.Run(fmt.Sprintf("%dx%d", size.width, size.height), func(t *testing.T) {
			w := newCommandWorld(t)
			for i := 0; i < 8; i++ {
				w.seatMore(fmt.Sprintf("extra%d", i), "Worker", true)
			}
			c := guardCase
			c.width = size.width
			c.height = size.height
			r := startCommandRun(t, path, w, c)
			p := r.p
			r.openRadar()
			const button = `[...document.querySelectorAll('.page-head-actions button')].find(b=>b.textContent==='Broadcast')`
			r.pressExpr(button)
			p.waitFor(`document.querySelector('.bc-count')?.textContent === '12 sessions'`)
			p.waitFor(`(() => { const l=document.querySelector('.bc-list'); return l.children.length===12 && l.scrollHeight<=l.clientHeight && l.getBoundingClientRect().bottom<=window.innerHeight && [...l.children].every(r=>r.getBoundingClientRect().bottom<=l.getBoundingClientRect().bottom); })()`)
			p.waitFor(button + `.getAttribute('aria-pressed') === 'true'`)
			r.shoot("desktop-broadcast")
			r.pressExpr(button)
			p.waitFor(`!document.querySelector('.radar-composing') && ` + button + `.getAttribute('aria-pressed') === 'false' && document.activeElement === ` + button)
			// Opened from the radar's Message sessions control, the header button still closes it and keeps the focus.
			r.pressExpr(`document.querySelector('.radar-message-toggle')`)
			p.waitFor(`!!document.querySelector('.radar-composing') && ` + button + `.getAttribute('aria-pressed') === 'true'`)
			r.pressExpr(button)
			p.waitFor(`!document.querySelector('.radar-composing') && document.activeElement === ` + button)
		})
	}
}
