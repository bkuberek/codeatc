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

test('versions are counted within one thread, also in a list that holds several', () => {
  const V = require('./viewer.js');
  const messages = [
    { id: 'msg-a', thread_id: 'T1', created_at: 100, from: { kind: 'session', handle: 'alpha-worker-1' }, attachments: [{ id: 'A', filename: 'report.md' }] },
    { id: 'msg-b', thread_id: 'T2', created_at: 200, from: { kind: 'session', handle: 'alpha-worker-1' }, attachments: [{ id: 'B', filename: 'report.md' }] },
    { id: 'msg-c', thread_id: 'T1', created_at: 300, from: { kind: 'owner' }, attachments: [{ id: 'C', filename: 'report.md' }] },
  ];
  assert.deepStrictEqual(F.threadFiles(messages, 'T1').map((f) => f.id), ['A', 'C']);
  assert.deepStrictEqual(F.threadFiles(messages, 'T2').map((f) => f.id), ['B']);
  assert.strictEqual(F.threadFiles(messages).length, 3);
  assert.deepStrictEqual(F.threadFiles(messages, 'T1')[1], { id: 'C', filename: 'report.md', from: 'you', at: 300 });
  // The report of thread T2 is its only version; the two of T1 are v1 and v2.
  const t2 = F.threadFiles(messages, 'T2');
  assert.strictEqual(V.versionsOf(t2[0], t2).list.length, 1);
  const t1 = F.threadFiles(messages, 'T1');
  assert.deepStrictEqual(V.versionsOf(t1[0], t1).list.map((f) => f.id), ['A', 'C']);
  // A session's conversation holds several threads: each message reads the versions of its own thread.
  const conv = fs.readFileSync(path.join(__dirname, 'conversation.js'), 'utf8');
  assert.ok(/threadFiles\(messages, m\.thread_id\)/.test(conv), 'conversation.js reads the versions of the message\'s thread');
  assert.ok(!/threadFiles\(messages\)/.test(conv), 'conversation.js reads versions across threads');
});

test('a text is read up to its limit and no byte past it', async () => {
  const big = new Uint8Array(1048576).fill(0x61);
  const one = await F.readText(new Response(big), 16384);
  assert.strictEqual(one.text.length, 16384);
  assert.strictEqual(one.partial, true);
  const whole = await F.readText(new Response('short\n'), 16384);
  assert.deepStrictEqual(whole, { text: 'short\n', partial: false });
  // Without a stream to read, the text is cut all the same.
  const plain = await F.readText({ text: () => Promise.resolve('abcdef') }, 4);
  assert.deepStrictEqual(plain, { text: 'abcd', partial: true });
});

test('the pages that show files listen to no message event, so a frame cannot reach them', () => {
  for (const f of ['files.js', 'viewer.js', 'review.js', 'requests.js', 'markdown.js', 'messages.js', 'control.js', 'app.js']) {
    const src = fs.readFileSync(path.join(__dirname, f), 'utf8').replace(/\/\/.*$/gm, '');
    assert.ok(!/addEventListener\(\s*['"]message['"]/.test(src) && !/\bonmessage\b/.test(src), f + ' listens to message');
  }
});

test('no script of the UI builds markup from a string', () => {
  const dir = __dirname;
  for (const f of ['markdown.js', 'files.js', 'viewer.js', 'review.js', 'requests.js', 'messages.js']) {
    const src = fs.readFileSync(path.join(dir, f), 'utf8').replace(/\/\/.*$/gm, '');
    assert.ok(!/innerHTML|outerHTML|insertAdjacentHTML|document\.write/.test(src), f + ' builds markup from a string');
  }
});
