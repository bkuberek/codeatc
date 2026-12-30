'use strict';
const test = require('node:test');
const assert = require('node:assert');
const S = require('./selection.js');

const owner = { kind: 'owner', id: 'owner', name: 'owner' };
const worker = { kind: 'session', id: 'LANE-W', name: 'worker' };
const boss = { kind: 'session', id: 'LANE-B', name: 'boss' };

function msg(id, from, extra) {
  return Object.assign({ id: id, from: from, to: owner, state: 'admitted', kind: 'instruction', created_at: 1000 }, extra || {});
}

test('awaiting is a session\'s unanswered message to the owner that no approval decides', () => {
  assert.strictEqual(S.awaiting(msg('a', worker)), true);
  assert.strictEqual(S.awaiting(msg('a', worker, { kind: 'notice' })), true, 'a notice of a session can be dismissed too');
  assert.strictEqual(S.awaiting(msg('a', worker, { state: 'replied' })), false);
  assert.strictEqual(S.awaiting(msg('a', { kind: 'system', id: 'console' })), false, 'a notice of the console waits for nobody');
  assert.strictEqual(S.awaiting(msg('a', boss, { approval_pending: true })), false, 'only the decision answers an approval');
  assert.strictEqual(S.awaiting(msg('a', owner, { to: worker, state: 'queued' })), false, 'the owner\'s own message');
  assert.strictEqual(S.awaiting(null), false);
});

test('prune keeps what is selected and still waits, so a refresh keeps the selection but not an answered message', () => {
  const list = [msg('a', worker), msg('b', worker, { state: 'replied' }), msg('c', boss)];
  assert.deepStrictEqual(S.prune({ a: true, b: true, gone: true }, list), { a: true });
  assert.deepStrictEqual(S.prune({ a: true }, []), {});
});

test('summary answers messages of one session together, with the newest as the one the answer replies to', () => {
  const list = [
    msg('c', worker, { created_at: 3000 }), msg('x', boss, { created_at: 2500 }), msg('b', worker, { created_at: 2000 }),
    msg('a', worker, { created_at: 2000 }), msg('r', worker, { state: 'replied', created_at: 4000 }),
  ];
  const s = S.summary({ a: true, b: true, c: true, r: true }, list);
  assert.deepStrictEqual(s.ids, ['c', 'b', 'a'], 'a message answered already drops out');
  assert.strictEqual(s.count, 3);
  assert.strictEqual(s.sender.id, 'LANE-W');
  assert.strictEqual(s.newest, 'c');
  assert.strictEqual(s.canAnswer, true);
  assert.strictEqual(s.canMark, true);
  assert.strictEqual(s.why, '');

  const tie = S.summary({ a: true, b: true }, list);
  assert.strictEqual(tie.newest, 'b', 'a tie of times goes to the larger ID, as the console orders them');
});

test('summary turns the answer off for two senders or an ended one, and keeps mark and dismiss', () => {
  const list = [msg('a', worker), msg('x', boss)];
  const mixed = S.summary({ a: true, x: true }, list);
  assert.strictEqual(mixed.sender, null);
  assert.strictEqual(mixed.canAnswer, false);
  assert.strictEqual(mixed.canMark, true);
  assert.match(mixed.why, /more than one session/);

  const ended = S.summary({ a: true }, [msg('a', Object.assign({}, worker, { ended: true }))]);
  assert.strictEqual(ended.canAnswer, false);
  assert.strictEqual(ended.canMark, true);
  assert.match(ended.why, /ended/);

  const none = S.summary({}, list);
  assert.strictEqual(none.count, 0);
  assert.strictEqual(none.canMark, false);
  assert.strictEqual(none.canAnswer, false);
  assert.strictEqual(none.newest, '');
});

test('summary keeps to the limits of the routes', () => {
  const many = [];
  const picked = {};
  for (let i = 0; i < S.MAX_MARK + 1; i++) { many.push(msg('m' + i, worker, { created_at: i })); picked['m' + i] = true; }
  const over = S.summary(picked, many);
  assert.strictEqual(over.canMark, false);
  assert.strictEqual(over.canAnswer, false);
  assert.match(over.why, /at most 100/);

  const answerOnly = {};
  for (let i = 0; i < S.MAX_ANSWER + 1; i++) answerOnly['m' + i] = true;
  const fiftyOne = S.summary(answerOnly, many);
  assert.strictEqual(fiftyOne.canMark, true);
  assert.strictEqual(fiftyOne.canAnswer, false);
  assert.match(fiftyOne.why, /at most 50/);
});

test('resolutionLabel names how the owner closed a message without a reply', () => {
  assert.strictEqual(S.resolutionLabel({ state: 'replied', resolution: 'answered' }), 'answered elsewhere');
  assert.strictEqual(S.resolutionLabel({ state: 'replied', resolution: 'dismissed' }), 'dismissed');
  assert.strictEqual(S.resolutionLabel({ state: 'replied', reply: 'yes' }), '');
  assert.strictEqual(S.resolutionLabel(undefined), '');
});

test('replyText drops the quote of a reply to a notice of the console, and nothing else', () => {
  const n = '01JF4ABCDEFGHJKMNPQRSTVWXY';
  assert.strictEqual(S.replyText('Re: the console\'s notice ' + n + ' to the owner\n> Worker w-1 ended.\n> \n> Branch: x.\n\nPick it up.'), 'Pick it up.');
  assert.strictEqual(S.replyText('Re: the console\'s notice ' + n + ' to the owner\n> Worker w-1 ended.\n\nPick it up.\n> not a quote'), 'Pick it up.\n> not a quote');
  assert.strictEqual(S.replyText('Re: the console\'s notice 123 to the owner\n> x\n\ny'), 'Re: the console\'s notice 123 to the owner\n> x\n\ny');
  assert.strictEqual(S.replyText('Pick it up.\nRe: the console\'s notice ' + n + ' to the owner\n> x\n\ny'), 'Pick it up.\nRe: the console\'s notice ' + n + ' to the owner\n> x\n\ny');
});

test('replyText drops the line of an answer to several messages, and nothing else', () => {
  const a = '01MAD2YPT62K4QPNWVM3Q7G4JM', b = '01MAD2YPTHZ979PM4510TN5JMN';
  assert.strictEqual(S.replyText('Answers ' + a + ', ' + b + '\n\nuse main'), 'use main');
  assert.strictEqual(S.replyText('Answers ' + a + '\n\nuse main'), 'use main');
  assert.strictEqual(S.replyText('Answers to your questions:\n\nuse main'), 'Answers to your questions:\n\nuse main');
  assert.strictEqual(S.replyText('yes\n\nAnswers ' + a + '\n\nno'), 'yes\n\nAnswers ' + a + '\n\nno');
  assert.strictEqual(S.replyText(undefined), '');
});

test('markOutcome says what a mark did in one sentence', () => {
  const answer = { marked: 2, results: [
    { id: 'a', result: 'marked' }, { id: 'b', result: 'marked' }, { id: 'c', result: 'unchanged' }, { id: 'd', result: 'skipped' },
    { id: 'e', result: 'not_found' }, { id: 'f', result: 'not_found' },
  ] };
  assert.strictEqual(S.markOutcome(answer, 'answered'), '2 messages marked answered; 1 was closed already; 1 does not wait for you; 2 are gone.');
  assert.strictEqual(S.markOutcome({ results: [{ id: 'a', result: 'marked' }] }, 'dismissed'), '1 message dismissed.');
  assert.strictEqual(S.markOutcome({ results: [{ id: 'a', result: 'unchanged' }, { id: 'b', result: 'unchanged' }] }, 'dismissed'), '2 were closed already.');
  assert.strictEqual(S.markOutcome({ results: [] }, 'answered'), 'Nothing changed.');
});

test('the message of an open owner request is not selected, marked or dismissed: its card on the Approvals page answers it', () => {
  const base = { to: { kind: 'owner' }, from: { kind: 'session', id: 's1' }, state: 'admitted' };
  assert.strictEqual(S.awaiting(base), true);
  assert.strictEqual(S.awaiting(Object.assign({ request_id: 'R1', request_state: 'at_owner' }, base)), false);
  assert.strictEqual(S.awaiting(Object.assign({ request_id: 'R1', request_state: 'at_coordinator' }, base)), false);
  assert.strictEqual(S.openRequest(Object.assign({ request_id: 'R1', request_state: 'answered' }, base)), false);
  assert.strictEqual(S.openRequest(base), false);
  const m = Object.assign({ id: 'a', request_id: 'R1', request_state: 'at_owner' }, base);
  assert.deepStrictEqual(S.prune({ a: true }, [m]), {});
  assert.strictEqual(S.summary({ a: true }, [m]).count, 0);
});

test('canReply is a session\'s message to the owner: a notice of the console has a reply of its own', () => {
  assert.strictEqual(S.canReply(msg('a', worker)), true);
  assert.strictEqual(S.canReply(msg('a', worker, { state: 'replied' })), true, 'a message answered already can be answered again');
  assert.strictEqual(S.canReply(msg('a', boss, { approval_pending: true })), true, 'a pending approval\'s request reaches its coordinator');
  assert.strictEqual(S.canReply(msg('a', { kind: 'system', id: 'console', name: 'console' }, { kind: 'notice' })), false);
  assert.strictEqual(S.canReply(msg('a', owner, { to: worker, state: 'queued' })), false, 'the owner\'s own message');
  assert.strictEqual(S.canReply(null), false);
});

test('noticeReply goes where the console names for a notice, or says why it takes none', () => {
  const console0 = { kind: 'system', id: 'console', name: 'the console' };
  const to = { kind: 'session', id: 'LANE-B', name: 'boss', address: 'coordinator:demo' };
  assert.deepStrictEqual(S.noticeReply(msg('a', console0, { kind: 'notice', notice_reply: { to: to } })), { to: to, why: '' });
  assert.deepStrictEqual(S.noticeReply(msg('a', console0, { kind: 'notice', state: 'replied', notice_reply: { to: to } })), { to: to, why: '' },
    'a notice replied already can be replied to again');
  const none = S.noticeReply(msg('a', console0, { kind: 'notice', notice_reply: { unavailable: 'No session is linked to this notice, so a reply has nowhere to go.' } }));
  assert.strictEqual(none.to, null);
  assert.strictEqual(none.why, 'No session is linked to this notice, so a reply has nowhere to go.');
  const ended = S.noticeReply(msg('a', console0, { kind: 'notice', notice_reply: { unavailable: 'The coordinator of demo-worker-1, demo-coordinator-1, has ended, so it cannot get a reply.' } }));
  assert.strictEqual(ended.to, null);
  assert.match(ended.why, /has ended/);
  assert.match(S.noticeReply(msg('a', console0, { kind: 'notice' })).why, /nowhere to go/, 'a console that names nothing gives a reason too');
  assert.strictEqual(S.noticeReply(msg('a', worker)), null, 'a session\'s message is answered as its sender\'s');
  assert.strictEqual(S.noticeReply(msg('a', console0, { to: worker, kind: 'notice' })), null, 'a notice to a session is not the owner\'s');
  assert.strictEqual(S.noticeReply(null), null);
});

test('a refresh of the inbox asks for every message loaded, the older pages too, within the route\'s limit', () => {
  assert.strictEqual(S.refreshLimit(0, 50, 1000), 50, 'the first load is one page');
  assert.strictEqual(S.refreshLimit(30, 50, 1000), 50, 'never less than a page');
  assert.strictEqual(S.refreshLimit(150, 50, 1000), 150, 'three pages loaded are three pages read again');
  assert.strictEqual(S.refreshLimit(1700, 50, 1000), 1000);
});

// deferred is a promise the test settles by hand, to land a read's answer when it chooses.
function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}
const tick = () => new Promise((res) => setImmediate(res));

test('reads: a refresh asked while an older page reads waits for it, so the page is kept', async () => {
  const r = S.reads();
  const log = [];
  let loaded = 1;
  const page = deferred();
  const more = r.more((current) => page.promise.then(() => { if (current()) { loaded += 1; log.push('page'); } }));
  const refresh = r.refresh(() => { log.push('refresh of ' + loaded); return Promise.resolve(); });
  await tick();
  assert.deepStrictEqual(log, [], 'the refresh did not start while the page read');
  page.resolve();
  await Promise.all([more, refresh]);
  assert.deepStrictEqual(log, ['page', 'refresh of 2']);
});

test('reads: an older page asked while a refresh reads runs after it, not dropped', async () => {
  const r = S.reads();
  const log = [];
  const first = deferred();
  const refresh = r.refresh(() => first.promise.then(() => log.push('refresh')));
  const more = r.more(() => { log.push('page'); return Promise.resolve(); });
  await tick();
  assert.deepStrictEqual(log, []);
  first.resolve();
  await Promise.all([refresh, more]);
  assert.deepStrictEqual(log, ['refresh', 'page']);
});

test('reads: refreshes asked while one waits to start join it', async () => {
  const r = S.reads();
  let runs = 0;
  const first = deferred();
  const running = r.refresh(() => { runs++; return first.promise; });
  await tick();
  const a = r.refresh(() => { runs++; return Promise.resolve(); });
  const b = r.refresh(() => { runs++; return Promise.resolve(); });
  assert.strictEqual(a, b, 'the second waiting refresh joins the first');
  first.resolve();
  await Promise.all([running, a, b]);
  assert.strictEqual(runs, 2, 'the running refresh and one more');
});

test('reads: a change of the filter skips an older page asked before it, waiting or landing', async () => {
  const r = S.reads();
  const log = [];
  const page = deferred();
  const inFlight = r.more((current) => page.promise.then(() => log.push(current() ? 'stale page kept' : 'stale page skipped')));
  await tick();
  const waiting = r.more(() => { log.push('queued stale page ran'); return Promise.resolve(); });
  r.reset();
  const fresh = r.refresh(() => { log.push('refresh'); return Promise.resolve(); });
  page.resolve();
  await Promise.all([inFlight, waiting, fresh]);
  assert.deepStrictEqual(log, ['stale page skipped', 'refresh']);
});

test('reads: a failed read does not stop the next one', async () => {
  const r = S.reads();
  const failed = r.more(() => Promise.reject(new Error('down')));
  let ran = false;
  const after = r.refresh(() => { ran = true; return Promise.resolve(); });
  await assert.rejects(failed, /down/);
  await after;
  assert.strictEqual(ran, true);
});
