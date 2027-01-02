'use strict';
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const F = require('./files.js');

test('each media type has its way of showing', () => {
  const kind = (t) => F.kindOf({ media_type: t });
  for (const t of ['image/png', 'image/jpeg', 'image/webp', 'image/gif', 'image/heic']) assert.strictEqual(kind(t), 'image', t);
  assert.strictEqual(kind('text/markdown'), 'markdown');
  assert.strictEqual(kind('text/plain'), 'text');
  assert.strictEqual(kind('text/html'), 'html');
  assert.strictEqual(kind('application/pdf'), 'pdf');
  assert.strictEqual(kind('application/zip'), 'other');
  assert.strictEqual(kind(undefined), 'other');
  assert.strictEqual(F.kindOf(null), 'other');
});

test('a file takes its sender and time unless it names its own', () => {
  const got = F.withSender([{ id: 'A' }, { id: 'B', from: 'beta', at: 5 }], 'alpha', 9);
  assert.deepStrictEqual(got, [{ id: 'A', from: 'alpha', at: 9 }, { id: 'B', from: 'beta', at: 5 }]);
  assert.deepStrictEqual(F.withSender(null), []);
});

test('the pages that show files listen to no message event, so a frame cannot reach them', () => {
  for (const f of ['files.js', 'viewer.js', 'requests.js', 'markdown.js', 'messages.js', 'control.js', 'app.js']) {
    const src = fs.readFileSync(path.join(__dirname, f), 'utf8').replace(/\/\/.*$/gm, '');
    assert.ok(!/addEventListener\(\s*['"]message['"]/.test(src) && !/\bonmessage\b/.test(src), f + ' listens to message');
  }
});

test('no script of the UI builds markup from a string', () => {
  const dir = __dirname;
  for (const f of ['markdown.js', 'files.js', 'viewer.js', 'requests.js', 'messages.js']) {
    const src = fs.readFileSync(path.join(dir, f), 'utf8').replace(/\/\/.*$/gm, '');
    assert.ok(!/innerHTML|outerHTML|insertAdjacentHTML|document\.write/.test(src), f + ' builds markup from a string');
  }
});
