'use strict';
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const R = require('./requests.js');

const NOW = 1_800_000_000_000;
const H = 3600_000;

function req(over) {
  return Object.assign({
    id: 'R1', thread_id: 'R1', kind: 'decision', state: 'at_owner', question: 'Ship it?', options: ['Yes', 'No', 'Later'],
    asker: { lane_id: 'L1', handle: 'worker-1', address: 'handle:worker-1', role: 'worker', provider: 'claude', machine: 'alpha' },
    project: 'ropeshift', project_id: 'P1', created_at: NOW - H, expires_at: NOW + 3 * H + 5 * 60000, updated_at: NOW - H, attachments: [],
  }, over);
}

// --- the pure logic ---

test('the filters keep a kind, and the launch approvals show under All and Approvals only', () => {
  const list = [req({ id: 'a', kind: 'decision' }), req({ id: 'b', kind: 'approval' }), req({ id: 'c', kind: 'check' })];
  assert.deepStrictEqual(R.filterRequests(list, 'all').map((r) => r.id), ['a', 'b', 'c']);
  assert.deepStrictEqual(R.filterRequests(list, 'decision').map((r) => r.id), ['a']);
  assert.deepStrictEqual(R.filterRequests(list, 'approval').map((r) => r.id), ['b']);
  assert.deepStrictEqual(R.filterRequests(list, 'check').map((r) => r.id), ['c']);
  const launches = [{ id: 'x' }];
  assert.strictEqual(R.filterLaunchApprovals(launches, 'all').length, 1);
  assert.strictEqual(R.filterLaunchApprovals(launches, 'approval').length, 1);
  assert.strictEqual(R.filterLaunchApprovals(launches, 'decision').length, 0);
  assert.strictEqual(R.filterLaunchApprovals(launches, 'check').length, 0);
  assert.deepStrictEqual(R.FILTERS.map((f) => f[1]), ['All', 'Decisions', 'Approvals', 'Checks']);
});

test('the groups: owner and coordinator oldest first, decided with the latest first', () => {
  const list = [
    req({ id: 'o2', created_at: 200 }), req({ id: 'o1', created_at: 100 }),
    req({ id: 'c2', state: 'at_coordinator', created_at: 20 }), req({ id: 'c1', state: 'at_coordinator', created_at: 10 }),
    req({ id: 'd1', state: 'answered', closed_at: 50 }), req({ id: 'd2', state: 'expired', closed_at: 70 }), req({ id: 'd3', state: 'canceled', closed_at: 60 }),
  ];
  const g = R.groups(list, 'all');
  assert.deepStrictEqual(g.atOwner.map((r) => r.id), ['o1', 'o2']);
  assert.deepStrictEqual(g.atCoordinator.map((r) => r.id), ['c1', 'c2']);
  assert.deepStrictEqual(g.decided.map((r) => r.id), ['d2', 'd3', 'd1']);
  assert.deepStrictEqual(R.groups(list.concat([req({ id: 'k', kind: 'check', created_at: 1 })]), 'check').atOwner.map((r) => r.id), ['k']);
  assert.strictEqual(R.sectionOf(list[0]), 'owner');
  assert.strictEqual(R.sectionOf(list[2]), 'coordinator');
  assert.strictEqual(R.sectionOf(list[4]), 'decided');
});

test('the badge is the pending approvals plus the requests at the owner', () => {
  assert.strictEqual(R.badgeCount(2, 3), 5);
  assert.strictEqual(R.badgeCount(0, 0), 0);
  assert.strictEqual(R.badgeCount(undefined, 4), 4);
  assert.strictEqual(R.badgeCount(3, null), 3);
  assert.strictEqual(R.badgeCount('x', -1), 0);
});

test('"Show decided" asks for the last 7 days', () => {
  assert.strictEqual(R.closedSince(NOW), NOW - 7 * 86400000);
});

test('the detail is cut after 12 lines', () => {
  const lines = Array.from({ length: 30 }, (_, i) => 'line ' + (i + 1));
  const cut = R.truncateDetail(lines.join('\n'), 12);
  assert.strictEqual(cut.cut, true);
  assert.strictEqual(cut.total, 30);
  assert.strictEqual(cut.text.split('\n').length, 12);
  assert.strictEqual(cut.text.split('\n')[11], 'line 12');
  const whole = R.truncateDetail(lines.slice(0, 12).join('\n') + '\n\n', 12);
  assert.strictEqual(whole.cut, false, 'trailing blank lines do not count');
  assert.strictEqual(R.truncateDetail('one', 12).text, 'one');
  assert.strictEqual(R.truncateDetail(lines.join('\r\n'), 12).text.indexOf('\r'), -1);
  assert.strictEqual(R.truncateDetail(null).cut, false);
});

test('the expiry reads "in 3 h"', () => {
  const at = (delta, over) => R.expiryText(req(Object.assign({ expires_at: NOW + delta }, over)), NOW);
  assert.strictEqual(at(3 * H + 5 * 60000), 'in 3 h');
  assert.strictEqual(at(25 * 60000 + 1000), 'in 25 min');
  assert.strictEqual(at(20000), 'in under 1 min');
  assert.strictEqual(at(26 * H), 'in 1 d');
  assert.strictEqual(at(5 * 86400000), 'in 5 d');
  assert.strictEqual(at(-1000), 'now');
  assert.strictEqual(at(H, { state: 'answered' }), '', 'a closed request does not expire');
});

test('which buttons and lines a request gets', () => {
  const owner = R.answerModel(req());
  assert.deepStrictEqual(owner.options, [{ label: 'Yes', index: 0 }, { label: 'No', index: 1 }, { label: 'Later', index: 2 }], 'in the asker\'s order');
  assert.strictEqual(owner.heading, '');
  const coord = R.answerModel(req({ state: 'at_coordinator' }));
  assert.strictEqual(coord.options.length, 3);
  assert.strictEqual(coord.heading, 'Answer in the coordinator\'s place');
  for (const s of ['answered', 'expired', 'canceled']) assert.deepStrictEqual(R.answerModel(req({ state: s })).options, []);
  assert.strictEqual(R.kindLabel('decision'), 'Decision');
  assert.strictEqual(R.kindLabel('approval'), 'Approval');
  assert.strictEqual(R.kindLabel('check'), 'Check');
  assert.ok(!/primary|danger/.test(R.OPTION_CLASS), 'no option looks like the default');
});

test('the comment is checked in bytes', () => {
  assert.strictEqual(R.checkComment(''), '');
  assert.strictEqual(R.checkComment('a'.repeat(2000)), '');
  assert.match(R.checkComment('a'.repeat(2001)), /2001 bytes; at most 2000/);
  assert.strictEqual(R.checkComment('é'.repeat(1000)), '', '2000 bytes in 1000 characters');
  assert.match(R.checkComment('é'.repeat(1001)), /2002 bytes/);
  assert.strictEqual(R.utf8Length('😀'), 4);
  assert.strictEqual(R.utf8Length('€'), 3);
  assert.strictEqual(R.utf8Length('😀'), Buffer.byteLength('😀'));
});

test('an escalation names who escalated, with the note or the console\'s reason', () => {
  assert.strictEqual(R.escalationLine(req()), null);
  const byCoordinator = R.escalationLine(req({ escalation: { by: { handle: 'coord', address: 'coordinator:ropeshift' }, reason: 'coordinator', note: 'needs the owner', at: 1 } }));
  assert.deepStrictEqual(byCoordinator, { title: 'Escalated by coordinator:ropeshift', text: 'needs the owner' });
  const noAddress = R.escalationLine(req({ escalation: { by: { handle: 'coord', address: 'lane:x' }, reason: 'coordinator', at: 1 } }));
  assert.strictEqual(noAddress.title, 'Escalated by coordinator:ropeshift');
  const byConsole = R.escalationLine(req({ escalation: { by: 'system', reason: 'coordinator_ended', reason_text: 'Its coordinator ended.', at: 1 } }));
  assert.deepStrictEqual(byConsole, { title: 'Escalated by the console', text: 'Its coordinator ended.' });
});

test('the outcome of a closed request', () => {
  assert.deepStrictEqual(R.outcomeOf(req({ state: 'answered', answer: { option: 'Yes', index: 0, comment: 'go', by: 'owner', at: 1 } })), { text: 'Answered: Yes', comment: 'go' });
  assert.strictEqual(R.outcomeOf(req({ state: 'answered', answer: { option: 'No', index: 1, by: { handle: 'coord' }, at: 1 } })).text, 'Answered: No (by coord)');
  assert.strictEqual(R.outcomeOf(req({ state: 'expired' })).text, 'Expired without an answer');
  assert.strictEqual(R.outcomeOf(req({ state: 'canceled', cancel_reason: 'asker' })).text, 'Canceled by the asker');
  assert.strictEqual(R.outcomeOf(req({ state: 'canceled', cancel_reason: 'asker_ended' })).text, 'Canceled: the asker\'s session ended');
});

test('a refusal closes the card for good only when the request is closed or gone', () => {
  assert.deepStrictEqual(R.refusalOf({ code: 'request_closed', message: 'This request was answered: Yes.' }), { message: 'This request was answered: Yes.', final: true });
  assert.strictEqual(R.refusalOf({ code: 'not_found', message: 'x' }).final, true);
  assert.strictEqual(R.refusalOf({ code: 'invalid', message: 'comment too long' }).final, false);
});

// --- the card, in a tiny DOM: one click per option, the comment, the refusal on the card ---

function fakeDOM() {
  class Node {
    constructor() { this.childNodes = []; this.parentNode = null; }
    appendChild(c) { if (c.parentNode) c.parentNode.removeChild(c); c.parentNode = this; this.childNodes.push(c); return c; }
    removeChild(c) { this.childNodes = this.childNodes.filter((x) => x !== c); c.parentNode = null; return c; }
    get firstChild() { return this.childNodes[0] || null; }
    get children() { return this.childNodes.filter((c) => c.nodeType === 1); }
    contains(n) { for (let x = n; x; x = x.parentNode) if (x === this) return true; return false; }
  }
  class Text extends Node {
    constructor(t) { super(); this.nodeType = 3; this.data = String(t); }
    get textContent() { return this.data; }
    set textContent(v) { this.data = String(v); }
  }
  class El extends Node {
    constructor(tag) {
      super();
      this.nodeType = 1; this.tagName = tag.toUpperCase(); this.attrs = {}; this.listeners = {}; this.className = ''; this.disabled = false; this.value = '';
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
    fire(t) { (this.listeners[t] || []).forEach((fn) => fn({ target: this, type: t })); }
    click() { if (!this.disabled) this.fire('click'); }
    get textContent() { return this.childNodes.map((c) => c.textContent).join(''); }
    set textContent(v) { this.childNodes = []; if (v !== '') this.appendChild(new Text(v)); }
    all(pred, out = []) { this.children.forEach((c) => { if (pred(c)) out.push(c); c.all(pred, out); }); return out; }
    byClass(c) { return this.all((e) => e.classList.contains(c)); }
    byTag(t) { return this.all((e) => e.tagName === t.toUpperCase()); }
    insertBefore(n, ref) { if (n.parentNode) n.parentNode.removeChild(n); n.parentNode = this; const i = ref ? this.childNodes.indexOf(ref) : -1; if (i < 0) this.childNodes.push(n); else this.childNodes.splice(i, 0, n); return n; }
    querySelectorAll() { return []; }
    querySelector() { return null; }
    scrollIntoView() { this.scrolled = true; }
    focus() { this.focused = true; }
    remove() { if (this.parentNode) this.parentNode.removeChild(this); }
  }
  const body = new El('body');
  return {
    body, createElement: (t) => new El(t), createTextNode: (t) => new Text(t), createDocumentFragment: () => new El('#fragment'),
    createElementNS: (ns, t) => new El(t), activeElement: null,
    getElementById(id) { return body.all((e) => e.attrs.id === id)[0] || null; },
  };
}

// load runs the UI's own files in a context that has the tiny DOM, and answers what the card needs.
function load(answerRequest, extra) {
  const document = fakeDOM();
  const ctx = vm.createContext({ document, console, URL, Date, JSON, Object, Array, Promise, String, Math, setTimeout, clearTimeout });
  ctx.window = ctx;
  const run = (f) => vm.runInContext(fs.readFileSync(path.join(__dirname, f), 'utf8'), ctx, { filename: f });
  for (const f of ['util.js', 'ui.js', 'launch.js', 'markdown.js', 'files.js', 'requests.js']) run(f);
  const calls = [];
  ctx.LabUI.toast = () => {}; // a toast removes itself after a while, which the tiny DOM does not need to see
  ctx.LabAPI = Object.assign({ attachmentURL: (id) => '/v1/attachments/' + id, answerRequest: (...a) => { calls.push(a); return answerRequest(...a); } }, extra && extra.api);
  ctx.LabSessions = Object.assign({ projectChip: (c, id) => { const p = id && c.projectsById[id]; return document.createTextNode(p ? 'chip:' + p.slug : 'No project'); } }, extra && extra.sessions);
  if (extra && extra.page) { ctx.LabLive = { watch: (opts) => { ctx.watched = opts; return () => {}; } }; run('control.js'); }
  return { document, ctx, calls, R: ctx.LabRequests };
}

const tick = () => new Promise((r) => setImmediate(r));
const ctxOf = () => ({ projectsById: { P1: { id: 'P1', slug: 'ropeshift' } } });

test('a card shows the kind, the question, who asked and one button per option of one weight', () => {
  const { R: LR, ctx } = load(() => Promise.resolve({ request: {} }));
  const card = LR.card(req({ detail: 'Some **detail**', asker: { lane_id: 'L1', handle: 'worker-1', role: 'worker', provider: 'claude', machine: 'alpha' } }), ctxOf(), LR.newState(), { now: NOW });
  const text = card.textContent;
  assert.match(text, /Decision/);
  assert.match(text, /Ship it\?/);
  assert.match(text, /worker-1/);
  assert.match(text, /worker/);
  assert.match(text, /alpha/);
  assert.match(text, /chip:ropeshift/);
  assert.match(text, /expires in 3 h/);
  assert.match(text, /Asked 1h ago/);
  const link = card.byTag('a').find((a) => a.className === 'mono');
  assert.strictEqual(link.getAttribute('href'), '#/sessions/worker-1');
  assert.strictEqual(card.byClass('md')[0].byTag('strong').length, 1, 'the detail is rendered as markdown');
  const buttons = card.byClass('req-option');
  assert.deepStrictEqual(buttons.map((b) => b.textContent), ['Yes', 'No', 'Later']);
  assert.strictEqual(new Set(buttons.map((b) => b.className)).size, 1, 'all of one class');
  assert.ok(!buttons.some((b) => /primary/.test(b.className)));
  assert.ok(card.classList.contains('needs-answer'));
  assert.ok(ctx);
});

test('a request with no project says "No project"', () => {
  const { R: LR } = load(() => Promise.resolve({}));
  const card = LR.card(req({ project: undefined, project_id: undefined }), ctxOf(), LR.newState(), { now: NOW });
  assert.match(card.textContent, /No project/);
});

test('a long detail is cut after 12 lines and "Show more" shows it whole', () => {
  const { R: LR } = load(() => Promise.resolve({}));
  const detail = Array.from({ length: 20 }, (_, i) => 'line ' + (i + 1)).join('\n\n');
  const card = LR.card(req({ detail }), ctxOf(), LR.newState(), { now: NOW });
  assert.ok(card.textContent.includes('line 6'));
  assert.ok(!card.textContent.includes('line 7'), 'cut after 12 lines of the text (6 paragraphs and 5 blank lines between)');
  const more = card.byClass('btn').find((b) => b.textContent === 'Show more');
  more.click();
  assert.ok(card.textContent.includes('line 20'));
  assert.ok(card.byClass('btn').some((b) => b.textContent === 'Show less'));
});

test('a card of a request asked to open shows its detail whole', () => {
  const { R: LR } = load(() => Promise.resolve({}));
  const detail = Array.from({ length: 20 }, (_, i) => 'line ' + (i + 1)).join('\n\n');
  const card = LR.card(req({ detail }), ctxOf(), LR.newState(), { now: NOW, expand: true });
  assert.ok(card.textContent.includes('line 20'));
  assert.ok(card.classList.contains('focus'));
});

test('one click on an option answers at once with the comment, and the card says so', async () => {
  const { R: LR, calls } = load(() => Promise.resolve({ request: { state: 'answered' } }));
  const answered = [];
  const state = LR.newState();
  const card = LR.card(req(), ctxOf(), state, { now: NOW, onAnswered: (r) => answered.push(r) });
  const box = card.byTag('textarea')[0];
  box.value = '  go ahead  ';
  box.fire('input');
  card.byClass('req-option')[1].click();
  await tick();
  assert.deepStrictEqual(calls, [['R1', 'No', 'go ahead']]);
  assert.strictEqual(answered.length, 1);
  assert.strictEqual(card.byClass('req-option').length, 0, 'the buttons are gone');
  assert.match(card.byClass('req-result')[0].textContent, /^Answered: No$/);
  assert.match(card.textContent, /go ahead/);
  const again = LR.card(req(), ctxOf(), state, { now: NOW });
  assert.match(again.byClass('req-result')[0].textContent, /^Answered: No$/, 'until the next refresh drops the card');
});

test('an answer without a comment sends an empty one', async () => {
  const { R: LR, calls } = load(() => Promise.resolve({}));
  const card = LR.card(req(), ctxOf(), LR.newState(), { now: NOW });
  card.byClass('req-option')[0].click();
  await tick();
  assert.deepStrictEqual(calls, [['R1', 'Yes', '']]);
});

test('a comment over 2000 bytes is refused in the browser, and nothing is sent', async () => {
  const { R: LR, calls } = load(() => Promise.resolve({}));
  const card = LR.card(req(), ctxOf(), LR.newState(), { now: NOW });
  const box = card.byTag('textarea')[0];
  box.value = 'x'.repeat(2001);
  box.fire('input');
  const bad = card.byClass('error').find((e) => !e.classList.contains('hidden'));
  assert.match(bad.textContent, /2001 bytes/);
  card.byClass('req-option')[0].click();
  await tick();
  assert.strictEqual(calls.length, 0);
});

test('a refusal is shown on the card with its message, and a closed request keeps its buttons off', async () => {
  const err = { code: 'request_closed', message: 'This request was answered by coordinator:ropeshift: Yes.' };
  const { R: LR } = load(() => Promise.reject(err));
  const state = LR.newState();
  const card = LR.card(req(), ctxOf(), state, { now: NOW });
  card.byClass('req-option')[0].click();
  await tick();
  const shown = card.byClass('error').find((e) => !e.classList.contains('hidden'));
  assert.strictEqual(shown.textContent, err.message);
  assert.ok(card.byClass('req-option').every((b) => b.disabled));
  const again = LR.card(req(), ctxOf(), state, { now: NOW });
  assert.ok(again.textContent.includes(err.message), 'it survives a refresh while the card is listed');
  assert.ok(again.byClass('req-option').every((b) => b.disabled));
});

test('a refusal that leaves the request open keeps the buttons on', async () => {
  const { R: LR } = load(() => Promise.reject({ code: 'invalid', message: 'No such option.' }));
  const card = LR.card(req(), ctxOf(), LR.newState(), { now: NOW });
  card.byClass('req-option')[0].click();
  await tick();
  assert.ok(card.byClass('req-option').every((b) => !b.disabled));
});

test('a typed comment survives the card being drawn again', () => {
  const { R: LR } = load(() => Promise.resolve({}));
  const state = LR.newState();
  const card = LR.card(req(), ctxOf(), state, { now: NOW });
  const box = card.byTag('textarea')[0];
  box.value = 'half a thought';
  box.fire('input');
  assert.strictEqual(LR.card(req(), ctxOf(), state, { now: NOW }).byTag('textarea')[0].value, 'half a thought');
});

test('a card under "Waiting on coordinators" has the same buttons under its line', () => {
  const { R: LR } = load(() => Promise.resolve({}));
  const card = LR.card(req({ state: 'at_coordinator', coordinator: { lane_id: 'C1', handle: 'coord' } }), ctxOf(), LR.newState(), { now: NOW });
  assert.deepStrictEqual(card.byClass('req-option').map((b) => b.textContent), ['Yes', 'No', 'Later']);
  assert.strictEqual(card.byClass('req-heading')[0].textContent, 'Answer in the coordinator\'s place');
  assert.ok(!card.classList.contains('needs-answer'));
});

test('an escalated card says who escalated, and a closed one says how it ended', () => {
  const { R: LR } = load(() => Promise.resolve({}));
  const esc = LR.card(req({ escalation: { by: 'system', reason: 'undelivered', reason_text: 'The coordinator could not be reached.', at: 1 } }), ctxOf(), LR.newState(), { now: NOW });
  assert.match(esc.byClass('req-escalation')[0].textContent, /Escalated by the console · The coordinator could not be reached\./);
  const closed = LR.card(req({ state: 'answered', closed_at: NOW, answer: { option: 'Yes', index: 0, comment: 'ok', by: 'owner', at: NOW } }), ctxOf(), LR.newState(), { now: NOW });
  assert.strictEqual(closed.byClass('req-option').length, 0);
  assert.match(closed.byClass('req-result')[0].textContent, /Answered: Yes/);
  assert.ok(!closed.textContent.includes('expires'));
});

test('hostile text in a request stays text', () => {
  const { R: LR } = load(() => Promise.resolve({}));
  const card = LR.card(req({ question: '<img src=x onerror=alert(1)>', options: ['<b>Yes</b>'], detail: '<script>alert(1)</script> [x](javascript:alert(1))' }), ctxOf(), LR.newState(), { now: NOW });
  assert.strictEqual(card.byTag('img').length + card.byTag('script').length + card.byTag('b').length, 0);
  assert.ok(card.byTag('a').every((a) => !/javascript/i.test(a.getAttribute('href') || '')));
  assert.ok(card.textContent.includes('<img src=x onerror=alert(1)>'));
  assert.strictEqual(card.byClass('req-option')[0].textContent, '<b>Yes</b>');
});

// --- the Approvals page ---

function pageHarness(requests, approvals) {
  const asked = [];
  const api = {
    requests: (p) => { asked.push(p); return Promise.resolve({ requests: requests.filter((r) => R.isOpen(r) || p.closed_since), at_owner: 0, at_coordinator: 0 }); },
    request: (id) => { const r = requests.find((x) => x.id === id); return r ? Promise.resolve({ request: r }) : Promise.reject({ status: 404 }); },
    approvals: (state) => { asked.push({ approvals: state }); return Promise.resolve({ approvals: approvals || [] }); },
  };
  const sessions = { context: () => Promise.resolve({ machines: [], projects: [], projectsById: { P1: { id: 'P1', slug: 'ropeshift' } } }) };
  const h = load(() => Promise.resolve({}), { api, sessions, page: true });
  h.asked = asked;
  h.open = (query) => {
    const host = h.document.createElement('div');
    h.document.body.appendChild(host);
    h.ctx.LabControl.approvalsPage(host, query || {});
    return host;
  };
  return h;
}

const titles = (host) => host.byClass('request-card').map((c) => c.byClass('req-title')[0].textContent);

test('the page lists requests at the owner oldest first, above the launch approvals, then the coordinators\' in a closed section', async () => {
  const requests = [
    req({ id: 'B', question: 'second', created_at: 200 }), req({ id: 'A', question: 'first', created_at: 100 }),
    req({ id: 'C', question: 'waiting', state: 'at_coordinator', created_at: 50, coordinator: { handle: 'coord' } }),
  ];
  const launch = { id: 'LA', state: 'pending', project_id: 'P1', created_at: NOW, expires_at: NOW + H, request: {} };
  const h = pageHarness(requests, [launch]);
  const host = h.open();
  await tick(); await tick();
  assert.deepStrictEqual(titles(host).slice(0, 2), ['first', 'second']);
  const kids = host.byClass('req-coordinators')[0];
  assert.match(kids.byTag('summary')[0].textContent, /^Waiting on coordinators \(1\)$/);
  assert.strictEqual(kids.byClass('request-card').length, 1);
  assert.ok(!kids.attrs.open && !kids.open, 'closed by default');
  assert.ok(host.byClass('request-card')[1].parentNode !== kids);
  const order = host.all((e) => e.classList.contains('request-card') || e.classList.contains('req-coordinators') || (e.classList.contains('message') && !e.classList.contains('request-card')));
  assert.strictEqual(order.findIndex((e) => !e.classList.contains('request-card') && !e.classList.contains('req-coordinators')) > 1, true, 'the launch approval comes after the owner requests');
  assert.deepStrictEqual(JSON.parse(JSON.stringify(h.asked.find((a) => a.state))), { state: 'open', limit: 100, cursor: '' });
  assert.deepStrictEqual(Array.from(h.ctx.watched.types), ['request.', 'approval.', 'project.', 'launch.']);
});

test('the filters narrow the page, and Approvals keeps the launch approvals', async () => {
  const requests = [req({ id: 'D', kind: 'decision', question: 'dec' }), req({ id: 'P', kind: 'approval', question: 'app' }), req({ id: 'K', kind: 'check', question: 'chk' })];
  const launch = { id: 'LA', state: 'pending', project_id: 'P1', created_at: NOW, expires_at: NOW + H, request: {} };
  const h = pageHarness(requests, [launch]);
  const host = h.open();
  await tick(); await tick();
  const press = (label) => host.byClass('chip').find((c) => c.textContent === label).click();
  const launches = () => host.all((e) => e.classList.contains('message') && !e.classList.contains('request-card')).length;
  assert.strictEqual(titles(host).length, 3);
  assert.strictEqual(launches(), 1);
  press('Decisions');
  assert.deepStrictEqual(titles(host), ['dec']);
  assert.strictEqual(launches(), 0);
  press('Approvals');
  assert.deepStrictEqual(titles(host), ['app']);
  assert.strictEqual(launches(), 1);
  press('Checks');
  assert.deepStrictEqual(titles(host), ['chk']);
  press('All');
  assert.strictEqual(titles(host).length, 3);
});

test('"Show decided" adds the requests closed in the last 7 days', async () => {
  const requests = [req({ id: 'O', question: 'open' }), req({ id: 'X', question: 'done', state: 'answered', closed_at: NOW - H, answer: { option: 'Yes', index: 0, by: 'owner', at: NOW - H } })];
  const h = pageHarness(requests, []);
  const host = h.open();
  await tick(); await tick();
  assert.deepStrictEqual(titles(host), ['open']);
  const box = host.byTag('input')[0];
  box.checked = true;
  box.fire('change');
  await tick(); await tick();
  assert.deepStrictEqual(titles(host), ['open', 'done']);
  const asked = h.asked.filter((a) => a.state);
  assert.strictEqual(asked[0].closed_since, undefined);
  assert.ok(asked[asked.length - 1].closed_since > Date.now() - 7 * 86400000 - 5000 && asked[asked.length - 1].closed_since < Date.now() - 7 * 86400000 + 5000);
});

test('?request=<id> scrolls to the card and opens it, and opens the coordinators section when it is there', async () => {
  const requests = [req({ id: 'A', question: 'one' }), req({ id: 'W', question: 'waiting', state: 'at_coordinator', detail: Array.from({ length: 20 }, (_, i) => 'row ' + i).join('\n\n') })];
  const h = pageHarness(requests, []);
  const host = h.open({ request: 'W' });
  await tick(); await tick();
  const card = h.document.getElementById('request-W');
  assert.ok(card.scrolled && card.focused);
  assert.ok(card.classList.contains('focus'));
  assert.ok(card.textContent.includes('row 19'), 'its detail is open');
  assert.strictEqual(host.byClass('req-coordinators')[0].open, true);
  assert.ok(!h.document.getElementById('request-A').scrolled);
});

test('?request=<id> of a decided request fetches it when "Show decided" is off', async () => {
  const requests = [req({ id: 'X', question: 'old one', state: 'expired', closed_at: NOW - 30 * 86400000 })];
  const h = pageHarness(requests, []);
  h.ctx.LabAPI.requests = () => Promise.resolve({ requests: [] });
  const host = h.open({ request: 'X' });
  await tick(); await tick();
  assert.deepStrictEqual(titles(host), ['old one']);
  assert.ok(h.document.getElementById('request-X').scrolled);
});

test('?request=<id> of an unknown request says so', async () => {
  const h = pageHarness([], []);
  const host = h.open({ request: 'NOPE' });
  await tick(); await tick();
  assert.match(host.textContent, /not known to the console/);
});
