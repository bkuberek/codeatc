'use strict';
// Run with `node --test web/app`.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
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

test('the spend of a summary is seven days by provider, with a null kept as no estimate', () => {
  const s = L.spendFromSummary({ week_usd: 30, days: [
    { day: FROM, by_provider: { claude: 10, codex: 15 } }, { day: FROM + DAY, by_provider: {} }, { day: FROM + 2 * DAY, by_provider: { codex: null } },
  ] });
  assert.equal(s.week, 30);
  assert.deepEqual(s.days[0].by_provider, { claude: 10, codex: 15 });
  assert.equal(L.unestimated(s.days[2]), true);
  assert.equal(L.dayTotal(s.days[2]), 0);
  assert.equal(L.unestimated(s.days[1]), false, 'a day with no usage is not one with no estimate');
  assert.equal(L.spendFromSummary(null), null);
  assert.equal(L.spendFromSummary({ week_usd: 1, days: Array.from({ length: 9 }, (_, i) => ({ day: FROM + i * DAY, by_provider: {} })) }).days.length, 7, 'the last seven days');
});

test('a week with usage and no estimate at all has no total', () => {
  assert.equal(L.spendFromSummary({ week_usd: null, days: [{ day: FROM, by_provider: { codex: null } }] }).week, null);
  assert.equal(L.spendFromSummary({ week_usd: null, days: [{ day: FROM, by_provider: { codex: null } }, { day: FROM + DAY, by_provider: { codex: 4 } }] }).week, 4);
  assert.equal(L.spendFromSummary({ week_usd: null, days: [{ day: FROM, by_provider: {} }] }).week, 0, 'a week with no usage is $0, not "no estimate"');
});

test('a summary (slice P4) gives what waits, the spend and the work', () => {
  const p = project({ summary: {
    waiting: { requests: 1, threads: 2, launch_approvals: 1, held_launches: 3 },
    spend: { today_usd: 4, week_usd: 40, days: [{ day: FROM, by_provider: { claude: 4, codex: null } }] },
    work: { project_id: 'p-alpha', summary: { counts: { in_progress: 1 }, ready: 0 } },
  } });
  const e = L.entry(p, { sessions: [coordinator(), session(), session({ lane_id: 'lane-x', project_id: 'p-other' })] });
  assert.equal(e.waits, 4, 'requests, threads and launch approvals from the summary; held launches apart');
  assert.deepEqual(e.waiting, { requests: 1, threads: 2, launches: 1, held: 3 });
  assert.equal(e.spend.week, 40);
  assert.equal(e.spend.days[0].by_provider.codex, null);
  assert.equal(e.counts.in_progress, 1);
  assert.equal(e.coordinator.lane_id, 'lane-c');
  assert.equal(e.workers.length, 1);
  assert.equal(e.sessions.length, 2);
  const unread = L.entry(project({ summary: { waiting: {}, spend: null, work: null } }), { sessions: [] });
  assert.equal(unread.work, null, 'a summary whose work is null has not been read');
  assert.equal(unread.waits, 0);
});

test('a project without a summary shows no waits, no spend and no work, never guessed numbers', () => {
  const e = L.entry(project(), { sessions: [coordinator()] });
  assert.deepEqual(e.waiting, { requests: 0, threads: 0, launches: 0, held: 0 });
  assert.equal(e.waits, 0);
  assert.equal(e.spend, null);
  assert.equal(e.work, null);
  assert.equal(e.counts, null);
  assert.equal(L.alert(e), null);
});

// read() is the browser half of the file: it runs in a context with a fake console API that records every call.
function readIn(api) {
  const ctx = { LabUtil: { h() {} }, LabUI: {}, LabAPI: api, LabLive: {} };
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync(path.join(__dirname, 'project-list.js'), 'utf8'), ctx);
  return ctx.LabProjectList.read();
}
function recordingAPI(projects, sessions) {
  const calls = [];
  const api = { calls };
  ['projects', 'sessions', 'inbox', 'approvals', 'requests', 'launchQueue', 'workSummaries', 'projectStats'].forEach((name) => {
    api[name] = (q) => {
      calls.push(name + (q && q.with ? '?with=' + q.with : ''));
      if (name === 'projects') return Promise.resolve({ projects });
      if (name === 'sessions') return Promise.resolve({ sessions });
      return Promise.reject(new Error(name + ' is not read by the list'));
    };
  });
  return api;
}

test('read() is one read of the projects with their summaries, so a waiting instruction behind 100 notices counts', async () => {
  // A manual project with one unanswered coordinator instruction followed by 100 notices: the console's exact count is
  // in the summary, and no page of the inbox stands in for it.
  const waiting = { requests: 0, threads: 1, launch_approvals: 0, held_launches: 0 };
  const api = recordingAPI([
    project({ id: 'p-manual', slug: 'manual', name: 'Manual', autonomy: 'manual', coordinator_lane_id: '', summary: { waiting, spend: null, work: null } }),
    project({ id: 'p-old', slug: 'old', archived_at: 5 }),
  ], [coordinator()]);
  const d = await readIn(api);
  assert.deepEqual(api.calls.sort(), ['projects?with=summary', 'sessions']);
  assert.equal(d.entries.length, 1, 'archived projects are left out');
  assert.equal(d.entries[0].waits, 1);
  assert.deepEqual(L.groups(d.entries).needs.map((e) => e.project.slug), ['manual']);
  assert.equal(L.alert(d.entries[0]).text, '1 waits for you');
});

test('read() shows a project that lacks a summary without those parts', async () => {
  const api = recordingAPI([project({ coordinator_lane_id: '' , autonomy: 'manual' })], []);
  const d = await readIn(api);
  assert.deepEqual(api.calls.sort(), ['projects?with=summary', 'sessions']);
  assert.equal(d.entries[0].waits, 0);
  assert.equal(d.entries[0].spend, null);
  assert.equal(d.entries[0].work, null);
});

test('the chip opens the Approvals page for requests and launch approvals, the Inbox of the project for conversations alone', () => {
  const summary = (w) => project({ summary: { waiting: w, spend: null, work: null } });
  const reads = { sessions: [coordinator()] };
  assert.deepEqual(L.alert(L.entry(summary({ requests: 1, threads: 1, launch_approvals: 1 }), reads)), { kind: 'waits', text: '3 wait for you', href: '#/approvals' });
  assert.equal(L.alert(L.entry(summary({ launch_approvals: 1 }), reads)).href, '#/approvals');
  assert.deepEqual(L.alert(L.entry(summary({ threads: 1 }), reads)), { kind: 'waits', text: '1 waits for you', href: '#/inbox?project=alpha' });
  const held = L.alert(L.entry(summary({ held_launches: 2 }), reads));
  assert.equal(held.text, '2 launches queued');
  assert.equal(held.href, '#/projects/p-alpha');
  const alone = L.entry(project(), { sessions: [] });
  assert.equal(L.alert(alone).text, 'No coordinator');
  assert.equal(L.alert(L.entry(project({ autonomy: 'manual' }), { sessions: [] })), null, 'a manual project needs no coordinator');
  assert.equal(L.alert(L.entry(project(), reads)), null);
});

test('the filters group the projects, and the list is by name', () => {
  const reads = { sessions: [coordinator(), session(), session({ lane_id: 'w-b', project_id: 'p-b', state: 'idle' })] };
  const entries = [
    L.entry(project(), reads), // working, with a coordinator
    L.entry(project({ id: 'p-b', slug: 'beta', name: 'Beta', autonomy: 'manual', coordinator_lane_id: '' }), reads), // idle
    L.entry(project({ id: 'p-c', slug: 'gamma', name: 'Gamma', paused: true, coordinator_lane_id: '', summary: { waiting: { launch_approvals: 1 } } }), reads), // paused, waits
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
  const e = L.entry(project({ max_workers: 20 }), { sessions });
  const c = L.crew(e);
  assert.equal(c.lead.name, 'Coordinator');
  assert.equal(c.lead.sub, 'idle on alpha');
  assert.equal(c.marks.length, 10);
  assert.equal(c.more, 2);
  assert.equal(c.free, 0);
  assert.equal(c.count, '12 / 20 workers');
  const small = L.crew(L.entry(project(), { sessions: [coordinator(), session()] }));
  assert.equal(small.free, 3);
  assert.equal(L.crew(L.entry(project({ autonomy: 'manual' }), { sessions: [] })).lead.name, 'You drive it');
  assert.equal(L.crew(L.entry(project(), { sessions: [] })).lead.name, 'No coordinator');
});

test('activity says active now while a session works, else how long ago', () => {
  const ago = (ms, now) => Math.round((now - ms) / 60000) + 'm';
  const working = L.entry(project(), { sessions: [session({ last_activity_at: 0 })] });
  assert.equal(L.activity(working, 600000, ago), 'active now');
  const idle = L.entry(project(), { sessions: [session({ state: 'idle', last_activity_at: 1 })] });
  assert.equal(L.activity(idle, 720001, ago), 'active 12m ago');
  assert.equal(L.activity(L.entry(project(), { sessions: [] }), 1, ago), '');
});
