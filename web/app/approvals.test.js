'use strict';
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const A = require('./approvals.js');

const NOW = 1_800_000_000_000;
const M = 60_000;
const H = 60 * M;

function req(over) {
  return Object.assign({
    id: 'R1', kind: 'decision', state: 'at_owner', question: 'Ship it?', options: ['Yes', 'No', 'Later'],
    asker: { lane_id: 'L1', handle: 'worker-1', address: 'handle:worker-1', role: 'worker', provider: 'claude', machine: 'alpha' },
    project: 'example', project_id: 'P1', created_at: NOW - H, expires_at: NOW + 3 * H, updated_at: NOW - H, attachments: [],
  }, over);
}
function launch(over) {
  return Object.assign({
    id: 'LA', kind: 'launch', project_id: 'P1', project: 'example', requested_by_lane_id: 'C1', state: 'pending', created_at: NOW - 10 * M, expires_at: NOW + 2 * H,
    request: { provider: 'claude', machine_name: 'beta', issue_ref: 'EX-22', prompt: 'Build the thing.', stream: 'billing', lead: true },
  }, over);
}

// --- the pure logic ---

test('a request and a launch approval become entries of one queue', () => {
  const r = A.fromRequest(req({ item: 'EX-7' }));
  assert.strictEqual(r.source, 'request');
  assert.strictEqual(r.tab, 'owner');
  assert.strictEqual(r.item, 'EX-7');
  const l = A.fromApproval(launch(), { C1: { lane_id: 'C1', handle: 'example-coordinator-1', role: 'coordinator', provider: 'claude', machine_name: 'alpha' } });
  assert.strictEqual(l.kind, 'launch');
  assert.strictEqual(l.state, 'at_owner');
  assert.strictEqual(l.question, 'Launch a Claude Code worker on beta for EX-22');
  assert.strictEqual(l.detail, 'Build the thing.');
  assert.deepStrictEqual(l.options, ['Approve', 'Deny']);
  assert.strictEqual(l.asker.handle, 'example-coordinator-1');
  assert.strictEqual(l.item, 'EX-22');
  const unknown = A.fromApproval(launch(), null);
  assert.strictEqual(A.who(unknown.asker, unknown.project), 'coordinator:example', 'the coordinator by address when its session is not read');
  assert.strictEqual(A.launchQuestion({ kind: 'relaunch', request: { handle: 'worker-1', generation: 2 } }), 'Relaunch worker-1 as generation 3');
  assert.strictEqual(A.launchQuestion({ request: {} }), 'Launch a session');
});

test('a decided launch approval counts only within the last 7 days', () => {
  const list = A.entries([], [launch({ id: 'old', state: 'approved', decided_at: NOW - 8 * 24 * H }), launch({ id: 'new', state: 'denied', decided_at: NOW - H }), launch({ id: 'new' })], null, NOW);
  assert.deepStrictEqual(list.map((e) => e.id), ['new']);
  assert.strictEqual(list[0].tab, 'decided', 'the first copy of an approval read twice wins');
});

test('the tabs count, and each sorts: what waits by expiry soonest first, the decided the latest first', () => {
  const list = A.entries([
    req({ id: 'late', expires_at: NOW + 20 * H }), req({ id: 'soon', expires_at: NOW + 30 * M }), req({ id: 'mid', expires_at: NOW + 5 * H }),
    req({ id: 'coord', state: 'at_coordinator' }),
    req({ id: 'd1', state: 'answered', closed_at: NOW - 2 * H }), req({ id: 'd2', state: 'expired', closed_at: NOW - H }),
  ], [launch({ expires_at: NOW + 2 * H })], null, NOW);
  assert.deepStrictEqual(A.counts(list), { owner: 4, coordinator: 1, decided: 2 });
  assert.deepStrictEqual(A.queue(list, { tab: 'owner' }).map((e) => e.id), ['soon', 'LA', 'mid', 'late']);
  assert.deepStrictEqual(A.queue(list, { tab: 'decided' }).map((e) => e.id), ['d2', 'd1']);
  assert.deepStrictEqual(A.queue(list, { tab: 'coordinator' }).map((e) => e.id), ['coord']);
  assert.strictEqual(A.soonCount(list, NOW), 1);
});

test('the kind chips: Approvals holds the launch approvals, Decisions and Checks do not', () => {
  const list = A.entries([req({ id: 'd', kind: 'decision' }), req({ id: 'a', kind: 'approval' }), req({ id: 'c', kind: 'check' })], [launch()], null, NOW);
  const ids = (kind) => A.queue(list, { tab: 'owner', kind }).map((e) => e.id).sort();
  assert.deepStrictEqual(ids('all'), ['LA', 'a', 'c', 'd']);
  assert.deepStrictEqual(ids('approval'), ['LA', 'a']);
  assert.deepStrictEqual(ids('decision'), ['d']);
  assert.deepStrictEqual(ids('check'), ['c']);
  assert.deepStrictEqual(A.KINDS.map((k) => k[1]), ['All', 'Decisions', 'Approvals', 'Checks']);
  assert.deepStrictEqual(A.TABS.map((t) => t[1]), ['Waiting on you', 'On coordinators', 'Decided']);
  assert.deepStrictEqual(A.TABS.map((t) => t[2]), ['For you', 'Coordinators', 'Decided']);
});

test('the search reads the question, the asker, the project and the item', () => {
  const list = A.entries([req({ id: 'a', question: 'Merge the branch?' }), req({ id: 'b', question: 'Which window?', item: 'EX-9' })], [], null, NOW);
  assert.deepStrictEqual(A.queue(list, { search: 'merge' }).map((e) => e.id), ['a']);
  assert.deepStrictEqual(A.queue(list, { search: 'ex-9' }).map((e) => e.id), ['b']);
  assert.strictEqual(A.queue(list, { search: 'worker-1' }).length, 2);
});

test('the expiry: red under an hour, amber under six, calm after', () => {
  assert.deepStrictEqual(A.expiry(req({ expires_at: NOW + 38 * M }), NOW), { text: 'in 38m', tone: 'urgent' });
  assert.deepStrictEqual(A.expiry(req({ expires_at: NOW + 110 * M }), NOW), { text: 'in 1h 50m', tone: 'soon' });
  assert.deepStrictEqual(A.expiry(req({ expires_at: NOW + 5 * H }), NOW), { text: 'in 5h 0m', tone: 'soon' });
  assert.deepStrictEqual(A.expiry(req({ expires_at: NOW + 50 * H }), NOW), { text: 'in 2d', tone: 'calm' });
  assert.deepStrictEqual(A.expiry(req({ expires_at: NOW - 1 }), NOW), { text: 'now', tone: 'urgent' });
  assert.strictEqual(A.expiry(req({ state: 'answered' }), NOW), null);
});

test('the head says how many wait, and in red how many expire within the hour', () => {
  assert.deepStrictEqual(A.headline({ owner: 5 }, 1), { wait: '5 wait for you', urgent: '1 expires within the hour' });
  assert.deepStrictEqual(A.headline({ owner: 1 }, 2), { wait: '1 waits for you', urgent: '2 expire within the hour' });
  assert.deepStrictEqual(A.headline({ owner: 0 }, 0), { wait: 'Nothing waits for you', urgent: '' });
});

test('who asks, who escalated, and what the footer says goes to whom', () => {
  const e = A.fromRequest(req({ escalation: { by: { handle: 'example-coordinator-1', address: 'coordinator:example' }, note: 'Yours.' } }));
  assert.deepStrictEqual(A.escalation(e), { by: 'example-coordinator-1', note: 'Yours.' });
  assert.deepStrictEqual(A.escalation(A.fromRequest(req({ escalation: { by: 'system', reason_text: 'The coordinator ended.' } }))), { by: 'the console', note: 'The coordinator ended.' });
  assert.strictEqual(A.escalation(A.fromRequest(req())), null);
  assert.strictEqual(A.partyMeta(e.asker), 'worker · Claude Code · on alpha');
  assert.strictEqual(A.answerLine(e), 'Your choice and comment go to worker-1 in the request’s thread.');
  assert.match(A.answerLine(A.fromApproval(launch(), null)), /^Approve starts the launch and Deny cancels it; your comment goes to coordinator:example as the note\.$/);
  assert.strictEqual(A.coordinatorLine(A.fromRequest(req({ state: 'at_coordinator', coordinator: { handle: 'example-coordinator-1' } }))), 'Waiting on example-coordinator-1. You can answer in its place.');
});

test('the outcome, and the answer message as its asker receives it', () => {
  const e = A.fromRequest(req({ id: 'R9', state: 'answered', closed_at: NOW, answer: { option: '90 days', index: 1, comment: 'Keep it cheap.', by: 'owner', at: NOW } }));
  assert.deepStrictEqual(A.outcome(e), { title: 'Answered: 90 days', comment: 'Keep it cheap.', at: NOW, tone: 'ok' });
  assert.strictEqual(A.answerBody(e), '[answer R9] 90 days\nAnswered by the owner.\nComment: Keep it cheap.');
  const byCoord = A.fromRequest(req({ id: 'R8', state: 'answered', answer: { option: 'Yes', index: 0, by: { handle: 'c-1', address: 'coordinator:example' }, at: NOW } }));
  assert.strictEqual(A.answerBody(byCoord), '[answer R8] Yes\nAnswered by coordinator:example.');
  assert.strictEqual(A.outcome(byCoord).title, 'Answered: Yes (by c-1)');
  assert.strictEqual(A.outcome(A.fromRequest(req({ state: 'expired' }))).title, 'Expired without an answer');
  assert.strictEqual(A.outcome(A.fromRequest(req({ state: 'canceled', cancel_reason: 'asker_ended' }))).title, 'Canceled: the asker’s session ended');
  const denied = A.fromApproval(launch({ state: 'denied', decided_at: NOW, decided_by: 'owner', note: 'Not now.' }), null);
  assert.deepStrictEqual(A.outcome(denied), { title: 'Denied by owner', comment: 'Not now.', at: NOW, tone: 'dim' });
  assert.strictEqual(A.decidedText(denied), 'Denied');
  assert.strictEqual(A.decidedText(e), '90 days');
});

test('1 to 6 move focus to an option only outside a field, and no other key does', () => {
  assert.strictEqual(A.keyOption('1', 3, 'BUTTON'), 0);
  assert.strictEqual(A.keyOption('3', 3, 'DIV'), 2);
  assert.strictEqual(A.keyOption('4', 3, 'BUTTON'), -1, 'no fourth option');
  assert.strictEqual(A.keyOption('7', 9, 'BUTTON'), -1, 'at most six');
  assert.strictEqual(A.keyOption('6', 9, 'BUTTON'), 5);
  assert.strictEqual(A.keyOption('2', 3, 'TEXTAREA'), -1, 'a digit in the comment stays a digit');
  assert.strictEqual(A.keyOption('2', 3, 'INPUT'), -1);
  assert.strictEqual(A.keyOption('2', 3, 'DIV', true), -1);
  assert.strictEqual(A.keyOption('Enter', 3, 'BUTTON'), -1);
  assert.strictEqual(A.keyOption('0', 3, 'BUTTON'), -1);
});

test('the marks follow the role, and the address keeps the tab and the entry', () => {
  assert.strictEqual(A.markRole({ role: 'coordinator' }), 'coordinator');
  assert.strictEqual(A.markRole({ role: 'reviewer' }), 'reviewer');
  assert.strictEqual(A.markRole({ role: 'planner' }), 'planner');
  assert.strictEqual(A.markRole({ role: 'driven' }), 'driven');
  assert.strictEqual(A.markRole({}), 'worker');
  assert.strictEqual(A.address({ tab: 'owner', kind: 'all', id: 'R1', source: 'request' }), '#/approvals?request=R1');
  assert.strictEqual(A.address({ tab: 'decided', kind: 'check', id: 'LA', source: 'launch' }), '#/approvals?show=decided&kind=check&approval=LA');
  assert.strictEqual(A.address({ tab: 'owner' }), '#/approvals');
});

// --- the page, in a tiny DOM ---

function fakeDOM() {
  class Node {
    constructor() { this.childNodes = []; this.parentNode = null; }
    appendChild(c) { if (c.nodeType === 11) { c.childNodes.slice().forEach((k) => this.appendChild(k)); return c; } if (c.parentNode) c.parentNode.removeChild(c); c.parentNode = this; this.childNodes.push(c); return c; }
    removeChild(c) { this.childNodes = this.childNodes.filter((x) => x !== c); c.parentNode = null; return c; }
    get firstChild() { return this.childNodes[0] || null; }
    get lastChild() { return this.childNodes[this.childNodes.length - 1] || null; }
    get children() { return this.childNodes.filter((c) => c.nodeType === 1); }
    contains(n) { for (let x = n; x; x = x.parentNode) if (x === this) return true; return false; }
  }
  class Text extends Node {
    constructor(t) { super(); this.nodeType = 3; this.data = String(t); }
    get textContent() { return this.data; }
    set textContent(v) { this.data = String(v); }
    all() { return []; }
  }
  let doc;
  class El extends Node {
    constructor(tag) {
      super();
      this.nodeType = tag === '#fragment' ? 11 : 1; this.tagName = tag.toUpperCase(); this.attrs = {}; this.listeners = {}; this.className = ''; this.disabled = false; this.value = '';
      const props = {};
      this.style = { setProperty: (k, v) => { props[k] = v; }, getPropertyValue: (k) => props[k] || '', removeProperty: (k) => { delete props[k]; } };
      const el = this;
      this.classList = {
        add: (c) => { if (!el.classList.contains(c)) el.className = (el.className + ' ' + c).trim(); },
        remove: (c) => { el.className = el.className.split(/\s+/).filter((x) => x && x !== c).join(' '); },
        contains: (c) => el.className.split(/\s+/).includes(c),
        toggle: (c, on) => { if (on === undefined) on = !el.classList.contains(c); if (on) el.classList.add(c); else el.classList.remove(c); },
      };
    }
    setAttribute(k, v) { this.attrs[k] = String(v); if (k === 'class') this.className = String(v); }
    getAttribute(k) { return k === 'class' ? this.className : (k in this.attrs ? this.attrs[k] : null); }
    removeAttribute(k) { delete this.attrs[k]; }
    addEventListener(t, fn) { (this.listeners[t] = this.listeners[t] || []).push(fn); }
    fire(t, extra) {
      const ev = Object.assign({ target: this, type: t, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; } }, extra);
      for (let x = this; x; x = x.parentNode) (x.listeners && x.listeners[t] || []).forEach((fn) => fn(ev));
      return ev;
    }
    click() { return this.disabled ? null : this.fire('click'); }
    get textContent() { return this.childNodes.map((c) => c.textContent).join(''); }
    set textContent(v) { this.childNodes = []; if (v !== '') this.appendChild(new Text(v)); }
    all(pred, out = []) { this.children.forEach((c) => { if (pred(c)) out.push(c); c.all(pred, out); }); return out; }
    byClass(c) { return this.all((e) => e.classList.contains(c)); }
    byTag(t) { return this.all((e) => e.tagName === t.toUpperCase()); }
    insertBefore(n, ref) { if (n.parentNode) n.parentNode.removeChild(n); n.parentNode = this; const i = ref ? this.childNodes.indexOf(ref) : -1; if (i < 0) this.childNodes.push(n); else this.childNodes.splice(i, 0, n); return n; }
    querySelectorAll(sel) { const m = /^\[([a-z-]+)\]$/.exec(sel); return m ? this.all((e) => m[1] in e.attrs) : []; }
    querySelector() { return null; }
    focus() { doc.activeElement = this; }
    remove() { if (this.parentNode) this.parentNode.removeChild(this); }
  }
  const body = new El('body');
  doc = {
    body, createElement: (t) => new El(t), createTextNode: (t) => new Text(t), createDocumentFragment: () => new El('#fragment'),
    createElementNS: (ns, t) => new El(t), activeElement: null,
    getElementById(id) { return body.all((e) => e.attrs.id === id)[0] || null; },
  };
  return doc;
}

const tick = async () => { for (let i = 0; i < 6; i++) await new Promise((r) => setImmediate(r)); };

// load runs the UI's own files in a context with the tiny DOM; wide says whether the screen is a desk's.
function load(data, opts) {
  opts = opts || {};
  const document = fakeDOM();
  const timers = [];
  const ctx = vm.createContext({ document, console, URL, Date, JSON, Object, Array, Promise, String, Number, Math, Infinity, setTimeout, clearTimeout,
    setInterval: (fn, millis) => { timers.push({ fn, millis, on: true }); return timers.length - 1; }, clearInterval: (i) => { if (timers[i]) timers[i].on = false; } });
  ctx.window = ctx;
  const wide = opts.wide !== false;
  ctx.matchMedia = (q) => ({ matches: /min-width: 1024px/.test(q) ? wide : /max-width: 720px/.test(q) ? !wide : false, addEventListener() {}, removeEventListener() {} });
  ctx.addresses = [];
  ctx.history = { state: null, replaceState: (s, t, href) => { ctx.addresses.push(href); } };
  ctx.location = { hash: '', replace: (href) => { ctx.replaced = href; } };
  ctx.scrollX = 0; ctx.scrollY = 0; ctx.scrollTo = () => {};
  const run = (f) => vm.runInContext(fs.readFileSync(path.join(__dirname, f), 'utf8'), ctx, { filename: f });
  for (const f of ['util.js', 'ui.js', 'launch.js', 'markdown.js', 'files.js', 'requests.js', 'task-conversation.js']) run(f);
  const calls = [];
  ctx.LabUI.toast = () => {};
  ctx.LabAPI = {
    // The server's reads: open is the two open states, closed the others (since closed_since), oldest first, in pages that follow next.
    requests: (p) => {
      calls.push(['requests', p]);
      if (data.requestsFail && data.requestsFail(p)) return Promise.reject(new Error('the console is down'));
      const isOpen = (r) => r.state === 'at_owner' || r.state === 'at_coordinator';
      let list = (data.requests || []).filter((r) => (p.state === 'closed' ? !isOpen(r) && (!p.closed_since || r.closed_at >= p.closed_since) : isOpen(r)));
      const size = data.pageSize || p.limit || 100;
      const from = p.cursor ? Number(p.cursor) : 0;
      const next = from + size < list.length ? String(from + size) : undefined;
      list = list.slice(from, from + size);
      return Promise.resolve({ requests: list, at_owner: (data.requests || []).filter((r) => r.state === 'at_owner').length, next });
    },
    request: (id) => { calls.push(['request', id]); const r = (data.more || []).find((x) => x.id === id && x.source !== 'approval'); return r ? Promise.resolve({ request: r }) : Promise.reject({ status: 404 }); },
    approval: (id) => { calls.push(['approval', id]); const a = (data.moreApprovals || []).find((x) => x.id === id); return a ? Promise.resolve({ approval: a }) : Promise.reject({ status: 404 }); },
    approvals: (q) => {
      q = typeof q === 'object' ? q : { state: q };
      calls.push(['approvals', q]);
      if (data.approvalsFail) return Promise.reject(new Error('approvals are down'));
      let list = (data.approvals || []).filter((a) => !q.state || a.state === q.state);
      if (q.closed_since) list = list.filter((a) => a.state !== 'pending' && (a.decided_at || a.expires_at) >= q.closed_since);
      if (q.order === 'desc') list = list.slice().sort((a, b) => b.created_at - a.created_at);
      return Promise.resolve({ approvals: list.slice(0, q.limit || 100) });
    },
    sessions: () => Promise.resolve({ sessions: data.sessions || [] }),
    answerRequest: (...a) => { calls.push(['answer', ...a]); return opts.answer ? opts.answer(...a) : Promise.resolve({ request: Object.assign({}, data.requests.find((r) => r.id === a[0]), { state: 'answered', closed_at: NOW, answer: { option: a[1], index: 1, comment: a[2], by: 'owner', at: NOW } }) }); },
    decideApproval: (...a) => { calls.push(['decide', ...a]); return Promise.resolve({ approval: { id: a[0], state: a[1] ? 'approved' : 'denied' } }); },
  };
  ctx.LabSessions = { context: () => Promise.resolve({ machines: [], projects: [], projectsById: { P1: { id: 'P1', slug: 'example' } } }) };
  ctx.LabLive = { watch: (o, fn) => { ctx.watched = o; ctx.reload = fn; return () => {}; } };
  run('approvals.js');
  return { document, ctx, calls, timers, A: ctx.LabApprovals };
}

function open(h, query) {
  const host = h.document.createElement('main');
  h.document.body.appendChild(host);
  h.stop = h.A.page(host, query || {});
  return host;
}

const rows = (host) => host.byClass('apv-row').map((r) => r.byClass('apv-row-q')[0].textContent);
const pane = (host) => host.byClass('apv-split-pane')[0];
const question = (host) => { const q = pane(host).byClass('apv-question')[0]; return q ? q.textContent : ''; };

const world = () => ({
  requests: [
    req({ id: 'late', question: 'Which window?', expires_at: NOW + 20 * H, attachments: [{ id: 'F1', filename: 'a.png', media_type: 'image/png', size_bytes: 10, url: '/v1/attachments/F1' }] }),
    req({ id: 'soon', question: 'Does the banner match?', kind: 'check', expires_at: Date.now() + 30 * M, item: 'EX-9',
      escalation: { by: { handle: 'example-coordinator-1', address: 'coordinator:example' }, note: 'A design choice: yours.' } }),
    req({ id: 'coord', question: 'Keep 16?', state: 'at_coordinator', coordinator: { handle: 'example-coordinator-1' } }),
    req({ id: 'done', question: 'Retention?', state: 'answered', closed_at: Date.now() - H, answer: { option: '90 days', index: 1, comment: 'Cheap.', by: 'owner', at: Date.now() - H } }),
  ],
  approvals: [launch({ expires_at: Date.now() + 2 * H, created_at: Date.now() - M })],
  sessions: [{ lane_id: 'C1', handle: 'example-coordinator-1', role: 'coordinator', provider: 'claude', machine_name: 'alpha' }],
});

test('the desk page: the queue by expiry beside the first decision, the head, the tabs and their counts', async () => {
  const h = load(world());
  const host = open(h);
  await tick();
  assert.deepStrictEqual(rows(host), ['Does the banner match?', 'Launch a Claude Code worker on beta for EX-22', 'Which window?']);
  assert.strictEqual(host.byClass('apv-lede')[0].textContent, '3 wait for you · 1 expires within the hour');
  assert.deepStrictEqual(host.byClass('apv-seg-btn').map((b) => b.textContent), ['Waiting on you3', 'On coordinators1', 'Decided1']);
  assert.strictEqual(question(host), 'Does the banner match?', 'the soonest is open');
  assert.strictEqual(host.byClass('apv-row')[0].classList.contains('active'), true);
  assert.strictEqual(host.byClass('apv-row')[0].getAttribute('href'), '#/approvals/soon');
  const p = pane(host);
  assert.match(p.byClass('apv-escalation')[0].textContent, /Escalated by example-coordinator-1A design choice: yours\./);
  assert.strictEqual(p.byClass('apv-item-id')[0].textContent, 'EX-9');
  assert.strictEqual(p.byClass('task-chip')[0].getAttribute('href'), '#/projects/P1/work?item=EX-9');
  assert.strictEqual(p.byClass('apv-expiry-urgent').length, 1);
  const options = p.byClass('apv-option');
  assert.deepStrictEqual(options.map((b) => b.textContent), ['1Yes', '2No', '3Later']);
  assert.strictEqual(new Set(options.map((b) => b.className)).size, 1, 'all of one weight');
  assert.strictEqual(p.byClass('apv-answer-note')[0].textContent, 'Your choice and comment go to worker-1 in the request’s thread.');
  assert.deepStrictEqual(Array.from(h.ctx.watched.types), ['request.', 'approval.', 'project.', 'launch.']);
  const asked = h.calls.filter((c) => c[0] === 'requests').map((c) => c[1]);
  const openRead = asked.find((p) => p.state === 'open'), closed = asked.find((p) => p.state === 'closed');
  assert.ok(openRead && !openRead.closed_since, 'the open ones are read alone, so no history can push one off the page');
  assert.ok(closed.closed_since > Date.now() - 7 * 24 * H - 5000, 'the decided of the last 7 days are read apart, for their tab');
  const settled = h.calls.find((c) => c[0] === 'approvals' && c[1].closed_since)[1];
  assert.strictEqual(settled.order, 'desc', 'the latest decided launch approvals come first');
});

test('a row opens in the pane on a desk, and the address follows without drawing the page again', async () => {
  const h = load(world());
  const host = open(h);
  await tick();
  const row = host.byClass('apv-row')[2];
  const ev = row.click();
  assert.strictEqual(ev.defaultPrevented, true);
  assert.strictEqual(question(host), 'Which window?');
  assert.strictEqual(h.ctx.addresses.pop(), '#/approvals?request=late');
  assert.strictEqual(pane(host).byClass('attachments').length, 1, 'its files, in today\'s view until the viewer lands');
});

test('the kind chips narrow the queue and Approvals keeps the launch', async () => {
  const h = load(world());
  const host = open(h);
  await tick();
  const press = (label) => host.byClass('apv-chip').find((c) => c.textContent === label).click();
  press('Approvals');
  assert.deepStrictEqual(rows(host), ['Launch a Claude Code worker on beta for EX-22']);
  press('Checks');
  assert.deepStrictEqual(rows(host), ['Does the banner match?']);
  press('Decisions');
  assert.deepStrictEqual(rows(host), ['Which window?']);
});

test('a launch approval is a decision: its facts, its prompt, Approve and Deny of one weight', async () => {
  const h = load(world());
  const host = open(h, { approval: 'LA' });
  await tick();
  const p = pane(host);
  assert.strictEqual(question(host), 'Launch a Claude Code worker on beta for EX-22');
  assert.match(p.textContent, /Asked by example-coordinator-1/);
  assert.match(p.byClass('apv-prompt')[0].textContent, /Build the thing\./);
  const dt = p.byTag('dt').find((d) => d.textContent === 'Stream');
  assert.strictEqual(dt.nextSibling ? dt.nextSibling.textContent : p.byTag('dd')[p.byTag('dt').indexOf(dt)].textContent, 'billing (a lead of the stream)');
  const options = p.byClass('apv-option');
  assert.deepStrictEqual(options.map((b) => b.textContent), ['1Approve', '2Deny']);
  const box = p.byClass('apv-comment')[0];
  box.value = ' go ';
  box.fire('input');
  options[0].click();
  await tick();
  assert.deepStrictEqual(h.calls.filter((c) => c[0] === 'decide'), [['decide', 'LA', true, 'go']]);
  assert.match(pane(host).byClass('apv-outcome-title')[0].textContent, /^Approved/);
});

test('one click answers at once, and the pane turns into the outcome with what the asker received', async () => {
  const h = load(world());
  const host = open(h);
  await tick();
  const p = pane(host);
  const box = p.byClass('apv-comment')[0];
  box.value = '  looks right  ';
  box.fire('input');
  p.byClass('apv-option')[1].click();
  await tick();
  assert.deepStrictEqual(h.calls.filter((c) => c[0] === 'answer'), [['answer', 'soon', 'No', 'looks right']]);
  const after = pane(host);
  assert.strictEqual(after.byClass('apv-option').length, 0);
  assert.strictEqual(after.byClass('apv-outcome-title')[0].textContent, 'Answered: No');
  assert.strictEqual(after.byClass('apv-sent-body')[0].textContent, '[answer soon] No\nAnswered by the owner.\nComment: looks right');
  assert.strictEqual(question(host), 'Does the banner match?', 'the answered one stays open');
});

test('a refusal shows in the footer; a closed request keeps its options off', async () => {
  const err = { code: 'request_closed', message: 'This request was answered by coordinator:example: Yes.' };
  const h = load(world(), { answer: () => Promise.reject(err) });
  const host = open(h);
  await tick();
  pane(host).byClass('apv-option')[0].click();
  await tick();
  const p = pane(host);
  assert.ok(p.byClass('error').some((e) => !e.classList.contains('hidden') && e.textContent === err.message));
  assert.ok(p.byClass('apv-option').every((b) => b.disabled));
});

test('a comment over 2000 bytes is refused in the browser, and nothing is sent', async () => {
  const h = load(world());
  const host = open(h);
  await tick();
  const p = pane(host);
  const box = p.byClass('apv-comment')[0];
  box.value = 'x'.repeat(2001);
  box.fire('input');
  p.byClass('apv-option')[0].click();
  await tick();
  assert.strictEqual(h.calls.filter((c) => c[0] === 'answer').length, 0);
  assert.ok(p.byClass('error').some((e) => !e.classList.contains('hidden') && /2001 bytes/.test(e.textContent)));
});

test('keys 1 to 6 move focus to an option in the decision, never answer, and stay digits in the comment', async () => {
  const h = load(world());
  const host = open(h);
  await tick();
  const p = pane(host);
  const options = p.byClass('apv-option');
  const ev = options[0].fire('keydown', { key: '3' });
  assert.strictEqual(ev.defaultPrevented, true);
  assert.strictEqual(h.document.activeElement, options[2]);
  const typed = p.byClass('apv-comment')[0].fire('keydown', { key: '2' });
  assert.strictEqual(typed.defaultPrevented, false);
  assert.strictEqual(h.document.activeElement, options[2]);
  options[2].fire('keydown', { key: '9' });
  assert.strictEqual(h.document.activeElement, options[2]);
  p.byClass('apv-question')[0].fire('keydown', { key: '1' });
  assert.strictEqual(h.document.activeElement, options[0], 'anywhere in the decision');
  host.byClass('apv-row')[1].fire('keydown', { key: '2' });
  assert.strictEqual(h.document.activeElement, options[0], 'not from the queue');
  assert.strictEqual(h.calls.filter((c) => c[0] === 'answer').length, 0, 'no key answers');
});

test('?request= of a request at a coordinator opens its tab, with the line over the same options', async () => {
  const h = load(world());
  const host = open(h, { request: 'coord' });
  await tick();
  assert.strictEqual(host.byClass('apv-seg-btn').find((b) => b.classList.contains('on')).getAttribute('data-tab'), 'coordinator');
  const p = pane(host);
  assert.strictEqual(question(host), 'Keep 16?');
  assert.strictEqual(p.byClass('apv-answer-line')[0].textContent, 'Waiting on example-coordinator-1. You can answer in its place.');
  assert.deepStrictEqual(p.byClass('apv-option').map((b) => b.textContent), ['1Yes', '2No', '3Later']);
});

test('Decided lists the latest first, with the outcome and the message the asker received', async () => {
  const h = load(world());
  const host = open(h);
  await tick();
  host.byClass('apv-seg-btn').find((b) => b.getAttribute('data-tab') === 'decided').click();
  assert.deepStrictEqual(rows(host), ['Retention?']);
  assert.strictEqual(host.byClass('apv-decided')[0].textContent, '90 days');
  assert.strictEqual(pane(host).byClass('apv-sent-body')[0].textContent, '[answer done] 90 days\nAnswered by the owner.\nComment: Cheap.');
  assert.strictEqual(h.ctx.addresses.pop(), '#/approvals?show=decided');
});

test('?request= of a request decided long ago is read on its own; an unknown one says so', async () => {
  const data = world();
  data.more = [req({ id: 'ancient', question: 'Old one?', state: 'expired', closed_at: NOW - 30 * 24 * H })];
  const h = load(data);
  const host = open(h, { request: 'ancient' });
  await tick();
  assert.strictEqual(question(host), 'Old one?');
  const h2 = load(world());
  const host2 = open(h2, { request: 'nope' });
  await tick();
  assert.match(pane(host2).textContent, /Not found\. It may already have been answered/);
});

test('on a phone the queue is the page, and an address that names an entry opens its own page', async () => {
  const h = load(world(), { wide: false });
  const host = open(h);
  await tick();
  assert.strictEqual(rows(host).length, 3);
  assert.strictEqual(pane(host).byClass('apv-decision').length, 0, 'no pane beside the queue');
  assert.deepStrictEqual(host.byClass('apv-seg-btn').map((b) => b.firstChild.textContent), ['For you', 'Coordinators', 'Decided']);
  const ev = host.byClass('apv-row')[0].click();
  assert.strictEqual(ev.defaultPrevented, false, 'the row is a link to the decision\'s page');
  const h2 = load(world(), { wide: false });
  open(h2, { request: 'soon' });
  assert.strictEqual(h2.ctx.replaced, '#/approvals/soon');
});

test('the decision\'s own page on a phone, and on a desk it opens in the page', async () => {
  const h = load(world(), { wide: false });
  const host = h.document.createElement('main');
  h.A.decisionView(host, { id: 'soon' });
  await tick();
  assert.strictEqual(host.byClass('apv-decision')[0].classList.contains('page'), true);
  assert.strictEqual(host.byClass('apv-question')[0].textContent, 'Does the banner match?');
  assert.strictEqual(host.byClass('apv-option').length, 3);
  const d = load(world());
  d.A.decisionView(d.document.createElement('main'), { id: 'soon' });
  assert.strictEqual(d.ctx.replaced, '#/approvals?request=soon');
});

test('hostile text in a request stays text', async () => {
  const data = world();
  data.requests = [req({ id: 'x', question: '<img src=x onerror=alert(1)>', options: ['<b>Yes</b>'], detail: '<script>alert(1)</script> [x](javascript:alert(1))',
    escalation: { by: { handle: '<i>c</i>' }, note: '<svg onload=alert(1)>' } })];
  data.approvals = [];
  const h = load(data);
  const host = open(h);
  await tick();
  assert.strictEqual(host.byTag('img').length + host.byTag('script').length + host.byTag('b').length + host.byTag('i').length, 0);
  assert.ok(host.byTag('a').every((a) => !/javascript/i.test(a.getAttribute('href') || '')));
  assert.strictEqual(question(host), '<img src=x onerror=alert(1)>');
  assert.strictEqual(pane(host).byClass('apv-option-label')[0].textContent, '<b>Yes</b>');
});

test('the page builds no markup from a string and listens to no message event', () => {
  const src = fs.readFileSync(path.join(__dirname, 'approvals.js'), 'utf8').replace(/\/\/.*$/gm, '');
  assert.ok(!/innerHTML|outerHTML|insertAdjacentHTML|document\.write/.test(src));
  assert.ok(!/addEventListener\(\s*['"]message['"]/.test(src) && !/\bonmessage\b/.test(src));
});

test('a launch approval shows what the owner approves: machine, provider, model, role and lane, repository, permission mode, stream', async () => {
  const data = world();
  data.requests = [];
  data.approvals = [
    launch({ id: 'L1', request: { provider: 'codex', machine_name: 'beta', model: 'gpt-5.5', effort: 'high', repository: 'example/repo', branch: 'fix/keys', permission_mode: 'acceptEdits', stream: 'billing', issue_ref: 'EX-1' } }),
    launch({ id: 'L2', expires_at: Date.now() + 3 * H, request: { provider: 'claude', machine_name: 'alpha', role: 'reviewer', for_lane: 'worker-1', inherited_stream: 'web' } }),
  ];
  const h = load(data);
  const host = open(h, { approval: 'L1' });
  await tick();
  const facts = () => { const p = pane(host); const dt = p.byTag('dt'), dd = p.byTag('dd'); return Object.fromEntries(dt.map((d, i) => [d.textContent, dd[i].textContent])); };
  assert.deepStrictEqual(Object.assign({}, facts()), { Machine: 'beta', Provider: 'Codex', Model: 'gpt-5.5, high effort', Repository: 'example/repo', Branch: 'fix/keys', 'Permission mode': 'acceptEdits', Stream: 'billing' });
  host.byClass('apv-row').find((r) => r.getAttribute('data-request') === 'L2').click();
  assert.deepStrictEqual(Object.assign({}, facts()), { Machine: 'alpha', Provider: 'Claude Code', Role: 'reviewer, to serve worker-1', Stream: 'web (inherited from the session it serves)' });
});

// --- what the page reads: all of what waits, the latest of what was decided, and an entry the address names ---

test('a console with more open requests than a page lists every one, and the count is the badge\'s', async () => {
  const data = world();
  data.requests = [];
  for (let i = 0; i < 7; i++) data.requests.push(req({ id: 'open' + i, question: 'Question ' + i + '?', expires_at: NOW + (i + 1) * H }));
  for (let i = 0; i < 40; i++) data.requests.push(req({ id: 'closed' + i, state: 'answered', question: 'Closed ' + i, created_at: NOW - 40 * H + i, closed_at: Date.now() - H - i }));
  data.requests.push(req({ id: 'last', question: 'Created after every closed one', created_at: NOW + H, expires_at: NOW + 30 * H }));
  data.pageSize = 3;
  const h = load(data);
  const host = open(h);
  await tick();
  assert.strictEqual(rows(host).filter((q) => /^(Question|Created after)/.test(q)).length + rows(host).filter((q) => /Launch a/.test(q)).length, 9, 'every open request and the launch approval');
  const seg = host.byClass('apv-seg-btn').map((b) => b.textContent);
  assert.strictEqual(seg[0], 'Waiting on you9', 'the requests at the owner and the pending approval: what the badge adds');
  assert.strictEqual(seg[2], 'Decided40', 'every closed request of the week, though it takes many pages');
  const openReads = h.calls.filter((c) => c[0] === 'requests' && c[1].state === 'open');
  assert.strictEqual(openReads.length, 3, 'the open requests are read to the last page');
  assert.strictEqual(openReads[0][1].closed_since, undefined, 'and apart from the history');
  assert.strictEqual(host.byClass('apv-lede')[0].textContent, '9 wait for you');
});

test('a read that fails says so and never stands for an empty queue', async () => {
  const data = world();
  data.requestsFail = (p) => p.state === 'open';
  const h = load(data);
  const host = open(h);
  await tick();
  assert.match(host.byClass('error')[0].textContent, /the console is down/);
  host.byClass('apv-seg-btn').find((b) => b.getAttribute('data-tab') === 'coordinator').click();
  assert.match(host.byClass('apv-clear')[0].textContent, /could not be read in full/);
  const d = world();
  d.approvalsFail = true;
  const h2 = load(d);
  const host2 = open(h2);
  await tick();
  assert.match(host2.byClass('error')[0].textContent, /approvals are down/, 'the history of launches failing is shown, not swallowed');
});

test('Decided shows the latest launch approval on a busy console, read newest first', async () => {
  const data = world();
  data.requests = [];
  data.approvals = [];
  for (let i = 0; i < 150; i++) data.approvals.push(launch({ id: 'H' + i, state: 'approved', created_at: NOW - 100 * H + i, decided_at: Date.now() - 3 * H - i, expires_at: NOW + H }));
  data.approvals.push(launch({ id: 'TODAY', state: 'denied', created_at: NOW - 5 * M, decided_at: Date.now() - M, expires_at: NOW + H }));
  const h = load(data);
  const host = open(h, { show: 'decided' });
  await tick();
  assert.strictEqual(host.byClass('apv-seg-btn')[2].textContent, 'Decided151', 'none is left out by a page of the oldest');
  assert.strictEqual(host.byClass('apv-row')[0].getAttribute('href'), '#/approvals/TODAY', 'the latest decision is the first row');
  const read = h.calls.find((c) => c[0] === 'approvals' && c[1].closed_since)[1];
  assert.strictEqual(read.order, 'desc');
  assert.ok(read.limit >= 1000, 'the whole window, not the default page');
});

test('a deep link to a launch approval decided long ago reads it from the approval route', async () => {
  const data = world();
  data.moreApprovals = [launch({ id: 'OLDLAUNCH', state: 'approved', decided_at: NOW - 40 * 24 * H, created_at: NOW - 41 * 24 * H })];
  const h = load(data);
  const host = open(h, { approval: 'OLDLAUNCH' });
  await tick();
  assert.strictEqual(question(host), 'Launch a Claude Code worker on beta for EX-22');
  assert.deepStrictEqual(h.calls.filter((c) => c[0] === 'approval').map((c) => c[1]), ['OLDLAUNCH']);
  assert.strictEqual(h.calls.filter((c) => c[0] === 'request').length, 0, 'an address that says approval does not ask the request route first');
  assert.strictEqual(host.byClass('apv-seg-btn').find((b) => b.classList.contains('on')).getAttribute('data-tab'), 'decided');
  await h.ctx.reload();
  await tick();
  assert.strictEqual(h.calls.filter((c) => c[0] === 'approval').length, 1, 'read once, and kept across the live reads');
  assert.strictEqual(question(host), 'Launch a Claude Code worker on beta for EX-22');

  // On a phone the address is only the id: the request route says no and the approval route has it.
  const p = load(data, { wide: false });
  const page = p.document.createElement('main');
  p.A.decisionView(page, { id: 'OLDLAUNCH' });
  await tick();
  assert.strictEqual(page.byClass('apv-question')[0].textContent, 'Launch a Claude Code worker on beta for EX-22');
  assert.deepStrictEqual(p.calls.filter((c) => c[0] === 'request').map((c) => c[1]), ['OLDLAUNCH']);
  assert.deepStrictEqual(p.calls.filter((c) => c[0] === 'approval').map((c) => c[1]), ['OLDLAUNCH']);
});

test('an unknown or answered-and-gone decision on a phone says Not found, and never stays on Loading', async () => {
  const h = load(world(), { wide: false });
  const page = h.document.createElement('main');
  h.A.decisionView(page, { id: 'nope' });
  assert.match(page.textContent, /Loading/);
  await tick();
  assert.doesNotMatch(page.textContent, /Loading/);
  assert.match(page.textContent, /Not found\. It may already have been answered/);
  assert.strictEqual(page.byClass('apv-decision').length, 0);

  // A read that broke is an error, not "not found".
  const d = world();
  d.requestsFail = () => true;
  const h2 = load(d, { wide: false });
  const page2 = h2.document.createElement('main');
  h2.A.decisionView(page2, { id: 'soon' });
  await tick();
  assert.match(page2.byClass('error')[0].textContent, /the console is down/);
  assert.doesNotMatch(page2.textContent, /Loading/);

  // A desk with nothing in its queue says so at once.
  const e = world();
  e.requests = []; e.approvals = [];
  const h3 = load(e);
  const host = open(h3);
  await tick();
  assert.match(pane(host).textContent, /Nothing to decide here/);
});

test('the expiry labels move every minute on a phone and on a desk, though the data did not change', async () => {
  let clock = NOW;
  const data = world();
  data.requests = [req({ id: 'x', question: 'Soon?', expires_at: NOW + 2 * H + 30 * M })];
  data.approvals = [];
  const h = load(data, { wide: false });
  h.ctx.Date = class extends Date { static now() { return clock; } };
  const page = h.document.createElement('main');
  h.A.decisionView(page, { id: 'x' });
  await tick();
  const label = () => page.byClass('apv-expiry')[0].textContent;
  assert.strictEqual(label(), 'in 2h 30m');
  const timer = h.timers.find((t) => t.on && t.millis === 60000);
  assert.ok(timer, 'a timer of one minute');
  clock += 90 * M;
  timer.fn();
  assert.strictEqual(label(), 'in 1h 0m');
  assert.strictEqual(page.byClass('apv-question').length, 1, 'the decision was not drawn again');

  const d = load(data);
  d.ctx.Date = class extends Date { static now() { return clock - 90 * M; } };
  const host = open(d);
  await tick();
  const rowLabel = () => host.byClass('apv-row')[0].byClass('apv-expiry')[0].textContent;
  assert.strictEqual(rowLabel(), 'in 2h 30m');
  assert.strictEqual(pane(host).byClass('apv-expiry')[0].textContent, 'in 2h 30m');
  d.ctx.Date = class extends Date { static now() { return clock; } };
  d.timers.find((t) => t.on && t.millis === 60000).fn();
  assert.strictEqual(rowLabel(), 'in 1h 0m');
  assert.strictEqual(pane(host).byClass('apv-expiry')[0].textContent, 'in 1h 0m');
  d.stop();
  assert.strictEqual(d.timers.filter((t) => t.on).length, 0, 'leaving the page stops its timer');
});
