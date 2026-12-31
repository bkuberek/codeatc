'use strict';
// X109: the small web UI bugs of the Q4 hunt (notification save, requests, Work List, byte limits, Settings, badges, offline page).
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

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
const W = __dirname;
const tick = async (n = 6) => { for (let i = 0; i < n; i++) await new Promise((r) => setImmediate(r)); };
function ui(files, extra) {
  const document = fakeDOM();
  const ctx = vm.createContext(Object.assign({ document, console, URL, Date, JSON, Object, Array, Promise, String, Math, setTimeout, clearTimeout, Set, Map }, extra));
  ctx.window = ctx;
  const run = (f) => vm.runInContext(fs.readFileSync(path.join(W, f), 'utf8'), ctx, { filename: f });
  files.forEach(run);
  return { document, ctx, run };
}

// 16. A second submit of the destination form while the first save runs sends nothing.
test('notifications: a second submit while the first save is in flight sends no second POST', async () => {
  const { document, ctx, run } = ui(['util.js', 'ui.js']);
  ctx.LabUI.toast = () => {};
  const posts = [];
  const state = { destinations: [], devices: [], rules: { global: { kinds: ['message'], destinations: [] } }, links_available: true, pending: 0, failed: 0, last_results: {} };
  let finish;
  ctx.LabAPI = { notificationRequest: (method, suffix, body) => {
    if (method === 'GET' && suffix === '') return Promise.resolve(state);
    if (method === 'GET') return Promise.resolve({ entries: [] });
    if (method === 'POST' && suffix === '/destinations') { posts.push(body); return new Promise((r) => { finish = r; }); }
    return Promise.resolve({});
  } };
  run('notifications.js');
  const host = document.createElement('div');
  document.body.appendChild(host);
  ctx.LabNotifications.render(host);
  await tick();
  host.byTag('button').find((b) => b.attrs['aria-label'] === 'Add destination').click();
  const form = host.byClass('notification-editor')[0];
  form.byTag('input').find((i) => i.attrs['aria-label'] === 'Destination label').value = 'phone';
  form.byTag('input').find((i) => i.attrs['aria-label'] === 'Destination URL').value = 'https://ntfy.example.com/topic';
  const submit = () => form.listeners.submit.forEach((fn) => fn({ preventDefault() {}, target: form }));
  submit(); submit();
  await tick();
  const save = form.byTag('button').find((b) => b.textContent === 'Save destination');
  assert.equal(posts.length, 1, 'POST sent ' + posts.length + ' times');
  assert.equal(save.disabled, true, 'the save button is off while the save runs');
  finish(null);                                      // the save is refused: the form stays, and works again
  await tick();
  assert.equal(save.disabled, false, 'the button is on again after a refusal');
  submit();
  await tick();
  assert.equal(posts.length, 2, 'a retry after a refusal is sent');
});

// 23. List leaves a canceled item out unless the state filter names it, as Columns and Radar do.
test('List leaves a canceled item out with no state choice, as Columns and Radar do', () => {
  const Wk = require(path.join(W, 'work.js'));
  const NOW = Date.UTC(2026, 0, 10);
  const items = [{ id: 'a', state: 'todo', title: 'open' }, { id: 'c', state: 'canceled', title: 'dropped' }];
  const prefs = Wk.loadPrefs(null);
  const columns = Wk.columns(Wk.filterItems(items, prefs, NOW, null, true), prefs).flatMap((c) => c.items.map((i) => i.id));
  const radar = Wk.radarShown(items, prefs, NOW, null).map((i) => i.id);
  assert.deepEqual(columns, ['a']);
  assert.deepEqual(radar, ['a']);
  assert.deepEqual(Wk.listShown(items, prefs, NOW, null).map((i) => i.id), ['a']);
  const withCanceled = Object.assign({}, prefs, { state: ['canceled'] });
  assert.deepEqual(Wk.listShown(items, withCanceled, NOW, null).map((i) => i.id), ['c']);
});

// 30. The browser refuses what the console refuses: bytes, not UTF-16 units.
test('roleBody refuses a description or instructions over the console\'s byte limits', () => {
  const R = require(path.join(W, 'roles.js'));
  const p = { repositories: [{ slug: 'app', home: true }], folders: [] };
  const base = { slug: 'planner', name: 'Planner', home: 'app', max_sessions: 1 };
  assert.equal(Buffer.byteLength('é'.repeat(300)), 600);
  assert.throws(() => R.roleBody(Object.assign({}, base, { description: 'é'.repeat(300) }), null, p), /500 bytes/);
  assert.doesNotThrow(() => R.roleBody(Object.assign({}, base, { description: 'é'.repeat(250) }), null, p));
  assert.throws(() => R.roleBody(Object.assign({}, base, { instructions: 'é'.repeat(33000) }), null, p));
});

test('checkAction refuses a send-if-running prompt the console refuses', () => {
  const S = require(path.join(W, 'schedules.js'));
  const limit = 8 * (8192 - 14);
  assert.equal(S.MAX_SENT_PROMPT, limit);
  const send = (prompt) => () => S.checkAction('coordinator', { project: 'p', if_running: 'send', prompt });
  assert.throws(send('a'.repeat(65500)));
  assert.throws(send('a'.repeat(limit + 1)));
  assert.doesNotThrow(send('a'.repeat(limit)));
  assert.doesNotThrow(() => S.checkAction('coordinator', { project: 'p', if_running: 'skip', prompt: 'a'.repeat(65500) }));
});

// 21. A card drawn again while its answer is on its way stays locked, and answers with the sender.
function requestsUI(answerRequest) {
  const { document, ctx, run } = ui(['util.js', 'ui.js', 'launch.js', 'markdown.js', 'files.js']);
  const calls = [];
  ctx.LabUI.toast = () => {};
  ctx.LabAPI = { attachmentURL: (id) => '/v1/attachments/' + id, answerRequest: (...a) => { calls.push(a); return answerRequest(...a); } };
  ctx.LabSessions = { projectChip: (c, id) => document.createTextNode('chip') };
  run('requests.js');
  return { document, calls, R: ctx.LabRequests };
}
const NOW = 1_800_000_000_000, HOUR = 3600_000;
const request = () => ({ id: 'R1', thread_id: 'R1', kind: 'decision', state: 'at_owner', question: 'Ship it?', options: ['Yes', 'No', 'Later'],
  asker: { lane_id: 'L1', handle: 'worker-1', address: 'handle:worker-1', role: 'worker', provider: 'claude', machine: 'alpha' },
  project: 'example', project_id: 'P1', created_at: NOW - HOUR, expires_at: NOW + 3 * HOUR, updated_at: NOW - HOUR, attachments: [] });
const requestCtx = () => ({ projectsById: { P1: { id: 'P1', slug: 'example' } } });

test('a redraw while an answer is in flight keeps the options locked and sends no second answer', async () => {
  let settle;
  const { R, calls } = requestsUI(() => new Promise((res, rej) => { settle = { res, rej }; }));
  const state = R.newState();
  const first = R.card(request(), requestCtx(), state, { now: NOW });
  first.byClass('req-option')[0].click();
  const second = R.card(request(), requestCtx(), state, { now: NOW });   // a refresh draws the page again
  assert.equal(second.byClass('req-option').filter((b) => !b.disabled).length, 0, 'the redrawn card is locked');
  second.byClass('req-option')[1].click();
  await tick();
  assert.equal(calls.length, 1, 'answers sent: ' + JSON.stringify(calls));
  settle.res({ request: { id: 'R1' } });
  await tick();
  assert.match(first.textContent, /Answered: Yes/);
  assert.match(second.textContent, /Answered: Yes/, 'the card on the page says so too');
  assert.equal(R.card(request(), requestCtx(), state, { now: NOW }).byClass('req-option').length, 0, 'a later redraw shows the answer');
});

test('a refused answer turns the options back on in the redrawn card too', async () => {
  let settle;
  const { R, calls } = requestsUI(() => new Promise((res, rej) => { settle = { res, rej }; }));
  const state = R.newState();
  const first = R.card(request(), requestCtx(), state, { now: NOW });
  first.byClass('req-option')[0].click();
  const second = R.card(request(), requestCtx(), state, { now: NOW });
  settle.rej(Object.assign(new Error('try again'), { code: 'unavailable' }));
  await tick();
  assert.ok(second.byClass('req-option').every((b) => !b.disabled), 'the redrawn card offers its options again');
  second.byClass('req-option')[1].click();
  await tick();
  assert.equal(calls.length, 2, 'a retry after a refusal is sent');
});

// 31. The offline page's logo comes from the kept copy of /ui/brand/ when the network fails.
test('the service worker answers a brand file from its cache when the network fails', async () => {
  const listeners = {};
  const kept = new Map([['https://console.example.ts.net/ui/brand/favicon.svg', 'the logo']]);
  const self = { location: { origin: 'https://console.example.ts.net' }, addEventListener: (n, fn) => { listeners[n] = fn; } };
  const caches = { match: (request) => Promise.resolve(kept.has(request.url) ? kept.get(request.url) : undefined), open: () => Promise.resolve({ put() {} }) };
  const fetchFails = () => Promise.reject(new Error('offline'));
  const context = vm.createContext({ self, URL, Response, console, caches, fetch: fetchFails, Promise });
  vm.runInContext(fs.readFileSync(path.join(W, 'sw.js'), 'utf8'), context);
  const ask = (url) => { let answer = null; listeners.fetch({ request: { method: 'GET', mode: 'no-cors', url }, respondWith: (p) => { answer = p; } }); return answer; };
  assert.equal(await ask('https://console.example.ts.net/ui/brand/favicon.svg'), 'the logo');
  assert.equal(ask('https://console.example.ts.net/ui/brand/favicon.svg?x=1'), null, 'a query is never kept');
  assert.equal(ask('https://console.example.ts.net/ui/other/favicon.svg'), null, 'other directories are not kept');
});
