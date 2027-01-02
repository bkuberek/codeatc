//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The skip sentences of messaging.md, "Who receives, and who is skipped".
const (
	reasonNoRoute    = "the Claude session has no messaging socket and is not in a tmux pane"
	reasonNotStarted = "the launch has not started"
)

// commandWorld is the console with the fleet of the radar's command center: project demo on machines alpha and beta,
// holding a coordinator, a reviewer, two workers, a pending launch, a live worker with no route, and the owner's own
// sessions (one that can receive and the asking session of the seed, which cannot).
type commandWorld struct {
	*world
	cookie  *http.Cookie
	project store.Project
	fleet   map[string]store.Session
	live    int
	stamp   time.Time
	ids     int
	late    int // the sessions seated after the world was made
}

func newCommandWorld(t *testing.T) *commandWorld {
	t.Helper()
	w := &commandWorld{world: newWorld(t), fleet: map[string]store.Session{}, stamp: time.Now()}
	ctx, st := t.Context(), w.st
	machines, err := st.ListMachines(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	var alpha store.Machine
	for _, m := range machines {
		if m.Name == "alpha" {
			alpha = m
		}
	}
	askers, err := st.ListSessions(ctx, store.SessionFilter{Kind: store.KindObserved, Limit: 1})
	if err != nil || len(askers) != 1 {
		t.Fatalf("the asking session of the seed: %v, %v", askers, err)
	}
	w.fleet["asker"] = askers[0]
	w.beat(alpha, 40<<30, true)
	beta := w.registerMachine("beta")
	if w.project, err = st.CreateProject(ctx, store.NewProject{Slug: "demo", Name: "Demo", AllowedMachineIDs: []string{alpha.ID, beta.ID}, Color: "#2563eb",
		Repositories: []store.NewRepository{{Slug: "demo", RepoURL: "git@github.com:example/demo.git"}}}, "owner"); err != nil {
		t.Fatal(err)
	}
	n := 0
	seat := func(key string, m store.Machine, inProject bool, role, state, title string, pane bool) {
		t.Helper()
		n++
		pid, started := 6000+n, w.stamp.Add(-time.Duration(n*7)*time.Minute).UnixMilli()
		d := store.Discovered{MachineID: m.ID, Provider: store.ProviderClaude, Role: role, State: state, StateSource: store.StateSourceRegistry,
			PID: &pid, ProcessStartedAt: &started, CWD: "/home/user/demo", Title: title, ProviderSessionID: "psid-" + key}
		if inProject {
			d.ProjectID = w.project.ID
		}
		if pane {
			d.TmuxSocket, d.TmuxTarget = "/tmp/tmux-1000/default", fmt.Sprintf("demo:@%d.%%%d", n, n)
		}
		s, _, err := st.DiscoverSession(ctx, d)
		if err != nil {
			t.Fatal(err)
		}
		w.fleet[key] = s
	}
	seat("coordinator", alpha, true, store.RoleCoordinator, store.StateWorking, "Release coordinator", true)
	seat("workerA", alpha, true, store.RoleWorker, store.StateWorking, "Conversation panel", true)
	seat("noroute", alpha, true, store.RoleWorker, store.StateIdle, "Plain terminal worker", false)
	seat("reviewer", beta, true, "reviewer", store.StateWaitingForInput, "Review the radar change", true)
	seat("workerB", beta, true, store.RoleWorker, store.StateIdle, "Broadcast composer", true)
	seat("own", beta, false, store.RoleDriven, store.StateIdle, "My scratch session", true)
	pending, _, err := st.CreateLaunch(ctx, store.LaunchRequest{LaunchID: st.NewID(), MachineID: beta.ID, ProjectID: w.project.ID, Provider: store.ProviderClaude,
		Role: store.RoleWorker, Spec: json.RawMessage(`{"prompt":"x"}`), RequestedBy: store.OwnerActor("owner")})
	if err != nil {
		t.Fatal(err)
	}
	w.fleet["pending"] = pending
	if w.live, err = st.CountSessions(ctx, store.SessionFilter{Live: true}); err != nil {
		t.Fatal(err)
	}
	a := w.fleet["workerA"]
	for i := 1; i <= 45; i++ {
		if i%2 == 1 {
			w.toSession(a, fmt.Sprintf("Owner note %02d", i))
		} else {
			w.fromSession(a, store.MsgNotice, fmt.Sprintf("Worker note %02d", i), "")
		}
	}
	w.fromSession(w.fleet["coordinator"], store.MsgInstruction, "Which branch should the workers use for the release?", "")
	w.cookie = w.signIn()
	return w
}

// nextID is a ULID that sorts after the one before it, so that messages stored in the same millisecond keep their order.
func (w *commandWorld) nextID() string {
	w.ids++
	return protocol.NewULIDAt(w.stamp.Add(time.Duration(w.ids) * time.Millisecond))
}

// fromSession stores a message of the session to the owner, as an answer to replyTo when it names one.
func (w *commandWorld) fromSession(s store.Session, kind, body, replyTo string) store.Message {
	w.t.Helper()
	ctx := w.t.Context()
	var out store.Message
	err := w.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		seq, err := tx.NextSenderSeq(ctx, store.FromSession, s.LaneID)
		if err != nil {
			return err
		}
		out, _, err = tx.CreateMessage(ctx, store.NewMessage{ID: w.nextID(), Address: protocol.AddressOwner, FromKind: store.FromSession, FromID: s.LaneID,
			SenderSeq: seq, Kind: kind, Body: body, ReplyTo: replyTo})
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

// toSession stores a message of the owner to the session.
func (w *commandWorld) toSession(s store.Session, body string) store.Message {
	w.t.Helper()
	ctx := w.t.Context()
	var out store.Message
	gen := s.Generation
	err := w.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		seq, err := tx.NextSenderSeq(ctx, store.FromOwner, "owner")
		if err != nil {
			return err
		}
		out, _, err = tx.CreateMessage(ctx, store.NewMessage{ID: w.nextID(), Address: "lane:" + s.LaneID, ToLaneID: s.LaneID, ToGeneration: &gen,
			FromKind: store.FromOwner, FromID: "owner", SenderSeq: seq, Kind: store.MsgInstruction, Body: body})
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

// get reads an owner route of the console.
func (w *commandWorld) get(path string, into any) {
	w.t.Helper()
	status, body := w.ownerCall(w.cookie, http.MethodGet, path, nil)
	if status != http.StatusOK {
		w.t.Fatalf("GET %s = %d %s", path, status, body)
	}
	if err := json.Unmarshal([]byte(body), into); err != nil {
		w.t.Fatalf("GET %s: %v: %s", path, err, body)
	}
}

func (w *commandWorld) broadcast(id string) messaging.BroadcastView {
	w.t.Helper()
	var out struct {
		Broadcast messaging.BroadcastView `json:"broadcast"`
	}
	w.get("/v1/broadcasts/"+id, &out)
	return out.Broadcast
}

func (w *commandWorld) conversation(lane string) []messaging.MessageView {
	w.t.Helper()
	var out struct {
		Messages []messaging.MessageView `json:"messages"`
	}
	w.get("/v1/sessions/"+lane+"/messages", &out)
	return out.Messages
}

func (w *commandWorld) message(id string) messaging.MessageView {
	w.t.Helper()
	var out messaging.MessageView
	w.get("/v1/messages/"+id, &out)
	return out
}

// handles are the handles of the fleet's sessions named by key, in the order given.
func (w *commandWorld) handles(keys ...string) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = w.fleet[k].Handle
	}
	return out
}

// ordered puts sessions in the order of the preview (messaging.md, "Selecting the recipients"): by project slug with
// no project last, then coordinator, project roles by slug, worker and driven, then by handle.
func (w *commandWorld) ordered(keys ...string) []string {
	rank := func(role string) string {
		switch role {
		case store.RoleCoordinator:
			return "0"
		case store.RoleWorker:
			return "2"
		case store.RoleDriven:
			return "3"
		}
		return "1" + role
	}
	sortKey := func(k string) string {
		s := w.fleet[k]
		project := "~"
		if s.ProjectID != nil {
			project = "demo"
		}
		return project + "|" + rank(s.Role) + "|" + s.Handle
	}
	out := slices.Clone(keys)
	slices.SortFunc(out, func(a, b string) int { return strings.Compare(sortKey(a), sortKey(b)) })
	return out
}

// skipped is how the preview lists a skipped session: its handle and its sentence.
func (w *commandWorld) skipped(key, reason string) string { return w.fleet[key].Handle + ": " + reason }

// --- the page ---

// js quotes a string for a script.
func js(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// until waits for a condition of the test, polling it the way waitFor polls the page.
// detail, when given, says what the page looks like if the wait runs out.
func (p *terminalPage) until(what string, cond func() bool, detail ...func() string) {
	p.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for !cond() {
		if time.Now().After(deadline) {
			more := ""
			for _, d := range detail {
				more += "; " + d()
			}
			p.t.Fatalf("waiting for %s%s", what, more)
		}
		select {
		case <-p.t.Context().Done():
			p.t.Fatalf("waiting for %s: %v", what, p.t.Context().Err())
		case <-tick.C:
		}
	}
}

// decode reads what an expression answers, as JSON.
func (p *terminalPage) decode(expr string, into any) {
	p.t.Helper()
	if err := json.Unmarshal([]byte(p.read(`JSON.stringify(`+expr+`)`)), into); err != nil {
		p.t.Fatalf("%s: %v", expr, err)
	}
}

// pointOf answers where the centre of the element an expression answers is, once it has stopped moving and is the
// topmost element there. It scrolls the element to the middle of the screen only when it cannot be pressed where it is.
func (p *terminalPage) pointOf(expr string) (x, y float64) {
	p.t.Helper()
	p.read(`window.__pointWait = {}, ''`)
	p.waitFor(`(() => { const state = window.__pointWait;
        const el = ` + expr + `;
        if (!el) { state.box = null; return false; }
        const measure = () => {
          const r = el.getBoundingClientRect(), x = r.x + r.width / 2, y = r.y + r.height / 2, hit = document.elementFromPoint(x, y);
          return { r: r, x: x, y: y, ok: r.width > 0 && r.height > 0 && x >= 0 && y >= 0 && x <= innerWidth && y <= innerHeight && !!hit && el.contains(hit) };
        };
        let m = measure();
        if (!m.ok) { el.scrollIntoView({block: 'center', inline: 'nearest'}); m = measure(); }
        const box = [m.r.x, m.r.y, m.r.width, m.r.height];
        const same = state.el === el && state.box && box.every((v, i) => v === state.box[i]);
        state.el = el; state.box = box; state.stable = same ? state.stable + 1 : 0;
        if (state.stable >= 2 && m.ok) { window.__pointResult = {X: m.x, Y: m.y}; return true; } return false;
    })()`)
	var pt struct{ X, Y float64 }
	p.decode(`window.__pointResult`, &pt)
	return pt.X, pt.Y
}

func (p *terminalPage) pointAt(selector string) (float64, float64) {
	return p.pointOf(`document.querySelector(` + js(selector) + `)`)
}

func (p *terminalPage) do(actions ...chromedp.Action[chromedp.Void]) {
	p.t.Helper()
	for _, a := range actions {
		if err := chromedp.Do(p.ctx, a); err != nil {
			p.t.Fatal(err)
		}
	}
}

// clickAt presses the mouse at a point, with the modifiers held.
func (p *terminalPage) clickAt(x, y float64, mods ...chromedp.Modifier) {
	p.t.Helper()
	p.do(chromedp.MouseClickXY(x, y, chromedp.ButtonModifiers(mods...)))
}

// tapAt touches the screen at a point.
func (p *terminalPage) tapAt(x, y float64) {
	p.t.Helper()
	p.do(chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		if _, err := cdp.Call(ctx, tg, input.DispatchTouchEvent, input.DispatchTouchEventParams{Type: input.DispatchTouchEventTypeTouchStart, TouchPoints: []*input.TouchPoint{{X: x, Y: y}}}); err != nil {
			return err
		}
		_, err := cdp.Call(ctx, tg, input.DispatchTouchEvent, input.DispatchTouchEventParams{Type: input.DispatchTouchEventTypeTouchEnd, TouchPoints: []*input.TouchPoint{}})
		return err
	}))
}

func (p *terminalPage) moveTo(x, y float64) {
	p.t.Helper()
	p.do(chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x, y))
}

func (p *terminalPage) keys(keys string, mods ...chromedp.Modifier) {
	p.t.Helper()
	p.do(chromedp.KeyEvent(keys, chromedp.KeyModifiers(mods...)))
}

// --- one run ---

// commandCase is a size, a scheme and a mode of the radar.
type commandCase struct {
	name, size, scheme, mode string
	width, height            int64
	mobile                   bool
}

func commandCases() []commandCase {
	var out []commandCase
	for _, scheme := range []string{"light", "dark"} {
		for _, s := range []struct {
			name          string
			width, height int64
			mobile        bool
			modes         []string
		}{
			{"desk", 1440, 900, false, []string{"normal", "full"}},
			{"phone", 390, 844, true, []string{"normal", "full"}},
			{"landscape", 844, 390, true, []string{"full"}},
		} {
			for _, mode := range s.modes {
				out = append(out, commandCase{name: s.name + "-" + mode + "-" + scheme, size: s.name, scheme: scheme, mode: mode, width: s.width, height: s.height, mobile: s.mobile})
			}
		}
	}
	return out
}

type commandRun struct {
	t    *testing.T
	c    commandCase
	w    *commandWorld
	p    *terminalPage
	mark int
	sent []string // the IDs of the broadcasts sent, in order
	// hovered is the session whose blip the pointer rested on, and whose conversation nothing may read.
	hovered string
}

// The radar's command center (console-api.md, "The radar", "Tests of the UI"): the card's Open as an icon button, the
// conversation of a pinned session in the panel, the owner's broadcasts and the sessions chosen on the radar, at a
// desk's, a phone's and a phone's landscape size, in both schemes, in normal and full-screen mode. With ATC_BROWSER_SHOTS
// set it keeps a screenshot of each with the conversation, the chosen sessions, the composer by filter and the
// broadcast's page.
func TestRadarCommandCenter(t *testing.T) {
	path := chromium(t)
	for _, c := range commandCases() {
		t.Run(c.name, func(t *testing.T) {
			r := startCommandRun(t, path, newCommandWorld(t), c)
			r.openRadar()
			r.hover()
			r.openIcon()
			r.pinAndConversation()
			r.chosenSessions()
			r.composerByFilter()
			r.sendByFilter()
			r.repliesToTheBroadcast()
			r.leavingTheRadar()
			r.broadcastPages()
			if !c.mobile && c.mode == "normal" {
				r.listDialog()
			}
			if errs := r.p.errs(); len(errs) > 0 {
				t.Fatal(errs)
			}
		})
	}
}

// startCommandRun opens a browser, signed in, at the size and in the scheme of the case, on the world's console.
func startCommandRun(t *testing.T, path string, w *commandWorld, c commandCase) *commandRun {
	t.Helper()
	p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, map[bool]string{false: "desk", true: "phone"}[c.mobile], c.scheme,
		&network.Cookie{Name: w.cookie.Name, Value: w.cookie.Value})
	p.prefix = "radar-command-" + c.name
	r := &commandRun{t: t, c: c, w: w, p: p}
	r.emulate(c.height)
	r.mark = w.rec.count()
	return r
}

// emulate sets the size, with the height given, and the scheme with reduced motion, so that the radar's frame holds still.
func (r *commandRun) emulate(height int64) {
	r.t.Helper()
	viewport := chromedp.EmulateViewport(r.c.width, height)
	if r.c.mobile {
		viewport = chromedp.EmulateViewport(r.c.width, height, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(3))
	}
	r.p.do(viewport, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{
			{Name: "prefers-color-scheme", Value: r.c.scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}})
		return err
	}))
}

// shoot keeps a screenshot of the page from its top.
func (r *commandRun) shoot(name string) {
	r.t.Helper()
	if r.p.shots == "" {
		return
	}
	r.p.read(`window.scrollTo(0, 0), ''`)
	r.p.shoot(name)
}

// press presses an element: a tap on a phone, a click at a desk. The point is measured once the element has stopped
// moving and again at the last moment, and the press goes only where the element still is: the panel's recipients,
// previews and live redraws change its height, and its scroll position with it, and a press that lands after such a
// change hits whatever the change put there.
func (r *commandRun) press(selector string, mods ...chromedp.Modifier) {
	r.t.Helper()
	if len(mods) == 0 && selector != ".radar-full" && r.p.read(`String(document.querySelector(`+js(selector)+`)?.matches('button, a'))`) == "true" {
		r.p.do(clickButton(selector))
		return
	}
	x, y := r.p.pointAt(selector)
	for range 20 {
		var now struct {
			X, Y float64
			Hit  bool
		}
		r.p.decode(`(() => { const el = document.querySelector(`+js(selector)+`); if (!el) return { x: 0, y: 0, hit: false };
	      const b = el.getBoundingClientRect(), x = b.x + b.width / 2, y = b.y + b.height / 2, hit = document.elementFromPoint(x, y);
	      return { x: x, y: y, hit: !!hit && el.contains(hit) }; })()`, &now)
		if now.Hit && now.X == x && now.Y == y {
			break
		}
		x, y = r.p.pointAt(selector)
	}
	if r.c.mobile {
		r.p.tapAt(x, y)
	} else {
		r.p.clickAt(x, y, mods...)
	}
}

// pin pins a session with one press on its row of Items (a tap on a phone, a click at a desk), after the owner has left
// a text field, and checks that the press pinned that row and no other.
func (r *commandRun) pin(key string) {
	r.t.Helper()
	lane := r.lane(key)
	// The owner leaves the field before tapping a row, as a person who is done typing does; TestRadarTapWhileTypingLandsOnTheRow
	// taps a row with the field focused.
	r.p.read(`(() => { const a = document.activeElement; if (a && (a.tagName === 'TEXTAREA' || a.tagName === 'INPUT')) a.blur(); return ''; })()`)
	r.conversationSettled()
	r.press(r.item(key))
	r.p.waitFor(fmt.Sprintf(`document.querySelector('.radar-scope').getAttribute('aria-activedescendant') === __blips.find((b) => b.id === %s).optionId`, js(lane)))
	if got := r.p.read(`JSON.stringify([...document.querySelectorAll('.radar-item[aria-pressed=true]')].map((n) => n.getAttribute('data-blip')))`); got != mustJSON([]string{lane}) {
		r.t.Errorf("one press on the row of %s pinned %s, want [%s]", key, got, lane)
	}
}

// focusField presses a text field of the panel and waits for it to take the focus. On a touch screen the panel then
// scrolls the field into view, which moves whatever is under it, so the next press waits for that scroll.
func (r *commandRun) focusField(selector string) {
	r.t.Helper()
	before := r.p.read(`String(window.__fieldScrolls)`)
	r.pressAndWait(selector, "the field to take the focus", `document.activeElement === document.querySelector(`+js(selector)+`)`)
	if r.c.mobile {
		r.p.waitFor(`String(window.__fieldScrolls) !== ` + js(before))
	}
}

// pressAndWait presses an element once and waits for what it does to show.
func (r *commandRun) pressAndWait(selector, _, done string, mods ...chromedp.Modifier) {
	r.t.Helper()
	r.press(selector, mods...)
	r.p.waitFor(done)
}

func (r *commandRun) pressExpr(expr string) {
	r.t.Helper()
	r.p.do(poll(`__browserClick(` + expr + `, true, true)`))
}

func (r *commandRun) lane(key string) string { return r.w.fleet[key].LaneID }

func (r *commandRun) item(key string) string {
	return `.radar-item[data-blip=` + js(r.lane(key)) + `]`
}

func (r *commandRun) requests(key string) int {
	n := 0
	for _, s := range r.w.rec.since(r.mark) {
		if s.Method == http.MethodGet && s.Path == "/v1/sessions/"+r.lane(key)+"/messages" {
			n++
		}
	}
	return n
}

// installProbes lets the test find a blip on the canvas: the blips the page gives the scope, where the scope draws each
// (its position, clear of the others), and the radius of its rim, its largest full circle (the runways outside it are
// arcs), drawn again after each change of size.
const installProbes = `(() => {
  const create = LabRadar.scope;
  LabRadar.scope = function (opts) {
    const scope = create(opts), update = scope.update;
    window.__scope = scope;
    scope.update = function (blips) { window.__blips = blips; return update.apply(scope, arguments); };
    return scope;
  };
  const arc = CanvasRenderingContext2D.prototype.arc, clear = CanvasRenderingContext2D.prototype.clearRect;
  CanvasRenderingContext2D.prototype.arc = function (x, y, r, ...rest) {
    if (x === y && x > 30 && r > 30 && rest[1] - rest[0] >= 6.28 && (!window.__rim || r > window.__rim.r)) window.__rim = { x: x, r: r };
    return arc.call(this, x, y, r, ...rest);
  };
  // The rings are drawn again on a layer of their own that is not in the page; its clearing starts a new rim.
  CanvasRenderingContext2D.prototype.clearRect = function (...args) {
    if (!this.canvas.isConnected) window.__rim = null;
    return clear.apply(this, args);
  };
  // The panel scrolls a text field that takes the focus into view a moment later on a touch screen; the tests wait for it.
  window.__fieldScrolls = 0;
  const scrollIntoView = Element.prototype.scrollIntoView;
  Element.prototype.scrollIntoView = function (o) {
    if (o && o.block === 'nearest' && /^(TEXTAREA|INPUT)$/.test(this.tagName)) window.__fieldScrolls++;
    return scrollIntoView.apply(this, arguments);
  };
  window.__point = function (id) {
    const canvas = document.querySelector('.radar-scope canvas'), box = canvas.getBoundingClientRect(), scope = window.__scope;
    const b = (window.__blips || []).find((o) => o.id === id), q = window.__rim && scope && scope.position(id);
    if (!q || !b) return null;
    const p = { x: box.left + q.x, y: box.top + q.y };
    const clear = window.__blips.every((o) => { const r = o.id !== id && scope.position(o.id); return !r || Math.hypot(box.left + r.x - p.x, box.top + r.y - p.y) > 3; });
    return { x: p.x, y: p.y, ok: clear && document.elementFromPoint(p.x, p.y) === canvas };
  };
  return 'ok';
})()`

// clearOfScope says that the panel, which clips what it holds, stays out of the scope's square and inside the page.
const clearOfScope = `(() => {
  const s = document.querySelector('.radar-scope').getBoundingClientRect(), panel = document.querySelector('.radar-panel');
  if (panel.hidden) return true;
  const apart = (r) => r.width === 0 || r.height === 0 || !(r.left < s.right - 1 && r.right > s.left + 1 && r.top < s.bottom - 1 && r.bottom > s.top + 1);
  const pr = panel.getBoundingClientRect();
  return apart(pr) && pr.left >= -1 && pr.right <= innerWidth + 1;
})()`

// layoutOf is the layout class of the frame and the scope's square.
const layoutOf = `(() => {
  const f = document.querySelector('.radar-frame'), s = document.querySelector('.radar-scope').getBoundingClientRect();
  return { layout: ['radar-below', 'radar-beside', 'radar-drawer'].filter((c) => f.classList.contains(c)).join(' '), x: s.x, y: s.y, w: s.width, h: s.height };
})()`

type layoutState struct {
	Layout     string
	X, Y, W, H float64
}

func (r *commandRun) layout() layoutState {
	var l layoutState
	r.p.decode(layoutOf, &l)
	return l
}

// geometry says the panel keeps out of the scope, in the layout the size calls for.
func (r *commandRun) geometry(what string) {
	r.t.Helper()
	want := "radar-below"
	if !r.c.mobile || r.c.size == "landscape" {
		want = "radar-beside"
	}
	r.p.waitFor(clearOfScope)
	if got := r.layout(); got.Layout != want {
		r.t.Errorf("%s: the layout is %q, want %q", what, got.Layout, want)
	}
}

// pageSettled waits for the Sessions page to hold what the console holds: a banner for the messages that wait for the owner's answer
// and ones for the launches and requests that wait for approval (not rendered while the radar shows, where Needs attention lists them as the
// owner's rows), and the count of unread messages in the navigation. What it waits for is what the console holds, so nothing
// arrives between a press and its release: a press on a control of a frame that moves does not click.
func (r *commandRun) pageSettled() {
	r.t.Helper()
	var inbox struct{ Awaiting, Unread int }
	r.w.get("/v1/inbox?limit=1", &inbox)
	var approvals struct {
		Approvals []json.RawMessage `json:"approvals"`
	}
	r.w.get("/v1/approvals?state=pending", &approvals)
	var requests struct {
		AtOwner int `json:"at_owner"`
	}
	r.w.get("/v1/requests?limit=1", &requests)
	banners := []string{}
	if n := inbox.Awaiting; n > 0 {
		banners = append(banners, fmt.Sprintf("%d %s for your answer.", n, map[bool]string{true: "message waits", false: "messages wait"}[n == 1]))
	}
	if n := len(approvals.Approvals); n > 0 {
		banners = append(banners, fmt.Sprintf("%d %s for your approval.", n, map[bool]string{true: "launch waits", false: "launches wait"}[n == 1]))
	}
	if n := requests.AtOwner; n > 0 {
		banners = append(banners, fmt.Sprintf("%d %s for your answer.", n, map[bool]string{true: "request waits", false: "requests wait"}[n == 1]))
	}
	want, err := json.Marshal(banners)
	if err != nil {
		r.t.Fatal(err)
	}
	r.p.waitFor(fmt.Sprintf(`JSON.stringify([...document.querySelectorAll('.banner')].map((b) => b.textContent)) === %[1]s &&
        JSON.stringify([...document.querySelectorAll('.radar-attention-owner .radar-attention-name')].map((n) => n.textContent + '.')) === %[1]s &&
        (badges => badges.length > 0 && badges.every((b) => b.classList.contains('hidden') === %t))([...document.querySelectorAll('a[href="#/inbox"] .nav-badge')])`,
		js(string(want)), inbox.Unread == 0))
}

// openRadar shows the radar, and in full-screen mode puts it full screen with the trusted input of the landscape test.
func (r *commandRun) openRadar() {
	p := r.p
	p.navigate(r.w.base + "/#/")
	p.waitFor(`document.querySelector('.view-toggle [data-view=list][aria-pressed=true]') && document.querySelector('.session-rows')`)
	p.read(installProbes)
	p.read(`__browserClick(document.querySelector('.view-toggle [data-view=radar]')), ''`)
	p.waitFor(fmt.Sprintf(`document.querySelectorAll('.radar-scope [role=option]').length === %d && document.fonts.status === 'loaded'`, r.w.live))
	if r.c.mode == "full" {
		p.read(`window.__rim = null, ''`)
		r.pageSettled()
		p.enterRadarFullscreen(false)
		p.waitFor(`document.querySelector('.radar-max')`)
	}
	p.waitFor(`window.__rim && window.__blips`)
	p.read(`(() => { const b = document.querySelector('.radar-panel-toggle'); if (b.getAttribute('aria-expanded') !== 'true') __browserClick(b); document.querySelector('.radar-items').open = true; return ''; })()`)
	p.waitFor(fmt.Sprintf(`document.querySelectorAll('.radar-item').length === %d && !document.querySelector('.radar-panel').hidden`, r.w.live))
	r.geometry("the radar")
	r.conversationSettled()
}

// conversationSettled waits for the conversation under the card of a pinned session to have loaded. Focusing the scope,
// as entering full screen does, pins its first session, and the conversation that loads under its card moves the rows
// of Items below it; a row is pressed where it stands once that is over.
func (r *commandRun) conversationSettled() {
	r.t.Helper()
	r.p.waitFor(`!document.querySelector('.conv .skeleton')`)
}

// clear says which of these sessions have a blip that stands apart on the canvas, with nothing over it, as lane IDs
// hash to angles and two blips can lie on each other.
func (r *commandRun) clear(candidates ...string) []string {
	r.t.Helper()
	r.p.read(`document.querySelector('.radar-scope').scrollIntoView({block: 'center'}), ''`)
	var out []string
	for _, k := range candidates {
		if r.p.read(fmt.Sprintf(`String((window.__point(%s) || {}).ok === true)`, js(r.lane(k)))) == "true" {
			out = append(out, k)
		}
	}
	return out
}

// hover shows the card of a session on a desk, and in place of its conversation a hint to pin it.
func (r *commandRun) hover() {
	if r.c.mobile {
		return
	}
	p := r.p
	// The pointer that entered full screen may rest over a row of Items, which pins its session; a click on the empty
	// scope, far from any blip, lets it go.
	if p.read(`String(document.querySelector('.radar-scope').hasAttribute('aria-activedescendant'))`) == "true" {
		var corner struct{ X, Y float64 }
		p.decode(`(() => { const c = document.querySelector('.radar-scope canvas'); c.scrollIntoView({block: 'center'}); const b = c.getBoundingClientRect(); return { x: b.left + 3, y: b.top + 3 }; })()`, &corner)
		p.clickAt(corner.X, corner.Y)
		p.waitFor(`!document.querySelector('.radar-scope').hasAttribute('aria-activedescendant')`)
	}
	seen := r.clear("reviewer", "workerB", "workerA", "own")
	if len(seen) == 0 {
		r.t.Fatal("no blip stands apart on the canvas to hover")
	}
	r.hovered = seen[0]
	x, y := r.blipPoint(r.hovered)
	p.moveTo(x, y)
	p.waitFor(fmt.Sprintf(`document.querySelector('.radar-scope').getAttribute('aria-activedescendant') === __blips.find((b) => b.id === %s).optionId && !document.querySelector('.radar-card').classList.contains('hidden')`, js(r.lane(r.hovered))))
	p.waitFor(`document.querySelector('.radar-conversation-hint')?.textContent === 'Click to pin this session and see its conversation.' && !document.querySelector('.conv')`)
}

// openIcon is the card's Open: an icon button of the size and row of the other actions, which still opens the session.
func (r *commandRun) openIcon() {
	p := r.p
	r.pin("coordinator")
	p.waitFor(`document.querySelector('.radar-card:not(.hidden) .radar-card-actions .radar-open')`)
	var m struct {
		Coarse bool
		Left   float64
		Items  []struct {
			Tag, Class, Label, Title, Text, Margin string
			SVG                                    bool
			X, Y, W, H                             float64
		}
	}
	p.decode(`(() => {
      const row = document.querySelector('.radar-card-actions'), box = row.getBoundingClientRect();
      return { coarse: matchMedia('(pointer: coarse)').matches, left: box.left, items: [...row.children].map((k) => { const b = k.getBoundingClientRect(), cs = getComputedStyle(k);
        return { tag: k.tagName, class: k.className, label: k.getAttribute('aria-label') || '', title: k.title, text: k.textContent.trim(), svg: !!k.querySelector('svg'),
          margin: [cs.marginTop, cs.marginRight, cs.marginBottom, cs.marginLeft].join(' '), x: b.left, y: b.top, w: b.width, h: b.height }; }) };
    })()`, &m)
	if len(m.Items) != 3 {
		r.t.Fatalf("the card's actions = %+v", m.Items)
	}
	open := m.Items[0]
	if open.Tag != "BUTTON" || open.Label != "Open" || open.Title != "Open" || open.Text != "" || !open.SVG || open.Margin != "0px 0px 0px 0px" {
		r.t.Errorf("Open = %+v", open)
	}
	for _, c := range []string{"btn", "small", "icon-btn", "radar-open"} {
		if !slices.Contains(strings.Fields(open.Class), c) {
			r.t.Errorf("Open's class %q lacks %q", open.Class, c)
		}
	}
	if got := []string{m.Items[1].Label, m.Items[2].Label}; !slices.Equal(got, []string{"Message", "Terminal"}) {
		r.t.Errorf("the other actions = %v", got)
	}
	// Icon buttons of the button scale: 34 px, or 40 px for a coarse pointer (console-api.md, "Web UI").
	least := 34.0
	if m.Coarse {
		least = 40
	}
	for i, k := range m.Items {
		if k.W < least || k.H < least || k.W-open.W > 0.5 || open.W-k.W > 0.5 || k.H-open.H > 0.5 || open.H-k.H > 0.5 || k.Y-open.Y > 1 || open.Y-k.Y > 1 || !k.SVG || k.Text != "" {
			r.t.Errorf("action %d (%s) is %.1fx%.1f at %.1f,%.1f; Open is %.1fx%.1f at %.1f,%.1f", i, k.Label, k.W, k.H, k.X, k.Y, open.W, open.H, open.X, open.Y)
		}
	}
	if d := open.X - m.Left; d < -1 || d > 1 {
		r.t.Errorf("Open starts %.1f px from the row's edge", d)
	}
	if g1, g2 := m.Items[1].X-open.X-open.W, m.Items[2].X-m.Items[1].X-m.Items[1].W; g1-g2 > 1 || g2-g1 > 1 {
		r.t.Errorf("the gaps between the actions are %.1f and %.1f", g1, g2)
	}
}

// pinAndConversation covers a hover that loads nothing, a pin that shows the conversation, the older pages and the live
// refresh, the composer and its reply, and how a phone's keyboard leaves the layout.
func (r *commandRun) pinAndConversation() {
	p, w := r.p, r.w
	coordinator := r.lane("coordinator")
	// The pinned coordinator shows its conversation under its card, with the reading order and the link to the inbox.
	r.pin("coordinator")
	p.waitFor(fmt.Sprintf(`document.querySelector('.radar-conversation-slot section.conv h2')?.textContent.startsWith('Conversation') && document.querySelector('.conv-inbox').getAttribute('href') === '#/inbox?lane=%s' && document.querySelectorAll('.conv-msg').length === 1`, coordinator))
	p.waitFor(`document.querySelector('.conv-msg.theirs .badge')?.textContent === 'Needs answer'`)
	if r.hovered != "" && r.requests(r.hovered) != 0 {
		r.t.Errorf("a hover read the conversation of %s: %d requests", r.hovered, r.requests(r.hovered))
	}
	if r.requests("coordinator") == 0 {
		r.t.Error("a pin read no conversation")
	}
	if p.read(`String(document.querySelector('.radar-conversation-hint') === null)`) != "true" {
		r.t.Error("the hint stays under a pinned session")
	}
	r.geometry("the conversation")
	first := w.conversation(coordinator)
	p.until("the panel marks the messages it shows read", func() bool { return !w.message(first[0].ID).Unread })

	// The text of an unsent message waits for the owner's return; another session's conversation has its own, and pages.
	reply := fmt.Sprintf("Use release/%s.", strings.ReplaceAll(r.c.name, "-", "."))
	p.waitFor(`document.querySelector('.conv-composer .btn.primary').disabled`)
	r.focusField(".conv-text")
	p.keys(reply)
	p.waitFor(fmt.Sprintf(`document.querySelector('.conv-text').value === %s && !document.querySelector('.conv-composer .btn.primary').disabled`, js(reply)))
	if r.c.mobile && r.c.size == "phone" {
		r.keyboardLeavesTheLayout()
	}
	r.pin("workerA")
	p.waitFor(fmt.Sprintf(`document.querySelector('.conv-text')?.getAttribute('aria-label') === 'Message %s' && document.querySelectorAll('.conv-msg').length === 20`, w.fleet["workerA"].Handle))
	r.paging()
	r.pin("coordinator")
	p.waitFor(fmt.Sprintf(`document.querySelector('.conv-text')?.getAttribute('aria-label') === 'Message %s' && document.querySelector('.conv-text').value === %s`, w.fleet["coordinator"].Handle, js(reply)))

	// The composer replies to what waits for the owner, and a send arrives in the list.
	p.waitFor(`document.querySelector('.conv-reply:not(.hidden)')?.textContent.startsWith('Replying to ') && document.querySelector('.conv-reply').textContent.includes('Which branch should the workers use')`)
	if got := p.read(`document.querySelector('.conv-reply button').getAttribute('aria-label') + '|' + document.querySelector('.conv-reply button').classList.contains('icon-btn')`); got != "Send as a new message|true" {
		r.t.Errorf("the reply line's button = %s", got)
	}
	r.focusField(".conv-text")
	r.sendWithKeys()
	p.waitFor(fmt.Sprintf(`document.querySelector('.conv-text').value === '' && document.querySelector('.conv-msg.mine:first-child')?.textContent.includes(%s)`, js(reply)))
	p.waitFor(`document.querySelector('.conv-msg.mine:first-child .badge')?.textContent === 'Queued' && !document.querySelector('.conv-msg.theirs .badge')`)
	sent := w.conversation(coordinator)[0]
	if sent.Body != reply || sent.From.Kind != "owner" || sent.To.ID != coordinator || sent.ReplyTo != first[0].ID {
		r.t.Errorf("the message sent = %+v", sent)
	}
	if got := w.message(first[0].ID); got.State != store.MsgReplied {
		r.t.Errorf("the message it answered is %s", got.State)
	}
	p.waitFor(`document.querySelector('.conv-reply').classList.contains('hidden')`)

	// A reply the session sends arrives at the top without a reload.
	w.fromSession(w.fleet["coordinator"], store.MsgNotice, "Understood, branching from release.", "")
	p.waitFor(`(() => { const l = document.querySelector('.conv-list'); return l.firstElementChild.textContent.includes('Understood, branching from release.') && l.firstElementChild.classList.contains('theirs') && l.scrollTop <= 24; })()`)
	if got := p.read(`document.querySelector('.conv-list').firstElementChild.querySelector('.badge')?.textContent`); got != "Notice" {
		r.t.Errorf("the notice's badge = %q", got)
	}
	r.geometry("the conversation after a send")
	p.read(`document.querySelector('.conv-head').scrollIntoView({block: 'start'}), ''`)
	r.shoot("conversation")
}

// blipPoint answers where the blip of a session is on the canvas, once it stands still and nothing is over it.
func (r *commandRun) blipPoint(key string) (float64, float64) {
	r.t.Helper()
	r.p.read(`window.__blipWait = {}, ''`)
	r.p.waitFor(`(() => { const state = window.__blipWait;
        document.querySelector('.radar-scope').scrollIntoView({block: 'center'});
        const p = window.__point(` + js(r.lane(key)) + `);
        if (!p || !p.ok) { state.n = 0; return false; }
        state.n = Math.abs(state.x - p.x) < 1 && Math.abs(state.y - p.y) < 1 ? state.n + 1 : 0;
        state.x = p.x; state.y = p.y;
        if (state.n >= 2) { window.__blipResult = {X: p.x, Y: p.y}; return true; } return false;
    })()`)
	var pt struct{ X, Y float64 }
	r.p.decode(`window.__blipResult`, &pt)
	return pt.X, pt.Y
}

// sendWithKeys sends with Ctrl+Enter on a desk and with the Send button on a phone, which has no such key.
func (r *commandRun) sendWithKeys() {
	r.t.Helper()
	if r.c.mobile {
		r.pressAndWait(".conv-composer .btn.primary", "the message to go", `document.querySelector('.conv-text').value === ''`)
		return
	}
	r.p.keys(kb.Enter, chromedp.ModifierCtrl)
}

// paging reads the conversation of a session of 45 messages: a page of 20 that opens at the top, and two more pages
// that go below it and leave the message the owner was looking at in place. A reply that arrives while the owner reads
// older messages leaves the position, and the "New messages" button takes the owner to the top.
func (r *commandRun) paging() {
	p, w := r.p, r.w
	order := `JSON.stringify([...document.querySelectorAll('.conv-msg .conv-body')].map((b) => b.textContent.match(/\d+/)[0]))`
	if got := p.read(`(() => { const l = document.querySelector('.conv-list'); return String(l.scrollTop <= 24 && !document.querySelector('.conv-older').classList.contains('hidden')); })()`); got != "true" {
		r.t.Error("the first page does not open at the top with an Older messages button")
	}
	for _, loaded := range []int{40, 45} {
		p.read(`document.querySelector('.conv-list').scrollTop = 0, ''`)
		var before struct {
			ID  string
			Top float64
		}
		p.decode(`(() => { const l = document.querySelector('.conv-list'), m = l.querySelector('.conv-msg'); return { id: m.dataset.id, top: m.getBoundingClientRect().top - l.getBoundingClientRect().top }; })()`, &before)
		r.pressAndWait(".conv-older", "an older page", fmt.Sprintf(`document.querySelectorAll('.conv-msg').length === %d`, loaded))
		p.waitFor(fmt.Sprintf(`document.querySelectorAll('.conv-msg').length === %d`, loaded))
		var after struct{ Top float64 }
		p.decode(`(() => { const l = document.querySelector('.conv-list'), m = l.querySelector('.conv-msg[data-id=`+js(before.ID)+`]'); return { top: m.getBoundingClientRect().top - l.getBoundingClientRect().top }; })()`, &after)
		if d := after.Top - before.Top; d < -2 || d > 2 {
			r.t.Errorf("loading older messages moved the message in view by %.1f px", d)
		}
	}
	p.waitFor(`document.querySelector('.conv-older').classList.contains('hidden')`)
	var numbers []string
	if err := json.Unmarshal([]byte(p.read(order)), &numbers); err != nil || len(numbers) != 45 {
		r.t.Fatalf("the messages = %v, %v", numbers, err)
	}
	for i, n := range numbers {
		if n != fmt.Sprintf("%02d", 45-i) {
			r.t.Fatalf("message %d reads %s: the list is not newest first", i+1, n)
		}
	}
	// Away from the newest messages, a reply offers the button.
	p.read(`document.querySelector('.conv-list').scrollTop = 100, ''`)
	var anchor struct {
		ID  string
		Top float64
	}
	p.decode(`(() => { const l = document.querySelector('.conv-list'), m = [...l.querySelectorAll('.conv-msg')].find(m => m.getBoundingClientRect().bottom > l.getBoundingClientRect().top); return {id:m.dataset.id, top:m.getBoundingClientRect().top-l.getBoundingClientRect().top}; })()`, &anchor)
	w.fromSession(w.fleet["workerA"], store.MsgNotice, "Worker note 46", "")
	p.waitFor(`document.querySelectorAll('.conv-msg').length === 46 && !document.querySelector('.conv-new').classList.contains('hidden')`)
	var after struct{ Top float64 }
	p.decode(`(() => { const l = document.querySelector('.conv-list'), m = [...l.querySelectorAll('.conv-msg')].find(m => m.dataset.id === `+js(anchor.ID)+`); return {top:m.getBoundingClientRect().top-l.getBoundingClientRect().top}; })()`, &after)
	if d := after.Top - anchor.Top; d < -2 || d > 2 {
		r.t.Errorf("live arrival moved the visible message by %.1f px", d)
	}
	r.pressAndWait(".conv-new", "New messages to take the owner down", `document.querySelector('.conv-new').classList.contains('hidden')`)
	p.waitFor(`(() => { const l = document.querySelector('.conv-list'); return l.scrollTop <= 24 && document.querySelector('.conv-new').classList.contains('hidden'); })()`)
}

// keyboardLeavesTheLayout is the phone's keyboard: while a text field of the conversation has the focus, a viewport
// that shrinks leaves the layout as it was; when the field loses the focus the frame lays out again at the measured
// height: the layout the rule gives there, which for an upright window is Below (an upright frame is never a drawer),
// with a shorter panel under the square where the panel is above its 20 rem floor.
func (r *commandRun) keyboardLeavesTheLayout() {
	p := r.p
	p.waitFor(`document.activeElement === document.querySelector('.conv-text')`)
	before := r.layout()
	if before.Layout != "radar-below" {
		r.t.Fatalf("the layout before the keyboard is %q", before.Layout)
	}
	const panelHeight = `parseFloat(document.querySelector('.radar-frame').style.getPropertyValue('--radar-panel-height'))`
	panel := p.read(`String(` + panelHeight + `)`)
	// A viewport short enough that H is under 0.85 W in normal mode, and still taller than it is wide, so that the page
	// stays upright and the frame Below.
	r.emulate(r.c.height - 450)
	p.waitFor(fmt.Sprintf(`innerHeight === %d`, r.c.height-450))
	if got, err := chromedp.Run(p.ctx, chromedp.Evaluate[bool](`new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve(true))))`, chromedp.EvalAwaitPromise)); err != nil || !got {
		r.t.Fatal(err)
	}
	// The square is where it was in the frame (the page may scroll the field into view, which moves the frame in the window).
	if after := r.layout(); after.Layout != before.Layout || after.X != before.X || after.W != before.W || after.H != before.H {
		r.t.Errorf("the keyboard changed the layout from %+v to %+v", before, after)
	}
	// Each layout sets the frame's height; the layouts after the blur are counted.
	p.read(`(() => { if (!window.__layoutHook) { const set = CSSStyleDeclaration.prototype.setProperty;
		CSSStyleDeclaration.prototype.setProperty = function (k, ...rest) { if (k === '--radar-height') window.__layouts++; return set.call(this, k, ...rest); };
		window.__layoutHook = true; } window.__layouts = 0; return ''; })()`)
	p.read(`document.activeElement.blur(), ''`)
	// The frame lays out again at the measured height. In normal mode the layout is the rule's there (full screen scrolls
	// the frame to the field, which the rule's placement check does not model).
	p.waitFor(`window.__layouts > 0 && (!!document.querySelector('.radar-max') || ` + radarRuleHolds("sessions") + `) && document.querySelector('.radar-frame').classList.contains('radar-below') && (` + panelHeight + ` < ` + panel + ` || ` + panelHeight + ` === 20 * parseFloat(getComputedStyle(document.documentElement).fontSize))`)
	r.emulate(r.c.height)
	p.waitFor(fmt.Sprintf(`innerHeight === %d && document.querySelector('.radar-frame').classList.contains('radar-below')`, r.c.height))
}

// choose toggles a session among the chosen ones with the gesture of the size: a Ctrl-click on a desk (a Cmd-click on
// macOS, where a Ctrl-click opens the context menu and clicks nothing), a tap on a phone.
func (r *commandRun) choose(key string) {
	r.t.Helper()
	x, y := r.blipPoint(key)
	switch {
	case r.c.mobile:
		r.p.tapAt(x, y)
	case runtime.GOOS == "darwin":
		r.p.clickAt(x, y, chromedp.ModifierMeta)
	default:
		r.p.clickAt(x, y, chromedp.ModifierCtrl)
	}
}

type marks struct {
	Badge, Label, Log string
	Options           map[string]struct{ Checked, Text string }
	Rows              map[string]struct {
		Check bool
		Word  string
	}
}

// chosen waits for the set of chosen sessions to be these, and reads how the radar marks them.
func (r *commandRun) chosen(keys ...string) {
	r.t.Helper()
	p := r.p
	want := len(keys)
	p.waitFor(fmt.Sprintf(`document.querySelectorAll('.bc-chosen-list .bc-row').length === %d && document.querySelector('.bc-source [data-source=chosen]').textContent === 'Chosen (%d)'`, want, want))
	// The recipients of the preview are marked on the Items too, so the marks are those of the chosen set once the
	// preview of that set has been read.
	p.waitFor(fmt.Sprintf(`document.querySelector('.bc-count').textContent === %s`, js(fmt.Sprintf("%d session%s", want, map[bool]string{true: "", false: "s"}[want == 1]))))
	var m marks
	p.decode(`(() => {
      const out = { badge: document.querySelector('.radar-chosen-count').classList.contains('hidden') ? '' : document.querySelector('.radar-chosen-count').textContent,
        label: document.querySelector('.radar-message-toggle').getAttribute('aria-label'), log: document.querySelector('.radar-chosen-log').textContent, options: {}, rows: {} };
      for (const b of __blips) { const o = document.getElementById(b.optionId); out.options[b.id] = { checked: o.getAttribute('aria-checked') || '', text: o.textContent };
        const row = document.querySelector('.radar-item[data-blip="' + b.id + '"]'); out.rows[b.id] = { check: !!row.querySelector('.radar-item-check'), word: row.querySelector('.radar-item-chosen')?.textContent || '' }; }
      return out;
    })()`, &m)
	wantBadge, wantLog := "", ""
	if want > 0 {
		wantBadge, wantLog = fmt.Sprint(want), fmt.Sprintf("%d sessions chosen", want)
		if want == 1 {
			wantLog = "1 session chosen"
		}
	}
	wantLabel := "Message sessions"
	if want > 0 {
		wantLabel += fmt.Sprintf(", %d chosen", want)
	}
	if want == 0 {
		m.Log, wantLog = "", "" // sending to the chosen empties the set without a word of its own
	}
	if m.Badge != wantBadge || m.Label != wantLabel || m.Log != wantLog {
		r.t.Errorf("the control says badge %q, label %q, log %q; want %q, %q, %q", m.Badge, m.Label, m.Log, wantBadge, wantLabel, wantLog)
	}
	chosen := map[string]bool{}
	for _, k := range keys {
		chosen[r.lane(k)] = true
	}
	for lane, o := range m.Options {
		on := chosen[lane]
		if (o.Checked == "true") != on || o.Checked == "" || strings.HasSuffix(o.Text, ", chosen") != on {
			r.t.Errorf("option %s: aria-checked %q, text %q, chosen %v", lane, o.Checked, o.Text, on)
		}
		if row := m.Rows[lane]; row.Check != on || (row.Word == ", chosen") != on {
			r.t.Errorf("row %s: %+v, chosen %v", lane, row, on)
		}
	}
}

// chosenSessions chooses sessions on the radar (Shift-click, Ctrl-click and Space on a desk; the composer's Chosen mode
// and taps on a phone), checks the marks, and sends one broadcast to them through the confirmation that names the count.
func (r *commandRun) chosenSessions() {
	p, w := r.p, r.w
	pinned := p.read(`document.querySelector('.radar-scope').getAttribute('aria-activedescendant')`)
	card := p.read(`document.querySelector('.radar-card .rc-name').textContent`)
	if card == "" {
		r.t.Fatal("no card shows the pinned session")
	}
	var picks []string
	if r.c.mobile {
		// The composer opens on By filter with nothing chosen; Chosen turns taps into toggles.
		r.pressAndWait(".radar-message-toggle", "the composer to open", `document.querySelector('.radar-panel.radar-composing')`)
		p.waitFor(`document.querySelector('.radar-message-toggle[aria-expanded=true]') && document.querySelector('.radar-panel.radar-composing') && document.querySelector('.bc-source [data-source=filter][aria-pressed=true]')`)
		r.pressAndWait(".bc-source [data-source=chosen]", "Chosen to be pressed", `document.querySelector('.bc-source [data-source=chosen][aria-pressed=true]')`)
		p.waitFor(`document.querySelector('.bc-source [data-source=chosen][aria-pressed=true]') && document.querySelector('.bc-chosen').textContent.includes('Tap sessions on the radar to choose them.')`)
		picks = r.clear("workerA", "workerB", "reviewer", "coordinator", "own")
		if len(picks) < 3 {
			r.t.Fatalf("only %v stand apart on the canvas to tap", picks)
		}
		picks = picks[:3]
		for i, k := range picks {
			r.choose(k)
			r.chosen(picks[:i+1]...)
		}
	} else {
		// A Shift-click on an Items row chooses it without moving the pin or the card, and opens the composer on Chosen.
		r.press(r.item("workerA"), chromedp.ModifierShift)
		p.waitFor(`document.querySelector('.radar-panel.radar-composing') && document.querySelector('.bc-source [data-source=chosen][aria-pressed=true]')`)
		r.chosen("workerA")
		if got := p.read(`document.querySelector('.radar-scope').getAttribute('aria-activedescendant')`); got != pinned {
			r.t.Errorf("a Shift-click moved the pin from %s to %s", pinned, got)
		}
		if got := p.read(`document.querySelector('.radar-card .rc-name').textContent`); got != card {
			r.t.Errorf("a Shift-click changed the card from %q to %q", card, got)
		}
		apart := r.clear("workerB", "reviewer", "coordinator", "own")
		if len(apart) == 0 {
			r.t.Fatal("no blip stands apart on the canvas to Ctrl-click")
		}
		second := apart[0]
		third := "reviewer"
		if second == "reviewer" {
			third = "workerB"
		}
		r.choose(second)
		r.chosen("workerA", second)
		// Space on the focused scope chooses the active session, and chooses it no more the second time.
		p.read(`document.querySelector('.radar-scope').focus(), ''`)
		for range w.live {
			if p.read(fmt.Sprintf(`String(document.querySelector('.radar-scope').getAttribute('aria-activedescendant') === __blips.find((b) => b.id === %s).optionId)`, js(r.lane(third)))) == "true" {
				break
			}
			p.keys(kb.ArrowRight)
		}
		p.keys(" ")
		r.chosen("workerA", second, third)
		p.keys(" ")
		r.chosen("workerA", second)
		p.keys(" ")
		r.chosen("workerA", second, third)
		picks = []string{"workerA", second, third}
	}
	r.geometry("the composer on Chosen")

	// The composer lists them, and the message goes to them.
	p.waitFor(fmt.Sprintf(`document.querySelector('.bc-count').textContent === '3 sessions' && JSON.stringify([...document.querySelectorAll('.bc-list .bc-row .handle')].map((n) => n.textContent).sort()) === %s`,
		js(mustJSON(sortedStrings(w.handles(picks...))))))
	if got := p.read(`JSON.stringify([...document.querySelectorAll('.bc-chosen-list .bc-row button')].map((b) => b.getAttribute('aria-label')))`); !strings.Contains(got, "Remove "+w.fleet["workerA"].Handle) {
		r.t.Errorf("the chosen list's buttons = %s", got)
	}
	r.focusField(".bc-text")
	p.keys("Check in with a one-line status.")
	p.waitFor(`document.querySelector('.bc-send').getAttribute('aria-label') === 'Send to 3 sessions' && !document.querySelector('.bc-send').disabled`)
	r.shoot("chosen")
	r.pressAndWait(".bc-send", "the confirmation", `document.querySelector('dialog.bc-confirm[open]')`)
	p.waitFor(`document.querySelector('dialog.bc-confirm[open]')`)
	if got := p.read(`JSON.stringify([document.querySelector('dialog.bc-confirm h2').textContent, ...[...document.querySelectorAll('dialog.bc-confirm .bc-confirm-lines p')].map((n) => n.textContent), document.querySelector('dialog.bc-confirm button[type=submit]').textContent])`); got != `["Send to 3 sessions?","3 chosen sessions","Each session gets this message as its own copy.","Send to 3"]` {
		r.t.Errorf("the confirmation = %s", got)
	}
	r.pressAndWait("dialog.bc-confirm button[type=submit]", "the confirmation to close", `!document.querySelector('dialog.bc-confirm[open]')`)
	id := r.sentBroadcast("Sent to 3 sessions.")
	b := w.broadcast(id)
	r.checkRows(b, picks, "Check in with a one-line status.")
	// Sending to the chosen empties the set.
	r.chosen()
	p.waitFor(`document.querySelector('.bc-last')?.textContent === 'Last broadcast: 3 sent · 0 replied · 3 waiting'`)
}

func sortedStrings(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

// sentBroadcast waits for the toast of a send, with its View link, and answers the broadcast's ID.
func (r *commandRun) sentBroadcast(toast string) string {
	r.t.Helper()
	r.p.waitFor(fmt.Sprintf(`[...document.querySelectorAll('.toast')].some((t) => t.firstChild.textContent === %s && t.querySelector('a.toast-link')?.textContent === 'View')`, js(toast)))
	href := r.p.read(fmt.Sprintf(`[...document.querySelectorAll('.toast')].find((t) => t.firstChild.textContent === %s).querySelector('a.toast-link').getAttribute('href')`, js(toast)))
	id, ok := strings.CutPrefix(href, "#/broadcasts/")
	if !ok || !protocol.ValidULID(id) {
		r.t.Fatalf("the toast's link = %q", href)
	}
	r.sent = append(r.sent, id)
	return id
}

// checkRows checks the rows a broadcast stored: one per recipient, of the owner, to the lane, with the broadcast's ID.
func (r *commandRun) checkRows(b messaging.BroadcastView, keys []string, body string) {
	r.t.Helper()
	w := r.w
	var got, want []string
	for _, rec := range b.Recipients {
		got = append(got, rec.Session.ID)
		m := rec.Message
		if m.BroadcastID != b.ID || m.From.Kind != "owner" || m.To.ID != rec.Session.ID || m.Body != body || m.Kind != protocol.MessageInstruction || m.State != store.MsgQueued || m.Address != "lane:"+rec.Session.ID {
			r.t.Errorf("row of %s = %+v", rec.Handle, m)
		}
	}
	for _, k := range keys {
		want = append(want, r.lane(k))
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) || b.Counts.Recipients != len(keys) || b.ID == "" || !b.Kept {
		r.t.Errorf("the broadcast reached %v (%+v), want %v", got, b.Counts, want)
	}
	for _, k := range []string{"own", "asker"} {
		if slices.Contains(got, w.fleet[k].LaneID) && !slices.Contains(want, w.fleet[k].LaneID) {
			r.t.Errorf("a broadcast reached the owner's own session %s", k)
		}
	}
}

// setRole picks a role in the composer's filter, and an optional state chip, as the owner does.
func (r *commandRun) setRole(value string) {
	r.t.Helper()
	r.p.read(fmt.Sprintf(`(() => { const s = document.querySelector('.bc-filter select[aria-label=Role]'); s.value = %s; s.dispatchEvent(new Event('change')); return ''; })()`, js(value)))
}

// recipients waits for the composer's preview to list these recipients in this order and skip these sessions.
func (r *commandRun) recipients(count int, keys []string, skipped []string) {
	r.t.Helper()
	r.p.waitFor(fmt.Sprintf(`document.querySelector('.bc-count').textContent === %s && JSON.stringify([...document.querySelectorAll('.bc-list .bc-row .handle')].map((n) => n.textContent)) === %s`,
		js(fmt.Sprintf("%d session%s", count, map[bool]string{true: "", false: "s"}[count == 1])), js(mustJSON(r.w.handles(r.w.ordered(keys...)...)))))
	var got []string
	r.p.decode(`[...document.querySelectorAll('.bc-skipped li')].map((n) => n.textContent)`, &got)
	if !slices.Equal(sortedStrings(got), sortedStrings(skipped)) {
		r.t.Errorf("skipped = %q, want %q", got, skipped)
	}
	if len(skipped) > 0 {
		if got := r.p.read(`document.querySelector('.bc-skipped summary').textContent + '|' + document.querySelector('.bc-skipped').open`); got != fmt.Sprintf("Skipped (%d)|true", len(skipped)) {
			r.t.Errorf("the skipped disclosure = %s", got)
		}
	} else if r.p.read(`String(document.querySelector('.bc-skipped').classList.contains('hidden'))`) != "true" {
		r.t.Error("a preview with nothing skipped shows a Skipped disclosure")
	}
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// composerByFilter lists the recipients of each filter: All roles leaves out the owner's own sessions, Coordinators,
// Project roles and Idle list who they should and skip who cannot receive, and My own sessions lists them.
func (r *commandRun) composerByFilter() {
	p := r.p
	r.pressAndWait(".bc-source [data-source=filter]", "By filter to be pressed", `document.querySelector('.bc-source [data-source=filter][aria-pressed=true]')`)
	p.waitFor(`document.querySelector('.bc-source [data-source=filter][aria-pressed=true]') && document.querySelector('.bc-role-hint')?.textContent === 'All roles leaves out your own sessions.'`)
	if got := p.read(`document.querySelector('.bc-source').getAttribute('role') + '|' + [...document.querySelectorAll('.bc-source button')].map((b) => b.textContent).join(',')`); got != "group|By filter,Chosen (0)" {
		r.t.Errorf("the source buttons = %s", got)
	}
	noRoute, pending := r.w.skipped("noroute", reasonNoRoute), r.w.skipped("pending", reasonNotStarted)
	// The default: every role but the owner's own, with a pending launch and a session with no route skipped.
	r.recipients(4, r.w.ordered("coordinator", "reviewer", "workerA", "workerB"), []string{noRoute, pending})
	r.geometry("the composer by filter")
	r.focusField(".bc-text")
	p.keys("Report what you are blocked on.")
	p.waitFor(`document.querySelector('.bc-send').getAttribute('aria-label') === 'Send to 4 sessions' && !document.querySelector('.bc-send').disabled`)
	p.read(`document.querySelector('.bc-recipients').scrollIntoView({block: 'nearest'}), ''`)
	r.shoot("composer")

	r.setRole("coordinators")
	r.recipients(1, []string{"coordinator"}, nil)
	r.setRole("roles")
	p.waitFor(`!document.querySelector('.bc-filter select[aria-label="Project role"]').closest('.bc-field').classList.contains('hidden')`)
	r.recipients(1, []string{"reviewer"}, nil)
	if got := p.read(`[...document.querySelector('.bc-filter select[aria-label="Project role"]').options].map((o) => o.text).join(',')`); got != "Any project role,reviewer" {
		r.t.Errorf("the project roles = %s", got)
	}
	r.setRole("all")
	r.recipients(4, r.w.ordered("coordinator", "reviewer", "workerA", "workerB"), []string{noRoute, pending})
	r.pressAndWait(".bc-states [data-state=idle]", "the Idle chip to press", `document.querySelector('.bc-states [data-state=idle][aria-pressed=true]')`)
	r.recipients(1, []string{"workerB"}, []string{noRoute})
	r.press(".bc-states [data-state=idle]")
	p.waitFor(`document.querySelector('.bc-states [data-state=idle][aria-pressed=false]')`)
	r.setRole("driven")
	r.recipients(1, []string{"own"}, []string{r.w.skipped("asker", reasonNoRoute)})
	if got := p.read(`JSON.parse(localStorage.getItem('lab-ui-broadcast-filter')).role`); got != "driven" {
		r.t.Errorf("the remembered filter = %s", got)
	}
	r.setRole("all")
	r.recipients(4, r.w.ordered("coordinator", "reviewer", "workerA", "workerB"), []string{noRoute, pending})
}

// sendByFilter sends the broadcast the composer holds, and checks the rows through the API.
func (r *commandRun) sendByFilter() {
	p, w := r.p, r.w
	p.waitFor(`document.querySelector('.bc-text').value === 'Report what you are blocked on.' && document.querySelector('.bc-send').getAttribute('aria-label') === 'Send to 4 sessions' && !document.querySelector('.bc-send').disabled`)
	r.pressAndWait(".bc-send", "the confirmation", `document.querySelector('dialog.bc-confirm[open]')`)
	p.waitFor(`document.querySelector('dialog.bc-confirm[open]')`)
	want := `["Send to 4 sessions?","All sessions","Each session gets this message as its own copy.","2 matching sessions cannot receive and are skipped.","Send to 4"]`
	if got := p.read(`JSON.stringify([document.querySelector('dialog.bc-confirm h2').textContent, ...[...document.querySelectorAll('dialog.bc-confirm .bc-confirm-lines p')].map((n) => n.textContent), document.querySelector('dialog.bc-confirm button[type=submit]').textContent])`); got != want {
		r.t.Errorf("the confirmation = %s", got)
	}
	r.pressAndWait("dialog.bc-confirm button[type=submit]", "the confirmation to close", `!document.querySelector('dialog.bc-confirm[open]')`)
	id := r.sentBroadcast("Sent to 4 sessions.")
	b := w.broadcast(id)
	keys := []string{"coordinator", "reviewer", "workerA", "workerB"}
	r.checkRows(b, keys, "Report what you are blocked on.")
	if len(b.Skipped) != 2 {
		r.t.Errorf("the broadcast's skipped sessions = %+v", b.Skipped)
	}
	codes := map[string]string{}
	for _, s := range b.Skipped {
		codes[s.LaneID] = s.Code
	}
	if codes[r.lane("pending")] != protocol.SkipNotStarted || codes[r.lane("noroute")] != protocol.SkipNoRoute {
		r.t.Errorf("the skipped codes = %v", codes)
	}
	var list struct {
		Broadcasts []messaging.BroadcastSummary `json:"broadcasts"`
	}
	w.get("/v1/broadcasts", &list)
	if len(list.Broadcasts) != 2 || list.Broadcasts[0].ID != id || list.Broadcasts[0].Counts.Recipients != 4 || list.Broadcasts[0].Counts.Skipped != 2 {
		r.t.Errorf("the broadcasts = %+v", list.Broadcasts)
	}
	p.waitFor(`document.querySelector('.bc-last')?.textContent === 'Last broadcast: 4 sent · 0 replied · 4 waiting'`)
	r.closeWithButton()
	// The Message sessions control closes the composer, and the card, the conversation and the rest come back.
	r.pressAndWait(".radar-message-toggle", "the composer to close", `!document.querySelector('.radar-panel.radar-composing')`)
	p.waitFor(`!document.querySelector('.radar-panel.radar-composing') && document.querySelector('.radar-message-toggle[aria-expanded=false]')`)
	r.geometry("the panel after the composer")
}

// closeWithButton closes the open composer with its Close icon button, checks that the pinned session's card and
// conversation come back, and opens the composer again with the Message sessions control.
func (r *commandRun) closeWithButton() {
	r.t.Helper()
	p := r.p
	card := p.read(`document.querySelector('.radar-card .rc-name').textContent`)
	if got := p.read(`(() => { const b = document.querySelector('.radar-composer .bc-head button'); return [document.querySelector('.radar-composer .bc-head h2').textContent, b.getAttribute('aria-label'), b.title, b.className, !!b.querySelector('svg')].join('|'); })()`); got != "Broadcast|Close|Close|btn small icon-btn|true" {
		r.t.Errorf("the composer's head = %s", got)
	}
	r.pressAndWait(".radar-composer .bc-head button", "the Close button to close the composer", `!document.querySelector('.radar-panel.radar-composing')`)
	p.waitFor(fmt.Sprintf(`document.querySelector('.radar-message-toggle[aria-expanded=false]') && !document.querySelector('.radar-card').classList.contains('hidden') && document.querySelector('.radar-card .rc-name').textContent === %s && getComputedStyle(document.querySelector('.radar-card')).display !== 'none' && document.querySelectorAll('.radar-conversation-slot .conv-msg').length > 0 && getComputedStyle(document.querySelector('.radar-conversation-slot')).display !== 'none' && getComputedStyle(document.querySelector('.radar-composer')).display === 'none'`, js(card)))
	r.geometry("the panel after Close")
	r.pressAndWait(".radar-message-toggle", "the composer to open again", `document.querySelector('.radar-panel.radar-composing') && document.querySelector('.bc-head')`)
}

// repliesToTheBroadcast follows a recipient's delivery and reply in the conversation: the owner's row carries a
// Broadcast tag, its delivery moves live, and the reply carries the link to the broadcast.
func (r *commandRun) repliesToTheBroadcast() {
	p, w := r.p, r.w
	id := r.sent[len(r.sent)-1]
	b := w.broadcast(id)
	var row messaging.BroadcastRecipientView
	for _, rec := range b.Recipients {
		if rec.Session.ID == r.lane("coordinator") {
			row = rec
		}
	}
	r.pin("coordinator")
	p.waitFor(fmt.Sprintf(`document.querySelector(%s)?.getAttribute('href') === '#/broadcasts/%s'`, js(".conv-msg.mine[data-id="+js(row.Message.ID)+"] a.conv-tag"), id))
	ctx := r.t.Context()
	for _, step := range []struct{ to, via string }{{store.MsgAtWorker, ""}, {store.MsgAdmitted, protocol.ViaClaudeSocket}} {
		if _, _, err := w.st.TransitionMessage(ctx, row.Message.ID, step.to, store.Transition{DeliveredVia: step.via}); err != nil {
			r.t.Fatal(err)
		}
	}
	mine := ".conv-msg.mine[data-id=" + js(row.Message.ID) + "] .conv-msg-head"
	badges := func(sel string) string {
		return `[...document.querySelectorAll(` + js(sel+` .badge`) + `)].map((b) => b.textContent).join(',')`
	}
	p.waitFor(badges(mine) + ` === 'Broadcast,Delivered'`)
	reply := w.fromSession(w.fleet["coordinator"], store.MsgNotice, "Nothing blocks me.", row.Message.ID)
	theirs := ".conv-msg.theirs[data-id=" + js(reply.ID) + "] .conv-tag"
	p.waitFor(fmt.Sprintf(`document.querySelector(%s)?.textContent === 'Reply to your broadcast' && document.querySelector(%s).getAttribute('href') === '#/broadcasts/%s'`, js(theirs), js(theirs), id))
	p.waitFor(badges(mine) + ` === 'Broadcast,Replied'`)
	if got := w.message(reply.ID); got.ReplyToBroadcastID != id {
		r.t.Errorf("the reply's reply_to_broadcast_id = %q", got.ReplyToBroadcastID)
	}
}

// leavingTheRadar follows the link to the inbox, which leaves full screen first, and Open, which opens the session.
func (r *commandRun) leavingTheRadar() {
	p := r.p
	r.pressAndWait(".conv-inbox", "the inbox to open", `location.hash.startsWith('#/inbox')`)
	p.waitFor(fmt.Sprintf(`location.hash === '#/inbox?lane=%s' && !document.querySelector('.radar-max') && !document.fullscreenElement`, r.lane("coordinator")))
	p.navigate(r.w.base + "/#/")
	p.waitFor(`document.querySelector('.radar-scope [role=option]') && document.querySelector('.view-toggle [data-view=radar][aria-pressed=true]')`)
	if r.c.mode == "full" {
		r.pageSettled()
		p.enterRadarFullscreen(false)
		p.waitFor(`document.querySelector('.radar-max')`)
	}
	p.read(`(() => { const b = document.querySelector('.radar-panel-toggle'); if (b.getAttribute('aria-expanded') !== 'true') __browserClick(b); document.querySelector('.radar-items').open = true; return ''; })()`)
	p.waitFor(fmt.Sprintf(`document.querySelectorAll('.radar-item').length === %d && !document.querySelector('.radar-panel').hidden`, r.w.live))
	r.pin("workerB")
	r.pressAndWait(".radar-open", "Open to open the session", `location.hash.startsWith('#/sessions/') && !document.querySelector('.radar-scope') && !document.fullscreenElement`)
}

// broadcastPages reads the page of the broadcast the coordinator answered, and the list of broadcasts.
func (r *commandRun) broadcastPages() {
	p, w := r.p, r.w
	id := r.sent[len(r.sent)-1]
	p.navigate(w.base + "/#/broadcasts/" + id)
	p.waitFor(`document.querySelectorAll('table.rows tbody tr').length === 4`)
	var page struct {
		Result string
		Rows   []struct{ Handle, State, Reply string }
		Skip   []string
	}
	p.decode(`(() => ({
      result: document.querySelector('.bc-counts').textContent,
      rows: [...document.querySelectorAll('table.rows tbody tr')].map((tr) => ({ handle: tr.cells[0].textContent, state: tr.cells[3].textContent, reply: tr.cells[4].textContent })),
      skip: [...document.querySelectorAll('.bc-skip-list li')].map((n) => n.textContent) }))()`, &page)
	if page.Result != "4 sent · 1 replied · 3 waiting · 2 skipped" {
		r.t.Errorf("the broadcast's result = %q", page.Result)
	}
	for _, row := range page.Rows {
		replied := row.Handle == w.fleet["coordinator"].Handle
		if replied != strings.HasPrefix(row.State, "replied") || replied != strings.Contains(row.Reply, "Nothing blocks me.") || (!replied && !strings.Contains(row.Reply, "No reply")) {
			r.t.Errorf("recipient %+v", row)
		}
	}
	if !slices.Equal(sortedStrings(page.Skip), sortedStrings([]string{w.skipped("noroute", reasonNoRoute), w.skipped("pending", reasonNotStarted)})) {
		r.t.Errorf("the broadcast's skipped sessions = %q", page.Skip)
	}
	r.shoot("broadcast-page")
	p.navigate(w.base + "/#/broadcasts")
	p.waitFor(fmt.Sprintf(`document.querySelectorAll('table.rows tbody tr').length === %d`, len(r.sent)))
}

// listDialog is the Sessions page's Broadcast button in List view: the same composer in a dialog with By filter only,
// its recipients under the form, a bottom sheet on a phone.
func (r *commandRun) listDialog() {
	p := r.p
	p.navigate(r.w.base + "/#/")
	p.waitFor(`document.querySelector('.view-toggle [data-view=list]')`)
	r.pressAndWait(`.view-toggle [data-view=list]`, "List to be pressed", `document.querySelector('.view-toggle [data-view=list][aria-pressed=true]')`)
	p.waitFor(`document.querySelector('.view-toggle [data-view=list][aria-pressed=true]') && document.querySelector('.session-rows')`)
	r.pressExpr(`[...document.querySelectorAll('.page-head-actions .btn')].find((b) => b.textContent === 'Broadcast')`)
	p.waitFor(`document.querySelector('dialog.modal.broadcast-dialog[open]') && document.querySelector('dialog.broadcast-dialog .bc-count')?.textContent === '4 sessions'`)
	if got := p.read(`(() => { const d = document.querySelector('dialog.broadcast-dialog'), f = d.querySelector('.bc-form').getBoundingClientRect(), l = d.querySelector('.bc-recipients').getBoundingClientRect();
      return [!!d.querySelector('.bc-source'), l.top >= f.bottom - 1, [...d.querySelectorAll('.bc-actions button')].map((b) => b.textContent).join(','), d.querySelector('.bc-box .bc-send')?.getAttribute('aria-label')].join('|'); })()`); got != "false|true|Cancel|Send to 4 sessions" {
		r.t.Errorf("the dialog = %s", got)
	}
	r.pressAndWait(`dialog.broadcast-dialog .bc-actions button`, "the dialog to close", `!document.querySelector('dialog.broadcast-dialog')`)
	p.waitFor(`!document.querySelector('dialog.broadcast-dialog')`)
}
