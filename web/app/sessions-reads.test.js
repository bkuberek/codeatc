'use strict';
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

// A tiny document with what the session list draws (the one inbox.test.js uses).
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
    addEventListener() {}, removeEventListener() {},
    body, createElement: (t) => new El(t), createTextNode: (t) => new Text(t), createDocumentFragment: () => new El('#fragment'),
    createElementNS: (ns, t) => new El(t), activeElement: null,
    getElementById(id) { return body.all((e) => e.attrs.id === id)[0] || null; },
  };
}

const tick = async (n = 6) => { for (let i = 0; i < n; i++) await new Promise((r) => setImmediate(r)); };

// harness loads the UI's own files with a GET /v1/sessions the test answers, one call at a time and in any order.
function harness(active) {
  const document = fakeDOM();
  const ctx = vm.createContext({ document, console, URL, Date, JSON, Object, Array, Promise, String, Math, setTimeout, clearTimeout, Set, Map, RegExp });
  ctx.window = ctx;
  ctx.localStorage = { getItem: () => null, setItem: () => {} };
  ctx.location = { hash: '#/sessions' };
  const run = (f) => vm.runInContext(fs.readFileSync(path.join(__dirname, f), 'utf8'), ctx, { filename: f });
  const calls = [];
  ctx.LabLive = { watch: (opts, fn) => { ctx.liveRefresh = fn; return () => {}; }, subscribe: () => () => {} };
  ctx.LabAPI = {
    machines: () => Promise.resolve({ machines: [] }),
    projects: () => Promise.resolve({ projects: [] }),
    sessions: (params) => new Promise((resolve, reject) => { calls.push({ params, resolve, reject }); }),
  };
  for (const f of ['util.js', 'ui.js', 'launch.js', 'radar.js', 'sessions.js']) run(f);
  ctx.LabPlace = require(path.join(__dirname, 'place.js'));
  const machines = [{ id: 'm-alpha', name: 'alpha', status: 'online' }, { id: 'm-beta', name: 'beta', status: 'online' }];
  const list = ctx.LabSessions.sessionList({ active, ctx: { machines, projects: [], projectsById: {} } });
  document.body.appendChild(list.node);
  return { ctx, calls, list, node: list.node };
}

function session(id, over) {
  return Object.assign({ id, lane_id: 'lane-' + id, name: id, title: 'title ' + id, machine_id: 'm-alpha', provider: 'claude', state: 'working', created_at: 1, updated_at: 1 }, over);
}
const drawn = (node) => node.textContent;

test('the session list applies only its latest read: an older answer with ended sessions does not come back over a newer one', async () => {
  const { calls, node } = harness();
  await tick();
  calls.shift().resolve({ sessions: [session('S1')] });
  await tick();
  const ended = node.all((e) => e.tagName === 'LABEL' && /Show ended/.test(e.textContent))[0].children[0];
  ended.checked = true; ended.fire('change');                                   // read A: live=0
  ended.checked = false; ended.fire('change');                                  // read B: live=1
  assert.strictEqual(calls.length, 2);
  const [a, b] = calls.splice(0);
  assert.deepStrictEqual([a.params.live, b.params.live], ['0', '1']);
  b.resolve({ sessions: [session('S1')] });
  await tick();
  a.resolve({ sessions: [session('S1'), session('S9', { state: 'ended' })] });   // A answers last
  await tick();
  assert.ok(/title S1/.test(drawn(node)), 'S1 is drawn');
  assert.ok(!/title S9/.test(drawn(node)), 'the ended S9 came back from the older read');
});

test('the session list applies only its latest read: an older answer for every machine does not come back over one machine', async () => {
  const { calls, node } = harness();
  await tick();
  calls.shift().resolve({ sessions: [session('S1'), session('S2', { machine_id: 'm-beta' })] });
  await tick();
  const machine = node.all((e) => e.tagName === 'SELECT' && e.attrs['aria-label'] === 'All machines')[0];
  // A fallback read starts for every machine, then the owner picks beta.
  calls.length = 0;
  machine.value = 'm-beta'; machine.fire('change');
  const beta = calls.shift();
  assert.strictEqual(beta.params.machine, 'm-beta');
  beta.resolve({ sessions: [session('S2', { machine_id: 'm-beta' })] });
  await tick();
  assert.ok(!/title S1/.test(drawn(node)));
  // A failure of an older read does not replace the list with an error either.
  machine.value = ''; machine.fire('change');
  machine.value = 'm-beta'; machine.fire('change');
  const [all, beta2] = calls.splice(0);
  beta2.resolve({ sessions: [session('S2', { machine_id: 'm-beta' })] });
  await tick();
  all.reject(new Error('HTTP 502'));
  await tick();
  assert.ok(/title S2/.test(drawn(node)), 'S2 stays drawn after the older read fails');
  assert.ok(!/HTTP 502/.test(drawn(node)), 'the older read’s failure is not shown');
});


test('an inactive project session list reads only when selected and ignores live events after leaving', { timeout: 5000 }, async () => {
  let active = false;
  const { ctx, calls, list } = harness(() => active);
  while (!ctx.liveRefresh) await new Promise((resolve) => setImmediate(resolve));
  assert.equal(calls.length, 0);
  await ctx.liveRefresh();
  assert.equal(calls.length, 0);
  active = true;
  const refresh = list.reload();
  while (!calls.length) await new Promise((resolve) => setImmediate(resolve));
  assert.equal(calls.length, 1);
  calls.shift().resolve({ sessions: [] });
  await refresh;
  let answer;
  ctx.LabAPI.machines = () => new Promise((resolve) => { answer = resolve; });
  const pending = ctx.liveRefresh();
  active = false;
  answer({ machines: [] });
  await pending;
  assert.equal(calls.length, 0, 'a pending context answer cannot reload an inactive tab');
  await ctx.liveRefresh();
  assert.equal(calls.length, 0);
  list.stop();
});
