'use strict';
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
      this.nodeType = 1; this.tagName = tag.toUpperCase(); this.style = { setProperty(k, v) { this[k] = v; }, getPropertyValue(k) { return this[k] || ''; } }; this.attrs = {}; this.listeners = {}; this.className = ''; this.disabled = false; this.value = '';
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

// load runs the UI's own files in a context that has the tiny DOM, and answers the Inbox.
const W = __dirname;
const tick = async (n = 8) => { for (let i = 0; i < n; i++) await new Promise((r) => setImmediate(r)); };
function harness(opts = {}) {
  const document = fakeDOM();
  const ctx = vm.createContext({ document, console, URL, Date, JSON, Object, Array, Promise, String, Math, setTimeout, clearTimeout, Set, Map, RegExp });
  ctx.window = ctx;
  ctx.localStorage = { getItem: () => null, setItem: () => {} };
  ctx.location = { hash: '#/inbox', origin: 'https://console.example.ts.net', pathname: '/ui/' };
  ctx.history = { state: null, replaceState: (s, t, hsh) => { ctx.location.hash = hsh; } };
  ctx.matchMedia = () => ({ matches: opts.desk !== false, addEventListener() {}, removeEventListener() {} });
  ctx.Event = function (t) { this.type = t; };
  ctx.dispatchEvent = () => {};
  const run = (f) => vm.runInContext(fs.readFileSync(path.join(W, f), 'utf8'), ctx, { filename: f });
  for (const f of ['util.js', 'ui.js', 'selection.js', 'markdown.js', 'files.js']) run(f);
  ctx.LabUI.toast = () => {};
  const read = [], threadCalls = [];
  ctx.LabLive = { watch: (o, fn) => { ctx.liveRefresh = fn; return () => {}; } };
  ctx.LabAPI = {
    attachmentURL: (id) => '/v1/attachments/' + id,
    projects: () => Promise.resolve({ projects: [{ id: 'P1', slug: 'lumen', name: 'Lumen' }] }),
    sessions: () => Promise.resolve({ sessions: [{ lane_id: 'W1', handle: 'alpha-worker-1', role: 'worker', project_id: 'P1', issue_ref: 'LUM-021', machine_name: 'alpha' }] }),
    settings: () => Promise.resolve({ settings: { notices_in_inbox: opts.notices !== false } }),
    inbox: () => (opts.slow ? new Promise((r) => setTimeout(r, 5)) : Promise.resolve()).then(() => ({ messages: opts.messages(), unread: 0 })),
    thread: (id) => { threadCalls.push(id); return Promise.resolve({ thread_id: id, messages: opts.messages().filter((m) => m.thread_id === id).slice().reverse() }); },
    markRead: (ids) => { read.push(ids.slice()); return Promise.resolve({}); },
  };
  ctx.LabPlace = require(path.join(W, 'place.js'));
  run('messages.js');
  run('inbox.js');
  const host = document.createElement('main');
  document.body.appendChild(host);
  return { document, ctx, read, host, threadCalls };
}
const S = (id, over) => Object.assign({ kind: 'session', id, name: id, handle: id === 'W1' ? 'alpha-worker-1' : id }, over);
const OWNER = { kind: 'owner', id: 'owner', name: 'owner' };
const SYSTEM = { kind: 'system', id: 'console', name: 'console' };
function msg(id, over) { return Object.assign({ id, thread_id: id, from: S('W1'), to: OWNER, kind: 'notice', body: 'body ' + id, state: 'admitted', created_at: 1, updated_at: 1 }, over); }

test('conversations group the inbox by thread, set the notices apart and name each by its first message', () => {
  const { ctx } = harness({ messages: () => [] });
  const I = ctx.LabInbox;
  const png = (id) => ({ id, filename: id + '.png', media_type: 'image/png', size_bytes: 10 });
  const messages = [ // newest first, as the route answers
    msg('third', { thread_id: 'T1', body: 'v2 attached', created_at: 30, unread: true, attachments: [png('a3')] }),
    msg('N1', { from: SYSTEM, body: 'A worker ended', created_at: 25, unread: true }),
    msg('second', { thread_id: 'T2', from: S('W2'), state: 'replied', body: 'Backfill: 6 of 30\nmore', created_at: 20 }),
    msg('first', { thread_id: 'T1', body: 'Loading state for the picker\n\ndetails', created_at: 10, attachments: [png('a1'), png('a2')] }),
  ];
  const ctxData = { sessions: { W1: { lane_id: 'W1', handle: 'alpha-worker-1', role: 'worker', project_id: 'P1', issue_ref: 'LUM-021' } }, projects: { P1: { id: 'P1', slug: 'lumen' } } };
  const m = I.conversations(messages, ctxData);
  assert.strictEqual(m.list.map((c) => c.id).join(), 'T1,T2');
  assert.strictEqual(m.notices.map((n) => n.id).join(), 'N1');
  const t1 = m.list[0];
  assert.strictEqual(t1.subject, 'Loading state for the picker', 'the first message names it');
  assert.strictEqual(t1.latest.id, 'third');
  assert.strictEqual(t1.waiting, true);
  assert.strictEqual(t1.unread, true);
  assert.strictEqual(t1.project.slug, 'lumen');
  assert.strictEqual(t1.item, 'LUM-021');
  assert.strictEqual(t1.files.length, 3);
  assert.strictEqual(t1.images.map((a) => a.id).join(), 'a3,a1', 'the latest two images');
  const t2 = m.list[1];
  assert.strictEqual(t2.waiting, false, 'a replied message waits for nothing');
  assert.strictEqual(t2.unread, false);
  assert.strictEqual(t2.project, null);
  const n = I.counts(m.list);
  assert.deepStrictEqual(JSON.parse(JSON.stringify(n)), { all: 2, waiting: 1, unread: 1 });
});

test('a request\'s message waits for the owner and is named by its question', () => {
  const { ctx } = harness({ messages: () => [] });
  const I = ctx.LabInbox;
  const m = I.conversations([msg('R1', { kind: 'instruction', request_id: 'Q1', request_state: 'at_owner', needs_answer: true, body: '[request Q1 · decision · expires 18:00]\nWhich retention window?\n1. 30 days' })], {});
  assert.strictEqual(m.list[0].subject, 'Which retention window?');
  assert.strictEqual(m.list[0].waiting, true);
});

test('the filter keeps All, Waiting on you, Unread and the search; the digest shows only in All without a search', () => {
  const { ctx } = harness({ messages: () => [] });
  const I = ctx.LabInbox;
  const list = I.conversations([
    msg('A', { thread_id: 'A', body: 'Retry timer cleared', unread: true, state: 'replied' }),
    msg('B', { thread_id: 'B', body: 'PR #412 ready', from: S('W2', { handle: 'harbor-coordinator-1' }) }),
  ], {}).list;
  const ids = (xs) => xs.map((c) => c.id).join(',');
  assert.strictEqual(ids(I.shown(list, 'all', '')), 'A,B');
  assert.strictEqual(ids(I.shown(list, 'waiting', '')), 'B');
  assert.strictEqual(ids(I.shown(list, 'unread', '')), 'A');
  assert.strictEqual(ids(I.shown(list, 'all', 'RETRY')), 'A', 'in any case');
  assert.strictEqual(ids(I.shown(list, 'all', 'harbor 412')), 'B', 'every word, in the handle or the text');
  const notices = [msg('N', { from: SYSTEM })];
  assert.strictEqual(I.digestShown(notices, 'all', '', true), true);
  assert.strictEqual(I.digestShown(notices, 'waiting', '', true), false);
  assert.strictEqual(I.digestShown(notices, 'unread', '', true), false);
  assert.strictEqual(I.digestShown(notices, 'all', 'x', true), false);
  assert.strictEqual(I.digestShown(notices, 'all', '', false), false, 'notices_in_inbox off hides it');
  assert.strictEqual(I.digestShown([], 'all', '', true), false);
});

test('the desk opens the named conversation, else the first that waits, else the first', () => {
  const { ctx } = harness({ messages: () => [] });
  const I = ctx.LabInbox;
  const list = [{ id: 'A', waiting: false }, { id: 'B', waiting: true }, { id: 'C', waiting: true }];
  assert.strictEqual(I.opening(list, 'C').id, 'C');
  assert.strictEqual(I.opening(list, 'gone').id, 'B');
  assert.strictEqual(I.opening([{ id: 'A', waiting: false }], '').id, 'A');
  assert.strictEqual(I.opening([], ''), null);
});

test('a reply answers the newest message of the session, preferring one that waits', () => {
  const { ctx } = harness({ messages: () => [] });
  const I = ctx.LabInbox;
  const waiting = msg('W', { created_at: 10 });
  const replied = msg('R', { created_at: 20, state: 'replied' });
  const mine = msg('O', { created_at: 30, from: OWNER, to: S('W1') });
  assert.strictEqual(I.replyTarget([waiting, replied, mine]).id, 'W');
  assert.strictEqual(I.replyTarget([msg('R2', { state: 'replied', created_at: 5 }), replied]).id, 'R', 'else the newest');
  assert.strictEqual(I.replyTarget([mine]), null, 'the owner\'s own messages take no reply');
});

test('the address names the filter; the old unread=1 reads as Unread; else the one remembered', () => {
  const { ctx } = harness({ messages: () => [] });
  const I = ctx.LabInbox;
  assert.deepStrictEqual(JSON.parse(JSON.stringify(I.queryOf({ project: 'lumen', unread: '1' }, { show: 'waiting' }))), { project: 'lumen', show: 'unread' });
  assert.deepStrictEqual(JSON.parse(JSON.stringify(I.queryOf({}, { lane: 'W1', show: 'waiting' }))), { lane: 'W1', show: 'waiting' });
  assert.deepStrictEqual(JSON.parse(JSON.stringify(I.queryOf({ show: 'bogus', q: 'retry' }, {}))), { q: 'retry' });
});

test('the Inbox marks read only the conversation it opens, and the notices once their digest opens', async () => {
  const messages = [
    msg('N1', { from: SYSTEM, unread: true, created_at: 40 }),
    msg('A2', { thread_id: 'A', unread: true, created_at: 30, state: 'replied' }),
    msg('B1', { thread_id: 'B', unread: true, created_at: 20 }),
    msg('A1', { thread_id: 'A', unread: true, created_at: 10, state: 'replied' }),
  ];
  const h = harness({ messages: () => messages });
  h.ctx.LabInbox.inboxView(h.host, {});
  await tick();
  const flat = () => h.read.map((ids) => ids.join('+')).join('|');
  assert.ok(/(^|\|)B1($|\|)/.test(flat()), 'the conversation that waits opens, and its message is read: ' + flat());
  assert.ok(!/A1|A2|N1/.test(flat()), 'the rows only named are not read: ' + flat());
  const rows = h.host.byClass('ib-row');
  assert.strictEqual(rows.map((r) => r.attrs['data-thread']).join(), 'A,B');
  assert.ok(rows[1].classList.contains('active'));
  // Open A from its row.
  rows[0].listeners.click[0]({ preventDefault() {} });
  await tick();
  assert.ok(/A2\+A1|A1\+A2/.test(flat()), 'opening A reads its messages: ' + flat());
  assert.ok(/thread=A/.test(h.ctx.location.hash), 'the address names it: ' + h.ctx.location.hash);
  assert.ok(!/N1/.test(flat()), 'the notices are not read while the digest is closed');
  const head = h.host.byClass('ib-digest-head')[0];
  assert.ok(head, 'the digest is at the end of All');
  head.click();
  await tick();
  assert.ok(/N1/.test(flat()), 'opening the digest reads the notices: ' + flat());
});

test('the digest is absent while notices_in_inbox is off, and from Waiting on you', async () => {
  const messages = [msg('N1', { from: SYSTEM }), msg('B1', { thread_id: 'B' })];
  const off = harness({ messages: () => messages, notices: false });
  off.ctx.LabInbox.inboxView(off.host, {});
  await tick();
  assert.strictEqual(off.host.byClass('ib-digest').length, 0);
  const on = harness({ messages: () => messages });
  on.ctx.LabInbox.inboxView(on.host, { show: 'waiting' });
  await tick();
  assert.strictEqual(on.host.byClass('ib-digest').length, 0);
  assert.strictEqual(on.host.byClass('ib-row').length, 1);
});

test('the conversation the address names stays open once the inbox is read, though another waits', async () => {
  const messages = [msg('B1', { thread_id: 'B', created_at: 20 }), msg('A1', { thread_id: 'A', created_at: 10, state: 'replied' })];
  const h = harness({ messages: () => messages, slow: true }); // the projects and sessions answer before the inbox
  h.ctx.LabInbox.inboxView(h.host, { thread: 'A' });
  await new Promise((r) => setTimeout(r, 20));
  await tick();
  const active = h.host.byClass('ib-row').filter((r) => r.classList.contains('active')).map((r) => r.attrs['data-thread']);
  assert.strictEqual(active.join(), 'A');
  assert.ok(/thread=A/.test(h.ctx.location.hash), h.ctx.location.hash);
});

test('a row\'s snippet is the latest message without the line that names the conversation', () => {
  const { ctx } = harness({ messages: () => [] });
  const I = ctx.LabInbox;
  assert.strictEqual(I.snippetOf({ body: 'Backfill: 6 of 30 hours done\n\nAt 6 of 30 hours, `no` errors.' }, 'Backfill: 6 of 30 hours done'), 'At 6 of 30 hours, no errors.');
  assert.strictEqual(I.snippetOf({ body: 'One line only' }, 'One line only'), 'One line only', 'a message of one line keeps it');
  assert.strictEqual(I.snippetOf({ body: 'Done: five rows\nv2 attached' }, 'Loading state'), 'Done: five rows v2 attached');
  assert.strictEqual(I.snippetOf({ request_id: 'Q1', body: '[request Q1 · decision · expires 18:00]\nWhich window?\n1. 30 days' }, 'Which window?'), '1. 30 days', 'no request header');
});

test('a conversation names its session by the handle, not the title the party carries', () => {
  const { ctx } = harness({ messages: () => [] });
  const m = ctx.LabInbox.conversations([msg('A', { from: S('W1', { name: 'Search index in WebAssembly', handle: undefined }) })],
    { sessions: { W1: { lane_id: 'W1', handle: 'quill-worker-7' } } });
  assert.strictEqual(m.list[0].party.handle, 'quill-worker-7');
  assert.ok(ctx.LabInbox.matches(m.list[0], 'quill-worker'), 'the search finds it by the handle');
});
