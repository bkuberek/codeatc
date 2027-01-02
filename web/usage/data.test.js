'use strict';
// Run with `node --test web/usage`.
const test = require('node:test');
const assert = require('node:assert/strict');
const data = require('./data.js');

const MIN = 60000;

test('a minute with no row is a gap, not zero', () => {
  const r = data.align({
    step_ms: MIN,
    series: [{ key: 'claude', label: 'claude', points: [[0, 5], [MIN, 6], [4 * MIN, 7]] }],
    breaks: []
  });
  assert.deepEqual(r.xs, [0, MIN, 2 * MIN, 3 * MIN, 4 * MIN]);
  assert.deepEqual(r.ys[0], [5, 6, null, null, 7]);
});

test('series align on one grid', () => {
  const r = data.align({
    step_ms: MIN,
    series: [
      { key: 'a', label: 'A', points: [[0, 1], [2 * MIN, 3]] },
      { key: 'b', label: 'B', points: [[MIN, 20]] }
    ],
    breaks: []
  });
  assert.deepEqual(r.xs, [0, MIN, 2 * MIN]);
  assert.deepEqual(r.ys, [[1, null, 3], [null, 20, null]]);
  assert.deepEqual(r.labels, ['A', 'B']);
});

test('a dropped rollup and an unreachable machine break the line', () => {
  const r = data.align({
    step_ms: MIN,
    series: [{ key: 'all', label: 'x', points: [[0, 1], [MIN, 2], [2 * MIN, 3], [3 * MIN, 4], [4 * MIN, 5]] }],
    breaks: [
      { from: MIN, to: 2 * MIN, machine: 'beta', reason: 'dropped' },
      { from: 3 * MIN, to: 0, machine: 'alpha', reason: 'unreachable' }
    ]
  });
  assert.deepEqual(r.ys[0], [1, null, 3, null, null]);
});

test('an empty response has no points and keeps its series', () => {
  const r = data.align({ step_ms: MIN, series: [{ key: 'a', label: 'a', points: [] }], breaks: [] });
  assert.deepEqual(r.xs, []);
  assert.deepEqual(r.ys, [[]]);
});

test('merge puts several metrics on one chart', () => {
  const a = { metric: 'lines_added', label: 'Lines added', step_ms: MIN, breaks: [], series: [{ key: 'all', label: 'Lines added', points: [[0, 1]] }] };
  const b = { metric: 'lines_removed', label: 'Lines removed', step_ms: MIN, breaks: [], series: [{ key: 'all', label: 'Lines removed', points: [[0, 2]] }] };
  const m = data.merge([a, b]);
  assert.deepEqual(m.series.map((s) => s.label), ['Lines added', 'Lines removed']);
});

test('topN keeps the biggest series', () => {
  const r = data.topN({ series: [
    { key: 'a', points: [[0, 1]] }, { key: 'b', points: [[0, 9]] }, { key: 'c', points: [[0, 5]] }
  ] }, 2);
  assert.deepEqual(r.series.map((s) => s.key), ['b', 'c']);
});

test('numbers read as people write them', () => {
  assert.equal(data.formatNumber(0), '0');
  assert.equal(data.formatNumber(999), '999');
  assert.equal(data.formatNumber(1200), '1.2k');
  assert.equal(data.formatNumber(3400000), '3.4M');
  assert.equal(data.formatNumber(12000), '12k');
  assert.equal(data.formatNumber(null), '');
  assert.equal(data.formatValue(0.5, 'usd'), '$0.50');
  assert.equal(data.formatValue(1500, 'ms'), '1.5 s');
  assert.equal(data.formatValue(42, 'pct'), '42%');
  assert.equal(data.formatAge(45000), '45 s');
  assert.equal(data.formatAge(5 * 60000), '5 min');
  assert.equal(data.formatAge(5 * 3600000), '5 h');
});

test('align keeps the keys of the series, so a chart by provider can colour each provider', () => {
  const r = data.align({ step_ms: MIN, series: [{ key: 'tokens:claude', label: 'claude', points: [[0, 1]] }, { key: 'tokens:codex', label: 'codex', points: [] }], breaks: [] });
  assert.deepEqual(r.keys, ['tokens:claude', 'tokens:codex']);
  assert.deepEqual(data.align({ step_ms: MIN, series: [{ key: 'a', points: [] }], breaks: [] }).keys, ['a']);
});

test('providerOf reads the provider of a series key, with or without the metric in front', () => {
  assert.equal(data.providerOf('claude'), 'claude');
  assert.equal(data.providerOf('cost:codex'), 'codex');
  assert.equal(data.providerOf('tokens:other'), '');
  assert.equal(data.providerOf('all'), '');
  assert.equal(data.providerOf(undefined), '');
});

test('days of a zone align on their first point, with a 25-hour day', () => {
  const H = 3600000;
  const day = 24 * H;
  // Paris midnights: 23:00 UTC, then a day of 25 hours (the end of summer time), then 24.
  const d0 = Date.UTC(2026, 9, 23, 22);
  const d1 = d0 + day, d2 = d1 + day, d3 = d2 + 25 * H, d4 = d3 + day;
  const r = data.align({ step_ms: day, exact: true, series: [{ key: 'claude', label: 'Claude Code', points: [[d0, 1], [d1, 2], [d3, 4], [d4, 5]] }] });
  assert.equal(r.xs.length, 5);
  assert.equal(r.xs[0], d0);
  assert.deepEqual(r.ys[0], [1, 2, null, 4, 5]);
});

test('the line under a subscription heading names the account only when the owner renamed it', () => {
  assert.equal(data.subscriptionEmailNote({ name: 'Codex subscription 2', email: null }), '');
  assert.equal(data.subscriptionEmailNote({ name: 'Codex subscription 2' }), '');
  assert.equal(data.subscriptionEmailNote({ name: 'alice@example.com', email: 'alice@example.com' }), '');
  assert.equal(data.subscriptionEmailNote({ name: 'Personal', email: 'alice@example.com', owner_named: true }), 'Signed in as alice@example.com');
});

test('the action that clears an owner name is offered only for an owner name, and says where it goes back to', () => {
  assert.equal(data.subscriptionResetLabel({ name: 'alice@example.com', email: 'alice@example.com', owner_named: false }), '');
  assert.equal(data.subscriptionResetLabel({ name: 'Codex subscription 2', email: null, owner_named: false }), '');
  assert.equal(data.subscriptionResetLabel({ name: 'Personal', email: 'alice@example.com', owner_named: true }), 'Use the email');
  assert.equal(data.subscriptionResetLabel({ name: 'Work', email: null, owner_named: true }), 'Use the generated name');
});

test('the ledger line names attempts, tiers, reviews and retries', () => {
  assert.equal(data.taskAttemptsLabel({ attempts: 1, tiers: [''], review_rounds: 0, same_tier_retries: 0, escalations: 0 }), '1 attempt · 0 reviews');
  assert.equal(data.taskAttemptsLabel({ attempts: 2, tiers: ['light', 'standard'], review_rounds: 1, same_tier_retries: 0, escalations: 1 }),
    '2 attempts (light → standard) · 1 review · 1 escalation');
  assert.equal(data.taskAttemptsLabel({ attempts: 3, tiers: [''], review_rounds: 2, same_tier_retries: 2, escalations: 0 }), '3 attempts · 2 reviews · 2 same-tier retries');
  assert.equal(data.taskAttemptsLabel({ attempts: 2, tiers: [''], review_rounds: 1, same_tier_retries: 1, escalations: 0 }), '2 attempts · 1 review · 1 same-tier retry');
});

test('a share is a whole percentage, and unknown is empty', () => {
  assert.equal(data.shareLabel(0.4615), '46%');
  assert.equal(data.shareLabel(null), '');
  assert.equal(data.shareLabel(1), '100%');
});

test('window points list each window', () => {
  assert.equal(data.windowPointsLabel([{ window: 'weekly', points: 4 }, { window: 'five_hour', points: 12.25 }]), '4 pts weekly, 12.3 pts five_hour');
  assert.equal(data.windowPointsLabel([]), '');
});

test('a window shows its pace beside its use, ahead or behind', () => {
  assert.equal(data.paceLine(62, 40), 'Pace 40%, 22 points ahead');
  assert.equal(data.paceLine(39.4, 40.2), 'Pace 40%, 1 point behind');
  assert.equal(data.paceLine(40.2, 40), 'Pace 40%, on pace');
  assert.equal(data.paceLine(10, 85.7), 'Pace 86%, 76 points behind');
  assert.equal(data.paceLine(50, null), '');
  assert.equal(data.paceLine(null, 40), '');
});
