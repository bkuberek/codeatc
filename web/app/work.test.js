'use strict';
// Run with `node --test web/app`.
const test = require('node:test');
const assert = require('node:assert/strict');
const W = require('./work.js');

const DAY = 86400000;
const NOW = 1_800_000_000_000;

function item(id, over) {
  return Object.assign({ id, title: 'Title of ' + id, state: 'todo', state_label: 'todo', ready: false, sessions: [] }, over || {});
}

test('filters by text, state, label, assignee, sessions and readiness', () => {
  const items = [
    item('bd-1', { title: 'Fix the login', labels: ['ui'], assignee: 'demo-worker-1', sessions: [{ lane_id: 'a' }] }),
    item('bd-2', { state: 'in_progress', labels: ['api'], ready: false }),
    item('T9-coordinators', { ready: true }),
  ];
  const f = W.loadPrefs(null);
  const ids = (over) => W.filterItems(items, Object.assign({}, f, over)).map((x) => x.id);
  assert.deepEqual(ids({}), ['bd-1', 'bd-2', 'T9-coordinators']);
  assert.deepEqual(ids({ text: 'LOGIN' }), ['bd-1']);
  assert.deepEqual(ids({ text: 't9' }), ['T9-coordinators']);
  assert.deepEqual(ids({ state: 'in_progress' }), ['bd-2']);
  assert.deepEqual(ids({ label: 'ui' }), ['bd-1']);
  assert.deepEqual(ids({ assignee: 'demo-worker-1' }), ['bd-1']);
  assert.deepEqual(ids({ session: 'has' }), ['bd-1']);
  assert.deepEqual(ids({ session: 'none' }), ['bd-2', 'T9-coordinators']);
  assert.deepEqual(ids({ ready: true }), ['T9-coordinators']);
});

test('the preferences persist and survive what they cannot read', () => {
  const store = new Map();
  const storage = { getItem: (k) => store.get(k) || null, setItem: (k, v) => store.set(k, v) };
  const p = W.loadPrefs(storage);
  p.mode = 'list'; p.state = 'blocked'; p.ready = true;
  W.savePrefs(storage, p);
  assert.ok(store.has(W.PREFS_KEY));
  const back = W.loadPrefs(storage);
  assert.equal(back.mode, 'list');
  assert.deepEqual(back.state, ['blocked']);
  assert.equal(back.ready, true);
  store.set(W.PREFS_KEY, '{not json');
  assert.equal(W.loadPrefs(storage).mode, '');
  store.set(W.PREFS_KEY, '{"ready":"yes","mode":3}');
  const typed = W.loadPrefs(storage);
  assert.equal(typed.ready, false);
  assert.equal(typed.mode, '');
});

test('the ready queue is by priority, then age, at most ten', () => {
  const items = [];
  for (let i = 0; i < 14; i++) items.push(item('r' + i, { ready: true, priority: i % 3, created_at: 1000 + i }));
  items.push(item('notready', { priority: 0 }));
  const q = W.readyQueue(items);
  assert.equal(q.length, 10);
  assert.deepEqual(q.slice(0, 3).map((x) => x.id), ['r0', 'r3', 'r6']);
  assert.ok(!q.some((x) => x.id === 'notready'));
});

test('the board shows canceled only on request, unknown only when present, and the unarchived done items', () => {
  const items = [
    item('a', { state: 'todo', priority: 2 }), item('b', { state: 'todo', priority: 0 }),
    item('c', { state: 'canceled' }),
    item('old', { state: 'done', closed_at: NOW - 10 * DAY }),
    item('new', { state: 'done', closed_at: NOW - DAY }),
    item('ledger', { state: 'done' }),
  ];
  const f = W.loadPrefs(null);
  let cols = W.columns(W.filterItems(items, f, NOW), f);
  assert.deepEqual(cols.map((c) => c.state), ['backlog', 'todo', 'in_progress', 'blocked', 'in_review', 'done']);
  assert.deepEqual(cols[1].items.map((x) => x.id), ['b', 'a']);
  // Each column carries its meaning, the heading's tooltip.
  assert.equal(cols[0].meaning, 'Pending, in the queue');
  assert.equal(cols[1].meaning, 'Opened, or next in line, for workers to claim');
  cols.forEach((c) => assert.ok(c.meaning, c.state + ' has a meaning'));
  assert.deepEqual(cols[5].items.map((x) => x.id).sort(), ['ledger', 'new']);
  cols = W.columns(items.concat([item('u', { state: 'unknown' })]), Object.assign({}, f, { state: 'canceled' }), NOW);
  assert.deepEqual(cols.map((c) => c.state).slice(-2), ['canceled', 'unknown']);
  // With several states chosen, Canceled shows when they include it.
  assert.ok(W.columns(items, Object.assign({}, f, { state: ['todo', 'canceled'] }), NOW).some((c) => c.state === 'canceled'));
  assert.ok(!W.columns(items, Object.assign({}, f, { state: ['todo', 'done'] }), NOW).some((c) => c.state === 'canceled'));
  const many = [];
  for (let i = 0; i < 45; i++) many.push(item('d' + i, { state: 'done', closed_at: NOW - i * 1000 }));
  // The columns draw what they are given, newest done first; the archive (20 by default) is filterItems'.
  const done = W.columns(many, f).filter((c) => c.state === 'done')[0];
  assert.equal(done.items.length, 45);
  assert.equal(done.more, 0);
  assert.equal(done.items[0].id, 'd0');
  assert.equal(W.columns(W.filterItems(many, f, NOW), f).filter((c) => c.state === 'done')[0].items.length, 20);
});

test('sorting the list', () => {
  const items = [item('bd-10', { priority: 1, updated_at: 3 }), item('bd-9', { priority: 0, updated_at: 1 }), item('bd-11', { updated_at: 2, sessions: [{}, {}] })];
  assert.deepEqual(W.sortItems(items, 'id', 'asc').map((x) => x.id), ['bd-9', 'bd-10', 'bd-11']);
  assert.deepEqual(W.sortItems(items, 'priority', 'asc').map((x) => x.id), ['bd-9', 'bd-10', 'bd-11']);
  assert.deepEqual(W.sortItems(items, 'updated', 'asc').map((x) => x.id), ['bd-10', 'bd-11', 'bd-9']);
  assert.deepEqual(W.sortItems(items, 'session', 'asc')[0].id, 'bd-11');
  assert.deepEqual(W.sortItems(items, 'id', 'desc').map((x) => x.id), ['bd-11', 'bd-10', 'bd-9']);
});

test('the project list line and its age', () => {
  const row = { summary: { counts: { in_progress: 3, blocked: 1 }, ready: 5, unknown: 0, total: 20 }, changed_at: NOW - 3 * 3600000 };
  assert.equal(W.summaryText(row, NOW), '3 in progress · 5 ready · 1 blocked · 3 h old');
  assert.equal(W.summaryText({ summary: { counts: {}, ready: 0, total: 4 }, changed_at: NOW }, NOW), '4 items');
  assert.equal(W.summaryText(null, NOW), '');
});

test('a session’s note and the newest one on an item', () => {
  assert.equal(W.noteLine({ handle: 'worker-a3', work_state: 'in_review', work_note: 'PR #41 open' }), 'worker-a3: in review — PR #41 open');
  assert.equal(W.noteLine({ handle: 'w', work_note: 'only a note' }), 'w: only a note');
  assert.equal(W.noteLine({ handle: 'w' }), '');
  const it = item('x', { sessions: [{ handle: 'a', work_state: 'blocked', work_at: 1 }, { handle: 'b', work_note: 'newer', work_at: 2 }] });
  assert.equal(W.latestNote(it), 'b: newer');
});

test('the Settings change of the tracker names only what differs', () => {
  const files = { tracker_kind: 'files', tracker_ref: 'odd/tasks/*.md', tracker_config: {}, tracker_machine_id: null };
  const same = { kind: 'files', ref: 'odd/tasks/*.md', layout: 'files', columns: {}, stateMap: {}, machine: '' };
  assert.deepEqual(W.trackerPatch(files, same), {});
  assert.deepEqual(W.trackerPatch(files, Object.assign({}, same, { stateMap: { 'fix round': 'in_progress' } })),
    { tracker_config: { state_map: { 'fix round': 'in_progress' } } });
  assert.deepEqual(W.trackerPatch(files, Object.assign({}, same, { layout: 'table', ref: 'docs/ledger.md', columns: { state: 'Stage' } })),
    { tracker_ref: 'docs/ledger.md', tracker_config: { layout: 'table', columns: { state: 'Stage' } } });
  // The owner items' heading is kept, so a save does not drop it.
  assert.deepEqual(W.trackerPatch(files, Object.assign({}, same, { layout: 'table', ref: 'docs/ledger.md', columns: { owner_heading: 'Owner queue' } })),
    { tracker_ref: 'docs/ledger.md', tracker_config: { layout: 'table', columns: { owner_heading: 'Owner queue' } } });
  assert.deepEqual(W.trackerPatch(files, Object.assign({}, same, { machine: 'M1' })), { tracker_machine_id: 'M1' });
  assert.deepEqual(W.trackerPatch({ tracker_kind: 'none' }, { kind: 'beads', beadsOwn: true, stateMap: {}, machine: '' }),
    { tracker_kind: 'beads', tracker_ref: '.beads', tracker_config: {} });
  assert.deepEqual(W.trackerPatch(files, { kind: 'none', machine: '' }), { tracker_kind: 'none' });
});

test('what an error means to the owner', () => {
  assert.match(W.errorHelp('database_not_found', 'alpha'), /No Beads database in the checkout on alpha/);
  assert.match(W.errorHelp('labd_too_old'), /the tracker machine/);
  assert.equal(W.errorHelp('something_else', 'alpha'), '');
});

test('what an item waits on that names no item is a note, not a count', () => {
  assert.equal(W.unresolvedNote(item('x')), '');
  assert.equal(W.unresolvedNote(item('x', { unresolved: ['the owner: Apple signing'] })), 'also waits on: the owner: Apple signing');
  assert.equal(W.unresolvedNote(item('x', { unresolved: ['a', 'b', 'c'] })), 'also waits on: a (+2)');
});

test('the radar groups items by their first label: the most common each a sector, the rest together', () => {
  const items = [];
  const labels = ['api', 'ui', 'db', 'docs', 'ci', 'infra', 'perf', 'auth', 'billing'];
  labels.forEach((l, i) => { for (let n = 0; n <= 10 - i; n++) items.push(item(l + '-' + n, { labels: [l, 'extra'] })); });
  items.push(item('bare-1'), item('bare-2', { labels: [] }));
  const g = W.radarGroups(items);
  const names = g.sectors.map((s) => s.name);
  assert.deepEqual(names.slice(0, W.RADAR_GROUPS), ['api', 'ci', 'db', 'docs', 'infra', 'perf', 'ui'], 'the seven most common, in name order');
  assert.deepEqual(names.slice(W.RADAR_GROUPS), ['other labels', 'no label']);
  assert.equal(g.sectors.reduce((n, s) => n + s.count, 0), items.length, 'every item is in one sector');
  assert.equal(g.keyOf(items[0]), 'label:api');
  assert.equal(g.keyOf(item('x', { labels: ['billing'] })), '~other');
  assert.equal(g.keyOf(item('y')), '~none');
  const none = W.radarGroups([item('a'), item('b')]);
  assert.deepEqual(none.sectors, [{ key: '~none', name: 'every item', count: 2 }], 'no labels at all: one sector');
});

test('the radar shows what the columns show: no archived done item, canceled only when asked', () => {
  const f = W.loadPrefs(null);
  const items = [
    item('a', { state: 'in_progress' }), item('b', { state: 'done', closed_at: NOW - DAY }), item('c', { state: 'done', closed_at: NOW - 30 * DAY }),
    item('d', { state: 'canceled' }), item('e', { state: 'backlog' }),
  ];
  assert.deepEqual(W.radarShown(items, f, NOW).map((x) => x.id).sort(), ['a', 'b', 'e']);
  // The radar applies the filters itself: a state filter of Canceled alone shows only the canceled item.
  assert.deepEqual(W.radarShown(items, Object.assign({}, f, { state: 'canceled' }), NOW).map((x) => x.id).sort(), ['d']);
  assert.deepEqual(W.radarShown(items, Object.assign({}, f, { older: true }), NOW).map((x) => x.id).sort(), ['a', 'b', 'c', 'e']);
  const two = Object.assign({}, f, { state: ['in_progress', 'canceled'] });
  assert.deepEqual(W.radarShown(W.filterItems(items, two, NOW), two, NOW).map((x) => x.id).sort(), ['a', 'd']);
  assert.deepEqual(W.MODES.map((m) => m[1]), ['List', 'Columns', 'Radar']);
});

test('a ledger row\'s body reads as fields whose values are markdown, with their pipes back', () => {
  const body = '| Column | Value |\n|---|---|\n| ID | **B4** |\n| Task | Read the `a\\|b` [docs](https://example.com) |\n| Owner |  |\n';
  assert.deepEqual(W.ledgerFields(body), [
    { name: 'ID', value: '**B4**' },
    { name: 'Task', value: 'Read the `a|b` [docs](https://example.com)' },
    { name: 'Owner', value: '' },
  ]);
  assert.equal(W.ledgerFields('# A task file\n\n| a | b |\n|---|---|\n'), null, 'a task file with a table is markdown');
  assert.equal(W.ledgerFields(''), null);
});

test('the sheet drops a first heading that only repeats the title', () => {
  assert.equal(W.bodyWithoutTitle('# A5 Work view\n\n- [x] specs\n', 'A5 Work view'), '\n- [x] specs\n');
  assert.equal(W.bodyWithoutTitle('# Another\n\ntext', 'A5 Work view'), '# Another\n\ntext');
  assert.equal(W.bodyWithoutTitle('# A5 Work view\n', 'A5 Work view'), '');
  assert.equal(W.bodyWithoutTitle('', 'x'), '');
});

test('a board column draws its cards a page at a time', () => {
  const items = Array.from({ length: 740 }, (_, i) => item('d-' + i, { state: 'done' }));
  assert.deepEqual([W.columnPage(items).shown.length, W.columnPage(items).rest], [W.COLUMN_PAGE, 740 - W.COLUMN_PAGE]);
  assert.deepEqual([W.columnPage(items, 100).shown.length, W.columnPage(items, 100).rest], [100, 640]);
  assert.deepEqual([W.columnPage(items.slice(0, 3)).shown.length, W.columnPage(items.slice(0, 3)).rest], [3, 0]);
});

test('only a manual project shows the ready queue with launches; a coordinator launches for the others', () => {
  assert.equal(W.showsReady({ autonomy: 'manual' }), true);
  assert.equal(W.showsReady({ autonomy: 'supervised' }), false);
  assert.equal(W.showsReady({ autonomy: 'autonomous' }), false);
  assert.equal(W.showsReady(null), false);
});

test('an item takes its progress from its checklist, else from its newest live session that reported steps', () => {
  assert.deepEqual(W.itemProgress({ progress: { done: 1, total: 3 }, sessions: [{ state: 'working', work_done: 4, work_total: 5, work_at: 9 }] }), { done: 1, total: 3 });
  const p = W.itemProgress({ sessions: [
    { handle: 'a', state: 'working', work_done: 1, work_total: 4, work_at: 1 },
    { handle: 'b', state: 'idle', work_done: 3, work_total: 5, work_at: 2 },
    { handle: 'c', state: 'ended', work_done: 5, work_total: 5, work_at: 3 },
  ] });
  assert.deepEqual(p, { done: 3, total: 5, from: 'b' });
  assert.equal(W.itemProgress({ sessions: [{ state: 'working' }] }), null);
  assert.equal(W.itemProgress({}), null);
});

// Owner items (work.md, "Owner items"): the Waiting on you strip and why a card is blocked.
const ledger = () => [
  item('Print-budget', { kind: 'owner', state: 'blocked', title: 'Raise the print budget', requests: [{ id: 'r1', question: 'Raise it?' }] }),
  item('Consent', { kind: 'owner', state: 'blocked', title: 'Approve the consent text' }),
  item('Colour', { kind: 'owner', state: 'done', title: 'Pick the colour' }),
  item('Paper', { kind: 'owner', state: 'blocked', title: 'Choose the paper' }),
  item('K1', { state: 'blocked', blocked_by: ['Print-budget'], waits_on_owner: ['Print-budget'], requests: [{ id: 'r1', question: 'Raise it?' }] }),
  item('K2', { state: 'blocked', blocked_by: ['Print-budget', 'K1'], waits_on_owner: ['Print-budget'] }),
  item('K3', { state: 'blocked', blocked_by: ['Consent', 'Print-budget'], waits_on_owner: ['Consent', 'Print-budget'] }),
  item('K4', { state: 'backlog', blocked_by: ['K1', 'K2', 'K3', 'K5'] }),
  item('K5', { state: 'blocked', outside: [{ who: 'courier', what: 'pickup window' }] }),
  item('K6', { state: 'blocked', unresolved: ['Nobody we know'] }),
  item('K7', { state: 'blocked', sessions: [{ handle: 'w-1', work_state: 'blocked', work_note: 'the build machine is down', work_at: 5 }] }),
  item('K8', { state: 'todo' }),
];

test('the strip lists the open owner items, the most rows unblocked first, with their requests', () => {
  const q = W.ownerQueue(ledger(), {});
  assert.equal(q.total, 4);
  assert.deepEqual(q.open.map((o) => [o.item.id, o.unblocks]), [['Print-budget', 3], ['Consent', 1], ['Paper', 0]]);
  assert.equal(q.open[0].request.id, 'r1');
  assert.equal(q.open[1].request, null); // not asked yet
  // A request answered on the page is no longer offered.
  assert.equal(W.ownerQueue(ledger(), { r1: { option: 'Yes' } }).open[0].request, null);
  // Every owner item settled: the strip stays, empty; no owner item at all: no strip.
  const settled = ledger().map((it) => (it.kind === 'owner' ? Object.assign({}, it, { state: 'done' }) : it));
  assert.deepEqual([W.ownerQueue(settled, {}).open.length, W.ownerQueue(settled, {}).total], [0, 4]);
  assert.equal(W.ownerQueue([item('A')], {}).total, 0);
  assert.equal(W.unblocksText(1), 'unblocks 1 item');
  assert.equal(W.unblocksText(16), 'unblocks 16 items');
});

test('a blocked card says why: the owner first, then blockers, an outside reason, the unresolved text or the note', () => {
  const items = ledger();
  const byId = {};
  items.forEach((it) => { byId[it.id] = it; });
  const why = (id) => W.blockReason(byId[id], byId);
  assert.deepEqual([why('K1').kind, why('K1').text, why('K1').more], ['owner', 'Raise the print budget', 0]);
  assert.deepEqual([why('K3').kind, why('K3').owners.map((o) => o.id), why('K3').more], ['owner', ['Consent', 'Print-budget'], 1]);
  // Open blockers, at most three named, the rest counted; a backlog item that waits is explained too.
  assert.deepEqual([why('K4').kind, why('K4').text, why('K4').blockers, why('K4').more], ['blockers', 'Waits on K1, K2, K3', ['K1', 'K2', 'K3'], 1]);
  assert.deepEqual([why('K5').kind, why('K5').text], ['outside', 'Waits on the courier: pickup window']);
  assert.deepEqual([why('K6').kind, why('K6').text], ['unresolved', 'Nobody we know']);
  assert.deepEqual([why('K7').kind, why('K7').text], ['note', 'w-1: blocked — the build machine is down']);
  // Nothing blocks a to-do item, and an owner item is the reason itself.
  assert.equal(why('K8').kind, '');
  assert.equal(why('Print-budget').kind, '');
  assert.equal(W.isOwnerItem(byId['Print-budget']), true);
  assert.equal(W.isOwnerItem(byId.K1), false);
});

test('an item offers the requests the page has not answered', () => {
  const k1 = ledger()[4];
  assert.deepEqual(W.openRequests(k1, {}).map((r) => r.id), ['r1']);
  assert.deepEqual(W.openRequests(k1, { r1: { option: 'Yes' } }), []);
  assert.deepEqual(W.openRequests(item('Z'), {}), []);
  assert.deepEqual(W.unblockCounts(ledger()), { 'Print-budget': 3, Consent: 1 });
});

test('heads keep full commit evidence while cards shorten the label', () => {
  const sha = 'a'.repeat(40);
  assert.deepEqual(W.headText({ head: { commit: sha, branch: 'task', source: 'ledger', stale: true, reason: 'The branch tip moved.' } }),
    { short: 'a'.repeat(12), full: sha, stale: true, reason: 'The branch tip moved.', branch: 'task', tip: '', base: '', baseTip: '' });
  assert.equal(W.headText({}), null);
  assert.equal(W.headText({ head: { commit: '<script>' } }), null);
  assert.equal(W.headText({ head: { commit: sha } }).stale, false);
});


test('all Work views share the default seven-day boundary and last-change fallback', () => {
  const items = [
    item('old-close', {state: 'done', closed_at: NOW - 8 * DAY, updated_at: NOW}),
    item('old-change', {state: 'done', updated_at: NOW - 8 * DAY}),
    item('boundary', {state: 'done', closed_at: NOW - 7 * DAY}),
    item('recent-change', {state: 'done', updated_at: NOW - DAY}),
    item('unknown-age', {state: 'done'}), item('active', {updated_at: NOW - 30 * DAY}),
  ];
  const f = W.loadPrefs(null);
  const visible = W.filterItems(items, f, NOW);
  assert.deepEqual(visible.map(x => x.id), ['boundary', 'recent-change', 'unknown-age', 'active']);
  assert.deepEqual(W.columns(visible, f).flatMap(c => c.items).map(x=>x.id).sort(), visible.map(x=>x.id).sort());
  assert.deepEqual(W.radarShown(items, f, NOW).map(x=>x.id).sort(), visible.map(x=>x.id).sort());
  assert.equal(W.filterItems(items, {...f, older: true}, NOW).length, 6);
  assert.equal(W.columns(W.filterItems(items, {...f, older: true}, NOW), f).flatMap(c=>c.items).length, 6);
  assert.equal(W.radarShown(items, {...f, older: true}, NOW).length, 6);
  assert.deepEqual(W.filterItems(items, {...f, older: true, state: 'done', text: 'old-'}, NOW).map(x=>x.id), ['old-close', 'old-change']);
});

test('Show archived (the saved older preference) survives a reload and ignores malformed preferences', () => {
  let value = '';
  const storage = {getItem:()=>value, setItem:(k,v)=>value=v};
  assert.equal(W.loadPrefs(storage).older, false);
  W.savePrefs(storage, {...W.loadPrefs(storage), older: true});
  assert.equal(W.loadPrefs(storage).older, true);
  value = '{"older":"true"}';
  assert.equal(W.loadPrefs(storage).older, false);
});


test('lanes group assignees and ledger headings, with active state counts and Unassigned last', () => {
  const items = [item('a', {assignee:'Lane 10',state:'in_progress'}), item('b', {assignee:'Lane 2',state:'in_review'}),
    item('c', {assignee:' Lane 2 ',state:'blocked'}), item('d', {assignee:'__proto__',state:'todo'}), item('e')];
  const groups = W.lanes(items, items);
  assert.deepEqual(groups.map(g=>g.name), ['__proto__', 'Lane 2', 'Lane 10', 'Unassigned']);
  assert.deepEqual(groups[1].items.map(it=>it.id), ['b','c']);
  assert.deepEqual(groups[1].counts, {in_progress:0,in_review:1,blocked:1});
  assert.equal(groups[3].items[0].id, 'e');
  assert.equal(W.laneKey({assignee:'   '}), 'unassigned');
  assert.equal(W.lanes([],[])[0].name, 'Unassigned');
});

test('lane filter combines with other filters and retains empty or missing lanes', () => {
  const items = [item('a',{assignee:'alpha',state:'blocked'}), item('b',{assignee:'beta',state:'in_review'}),item('c')];
  const prefs = {...W.loadPrefs(null),lane:'assigned:alpha',state:'in_review'};
  assert.deepEqual(W.filterItems(items,prefs,NOW),[]);
  assert.equal(W.lanes([],items,prefs.lane)[0].name,'alpha');
  assert.equal(W.lanes([],items,prefs.lane)[0].items.length,0);
  assert.equal(W.lanes([],items,'assigned:missing')[0].name,'missing');
  assert.deepEqual(W.filterItems(items,{lane:'unassigned'},NOW).map(it=>it.id),['c']);
  let saved;
  const storage={getItem:()=>saved,setItem:(k,v)=>saved=v};
  W.savePrefs(storage,prefs);
  assert.deepEqual(W.loadPrefs(storage).lane,['assigned:alpha']);
});

test('lane, state, label and assignee take several values: any value within a filter, every filter with a choice', () => {
  const items = [
    item('a', { state: 'in_progress', labels: ['ui'], assignee: 'alpha' }),
    item('b', { state: 'in_review', labels: ['api', 'db'], assignee: 'beta' }),
    item('c', { state: 'blocked', labels: ['db'], assignee: 'alpha' }),
    item('d', { state: 'todo' }),
  ];
  const f = W.loadPrefs(null);
  const ids = (over) => W.filterItems(items, Object.assign({}, f, over), NOW).map((x) => x.id);
  assert.deepEqual(ids({ state: [] }), ['a', 'b', 'c', 'd'], 'no choice passes every item');
  assert.deepEqual(ids({ state: ['in_progress', 'in_review'] }), ['a', 'b']);
  assert.deepEqual(ids({ label: ['ui', 'db'] }), ['a', 'b', 'c']);
  assert.deepEqual(ids({ assignee: ['alpha', 'beta'] }), ['a', 'b', 'c']);
  assert.deepEqual(ids({ lane: ['assigned:beta', 'unassigned'] }), ['b', 'd']);
  assert.deepEqual(ids({ state: ['blocked', 'in_review'], label: ['db'], assignee: ['alpha'] }), ['c'], 'filters combine');
  assert.deepEqual(ids({ state: ['todo'], label: ['ui'] }), [], 'an item must pass every filter with a choice');
  assert.deepEqual(W.lanes([], items, ['assigned:beta', 'assigned:missing']).map((g) => g.name), ['beta', 'missing'],
    'only the chosen lanes show, a missing one empty');
});

test('a saved single value reads as a one-value array, and a malformed one as no choice', () => {
  let saved = JSON.stringify({ state: 'blocked', label: 'ui', assignee: 'alpha', lane: 'assigned:alpha', mode: 'list' });
  const storage = { getItem: () => saved, setItem: (k, v) => { saved = v; } };
  const p = W.loadPrefs(storage);
  assert.deepEqual([p.state, p.label, p.assignee, p.lane], [['blocked'], ['ui'], ['alpha'], ['assigned:alpha']]);
  assert.equal(p.mode, 'list');
  saved = JSON.stringify({ state: '', label: 3, assignee: [1, '', 'beta', 'beta'], lane: { a: 1 } });
  const q = W.loadPrefs(storage);
  assert.deepEqual([q.state, q.label, q.assignee, q.lane], [[], [], ['beta'], []]);
  saved = 'null';
  assert.deepEqual(W.loadPrefs(storage).state, []);
  W.savePrefs(storage, Object.assign(W.loadPrefs(storage), { state: ['todo', 'canceled'] }));
  assert.deepEqual(JSON.parse(saved).state, ['todo', 'canceled']);
  assert.deepEqual(W.loadPrefs(storage).state, ['todo', 'canceled']);
});

test('the radar\'s filter count counts the filters with a choice, not the values', () => {
  const f = W.loadPrefs(null);
  assert.equal(W.filterCount(f), 0);
  assert.equal(W.filterCount(Object.assign({}, f, { state: ['todo', 'blocked', 'done'] })), 1);
  assert.equal(W.filterCount(Object.assign({}, f, { state: ['todo'], lane: ['a', 'b'], label: ['x'], assignee: ['y'], text: ' z ', session: 'has', ready: true })), 7);
  // Showing the archived items is the archive line's, not a filter: it does not count.
  assert.equal(W.filterCount(Object.assign({}, f, { older: true })), 0);
  assert.equal(W.filterCount(Object.assign({}, f, { text: '   ', state: [] })), 0);
});


test('GitHub Settings keeps API configuration and only writes changes', function () {
  const project = { tracker_kind: 'github', tracker_ref: 'example/repo', tracker_config: { project: 'orgs/example/projects/1', token_file: '/home/user/.config/atcd/trackers/github.toml' } };
  const form = { kind: 'github', ref: 'example/repo', apiConfig: project.tracker_config, stateMap: {}, machine: '' };
  assert.deepEqual(W.trackerPatch(project, form), {});
  assert.deepEqual(W.trackerPatch(project, Object.assign({}, form, { stateMap: { waiting: 'blocked' } })), { tracker_config: Object.assign({}, project.tracker_config, { state_map: { waiting: 'blocked' } }) });
  assert.deepEqual(W.trackerPatch({ tracker_kind: 'none' }, form), { tracker_kind: 'github', tracker_ref: 'example/repo', tracker_config: project.tracker_config });
  assert.match(W.errorHelp('scope_missing', 'alpha'), /read:project/);
});

test('Linear settings preserve the machine-local key path and optional project', () => {
  const config = { token_file: '/srv/credentials/linear.toml', project: '00000000-0000-4000-8000-000000000001' };
  const project = { tracker_kind: 'linear', tracker_ref: 'ENG', tracker_config: config };
  const form = { kind: 'linear', ref: 'ENG', apiConfig: config };
  assert.deepEqual(W.trackerPatch(project, form), {});
  assert.deepEqual(W.trackerPatch({ tracker_kind: 'none' }, form), { tracker_kind: 'linear', tracker_ref: 'ENG', tracker_config: config });
  assert.deepEqual(W.trackerPatch(project, Object.assign({}, form, { apiConfig: { token_file: config.token_file } })), { tracker_config: { token_file: config.token_file } });
});


test('omission notices distinguish exact and lower-bound counts without guessing item states', () => {
  assert.equal(W.omissionNotice({ dropped: 1, tracker: { kind: 'github' } }), '1 item is not shown or not scanned. Causes: the reader limit of 500 items, a size limit, an item the reader refused, or an item that is not valid.');
  assert.equal(W.omissionNotice({ dropped: 2, dropped_lower_bound: true, tracker: { kind: 'jira' } }), 'At least 2 items are not shown or not scanned. Causes: the reader limit of 500 items, a size limit, an item the reader refused, or an item that is not valid.');
  for (const kind of ['linear', 'youtrack']) {
    assert.equal(W.omissionNotice({ dropped: 1, dropped_lower_bound: true, tracker: { kind } }), 'At least 1 item is not shown or not scanned. Causes: the reader limit of 500 items, a size limit, an item the reader refused, or an item that is not valid.');
  }
  assert.equal(W.omissionNotice({ dropped: 3, tracker: { kind: 'files' } }), '3 items are not shown or not scanned. Causes: the reader limit of 2,000 items, a size limit, an item the reader refused, or an item that is not valid.');
  assert.equal(W.omissionNotice({ dropped: 1 }), '1 item is not shown or not scanned. Causes: a size limit, an item the reader refused, or an item that is not valid.');
  assert.equal(W.omissionNotice({ dropped: 0 }), '');
});

test('GitLab Settings keeps self-managed API and board configuration', function () {
  const project = { tracker_kind: 'gitlab', tracker_ref: 'example/group/repo', tracker_config: { url: 'https://gitlab.example.com/api/v4', board: '1', token_file: '/home/user/.config/atcd/trackers/gitlab.toml', state_map: { review: 'in_review' } } };
  const form = { kind: 'gitlab', ref: project.tracker_ref, apiConfig: { url: project.tracker_config.url, board: '1', token_file: project.tracker_config.token_file }, stateMap: { review: 'in_review' }, machine: '' };
  assert.deepEqual(W.trackerPatch(project, form), {});
  assert.deepEqual(W.trackerPatch({ tracker_kind: 'none' }, form), { tracker_kind: 'gitlab', tracker_ref: project.tracker_ref, tracker_config: project.tracker_config });
  assert.deepEqual(W.trackerPatch(project, { kind: 'files', ref: 'odd/tasks/*.md' }), { tracker_kind: 'files', tracker_ref: 'odd/tasks/*.md', tracker_config: {} });
});


test('GitLab connection help names its credential and read scope', function () {
  assert.match(W.errorHelp('credential_missing', 'alpha', 'gitlab'), /GitLab credential file.*read_api.*alpha/);
  assert.match(W.errorHelp('scope_missing', 'alpha', 'gitlab'), /GitLab project access and read_api/);
  assert.doesNotMatch(W.errorHelp('credential_missing', 'alpha', 'gitlab'), /Log gh/);
});

test('Linear lanes and radar sectors group by project, not by assignee', () => {
  const items = [item('ENG-1', {project_id:'alpha',project_name:'Alpha service',assignee:'worker-one'}),item('OPS-1',{project_id:'alpha',project_name:'Alpha service',assignee:'worker-two'}),item('ENG-2',{project_id:'beta',project_name:'Beta service',assignee:'worker-one'})];
  const lanes = W.lanes(items, items);
  assert.deepEqual(lanes.map(g=>g.name), ['Alpha service', 'Beta service']);
  assert.deepEqual(lanes[0].items.map(it=>it.id), ['ENG-1','OPS-1']);
  const radar = W.radarGroups(items);
  assert.deepEqual(radar.sectors.map(g=>[g.name,g.count]), [['Alpha service',2],['Beta service',1]]);
  assert.equal(radar.keyOf(items[0]), radar.keyOf(items[1]));
  assert.notEqual(radar.keyOf(items[0]), radar.keyOf(items[2]));
});

test('My projects settings omit a team and preserve narrowing options', () => {
  const config = {scope:'mine', projects:['00000000-0000-4000-8000-000000000001'],assigned_to_me:true,token_file:'/srv/key.toml'};
  const form = {kind:'linear',ref:'',apiConfig:config};
  assert.deepEqual(W.trackerPatch({tracker_kind:'none'},form),{tracker_kind:'linear',tracker_ref:'',tracker_config:config});
  assert.deepEqual(W.trackerPatch({tracker_kind:'linear',tracker_config:config},form),{});
});

test('project radar caps sectors', () => {
  const items = Array.from({length: 20}, (_, i) => ({project_id: String(i), project_name: 'Project '+i}));
  const groups = W.radarGroups(items);
  assert.equal(groups.sectors.length, 8);
  assert.equal(groups.sectors[7].count, 13);
});

test('an item needs the owner first, then it is blocked or in review', () => {
  const got = (it) => { const a = W.workAttention(it); return a && [a.reason, a.rank, a.tone]; };
  assert.deepStrictEqual(got(item('K1', { kind: 'owner', state: 'todo' })), ['Waiting on you', 0, 'warn']);
  assert.strictEqual(got(item('K1', { kind: 'owner', state: 'done' })), null);
  assert.deepStrictEqual(got(item('A1', { state: 'in_progress', waits_on_owner: ['K1'] })), ['Waiting on you', 1, 'warn']);
  assert.strictEqual(got(item('A1', { state: 'done', waits_on_owner: ['K1'] })), null);
  assert.deepStrictEqual(got(item('A2', { state: 'blocked' })), ['Blocked', 2, 'warn']);
  assert.deepStrictEqual(got(item('A3', { state: 'in_review' })), ['In review', 3, 'info']);
  assert.strictEqual(got(item('A4', { state: 'todo' })), null);
});

test('Hide done is the state filter without done: one choice, never out of step', () => {
  const f = W.loadPrefs(null);
  const all = W.STATES.map((s) => s[0]);
  assert.equal(W.hidesDone(f), false, 'no choice shows done');
  const hidden = W.hideDoneStates(f, true);
  assert.deepEqual(hidden, all.filter((s) => s !== 'done' && s !== 'canceled'), 'checked with no choice: every open state, canceled left out');
  assert.ok(!W.columns([], { ...f, state: hidden }, NOW).some((c) => c.state === 'canceled'), 'Canceled stays hidden under Hide done');
  assert.deepEqual(W.hideDoneStates({ state: ['todo', 'canceled', 'done'] }, true), ['todo', 'canceled'], 'a ticked Canceled stays');
  assert.deepEqual(W.hideDoneStates({ state: all.filter((s) => s !== 'done') }, false), all, 'with Canceled ticked, clearing keeps the explicit choice');
  assert.equal(W.hidesDone({ state: hidden }), true);
  assert.deepEqual(W.hideDoneStates({ state: hidden }, false), [], 'cleared again: every state is no choice');
  assert.deepEqual(W.hideDoneStates({ state: ['blocked', 'done'] }, true), ['blocked']);
  assert.deepEqual(W.hideDoneStates({ state: ['done'] }, true), hidden, 'Done alone, then Hide done: every open state, never no choice');
  assert.equal(W.hidesDone({ state: W.hideDoneStates({ state: ['done'] }, true) }), true, 'and Hide done stays checked');
  assert.deepEqual(W.hideDoneStates({ state: ['blocked'] }, false), ['blocked', 'done']);
  assert.equal(W.hidesDone({ state: ['blocked', 'done'] }), false, 'ticking Done in the checklist clears Hide done');
  assert.equal(W.hidesDone({ state: ['blocked'] }), true, 'a choice without done hides done');
  const items = [item('a', { state: 'done', closed_at: NOW - DAY }), item('b', { state: 'todo' }), item('c', { state: 'canceled' })];
  assert.deepEqual(W.filterItems(items, { ...f, state: hidden }, NOW).map((x) => x.id), ['b']);
  assert.equal(W.filterCount({ ...f, state: hidden }), 1, 'Hide done is the state filter, counted once');
});

test('with streams, lanes and radar sectors go by stream in the owner’s order, and the stream filter applies', () => {
  const streams = [{ slug: 'web', name: 'Web' }, { slug: 'billing', name: 'Billing' }, { slug: 'empty', name: 'Empty' }];
  const items = [
    item('a', { stream: 'billing', project_id: 'p1', project_name: 'Billing', state: 'in_progress' }),
    item('b', { stream: 'web' }),
    item('c', { project_id: 'p2', project_name: 'Search' }),
    item('d', { assignee: 'alpha' }),
  ];
  const groups = W.lanes(items, items, [], streams);
  assert.deepEqual(groups.map((g) => g.name), ['Web', 'Billing', 'Empty', 'Search', 'No stream']);
  assert.deepEqual(groups.map((g) => g.items.length), [1, 1, 0, 1, 1]);
  assert.equal(groups[1].counts.in_progress, 1);
  assert.deepEqual(groups[3].proposal, { id: 'p2', name: 'Search' });
  assert.equal(W.laneKey(items[3], streams), 'stream:~none');
  assert.equal(W.laneKey(items[3]), 'assigned:alpha', 'without streams the lanes stay by assignee');

  const f = W.loadPrefs(null);
  assert.equal(W.groupStreams({ streams }, f), streams, 'stream is the default grouping when the project has streams');
  assert.equal(W.groupStreams({ streams }, { ...f, group: 'assignee' }), null);
  assert.equal(W.groupStreams({ streams: [] }, f), null);
  assert.equal(W.sectorStreams({ streams }, { ...f, sectors: 'labels' }), null);

  const shown = W.filterItems(items, { ...f, stream: ['billing', W.NO_STREAM] }, NOW).map((x) => x.id).sort();
  assert.deepEqual(shown, ['a', 'c', 'd']);
  assert.deepEqual(W.filterItems(items, { ...f, lane: ['stream:web'], _streams: streams }, NOW).map((x) => x.id), ['b']);

  const sectors = W.radarGroups(items, streams);
  assert.deepEqual(sectors.sectors.map((s) => s.name + ' · ' + s.count), ['Web · 1', 'Billing · 1', 'No stream · 2']);
  assert.equal(sectors.keyOf(items[2]), 'stream:~none');
});

test('the page’s own state is never saved with the preferences', () => {
  const saved = {};
  const storage = { getItem: (k) => saved[k] || null, setItem: (k, v) => { saved[k] = v; } };
  W.savePrefs(storage, { ...W.loadPrefs(null), group: 'assignee', _streams: [{ slug: 'x' }] });
  const back = JSON.parse(saved[W.PREFS_KEY]);
  assert.equal(back.group, 'assignee');
  assert.ok(!('_streams' in back));
  assert.equal(W.loadPrefs(storage).group, 'assignee');
});

test('a project\'s archive limits default to 7 days and 20 items', () => {
  assert.deepEqual(W.archiveLimits(null), { days: 7, max: 20 });
  assert.deepEqual(W.archiveLimits({}), { days: 7, max: 20 });
  assert.deepEqual(W.archiveLimits({ done_keep_days: 0, done_max_items: 5 }), { days: 0, max: 5 });
  assert.deepEqual(W.archiveLimits({ done_keep_days: -1, done_max_items: '5' }), { days: 7, max: 20 });
  assert.deepEqual(W.archiveLimits({ done_keep_days: 1.5, done_max_items: 0 }), { days: 7, max: 0 });
});

test('the age rule: N days from the close or last change, unknown age kept, 0 archives every done item', () => {
  const items = [
    item('edge', { state: 'done', closed_at: NOW - 3 * DAY }), item('past', { state: 'done', closed_at: NOW - 3 * DAY - 1 }),
    item('changed', { state: 'done', updated_at: NOW - 4 * DAY }), item('ageless', { state: 'done' }),
    item('open', { state: 'todo', updated_at: NOW - 400 * DAY }),
  ];
  const f = W.loadPrefs(null);
  const ids = (limits, over) => W.filterItems(items, { ...f, ...over }, NOW, limits).map((x) => x.id);
  assert.deepEqual(ids({ days: 3, max: 20 }), ['edge', 'ageless', 'open']);
  assert.deepEqual(ids({ days: 0, max: 20 }), ['open'], '0 days archives every done item, of unknown age too');
  assert.deepEqual(ids({ days: 0, max: 20 }, { older: true }), ['edge', 'past', 'changed', 'ageless', 'open'], 'Show reveals them');
  assert.deepEqual(W.archivedCounts(items, f, NOW, { days: 3, max: 20 }), { total: 2, lanes: { unassigned: 2 } });
  // Nothing is changed: the archive is a filter.
  assert.equal(items[1].state, 'done');
});

test('the cap keeps the newest M done items per lane, ties by ID, unknown age oldest; in total on the radar', () => {
  const lane = (who, n, at) => Array.from({ length: n }, (_, i) => item(who + '-' + (i + 1), { state: 'done', assignee: who, closed_at: at - i * 1000 }));
  const items = [...lane('alpha', 4, NOW - 1000), ...lane('beta', 3, NOW - 500),
    item('beta-tie-2', { state: 'done', assignee: 'beta', closed_at: NOW - 500 }), item('beta-tie-10', { state: 'done', assignee: 'beta', closed_at: NOW - 500 }),
    item('beta-ageless', { state: 'done', assignee: 'beta' }), item('beta-open', { state: 'in_progress', assignee: 'beta' })];
  const f = W.loadPrefs(null);
  const limits = { days: 7, max: 2 };
  const done = (list) => list.filter((x) => x.state === 'done').map((x) => x.id).sort();
  // Per lane: alpha keeps its two newest; beta's three at NOW-500 tie and keep the two first by ID, numeric order.
  assert.deepEqual(done(W.filterItems(items, f, NOW, limits)), ['alpha-1', 'alpha-2', 'beta-1', 'beta-tie-2']);
  assert.deepEqual(W.archivedCounts(items, f, NOW, limits), { total: 6, lanes: { 'assigned:alpha': 2, 'assigned:beta': 4 } });
  // In total on the radar: the two newest of all, both beta's.
  assert.deepEqual(done(W.radarShown(items, f, NOW, limits)), ['beta-1', 'beta-tie-2']);
  assert.equal(W.archivedCounts(items, f, NOW, limits, false).total, 8);
  // The item of unknown age is never archived by age, but it is the oldest for the cap.
  assert.ok(done(W.filterItems(items, f, NOW, { days: 7, max: 6 })).includes('beta-ageless'));
  assert.ok(!done(W.filterItems(items, f, NOW, { days: 7, max: 5 })).includes('beta-ageless'));
  // 0 items archives every done item; open items are never archived.
  assert.deepEqual(W.filterItems(items, f, NOW, { days: 7, max: 0 }).map((x) => x.id), ['beta-open']);
  // The columns order done newest first, ties by ID.
  const col = W.columns(W.filterItems(items, { ...f, lane: ['assigned:beta'] }, NOW, { days: 7, max: 20 }), f).find((c) => c.state === 'done');
  assert.deepEqual(col.items.map((x) => x.id), ['beta-1', 'beta-tie-2', 'beta-tie-10', 'beta-2', 'beta-3', 'beta-ageless']);
});

test('the archive is worked out before the filters: a filter neither brings an item back nor archives another', () => {
  const items = Array.from({ length: 5 }, (_, i) => item('d' + i, { state: 'done', closed_at: NOW - i * 1000, labels: [i % 2 ? 'odd' : 'even'] }));
  const f = W.loadPrefs(null);
  const limits = { days: 7, max: 2 };
  // The two newest are d0 (even) and d1 (odd); filtering on "even" does not let d2 and d4 in.
  assert.deepEqual(W.filterItems(items, { ...f, label: ['even'] }, NOW, limits).map((x) => x.id), ['d0']);
  // The count is what the line would reveal under the filters.
  assert.equal(W.archivedCounts(items, { ...f, label: ['even'] }, NOW, limits).total, 2);
  // Hide done hides done items, archived or not, and leaves nothing to reveal.
  const hidden = { ...f, state: W.hideDoneStates(f, true) };
  assert.deepEqual(W.filterItems(items, hidden, NOW, limits), []);
  assert.deepEqual(W.filterItems(items, { ...hidden, older: true }, NOW, limits), []);
  assert.equal(W.archivedCounts(items, hidden, NOW, limits).total, 0);
});
