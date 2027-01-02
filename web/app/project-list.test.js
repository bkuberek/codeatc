'use strict';
// Run with `node --test web/app`.
const test = require('node:test');
const assert = require('node:assert/strict');
const L = require('./project-list.js');

const DAY = 86400000;
const FROM = Date.UTC(2027, 0, 1);

function project(over) {
  return Object.assign({ id: 'p-alpha', slug: 'alpha', name: 'Alpha', autonomy: 'supervised', paused: false, max_workers: 4, tracker_kind: 'files', coordinator_lane_id: 'lane-c' }, over);
}
function session(over) {
  return Object.assign({ lane_id: 'lane-w1', project_id: 'p-alpha', role: 'worker', state: 'working', machine_name: 'alpha', last_activity_at: 1000 }, over);
}
const coordinator = () => session({ lane_id: 'lane-c', role: 'coordinator', state: 'idle' });

test('a session state reads in the radar tones', () => {
  assert.equal(L.stateTone(session()), 'work');
  assert.equal(L.stateTone(session({ state: 'starting' })), 'work');
  assert.equal(L.stateTone(session({ state: 'waiting_for_input' })), 'wait');
  assert.equal(L.stateTone(session({ state: 'idle' })), 'idle');
  assert.equal(L.stateTone(session({ stalled: true })), 'bad');
  assert.equal(L.stateTone(session({ state: 'ended' })), 'off');
  assert.equal(L.stateTone(null), 'off');
});

test('money prints dollars, then thousands with one decimal, then whole thousands', () => {
  assert.equal(L.money(0), '$0');
  assert.equal(L.money(993.6), '$994');
  assert.equal(L.money(1800), '$1.8k');
  assert.equal(L.money(2000), '$2k');
  assert.equal(L.money(12400), '$12k');
});

test('the work counts split ready items from the other items to do', () => {
  assert.equal(L.workCounts(null), null);
  assert.equal(L.workCounts({ project_id: 'p' }), null, 'a row with no summary has not been read');
  const c = L.workCounts({ summary: { counts: { in_progress: 2, todo: 5, blocked: 1, done: 3 }, ready: 3 } });
  assert.deepEqual(c, { in_progress: 2, todo: 2, blocked: 1, done: 3, ready: 3 });
  assert.equal(L.workTotal(c), 11);
});

test('the spend of a stats answer is seven days by provider, with a null kept as no estimate', () => {
  const stats = { from: FROM, step_ms: DAY, usage: { totals: { cost_usd: 30 }, cost: [
    { key: 'claude', points: [[FROM, 10], [FROM + 6 * DAY, 5]] },
    { key: 'codex', points: [[FROM, 15], [FROM + 2 * DAY, null], [FROM + 9 * DAY, 99]] },
  ] } };
  const s = L.spendFromStats(stats);
  assert.equal(s.week, 30);
  assert.equal(s.days.length, 7);
  assert.deepEqual(s.days[0].by_provider, { claude: 10, codex: 15 });
  assert.deepEqual(s.days[2].by_provider, { codex: null });
  assert.equal(L.unestimated(s.days[2]), true);
  assert.equal(L.dayTotal(s.days[2]), 0);
  assert.deepEqual(s.days[1].by_provider, {});
  assert.equal(L.unestimated(s.days[1]), false, 'a day with no usage is not one with no estimate');
  assert.equal(L.dayTotal(s.days[6]), 5);
  assert.equal(L.spendFromStats(null), null);
});

test('a week with usage and no estimate at all has no total', () => {
  const s = L.spendFromStats({ from: FROM, step_ms: DAY, usage: { totals: { cost_usd: null }, cost: [{ key: 'codex', points: [[FROM, null]] }] } });
  assert.equal(s.week, null);
  const some = L.spendFromStats({ from: FROM, step_ms: DAY, usage: { totals: { cost_usd: null }, cost: [{ key: 'codex', points: [[FROM, null], [FROM + DAY, 4]] }] } });
  assert.equal(some.week, 4);
  const quiet = L.spendFromStats({ from: FROM, step_ms: DAY, usage: { totals: { cost_usd: null }, cost: [] } });
  assert.equal(quiet.week, 0, 'a week with no usage is $0, not "no estimate"');
  assert.equal(L.spendFromSummary({ week_usd: null, days: [{ day: FROM, by_provider: {} }] }).week, 0);
  assert.equal(L.spendFromSummary({ week_usd: null, days: [{ day: FROM, by_provider: { codex: null } }] }).week, null);
});

test('a summary (slice P4) replaces the per-project reads for what waits, the spend and the work', () => {
  const p = project({ summary: {
    waiting: { requests: 1, threads: 2, launch_approvals: 1, held_launches: 3 },
    spend: { today_usd: 4, week_usd: 40, days: [{ day: FROM, by_provider: { claude: 4, codex: null } }] },
    work: { project_id: 'p-alpha', summary: { counts: { in_progress: 1 }, ready: 0 } },
  } });
  const e = L.entry(p, { sessions: [], requests: [{ project_id: 'p-alpha', state: 'at_owner' }, { project_id: 'p-alpha', state: 'at_owner' }],
    summaries: [{ project_id: 'p-alpha', summary: { counts: { in_progress: 9 } } }] });
  assert.equal(e.waits, 4, 'requests, threads and launch approvals from the summary; held launches apart');
  assert.equal(e.waiting.held, 3);
  assert.equal(e.spend.week, 40);
  assert.equal(e.spend.days[0].by_provider.codex, null);
  assert.equal(e.counts.in_progress, 1, 'the work from the summary, not the summaries read');
  const unread = L.entry(project({ summary: { waiting: {}, spend: null, work: null } }), { sessions: [], summaries: [{ project_id: 'p-alpha', summary: { counts: {} } }] });
  assert.equal(unread.work, null, 'a summary whose work is null has not been read');
});

test('without a summary, what waits comes from the requests, the inbox, the approvals and the launch queue', () => {
  const reads = {
    sessions: [coordinator(), session(), session({ lane_id: 'lane-x', project_id: 'p-other' })],
    requests: [{ project_id: 'p-alpha', state: 'at_owner' }, { project_id: 'p-alpha', state: 'at_coordinator' }, { project_id: 'p-other', state: 'at_owner' }],
    approvals: [{ project_id: 'p-alpha' }],
    queue: [{ project_id: 'p-alpha' }, { project_id: 'p-other' }],
    inbox: { 'p-alpha': [{ needs_answer: true }, { needs_answer: true, request_id: 'r1' }, { needs_answer: false }, { needs_answer: true, approval_pending: true }] },
    summaries: [], stats: {},
  };
  const e = L.entry(project(), reads);
  assert.deepEqual(e.waiting, { requests: 1, threads: 1, launches: 1, held: 1 });
  assert.equal(e.waits, 3);
  assert.equal(e.coordinator.lane_id, 'lane-c');
  assert.equal(e.workers.length, 1);
  assert.equal(e.sessions.length, 2);
  const a = L.alert(e);
  assert.equal(a.kind, 'waits');
  assert.equal(a.text, '3 wait for you');
  assert.equal(a.href, '#/projects/p-alpha?tab=approvals');
});

test('the alert opens the inbox for conversations alone, then says held launches, then a missing coordinator', () => {
  const base = { sessions: [coordinator()], requests: [], approvals: [], queue: [], summaries: [], stats: {} };
  const threads = L.entry(project(), Object.assign({}, base, { inbox: { 'p-alpha': [{ needs_answer: true }] } }));
  assert.deepEqual(L.alert(threads), { kind: 'waits', text: '1 waits for you', href: '#/projects/p-alpha?tab=inbox' });
  const held = L.entry(project(), Object.assign({}, base, { queue: [{ project_id: 'p-alpha' }, { project_id: 'p-alpha' }] }));
  assert.equal(L.alert(held).text, '2 launches queued');
  const alone = L.entry(project(), Object.assign({}, base, { sessions: [] }));
  assert.equal(L.alert(alone).text, 'No coordinator');
  assert.equal(L.alert(L.entry(project({ autonomy: 'manual' }), Object.assign({}, base, { sessions: [] }))), null, 'a manual project needs no coordinator');
  assert.equal(L.alert(L.entry(project(), base)), null);
});

test('the filters group the projects, and the list is by name', () => {
  const reads = { sessions: [coordinator(), session(), session({ lane_id: 'w-b', project_id: 'p-b', state: 'idle' })], requests: [], approvals: [{ project_id: 'p-c' }], queue: [], summaries: [], stats: {} };
  const entries = [
    L.entry(project(), reads), // working, with a coordinator
    L.entry(project({ id: 'p-b', slug: 'beta', name: 'Beta', autonomy: 'manual', coordinator_lane_id: '' }), reads), // idle
    L.entry(project({ id: 'p-c', slug: 'gamma', name: 'Gamma', paused: true, coordinator_lane_id: '' }), reads), // paused, waits
  ];
  const g = L.groups(entries);
  assert.deepEqual(g.needs.map((e) => e.project.slug), ['gamma']);
  assert.deepEqual(g.working.map((e) => e.project.slug), ['alpha']);
  assert.deepEqual(g.paused.map((e) => e.project.slug), ['gamma']);
  assert.deepEqual(L.shown(entries, 'all', '').map((e) => e.project.slug), ['alpha', 'beta', 'gamma'], 'by name');
  assert.deepEqual(L.shown(entries, 'all', 'BET').map((e) => e.project.slug), ['beta'], 'search matches the name or slug, ignoring case');
  assert.deepEqual(L.shown(entries, 'unknown', 'al').map((e) => e.project.slug), ['alpha'], 'an unknown filter shows all');
  assert.deepEqual(L.lede(entries), { text: '3 projects · 1 session working', waits: '1 waits for you' });
});

test('the crew is the coordinator, the other sessions and the free worker places, at most ten marks', () => {
  const sessions = [coordinator()];
  for (let i = 0; i < 12; i++) sessions.push(session({ lane_id: 'w' + i }));
  const e = L.entry(project({ max_workers: 20 }), { sessions, summaries: [], stats: {} });
  const c = L.crew(e);
  assert.equal(c.lead.name, 'Coordinator');
  assert.equal(c.lead.sub, 'idle on alpha');
  assert.equal(c.marks.length, 10);
  assert.equal(c.more, 2);
  assert.equal(c.free, 0);
  assert.equal(c.count, '12 / 20 workers');
  const small = L.crew(L.entry(project(), { sessions: [coordinator(), session()], summaries: [], stats: {} }));
  assert.equal(small.free, 3);
  assert.equal(L.crew(L.entry(project({ autonomy: 'manual' }), { sessions: [], summaries: [], stats: {} })).lead.name, 'You drive it');
  assert.equal(L.crew(L.entry(project(), { sessions: [], summaries: [], stats: {} })).lead.name, 'No coordinator');
});

test('activity says active now while a session works, else how long ago', () => {
  const ago = (ms, now) => Math.round((now - ms) / 60000) + 'm';
  const working = L.entry(project(), { sessions: [session({ last_activity_at: 0 })], summaries: [], stats: {} });
  assert.equal(L.activity(working, 600000, ago), 'active now');
  const idle = L.entry(project(), { sessions: [session({ state: 'idle', last_activity_at: 1 })], summaries: [], stats: {} });
  assert.equal(L.activity(idle, 720001, ago), 'active 12m ago');
  assert.equal(L.activity(L.entry(project(), { sessions: [], summaries: [], stats: {} }), 1, ago), '');
});
