'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
function worker() {
  const listeners = {}, displays = [], opened = [];
  const self = { location: { origin: 'https://console.example.ts.net' }, addEventListener: (name, fn) => { listeners[name] = fn; },
    registration: { showNotification: (title, options) => { displays.push({ title, options }); return Promise.resolve(); } },
    clients: { matchAll: () => Promise.resolve([]), openWindow: url => { opened.push(url); return Promise.resolve(); } } };
  const context = vm.createContext({ self, URL, Response, console });
  vm.runInContext(fs.readFileSync(__dirname + '/sw.js', 'utf8'), context);
  return { context, listeners, displays, opened };
}
test('push displays a self-contained bounded body without API fetches', async () => {
  const w = worker(); let promise;
  w.listeners.push({ data: { json: () => ({ id: 'alpha', body: '界'.repeat(300), url: 'https://example.com/untrusted', actions: ['approve'] }) }, waitUntil: p => { promise = p; } });
  await promise;
  assert.equal(w.displays.length, 1);
  assert.equal(Array.from(w.displays[0].options.body).length, 240);
  assert.equal(w.displays[0].options.data.url, 'https://console.example.ts.net/');
  assert.equal(w.displays[0].options.tag, 'alpha');
  assert.equal(w.displays[0].options.actions, undefined);
});
test('an alert carries the brand icon and the monochrome badge', async () => {
  const w = worker(); let promise;
  w.listeners.push({ data: { json: () => ({ id: 'alpha', body: 'hello' }) }, waitUntil: p => { promise = p; } });
  await promise;
  assert.equal(w.displays[0].options.icon, '/ui/brand/icon-192.png');
  assert.equal(w.displays[0].options.badge, '/ui/brand/badge-96.png');
  for (const file of ['icon-192.png', 'badge-96.png']) assert.ok(fs.existsSync(__dirname + '/' + file), file);
});
test('notification navigation allows only canonical console routes', async () => {
  const w = worker();
  for (const raw of ['https://example.com/', '/v1/session', '/?token=example', '/#/approvals?next=https://example.com', 'javascript:alert(1)']) {
    assert.equal(vm.runInContext('safeNotificationURL(' + JSON.stringify(raw) + ')', w.context), 'https://console.example.ts.net/');
  }
  assert.equal(vm.runInContext('safeNotificationURL("/#/inbox")', w.context), 'https://console.example.ts.net/#/inbox');
  let closed = false, promise;
  w.listeners.notificationclick({ notification: { data: { url: '/#/approvals' }, close: () => { closed = true; } }, waitUntil: p => { promise = p; } });
  await promise;
  assert.equal(closed, true);
  assert.deepEqual(w.opened, ['https://console.example.ts.net/#/approvals']);
});
test('malformed push data does not show an alert', () => {
  const w = worker();
  w.listeners.push({ data: { json: () => { throw new Error('invalid'); } } });
  w.listeners.push({ data: { json: () => ({ body: 42, id: 'alpha' }) } });
  assert.equal(w.displays.length, 0);
});

test('project notification summary distinguishes inheritance from an explicit override', () => {
  const window = { LabUtil: {}, LabUI: {}, LabAPI: {} };
  vm.runInNewContext(fs.readFileSync(__dirname + '/notifications.js', 'utf8'), { window });
  const summary = window.LabNotifications.ruleSummary;
  assert.equal(summary({ rules: { global: { kinds: ['message'] } } }, 'alpha'), 'global defaults');
  assert.equal(summary({ rules: { global: {}, alpha: { kinds: [] } } }, 'alpha'), 'custom');
  assert.equal(summary({ rules: { global: {}, beta: { kinds: ['message'] } } }, 'alpha'), 'global defaults');
});

// attention loads notifications.js with a hidden document whose visibilitychange listeners and IntersectionObservers the
// test counts, and records the acknowledgements it posts.
function attention() {
  const listeners = new Set(), observers = [], posts = [];
  const document = {
    visibilityState: 'hidden',
    addEventListener: (t, fn) => { if (t === 'visibilitychange') listeners.add(fn); },
    removeEventListener: (t, fn) => { if (t === 'visibilitychange') listeners.delete(fn); },
  };
  class IntersectionObserver {
    constructor(cb) { this.cb = cb; this.live = true; observers.push(this); }
    observe(t) { this.target = t; }
    disconnect() { this.live = false; }
  }
  const window = { document, IntersectionObserver, innerHeight: 800, LabUtil: { h: () => ({}) }, LabUI: {},
    LabAPI: { notificationRequest: (method, path) => { posts.push(method + ' ' + path); return Promise.resolve({}); } } };
  vm.runInNewContext(fs.readFileSync(__dirname + '/notifications.js', 'utf8'), { window, Set, Map });
  const card = () => ({ isConnected: true, querySelector: () => null, getBoundingClientRect: () => ({ top: 100, bottom: 200 }) });
  return { window, document, listeners, observers, posts, card, live: () => observers.filter((o) => o.live).length };
}

test('each redraw of an unseen card replaces its attention observer and listener rather than adding one', () => {
  const a = attention();
  // The Approvals page redraws every card on each refresh: 90 refreshes are 30 minutes of its 20 s poll.
  for (let i = 0; i < 90; i++) {
    if (i) a.observers[i - 1].target.isConnected = false; // the previous card left the page
    a.window.LabNotifications.observeAttention(a.card(), 'request', 'R1');
  }
  assert.equal(a.listeners.size, 1, 'visibilitychange listeners: ' + a.listeners.size);
  assert.equal(a.live(), 1, 'live observers: ' + a.live());
  // Two different cards are watched side by side.
  a.window.LabNotifications.observeAttention(a.card(), 'approval', 'A1');
  assert.equal(a.listeners.size, 2);
  assert.equal(a.live(), 2);
});

test('a detached card releases its attention observer and listener on the next visibility change', () => {
  const a = attention();
  const card = a.card();
  a.window.LabNotifications.observeAttention(card, 'approval', 'A1');
  card.isConnected = false; // the page was left or the card removed
  a.document.visibilityState = 'visible';
  a.listeners.forEach((fn) => fn());
  assert.equal(a.listeners.size, 0);
  assert.equal(a.live(), 0);
  assert.deepEqual(a.posts, [], 'a detached card is not acknowledged');
});

test('a card in view of a visible page is acknowledged once and its watch released', async () => {
  const a = attention();
  a.document.visibilityState = 'visible';
  a.window.LabNotifications.observeAttention(a.card(), 'request', 'R2');
  a.observers[0].cb([{ isIntersecting: true }]);
  await new Promise((r) => setImmediate(r));
  assert.deepEqual(a.posts, ['POST /attention/request/R2']);
  assert.equal(a.listeners.size, 0);
  assert.equal(a.live(), 0);
  a.window.LabNotifications.observeAttention(a.card(), 'request', 'R2');
  assert.equal(a.observers.length, 1, 'an acknowledged card is not watched again');
});

// answering is a worker with Notification.maxActions and a fake console: reply answers each fetch, or throws for a
// network failure. The shade holds what showNotification showed, by tag.
function answering(maxActions, reply, timers = { setTimeout, clearTimeout }) {
  const listeners = {}, shade = new Map(), calls = [], opened = [];
  const self = { location: { origin: 'https://console.example.ts.net' }, addEventListener: (name, fn) => { listeners[name] = fn; },
    registration: { showNotification: (title, options) => { shade.set(options.tag, { title, options }); return Promise.resolve(); } },
    clients: { matchAll: () => Promise.resolve([]), openWindow: url => { opened.push(url); return Promise.resolve(); } } };
  if (maxActions !== undefined) self.Notification = { maxActions };
  const fetch = (path, init) => {
    calls.push({ path, init, body: JSON.parse(init.body) });
    const r = reply(path, init);
    if (r instanceof Promise) return r;
    if (r instanceof Error) return Promise.reject(r);
    return Promise.resolve({ ok: r.status >= 200 && r.status < 300, status: r.status, text: () => Promise.resolve(r.body ? JSON.stringify(r.body) : '') });
  };
  vm.runInContext(fs.readFileSync(__dirname + '/sw.js', 'utf8'), vm.createContext({ self, URL, Response, console, fetch, AbortController, setTimeout: timers.setTimeout, clearTimeout: timers.clearTimeout }));
  async function push(data) {
    let promise;
    listeners.push({ data: { json: () => data }, waitUntil: p => { promise = p; } });
    await promise;
    return shade.get(data.id);
  }
  async function press(tag, action) {
    let promise, closed = false;
    const shown = shade.get(tag);
    listeners.notificationclick({ action, notification: { tag, data: shown.options.data, close: () => { closed = true; } }, waitUntil: p => { promise = p; } });
    if (action) assert.equal(closed, false, "keep the alert while answering");
    await promise;
    assert.equal(closed, !action);
    return shade.get(tag);
  }
  return { push, press, calls, opened, shade };
}

const approval = { kind: 'approval', id: '01JAPPROVAL0000000000000000' };
const plain = v => JSON.parse(JSON.stringify(v));
const request = { kind: 'request', id: '01JREQUEST00000000000000000' };

test('an answerable alert shows Approve and Deny only where the browser shows two buttons', async () => {
  for (const [max, want] of [[2, ['approve', 'deny']], [3, ['approve', 'deny']], [1, []], [0, []], [undefined, []]]) {
    const w = answering(max, () => ({ status: 200 }));
    const shown = await w.push({ id: 'alpha', body: 'codeatc · coordinator · approval', answer: approval });
    assert.deepEqual(plain((shown.options.actions || []).map(a => a.action)), want, 'maxActions ' + max);
    if (want.length) assert.deepEqual(plain(shown.options.actions.map(a => a.title)), ['Approve', 'Deny']);
    assert.equal(shown.options.data.url, 'https://console.example.ts.net/#/approvals');
    assert.deepEqual(plain(shown.options.data.answer), want.length ? approval : null);
  }
});

test('an alert without a valid answer has no buttons', async () => {
  const w = answering(2, () => ({ status: 200 }));
  for (const answer of [undefined, null, {}, { kind: 'message', id: 'alpha' }, { kind: 'approval' }, { kind: 'approval', id: '../v1/session' }, { kind: 'request', id: 7 }]) {
    const shown = await w.push({ id: 'alpha', body: 'hello', answer });
    assert.equal(shown.options.actions, undefined, JSON.stringify(answer));
    assert.equal(shown.options.data.answer, null);
  }
  const plain = await w.push({ id: 'beta', body: 'hello' });
  assert.equal(plain.options.data.url, 'https://console.example.ts.net/');
});

test('Approve on an approval posts to the owner route with the alert as source and replaces the alert', async () => {
  const w = answering(2, () => ({ status: 200, body: { approval: {} } }));
  await w.push({ id: 'alpha', body: 'codeatc · coordinator · approval · A launch is waiting for approval', answer: approval });
  const after = await w.press('alpha', 'approve');
  assert.equal(w.calls.length, 1);
  assert.equal(w.calls[0].path, '/v1/approvals/' + approval.id + '/approve');
  assert.equal(w.calls[0].init.method, 'POST');
  assert.equal(w.calls[0].init.credentials, 'same-origin');
  assert.deepEqual(w.calls[0].body, { source: 'notification' });
  assert.equal(after.options.body, 'Approved · codeatc · coordinator · approval · A launch is waiting for approval');
  assert.equal(after.options.actions, undefined);
  assert.equal(after.options.data.answer, null);
  assert.deepEqual(w.opened, []);
});

test('Deny on a request posts its choice, never an option label', async () => {
  const w = answering(2, () => ({ status: 200, body: { request: {} } }));
  await w.push({ id: 'alpha', body: 'Merge it?', answer: request });
  const after = await w.press('alpha', 'deny');
  assert.equal(w.calls[0].path, '/v1/requests/' + request.id + '/answer');
  assert.deepEqual(w.calls[0].body, { choice: 'deny', source: 'notification' });
  assert.equal(after.options.body, 'Denied · Merge it?');
});

test('a refused or failed answer says so and changes nothing', async () => {
  const cases = [
    [{ status: 409, body: { error: { code: 'approval_closed', message: 'the approval was already denied' } } }, 'Already answered or expired. Nothing changed. · Merge it?'],
    [{ status: 409, body: { error: { code: 'request_closed', message: 'closed' } } }, 'Already answered or expired. Nothing changed. · Merge it?'],
    [{ status: 404, body: { error: { code: 'not_found', message: 'none' } } }, 'Already answered or expired. Nothing changed. · Merge it?'],
    [{ status: 401, body: { error: { code: 'session_required', message: 'sign in' } } }, 'Sign in to CodeATC to answer. Nothing changed. · Merge it?'],
    [{ status: 403, body: { error: { code: 'forbidden', message: 'answering from notifications is off' } } }, 'Not answered: answering from notifications is off · Merge it?'],
    [{ status: 500 }, 'Not answered: HTTP 500 · Merge it?'],
    [new Error('offline'), 'Could not reach CodeATC. Tap to check. · Merge it?'],
  ];
  for (const [reply, want] of cases) {
    const w = answering(2, () => reply);
    await w.push({ id: 'alpha', body: 'Merge it?', answer: approval });
    const after = await w.press('alpha', 'approve');
    assert.equal(after.options.body, want);
    assert.equal(after.options.actions, undefined);
    assert.equal(after.options.data.url, 'https://console.example.ts.net/#/approvals');
  }
});

test('a tap on an answerable alert opens it and answers nothing', async () => {
  const w = answering(2, () => ({ status: 200 }));
  await w.push({ id: 'alpha', body: 'Merge it?', answer: approval });
  await w.press('alpha', '');
  assert.equal(w.calls.length, 0);
  assert.deepEqual(w.opened, ['https://console.example.ts.net/#/approvals']);
});

test('an accepted queued approval says Approved, queued', async () => {
  const w = answering(2, () => ({ status: 202 }));
  await w.push({ id: 'alpha', body: 'worker on alpha', answer: approval });
  assert.equal((await w.press('alpha', 'approve')).options.body, 'Approved, queued · worker on alpha');
});

test('an answer keeps the original alert until a response and bounds a hung call', async () => {
  let expire, signal, cleared = false;
  const timers = { setTimeout(fn, ms) { assert.equal(ms, 10000); expire = fn; return 1; }, clearTimeout(id) { assert.equal(id, 1); cleared = true; } };
  const w = answering(2, (path, init) => new Promise((resolve, reject) => {
    signal = init.signal;
    signal?.addEventListener('abort', () => reject(new Error('aborted')));
  }), timers);
  const original = await w.push({ id: 'alpha', body: 'worker on alpha', answer: approval });
  const pending = w.press('alpha', 'approve');
  assert.equal(w.shade.get('alpha'), original);
  assert.ok(signal, 'the request is abortable');
  assert.equal(signal.aborted, false);
  expire();
  const after = await pending;
  assert.equal(signal.aborted, true);
  assert.equal(cleared, true);
  assert.equal(after.options.body, 'Could not reach CodeATC. Tap to check. · worker on alpha');
  await w.press('alpha', '');
  assert.deepEqual(w.opened, ['https://console.example.ts.net/#/approvals']);
});
