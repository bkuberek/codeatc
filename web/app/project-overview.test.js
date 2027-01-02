'use strict';
// Run with `node --test web/app`.
const test = require('node:test');
const assert = require('node:assert/strict');
const O = require('./project-overview.js');

test('work counts follow the Work page: ready leaves to do, unknown joins backlog, canceled is left out', () => {
  const c = O.workCounts({ counts: { in_progress: 2, todo: 4, backlog: 1, unknown: 1, blocked: 1, done: 3, canceled: 5 }, ready: 3 });
  assert.deepEqual(c, { in_progress: 2, in_review: 0, ready: 3, todo: 1, backlog: 2, blocked: 1, done: 3 });
  assert.equal(O.workTotal(c), 12);
  assert.deepEqual(O.workSegments(c).map((s) => s.key), ['in_progress', 'ready', 'todo', 'backlog', 'blocked', 'done']);
  assert.equal(O.workWords(c), '2 in progress · 3 ready · 1 to do · 2 backlog · 1 blocked · 3 done');
  assert.equal(O.workCounts(null), null);
  assert.equal(O.workWords(O.workCounts({ counts: {} })), 'No item');
});

test('Needs you: a missing coordinator first, then requests by expiry, launch approvals, waiting threads, held launches', () => {
  const rows = O.needs({
    project: { autonomy: 'supervised', coordinator_lane_id: 'C', coordinator_state: 'ended', coordinator_adopted: false },
    sessions: [],
    requests: [{ id: 'r2', state: 'at_owner', expires_at: 200 }, { id: 'r1', state: 'at_owner', expires_at: 100 }, { id: 'r3', state: 'at_owner' }, { id: 'rx', state: 'at_coordinator', expires_at: 1 }],
    approvals: [{ id: 'a1' }],
    threads: [{ thread_id: 't1', awaiting: 1 }, { thread_id: 't2', awaiting: 0 }],
    queue: [{ id: 'q1' }],
  });
  assert.deepEqual(rows.map((r) => r.kind + ':' + (r.request ? r.request.id : r.thread ? r.thread.thread_id : '')), [
    'coordinator:', 'request:r1', 'request:r2', 'request:r3', 'approval:', 'thread:t1', 'queued:',
  ]);
  assert.equal(rows[0].restart, true);
  assert.deepEqual(O.needsCounts(rows), { approvals: 2, requests: 3, inbox: 1 });
});

test('a manual project, or one whose coordinator runs, needs no coordinator', () => {
  assert.equal(O.needs({ project: { autonomy: 'manual' }, sessions: [] }).length, 0);
  assert.equal(O.needs({ project: { autonomy: 'autonomous', coordinator_lane_id: 'C' }, sessions: [{ lane_id: 'C', state: 'idle' }] }).length, 0);
});

test('the crew is the coordinator, each role with its sessions or a ghost, then the workers first, then the free places', () => {
  const p = { coordinator_lane_id: 'C', max_workers: 4, roles: [
    { slug: 'reviewer', reviews: true, sessions: [{ lane_id: 'R1' }] },
    { slug: 'planner', lifecycle: 'standing', provider: 'claude', machine: 'alpha', sessions: [] },
  ] };
  const sessions = [
    { lane_id: 'D', role: 'driven' }, { lane_id: 'W1', role: 'worker' }, { lane_id: 'C', role: 'coordinator' },
    { lane_id: 'R1', role: 'reviewer' }, { lane_id: 'W2', role: 'worker' },
  ];
  const c = O.crew(p, sessions);
  assert.equal(c.lead.lane_id, 'C');
  assert.deepEqual(c.roles.map((r) => r.role.slug + ':' + r.sessions.map((s) => s.lane_id).join()), ['reviewer:R1', 'planner:']);
  assert.deepEqual(c.workers.map((s) => s.lane_id), ['W1', 'W2', 'D']);
  assert.equal(c.workerCount, 2);
  assert.equal(c.free, 2);
  assert.equal(O.roleLine(p.roles[1]), 'Standing · not running · Claude Code on alpha');
  assert.equal(O.roleShape('reviewer'), 'reviewer');
  assert.equal(O.roleShape('custom', true), 'reviewer');
  assert.equal(O.roleShape('planner'), 'planner');
  assert.equal(O.roleShape('coordinator'), 'coordinator');
  assert.equal(O.roleShape('driven'), 'worker');
});

test('a crew row says its provider, tier, machine and stream, its steps and its context level', () => {
  assert.equal(O.sessionLine({ provider: 'codex', tier: 'standard', machine_name: 'beta', stream: { slug: 'web', name: 'Web' } }), 'Codex · standard · on beta · stream Web');
  assert.deepEqual(O.steps({ work_done: 5, work_total: 7 }), { done: 5, total: 7, words: '5 of 7' });
  assert.equal(O.steps({ work_done: 1 }), null);
  assert.deepEqual(O.steps({ work_done: 9, work_total: 4 }), { done: 4, total: 4, words: '4 of 4' });
  assert.equal(O.contextLevel(59), 'ok');
  assert.equal(O.contextLevel(60), 'warn');
  assert.equal(O.contextLevel(80), 'hot');
  assert.equal(O.tone({ state: 'working' }), 'work');
  assert.equal(O.tone({ state: 'waiting_for_input' }), 'wait');
  assert.equal(O.tone({ state: 'idle', stalled: true }), 'bad');
  assert.equal(O.tone(null), 'off');
});

test('streams take their counts from the summary and count their live workers against their cap', () => {
  const p = { max_workers: 6, streams: [
    { slug: 'payments', name: 'Payments', scope: { kind: 'label', ref: 'payments' }, paths: ['services/api/payments/'], max_workers: 2, lead: 'none' },
    { slug: 'web', name: 'Web', scope: { kind: 'none' }, paths: ['web/'], max_workers: null, lead: 'standing' },
  ] };
  const summary = { summary: { counts: {}, streams: { payments: { counts: { in_progress: 1, todo: 2 }, ready: 1 } } } };
  const rows = O.streamRows(p, summary, [{ role: 'worker', stream: { slug: 'payments' } }, { role: 'coordinator', stream: { slug: 'payments' } }]);
  assert.deepEqual(rows.map((r) => [r.slug, r.scope, r.lead, r.used, r.cap]), [
    ['payments', 'label payments · services/api/payments/', 'project coordinator', 1, 2],
    ['web', 'web/', 'own coordinator', 0, 6],
  ]);
  assert.deepEqual(O.workSegments(rows[0].counts).map((s) => s.key + s.n), ['in_progress1', 'ready1', 'todo1']);
  assert.equal(O.workTotal(rows[1].counts), 0);
});

test('spend is the last 7 days in the console’s time zone, today last, split by provider', () => {
  const now = Date.UTC(2026, 11, 20, 12);
  const hour = 3600000;
  const stats = { usage: { totals: { cost_usd: 42 }, cost: [
    { key: 'claude', points: [[now - 2 * hour, 3], [now - 30 * hour, 5], [now - 9 * 24 * hour, 100]] },
    { key: 'codex', points: [[now - hour, 1]] },
  ] } };
  const s = O.spend(stats, 'UTC', now);
  assert.equal(s.week, 42);
  assert.equal(s.days.length, 7);
  assert.equal(s.days[6].key, '2026-12-20');
  assert.deepEqual([s.days[6].claude, s.days[6].codex, s.today], [3, 1, 4]);
  assert.equal(s.days[5].claude, 5);
  // Eleven in the evening in New York is already the next day in UTC.
  assert.equal(O.dayKey(Date.UTC(2026, 11, 21, 4), 'America/New_York'), '2026-12-20');
  assert.equal(O.spend(null, 'UTC', now).week, null);
});

test('the daily cap shows only while the budget guard is on, and its meter turns amber at 70% and red at 90%', () => {
  assert.equal(O.dailyCap({ economy: { budget_guard: true, daily_spend_cap_usd: 320 } }), 320);
  assert.equal(O.dailyCap({ economy: { budget_guard: false, daily_spend_cap_usd: 320 } }), null);
  assert.equal(O.dailyCap({ economy: { budget_guard: true, daily_spend_cap_usd: null } }), null);
  assert.equal(O.capTone(69, 100), '');
  assert.equal(O.capTone(70, 100), 'warn');
  assert.equal(O.capTone(90, 100), 'bad');
});

test('the side column’s facts: limits, the allowed machines with their health and sessions, spend and rules', () => {
  const p = { launches_per_hour: 0, stop_idle_workers_after_minutes: 30, subscription_ceiling_pct: 80, allowed_machine_ids: ['m2', 'm1'],
    autonomy: 'autonomous', merge_policy: 'coordinator_after_review', review_policy: 'reviewer_role', tracker_kind: 'beads',
    coordinator_model: 'sonnet', coordinator_effort: 'medium', economy: { default_tier: 'standard', tier_choice: 'coordinator', bugs_first: true } };
  assert.deepEqual(O.capacityFacts(p), [['Launches', 'No hourly limit'], ['Idle workers', 'Stopped after 30 min'], ['Subscription', 'Up to 80% of a window']]);
  const machines = [{ id: 'm1', name: 'beta', health: { state: 'warning' } }, { id: 'm2', name: 'alpha', health: { state: 'ok' } }, { id: 'm9', name: 'gamma' }];
  assert.deepEqual(O.machineChips(p, machines, [{ machine_id: 'm2' }, { machine_id: 'm2' }]), [
    { id: 'm2', name: 'alpha', health: 'ok', sessions: 2 }, { id: 'm1', name: 'beta', health: 'warning', sessions: 0 },
  ]);
  assert.deepEqual(O.spendFacts(p), [['Coordinator', 'sonnet · medium'], ['Workers', 'Standard tier, the coordinator chooses'], ['Order', 'Bugs first']]);
  assert.deepEqual(O.rules(p), [['Autonomy', 'Autonomous'], ['Merging', 'The coordinator, after review'], ['Reviews', 'The reviewer role'], ['Tracker', 'Beads']]);
});

test('the threads that wait for the owner are those of the inbox messages that need an answer, newest first', () => {
  const t = O.waitingThreads([
    { id: 'm7', thread_id: 'T2', needs_answer: true, created_at: 30 },
    { id: 'm2', thread_id: 'T1', created_at: 20 },
    { id: 'm1', thread_id: 'T2', needs_answer: true, created_at: 10 },
    { id: 'm0', needs_answer: true, created_at: 5 },
  ]);
  assert.deepEqual(t.map((x) => [x.thread_id, x.awaiting, x.root.id, x.last_at]), [['T2', 2, 'm7', 30], ['m0', 1, 'm0', 5]]);
  assert.deepEqual(O.waitingThreads(undefined), []);
});

for (const [instant, first, last, transition, points] of [
  ['2026-03-09T04:30:00Z', '2026-03-03', '2026-03-09', '2026-03-08', ['2026-03-08T06:30:00Z', '2026-03-08T07:30:00Z']],
  ['2026-11-02T04:30:00Z', '2026-10-26', '2026-11-01', '2026-11-01', ['2026-11-01T05:30:00Z', '2026-11-01T06:30:00Z']],
]) test('seven distinct local spend dates across DST at ' + instant, () => {
  const stats = { usage: { cost: [{ key: 'claude', points: points.map(at => [Date.parse(at), 1]) }] } };
  const days = O.spend(stats, 'America/New_York', Date.parse(instant)).days;
  assert.equal(days[0].key, first);
  assert.equal(days[6].key, last);
  assert.equal(new Set(days.map(d => d.key)).size, 7);
  assert.equal(days.find(d => d.key === transition).total, 2);
});

test('attention follows all pages before sorting requests and finding older waiting messages', async () => {
  const calls = [];
  const requests = await O.attentionPages(async params => {
    calls.push(params);
    return params.cursor ? { requests: [{ id: 'urgent', state: 'at_owner', expires_at: 1 }] }
      : { requests: Array.from({ length: 100 }, (_, i) => ({ id: String(i), state: 'at_owner', expires_at: 100 + i })), next: 'older' };
  }, 'requests', { project: 'P', state: 'at_owner', limit: 100 });
  assert.equal(requests.length, 101);
  assert.equal(O.needs({ project: { autonomy: 'manual' }, requests })[0].request.id, 'urgent');
  assert.deepEqual(calls.map(p => [p.project, p.state, p.cursor]), [['P', 'at_owner', ''], ['P', 'at_owner', 'older']]);
  const messages = await O.attentionPages(async params => params.cursor
    ? { messages: [{ id: 'waiting', needs_answer: true }] }
    : { messages: Array.from({ length: 100 }, (_, i) => ({ id: String(i) })), next: 'older' }, 'messages', { project: 'P' });
  assert.equal(O.waitingThreads(messages)[0].thread_id, 'waiting');
});

test('a failed attention refresh rejects even after a successful first page', async () => {
  await assert.rejects(O.attentionPages(async params => {
    if (params.cursor) throw new Error('attention unavailable');
    return { requests: [{ id: 'pending' }], next: 'older' };
  }, 'requests', { project: 'P' }), /attention unavailable/);
});
