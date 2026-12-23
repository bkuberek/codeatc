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

test('a markdown file over 1 MiB is a row with Open, not rendered', () => {
  assert.strictEqual(F.inlineMarkdown({ size_bytes: 1048576 }), true);
  assert.strictEqual(F.inlineMarkdown({ size_bytes: 1048577 }), false);
  assert.strictEqual(F.MAX_MARKDOWN_BYTES, 1048576);
});

test('a text file shows its first 200 lines', () => {
  const text = Array.from({ length: 500 }, (_, i) => 'l' + (i + 1)).join('\n') + '\n';
  const cut = F.firstLines(text, F.MAX_TEXT_LINES);
  assert.strictEqual(cut.cut, true);
  assert.strictEqual(cut.total, 500);
  assert.strictEqual(cut.text.split('\n').length, 200);
  assert.strictEqual(cut.text.split('\n')[199], 'l200');
  const whole = F.firstLines('a\r\nb\r\n', 200);
  assert.deepStrictEqual(whole, { text: 'a\nb', cut: false, total: 2 });
  assert.deepStrictEqual(F.firstLines('', 200), { text: '', cut: false, total: 1 });
});

test('an HTML file runs from its artifact route', () => {
  assert.strictEqual(F.artifactURL({ artifact_url: '/v1/attachments/A/artifact' }, '/v1/attachments/A'), '/v1/attachments/A/artifact');
  assert.strictEqual(F.artifactURL({}, '/v1/attachments/A'), '/v1/attachments/A/artifact');
});

test('the pages that show files listen to no message event, so a frame cannot reach them', () => {
  for (const f of ['files.js', 'requests.js', 'markdown.js', 'messages.js', 'control.js', 'app.js']) {
    const src = fs.readFileSync(path.join(__dirname, f), 'utf8').replace(/\/\/.*$/gm, '');
    assert.ok(!/addEventListener\(\s*['"]message['"]/.test(src) && !/\bonmessage\b/.test(src), f + ' listens to message');
  }
});

test('no script of the UI builds markup from a string', () => {
  const dir = __dirname;
  for (const f of ['markdown.js', 'files.js', 'requests.js', 'messages.js']) {
    const src = fs.readFileSync(path.join(dir, f), 'utf8').replace(/\/\/.*$/gm, '');
    assert.ok(!/innerHTML|outerHTML|insertAdjacentHTML|document\.write/.test(src), f + ' builds markup from a string');
  }
});
