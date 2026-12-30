'use strict';
// The unread count outside the page (console-api.md, "Web UI"; notifications.md, "The unread count outside the page").
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');

function unread() {
  const window = {};
  vm.runInNewContext(fs.readFileSync(__dirname + '/unread.js', 'utf8'), { window });
  return window.LabUnread;
}

test('the title leads with the count while there is one', () => {
  const U = unread();
  assert.equal(U.title('Inbox', 3), '(3) Inbox · CodeATC');
  assert.equal(U.title('Sessions', 120), '(120) Sessions · CodeATC');
  assert.equal(U.title('Inbox', 0), 'Inbox · CodeATC');
  assert.equal(U.title('', 2), '(2) CodeATC · CodeATC');
  for (const odd of [-1, NaN, undefined, null, '4', Infinity]) assert.equal(U.title('Inbox', odd), 'Inbox · CodeATC', String(odd));
});

test('the favicon dot says the count, 9+ past 9', () => {
  const U = unread();
  assert.deepEqual([1, 9, 10, 250].map(U.dotText), ['1', '9', '9+', '9+']);
  const mark = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><circle cx="32" cy="32" r="4"/></svg>';
  const three = U.faviconSVG(mark, 3);
  assert.ok(three.startsWith(mark.slice(0, -'</svg>'.length)), 'the mark stays');
  assert.ok(three.endsWith('</svg>'));
  assert.match(three, /<circle cx="43" cy="21" r="21" fill="#c42b2b"\/>/);
  assert.match(three, />3<\/text><\/svg>$/);
  assert.match(U.faviconSVG(mark, 12), />9\+<\/text><\/svg>$/);
  const url = U.dataURL(three);
  assert.ok(url.startsWith('data:image/svg+xml,'));
  assert.equal(decodeURIComponent(url.slice('data:image/svg+xml,'.length)), three);
});

// worker loads sw.js with a fake registration and navigator; badge says whether the Badging API is there.
function worker(badge, refuse) {
  const listeners = {}, calls = [], closed = [];
  const navigator = {};
  if (badge) {
    navigator.setAppBadge = (n) => { calls.push(['set', n]); return refuse ? Promise.reject(new Error('NotAllowedError')) : Promise.resolve(); };
    navigator.clearAppBadge = () => { calls.push(['clear']); return Promise.resolve(); };
  }
  const shade = [{ close: () => closed.push('alpha') }, { close: () => closed.push('beta') }];
  const self = { location: { origin: 'https://console.example.ts.net' }, navigator, addEventListener: (name, fn) => { listeners[name] = fn; },
    registration: { showNotification: () => Promise.resolve(), getNotifications: () => Promise.resolve(shade) },
    clients: { matchAll: () => Promise.resolve([]) } };
  vm.runInContext(fs.readFileSync(__dirname + '/sw.js', 'utf8'), vm.createContext({ self, URL, Response, console }));
  async function push(data) {
    let promise;
    listeners.push({ data: { json: () => data }, waitUntil: (p) => { promise = p; } });
    await promise;
  }
  async function message(data) {
    let promise = null;
    listeners.message({ data, waitUntil: (p) => { promise = p; } });
    if (promise) await promise;
  }
  return { push, message, calls, closed };
}

test('a push with the unread count badges the app icon', async () => {
  const w = worker(true);
  await w.push({ id: 'alpha', body: 'Done', unread: 4 });
  await w.push({ id: 'beta', body: 'Done', unread: 0 });
  await w.push({ id: 'gamma', body: 'Done' });
  await w.push({ id: 'delta', body: 'Done', unread: '7' });
  await w.push({ id: 'epsilon', body: 'Done', unread: -2 });
  assert.deepEqual(w.calls, [['set', 4], ['clear']]);
});

test('a push with the count still shows its alert where the Badging API is missing or refuses', async () => {
  const missing = worker(false);
  await missing.push({ id: 'alpha', body: 'Done', unread: 4 });
  assert.deepEqual(missing.calls, []);
  const refused = worker(true, true);
  await refused.push({ id: 'alpha', body: 'Done', unread: 4 });
  assert.deepEqual(refused.calls, [['set', 4]]);
});

test('the page reading 0 unread closes every alert the worker showed', async () => {
  const w = worker(true);
  await w.message({ type: 'unread', count: 2 });
  await w.message({ type: 'other', count: 0 });
  await w.message(null);
  assert.deepEqual(w.closed, []);
  await w.message({ type: 'unread', count: 0 });
  assert.deepEqual(w.closed, ['alpha', 'beta']);
});
