'use strict';
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const V = require('./viewer.js');

const file = (id, filename, media, at) => ({ id, filename, media_type: media, size_bytes: 10, url: '/v1/attachments/' + id, at });

test('each type has its way of showing and its tag', () => {
  const cases = [
    ['image/png', 'shot.png', 'image', 'PNG'], ['image/jpeg', 'a.jpeg', 'image', 'JPG'], ['image/heic', 'b.heic', 'image', 'HEIC'],
    ['application/pdf', 'r.pdf', 'pdf', 'PDF'], ['text/markdown', 'spec.md', 'markdown', 'MD'], ['text/plain', 'x.txt', 'text', 'TXT'],
    ['text/plain', 'backfill.log', 'text', 'LOG'], ['text/html', 'p.html', 'html', 'HTML'],
  ];
  for (const [media, name, kind, tag] of cases) {
    assert.strictEqual(V.kindOf({ media_type: media }), kind, media);
    assert.strictEqual(V.typeLabel({ media_type: media, filename: name }), tag, name);
  }
  assert.strictEqual(V.kindOf(null), 'other');
});

test('a PDF and an image show from the view route, HTML runs from its artifact route, text reads the file', () => {
  const pdf = V.urls({ id: 'P', media_type: 'application/pdf', url: '/v1/attachments/P', view_url: '/v1/attachments/P/view' });
  assert.deepStrictEqual(pdf, { raw: '/v1/attachments/P', view: '/v1/attachments/P/view', run: '', tab: '/v1/attachments/P/view' });
  assert.strictEqual(V.urls({ id: 'I', media_type: 'image/png' }).view, '/v1/attachments/I/view');
  const html = V.urls({ id: 'H', media_type: 'text/html', url: '/v1/attachments/H', artifact_url: '/v1/attachments/H/artifact' });
  assert.strictEqual(html.run, '/v1/attachments/H/artifact');
  assert.strictEqual(html.tab, '/v1/attachments/H/artifact');
  const md = V.urls({ id: 'M', media_type: 'text/markdown', url: '/v1/attachments/M' });
  assert.deepStrictEqual(md, { raw: '/v1/attachments/M', view: '', run: '', tab: '/v1/attachments/M' });
  assert.strictEqual(V.pdfSrc({ id: 'P', media_type: 'application/pdf', view_url: '/v/P' }, 'fit'), '/v/P#view=FitH');
  assert.strictEqual(V.pdfSrc({ id: 'P', media_type: 'application/pdf', view_url: '/v/P' }, '100'), '/v/P#zoom=100');
});

test('versions are the files of the same name in the thread, oldest first', () => {
  const v1 = file('A', 'states.png', 'image/png', 100);
  const other = file('B', 'spec.md', 'text/markdown', 150);
  const v2 = file('C', 'states.png', 'image/png', 200);
  const got = V.versionsOf(v2, [v2, other, v1]);
  assert.deepStrictEqual(got.list.map((f) => f.id), ['A', 'C']);
  assert.strictEqual(got.index, 1);
  assert.strictEqual(V.versionsOf(v1, [v2, other, v1]).index, 0);
  // Without times, the order of the thread decides; a file alone is its only version.
  const x = file('X', 'a.png', 'image/png'), y = file('Y', 'a.png', 'image/png');
  assert.deepStrictEqual(V.versionsOf(y, [x, y]).list.map((f) => f.id), ['X', 'Y']);
  assert.deepStrictEqual(V.versionsOf(other, null).list.map((f) => f.id), ['B']);
  // A file name differs by case: another file, not a version.
  assert.strictEqual(V.versionsOf(file('Z', 'STATES.png', 'image/png', 300), [v1, v2]).list.length, 1);
});

test('a list of tiles shows one per name, its latest version', () => {
  const v1 = file('A', 'states.png', 'image/png', 100);
  const md = file('B', 'spec.md', 'text/markdown', 150);
  const v2 = file('C', 'states.png', 'image/png', 200);
  assert.deepStrictEqual(V.latest([v1, md, v2]).map((f) => f.id), ['C', 'B']);
  assert.deepStrictEqual(V.latest([]), []);
});

test('a text file shows numbered lines, at most MAX_LINES', () => {
  assert.deepStrictEqual(V.numberLines('a\r\nb\n'), { lines: ['a', 'b'], cut: false, total: 2 });
  const long = Array.from({ length: V.MAX_LINES + 3 }, (_, i) => 'l' + (i + 1)).join('\n');
  const got = V.numberLines(long);
  assert.strictEqual(got.lines.length, V.MAX_LINES);
  assert.strictEqual(got.cut, true);
  assert.strictEqual(got.total, V.MAX_LINES + 3);
  assert.deepStrictEqual(V.numberLines('', 9), { lines: [''], cut: false, total: 1 });
});

test('the bar names the size, the sender and the age', () => {
  const now = 10 * 60000;
  assert.strictEqual(V.meta({ size_bytes: 612 }), '612 B');
  globalThis.LabUtil = { bytes: (n) => n + ' B', ago: (ms, at) => Math.round((at - ms) / 60000) + 'm' };
  assert.strictEqual(V.meta({ size_bytes: 612, from: 'alpha-worker-1', at: now - 12 * 60000 }, now), '612 B · from alpha-worker-1 · 12m ago');
  delete globalThis.LabUtil;
});

test('the viewer frames a PDF without a sandbox attribute, an HTML file with allow-scripts and its preview with nothing', () => {
  const src = fs.readFileSync(path.join(__dirname, 'viewer.js'), 'utf8').replace(/\/\/.*$/gm, '');
  const frames = src.match(/h\('iframe', \{[^}]*\}/g) || [];
  assert.strictEqual(frames.length, 3);
  for (const f of frames) {
    if (/vw-pdf/.test(f)) assert.ok(!/sandbox/.test(f), 'the PDF frame has no sandbox attribute: ' + f);
    else if (/vw-thumb-frame/.test(f)) assert.ok(/sandbox: '',/.test(f), 'the preview runs no script: ' + f);
    else assert.ok(/sandbox: 'allow-scripts'/.test(f) && !/allow-same-origin/.test(f), 'an HTML frame: ' + f);
    assert.ok(/referrerpolicy: 'no-referrer'/.test(f), f);
  }
  assert.ok(!/innerHTML|outerHTML|insertAdjacentHTML|document\.write/.test(src));
  assert.ok(!/addEventListener\(\s*['"]message['"]/.test(src) && !/\bonmessage\b/.test(src));
});

test('a document thumbnail shows its words, not its marks', () => {
  const md = '### Empty state\n\nShows **one of two** designs.\n\n| A | B |\n|---|---|\n| 1 | 2 |\n- Say `station`';
  assert.strictEqual(V.preview(md, 'markdown'), 'Empty state\n\nShows one of two designs.\n\nA B\n1 2\n• Say station');
  assert.strictEqual(V.preview('a\n**b**', 'text'), 'a\n**b**');
});
