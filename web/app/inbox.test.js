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
const W = __dirname;
const tick = async (n = 6) => { for (let i = 0; i < n; i++) await new Promise((r) => setImmediate(r)); };
function harness(inboxAnswer) {
  const document = fakeDOM();
  const ctx = vm.createContext({ document, console, URL, Date, JSON, Object, Array, Promise, String, Math, setTimeout, clearTimeout, Set, Map, RegExp });
  ctx.window = ctx;
  ctx.localStorage = { getItem: () => null, setItem: () => {} };
  ctx.location = { hash: '#/inbox' };
  ctx.history = { state: null, replaceState: (s, t, hsh) => { ctx.location.hash = hsh; } };
  ctx.Event = function (t) { this.type = t; };
  ctx.dispatchEvent = () => {};
  const run = (f) => vm.runInContext(fs.readFileSync(path.join(W, f), 'utf8'), ctx, { filename: f });
  for (const f of ['util.js', 'ui.js', 'selection.js', 'markdown.js', 'files.js']) run(f);
  ctx.LabUI.toast = () => {};
  const read = [], inboxCalls = [];
  ctx.LabLive = { watch: (opts, fn) => { ctx.liveRefresh = fn; return () => {}; } };
  ctx.LabAPI = {
    attachmentURL: (id) => '/v1/attachments/' + id,
    projects: () => Promise.resolve({ projects: [] }),
    sessions: () => Promise.resolve({ sessions: [] }),
    inbox: (p) => { inboxCalls.push(p); return Promise.resolve(inboxAnswer()); },
    markRead: (ids) => { read.push(ids.slice()); return Promise.resolve({}); },
  };
  ctx.LabPlace = require(path.join(W, 'place.js'));
  run('messages.js');
  const host = document.createElement('main');
  document.body.appendChild(host);
  return { document, ctx, read, host };
}
const S = (id) => ({ kind: 'session', id, name: id });
const OWNER = { kind: 'owner', id: 'owner', name: 'owner' };
function msg(id, over) { return Object.assign({ id, thread_id: id, from: S('W1'), to: OWNER, kind: 'notice', body: 'body ' + id, state: 'admitted', created_at: 1, updated_at: 1 }, over); }

test('the inbox marks read only what it shows: under "Only what waits for me" a hidden notice stays unread', async () => {
  let messages = [msg('C1', { from: S('COORD'), kind: 'instruction', needs_answer: true })];
  const { ctx, read, host } = harness(() => ({ messages, unread: messages.filter((m) => m.unread).length }));
  ctx.LabMessages.inboxView(host, {});
  await tick();
  const toggle = host.byTag('input').find((i) => i.attrs.type === 'checkbox' && !i.attrs['aria-label']);
  toggle.checked = true; toggle.fire('change');                               // "Only what waits for me"
  // A worker's notice arrives; it does not wait for the owner, so this view does not show it.
  messages = [msg('N1', { unread: true }), messages[0]];
  ctx.liveRefresh();
  await tick();
  const shownText = host.byClass('message').map((c) => c.textContent).join('|');
  assert.ok(!/body N1/.test(shownText), 'N1 is not shown');
  assert.deepStrictEqual(read, [], 'marked read without being shown: ' + JSON.stringify(read));
});

test('the inbox marks a hidden notice read once "Only what waits for me" is turned off and it shows', async () => {
  const messages = [msg('C1', { from: S('COORD'), kind: 'instruction', needs_answer: true }), msg('N1', { unread: true })];
  const { ctx, read, host } = harness(() => ({ messages, unread: messages.filter((m) => m.unread).length }));
  ctx.LabMessages.inboxView(host, {});
  await tick();
  assert.deepStrictEqual(read, [['N1']], 'the first read shows N1 and marks it');
  read.length = 0;
  messages[1] = msg('N2', { unread: true });
  const toggle = host.byTag('input').find((i) => i.attrs.type === 'checkbox' && !i.attrs['aria-label']);
  toggle.checked = true; toggle.fire('change');
  ctx.liveRefresh();
  await tick();
  assert.deepStrictEqual(read, [], 'N2 is hidden, so it stays unread');
  toggle.checked = false; toggle.fire('change');
  await tick();
  assert.ok(/body N2/.test(host.byClass('message').map((c) => c.textContent).join('|')), 'N2 is shown');
  assert.deepStrictEqual(read, [['N2']], 'and marked read once shown');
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
