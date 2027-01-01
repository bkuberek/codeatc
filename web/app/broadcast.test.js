'use strict';
const test = require('node:test');
const assert = require('node:assert');
const B = require('./broadcast.js');

test('a filter that names nothing is all sessions, and chosen sessions are counted', () => {
  assert.strictEqual(B.describe({}), 'All sessions');
  assert.strictEqual(B.describe(null), 'All sessions');
  assert.strictEqual(B.describe({ role: 'all' }), 'All sessions');
  assert.strictEqual(B.describe({ lanes: ['L1'] }), '1 chosen session');
  assert.strictEqual(B.describe({ lanes: ['L1', 'L2', 'L3'] }), '3 chosen sessions');
});

test('a selection in words joins the role, project, machine, states and nested sessions with a dot', () => {
  assert.strictEqual(B.describe({ role: 'coordinators' }), 'Coordinators');
  assert.strictEqual(B.describe({ role: 'workers' }), 'Workers');
  assert.strictEqual(B.describe({ role: 'roles' }), 'Project roles');
  assert.strictEqual(B.describe({ role: 'roles', role_slug: 'reviewer' }), 'Role reviewer');
  assert.strictEqual(B.describe({ role: 'driven' }), 'My own sessions');
  assert.strictEqual(B.describe({ role: 'coordinators', project: 'demo', machine: 'beta', states: ['idle'], include_nested: true }),
    'Coordinators · demo · on beta · idle · with nested');
  assert.strictEqual(B.describe({ project: 'demo' }), 'demo');
});

test('the states join with "or", in words', () => {
  assert.strictEqual(B.describe({ states: ['idle', 'working'] }), 'idle or working');
  assert.strictEqual(B.describe({ states: ['starting', 'waiting_for_input'] }), 'starting or waiting for input');
  assert.strictEqual(B.describe({ role: 'workers', states: ['waiting_for_input'] }), 'Workers · waiting for input');
});

test('the filter is sent without the fields that name nothing, and all roles is the default', () => {
  assert.deepStrictEqual(B.selectionOf(B.defaultFilter()), {});
  assert.deepStrictEqual(B.selectionOf({ role: 'roles', role_slug: 'planner', project: 'demo', machine: 'alpha', states: ['idle', 'working'], include_nested: true }),
    { role: 'roles', role_slug: 'planner', project: 'demo', machine: 'alpha', states: ['working', 'idle'], include_nested: true }, 'the states keep the form\'s order');
  assert.deepStrictEqual(B.selectionOf({ role: 'workers', role_slug: 'planner' }), { role: 'workers' }, 'a role slug goes only with project roles');
  assert.deepStrictEqual(B.lanesSelection(['L1', 'L2']), { lanes: ['L1', 'L2'] });
});

test('a stream goes with its project, and the description names it', () => {
  assert.deepStrictEqual(B.selectionOf({ project: 'shop', stream: 'billing' }), { project: 'shop', stream: 'billing' });
  assert.deepStrictEqual(B.selectionOf({ stream: 'billing' }), {}, 'a stream without its project is left out');
  assert.strictEqual(B.normalizeFilter({ stream: 'billing' }).stream, '', 'a remembered stream needs its project');
  assert.strictEqual(B.describe({ project: 'shop', stream: 'billing' }), 'shop · stream billing');
});

test('a remembered filter keeps only what the form can show', () => {
  assert.deepStrictEqual(B.normalizeFilter(null), B.defaultFilter());
  assert.deepStrictEqual(B.normalizeFilter('x'), B.defaultFilter());
  const f = B.normalizeFilter({ role: 'nobody', role_slug: 'x', project: 5, machine: 'beta', states: ['idle', 'pending', 'working', 'idle'], include_nested: 'yes' });
  assert.deepStrictEqual(f, { role: 'all', role_slug: '', project: '', stream: '', machine: 'beta', states: ['working', 'idle'], include_nested: false });
  assert.strictEqual(B.normalizeFilter({ role: 'roles', role_slug: 'reviewer' }).role_slug, 'reviewer');
});

test('the project roles menu lists the role slugs of the live sessions, sorted', () => {
  const sessions = [
    { role: 'worker', state: 'working' }, { role: 'planner', state: 'idle' }, { role: 'coordinator', state: 'working' },
    { role: 'reviewer', state: 'idle' }, { role: 'planner', state: 'working' }, { role: 'driven', state: 'idle' },
    { role: 'architect', state: 'ended' }, { role: '', state: 'idle' },
  ];
  assert.deepStrictEqual(B.roleSlugs(sessions), ['planner', 'reviewer']);
  assert.deepStrictEqual(B.roleSlugs(null), []);
});

test('a session is chosen or let go by a toggle', () => {
  assert.deepStrictEqual(B.toggleChosen([], 'A'), { ids: ['A'], added: true, refused: false });
  assert.deepStrictEqual(B.toggleChosen(['A', 'B'], 'A'), { ids: ['B'], added: false, refused: false });
  const set = ['A'];
  B.toggleChosen(set, 'B');
  assert.deepStrictEqual(set, ['A'], 'the set given is not changed');
});

test('at most 50 sessions are chosen, and a toggle past that is refused', () => {
  const full = Array.from({ length: 50 }, (_, i) => 'L' + i);
  const refused = B.toggleChosen(full, 'extra');
  assert.deepStrictEqual([refused.refused, refused.added, refused.ids.length], [true, null, 50]);
  const taken = B.toggleChosen(full, 'L7');
  assert.deepStrictEqual([taken.refused, taken.added, taken.ids.length], [false, false, 49], 'a chosen session can always be taken out');
  assert.strictEqual(B.toggleChosen(full.slice(0, 49), 'extra').ids.length, 50);
  assert.strictEqual(B.toggleChosen(['A', 'B'], 'C', 2).refused, true, 'the cap can be given');
});

test('a chosen session that is no longer live leaves the set, and the others keep their order', () => {
  const sessions = [{ lane_id: 'A', state: 'working' }, { lane_id: 'B', state: 'ended' }, { lane_id: 'D', state: 'idle' }, { lane_id: 'F', state: 'failed' }];
  assert.deepStrictEqual(B.pruneChosen(['D', 'A', 'B', 'C', 'F'], sessions), { ids: ['D', 'A'], left: ['B', 'C', 'F'] });
  assert.deepStrictEqual(B.pruneChosen([], sessions), { ids: [], left: [] });
  assert.deepStrictEqual(B.pruneChosen(['A'], null), { ids: [], left: ['A'] });
});

test('the chosen sessions are listed with what is known of them, and the ones the page\'s filters hide say so', () => {
  const known = { A: { handle: 'demo-worker-1', project: 'demo', state: 'working' }, B: { handle: 'demo-worker-2', project: '', state: 'idle' } };
  const rows = B.chosenRows(['A', 'B', 'Z'], known, new Set(['A']));
  assert.deepStrictEqual(rows.map((r) => [r.id, r.handle, r.hidden]), [['A', 'demo-worker-1', false], ['B', 'demo-worker-2', true], ['Z', 'Z', true]]);
  assert.strictEqual(B.chosenRows(['A'], known, null)[0].hidden, false, 'with no filters nothing is hidden');
  assert.strictEqual(B.chosenWords(1), '1 session chosen');
  assert.strictEqual(B.chosenWords(3), '3 sessions chosen');
});

function preview(extra) {
  return Object.assign({
    recipients: [
      { lane_id: 'A', handle: 'demo-coordinator-1', role: 'coordinator', state: 'idle', paused: true },
      { lane_id: 'B', handle: 'demo-worker-1', role: 'worker', state: 'working', unreachable: true },
      { lane_id: 'C', handle: 'demo-worker-2', role: 'worker', state: 'working' },
    ],
    skipped: [{ lane_id: 'D', handle: 'demo-worker-3', code: 'not_started', reason: 'the launch has not started' }],
    count: 3, cap: 50, over_cap: false, hands_off: false, rate: { used: 2, max: 30, retry_after_ms: 0 },
  }, extra || {});
}

test('the preview counts the sessions and says how many are paused or unreachable', () => {
  const n = B.previewNotes(preview(), null);
  assert.strictEqual(n.count, '3 sessions');
  assert.strictEqual(n.flags, '1 paused · 1 unreachable');
  assert.deepStrictEqual([n.handsOff, n.hidden, n.empty, n.overCap, n.rate], ['', '', '', '', '']);
  assert.strictEqual(B.previewNotes(preview({ recipients: [], count: 1 }), null).count, '1 session');
  assert.strictEqual(B.previewNotes(preview({ recipients: [{ lane_id: 'A' }], count: 1 }), null).flags, '');
});

test('the preview says when hands off is on, and how many recipients the page hides', () => {
  assert.strictEqual(B.previewNotes(preview({ hands_off: true }), null).handsOff, 'Hands off is on; owner messages still reach sessions.');
  assert.strictEqual(B.previewNotes(preview(), new Set(['A'])).hidden, '2 of them are hidden by the page\'s filters');
  assert.strictEqual(B.previewNotes(preview(), new Set(['A', 'B', 'C'])).hidden, '');
});

test('the preview says when no session matches and when there are too many', () => {
  assert.strictEqual(B.previewNotes(preview({ recipients: [], count: 0 }), null).empty, 'No session matches.');
  assert.strictEqual(B.previewNotes(preview({ count: 51, over_cap: true }), null).overCap, 'At most 50 sessions. Narrow the filter.');
});

test('at the rate limit the preview says when the next broadcast can go', () => {
  const now = new Date(2026, 11, 26, 10, 0).getTime();
  const rate = { used: 30, max: 30, retry_after_ms: 25 * 60 * 1000 };
  assert.strictEqual(B.rateLine(rate, now), 'You sent 30 broadcasts in the last hour. The next can go at 10:25.');
  assert.strictEqual(B.rateLine({ used: 29, max: 30, retry_after_ms: 0 }, now), '');
  assert.strictEqual(B.rateLine(undefined, now), '');
  assert.strictEqual(B.previewNotes(preview({ rate }), null, now).rate, 'You sent 30 broadcasts in the last hour. The next can go at 10:25.');
});

test('Send names the count and is on only when a broadcast can go', () => {
  const ok = { count: 12, over_cap: false, rate: { used: 1, max: 30 }, body: 'Pause new launches.', reading: false, failed: null, sending: false };
  assert.deepStrictEqual(B.sendState(ok), { label: 'Send to 12 sessions', enabled: true });
  assert.deepStrictEqual(B.sendState(Object.assign({}, ok, { count: 0 })), { label: 'Send', enabled: false });
  assert.strictEqual(B.sendState(Object.assign({}, ok, { over_cap: true })).enabled, false);
  assert.strictEqual(B.sendState(Object.assign({}, ok, { rate: { used: 30, max: 30 } })).enabled, false);
  assert.strictEqual(B.sendState(Object.assign({}, ok, { body: '  \n' })).enabled, false);
  assert.strictEqual(B.sendState(Object.assign({}, ok, { reading: true })).enabled, false);
  assert.strictEqual(B.sendState(Object.assign({}, ok, { failed: new Error('x') })).enabled, false);
  assert.strictEqual(B.sendState(Object.assign({}, ok, { sending: true })).enabled, false);
  assert.strictEqual(B.sendState(Object.assign({}, ok, { pending: true })).enabled, false, 'the selection changed and its preview is not asked for yet');
  assert.strictEqual(B.sendState(Object.assign({}, ok, { rate: undefined })).enabled, true, 'a preview with no rate is not at the limit');
});

test('the confirmation names the count, the selection, and what is skipped or paused', () => {
  const t = B.confirmText(preview(), { role: 'coordinators', project: 'demo' });
  assert.strictEqual(t.title, 'Send to 3 sessions?');
  assert.strictEqual(t.submit, 'Send to 3');
  assert.deepStrictEqual(t.lines, [
    'Coordinators · demo', 'Each session gets this message as its own copy.',
    '1 matching session cannot receive and is skipped.', '1 is in a paused project.',
  ]);
  const one = B.confirmText(preview({ recipients: [{ lane_id: 'A' }], skipped: [], count: 1 }), { lanes: ['A'] });
  assert.strictEqual(one.title, 'Send to 1 session?');
  assert.deepStrictEqual(one.lines, ['1 chosen session', 'Each session gets this message as its own copy.']);
  const many = B.confirmText(preview({ skipped: [{}, {}, {}], recipients: [{ paused: true }, { paused: true }] }), {});
  assert.ok(many.lines.indexOf('3 matching sessions cannot receive and are skipped.') >= 0);
  assert.ok(many.lines.indexOf('2 are in a paused project.') >= 0);
});

test('a skipped session shows its handle, or the text given when none was found, and its sentence', () => {
  assert.strictEqual(B.skippedText({ lane_id: 'L1', handle: 'demo-worker-3', code: 'not_started', reason: 'the launch has not started' }), 'demo-worker-3: the launch has not started');
  assert.strictEqual(B.skippedText({ lane_id: 'nobody', code: 'not_found', reason: 'no session has this lane ID or handle' }), 'nobody: no session has this lane ID or handle');
});

test('a broadcast keeps its ID for every retry until what it names changes', () => {
  let n = 0;
  const keeper = B.idKeeper(() => 'ID' + (++n));
  const sig = B.signature({ role: 'workers' }, 'hello', []);
  assert.strictEqual(keeper.take(sig), 'ID1');
  assert.strictEqual(keeper.take(sig), 'ID1', 'a retry sends the same ID');
  assert.strictEqual(keeper.take(B.signature({ role: 'workers' }, 'hello again', [])), 'ID2', 'the text changed');
  assert.strictEqual(keeper.take(B.signature({ role: 'coordinators' }, 'hello again', [])), 'ID3', 'the selection changed');
  const file = { name: 'a.png', size: 10, lastModified: 1 };
  assert.strictEqual(keeper.take(B.signature({ role: 'coordinators' }, 'hello again', [file])), 'ID4', 'a file was added');
  keeper.reset();
  assert.strictEqual(keeper.take(B.signature({ role: 'coordinators' }, 'hello again', [file])), 'ID5', 'a sent broadcast starts the next one over');
});

test('the counts of a broadcast leave out what is 0, and the failed ones are marked', () => {
  const counts = { recipients: 4, waiting: 1, delivered: 1, replied: 2, failed: 0, skipped: 1 };
  assert.strictEqual(B.countsText(counts), '4 sent · 2 replied · 1 waiting · 1 skipped');
  assert.strictEqual(B.countsText({ recipients: 2, replied: 0, waiting: 0, failed: 2, skipped: 0 }), '2 sent · 2 failed');
  assert.deepStrictEqual(B.countParts({ recipients: 2, failed: 1 }), [{ text: '2 sent', bad: false }, { text: '1 failed', bad: true }]);
  assert.strictEqual(B.countsText({}), '');
  assert.strictEqual(B.countsText(undefined), '');
});

test('the line under Send says how the last broadcast stands', () => {
  assert.strictEqual(B.lastLine({ counts: { recipients: 4, replied: 1, waiting: 2 } }), 'Last broadcast: 4 sent · 1 replied · 2 waiting');
  assert.strictEqual(B.lastLine({}), 'Last broadcast: 0 sent · 0 replied · 0 waiting');
});

test('a body is cut to its first characters on one line', () => {
  assert.strictEqual(B.cutText('Pause\nnew   launches', 120), 'Pause new launches');
  assert.strictEqual(B.cutText('x'.repeat(130), 120), 'x'.repeat(120) + '…');
  assert.strictEqual(B.cutText(null, 5), '');
});

test('a recipient\'s newest reply is the last of its replies, which come oldest first', () => {
  assert.strictEqual(B.newestReply({ replies: [{ id: 'a' }, { id: 'b' }] }).id, 'b');
  assert.strictEqual(B.newestReply({ replies: [] }), null);
  assert.strictEqual(B.newestReply({}), null);
});

test('a rate limit leaves its wait, less what has passed since the rate was read', () => {
  const rate = { used: 30, max: 30, retry_after_ms: 90000 };
  assert.strictEqual(B.rateWait(rate, 0), 90000);
  assert.strictEqual(B.rateWait(rate, 30000), 60000);
  assert.strictEqual(B.rateWait(rate, 95000), 0, 'the wait is over');
  assert.strictEqual(B.rateWait({ used: 29, max: 30, retry_after_ms: 90000 }, 0), 0, 'under the limit there is nothing to wait for');
  assert.strictEqual(B.rateWait({ used: 30, max: 30 }, 0), 0, 'a rate that names no wait is not waited for');
  assert.strictEqual(B.rateWait(undefined, 0), 0);
});
