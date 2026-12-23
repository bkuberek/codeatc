'use strict';
// Run with `node --test web/app`.
const test = require('node:test');
const assert = require('node:assert/strict');
const X = require('./stats.js');
const D = require('../usage/data.js');

const MIN = 60000;

// fakeClock is a clock with timers that the test moves.
function fakeClock() {
  let now = 1_000_000;
  let next = 1;
  const timers = new Map();
  return {
    now: () => now,
    setTimeout: (fn, delay) => { const id = next++; timers.set(id, { at: now + delay, fn }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    advance(ms) {
      const end = now + ms;
      for (;;) {
        const due = [...timers.entries()].filter(([, t]) => t.at <= end).sort((a, b) => a[1].at - b[1].at)[0];
        if (!due) break;
        now = due[1].at;
        timers.delete(due[0]);
        due[1].fn();
      }
      now = end;
    },
    pending: () => timers.size,
  };
}

function scheduler(opts = {}) {
  const clock = fakeClock();
  const sent = [];
  let hidden = !!opts.hidden;
  const s = X.createScheduler({
    send: () => sent.push(clock.now()), now: clock.now, setTimeout: clock.setTimeout, clearTimeout: clock.clearTimeout,
    hidden: () => hidden,
  });
  return { s, clock, sent, hide: (v) => { hidden = v; } };
}

test('nothing is read before the panel comes into view, and it reads once when it does', () => {
  const { s, sent } = scheduler();
  s.trigger();
  s.tick();
  assert.equal(sent.length, 0);
  s.shown();
  s.shown();
  assert.equal(sent.length, 1);
});

test('a trigger within 60 seconds of the last request waits, and several make one request', () => {
  const { s, clock, sent } = scheduler();
  s.shown();
  clock.advance(10_000);
  s.trigger();
  s.trigger();
  clock.advance(20_000);
  s.trigger();
  assert.equal(sent.length, 1, 'the triggers wait for the minute');
  clock.advance(30_000);
  assert.deepEqual(sent, [1_000_000, 1_060_000], 'one request when the minute since the last is over');
  clock.advance(5 * MIN);
  assert.equal(sent.length, 2, 'nothing more without a trigger');
  s.trigger();
  assert.equal(sent.length, 3, 'a trigger after the minute reads at once');
});

test('the 5-minute refresh reads, throttled like a trigger', () => {
  const { s, clock, sent } = scheduler();
  s.shown();
  clock.advance(X.REFRESH_MS);
  s.tick();
  assert.equal(sent.length, 2);
});

test('nothing is read while the tab is hidden, and one request when it shows again', () => {
  const { s, clock, sent, hide } = scheduler();
  s.shown();
  hide(true);
  s.trigger();
  clock.advance(X.REFRESH_MS);
  s.tick();
  s.trigger();
  clock.advance(X.REFRESH_MS);
  assert.equal(sent.length, 1, 'hidden: no request');
  hide(false);
  s.visible();
  s.visible();
  assert.equal(sent.length, 2, 'shown: one request');
  hide(true);
  hide(false);
  s.visible();
  assert.equal(sent.length, 2, 'shown again with nothing due: none');
});

test('a timer that falls due while the tab is hidden waits for it to show', () => {
  const { s, clock, sent, hide } = scheduler();
  s.shown();
  s.trigger();
  hide(true);
  clock.advance(2 * MIN);
  assert.equal(sent.length, 1);
  hide(false);
  s.visible();
  assert.equal(sent.length, 2);
});

test('a panel that comes into view in a hidden tab reads when the tab shows', () => {
  const { s, sent, hide } = scheduler({ hidden: true });
  s.shown();
  assert.equal(sent.length, 0);
  hide(false);
  s.visible();
  assert.equal(sent.length, 1);
});

test('a range change reads at once, throttle or not', () => {
  const { s, clock, sent } = scheduler();
  s.shown();
  s.trigger();
  s.rangeChanged();
  assert.equal(sent.length, 2);
  clock.advance(2 * MIN);
  assert.equal(sent.length, 2, 'the range change took the waiting trigger with it');
});

test('a page refresh sets the live tiles without a request', () => {
  const clock = fakeClock();
  let sent = 0;
  const rendered = [];
  const core = X.createPanelCore({
    send: () => { sent++; }, now: clock.now, setTimeout: clock.setTimeout, clearTimeout: clock.clearTimeout, hidden: () => false,
    render: (tiles) => rendered.push(tiles), rangeTiles: (a) => X.rangeTiles('machine', a),
  });
  core.sched.shown();
  assert.equal(sent, 1);
  for (let i = 0; i < 10; i++) core.setLive([{ label: 'Live sessions', value: String(i) }]);
  assert.equal(sent, 1, 'ten refreshes of the page read nothing');
  const last = rendered[rendered.length - 1];
  assert.equal(last[0].value, '9');
  assert.deepEqual(last.slice(1).map((t) => t.value), ['…', '…', '…', '…'], 'the range tiles wait for the answer');
});

test('the saved range is one of the three, 7 days by default', () => {
  assert.equal(X.savedRange({ getItem: () => '30d' }), '30d');
  assert.equal(X.savedRange({ getItem: () => '1y' }), '7d');
  assert.equal(X.savedRange(null), '7d');
  assert.equal(X.RANGE_KEY, 'lab-ui-stats-range');
});

test('the tiles say what the spec says', () => {
  const sessions = [
    { state: 'working', kind: 'managed', role: 'worker' }, { state: 'working', kind: 'managed', role: 'worker' },
    { state: 'waiting_for_input', kind: 'observed', role: 'driven' }, { state: 'pending', kind: 'managed', role: 'worker' },
  ];
  assert.equal(X.statesLine(sessions), '2 working · 1 waiting · 1 pending');
  assert.deepEqual(X.machineWorkersTile(sessions, { effective_worker_cap: 3, allow_workers: false }), { label: 'Workers', value: '3 of 3', sub: 'takes no workers' });
  const report = { machine: { cores: 16, load_1: 2.43, load_5: 1.9, load_15: 1.5, memory_total_bytes: 64 * 2 ** 30, memory_available_bytes: 3 * 2 ** 30, memory_pressure: 'normal' } };
  assert.equal(X.loadTile(report).value, '2.4 of 16 cores');
  assert.equal(X.loadTile(report).sub, '1.9 · 1.5');
  const mem = X.memoryTile(report, 4 * 2 ** 30);
  assert.equal(mem.value, '3.0 GiB of 64.0 GiB');
  assert.equal(mem.marked, true, 'under the floor');
  assert.equal(X.memoryTile({ machine: Object.assign({}, report.machine, { memory_available_bytes: 40 * 2 ** 30, memory_pressure: 'warn' }) }, 0).marked, true);
  assert.equal(X.memoryTile({ machine: Object.assign({}, report.machine, { memory_available_bytes: 40 * 2 ** 30 }) }, 4 * 2 ** 30).marked, false);
  assert.equal(X.launchesHourTile({ last_hour_worker_launches: 3, launches_per_hour: 12 }).value, '3 of 12');
  assert.equal(X.launchesHourTile({ last_hour_worker_launches: 3, launches_per_hour: 0 }).value, '3, no limit');
  const reach = X.reachableTile({ reachable_pct: 99.31, reachable: true, spans: [], connected_since: Date.UTC(2026, 11, 13, 9, 5) });
  assert.equal(reach.value, '99.3%');
  assert.match(reach.sub, /^connected since /);
  const down = X.reachableTile({ reachable_pct: 50, reachable: false, spans: [{ from: Date.UTC(2026, 11, 13, 9, 5), to: null }], connected_since: 1 });
  assert.match(down.sub, /^unreachable since /);
  assert.equal(down.marked, true);
});

test('the range tiles of an answer, and n/a for an estimate no row has', () => {
  const answer = {
    usage: { totals: { total_tokens: 91_200_000, cost_usd: null }, by_provider: [{ label: 'Claude Code', total_tokens: 80_100_000 }], estimator: 'x' },
    launches: { total: 9, failed: 1 },
    reachability: { reachable_pct: 100, reachable: true, spans: [], connected_since: null },
  };
  const tiles = X.rangeTiles('machine', answer);
  assert.deepEqual(tiles.map((t) => t.value), ['91.2M', 'n/a', '9', '100%']);
  assert.equal(tiles[1].title, 'No model of these rows has a price.');
  assert.equal(tiles[2].sub, '1 failed');
  assert.equal(tiles[2].marked, true);
  assert.equal(tiles[0].sub, 'Claude Code 80.1M');
  const project = X.rangeTiles('project', Object.assign({}, answer, {
    usage: Object.assign({}, answer.usage, { by_machine: [{ machine: 'beta' }, { machine: 'beta' }, { machine: 'alpha' }] }),
    approvals: { total: 5, decide_ms_median: 252000 }, requests: { total: 7, escalated: 2, answer_ms_median: null },
  }), { pending: 2 });
  assert.deepEqual(project.map((t) => t.label), ['Tokens', 'API-equivalent (estimate)', 'Launches in the range', 'Approvals', 'Owner requests']);
  assert.equal(project[0].sub, '2 machines');
  assert.equal(project[3].sub, '2 pending · median 4.2 min to a decision');
  assert.equal(project[4].sub, '2 escalated');
});

test('the cap and the floor are flat lines, and the ring is on a grid of its steps with gaps', () => {
  assert.deepEqual(X.constantSeries([1, 2, 3], 16), [16, 16, 16]);
  assert.deepEqual(X.constantSeries([1, 2], undefined), [null, null]);
  const step = 5 * MIN;
  const res = { step_ms: step, t: [0, step, 3 * step], load_1: [1, 2, 4], cores: [16, 16, 16] };
  const cols = X.ringColumns(res, ['load_1', 'cores']);
  assert.deepEqual(cols.xs, [0, step, 2 * step, 3 * step]);
  assert.deepEqual(cols.ys[0], [1, 2, null, 4], 'a step with no sample is a gap');
});

test('the resource charts say since when they hold samples', () => {
  const started = Date.UTC(2026, 11, 13, 9, 0);
  assert.match(X.resourcesNote({ t: [], console_started_at: started, computed_at: started + MIN, kept_ms: 86400000 }), /^No report since the console started at /);
  assert.match(X.resourcesNote({ t: [started], console_started_at: started, computed_at: started + 3600000, kept_ms: 86400000 }), /^Since the console started at /);
  assert.equal(X.resourcesNote({ t: [started], console_started_at: started, computed_at: started + 2 * 86400000, kept_ms: 86400000 }), '');
});

test('the empty states', () => {
  assert.deepEqual(X.usageEmpty('machine', 'beta', ['otlp_unavailable', 'other']), [
    'No usage on beta in this range.', 'Telemetry does not reach atcd on this machine (otlp_unavailable).',
  ]);
  assert.deepEqual(X.usageEmpty('machine', 'beta', []), ['No usage on beta in this range.']);
  assert.deepEqual(X.usageEmpty('project', 'codeatc'), ['No usage labelled codeatc in this range. Sessions count when their directory resolves to this project.']);
  assert.deepEqual(X.approvalsEmpty({ autonomy: 'manual' }), ['No approval in this range.', 'Coordinators ask for approval only at supervised autonomy.']);
  assert.deepEqual(X.approvalsEmpty({ autonomy: 'supervised' }), ['No approval in this range.']);
});

test('the links to the Usage page carry the scope', () => {
  assert.equal(X.usageHref('machine', 'beta'), '#/usage?machine=beta');
  assert.equal(X.usageHref('project', 'code atc'), '#/usage?project=code%20atc');
});

test('the bytes unit is GiB with one decimal, MiB below 1 GiB', () => {
  assert.equal(D.formatValue(4294967296, 'bytes'), '4.0 GiB');
  assert.equal(D.formatValue(41231686041, 'bytes'), '38.4 GiB');
  assert.equal(D.formatValue(512 * 1024 * 1024, 'bytes'), '512.0 MiB');
  assert.equal(D.formatValue(null, 'bytes'), '');
});

test('the triggers are the spec’s', () => {
  assert.ok(X.MACHINE_TRIGGERS.includes('machine.session_opened'));
  assert.ok(X.PROJECT_TRIGGERS.includes('schedule.fired'));
  assert.ok(!X.PROJECT_TRIGGERS.includes('usage.minute'));
});
