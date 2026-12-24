'use strict';
const test = require('node:test');
const assert = require('node:assert');
const O = require('./override.js');

// refused is an ApiError as api.js throws it for a launch a machine safety blocked.
function refused(code, blocks, overridable) {
  const err = new Error('beta takes no launch now');
  err.code = code;
  err.status = 409;
  err.detail = { code: code, message: err.message, blocks: blocks, overridable: overridable };
  return err;
}

const memoryLow = { code: 'memory_low', message: 'beta has 2.0 GiB of memory free, below the floor of 4 GiB' };
const cap = { code: 'worker_cap', message: 'beta runs 3 workers, its cap is 3' };

test('the dialog names each block and offers Launch anyway when the console says it may', () => {
  const d = O.describe(refused('launch_blocked', [memoryLow, cap], true));
  assert.strictEqual(d.canOverride, true);
  assert.deepStrictEqual(d.items.map((b) => b.label), ['memory low', 'worker cap']);
  assert.strictEqual(d.items[0].message, memoryLow.message);
  assert.match(d.note, /launch anyway/);
});

test('an unreachable machine and an outdated atcd are no override', () => {
  const gone = O.describe(refused('machine_unreachable', [{ code: 'unreachable', message: 'beta is unreachable' }], false));
  assert.strictEqual(gone.canOverride, false);
  assert.match(gone.title, /unreachable/);
  const old = O.describe(refused('launch_blocked', [memoryLow, { code: 'labd_outdated', message: 'upgrade atcd on beta' }], false));
  assert.strictEqual(old.canOverride, false);
  assert.match(old.note, /upgrade atcd/);
  // Even a console that said overridable is not trusted past an outdated atcd.
  assert.strictEqual(O.describe(refused('launch_blocked', [{ code: 'labd_outdated', message: 'x' }], true)).canOverride, false);
});

test('attempt sends the request again with override only when the owner chooses Launch anyway', async () => {
  const calls = [];
  const call = (override) => {
    calls.push(override);
    return override ? Promise.resolve({ lane_id: 'L1' }) : Promise.reject(refused('launch_blocked', [memoryLow], true));
  };
  const asked = [];
  const res = await O.attempt(call, (desc) => { asked.push(desc); return Promise.resolve(true); });
  assert.deepStrictEqual(res, { lane_id: 'L1' });
  assert.deepStrictEqual(calls, [false, true]);
  assert.strictEqual(asked.length, 1);
  assert.deepStrictEqual(asked[0].items.map((b) => b.code), ['memory_low']);

  // The owner cancels: the refusal is passed on for the form to show, and nothing is sent again.
  calls.length = 0;
  await assert.rejects(O.attempt(call, () => Promise.resolve(false)), (err) => err.code === 'launch_blocked');
  assert.deepStrictEqual(calls, [false]);
});

test('attempt never overrides what the console does not allow, and passes other refusals on untouched', async () => {
  let sent = 0;
  const unreachable = () => { sent++; return Promise.reject(refused('machine_unreachable', [{ code: 'unreachable', message: 'beta is unreachable' }], false)); };
  await assert.rejects(O.attempt(unreachable, () => Promise.resolve(true)), (err) => err.code === 'machine_unreachable');
  assert.strictEqual(sent, 1, 'an unreachable machine is asked once');

  let asked = false;
  const invalid = () => Promise.reject(Object.assign(new Error('bad'), { code: 'invalid', detail: {} }));
  await assert.rejects(O.attempt(invalid, () => { asked = true; return true; }), (err) => err.code === 'invalid');
  assert.strictEqual(asked, false, 'a refusal that names no block opens no dialog');

  const ok = await O.attempt(() => Promise.resolve({ lane_id: 'L2' }), () => { throw new Error('not asked'); });
  assert.deepStrictEqual(ok, { lane_id: 'L2' });
});

test('the session page says what its launch went over', () => {
  const requested = (data) => ({ type: 'session.launch_requested', data: data });
  const events = [
    requested({ provider: 'claude' }),
    { type: 'session.launch_started', data: {} },
    requested({ provider: 'claude', override: true, overridden: [memoryLow, cap] }),
  ];
  assert.strictEqual(O.launchedOver(events), 'memory low, worker cap');
  assert.strictEqual(O.launchedOver(events.concat([requested({ provider: 'claude' })])), '', 'a later plain relaunch went over nothing');
  assert.strictEqual(O.launchedOver([]), '');
  assert.strictEqual(O.summary({ override: true, overridden: [memoryLow] }), 'launched over: memory low');
  assert.strictEqual(O.summary({ provider: 'claude' }), '');
  assert.strictEqual(O.label('machine_not_allowed'), 'machine not in the project');
  assert.strictEqual(O.label('something_new'), 'something new');
});

test('a temporary refusal can queue instead of overriding', async () => {
  const err = { code: 'launch_blocked', detail: { overridable: true, blocks: [{ code: 'worker_cap', message: 'alpha is full' }] } };
  const calls = [];
  const result = await O.attempt((choice) => { calls.push(choice); if (!choice) throw err; return { queued: true }; }, async (desc) => { assert.equal(desc.canQueue, true); return 'queue'; });
  assert.deepEqual(calls, [false, 'queue']);
  assert.equal(result.queued, true);
  assert.equal(O.describe({ code: 'launch_blocked', detail: { blocks: [{ code: 'tmux_missing' }] } }).canQueue, false);
});
