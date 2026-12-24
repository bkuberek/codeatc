'use strict';
// Run with `node --test web/app`.
const test = require('node:test');
const assert = require('node:assert/strict');
const B = require('./browse.js');

test('a code span names a file when it looks like a path', () => {
  for (const yes of ['docs/design.html', 'README.md', './plan.md', '../up/x.go', '/abs/path/file', 'web/app/', 'odd/tasks/T9-coordinators.md', '.github/workflows/ci.yml']) {
    assert.ok(B.looksLikePath(yes), yes);
  }
  for (const no of ['', 'npm install', 'go test ./...x y', 'https://example.com/x.md', 'mailto:a@b.c', '1.2.3', 'v0.2.28', 'atc_ask', '/', 'x'.repeat(1025) + '.md', 'a`b.md', 'a\nb.md', 'foo()']) {
    assert.ok(!B.looksLikePath(no), JSON.stringify(no.slice(0, 40)));
  }
});

test('paths stay inside their root', () => {
  assert.strictEqual(B.clean('a/./b//c'), 'a/b/c');
  assert.strictEqual(B.clean('a/../b'), 'b');
  assert.strictEqual(B.clean('../x'), null);
  assert.strictEqual(B.clean('a/.git/config'), null);
  assert.strictEqual(B.relativeTo('docs/specs', '../plan.md#top'), 'docs/plan.md');
  assert.strictEqual(B.relativeTo('docs', 'design%20v2.html?x=1'), 'docs/design v2.html');
  assert.strictEqual(B.relativeTo('', '../../etc/passwd'), null);
  assert.strictEqual(B.relativeTo('docs', '#anchor'), null);
  assert.strictEqual(B.parentOf('a/b/c.md'), 'a/b');
  assert.strictEqual(B.parentOf('c.md'), '');
  assert.strictEqual(B.baseOf('a/b/c.md'), 'c.md');
});

test('a place has one link, which keeps its slashes readable', () => {
  assert.strictEqual(B.href('demo', { machine: 'alpha', root: 'notes', path: 'a b/c.md' }), '#/projects/demo?tab=files&machine=alpha&root=notes&path=a%20b/c.md');
  assert.strictEqual(B.href('demo', { machine: 'alpha', root: 'demo', worktree: 'spec-f2', path: '' }), '#/projects/demo?tab=files&machine=alpha&root=demo&worktree=spec-f2');
});

test('the view chooses how to show a file by its name, then by the type the console sniffed', () => {
  assert.strictEqual(B.viewOf('shot.PNG', 10), 'image');
  assert.strictEqual(B.viewOf('spec.pdf', 10), 'open');
  assert.strictEqual(B.viewOf('photo.heic', 10), 'open');
  assert.strictEqual(B.viewOf('bundle.zip', 10), 'binary');
  assert.strictEqual(B.viewOf('design.html', 10), 'fetch');
  assert.strictEqual(B.viewOf('icon.svg', 10), 'fetch');
  assert.strictEqual(B.viewOf('huge.log', 10485761), 'large');
  assert.strictEqual(B.shownAs('text/html; charset=utf-8'), 'html');
  assert.strictEqual(B.shownAs('text/markdown; charset=utf-8'), 'markdown');
  assert.strictEqual(B.shownAs('text/plain; charset=utf-8'), 'text');
  assert.strictEqual(B.shownAs('application/octet-stream'), 'binary');
  assert.strictEqual(B.shownAs('image/png'), 'image');
});

test('an HTML page that loads files beside it is noticed', () => {
  assert.ok(B.loadsNeighbours('<link rel="stylesheet" href="style.css">'));
  assert.ok(B.loadsNeighbours('<script src="./app.js"></script>'));
  assert.ok(B.loadsNeighbours('<img src=img/logo.png>'));
  assert.ok(!B.loadsNeighbours('<script>inline()</script><img src="data:image/png;base64,AAAA">'));
  assert.ok(!B.loadsNeighbours('<link rel="icon" href="favicon.ico"><a href="other.html">x</a>'));
  assert.ok(!B.loadsNeighbours('<script src="https://cdn.example/x.js"></script>'));
});

test('plain text splits into its code spans', () => {
  assert.deepStrictEqual(B.codeSpans('See `docs/a.md` and `b`.'), [
    { code: false, text: 'See ' }, { code: true, text: 'docs/a.md' }, { code: false, text: ' and ' }, { code: true, text: 'b' }, { code: false, text: '.' },
  ]);
  assert.deepStrictEqual(B.codeSpans('no spans'), [{ code: false, text: 'no spans' }]);
  assert.deepStrictEqual(B.codeSpans('an `open span'), [{ code: false, text: 'an `open span' }]);
});

test('text becomes numbered lines without a last empty one', () => {
  assert.deepStrictEqual(B.numbered('a\r\nb\n'), ['a', 'b']);
  assert.deepStrictEqual(B.numbered(''), ['']);
});


test('file links remain retryable after resolver or preview authentication failure', async () => {
  const fs = require('node:fs'), vm = require('node:vm');
  for (const failure of ['resolver', 'preview']) {
    let listener, replaced = false, attempts = 0, toasts = 0;
    const node = { addEventListener: (_name, fn) => { listener = fn; }, replaceWith: () => { replaced = true; } };
    const window = {
      LabUtil: { h: tag => tag === 'a' ? node : {} },
      LabUI: { toast: () => { toasts++; } },
      LabAPI: { resolveFile: () => { attempts++; return failure === 'resolver' ? Promise.reject({ status: attempts === 1 ? 401 : 404 }) : Promise.resolve({}); }, fileURL: () => '/example' },
      fetch: () => Promise.resolve({ ok: false, status: attempts === 1 ? 401 : 404 }),
    };
    vm.runInNewContext(fs.readFileSync(__dirname + '/browse.js', 'utf8'), { window });
    window.LabBrowse.fileLink({ lane: 'alpha' })('plan.md', 'Plan');
    const event = { preventDefault() {}, stopPropagation() {} };
    await listener(event);
    assert.equal(replaced, false, failure + ' 401 replaced the link');
    assert.equal(toasts, 1);
    await listener(event);
    assert.equal(attempts, 2);
    assert.equal(replaced, true, failure + ' 404 did not show missing');
  }
});
