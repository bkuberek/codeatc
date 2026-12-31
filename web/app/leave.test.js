'use strict';
// Run with `node --test web/app`. A view the owner leaves before its first read answers starts no live work: no pane
// stream, no live watch, no timer or listener of a panel built from that answer (console-api.md, "Leaving a page").
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

// A tiny document with what the pages draw with: elements, classes, attributes and events.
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
      this.nodeType = 1; this.tagName = tag.toUpperCase(); this.attrs = {}; this.listeners = {}; this.className = ''; this.disabled = false; this.value = ''; this.style = { setProperty() {} };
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
    get textContent() { return this.childNodes.map((c) => c.textContent).join(''); }
    set textContent(v) { this.childNodes = []; if (v !== '') this.appendChild(new Text(v)); }
    all(pred, out = []) { this.children.forEach((c) => { if (pred(c)) out.push(c); c.all(pred, out); }); return out; }
    insertBefore(n, ref) { if (n.parentNode) n.parentNode.removeChild(n); n.parentNode = this; const i = ref ? this.childNodes.indexOf(ref) : -1; if (i < 0) this.childNodes.push(n); else this.childNodes.splice(i, 0, n); return n; }
    querySelectorAll() { return []; }
    querySelector() { return null; }
    scrollIntoView() {}
    focus() {}
    remove() { if (this.parentNode) this.parentNode.removeChild(this); }
  }
  const body = new El('body');
  return {
    body, createElement: (t) => new El(t), createTextNode: (t) => new Text(t), createDocumentFragment: () => new El('#fragment'),
    createElementNS: (ns, t) => new El(t), activeElement: null,
    getElementById(id) { return body.all((e) => e.attrs.id === id)[0] || null; },
  };
}

// page makes a context with the tiny DOM, util.js and ui.js, and a Live.watch that counts the watches started and stopped.
function page() {
  const document = fakeDOM();
  const ctx = vm.createContext({ document, console, URL, Date, JSON, Object, Array, Promise, String, Math, setTimeout, clearTimeout, Set, Map });
  ctx.window = ctx;
  const run = (f) => vm.runInContext(fs.readFileSync(path.join(__dirname, f), 'utf8'), ctx, { filename: f });
  for (const f of ['util.js', 'ui.js']) run(f);
  const live = { started: 0, stopped: 0 };
  ctx.LabLive = { watch: () => { live.started++; let on = true; return () => { if (on) { on = false; live.stopped++; } }; } };
  const host = document.createElement('main');
  document.body.appendChild(host);
  return { document, ctx, run, live, host };
}
const settle = async () => { for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r)); };

// --- the pane view ---

function paneView() {
  const p = page();
  const streams = [];
  class FakeEventSource {
    constructor(url) { this.url = url; this.readyState = 1; this.closed = false; streams.push(this); }
    addEventListener() {}
    close() { this.closed = true; this.readyState = 2; }
  }
  FakeEventSource.CLOSED = 2;
  p.ctx.EventSource = FakeEventSource;
  let land;
  p.ctx.LabAPI = {
    sessionDetail: () => new Promise((r) => { land = r; }),
    paneURL: (lane) => '/v1/sessions/' + lane + '/pane',
  };
  p.run('pane.js');
  const stop = p.ctx.LabPane.paneView(p.host, { lane: 'LANE-A' });
  const detail = () => land({ session: { lane_id: 'LANE-A', handle: 'alpha-1', name: 'w', machine_name: 'alpha', kind: 'managed', state: 'working' } });
  return { stop, detail, open: () => streams.filter((s) => !s.closed) };
}

test('leaving the pane view before the session is read opens no pane stream', async () => {
  const v = paneView();
  v.stop(); // the owner leaves while GET /v1/sessions/{lane} is still out
  v.detail();
  await settle();
  assert.strictEqual(v.open().length, 0, v.open().length + ' pane stream(s) open after the view was left: ' + v.open().map((s) => s.url).join(', '));
});

test('leaving the pane view after the session is read closes its pane stream', async () => {
  const v = paneView();
  v.detail();
  await settle();
  assert.strictEqual(v.open().length, 1, 'the pane stream opens once the session is read');
  v.stop();
  assert.strictEqual(v.open().length, 0);
});

// --- the session page ---

function sessionView() {
  const p = page();
  p.run('selection.js');
  let land;
  p.ctx.LabAPI = {
    machines: () => Promise.resolve({ machines: [] }), projects: () => Promise.resolve({ projects: [] }),
    sessionDetail: () => new Promise((r) => { land = r; }),
    eventsFor: () => Promise.resolve([]),
    threads: () => Promise.resolve({ threads: [] }),
  };
  p.ctx.LabLaunch = { resumeLinks: () => null, optionsFacts: () => [], resumeHereState: () => ({ shown: false }) };
  p.ctx.LabOverride = { launchedOver: () => '' };
  p.ctx.LabPlace = require(path.join(__dirname, 'place.js'));
  for (const f of ['messages.js', 'sessions.js']) p.run(f);
  const stop = p.ctx.LabSessions.sessionView(p.host, { lane: 'L1' });
  const detail = () => land({ session: { lane_id: 'L1', state: 'idle', machine_id: 'M1', machine_name: 'alpha', provider: 'claude', kind: 'managed', role: 'driven' }, generations: [] });
  return { stop, detail, live: p.live, host: p.host };
}

test('leaving a session page before its first read starts no Messages panel watch', async () => {
  const v = sessionView();
  await settle();
  v.stop(); // the owner navigates away (app.js render calls the view's stop)
  v.detail();
  await settle();
  assert.strictEqual(v.live.started - v.live.stopped, 0, 'live watches left running: started ' + v.live.started + ', stopped ' + v.live.stopped);
  assert.strictEqual(v.host.all((e) => e.tagName === 'H1').length, 0, 'the page drew after it was left');
});

test('leaving a session page after its first read stops its watches', async () => {
  const v = sessionView();
  await settle();
  v.detail();
  await settle();
  assert.ok(v.live.started >= 2, 'the page and its Messages panel watch once read: ' + v.live.started);
  v.stop();
  assert.strictEqual(v.live.started - v.live.stopped, 0);
});

// --- the project page ---

function projectView() {
  const p = page();
  const made = { stats: 0, browse: 0, messagesStopped: 0 };
  let land;
  p.ctx.localStorage = { getItem: () => 'files', setItem() {} }; // the Files tab is remembered
  p.ctx.LabAPI = {
    project: () => new Promise((r) => { land = r; }),
    sessions: () => Promise.resolve({ sessions: [] }),
    approvals: () => Promise.resolve({ approvals: [] }),
    eventsFor: () => Promise.resolve([]),
    launchQueue: () => Promise.resolve({ entries: [] }),
  };
  const node = () => p.document.createElement('div');
  p.ctx.LabSessions = {
    context: () => Promise.resolve({ machines: [], projects: [], projectsById: {} }),
    sessionList: () => ({ node: node(), stop() {}, setContext() {} }),
  };
  p.ctx.LabMessages = { threadsPanel: () => ({ node: node(), stop() { made.messagesStopped++; } }) };
  p.ctx.LabLaunch = { queuePanel: () => null };
  p.ctx.LabControl = { approvalList: () => node() };
  p.ctx.LabRoles = { panel: () => node() };
  p.ctx.LabStats = { projectPanel: () => { made.stats++; return { node: node(), update() {}, stop() {} }; } };
  p.ctx.LabBrowse = { panel: () => { made.browse++; return { node: node(), update() {}, open() {}, show() {}, hide() {}, stop() {} }; } };
  p.run('projects.js');
  const stop = p.ctx.LabProjects.projectView(p.host, { id: 'P1', query: {} });
  const detail = () => land({ project: { id: 'P1', slug: 'example', name: 'Example', autonomy: 'supervised', max_workers: 1, subscription_ceiling_pct: 80, tracker_kind: 'none', memory_kind: 'none' } });
  return { stop, detail, made, live: p.live, host: p.host };
}

test('leaving a project page before its first read builds no Stats or Files panel', async () => {
  const v = projectView();
  v.stop();
  v.detail();
  await settle();
  assert.deepStrictEqual({ stats: v.made.stats, browse: v.made.browse }, { stats: 0, browse: 0 }, 'panels built after the page was left');
  assert.strictEqual(v.live.started - v.live.stopped, 0);
});

test('a project page read before it is left builds its Stats and Files panels once', async () => {
  const v = projectView();
  v.detail();
  await settle();
  assert.deepStrictEqual({ stats: v.made.stats, browse: v.made.browse }, { stats: 1, browse: 1 });
  v.stop();
  assert.strictEqual(v.live.started - v.live.stopped, 0);
});
