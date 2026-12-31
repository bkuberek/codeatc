'use strict';
// Proof harness for web/app/browse.js's Files panel, with a minimal fake DOM.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');

const SRC = path.join(__dirname, 'browse.js');

function el(tag, props) {
  const n = { tag, props: props || {}, children: [], value: '', className: '', textContent: '', listeners: {},
    classList: { add() {}, remove() {}, toggle() {} },
    appendChild(c) { this.children.push(c); return c; }, insertBefore(c) { this.children.unshift(c); return c; },
    setAttribute() {}, querySelectorAll() { return []; }, addEventListener(t, f) { this.listeners[t] = f; } };
  Object.defineProperty(n, 'firstChild', { get() { return n.children[0]; } });
  return n;
}
function h(tag, props, ...kids) {
  const n = el(tag, props);
  if (props) for (const k of Object.keys(props)) {
    if (k === 'text') n.textContent = props[k];
    else if (k === 'class') n.className = props[k];
    else if (k === 'value') n.value = props[k];
    else if (k.startsWith('on')) n.listeners[k.slice(2)] = props[k];
  }
  (function add(c) { if (c == null || c === false) return; if (Array.isArray(c)) c.forEach(add); else n.children.push(typeof c === 'object' ? c : { textContent: String(c), children: [] }); })(kids);
  if (tag === 'select') Object.defineProperty(n, 'value', { get() { return n._v || ''; }, set(v) { n._v = v; } });
  return n;
}
function texts(n) { return (n.textContent || '') + (n.children || []).map(texts).join(''); }
const flush = () => new Promise((r) => setImmediate(r));

function setup(fetchImpl, listHook) {
  const made = [];
  const hh = (...a) => { const n = h(...a); made.push(n); return n; };
  const listCalls = [];
  const names = [{ name: 'sub', kind: 'dir' }];
  for (let i = 0; i < 1000; i++) names.push({ name: 'a' + i + '.txt', kind: 'file', size: 10 });
  for (let i = 0; i < 1000; i++) names.push({ name: 'b' + i + '.txt', kind: 'file', size: 10 });
  const window = {
    document: { hidden: false, addEventListener() {}, removeEventListener() {} },
    location: { hash: '' }, history: { state: null, replaceState(s, t, u) { window.location.hash = u; } },
    fetch: fetchImpl,
    LabUtil: { h: hh, clear(n) { n.children = []; return n; }, bytes: (b) => b + ' B', ago: () => 'now' },
    LabUI: { action: (t, p) => hh(t, p), copyButton: () => hh('button'), loading: () => hh('div', { class: 'skeleton' }),
      errorBox: (e) => hh('p', { class: 'error', text: String(e && e.message) }), messageOf: (e) => String(e && e.message) },
    LabFiles: { readText: (res) => res.text().then((t) => ({ text: t, partial: false })) },
    LabAPI: {
      filesMachines: () => Promise.resolve({ machines: [{ id: 'm1', name: 'alpha', status: 'online', files: true, default: true }] }),
      filesRoots: () => Promise.resolve({ roots: [{ slug: 'repo', kind: 'repository', path: '/home/user/repo', exists: true }] }),
      // A directory of 2,500 entries: the first 2,000 and "more": 500; a prefix narrows it (files.md, "Limits").
      filesList: (id, loc, prefix) => {
        listCalls.push(prefix);
        const held = listHook && listHook(prefix, loc);
        if (held) return held;
        if (!prefix) return Promise.resolve({ entries: names, more: 500 });
        const all = names.concat([{ name: 'z1.txt', kind: 'file', size: 1 }]);
        return Promise.resolve({ entries: all.filter((e) => e.name.toLowerCase().startsWith(prefix.toLowerCase())), more: 0 });
      },
      fileURL: () => '/raw',
    },
  };
  vm.runInNewContext(fs.readFileSync(SRC, 'utf8'), { window, setTimeout, Promise, Date, Object, Array, String, encodeURIComponent, decodeURIComponent });
  const panel = window.LabBrowse.panel({ id: 'p1', slug: 'proj' });
  const find = (cls) => made.filter((n) => n.className === cls).pop();
  return { panel, find, listCalls };
}

test('the name filter still finds an entry of the first page after one prefix listing (files.md, "Listing")', async () => {
  const { panel, find } = setup(() => new Promise(() => {}));
  panel.show();
  for (let i = 0; i < 6; i++) await flush();
  const box = find('browse-filter'), list = find('browse-list');
  assert.match(texts(list), /b5\.txt/);         // b5.txt is listed
  box.value = 'z'; box.listeners.input();         // the listing had more: asks atcd with the prefix
  for (let i = 0; i < 4; i++) await flush();
  assert.match(texts(list), /z1\.txt/);
  box.value = 'b5'; box.listeners.input();        // another name of the same directory
  for (let i = 0; i < 4; i++) await flush();
  assert.match(texts(list), /b5\.txt/, 'the filter says: ' + texts(list));
});

test('clearing the name filter shows the directory again', async () => {
  const { panel, find } = setup(() => new Promise(() => {}));
  panel.show();
  for (let i = 0; i < 6; i++) await flush();
  const box = find('browse-filter'), list = find('browse-list');
  box.value = 'z'; box.listeners.input();
  for (let i = 0; i < 4; i++) await flush();
  box.value = ''; box.listeners.input();
  for (let i = 0; i < 4; i++) await flush();
  assert.match(texts(list), /a0\.txt/, 'the cleared filter shows: ' + texts(list));
  assert.match(texts(list), /500 more entries/);
});

test('a file being read is shown even when the owner types in the name filter meanwhile', async () => {
  let answer;
  const { panel, find } = setup(() => new Promise((r) => { answer = r; }));
  panel.show();
  for (let i = 0; i < 6; i++) await flush();
  const box = find('browse-filter'), list = find('browse-list');
  const row = list.children.find((c) => texts(c).includes('b5.txt'));
  row.listeners.click();                           // opens b5.txt: its fetch is in flight
  box.value = 'z'; box.listeners.input();          // a prefix listing, as files.md says
  for (let i = 0; i < 4; i++) await flush();
  answer({ ok: true, headers: { get: () => 'text/plain' }, text: () => Promise.resolve('hello from b5') });
  for (let i = 0; i < 6; i++) await flush();
  const view = find('browse-view');
  assert.match(texts(view), /hello from b5/, 'the file view shows: ' + JSON.stringify(texts(view)) + ' and ' + view.children.map((c) => c.className).join(','));
});

test('control: without the filter step the file shows', async () => {
  let answer;
  const { panel, find } = setup(() => new Promise((r) => { answer = r; }));
  panel.show();
  for (let i = 0; i < 6; i++) await flush();
  const list = find('browse-list');
  list.children.find((c) => texts(c).includes('b5.txt')).listeners.click();
  answer({ ok: true, headers: { get: () => 'text/plain' }, text: () => Promise.resolve('hello from b5') });
  for (let i = 0; i < 6; i++) await flush();
  assert.match(texts(find('browse-view')), /hello from b5/);
});
test('control: a filter with no prior prefix listing filters locally right', async () => {
  const { panel, find } = setup(() => new Promise(() => {}));
  panel.show();
  for (let i = 0; i < 6; i++) await flush();
  const box = find('browse-filter'), list = find('browse-list');
  box.value = 'b5'; box.listeners.input();
  for (let i = 0; i < 4; i++) await flush();
  assert.match(texts(list), /b5\.txt/);
});

test('a prefix read asked while a directory listing is in flight does not drop it (files.md, "Listing")', async () => {
  let answerSub;
  const { panel, find } = setup(() => new Promise(() => {}), (prefix, loc) => {
    if (!prefix && loc.path === 'sub') return new Promise((r) => { answerSub = r; });
    if (prefix && loc.path === 'sub') return Promise.resolve({ entries: [{ name: 'z9.txt', kind: 'file', size: 1 }], more: 0 });
    return null;
  });
  panel.show();
  for (let i = 0; i < 6; i++) await flush();
  const box = find('browse-filter'), list = find('browse-list');
  list.children.find((c) => texts(c).includes('sub')).listeners.click();   // opens sub: its listing is in flight
  box.value = 'z'; box.listeners.input();                                     // the root's "more" is still set: a prefix read
  for (let i = 0; i < 4; i++) await flush();
  answerSub({ entries: [{ name: 'z1.txt', kind: 'file', size: 1 }, { name: 'q.txt', kind: 'file', size: 1 }], more: 0 });
  for (let i = 0; i < 6; i++) await flush();
  box.value = ''; box.listeners.input();
  for (let i = 0; i < 4; i++) await flush();
  const shown = texts(list);
  assert.match(shown, /q\.txt/, 'the cleared filter shows sub: ' + shown);
  assert.doesNotMatch(shown, /a0\.txt/, 'not the root: ' + shown);
  assert.doesNotMatch(shown, /500 more entries/);
  assert.doesNotMatch(texts(find('browse-empty')), /2000 files/);
});

test('a prefix answer for a filter that has changed is dropped', async () => {
  const held = {};
  const { panel, find } = setup(() => new Promise(() => {}), (prefix) => {
    if (prefix === 'z') return new Promise((r) => { held.z = r; });
    return null;
  });
  panel.show();
  for (let i = 0; i < 6; i++) await flush();
  const box = find('browse-filter'), list = find('browse-list');
  box.value = 'z'; box.listeners.input();         // asked, not answered
  box.value = 'b5'; box.listeners.input();        // a prefix of its own, answered
  for (let i = 0; i < 4; i++) await flush();
  held.z({ entries: [{ name: 'z1.txt', kind: 'file', size: 1 }], more: 0 });
  for (let i = 0; i < 4; i++) await flush();
  assert.doesNotMatch(texts(list), /z1\.txt/, 'the stale answer is dropped: ' + texts(list));
  assert.match(texts(list), /b5\.txt/);
});
