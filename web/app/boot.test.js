'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const fs = require('node:fs');

const source = fs.readFileSync(require.resolve('./boot.js'), 'utf8');

// page runs boot.js in a fake page at the time now, with the session storage given (null: unavailable).
function page(now, stored) {
  const listeners = {}, windowListeners = {};
  const storage = stored === null ? null : new Map(Object.entries(stored || {}));
  const body = { firstChild: null, className: '', children: [], removeChild() {}, appendChild(n) { this.children.push(n); } };
  const element = (tag) => ({ tagName: tag.toUpperCase(), children: [], attrs: {}, appendChild(n) { this.children.push(n); },
    setAttribute(k, v) { this.attrs[k] = v; }, addEventListener(type, fn) { this.click = fn; } });
  const document = { readyState: 'loading', body,
    addEventListener(type, fn, capture) { listeners[type] = { fn, capture }; },
    removeEventListener(type) { delete listeners[type]; },
    createElement: element };
  const state = { reloads: 0 };
  const window = {
    document, URL,
    location: { href: 'https://console.example.ts.net/#/', origin: 'https://console.example.ts.net', reload() { state.reloads++; } },
    addEventListener(type, fn) { (windowListeners[type] ||= []).push(fn); },
    sessionStorage: storage && {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
  };
  vm.runInNewContext(source, { window, Date: { now: () => now } });
  return {
    state, storage, body, listeners,
    fail(tag, url, rel) { listeners.error.fn({ target: { tagName: tag, src: tag === 'script' ? url : '', href: tag === 'link' ? url : '', rel: rel || '' } }); },
    load() { document.readyState = 'complete'; for (const fn of windowListeners.load || []) fn(); },
  };
}

test('a script of the console that fails to load reloads the page and counts the reload', () => {
  const p = page(1000, {});
  assert.equal(p.listeners.error.capture, true);
  p.fail('script', '/ui/app/app.js');
  assert.equal(p.state.reloads, 1);
  assert.deepEqual(JSON.parse(p.storage.get('atc-boot-reloads')), { n: 1, at: 1000 });
  // A second failure in the same document does nothing more.
  p.fail('script', '/ui/app/work.js');
  assert.equal(p.state.reloads, 1);
});

test('a stylesheet of the console counts; an image, another origin and a preload do not', () => {
  for (const [tag, url, rel] of [['img', '/ui/brand/favicon.svg'], ['script', 'https://cdn.example.com/x.js'], ['link', '/ui/app/app.css', 'preload']]) {
    const p = page(1000, {});
    p.fail(tag, url, rel);
    assert.equal(p.state.reloads, 0, tag + ' ' + url);
  }
  const p = page(1000, {});
  p.fail('link', '/ui/app/app.css', 'stylesheet');
  assert.equal(p.state.reloads, 1);
});

test('after two reloads in a row the page shows the message instead, once every file has loaded or failed', () => {
  const p = page(20000, { 'atc-boot-reloads': JSON.stringify({ n: 2, at: 1000 }) });
  p.fail('script', '/ui/app/app.js');
  assert.equal(p.state.reloads, 0);
  assert.equal(p.body.children.length, 0);
  p.load();
  assert.equal(p.body.className, 'offline-page');
  const main = p.body.children[0];
  assert.equal(main.attrs.role, 'alert');
  assert.equal(main.children[0].textContent, 'CodeATC could not load its files');
  const button = main.children[2];
  assert.equal(button.textContent, 'Try again');
  button.click();
  assert.equal(p.state.reloads, 1);
  assert.equal(p.storage.has('atc-boot-reloads'), false);
});

test('each reload moves the time forward; a count with no reload for ten minutes is forgotten', () => {
  const p = page(5000, { 'atc-boot-reloads': JSON.stringify({ n: 1, at: 1000 }) });
  p.fail('script', '/ui/app/app.js');
  assert.deepEqual(JSON.parse(p.storage.get('atc-boot-reloads')), { n: 2, at: 5000 });
  const later = page(700000, { 'atc-boot-reloads': JSON.stringify({ n: 2, at: 1000 }) });
  later.fail('script', '/ui/app/app.js');
  assert.equal(later.state.reloads, 1);
  assert.deepEqual(JSON.parse(later.storage.get('atc-boot-reloads')), { n: 1, at: 700000 });
});

test('loads that each fail after 20 seconds still end in the message after two reloads', () => {
  // A fake clock the loads advance: each failing load takes 20 s, as on a weak network.
  let now = 0, stored = {};
  const loads = [];
  for (let i = 0; i < 4; i++) {
    now += 20000;
    const q = page(now, stored);
    q.fail('script', '/ui/app/app.js');
    q.load();
    stored = Object.fromEntries(q.storage);
    loads.push({ reloads: q.state.reloads, message: q.body.className === 'offline-page' });
  }
  assert.deepEqual(loads.map((l) => l.reloads), [1, 1, 0, 0]);
  assert.deepEqual(loads.map((l) => l.message), [false, false, true, true]);
});

test('a page that loads whole forgets the reloads; without session storage the message shows and nothing reloads', () => {
  const p = page(5000, { 'atc-boot-reloads': JSON.stringify({ n: 1, at: 1000 }) });
  p.load();
  assert.equal(p.storage.has('atc-boot-reloads'), false);
  assert.equal(p.listeners.error, undefined);
  const bare = page(5000, null);
  bare.fail('script', '/ui/app/app.js');
  bare.load();
  assert.equal(bare.state.reloads, 0);
  assert.equal(bare.body.className, 'offline-page');
});
