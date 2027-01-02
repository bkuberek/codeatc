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
    createElementNS: (ns, t) => new El(t), activeElement: null, addEventListener() {}, removeEventListener() {},
    getElementById(id) { return body.all((e) => e.attrs.id === id)[0] || null; },
  };
}

// load runs the UI's own files in a context that has the tiny DOM, and answers the Inbox. opts.hold names the calls
// (inbox, thread, send) whose answers wait in h.held[name] until the test releases them, so the order of answers is
// the test's, never a timer's.
const W = __dirname;
const tick = async (n = 8) => { for (let i = 0; i < n; i++) await new Promise((r) => setImmediate(r)); };
// until waits for a condition, a turn of the event loop at a time.
async function until(cond, what) {
  for (let i = 0; i < 1000; i++) { if (cond()) return; await new Promise((r) => setImmediate(r)); }
  assert.fail('never: ' + what);
}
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
  const read = [], threadCalls = [], sends = [], uploads = [];
  const hold = new Set(opts.hold || []);
  const held = { inbox: [], thread: [], send: [] };
  const answer = (name, value) => {
    if (!hold.has(name)) return Promise.resolve(value());
    return new Promise((resolve, reject) => held[name].push({ release: () => resolve(value()), refuse: (e) => reject(e || new Error('refused')) }));
  };
  ctx.LabLive = { watch: (o, fn) => { ctx.liveRefresh = fn; return () => {}; } };
  ctx.LabAPI = {
    attachmentURL: (id) => '/v1/attachments/' + id,
    projects: () => Promise.resolve({ projects: [{ id: 'P1', slug: 'lumen', name: 'Lumen' }] }),
    sessions: () => Promise.resolve({ sessions: [{ lane_id: 'W1', handle: 'alpha-worker-1', role: 'worker', project_id: 'P1', issue_ref: 'LUM-021', machine_name: 'alpha' }] }),
    settings: () => Promise.resolve({ settings: { notices_in_inbox: opts.notices !== false } }),
    inbox: () => answer('inbox', () => ({ messages: opts.messages().map((m) => Object.assign({}, m)), unread: 0 })),
    thread: (id) => { threadCalls.push(id); const at = opts.messages().filter((m) => m.thread_id === id).map((m) => Object.assign({}, m)).reverse(); return answer('thread', () => ({ thread_id: id, messages: at })); },
    markRead: (ids) => { read.push(ids.slice()); return opts.refuseRead ? Promise.reject(new Error('refused')) : Promise.resolve({}); },
    uploadAttachment: (f) => { uploads.push(f.name); return Promise.resolve({ attachments: [{ id: 'U' + uploads.length }] }); },
    send: (to, body, replyTo, kind, ids) => { sends.push({ to, body, replyTo, kind, ids }); return answer('send', () => ({ message: { id: 'S' + sends.length } })); },
  };
  ctx.LabPlace = require(path.join(W, 'place.js'));
  run('messages.js');
  run('inbox.js');
  const host = document.createElement('main');
  document.body.appendChild(host);
  return { document, ctx, read, host, threadCalls, sends, uploads, held };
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
  const h = harness({ messages: () => messages, hold: ['inbox'] });
  h.ctx.LabInbox.inboxView(h.host, { thread: 'A' });
  // The projects and sessions answer before the inbox.
  await until(() => h.host.byTag('option').length === 2 && h.held.inbox.length === 1, 'the projects drawn while the inbox is read');
  h.held.inbox.shift().release();
  await until(() => h.host.byClass('ib-row').length === 2, 'the rows drawn');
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

// The DOM helpers of the tests below: the open pane, its composer, and the rows.
const paneOf = (h) => h.host.byClass('ib-thread')[0] || null;
const activeRows = (h) => h.host.byClass('ib-row').filter((r) => r.classList.contains('active')).map((r) => r.attrs['data-thread']);
const input = (h) => paneOf(h).byClass('ib-input')[0];
const submit = (h) => { const f = paneOf(h).byClass('ib-composer')[0]; f.listeners.submit[0]({ preventDefault() {} }); };
const typeReply = (h, text) => { input(h).value = text; };
const rowOf = (h, id) => h.host.byClass('ib-row').filter((r) => r.attrs['data-thread'] === id)[0];
const openRow = (h, id) => rowOf(h, id).listeners.click[0]({ preventDefault() {} });
const flat = (h) => h.read.map((ids) => ids.join('+')).join('|');

test('a pane draws the thread merged with the inbox\'s fresher messages, and marks read only what it drew', () => {
  const { ctx } = harness({ messages: () => [] });
  const I = ctx.LabInbox;
  const c = I.conversations([msg('B2', { thread_id: 'B', created_at: 30, unread: true }), msg('B1', { thread_id: 'B', created_at: 10, unread: false })], {}).list[0];
  const stale = { messages: [msg('B1', { thread_id: 'B', created_at: 10, unread: true }), msg('O1', { thread_id: 'B', from: OWNER, to: S('W1'), created_at: 20 })] };
  const all = I.paneMessages(c, stale);
  assert.strictEqual(all.map((m) => m.id).join(), 'B1,O1,B2', 'oldest first, the new message too');
  assert.strictEqual(all[0].unread, false, 'the inbox\'s copy wins');
  assert.strictEqual(I.replyTarget(all).id, 'B2');
  assert.strictEqual(I.drawnUnread(c, all).join(), 'B2');
  assert.strictEqual(I.drawnUnread(c, stale.messages).join(), '', 'a message not drawn is not read');
});

test('a cached thread that the inbox overtook never marks a new question read unseen, nor keeps the old reply target', async () => {
  const messages = [msg('B1', { thread_id: 'B', unread: true, created_at: 20, body: 'first question' }), msg('A1', { thread_id: 'A', unread: true, created_at: 10, body: 'about A' })];
  const h = harness({ messages: () => messages, hold: ['thread'] });
  h.ctx.LabInbox.inboxView(h.host, {});
  await until(() => h.held.thread.length === 1 && paneOf(h), 'B opens and its thread is read');
  h.held.thread.shift().release();
  await until(() => h.threadCalls.length === 1 && /B1/.test(flat(h)), 'B is read');
  openRow(h, 'A');
  await until(() => h.held.thread.length === 1, 'A\'s thread is read');
  h.held.thread.shift().release();
  await until(() => /A1/.test(flat(h)), 'A is read');
  // A new question in B, and a refresh while A is open; then B again, its thread's new read held.
  messages.unshift(msg('B2', { thread_id: 'B', unread: true, created_at: 30, body: 'second question' }));
  h.ctx.liveRefresh();
  await until(() => rowOf(h, 'B') && rowOf(h, 'B').classList.contains('unread'), 'B unread again');
  openRow(h, 'B');
  await until(() => h.held.thread.length >= 1, 'B\'s cached thread is read again');
  assert.ok(paneOf(h).textContent.includes('second question'), 'the pane draws the new question from the inbox: ' + paneOf(h).textContent);
  assert.ok(/(^|\|)B2($|\|)/.test(flat(h)), 'drawn, it is read: ' + flat(h));
  typeReply(h, 'Answer to the second');
  submit(h);
  await until(() => h.sends.length === 1, 'the reply is sent');
  assert.strictEqual(h.sends[0].replyTo, 'B2', 'the reply answers the new question, not the cached thread\'s');
  h.held.thread.splice(0).forEach((x) => x.release());
});

test('a search that leaves the open conversation out opens the one it shows, and the reply goes there; an empty search clears the pane', async () => {
  const messages = [msg('B1', { thread_id: 'B', created_at: 20, body: 'only in bravo' }), msg('A1', { thread_id: 'A', created_at: 10, body: 'about alpha' })];
  const h = harness({ messages: () => messages });
  h.ctx.LabInbox.inboxView(h.host, { thread: 'A' });
  await until(() => paneOf(h) && paneOf(h).attrs['data-thread'] === 'A', 'A open');
  const search = h.host.byTag('input').filter((i) => i.attrs.type === 'search')[0];
  search.value = 'bravo';
  search.fire('input');
  await tick();
  assert.strictEqual(activeRows(h).join(), 'B');
  assert.strictEqual(paneOf(h).attrs['data-thread'], 'B', 'the pane is the highlighted row\'s');
  assert.ok(/thread=B/.test(h.ctx.location.hash), 'the address follows: ' + h.ctx.location.hash);
  typeReply(h, 'to bravo');
  submit(h);
  await until(() => h.sends.length === 1, 'sent');
  assert.strictEqual(h.sends[0].replyTo, 'B1');
  search.value = 'nothing matches this';
  search.fire('input');
  await tick();
  assert.strictEqual(activeRows(h).join(), '');
  assert.strictEqual(paneOf(h), null, 'no row, no pane');
  assert.strictEqual(h.host.byClass('ib-pane-empty').length, 1);
});

test('a refresh keeps the composer\'s files, its text and a send in flight; the draft goes once the console took it', async () => {
  const messages = [msg('B1', { thread_id: 'B', created_at: 20 })];
  const h = harness({ messages: () => messages, hold: ['send'] });
  h.ctx.LabInbox.inboxView(h.host, {});
  await until(() => paneOf(h) && h.threadCalls.length === 1, 'B open');
  const file = paneOf(h).byTag('input').filter((i) => i.attrs.type === 'file')[1];
  file.files = [{ name: 'shot.png', size: 10, type: 'image/png' }];
  file.fire('change');
  typeReply(h, 'Looks good');
  assert.strictEqual(paneOf(h).byClass('attach-chip').length, 1);
  const form = paneOf(h).byClass('ib-composer')[0];
  // A refresh with a change in the thread draws the pane again.
  messages.unshift(msg('B0', { thread_id: 'B', created_at: 25, body: 'one more' }));
  h.ctx.liveRefresh();
  await until(() => paneOf(h).textContent.includes('one more'), 'the pane redrawn');
  assert.strictEqual(paneOf(h).byClass('ib-composer')[0], form, 'the same composer');
  assert.strictEqual(paneOf(h).byClass('attach-chip').length, 1, 'the file stays');
  assert.strictEqual(input(h).value, 'Looks good');
  submit(h);
  await until(() => h.held.send.length === 1, 'the send is in flight');
  assert.strictEqual(paneOf(h).byClass('ib-send')[0].disabled, true);
  // Another refresh while it is in flight, and another press of Send: no second send.
  messages.unshift(msg('B3', { thread_id: 'B', created_at: 26, body: 'and another' }));
  h.ctx.liveRefresh();
  await until(() => paneOf(h).textContent.includes('and another'), 'redrawn in flight');
  submit(h);
  await tick();
  assert.strictEqual(h.sends.length, 1, 'one send');
  assert.strictEqual(input(h).value, 'Looks good', 'the draft stays until the console takes it');
  h.held.send.shift().release();
  await until(() => input(h).value === '', 'the draft goes');
  assert.strictEqual(paneOf(h).byClass('attach-chip').length, 0);
  assert.strictEqual(h.sends[0].ids.join(), 'U1', 'the file went with it');
  assert.strictEqual(h.uploads.length, 1);
  assert.strictEqual(paneOf(h).byClass('ib-send')[0].disabled, false);
});

test('a refused send keeps the draft and its files, and Send again', async () => {
  const messages = [msg('B1', { thread_id: 'B', created_at: 20 })];
  const h = harness({ messages: () => messages, hold: ['send'] });
  h.ctx.LabInbox.inboxView(h.host, {});
  await until(() => paneOf(h), 'B open');
  typeReply(h, 'Try this');
  submit(h);
  await until(() => h.held.send.length === 1, 'in flight');
  h.held.send.shift().refuse();
  await until(() => !paneOf(h).byClass('ib-send')[0].disabled, 'Send again');
  assert.strictEqual(input(h).value, 'Try this');
});

test('a read the console took shows at once in the rows, the counts and the filter, and stays through an older inbox read', async () => {
  const messages = [msg('B1', { thread_id: 'B', unread: true, created_at: 20 }), msg('A1', { thread_id: 'A', unread: true, created_at: 10 })];
  const h = harness({ messages: () => messages }); // the inbox keeps answering them unread
  h.ctx.LabInbox.inboxView(h.host, { show: 'unread' });
  const lede = () => h.host.byClass('ib-lede')[0].textContent;
  await until(() => lede() === '2 wait for you · 1 unread', 'B read at once: ' + lede());
  assert.ok(!rowOf(h, 'B').classList.contains('unread'));
  assert.strictEqual(activeRows(h).join(), 'B', 'the open conversation stays in Unread');
  assert.strictEqual(flat(h), 'B1', 'and nothing opens by itself after it');
  h.ctx.liveRefresh();
  await tick();
  assert.strictEqual(lede(), '2 wait for you · 1 unread', 'an inbox read that says unread does not undo it');
  assert.strictEqual(flat(h), 'B1', 'nor reads it again');
  openRow(h, 'A');
  await until(() => lede() === '2 wait for you · 0 unread', 'A read');
  assert.strictEqual(h.host.byClass('ib-row').map((r) => r.attrs['data-thread']).join(), 'A', 'B leaves Unread once another opens');
});

test('a read the console refused stays unread', async () => {
  const messages = [msg('B1', { thread_id: 'B', unread: true, created_at: 20 })];
  const h = harness({ messages: () => messages, refuseRead: true });
  h.ctx.LabInbox.inboxView(h.host, {});
  await until(() => h.read.length === 1, 'tried');
  await tick();
  assert.strictEqual(h.host.byClass('ib-lede')[0].textContent, '1 wait for you · 1 unread');
  assert.ok(rowOf(h, 'B').classList.contains('unread'));
});

// fileLinkStub stands for browse.js's pathText: each word of a body is a file link that the test answers later, as the
// console's answer to a click comes later (the file is missing), and that then stands as a note where the link stood.
function fileLinkStub(h) {
  const links = {};
  h.ctx.LabBrowse = {
    pathText: (text) => {
      const box = h.ctx.LabUtil.h('span');
      String(text).split(' ').forEach((word) => {
        const a = h.ctx.LabUtil.h('a', { class: 'md-file', text: word });
        a.addEventListener('click', () => { links[word].clicked = true; });
        links[word] = { a, clicked: false, missing: () => { const note = h.ctx.LabUtil.h('span', { class: 'file-not-found', text: word }); a.parentNode.insertBefore(note, a); a.remove(); } };
        box.appendChild(a);
      });
      return box;
    },
  };
  return links;
}

test('a file link\'s answer stays in the message when the bubble is drawn again for what arrived late (the session and its project)', async () => {
  const messages = [msg('B2', { thread_id: 'B', created_at: 30, body: 'second' }), msg('B1', { thread_id: 'B', created_at: 20, body: 'first' })];
  const h = harness({ messages: () => messages });
  const links = fileLinkStub(h);
  // The sessions and projects answer after the conversation is drawn, as they do when the console is busy.
  let arrive;
  const api = h.ctx.LabAPI, sessions = api.sessions;
  api.sessions = () => new Promise((resolve) => { arrive = () => resolve(sessions()); });
  h.ctx.LabInbox.inboxView(h.host, { thread: 'B' });
  await until(() => paneOf(h) && paneOf(h).byClass('md-file').length === 2 && arrive, 'the conversation drawn before its session is known');
  assert.strictEqual(paneOf(h).byClass('ib-context').length, 0, 'no project is known yet');
  // One link is answered before the late draw (its note is shown), the other after it (its click is in flight).
  links.first.a.click();
  links.first.missing();
  links.second.a.click();
  arrive();
  await until(() => paneOf(h).byClass('ib-context').length === 1, 'the late draw: the session\'s project is known');
  links.second.missing();
  const notes = paneOf(h).byClass('file-not-found').map((n) => n.textContent).sort().join();
  assert.strictEqual(notes, 'first,second', 'both answers stand in the drawn conversation: ' + paneOf(h).textContent);
  assert.strictEqual(paneOf(h).byClass('md-file').length, 0, 'no link is drawn again over an answer');
  assert.ok(links.second.clicked, 'the click reached the link');
});

test('a conversation page keeps its composer and a send in flight across a refresh', async () => {
  const messages = [msg('B1', { thread_id: 'B', created_at: 20, unread: true })];
  const h = harness({ messages: () => messages, hold: ['send'], desk: false });
  h.ctx.LabInbox.conversationView(h.host, { id: 'B' });
  await until(() => paneOf(h) && /B1/.test(flat(h)), 'the page drawn and read');
  typeReply(h, 'From the phone');
  submit(h);
  await until(() => h.held.send.length === 1, 'in flight');
  messages.unshift(msg('B2', { thread_id: 'B', created_at: 30, body: 'meanwhile' }));
  h.ctx.liveRefresh();
  await until(() => paneOf(h).textContent.includes('meanwhile'), 'redrawn');
  typeReply(h, 'From the phone'); // as a page drawn again with the old draft had it
  submit(h);
  await tick();
  assert.strictEqual(h.sends.length, 1);
  h.held.send.shift().release();
  await until(() => input(h).value === '', 'the draft goes');
});


test('a project Inbox panel reads only while active and resumes when selected', async () => {
  const { ctx } = harness(() => ({ messages: [] }));
  let active = false, reads = 0;
  ctx.LabAPI.threads = () => { reads++; return Promise.resolve({ threads: [] }); };
  const panel = ctx.LabMessages.threadsPanel({ project: 'P1' }, { active: () => active });
  assert.equal(reads, 0);
  await ctx.liveRefresh();
  assert.equal(reads, 0);
  active = true;
  await panel.reload();
  assert.equal(reads, 1);
  active = false;
  await ctx.liveRefresh();
  assert.equal(reads, 1);
  active = true;
  await panel.reload();
  assert.equal(reads, 2);
  panel.stop();
  await panel.reload();
  assert.equal(reads, 2);
});
