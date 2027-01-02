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
  const live = { started: 0, stopped: 0, refreshes: [] };
  ctx.LabLive = { watch: (opts, fn) => { live.started++; live.refreshes.push({ types: opts.types, fn }); let on = true; return () => { if (on) { on = false; live.stopped++; } }; } };
  const host = document.createElement('main');
  document.body.appendChild(host);
  return { document, ctx, run, live, host };
}
// landing makes a read the test answers by hand. The answer is delivered to the view's own callback in a later job, so
// delivered() says the view's chain took it, and settle waits on that condition, not on a count of turns.
function landing(name) {
  let resolve;
  const answer = new Promise((r) => { resolve = r; });
  const state = { name, delivered: false };
  const read = { then(ok, bad) { return answer.then((v) => { state.delivered = true; return ok ? ok(v) : v; }, bad); } };
  return { state, read, land: (v) => resolve(v) };
}
// settle waits until every given read's answer reached the view, then lets the jobs that follow it run: the stubs
// resolve at once, so the rest of the chain is promise jobs, which one turn of the event loop runs to the end.
const settle = async (...reads) => {
  const until = Date.now() + 5000;
  while (!reads.every((r) => r.state.delivered)) {
    if (Date.now() > until) assert.fail('the stubbed read ' + reads.find((r) => !r.state.delivered).state.name + ' was never taken by the view');
    await new Promise((r) => setImmediate(r));
  }
  await new Promise((r) => setImmediate(r));
};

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
  const read = landing('sessionDetail');
  p.ctx.LabAPI = {
    sessionDetail: () => read.read,
    paneURL: (lane) => '/v1/sessions/' + lane + '/pane',
  };
  p.run('pane.js');
  const stop = p.ctx.LabPane.paneView(p.host, { lane: 'LANE-A' });
  const detail = () => read.land({ session: { lane_id: 'LANE-A', handle: 'alpha-1', name: 'w', machine_name: 'alpha', kind: 'managed', state: 'working' } });
  return { stop, detail, read, open: () => streams.filter((s) => !s.closed) };
}

test('leaving the pane view before the session is read opens no pane stream', async () => {
  const v = paneView();
  v.stop(); // the owner leaves while GET /v1/sessions/{lane} is still out
  v.detail();
  await settle(v.read);
  assert.strictEqual(v.open().length, 0, v.open().length + ' pane stream(s) open after the view was left: ' + v.open().map((s) => s.url).join(', '));
});

test('leaving the pane view after the session is read closes its pane stream', async () => {
  const v = paneView();
  v.detail();
  await settle(v.read);
  assert.strictEqual(v.open().length, 1, 'the pane stream opens once the session is read');
  v.stop();
  assert.strictEqual(v.open().length, 0);
});

// --- the session page ---

function sessionView() {
  const p = page();
  p.run('selection.js');
  const read = landing('sessionDetail');
  p.ctx.LabAPI = {
    machines: () => Promise.resolve({ machines: [] }), projects: () => Promise.resolve({ projects: [] }),
    sessionDetail: () => read.read,
    eventsFor: () => Promise.resolve([]),
    threads: () => Promise.resolve({ threads: [] }),
  };
  p.ctx.LabLaunch = { resumeLinks: () => null, optionsFacts: () => [], resumeHereState: () => ({ shown: false }) };
  p.ctx.LabOverride = { launchedOver: () => '' };
  p.ctx.LabPlace = require(path.join(__dirname, 'place.js'));
  for (const f of ['messages.js', 'sessions.js']) p.run(f);
  const stop = p.ctx.LabSessions.sessionView(p.host, { lane: 'L1' });
  const detail = () => read.land({ session: { lane_id: 'L1', state: 'idle', machine_id: 'M1', machine_name: 'alpha', provider: 'claude', kind: 'managed', role: 'driven' }, generations: [] });
  return { stop, detail, read, live: p.live, host: p.host };
}

test('leaving a session page before its first read starts no Messages panel watch', async () => {
  const v = sessionView();
  await settle();
  v.stop(); // the owner navigates away (app.js render calls the view's stop)
  v.detail();
  await settle(v.read);
  assert.strictEqual(v.live.started - v.live.stopped, 0, 'live watches left running: started ' + v.live.started + ', stopped ' + v.live.stopped);
  assert.strictEqual(v.host.all((e) => e.tagName === 'H1').length, 0, 'the page drew after it was left');
});

test('leaving a session page after its first read stops its watches', async () => {
  const v = sessionView();
  await settle();
  v.detail();
  await settle(v.read);
  assert.ok(v.live.started >= 2, 'the page and its Messages panel watch once read: ' + v.live.started);
  v.stop();
  assert.strictEqual(v.live.started - v.live.stopped, 0);
});

// --- the project page ---

function projectView() {
  const p = page();
  const made = { stats: 0, browse: 0, messagesStopped: 0 };
  const read = landing('project');
  p.ctx.localStorage = { getItem: () => 'activity', setItem() {} }; // the Activity tab, with the Stats panel, is remembered
  p.ctx.LabAPI = {
    project: () => read.read,
    sessions: () => Promise.resolve({ sessions: [] }),
    approvals: () => Promise.resolve({ approvals: [] }),
    eventsFor: () => Promise.resolve([]),
    launchQueue: () => Promise.resolve({ entries: [] }),
    workSummaries: () => Promise.resolve({ summaries: [] }),
    projectStats: () => Promise.resolve({}),
    requests: () => Promise.resolve({ requests: [] }),
    inbox: () => Promise.resolve({ messages: [] }),
    settings: () => Promise.resolve({ settings: { time_zone: 'UTC' } }),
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
  p.run('project-page.js');
  p.run('project-overview.js');
  p.run('projects.js');
  const stop = p.ctx.LabProjects.projectView(p.host, { id: 'P1', query: {} });
  const detail = () => read.land({ project: { id: 'P1', slug: 'example', name: 'Example', autonomy: 'supervised', max_workers: 1, subscription_ceiling_pct: 80, tracker_kind: 'none', memory_kind: 'none' } });
  return { stop, detail, read, made, live: p.live, host: p.host };
}

test('leaving a project page before its first read builds no Stats or Files panel', async () => {
  const v = projectView();
  v.stop();
  v.detail();
  await settle(v.read);
  assert.deepStrictEqual({ stats: v.made.stats, browse: v.made.browse }, { stats: 0, browse: 0 }, 'panels built after the page was left');
  assert.strictEqual(v.live.started - v.live.stopped, 0);
});

test('a project page read before it is left builds its Stats and Files panels once', async () => {
  const v = projectView();
  v.detail();
  await settle(v.read);
  assert.deepStrictEqual({ stats: v.made.stats, browse: v.made.browse }, { stats: 1, browse: 1 });
  v.stop();
  assert.strictEqual(v.live.started - v.live.stopped, 0);
});


// projectPageKept opens the project page on a kept tab, with a Sessions read the test can fail. refresh() is the live
// watch's refresh; it resolves when the page has taken the answer.
function projectPageKept(tab) {
  const p = page();
  const state = { fail: false };
  const node = (cls) => { const n = p.document.createElement('div'); n.className = cls; return n; };
  const kept = { sessions: node('kept-sessions'), inbox: node('kept-inbox'), browse: node('kept-browse') };
  p.ctx.localStorage = { getItem: () => tab, setItem() {} };
  p.ctx.LabAPI = {
    project: () => Promise.resolve({ project: { id: 'P1', slug: 'example', name: 'Example', autonomy: 'supervised', max_workers: 1, subscription_ceiling_pct: 80, tracker_kind: 'none', memory_kind: 'none' } }),
    sessions: () => (state.fail ? Promise.reject(Object.assign(new Error('Bad Gateway'), { status: 502 })) : Promise.resolve({ sessions: [] })),
    approvals: () => Promise.resolve({ approvals: [] }),
    eventsFor: () => Promise.resolve([]),
    launchQueue: () => Promise.resolve({ entries: [] }),
    workSummaries: () => Promise.resolve({ summaries: [] }),
    projectStats: () => Promise.resolve({}),
    requests: () => Promise.resolve({ requests: [] }),
    inbox: () => Promise.resolve({ messages: [] }),
    settings: () => Promise.resolve({ settings: { time_zone: 'UTC' } }),
  };
  p.ctx.LabSessions = {
    context: () => Promise.resolve({ machines: [], projects: [], projectsById: {} }),
    sessionList: () => ({ node: kept.sessions, stop() {}, hide() {}, setContext() {} }),
  };
  p.ctx.LabMessages = { threadsPanel: () => ({ node: kept.inbox, stop() {} }) };
  p.ctx.LabLaunch = { queuePanel: () => null };
  p.ctx.LabControl = { approvalList: () => node('') };
  p.ctx.LabRoles = { panel: () => node('') };
  p.ctx.LabStats = { projectPanel: () => ({ node: node(''), update() {}, stop() {} }) };
  p.ctx.LabBrowse = { panel: () => ({ node: kept.browse, update() {}, open() {}, show() {}, hide() {}, stop() {} }) };
  p.run('project-page.js');
  p.run('project-overview.js');
  p.run('projects.js');
  const stop = p.ctx.LabProjects.projectView(p.host, { id: 'P1', query: {} });
  const errors = () => p.host.all((e) => e.tagName === 'P' && e.className === 'error').length;
  const shown = (n) => p.host.contains(n);
  const refresh = () => p.live.refreshes.filter((w) => w.types.includes('session.'))[0].fn();
  return { p, state, kept, stop, refresh, errors, shown };
}

for (const [tab, key] of [['sessions', 'sessions'], ['inbox', 'inbox'], ['files', 'browse']]) {
  test('the ' + tab + ' tab shows its panel again when a refresh succeeds after one that failed', async () => {
    const v = projectPageKept(tab);
    const until = Date.now() + 5000;
    while (!v.shown(v.kept[key])) {
      if (Date.now() > until) assert.fail('the ' + tab + ' panel was never drawn');
      await new Promise((r) => setImmediate(r));
    }
    assert.strictEqual(v.errors(), 0);

    v.state.fail = true; // the console restarts: the refresh's read answers 502
    await v.refresh();
    assert.strictEqual(v.errors(), 1, 'the failed refresh shows its error');
    assert.strictEqual(v.shown(v.kept[key]), false);

    v.state.fail = false;
    await v.refresh();
    assert.strictEqual(v.errors(), 0, 'the error stays after the next refresh succeeded');
    assert.ok(v.shown(v.kept[key]), 'the ' + tab + ' panel is back after the next refresh succeeded');
    v.stop();
  });
}

// --- the machine page ---

function machineView() {
  const p = page();
  const made = { health: 0, stats: 0, accounts: 0, checkouts: 0, stopped: 0 };
  const read = landing('machine');
  const node = () => p.document.createElement('div');
  p.ctx.LabAPI = {
    machine: () => read.read,
    sessions: () => Promise.resolve({ sessions: [] }),
    terminals: () => Promise.resolve({ terminals: [] }),
    consoleInfo: () => Promise.resolve({ version: '1.0.0' }),
    launchQueue: () => Promise.resolve({ entries: [] }),
  };
  p.ctx.LabSessions = { context: () => Promise.resolve({ machines: [], projects: [], projectsById: {} }) };
  p.ctx.LabHealth = { machinePanel: () => { made.health++; return { node: node(), update() {}, stop() { made.stopped++; } }; } };
  p.ctx.LabStats = { machinePanel: () => { made.stats++; return { node: node(), update() {}, stop() { made.stopped++; } }; } };
  p.ctx.LabAccounts = { panel: () => { made.accounts++; return { node: node(), update() {}, stop() { made.stopped++; } }; } };
  p.ctx.LabCheckouts = { machinePanel: () => { made.checkouts++; return { node: node(), update() {} }; } };
  p.ctx.LabLaunch = { queuePanel: () => null };
  p.run('machines.js');
  const stop = p.ctx.LabMachines.machineView(p.host, { id: 'M1' });
  const detail = () => read.land({ machine: { id: 'M1', name: 'alpha', status: 'reachable', allow_workers: true, effective_worker_cap: 2, capacity_available: true, created_at: '2026-01-01T00:00:00Z' } });
  return { stop, detail, read, made, live: p.live, host: p.host };
}

test('leaving a machine page before its first read builds no Health or Stats panel', async () => {
  const v = machineView();
  v.stop(); // the owner leaves while GET /v1/machines/{id} is still out
  v.detail();
  await settle(v.read);
  assert.deepStrictEqual(v.made, { health: 0, stats: 0, accounts: 0, checkouts: 0, stopped: 0 }, 'panels built after the page was left');
  assert.strictEqual(v.live.started - v.live.stopped, 0, 'live watches left running');
  assert.strictEqual(v.host.all((e) => e.tagName === 'H1' && e.textContent === 'alpha').length, 0, 'the page drew after it was left');
});

test('a machine page read before it is left builds its panels once and stops them', async () => {
  const v = machineView();
  v.detail();
  await settle(v.read);
  assert.deepStrictEqual({ health: v.made.health, stats: v.made.stats }, { health: 1, stats: 1 });
  v.stop();
  assert.strictEqual(v.made.stopped, 2, 'the Health and Stats panels stop with the page');
  assert.strictEqual(v.live.started - v.live.stopped, 0);
});
