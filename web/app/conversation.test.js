'use strict';
const test = require('node:test');
const assert = require('node:assert');
const C = require('./conversation.js');

const owner = { kind: 'owner', id: 'owner', name: 'owner' };
const worker = { kind: 'session', id: 'LANE-W', name: 'demo-worker-1' };

function msg(id, at, extra) {
  return Object.assign({ id: id, created_at: at, updated_at: at, from: worker, to: owner, state: 'admitted', kind: 'instruction', body: 'text ' + id }, extra || {});
}
function mine(id, at, extra) {
  return msg(id, at, Object.assign({ from: owner, to: worker, state: 'handed_off' }, extra || {}));
}
const ids = (list) => list.map((m) => m.id);

test('a page, which the route answers newest first, reads oldest first', () => {
  const page = [msg('c', 3), msg('b', 2), msg('a', 1)];
  assert.deepStrictEqual(ids(C.oldestFirst(page)), ['a', 'b', 'c']);
  assert.deepStrictEqual(ids(C.oldestFirst([msg('b', 5), msg('a', 5)])), ['a', 'b'], 'the ID orders messages of one moment');
  assert.deepStrictEqual(page.map((m) => m.id), ['c', 'b', 'a'], 'the page is not changed');
});

test('a refresh replaces what changed and names what is new', () => {
  const current = [msg('a', 1), msg('b', 2), msg('c', 3)];
  const fresh = [msg('d', 4), msg('c', 3), Object.assign(msg('b', 2), { updated_at: 9, state: 'replied' })];
  const r = C.merge(current, fresh, false);
  assert.deepStrictEqual(ids(r.messages), ['b', 'c', 'd'], 'a refresh that read everything is the whole list: a is gone');
  assert.deepStrictEqual(r.added, ['d']);
  assert.deepStrictEqual(r.changed, ['b']);
  assert.strictEqual(r.messages[0].state, 'replied');
});

test('a refresh that did not read everything keeps the older messages the list holds', () => {
  const current = [msg('a', 1), msg('b', 2), msg('c', 3), msg('d', 4)];
  const r = C.merge(current, [msg('e', 5), msg('d', 4), msg('c', 3)], true);
  assert.deepStrictEqual(ids(r.messages), ['a', 'b', 'c', 'd', 'e']);
  assert.deepStrictEqual(r.added, ['e']);
  assert.deepStrictEqual(r.changed, []);
  const same = C.merge(current, [msg('d', 4), msg('c', 3)], true);
  assert.deepStrictEqual(same.added.concat(same.changed), [], 'nothing moved, nothing to redraw');
});

test('an older page goes above the list, once', () => {
  const current = [msg('c', 3), msg('d', 4)];
  assert.deepStrictEqual(ids(C.prepend(current, [msg('b', 2), msg('a', 1)])), ['a', 'b', 'c', 'd']);
  assert.deepStrictEqual(ids(C.prepend(current, [msg('c', 3), msg('b', 2)])), ['b', 'c', 'd'], 'a message read twice shows once');
  assert.deepStrictEqual(ids(C.prepend([], [msg('b', 2), msg('a', 1)])), ['a', 'b']);
});

test('a refresh reads as many messages as are loaded, a page at least and 100 at most', () => {
  assert.strictEqual(C.limitFor(0), 20);
  assert.strictEqual(C.limitFor(20), 20);
  assert.strictEqual(C.limitFor(45), 45);
  assert.strictEqual(C.limitFor(250), 100);
});

test('a list within 24 px of its foot stays at its foot, and any other keeps its place and offers New messages', () => {
  assert.strictEqual(C.atBottom({ scrollTop: 500, scrollHeight: 1000, clientHeight: 500 }), true);
  assert.strictEqual(C.atBottom({ scrollTop: 476, scrollHeight: 1000, clientHeight: 500 }), true, '24 px from the foot');
  assert.strictEqual(C.atBottom({ scrollTop: 475, scrollHeight: 1000, clientHeight: 500 }), false);
  assert.deepStrictEqual(C.refreshPlan(true, { added: ['x'] }), { scroll: 'bottom', notice: false });
  assert.deepStrictEqual(C.refreshPlan(false, { added: ['x'] }), { scroll: 'keep', notice: true });
  assert.deepStrictEqual(C.refreshPlan(false, { added: [] }), { scroll: 'keep', notice: false }, 'a changed message offers nothing');
});

test('older messages above keep the message the owner was looking at in place', () => {
  assert.strictEqual(C.anchoredTop(120, 1000, 1640), 760);
  assert.strictEqual(C.anchoredTop(0, 1000, 1000), 0);
});

test('the reply goes to the newest message of the session that waits for the owner', () => {
  const list = [msg('a', 1), msg('b', 2), mine('c', 3), msg('d', 4, { state: 'replied' })];
  assert.strictEqual(C.replyTarget(list).id, 'b');
  assert.strictEqual(C.replyTarget([mine('c', 3)]), null, 'the owner\'s own message waits for nobody');
  assert.strictEqual(C.replyTarget([]), null);
  assert.strictEqual(C.replyTarget(null), null);
});

test('the reply never goes to an approval or an open owner request, which only the Approvals page answers', () => {
  const list = [msg('a', 1), msg('b', 2, { approval_pending: true }), msg('c', 3, { request_id: 'R1', request_state: 'at_owner' })];
  assert.strictEqual(C.replyTarget(list).id, 'a');
  const closed = msg('d', 4, { request_id: 'R2', request_state: 'answered' });
  assert.strictEqual(C.replyTarget([msg('a', 1), closed]).id, 'd', 'a settled request is an ordinary message');
});

test('the line above the composer names the message in 60 characters', () => {
  const noon = new Date(2026, 11, 26, 12, 5).getTime();
  const short = msg('a', noon, { body: 'Which\nbranch   should I use?' });
  assert.strictEqual(C.replyLine(short, noon), 'Replying to 12:05 · Which branch should I use?');
  const long = msg('b', noon, { body: 'x'.repeat(80) });
  assert.strictEqual(C.replyLine(long, noon), 'Replying to 12:05 · ' + 'x'.repeat(60) + '…');
});

test('a time is HH:MM, with the date when it is not today', () => {
  const now = new Date(2026, 11, 26, 18, 0).getTime();
  assert.strictEqual(C.timeLabel(new Date(2026, 11, 26, 7, 4).getTime(), now), '07:04');
  assert.strictEqual(C.timeLabel(new Date(2026, 11, 25, 23, 59).getTime(), now), 'Dec 25, 23:59');
  assert.strictEqual(C.timeLabel(new Date(2025, 11, 26, 9, 30).getTime(), now), 'Dec 26, 09:30', 'a day a year ago is not today');
});

test('the owner\'s messages say how they were delivered, in the state badges\' colours', () => {
  const word = (state, extra) => C.statusOf(mine('m', 1, Object.assign({ state: state }, extra || {})))[0];
  assert.deepStrictEqual([word('queued').text, word('queued').kind], ['Queued', 'muted']);
  assert.strictEqual(word('at_worker').text, 'At machine');
  assert.strictEqual(word('handed_off').text, 'Handed off');
  assert.deepStrictEqual([word('admitted').text, word('admitted').kind], ['Delivered', 'ok']);
  assert.deepStrictEqual([word('replied').text, word('replied').kind], ['Replied', 'ok']);
  assert.deepStrictEqual([word('expired').text, word('expired').kind], ['Expired', 'dim']);
  const refused = word('refused', { reason: 'lane_ended' });
  assert.deepStrictEqual([refused.text, refused.kind, refused.reason], ['Refused', 'bad', 'lane ended']);
});

test('the session\'s messages say that they need an answer, or that they are notices', () => {
  assert.deepStrictEqual(C.statusOf(msg('a', 1)), []);
  assert.deepStrictEqual(C.statusOf(msg('a', 1, { needs_answer: true })), [{ text: 'Needs answer', kind: 'warn' }]);
  assert.deepStrictEqual(C.statusOf(msg('a', 1, { kind: 'notice' })), [{ text: 'Notice', kind: 'muted' }]);
});

test('the owner\'s broadcast and the answers to one link to the broadcast', () => {
  assert.deepStrictEqual(C.tagsOf(mine('a', 1, { broadcast_id: 'B1' })), [{ text: 'Broadcast', href: '#/broadcasts/B1' }]);
  assert.deepStrictEqual(C.tagsOf(msg('a', 1, { reply_to_broadcast_id: 'B1' })), [{ text: 'Reply to your broadcast', href: '#/broadcasts/B1' }]);
  assert.deepStrictEqual(C.tagsOf(mine('a', 1)), []);
  assert.deepStrictEqual(C.tagsOf(msg('a', 1, { broadcast_id: 'B1' })), [], 'only the owner\'s message is a broadcast');
});

test('a message of an approval or an open request links to the page that answers it', () => {
  assert.deepStrictEqual(C.approvalLink(msg('a', 1, { request_id: 'R 1', request_state: 'at_owner' })), { text: 'Answer in Approvals', href: '#/approvals?request=R%201' });
  assert.deepStrictEqual(C.approvalLink(msg('a', 1, { approval_pending: true })), { text: 'Decide in Approvals', href: '#/approvals' });
  assert.strictEqual(C.approvalLink(msg('a', 1)), null);
});

test('a body of more than 12 lines is cut', () => {
  assert.strictEqual(C.needsMore('one\ntwo'), false);
  assert.strictEqual(C.needsMore(Array(12).fill('x').join('\n')), false);
  assert.strictEqual(C.needsMore(Array(13).fill('x').join('\n')), true);
  assert.strictEqual(C.needsMore('x'.repeat(2000)), true, 'a long line wraps into many');
});

test('the messages that are unread are the ones to mark read', () => {
  assert.deepStrictEqual(C.unreadIds([msg('a', 1, { unread: true }), msg('b', 2), msg('c', 3, { unread: true })]), ['a', 'c']);
  assert.deepStrictEqual(C.unreadIds(null), []);
});

test('a live event concerns the conversation when the message is to the lane or from it', () => {
  const event = (data, type) => ({ type: type || 'message.changed', data: data });
  assert.strictEqual(C.matches(event({ to_lane_id: 'L1' }), 'L1'), true);
  assert.strictEqual(C.matches(event({ from_kind: 'session', from_id: 'L1' }), 'L1'), true);
  assert.strictEqual(C.matches(event({ from_kind: 'session', from_id: 'L2', to_lane_id: 'L3' }), 'L1'), false);
  assert.strictEqual(C.matches(event({ from_kind: 'owner', from_id: 'L1' }), 'L1'), false, 'only a session\'s own ID counts as its sender');
  assert.strictEqual(C.matches(event({ to_lane_id: 'L1' }, 'message.dismissed'), 'L1'), false);
  assert.strictEqual(C.matches({ type: 'message.changed' }, 'L1'), false);
});

test('the composer is off while the session cannot receive, and says why', () => {
  assert.deepStrictEqual(C.composerState({ can_receive: true }, false, false, 'hi'), { enabled: true, note: '', canSend: true });
  assert.deepStrictEqual(C.composerState(null, false, false, 'hi'), { enabled: true, note: '', canSend: true }, 'before the first read');
  const off = C.composerState({ can_receive: false, receive_reason: 'the session has ended' }, true, false, 'hi');
  assert.deepStrictEqual([off.enabled, off.canSend, off.note], [false, false, 'the session has ended']);
  assert.strictEqual(C.composerState({ can_receive: false }, true, false, '').note, 'This session has ended.');
  assert.strictEqual(C.composerState({ can_receive: true }, false, true, 'hi').canSend, false, 'Send is off while it sends');
  assert.strictEqual(C.composerState({ can_receive: true }, false, false, ' \n ').canSend, false, 'no text, nothing to send');
});

test('a send goes to the lane, as a reply only while the reply is on and something waits', () => {
  const target = msg('w', 1);
  assert.deepStrictEqual(C.sendArgs('L1', 'ok', target, true), { to: 'lane:L1', body: 'ok', replyTo: 'w' });
  assert.deepStrictEqual(C.sendArgs('L1', 'ok', target, false), { to: 'lane:L1', body: 'ok', replyTo: null });
  assert.deepStrictEqual(C.sendArgs('L1', 'ok', null, true), { to: 'lane:L1', body: 'ok', replyTo: null });
});

test('the text of an unsent message is kept for each lane', () => {
  const d = C.drafts();
  d.set('L1', 'half a thought');
  d.set('L2', 'another');
  assert.strictEqual(d.get('L1'), 'half a thought');
  assert.strictEqual(d.get('L3'), '');
  d.set('L1', '');
  assert.strictEqual(d.get('L1'), '', 'a sent message leaves nothing behind');
  assert.strictEqual(d.get('L2'), 'another');
});

test('only the newest ticket of a kind of read is live, and a dropped one leaves none', () => {
  const t = C.tickets();
  const a = t.take(), b = t.take();
  assert.strictEqual(t.live(a), false, 'a read that started before another is stale');
  assert.strictEqual(t.live(b), true);
  t.drop();
  assert.strictEqual(t.live(b), false, 'a stop makes the reads in flight stale');
  assert.strictEqual(t.live(t.take()), true);
});

test('tickets of two kinds of read do not cancel each other', () => {
  const reads = C.tickets(), olders = C.tickets();
  const older = olders.take();
  reads.take();
  assert.strictEqual(olders.live(older), true, 'a refresh that starts while an older page is read leaves that page live');
});

test('a screen reader hears the messages of the session that a refresh added, and never the owner\'s', () => {
  assert.strictEqual(C.announcement('demo-worker-1', []), '');
  assert.strictEqual(C.announcement('demo-worker-1', undefined), '');
  assert.strictEqual(C.announcement('demo-worker-1', [mine('m1', 1)]), '', 'the owner\'s own message is not announced');
  assert.strictEqual(C.announcement('demo-worker-1', [msg('m2', 2, { body: 'Done\n  with   it' })]), 'demo-worker-1: Done with it');
  assert.strictEqual(C.announcement('demo-worker-1', [msg('a', 3), mine('b', 4), msg('c', 5)]), '2 new messages from demo-worker-1');
  const long = C.announcement('demo-worker-1', [msg('m6', 6, { body: 'x'.repeat(100) })]);
  assert.strictEqual(long, 'demo-worker-1: ' + 'x'.repeat(C.QUOTE_CHARS) + '…', 'a long message is cut');
});

test('a send clears the composer only when the draft is what it sent', () => {
  const f1 = { name: 'a.png' }, f2 = { name: 'b.png' };
  assert.strictEqual(C.sameDraft({ body: 'hi', files: [f1] }, { body: 'hi', files: [f1] }), true);
  assert.strictEqual(C.sameDraft({ body: 'hi', files: [] }, { body: 'hi' }), true, 'no files either way');
  assert.strictEqual(C.sameDraft({ body: 'hi', files: [] }, { body: 'hi there', files: [] }), false, 'the owner went on typing');
  assert.strictEqual(C.sameDraft({ body: 'hi', files: [f1] }, { body: 'hi', files: [f1, f2] }), false, 'a file was added');
  assert.strictEqual(C.sameDraft({ body: 'hi', files: [f1] }, { body: 'hi', files: [f2] }), false, 'a file was swapped');
});
