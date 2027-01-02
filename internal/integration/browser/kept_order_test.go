//go:build browser

package browser

import (
	"strconv"
	"testing"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// A keyed list that drops a node moves none of the nodes after it (console-api.md, "Kept cards"): a node that kept its
// place keeps the focus, and a press held on it still clicks. Each test below draws one list of the console, focuses a
// node after the one that goes, and then holds a press on it across a redraw in which a node of the same size takes the
// place of the one that goes (so that the pointer stays over the node, and only taking the node out of the page could drop the click).

// openKeptPage opens the console's page with a stage to draw a list on: a layer over the page, so that nothing behind it
// answers a press.
func openKeptPage(t *testing.T) *terminalPage {
	t.Helper()
	path := chromium(t)
	w := newWorld(t)
	cookie := w.signIn()
	p := (&terminalWorld{world: w}).openTerminalPage(t, path, "desk", "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	p.navigate(w.base + "/#/")
	p.waitFor(`window.LabPlace && window.LabAccounts && window.LabHealth && window.LabConversation && window.LabBroadcast && window.LabMessages && window.LabRadar`)
	p.read(`window.stage = () => { const s = document.createElement('div'); s.className = 'kept-stage';
   s.style.cssText = 'position:fixed;inset:0;z-index:1000;overflow:auto;background:#fff;padding:1rem'; document.body.appendChild(s); return s; }, ''`)
	return p
}

// keptFocusAcross focuses the node the selector names (a node that takes no focus gets a tabindex), runs the redraw, waits
// for done, and checks that the same node is in the page and still has the focus.
func (p *terminalPage) keptFocusAcross(selector, redraw, done string) {
	p.t.Helper()
	p.read(`(() => { const n = document.querySelector(` + js(selector) + `); if (!n.matches('a[href], button, input, select, textarea, [tabindex]')) n.tabIndex = -1;
        n.focus({preventScroll: true}); window.__kept = n; return ''; })()`)
	if got := p.read(`String(document.activeElement === window.__kept)`); got != "true" {
		p.t.Fatalf("%s did not take the focus", selector)
	}
	p.read(`(() => { ` + redraw + `; return ''; })()`)
	p.waitFor(done)
	p.keptStill(selector, true)
}

// keptPressAcross holds a press on the node the selector names while the redraw runs, lets the mouse go, and checks that
// the node was clicked once and is the same node in the page.
func (p *terminalPage) keptPressAcross(selector, redraw, done string) {
	p.t.Helper()
	// A node that selects something when the pointer comes over it (a radar row) can move the list: settle there first.
	x, y := p.pointAt(selector)
	p.do(chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x, y))
	p.pointAt(selector)
	p.read(`(() => { const n = document.querySelector(` + js(selector) + `); window.__kept = n; window.__clicks = 0;
        n.addEventListener('click', () => { window.__clicks++; }); return ''; })()`)
	p.pressAcross(selector, `(() => { `+redraw+`; })()`)
	p.waitFor(done)
	p.waitFor(`window.__clicks === 1`)
	p.keptStill(selector, false)
}

func (p *terminalPage) keptStill(selector string, focused bool) {
	p.t.Helper()
	got := p.read(`String(document.querySelector(` + js(selector) + `) === window.__kept && window.__kept.isConnected && (!` + boolJS(focused) + ` || document.activeElement === window.__kept))`)
	if got != "true" {
		p.t.Fatalf("%s was replaced or moved, and lost the focus: now %s", selector,
			p.read(`(document.activeElement && (document.activeElement.getAttribute('data-blip') || document.activeElement.tagName)) + ' in page: ' + window.__kept.isConnected`))
	}
}

func boolJS(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// The Subscriptions cards of a machine: the card of a provider that goes leaves the card after it where it is.
func TestSubscriptionsCardKeepsFocusAndPressAcrossARemoval(t *testing.T) {
	p := openKeptPage(t)
	p.read(`(() => {
   const at = Date.now();
   window.accView = {machine: {id: 'alpha', name: 'alpha', reachable: true, login_supported: true}, providers: []};
   window.accAll = () => ['claude', 'codex'].map((provider) => ({provider, present: true, sign_in: 'signed_out', checked_at: at, windows: [{window_name: 'five_hour', used_pct: 34, resets_at: at + 3600000}], sessions: []}));
   window.accCalls = 0; window.accPending = [];
   const read = LabAPI.machineSubscriptions;
   LabAPI.machineSubscriptions = (id) => { if (id !== 'alpha') return read(id); accCalls++; return new Promise((resolve) => accPending.push(resolve)); };
   window.accShow = (providers) => { accView.providers = providers; accPending.shift()(structuredClone(accView)); };
   window.accPanel = LabAccounts.panel(accView.machine); stage().appendChild(accPanel.node);
   return 'ok';
 })()`)
	p.waitFor(`accCalls === 1`)
	p.read(`accShow(accAll()), ''`)
	p.waitFor(`document.querySelectorAll('.account-card').length === 2`)
	only := `accShow(accAll().filter((a) => a.provider === 'codex'))`
	one := `document.querySelectorAll('.account-card').length === 1`
	p.read(`accPanel.update(), ''`)
	p.waitFor(`accCalls === 2`)
	p.keptFocusAcross(`.account-card[data-provider="codex"] button`, only, one)
	p.read(`accPanel.update(), ''`)
	p.waitFor(`accCalls === 3`)
	p.read(`accShow(accAll()), ''`)
	p.waitFor(`document.querySelectorAll('.account-card').length === 2`)
	p.read(`accPanel.update(), ''`)
	p.waitFor(`accCalls === 4`)
	p.keptPressAcross(`.account-card[data-provider="codex"] .account-sub`, `accShow(accAll().map((a) => (a.provider === 'claude' ? Object.assign(a, {provider: 'gemini'}) : a)))`,
		`!document.querySelector('.account-card[data-provider="claude"]') && !!document.querySelector('.account-card[data-provider="gemini"]')`)
}

// The tiles of a machine's Health panel: the tile of a disk that goes leaves the tiles after it where they are.
func TestHealthTileKeepsFocusAndPressAcrossARemoval(t *testing.T) {
	p := openKeptPage(t)
	p.read(`(() => {
   // A revoked machine's panel reads no charts.
   window.healthOf = (disks) => ({id: 'alpha', name: 'alpha', os: 'linux', arch: 'amd64', status: 'reachable', revoked_at: 1765690000000, reported_at: Date.now(),
     health: {state: 'ok', reasons: [], readings: {}},
     report: {sessions_running: 3, machine: {cores: 8, load_1: 1, load_5: 1, load_15: 1, memory_total_bytes: 8e9, memory_available_bytes: 4e9, swap_total_bytes: 0, cpu_used_pct: 10,
       uptime_ms: 86400000, volumes: disks.map((path) => ({path, roles: [], free_bytes: 5e9, total_bytes: 1e10}))}}});
   window.healthPanel = LabHealth.machinePanel(healthOf(['/data/a', '/data/b'])); stage().appendChild(healthPanel.node);
   return 'ok';
 })()`)
	p.waitFor(`document.querySelectorAll('.health-tiles .stat').length === 9`)
	gone := `healthPanel.update({machine: healthOf(['/data/b'])})`
	p.keptFocusAcross(`.health-tiles [data-tile="sessions"]`, gone, `!document.querySelector('[data-tile="disk:/data/a"]')`)
	p.read(`healthPanel.update({machine: healthOf(['/data/a', '/data/b'])}), ''`)
	p.waitFor(`document.querySelectorAll('.health-tiles .stat').length === 9`)
	p.keptPressAcross(`.health-tiles [data-tile="uptime"]`, `healthPanel.update({machine: healthOf(['/data/c', '/data/b'])})`,
		`!document.querySelector('[data-tile="disk:/data/a"]') && !!document.querySelector('[data-tile="disk:/data/c"]')`)
}

// The messages of a session's conversation: a message that a refresh no longer reads leaves the messages after it where they are.
func TestConversationMessageKeepsFocusAndPressAcrossARemoval(t *testing.T) {
	p := openKeptPage(t)
	p.read(`(() => {
   const at = Date.now();
   window.cvMsg = (n) => ({id: 'cv' + n, created_at: at - (4 - n) * 60000, updated_at: at - (4 - n) * 60000, from: {kind: 'session', id: 'LANE-A', name: 'alpha-1'},
     to: {kind: 'owner', id: 'owner', name: 'owner'}, state: 'admitted', kind: 'instruction', body: 'text ' + n});
   window.cvPending = [];
   const read = LabAPI.conversation;
   LabAPI.conversation = (lane, query) => (lane === 'LANE-A' ? new Promise((resolve) => cvPending.push(resolve)) : read(lane, query));
   const watch = LabLive.watch;
   LabLive.watch = (spec, fn) => { if (!spec || !spec.match || spec.types.length !== 1) return watch(spec, fn); LabLive.watch = watch; window.cvRead = fn; return () => {}; };
   window.cvShow = (ns) => cvPending.shift()({messages: ns.slice().reverse().map(cvMsg), next: '', can_receive: true});
   window.cvPanel = LabConversation.panel({lane_id: 'LANE-A', handle: 'alpha-1', state: 'running'}, {}); stage().appendChild(cvPanel.node); cvPanel.start();
   return 'ok';
 })()`)
	p.waitFor(`cvPending.length === 1`)
	p.read(`cvShow([1, 2, 3]), ''`)
	p.waitFor(`document.querySelectorAll('.conv-msg').length === 3 && !!window.cvRead`)
	gone := `cvShow([2, 3])`
	two := `document.querySelectorAll('.conv-msg').length === 2`
	p.read(`cvRead(), ''`)
	p.waitFor(`cvPending.length === 1`)
	p.keptFocusAcross(`.conv-msg[data-id="cv3"]`, gone, two)
	p.read(`cvRead(), ''`)
	p.waitFor(`cvPending.length === 1`)
	p.read(`cvShow([1, 2, 3]), ''`)
	p.waitFor(`document.querySelectorAll('.conv-msg').length === 3`)
	p.read(`cvRead(), ''`)
	p.waitFor(`cvPending.length === 1`)
	p.keptPressAcross(`.conv-msg[data-id="cv3"] .conv-body`, `cvShow([0, 2, 3])`, `!document.querySelector('.conv-msg[data-id="cv1"]') && !!document.querySelector('.conv-msg[data-id="cv0"]')`)
}

// The chosen sessions of the broadcast composer: a session that is no longer chosen leaves the rows after it where they are.
func TestBroadcastChosenRowKeepsFocusAndPressAcrossARemoval(t *testing.T) {
	p := openKeptPage(t)
	p.read(`(() => {
   window.bcIds = ['a', 'b', 'c'];
   LabAPI.broadcastPreview = () => new Promise(() => {});
   window.bc = LabBroadcast.composer({mode: 'panel', source: 'chosen', data: () => ({projects: [], machines: [], sessions: []}),
     chosen: {ids: () => bcIds.slice(), known: (id) => ({handle: id}), remove() {}, clear() {}}, onPreview() {}, onSent() {}, onCancel() {}, onClose() {}});
   const s = stage(); s.appendChild(bc.form); s.appendChild(bc.recipients);
   return 'ok';
 })()`)
	p.waitFor(`document.querySelectorAll('.bc-chosen-list li').length === 3`)
	gone := `bcIds = ['b', 'c']; bc.refresh(false)`
	two := `document.querySelectorAll('.bc-chosen-list li').length === 2`
	p.keptFocusAcross(`.bc-chosen-list li:last-child button`, gone, two)
	p.read(`bcIds = ['a', 'b', 'c']; bc.refresh(false), ''`)
	p.waitFor(`document.querySelectorAll('.bc-chosen-list li').length === 3`)
	p.keptPressAcross(`.bc-chosen-list li:last-child button`, `bcIds = ['z', 'b', 'c']; bc.refresh(false)`,
		`document.querySelectorAll('.bc-chosen-list li').length === 3 && [...document.querySelectorAll('.bc-chosen-list .handle')].map((n) => n.textContent).join() === 'z,b,c'`)
}

// The Items list of the radar: an item that goes leaves the rows after it where they are.
func TestRadarItemRowKeepsFocusAndPressAcrossARemoval(t *testing.T) {
	p := openKeptPage(t)
	p.read(`(() => {
   // The scope is fixed over the page, so the Sessions page loading under it never moves its rows.
   window.itScope = LabRadar.scope({label: 'Items focus'}); itScope.node.style.cssText = 'position:fixed;inset:0;z-index:1000;overflow:auto;background:#fff'; document.body.appendChild(itScope.node);
   window.itShow = (ids) => itScope.update(ids.map((id) => ({id, sector: 'alpha', label: id, title: 'Task ' + id, state: 'idle', r: 0.6, tone: 'idle', card: () => LabUtil.h('div', null, id)})),
     [{key: 'alpha', name: 'Alpha'}], 'Items');
   window.itRows = () => [...document.querySelectorAll('.radar-item')].map((n) => n.getAttribute('data-blip'));
   itShow(['one', 'two', 'three']);
   const panel = itScope.node.querySelector('.radar-panel'); if (panel.hidden) itScope.node.querySelector('.radar-panel-toggle').click();
   return 'ok';
 })()`)
	p.waitFor(`!itScope.node.querySelector('.radar-panel').hidden && itRows().length === 3`)
	p.read(`itScope.node.querySelector('.radar-items').open = true, ''`)
	// The rows follow the blips' places on the scope, which their IDs fix: the first row goes, and the last is the kept one.
	first, mid, last := p.read(`itRows()[0]`), p.read(`itRows()[1]`), p.read(`itRows()[2]`)
	all := `['one', 'two', 'three']`
	gone := `itShow([` + js(mid) + `, ` + js(last) + `])`
	two := `itRows().length === 2`
	p.keptFocusAcross(`.radar-item[data-blip=`+js(last)+`]`, gone, two)
	p.read(`itShow(` + all + `), ''`)
	p.waitFor(`itRows().length === 3`)
	// A row of another blip takes the place of the first, when its ID lists before the kept row: the first ID that does.
	swap := ""
	for i := 0; i < 40 && swap == ""; i++ {
		id := "swap" + strconv.Itoa(i)
		p.read(`itShow([` + js(id) + `, ` + js(mid) + `, ` + js(last) + `]), ''`)
		p.waitFor(`itRows().includes(` + js(id) + `) && itRows().length === 3`)
		if p.read(`String(itRows().indexOf(`+js(id)+`) < itRows().indexOf(`+js(last)+`))`) == "true" {
			swap = id
		}
	}
	if swap == "" {
		t.Fatal("no ID of a blip lists before " + last)
	}
	p.read(`itShow(` + all + `), ''`)
	p.waitFor(`itRows().length === 3 && itRows().includes(` + js(first) + `)`)
	p.keptPressAcross(`.radar-item[data-blip=`+js(last)+`]`, `itShow([`+js(swap)+`, `+js(mid)+`, `+js(last)+`])`,
		`!itRows().includes(`+js(first)+`) && itRows().includes(`+js(swap)+`)`)
	p.read(`itScope.stop(); itScope.node.remove(); 'ok'`)
}

// The rows of the Inbox: a conversation that is no longer in the inbox leaves the rows after it where they are.
func TestInboxRowKeepsFocusAndPressAcrossARemoval(t *testing.T) {
	p := openKeptPage(t)
	p.read(`(() => {
   const at = Date.now();
   window.ibMsg = (n) => ({id: 'm' + n, thread_id: 't' + n, created_at: at - n * 60000, updated_at: at - n * 60000, from: {kind: 'session', id: 'LANE-A', name: 'alpha-1'},
     to: {kind: 'owner', id: 'owner', name: 'owner'}, state: 'replied', kind: 'notice', body: 'text ' + n});
   window.ibPending = [];
   // The page behind asks for the inbox's count with a number; the view asks with its filter.
   const read = LabAPI.inbox;
   LabAPI.inbox = (query) => (query && typeof query === 'object' ? new Promise((resolve) => ibPending.push(resolve)) : read(query));
   LabAPI.projects = () => Promise.resolve({projects: []}); LabAPI.sessions = () => Promise.resolve({sessions: []});
   LabAPI.thread = () => new Promise(() => {});
   const watch = LabLive.watch;
   LabLive.watch = (spec, fn) => { if (!spec || spec.every !== 30000 || spec.types.length !== 1 || spec.types[0] !== 'message.') return watch(spec, fn); LabLive.watch = watch; window.ibLoad = fn; return () => {}; };
   window.ibShow = (ns) => ibPending.shift()({messages: ns.map(ibMsg), next: '', unread: 0, awaiting: 0});
   LabInbox.inboxView(stage(), {thread: 't3'}); // the row pressed below is the open one, so the press changes nothing it draws
   return 'ok';
 })()`)
	p.waitFor(`ibPending.length === 1 && !!window.ibLoad`)
	p.read(`ibShow([1, 2, 3]), ''`)
	p.waitFor(`document.querySelectorAll('.kept-stage .ib-row').length === 3`)
	gone := `ibShow([2, 3])`
	two := `document.querySelectorAll('.kept-stage .ib-row').length === 2`
	p.read(`ibLoad(), ''`)
	p.waitFor(`ibPending.length === 1`)
	p.keptFocusAcross(`.kept-stage .ib-row[data-thread="t3"]`, gone, two)
	p.read(`ibLoad(), ''`)
	p.waitFor(`ibPending.length === 1`)
	p.read(`ibShow([1, 2, 3]), ''`)
	p.waitFor(`document.querySelectorAll('.kept-stage .ib-row').length === 3`)
	p.read(`ibLoad(), ''`)
	p.waitFor(`ibPending.length === 1`)
	p.keptPressAcross(`.kept-stage .ib-row[data-thread="t3"] .ib-row-subject`, `ibShow([4, 2, 3])`, `document.querySelectorAll('.kept-stage .ib-row').length === 3 && !document.querySelector('.kept-stage .ib-list').textContent.includes('text 1')`)
}
