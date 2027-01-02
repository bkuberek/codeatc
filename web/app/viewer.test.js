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

test('a PDF and an image open in a tab from the view route, HTML runs from its artifact route, text on its page', () => {
  const pdf = V.urls({ id: 'P', media_type: 'application/pdf', url: '/v1/attachments/P', view_url: '/v1/attachments/P/view' });
  assert.deepStrictEqual(pdf, { raw: '/v1/attachments/P', view: '/v1/attachments/P/view', run: '', page: '', tab: '/v1/attachments/P/view' });
  assert.strictEqual(V.urls({ id: 'I', media_type: 'image/png' }).view, '/v1/attachments/I/view');
  assert.strictEqual(V.urls({ id: 'I', media_type: 'image/png' }).tab, '/v1/attachments/I/view');
  const html = V.urls({ id: 'H', media_type: 'text/html', url: '/v1/attachments/H', artifact_url: '/v1/attachments/H/artifact' });
  assert.strictEqual(html.run, '/v1/attachments/H/artifact');
  assert.strictEqual(html.tab, '/v1/attachments/H/artifact');
  // A markdown or text file opens in a tab on its own page, drawn as the viewer draws it, never as its download.
  const md = V.urls({ id: 'M', media_type: 'text/markdown', url: '/v1/attachments/M' });
  assert.deepStrictEqual(md, { raw: '/v1/attachments/M', view: '', run: '', page: '/#/attachments/M', tab: '/#/attachments/M' });
  assert.strictEqual(V.urls({ id: 'L 1', media_type: 'text/plain' }).tab, '/#/attachments/L%201');
  for (const media of ['text/markdown', 'text/plain', 'application/pdf', 'image/png', 'text/html']) {
    assert.notStrictEqual(V.urls({ id: 'X', media_type: media }).tab, '/v1/attachments/X', media + ' opens its download in a tab');
  }
});

test('a file page reads the type, the name and the size from the route\'s headers', () => {
  assert.strictEqual(V.filenameOf('attachment; filename=report.md'), 'report.md');
  assert.strictEqual(V.filenameOf('attachment; filename="dry run \\"b\\".log"'), 'dry run "b".log');
  assert.strictEqual(V.filenameOf("attachment; filename*=utf-8''r%C3%A9sum%C3%A9.md"), 'résumé.md');
  assert.strictEqual(V.filenameOf('attachment'), '');
  assert.strictEqual(V.filenameOf(null), '');
  const headers = { 'Content-Type': 'text/plain; charset=utf-8', 'Content-Disposition': 'attachment; filename=backfill.log', 'Content-Length': '612' };
  assert.deepStrictEqual(V.fileOfHeaders('A1', (k) => headers[k]), { id: 'A1', url: '/v1/attachments/A1', filename: 'backfill.log', media_type: 'text/plain', size_bytes: 612 });
  assert.deepStrictEqual(V.fileOfHeaders('A2', () => null), { id: 'A2', url: '/v1/attachments/A2', filename: 'A2', media_type: '', size_bytes: 0 });
});

test('a document tile reads its first 16 KiB, not the file', async () => {
  // A 1 MiB log served in 4 KiB pieces: the tile takes four of them, and the stream may have one more queued.
  let pulled = 0, canceled = false;
  const piece = new Uint8Array(4096).fill(0x6c);
  const body = new ReadableStream({
    pull(c) { if (pulled >= 1048576) { c.close(); return; } pulled += piece.length; c.enqueue(piece); },
    cancel() { canceled = true; },
  });
  const saved = { fetch: globalThis.fetch, LabFiles: globalThis.LabFiles };
  let asked = null;
  globalThis.LabFiles = require('./files.js');
  globalThis.fetch = (url, init) => { asked = { url, init }; return Promise.resolve(new Response(body, { status: 200 })); };
  try {
    const got = await V.readText({ id: 'L', filename: 'big.log', media_type: 'text/plain' }, V.THUMB_BYTES);
    assert.strictEqual(V.THUMB_BYTES, 16384);
    assert.strictEqual(asked.url, '/v1/attachments/L');
    assert.strictEqual(got.text.length, 16384);
    assert.strictEqual(got.partial, true);
    assert.ok(canceled, 'the rest of the file is canceled');
    assert.ok(pulled <= 16384 + 2 * piece.length, 'the tile read ' + pulled + ' bytes');
    const src = fs.readFileSync(path.join(__dirname, 'viewer.js'), 'utf8');
    assert.ok(/readText\(a, THUMB_BYTES\)/.test(src), 'the tile reads with the tile\'s cap');
  } finally {
    globalThis.fetch = saved.fetch;
    if (saved.LabFiles === undefined) delete globalThis.LabFiles; else globalThis.LabFiles = saved.LabFiles;
  }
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

test('the viewer frames no PDF, an HTML file with allow-scripts and its preview with nothing', () => {
  const src = fs.readFileSync(path.join(__dirname, 'viewer.js'), 'utf8').replace(/\/\/.*$/gm, '');
  const frames = src.match(/h\('iframe', \{[^}]*\}/g) || [];
  assert.strictEqual(frames.length, 2);
  for (const f of frames) {
    if (/vw-thumb-frame/.test(f)) assert.ok(/sandbox: '',/.test(f), 'the preview runs no script: ' + f);
    else assert.ok(/class: 'vw-html', sandbox: 'allow-scripts'/.test(f) && !/allow-same-origin/.test(f), 'an HTML frame: ' + f);
    assert.ok(/referrerpolicy: 'no-referrer'/.test(f), f);
    assert.ok(!/u\.view|\.view_url|\/view/.test(f), 'a frame of the view route: ' + f);
  }
  // A PDF opens in a tab of its own, from the view route, with no way back to the console's page.
  assert.ok(/h\('a', \{ class: 'btn primary vw-pdf-open', href: u\.view, target: '_blank', rel: 'noopener noreferrer'/.test(src));
  assert.ok(!/innerHTML|outerHTML|insertAdjacentHTML|document\.write/.test(src));
  assert.ok(!/addEventListener\(\s*['"]message['"]/.test(src) && !/\bonmessage\b/.test(src));
});

test('a document thumbnail shows its words, not its marks', () => {
  const md = '### Empty state\n\nShows **one of two** designs.\n\n| A | B |\n|---|---|\n| 1 | 2 |\n- Say `station`';
  assert.strictEqual(V.preview(md, 'markdown'), 'Empty state\n\nShows one of two designs.\n\nA B\n1 2\n• Say station');
  assert.strictEqual(V.preview('a\n**b**', 'text'), 'a\n**b**');
});
