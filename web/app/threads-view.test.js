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
const tick = async (n = 5) => { for (let i = 0; i < n; i++) await new Promise((r) => setImmediate(r)); };
function harness() {
  const document = fakeDOM();
  const ctx = vm.createContext({ document, console, URL, Date, JSON, Object, Array, Promise, String, Math, setTimeout, clearTimeout, Set, Map });
  ctx.window = ctx;
  ctx.localStorage = { getItem: () => null, setItem: () => {} };
  ctx.location = { hash: '#/threads' };
  ctx.history = { state: null, replaceState: (s, t, hsh) => { ctx.location.hash = hsh; } };
  const run = (f) => vm.runInContext(fs.readFileSync(path.join(W, f), 'utf8'), ctx, { filename: f });
  for (const f of ['util.js', 'ui.js', 'selection.js']) run(f);
  const asked = [];
  ctx.LabLive = { watch: (opts, fn) => { ctx.liveRefresh = fn; return () => {}; } };
  ctx.LabAPI = {
    projects: () => Promise.resolve({ projects: [{ id: 'PA', slug: 'alpha-proj' }, { id: 'PB', slug: 'beta-proj' }] }),
    sessions: () => Promise.resolve({ sessions: [] }),
    threads: (p) => new Promise((res) => asked.push({ p: JSON.parse(JSON.stringify(p)), res })),
  };
  ctx.LabPlace = require(path.join(W, 'place.js'));
  run('messages.js');
  const host = document.createElement('main');
  document.body.appendChild(host);
  return { document, ctx, asked, host };
}
const thread = (id, project) => ({ thread_id: id, messages: 1, last_at: 1, root: { body: project + ' thread ' + id, from: { kind: 'session', name: 's' }, to: { kind: 'owner', name: 'owner' } } });
const rows = (host) => host.byTag('a').map((a) => a.textContent).filter((t) => / thread /.test(t));
const button = (host, text) => host.byTag('button').find((b) => b.textContent === text);

test('threads: "Older threads" of the old filter lands after a filter change and is appended to the new filter\'s list', async () => {
  const { ctx, asked, host } = harness();
  ctx.LabMessages.threadsView(host, { project: 'alpha-proj' });
  await tick();
  asked[0].res({ threads: [thread('A1', 'alpha')], next: 'c1' });          // first page of alpha-proj
  await tick();
  button(host, 'Older threads').click();                                      // asks alpha-proj's page 2
  await tick();
  const select = host.byTag('select').find((s) => s.getAttribute('aria-label') === 'Project');
  select.value = 'beta-proj'; select.fire('change');                          // the owner changes the filter
  await tick();
  assert.strictEqual(asked[1].p.project, 'alpha-proj'); assert.strictEqual(asked[1].p.cursor, 'c1');
  assert.strictEqual(asked.length, 2, 'reads run one at a time: beta waits for the older page');
  asked[1].res({ threads: [thread('A2', 'alpha')], next: 'c2' });             // alpha's older page lands after the change
  await tick();
  assert.strictEqual(asked[2].p.project, 'beta-proj');
  assert.strictEqual(asked[2].p.cursor, '');
  assert.strictEqual(asked[2].p.limit, 50, 'the new filter starts at one page');
  asked[2].res({ threads: [thread('B1', 'beta')] });                          // beta's first page
  await tick();
  assert.strictEqual(button(host, 'Older threads'), undefined, 'alpha\'s cursor is not kept');
  assert.deepStrictEqual(rows(host), ['beta thread B1'], 'threads shown under the beta-proj filter: ' + JSON.stringify(rows(host)));
});

test('threads: a live refresh asks for every thread the view has loaded', async () => {
  const { ctx, asked, host } = harness();
  ctx.LabMessages.threadsView(host, {});
  await tick();
  const page = (from, n) => Array.from({ length: n }, (_, i) => thread('T' + (from + i), 'p'));
  asked[0].res({ threads: page(0, 50), next: 'c1' });
  await tick();
  button(host, 'Older threads').click();
  await tick();
  asked[1].res({ threads: page(50, 10), next: 'c2' });
  await tick();
  ctx.liveRefresh();
  await tick();
  assert.strictEqual(asked[2].p.limit, 60);
  assert.strictEqual(asked[2].p.cursor, '');
});

test('threads: a refresh asked while an older page reads waits for it', async () => {
  const { ctx, asked, host } = harness();
  ctx.LabMessages.threadsView(host, {});
  await tick();
  asked[0].res({ threads: [thread('A1', 'p')], next: 'c1' });
  await tick();
  button(host, 'Older threads').click();
  await tick();
  ctx.liveRefresh();
  await tick();
  assert.strictEqual(asked.length, 2, 'the refresh waits for the page');
  asked[1].res({ threads: [thread('A2', 'p')] });
  await tick();
  assert.strictEqual(asked.length, 3);
  assert.strictEqual(asked[2].p.limit, 50);
  asked[2].res({ threads: [thread('A1', 'p'), thread('A2', 'p')] });
  await tick();
  assert.deepStrictEqual(rows(host), ['p thread A1', 'p thread A2']);
});
