'use strict';
const test = require('node:test');
const assert = require('node:assert');
const F = require('./termfiles.js');

const file = (name, size) => ({ name, size });

test('check lets 1 to 5 files of 1 byte to 10 MiB go, and says why others may not', () => {
  assert.deepStrictEqual(F.check([]), { files: [], error: '' });
  const two = [file('a.png', 10), file('b.md', F.MAX_BYTES)];
  assert.deepStrictEqual(F.check(two), { files: two, error: '' });
  assert.match(F.check(Array(6).fill(file('a.png', 1))).error, /at most 5 files/);
  assert.match(F.check([file('a.png', 1), file('empty.txt', 0)]).error, /^empty\.txt is empty/);
  assert.match(F.check([file('big.pdf', F.MAX_BYTES + 1)]).error, /^big\.pdf is larger than 10 MiB/);
  assert.match(F.check([file('', 0)]).error, /^The pasted image is empty/);
});

test('reason turns the buttons off for an unreachable machine and an atcd without terminal_files', () => {
  const machine = { name: 'beta', status: 'reachable', manifest: { features: ['terminals', 'terminal_files'] } };
  assert.strictEqual(F.reason(machine), '');
  assert.match(F.reason({ ...machine, status: 'unreachable' }), /^beta is unreachable/);
  assert.match(F.reason({ ...machine, manifest: { features: ['terminals'] } }), /atcd on beta cannot take files: upgrade it/);
  assert.match(F.reason({ name: 'beta', status: 'reachable' }), /cannot take files/);
  assert.match(F.reason(null), /Reading/);
});

test('hasFiles tells files from text in a paste or a drag', () => {
  assert.strictEqual(F.hasFiles(null), false);
  assert.strictEqual(F.hasFiles({ files: [], types: ['text/plain'] }), false);
  assert.strictEqual(F.hasFiles({ files: [file('a.png', 1)], types: [] }), true);
  // A drag over the screen names its files only by type until it drops.
  assert.strictEqual(F.hasFiles({ files: [], types: ['Files'] }), true);
});

test('the page says how far a delivery got, and what to do when it failed', () => {
  assert.strictEqual(F.uploading(0, 3), 'Uploading 1 of 3…');
  assert.strictEqual(F.typing('beta'), 'Typing on beta…');
  assert.strictEqual(F.outcome(null), null);
  assert.strictEqual(F.outcome({ state: 'pending', expired: false }), null);
  assert.deepStrictEqual(F.outcome({ state: 'delivered', file_count: 1 }), { ok: true, text: 'Typed 1 path. Add a message and press Enter.' });
  assert.match(F.outcome({ state: 'delivered', file_count: 3 }).text, /^Typed 3 paths/);
  for (const code of ['expired', 'fetch_failed', 'no_pane', 'type_failed', 'other']) {
    const o = F.outcome({ state: 'failed', code });
    assert.strictEqual(o.ok, false);
    assert.ok(o.text.length > 10, code);
  }
  assert.match(F.outcome({ state: 'pending', expired: true }).text, /did not take the files in time/);
  assert.deepStrictEqual(F.timedOut(), F.outcome({ state: 'failed', code: 'expired' }));
});
