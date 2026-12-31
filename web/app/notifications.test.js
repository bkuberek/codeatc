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
