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
