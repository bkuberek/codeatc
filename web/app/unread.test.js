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

// worker loads sw.js with a fake registration, navigator and clock; badge says whether the Badging API is there. The
// shade holds what showNotification showed, with its options.
function worker(badge, refuse) {
  const listeners = {}, calls = [], closed = [], shade = [];
  const clock = { now: 1000 };
  const navigator = {};
  if (badge) {
    navigator.setAppBadge = (n) => { calls.push(['set', n]); return refuse ? Promise.reject(new Error('NotAllowedError')) : Promise.resolve(); };
    navigator.clearAppBadge = () => { calls.push(['clear']); return Promise.resolve(); };
  }
  const showNotification = (title, options) => {
    const i = shade.findIndex((n) => n.tag === options.tag);
    if (i >= 0) shade.splice(i, 1);
    const n = { tag: options.tag, data: options.data, close: () => { closed.push(options.tag); shade.splice(shade.indexOf(n), 1); } };
    shade.push(n);
    return Promise.resolve();
  };
  const self = { location: { origin: 'https://console.example.ts.net' }, navigator, addEventListener: (name, fn) => { listeners[name] = fn; },
    registration: { showNotification, getNotifications: () => Promise.resolve(shade.slice()) },
    clients: { matchAll: () => Promise.resolve([]) } };
  vm.runInContext(fs.readFileSync(__dirname + '/sw.js', 'utf8'), vm.createContext({ self, URL, Response, console, Date: { now: () => clock.now } }));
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
  return { push, message, calls, closed, shade, clock };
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
  assert.equal(missing.shade.length, 1);
  const refused = worker(true, true);
  await refused.push({ id: 'alpha', body: 'Done', unread: 4 });
  assert.deepEqual(refused.calls, [['set', 4]]);
  assert.equal(refused.shade.length, 1);
});

test('an alert keeps the inbox flag and the time it was shown', async () => {
  const w = worker(true);
  await w.push({ id: 'alpha', body: 'Done', inbox: true, unread: 1 });
  await w.push({ id: 'beta', body: 'A launch is waiting for approval' });
  await w.push({ id: 'gamma', body: 'Done', inbox: 'yes' });
  assert.deepEqual(w.shade.map((n) => [n.tag, n.data.inbox, n.data.shown]), [['alpha', true, 1000], ['beta', false, 1000], ['gamma', false, 1000]]);
});

test('the page reading 0 unread closes only the inbox alerts shown before its read', async () => {
  const w = worker(true);
  await w.push({ id: 'message', body: 'Review the plan', inbox: true, unread: 1 });
  await w.push({ id: 'approval', body: 'A launch is waiting for approval', unread: 1 });
  await w.push({ id: 'request', body: 'Which branch?', unread: 1 });
  await w.push({ id: 'failed', body: 'A session failed', unread: 1 });
  w.clock.now = 2000;
  await w.message({ type: 'unread', count: 2, since: 2000 });
  await w.message({ type: 'other', count: 0, since: 2000 });
  await w.message({ type: 'unread', count: 0 });
  await w.message({ type: 'unread', count: 0, since: '2000' });
  await w.message(null);
  assert.deepEqual(w.closed, []);
  // A new message's alert arrives after the page began its read of 0 and before it posted the count: it stays.
  await w.push({ id: 'later', body: 'Another plan', inbox: true, unread: 1 });
  await w.message({ type: 'unread', count: 0, since: 1500 });
  assert.deepEqual(w.closed, ['message']);
  assert.deepEqual(w.shade.map((n) => n.tag), ['approval', 'request', 'failed', 'later']);
  await w.message({ type: 'unread', count: 0, since: 2000 });
  assert.deepEqual(w.closed, ['message', 'later']);
  assert.deepEqual(w.shade.map((n) => n.tag), ['approval', 'request', 'failed']);
});

// page loads unread.js with a fake document, navigator and service worker.
function page() {
  const badges = [], posted = [];
  const link = (href, type, sizes) => {
    const attrs = { rel: 'icon', href, type };
    if (sizes) attrs.sizes = sizes;
    return { attrs, getAttribute: (k) => (k in attrs ? attrs[k] : null), setAttribute: (k, v) => { attrs[k] = v; }, removeAttribute: (k) => { delete attrs[k]; } };
  };
  const links = [link('/ui/brand/favicon.svg', 'image/svg+xml'), link('/ui/brand/favicon-32.png', 'image/png', '32x32')];
  const window = {
    document: { querySelectorAll: () => links },
    fetch: () => Promise.resolve({ ok: true, text: () => Promise.resolve('<svg viewBox="0 0 64 64"></svg>') }),
    navigator: {
      setAppBadge: (n) => { badges.push(n); return Promise.resolve(); },
      clearAppBadge: () => { badges.push(0); return Promise.resolve(); },
      serviceWorker: { controller: { postMessage: (m) => posted.push(JSON.parse(JSON.stringify(m))) } },
    },
  };
  vm.runInNewContext(fs.readFileSync(__dirname + '/unread.js', 'utf8'), { window, encodeURIComponent, Promise });
  return { U: window.LabUnread, badges, posted, links };
}

test('the page sets the badge on every read, so a stale badge from a push never sticks', () => {
  const p = page();
  assert.equal(p.U.show(0, true, 100), 0);
  // A delayed push sets the badge to 3 here; the page's next read of 0 clears it again.
  assert.equal(p.U.show(0, true, 200), 0);
  assert.equal(p.U.show(3, true, 300), 3);
  assert.equal(p.U.show(3, true, 400), 3);
  assert.deepEqual(p.badges, [0, 0, 3, 3]);
  assert.deepEqual(p.posted, [{ type: 'unread', count: 0, since: 100 }, { type: 'unread', count: 0, since: 200 },
    { type: 'unread', count: 3, since: 300 }, { type: 'unread', count: 3, since: 400 }]);
});

test('the setting off clears the badge and the icon, and still tells the worker the count', () => {
  const p = page();
  p.U.show(5, true, 100);
  assert.equal(p.U.show(5, false, 200), 0);
  assert.deepEqual(p.badges, [5, 0]);
  assert.deepEqual(p.links.map((l) => l.attrs.href), ['/ui/brand/favicon.svg', '/ui/brand/favicon-32.png']);
  assert.equal(p.links[1].attrs.sizes, '32x32');
  assert.deepEqual(p.posted.at(-1), { type: 'unread', count: 5, since: 200 });
});
