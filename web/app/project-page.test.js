'use strict';
// Run with `node --test web/app`.
const test = require('node:test');
const assert = require('node:assert/strict');
const P = require('./project-page.js');

test('the tab bar is Overview, Sessions, Inbox, Approvals, Files, the Work link, Activity and Setup', () => {
  assert.deepEqual(P.TABS.map((t) => t.key), ['overview', 'sessions', 'inbox', 'approvals', 'files', 'work', 'activity', 'setup']);
  assert.deepEqual(P.TABS.filter((t) => t.link).map((t) => t.key), ['work']);
  assert.equal(P.isTab('work'), false);
  assert.equal(P.isTab('artifacts'), false);
});

test('a page opens on ?tab=, else the tab kept for the project, else Overview; never on Work', () => {
  assert.equal(P.tabOf({ tab: 'setup' }, 'files'), 'setup');
  assert.equal(P.tabOf({}, 'files'), 'files');
  assert.equal(P.tabOf({ tab: 'work' }, 'activity'), 'activity');
  assert.equal(P.tabOf({ tab: 'nonsense' }, 'nonsense'), 'overview');
  assert.equal(P.tabOf(null, ''), 'overview');
  assert.equal(P.tabStoreKey('01P'), 'lab-ui-project-tab:01P');
});

test('a tab’s address is the project’s with ?tab=, and Overview is the project’s own', () => {
  assert.equal(P.tabHash('01P', 'overview'), '#/projects/01P');
  assert.equal(P.tabHash('01P', 'setup'), '#/projects/01P?tab=setup');
});

test('money is whole dollars below a thousand, then thousands with one decimal', () => {
  assert.equal(P.money(0), '$0');
  assert.equal(P.money(412.4), '$412');
  assert.equal(P.money(1796), '$1.8k');
  assert.equal(P.money(2000), '$2k');
  assert.equal(P.money(18400), '$18k');
});

test('the state line says the coordinator, the workers against the cap, the work and the week', () => {
  const p = { coordinator_lane_id: 'C', max_workers: 6, autonomy: 'autonomous' };
  const sessions = [
    { lane_id: 'C', role: 'coordinator', state: 'idle', machine_name: 'alpha' },
    { lane_id: 'W1', role: 'worker', state: 'working' },
    { lane_id: 'W2', role: 'worker', state: 'waiting' },
    { lane_id: 'R', role: 'reviewer', state: 'working' },
  ];
  assert.equal(P.stateLine(p, sessions, '2 in progress · 3 ready', 1796), 'Coordinator idle on alpha · 2 of 6 workers, 1 working · 2 in progress · 3 ready · $1.8k this week');
  assert.equal(P.stateLine(p, [], '', null), 'No coordinator · 0 of 6 workers');
  assert.equal(P.stateLine({ autonomy: 'manual', max_workers: 1 }, [], '', 0), 'You coordinate · 0 of 1 worker · $0 this week');
  assert.equal(P.stateLine(p, [{ lane_id: 'C', role: 'coordinator', state: 'needs_input' }], '', null), 'Coordinator needs input · 0 of 6 workers');
});

test('the week’s estimate is the 7-day range’s total, or nothing', () => {
  assert.equal(P.weekCost({ usage: { totals: { cost_usd: 412.5 } } }), 412.5);
  assert.equal(P.weekCost({ usage: {} }), null);
  assert.equal(P.weekCost(null), null);
});

test('an event reads in the owner’s words, with its change', () => {
  assert.equal(P.eventText({ type: 'project.updated', actor: { kind: 'owner' } }), 'You changed the settings');
  assert.equal(P.eventText({ type: 'project.autonomy_changed', actor: { kind: 'owner' }, data: { from: 'supervised', to: 'autonomous' } }), 'You changed the autonomy: supervised → autonomous');
  assert.equal(P.eventText({ type: 'project.paused', actor: { kind: 'session' } }), 'A session paused the project');
  assert.equal(P.eventText({ type: 'project.workers_stopped', actor: { kind: 'system' } }), 'The console stopped the workers');
  assert.equal(P.eventText({ type: 'project.something_new', actor: { kind: 'owner' } }), 'You: project something new');
});

test('the history is the last 40 events, newest first', () => {
  const events = Array.from({ length: 45 }, (_, i) => ({ id: i }));
  const list = P.history(events);
  assert.equal(list.length, 40);
  assert.equal(list[0].id, 44);
  assert.equal(list[39].id, 5);
});

test('the checkouts matrix is each repository against every machine that is not revoked, by name', () => {
  const p = { repositories: [
    { slug: 'site', home: true, machines: [
      { machine_id: 'MA', machine: 'alpha', path: '/home/user/site', state: 'ready' },
      { machine_id: 'MB', machine: 'beta', path: '/home/user/site', state: 'missing' },
    ] },
    { slug: 'docs', machines: [
      { machine_id: 'MA', machine: 'alpha', path: '/home/user/docs', state: 'different_remote' },
      { machine_id: 'MB', machine: 'beta', path: '', state: 'unknown' },
    ] },
  ] };
  const machines = [{ id: 'MB', name: 'beta' }, { id: 'MA', name: 'alpha' }, { id: 'MG', name: 'gamma' }, { id: 'MR', name: 'retired', status: 'revoked' }];
  const m = P.checkoutMatrix(p, machines);
  assert.deepEqual(m.machines.map((c) => c.name), ['alpha', 'beta', 'gamma']);
  assert.deepEqual(m.rows.map((r) => [r.slug, r.home]), [['site', true], ['docs', false]]);
  assert.deepEqual(m.rows[0].cells.map((c) => c.tone), ['ready', 'missing', 'none']);
  assert.deepEqual(m.rows[1].cells.map((c) => c.tone), ['warn', 'unknown', 'none']);
  assert.equal(m.rows[0].cells[0].machine_id, 'MA');
  assert.equal(m.rows[0].cells[0].path, '/home/user/site');
  assert.equal(m.rows[1].cells[0].words, 'another remote');
  assert.equal(P.checkoutMatrix({}, machines).rows.length, 0);
});

test('Setup has a card per Settings section after Repositories and Folders, in the settings page’s order', () => {
  const p = { slug: 'example', name: 'Example', autonomy: 'supervised', merge_policy: 'owner', review_policy: 'reviewer_role', max_workers: 3,
    allowed_machines: ['alpha', 'beta'], subscription_ceiling_pct: 80, coordinator_provider: 'codex', tracker_kind: 'files', tracker_ref: 'odd/tasks/*.md',
    economy: { budget_guard: true, daily_spend_cap_usd: 120 }, economy_defaults: { default_tier: 'standard', tier_choice: 'coordinator', escalation: 'coordinator' },
    streams: [{ name: 'Payments' }, { name: 'Web' }], memory_kind: 'engram', memory_ref: '' };
  const cards = P.setupCards(p, [], 'Global defaults');
  assert.deepEqual(cards.map((c) => c.id), ['general', 'autonomy', 'limits', 'coordinator', 'economy', 'workers', 'tracker', 'work', 'streams', 'memory', 'notifications']);
  const fact = (id, label) => cards.find((c) => c.id === id).facts.find((f) => f[0] === label)[1];
  assert.equal(fact('autonomy', 'Merging'), 'You merge');
  assert.equal(fact('autonomy', 'Review'), 'The reviewer role');
  assert.equal(fact('limits', 'Machines'), 'alpha, beta');
  assert.equal(fact('coordinator', 'Provider'), 'Codex');
  assert.equal(fact('economy', 'Budget guard'), 'On · $120 a day');
  assert.equal(fact('economy', 'Default tier'), 'Standard');
  assert.equal(fact('tracker', 'Tracker'), 'Task files · odd/tasks/*.md');
  assert.equal(fact('streams', 'Streams'), 'Payments, Web');
  assert.equal(fact('memory', 'Memory'), 'Engram · example');
  assert.equal(fact('notifications', 'Alerts'), 'Global defaults');
  assert.equal(cards.find((c) => c.id === 'tracker').facts.length, 2);
  assert.equal(P.setupCards({ tracker_kind: 'none', allowed_machine_ids: ['MA'] }, [{ id: 'MA', name: 'alpha' }]).find((c) => c.id === 'limits').facts.find((f) => f[0] === 'Machines')[1], 'alpha');
  assert.equal(P.setupCards({ tracker_kind: 'none' }, []).find((c) => c.id === 'tracker').facts.length, 1);
});
