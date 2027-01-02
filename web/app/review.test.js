'use strict';
const test = require('node:test');
const assert = require('node:assert');
const RV = require('./review.js');

test('a request file opens beside the question on a desk and as its own page on a phone', () => {
  assert.strictEqual(RV.href('R 1', 'F/2', false), '#/approvals?request=R%201&review=F%2F2');
  assert.strictEqual(RV.href('R1', 'F2', true), '#/approvals/R1/review/F2');
  assert.strictEqual(RV.backHref('R1'), '#/approvals?request=R1');
});

test('a request files carry the asker and the time of the question', () => {
  const r = { id: 'R', created_at: 50, asker: { handle: 'alpha-worker-1' }, attachments: [{ id: 'A', filename: 'a.png' }, { id: 'B', filename: 'b.md', from: 'beta' }] };
  assert.deepStrictEqual(RV.filesOf(r), [
    { id: 'A', filename: 'a.png', from: 'alpha-worker-1', at: 50 },
    { id: 'B', filename: 'b.md', from: 'beta', at: 50 },
  ]);
  assert.strictEqual(RV.fileOf(r, 'B').filename, 'b.md');
  assert.strictEqual(RV.fileOf(r, 'Z'), null);
  assert.deepStrictEqual(RV.filesOf({ id: 'R' }), []);
});

test('the phone bar says Answer… while the request is open, else how it ended', () => {
  globalThis.LabRequests = require('./requests.js');
  assert.strictEqual(RV.answerLabel({ state: 'at_owner', options: ['A', 'B'] }), 'Answer…');
  assert.strictEqual(RV.answerLabel({ state: 'answered', answer: { option: 'A', by: 'owner' } }), 'Answered: A');
  assert.strictEqual(RV.answerLabel({ state: 'expired' }), 'Expired without an answer');
  delete globalThis.LabRequests;
});

// A DOM just large enough for beside(): elements with children and classes, and a document that keeps its listeners.
function fakeDOM() {
  const el = (tag, attrs, ...kids) => {
    const classes = new Set(String((attrs && attrs.class) || '').split(' ').filter(Boolean));
    const node = {
      tag, attrs: attrs || {}, children: [],
      classList: { toggle: (c, on) => { (on === undefined ? !classes.has(c) : on) ? classes.add(c) : classes.delete(c); }, remove: (c) => classes.delete(c), contains: (c) => classes.has(c) },
      appendChild(k) { this.children.push(k); return k; },
      querySelectorAll: () => [],
      getAttribute(k) { return this.attrs[k]; },
    };
    kids.flat().filter(Boolean).forEach((k) => node.appendChild(k));
    return node;
  };
  const listeners = [];
  const body = el('body');
  const document = {
    body,
    querySelector: () => null,
    addEventListener(type, fn) { if (!listeners.some((l) => l.type === type && l.fn === fn)) listeners.push({ type, fn }); },
    removeEventListener(type, fn) { const i = listeners.findIndex((l) => l.type === type && l.fn === fn); if (i >= 0) listeners.splice(i, 1); },
  };
  return { el, document, listeners };
}

test('the file beside its request takes back its Escape key and full screen when it goes, once or twice', () => {
  const dom = fakeDOM();
  const viewers = [];
  const saved = { document: globalThis.document, LabUtil: globalThis.LabUtil, LabViewer: globalThis.LabViewer };
  globalThis.document = dom.document;
  globalThis.LabUtil = { h: dom.el, clear: (n) => { n.children = []; } };
  globalThis.LabViewer = { viewer: (f, opts) => { const v = { node: dom.el('section'), opts, current: () => f, destroyed: 0, destroy() { this.destroyed++; } }; viewers.push(v); return v; } };
  try {
    const host = dom.el('div');
    const r = { id: 'R', created_at: 1, asker: { handle: 'alpha-worker-1' }, attachments: [{ id: 'F', filename: 'spec.md' }] };
    let rails = 0;
    const b = RV.beside(host, r, RV.fileOf(r, 'F'), { rail: () => { rails++; return dom.el('article'); }, onClose() {} });
    assert.strictEqual(dom.listeners.filter((l) => l.type === 'keydown').length, 1);
    // Full screen, then Escape gives the window back.
    viewers[0].opts.onFull();
    assert.ok(dom.document.body.classList.contains('rv-full'));
    const key = dom.listeners[0].fn;
    key({ key: 'Escape', preventDefault() {} });
    assert.ok(!dom.document.body.classList.contains('rv-full'));
    viewers[viewers.length - 1].opts.onFull();
    // A refresh draws the rail again; going takes the key and full screen back, and the viewer ends.
    b.update(Object.assign({}, r, { state: 'answered' }));
    assert.strictEqual(rails, 2);
    b.destroy();
    b.destroy();
    assert.strictEqual(dom.listeners.length, 0);
    assert.ok(!dom.document.body.classList.contains('rv-full'));
    assert.strictEqual(viewers[viewers.length - 1].destroyed, 1);
    // Gone, it draws nothing more.
    b.update(r);
    assert.strictEqual(rails, 2);
  } finally {
    for (const k of Object.keys(saved)) { if (saved[k] === undefined) delete globalThis[k]; else globalThis[k] = saved[k]; }
  }
});
