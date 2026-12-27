'use strict';
const test = require('node:test');
const assert = require('node:assert');
const R = require('./radar.js');

const MIN = 60 * 1000;
const NOW = 1_800_000_000_000;

test('fitted labels reuse measurements across frames and preserve ellipsis bounds', () => {
  let calls = 0;
  const ctx = { font: 'mono', measureText(text) { calls++; return { width: text.length }; } };
  const fitted = R.fitLabel(ctx, 'abcdef', 4);
  assert.strictEqual(fitted.text, 'abc…');
  assert.strictEqual(fitted.width, 4);
  const measured = calls;
  for (let frame = 0; frame < 5; frame++) assert.strictEqual(R.fitLabel(ctx, 'abcdef', 4, fitted), fitted);
  assert.strictEqual(calls, measured, 'unchanged animation frames must not measure the label again');
});

test('fitted labels invalidate measurements when width, font, or source text changes', () => {
  const ctx = { font: 'mono', measureText(text) { return { width: text.length * (this.font === 'wide' ? 2 : 1) }; } };
  const narrow = R.fitLabel(ctx, 'abcdef', 4);
  const wider = R.fitLabel(ctx, 'abcdef', 10, narrow);
  assert.strictEqual(wider.text, 'abcdef');
  assert.strictEqual(wider.width, 6);
  ctx.font = 'wide';
  const font = R.fitLabel(ctx, 'abcdef', 10, wider);
  assert.strictEqual(font.text, 'abcd…');
  assert.strictEqual(font.width, 10);
  const renamed = R.fitLabel(ctx, 'xy', 10, font);
  assert.strictEqual(renamed.text, 'xy');
  assert.strictEqual(renamed.width, 4);
});

test('empty fitted labels require no canvas measurement', () => {
  const ctx = { font: 'mono', measureText() { assert.fail('an empty label needs no measurement'); } };
  const fitted = R.fitLabel(ctx, '', 10);
  assert.strictEqual(fitted.text, '');
  assert.strictEqual(fitted.width, 0);
});

function session(extra) {
  return Object.assign({ lane_id: '01JTESTLANE0000000000000001', machine_id: 'm1', machine_name: 'alpha', state: 'working', started_at: NOW - 10 * MIN, state_at: NOW - MIN }, extra || {});
}

test('steps place a session at the share of its steps left, whatever its state', () => {
  assert.strictEqual(R.sessionRadius(session({ work_done: 0, work_total: 4 }), NOW), R.RING.outer);
  assert.strictEqual(R.sessionRadius(session({ work_done: 1, work_total: 4 }), NOW), R.RING.outer * 0.75);
  assert.strictEqual(R.sessionRadius(session({ work_done: 3, work_total: 4, state: 'waiting_for_input' }), NOW), R.RING.outer * 0.25);
  assert.strictEqual(R.sessionRadius(session({ work_done: 2, work_total: 4, state: 'idle' }), NOW), R.RING.outer * 0.5);
  assert.ok(R.sessionRadius(session({ work_done: 3, work_total: 4 }), NOW) < R.sessionRadius(session({ work_done: 1, work_total: 4 }), NOW), 'more done is closer');
});

test('a session reaches the centre when its steps are all done, it says done, or it ended', () => {
  assert.strictEqual(R.sessionRadius(session({ work_done: 5, work_total: 5 }), NOW), 0);
  assert.strictEqual(R.sessionRadius(session({ work_state: 'done' }), NOW), 0);
  assert.strictEqual(R.sessionRadius(session({ state: 'ended' }), NOW), 0);
  assert.strictEqual(R.finished(session({ work_done: 5, work_total: 5 })), true);
  assert.strictEqual(R.sessionTone(session({ work_done: 5, work_total: 5 })), 'done');
  assert.strictEqual(R.sessionTone(session({ state: 'ended', work_done: 5, work_total: 5 })), 'ended');
});

test('without steps the state places a session: starting at the edge, idle mid-way, in review near the centre', () => {
  assert.strictEqual(R.sessionRadius(session({ state: 'starting' }), NOW), R.RING.edge);
  assert.strictEqual(R.sessionRadius(session({ state: 'pending' }), NOW), R.RING.edge);
  assert.strictEqual(R.sessionRadius(session({ state: 'idle' }), NOW), R.RING.idle);
  assert.strictEqual(R.sessionRadius(session({ work_state: 'in_review' }), NOW), R.RING.review);
  assert.ok(R.RING.edge > R.RING.outer && R.RING.idle > R.RING.inner && R.RING.review < R.RING.inner);
});

test('a working session drifts in with time and never passes the cap before the inner ring', () => {
  const start = session({ started_at: NOW });
  assert.strictEqual(R.sessionRadius(start, NOW), R.RING.outer, 'it starts on the outer ring');
  const half = R.sessionRadius(start, NOW + R.DRIFT_HALF_MS);
  assert.ok(Math.abs(half - (R.RING.outer + R.RING.cap) / 2) < 1e-9, 'halfway after the half time');
  let last = R.RING.outer;
  for (let h = 1; h <= 48; h++) {
    const r = R.sessionRadius(start, NOW + h * 60 * MIN);
    assert.ok(r < last && r > R.RING.cap && R.RING.cap > R.RING.inner, `hour ${h}: ${r}`);
    last = r;
  }
  assert.strictEqual(R.sessionDrifts(start), true);
  assert.strictEqual(R.sessionDrifts(session({ work_done: 1, work_total: 3 })), false, 'steps hold it');
  assert.strictEqual(R.sessionDrifts(session({ state: 'idle' })), false);
});

test('waiting for input and blocked hold a session where it stopped, in amber', () => {
  const started = NOW - 60 * MIN;
  const waiting = session({ state: 'waiting_for_input', started_at: started, state_at: NOW - 30 * MIN });
  const expected = R.band(30 * MIN);
  assert.strictEqual(R.sessionRadius(waiting, NOW), expected);
  assert.strictEqual(R.sessionRadius(waiting, NOW + 120 * MIN), expected, 'it does not drift while it waits');
  assert.strictEqual(R.sessionTone(waiting), 'warn');
  const blocked = session({ work_state: 'blocked', started_at: started, work_at: NOW - 15 * MIN });
  assert.strictEqual(R.sessionRadius(blocked, NOW + 60 * MIN), R.band(45 * MIN));
  assert.strictEqual(R.sessionTone(blocked), 'warn');
  assert.strictEqual(R.sessionDrifts(blocked), false);
});

test('the tone: trouble first, then waiting, working, starting and idle', () => {
  assert.strictEqual(R.sessionTone(session({ unreachable: true, state: 'waiting_for_input' })), 'bad');
  assert.strictEqual(R.sessionTone(session({ stalled: true })), 'bad');
  assert.strictEqual(R.sessionTone(session()), 'ok');
  assert.strictEqual(R.sessionTone(session({ state: 'starting' })), 'info');
  assert.strictEqual(R.sessionTone(session({ state: 'idle' })), 'idle');
});

test('steps that make no sense are no steps', () => {
  assert.strictEqual(R.steps(session({ work_done: 1 })), null);
  assert.strictEqual(R.steps(session({ work_done: 1, work_total: 0 })), null);
  assert.strictEqual(R.steps(session({ work_done: null, work_total: null })), null);
  assert.deepStrictEqual(R.steps(session({ work_done: 9, work_total: 4 })), { done: 4, total: 4 });
});

test('each machine owns a sector, in name order, and a blip keeps its angle inside it', () => {
  const machines = [{ id: 'b', name: 'beta' }, { id: 'a', name: 'alpha' }, { id: 'r', name: 'retired', status: 'revoked' }];
  const secs = R.machineSectors(machines, [{ machine_id: 'a' }, { machine_id: 'a' }, { machine_id: 'g', machine_name: 'gamma' }]);
  assert.deepStrictEqual(secs.map((s) => [s.key, s.name, s.count]), [['a', 'alpha', 2], ['b', 'beta', 0], ['g', 'gamma', 1]]);
  const sectors = R.sectors(secs.map((s) => s.key));
  assert.strictEqual(sectors.length, 3);
  assert.ok(Math.abs(sectors[0].start + Math.PI / 2) < 1e-12, 'the first sector starts at the top');
  for (const sec of sectors) {
    for (let i = 0; i < 200; i++) {
      const id = '01JLANE' + i;
      const a = R.angleIn(sec, id);
      assert.ok(a > sec.start && a < sec.start + sec.width, `${id} inside ${sec.key}`);
      assert.strictEqual(R.angleIn(sec, id), a, 'the same ID, the same angle');
    }
  }
  const spread = new Set(Array.from({ length: 50 }, (_, i) => R.angleIn(sectors[0], 'lane-' + i).toFixed(3)));
  assert.ok(spread.size > 40, 'blips spread across the sector');
});

test('angles do not move when other sessions come and go, nor between refreshes', () => {
  const sec = R.sectors(['a', 'b'])[0];
  const before = R.angleIn(sec, '01JSTABLE');
  R.angleIn(sec, '01JOTHER');
  assert.strictEqual(R.angleIn(sec, '01JSTABLE'), before);
  assert.strictEqual(R.hash32('abc'), R.hash32('abc'));
  assert.notStrictEqual(R.hash32('abc'), R.hash32('abd'));
});

test('work items: backlog outside, then to do, in progress, in review, and done at the centre', () => {
  const r = (state, progress) => R.itemRadius({ state, progress });
  assert.ok(r('backlog') > r('todo') && r('todo') > r('in_progress') && r('in_progress') > r('in_review') && r('in_review') > r('done'));
  assert.strictEqual(r('unknown'), r('backlog'));
  assert.strictEqual(r('done'), 0);
  assert.strictEqual(r('blocked'), r('in_progress'));
  assert.ok(r('in_progress', { done: 3, total: 4 }) < r('in_progress', { done: 1, total: 4 }), 'a fuller checklist is closer');
  assert.ok(r('in_progress', { done: 4, total: 4 }) >= R.RING.cap, 'never past the cap while in progress');
  assert.strictEqual(R.itemTone({ state: 'blocked' }), 'warn');
  assert.strictEqual(R.itemTone({ state: 'done' }), 'done');
});


test('display preferences default to a collapsed fullscreen toolbar and respect reduced motion', () => {
  assert.deepStrictEqual(R.displayPrefs(null, false), {
    normal: false, full: false, sweep: true, titles: true, details: true, sectors: true, legend: false, panel: false, items: false, radio: true, teams: false,
  });
  assert.strictEqual(R.displayPrefs(null, true).sweep, false);
  assert.strictEqual(R.displayPrefs({ full: true, sweep: true }, true).sweep, true);
});

test('display preferences restore only booleans without changing other page preferences', () => {
  const saved = { full: true, titles: false, details: 'false', sweep: 0, owner: 'closed' };
  const prefs = R.displayPrefs(saved, false);
  assert.strictEqual(prefs.full, true);
  assert.strictEqual(prefs.titles, false);
  assert.strictEqual(prefs.details, true);
  assert.strictEqual(prefs.sweep, true);
  assert.strictEqual(saved.owner, 'closed');
  assert.strictEqual(prefs.owner, undefined);
});


test('panel groups follow the requested state order while preserving radar order within each state', () => {
  const blips = [{ id: 'b1', state: 'blocked' }, { id: 'r1', state: 'in_review' }, { id: 'b2', state: 'blocked' }];
  const groups = R.groupBlips(blips, [['in_review', 'In review'], ['in_progress', 'In progress'], ['blocked', 'Blocked']]);
  assert.deepStrictEqual(groups.map(g => [g.name, g.blips.map(b => b.id)]), [['In review', ['r1']], ['Blocked', ['b1', 'b2']]]);
  assert.deepStrictEqual(blips.map(b => b.id), ['b1', 'r1', 'b2']);
});

test('hovering an Items row selects it for a mouse only, and not within the row or while a blip is pinned', () => {
  const row = { contains: (n) => n === 'inside' };
  const over = (extra) => Object.assign({ type: 'pointerover', pointerType: 'mouse', relatedTarget: 'outside' }, extra);
  assert.strictEqual(R.hoverSkips(over(), row, ''), false);
  assert.strictEqual(R.hoverSkips(over({ pointerType: 'touch' }), row, ''), true);
  assert.strictEqual(R.hoverSkips(over({ pointerType: 'pen' }), row, ''), true);
  assert.strictEqual(R.hoverSkips(over({ pointerType: '' }), row, ''), true);
  assert.strictEqual(R.hoverSkips(over(), row, 'lane-1'), true);
  assert.strictEqual(R.hoverSkips(over({ relatedTarget: 'inside' }), row, ''), true);
  // A click or a focus is never skipped here, whatever the pointer.
  assert.strictEqual(R.hoverSkips({ type: 'click', pointerType: 'touch' }, row, 'lane-1'), false);
  assert.strictEqual(R.hoverSkips({ type: 'focusin' }, row, 'lane-1'), false);
});

test('panel grouping retains unknown states, handles an empty radar, and restores disclosure memory', () => {
  assert.deepStrictEqual(R.groupBlips([], []), []);
  const groups = R.groupBlips([{ id: 'a' }, { id: 'b', state: 'custom_state' }], [['working', 'Working']]);
  assert.deepStrictEqual(groups.map(g => g.name), ['Unknown', 'custom state']);
  assert.strictEqual(R.displayPrefs({ items: true }, false).items, true);
  assert.strictEqual(R.displayPrefs({ items: 'true' }, false).items, false);
});


test('radio uses only fresh event metadata and maps owner/system endpoints to the tower', () => {
  const event = {type:'message.changed',data:{id:'message-1',from_kind:'session',from_id:'a',to_lane_id:'b',created_at:NOW,body:'ignored'}};
  assert.deepStrictEqual(R.radioTransmission(event,NOW),{id:'message-1',from:'a',to:'b',at:NOW});
  assert.strictEqual(R.radioTransmission(event,NOW+4001),null);
  assert.strictEqual(R.radioTransmission({...event,type:'session.changed'},NOW),null);
  assert.deepStrictEqual(R.radioTransmission({...event,data:{...event.data,from_kind:'owner',to_lane_id:null}},NOW),{id:'message-1',from:'',to:'',at:NOW});
});

test('teams show all relationships or only the selected endpoint, with filtered endpoints omitted', () => {
  const blips=[{id:'a',team:[]},{id:'b',team:['a']},{id:'c',team:['b','missing','c']}];
  assert.deepStrictEqual(R.teamLinks(blips,'',false),[]);
  assert.deepStrictEqual(R.teamLinks(blips,'a',false),[{from:'b',to:'a'}]);
  assert.strictEqual(R.teamLinks(blips,'b',false).length,2);
  assert.strictEqual(R.teamLinks(blips,'',true).length,2);
});

test('runways use unfiltered worker counts, capacity, memory, policy and reachability', () => {
  const machine={name:'alpha',live_workers:1,effective_worker_cap:3,reachable:true,allow_workers:true,capacity_available:true,
    report:{machine:{memory_available_bytes:8,memory_pressure:'normal'}}};
  assert.strictEqual(R.machineRunway(machine,4).fill,1/3);
  assert.strictEqual(R.machineRunway(machine,4).blocked,false);
  for(const change of [{live_workers:3},{effective_worker_cap:0},{reachable:false},{allow_workers:false},{capacity_available:false},
    {report:{machine:{memory_available_bytes:2,memory_pressure:'warn'}}}]) {
    assert.strictEqual(R.machineRunway({...machine,...change},4).blocked,true);
  }
  assert.match(R.machineRunway({...machine,reachable:false},4).description,/1\/3 workers.*unreachable/);
});

test('context fills clockwise from zero through full and warns at exactly eighty percent', () => {
  assert.deepStrictEqual(R.contextFill({context_pct:0}),{fraction:0,pct:0,hot:false});
  assert.strictEqual(R.contextFill({context_pct:79.9}).hot,false);
  assert.deepStrictEqual(R.contextFill({context_pct:80}),{fraction:0.8,pct:80,hot:true});
  assert.strictEqual(R.contextFill({context_pct:150}).fraction,1);
  assert.strictEqual(R.contextFill({context_pct:-5}).fraction,0);
  for(const context_pct of [null,undefined,NaN,Infinity,'80']) assert.strictEqual(R.contextFill({context_pct}),null);
});

test('radar quick actions follow live pane, idle, reachability and clear capability', () => {
  const idle={state:'idle',tmux_target:'atc-alpha:@1.%1'};
  assert.deepStrictEqual(R.sessionActions(idle,true),{message:true,terminal:true,clear:true});
  assert.strictEqual(R.sessionActions(idle,false).clear,false);
  for(const over of [{state:'working'},{state:'waiting_for_input'},{state:'starting'},{unreachable:true},{tmux_target:null}]) {
    assert.strictEqual(R.sessionActions({...idle,...over},true).clear,false);
  }
  assert.deepStrictEqual(R.sessionActions({...idle,state:'ended'},true),{message:false,terminal:false,clear:false});
});

test('project sectors count filtered sessions in name order and include unassigned sessions', () => {
  const projects = [{id:'p2',slug:'beta'}, {id:'p1',slug:'alpha'}, {id:'empty',slug:'empty'}];
  const sessions = [{project_id:'p2'}, {project_id:'p1'}, {project_id:'p2'}, {project_id:null}];
  const groups = R.projectSectors(projects,sessions);
  assert.deepStrictEqual(groups, [
    {key:'p1',name:'alpha',count:1}, {key:'p2',name:'beta',count:2}, {key:'no-project',name:'No project',count:1},
  ]);
  assert.deepStrictEqual(R.projectSectors(projects,[]),[]);
  assert.deepStrictEqual(R.projectSectors([], [{project_id:'unknown'}]),[{key:'unknown',name:'unknown',count:1}]);
  const sectors = R.sectors(groups.map(g=>g.key));
  assert.ok(sectors.every(s=>s.width===2*Math.PI/3));
  assert.strictEqual(R.angleIn(sectors[0],'lane'),R.angleIn(sectors[0],'lane'));
});

test('role markers distinguish coordinators, planners and reviewers without replacing provider shapes', () => {
  assert.deepStrictEqual(R.roleInfo('coordinator'), {role:'coordinator',label:'Coordinator',coordinator:true,marker:'double-ring'});
  assert.strictEqual(R.roleInfo('planner').marker,'P');
  assert.strictEqual(R.roleInfo('reviewer').marker,'R');
  assert.strictEqual(R.roleInfo('worker').marker,'');
  assert.strictEqual(R.roleInfo(null).role,'worker');
  assert.strictEqual(R.roleInfo('driven').role,'worker');
  assert.strictEqual(R.roleInfo('folder-manager').label,'Folder manager');
});

test('team line colour follows the source project, destination project or neutral fallback', () => {
  assert.strictEqual(R.teamColor({ring:'#2563eb'},{ring:'#a855f7'}),'#2563eb');
  assert.strictEqual(R.teamColor({}, {ring:'#a855f7'}),'#a855f7');
  assert.strictEqual(R.teamColor({},{}),'');
  assert.strictEqual(R.teamColor(null,null),'');
});

test('while a text field of the panel has the focus a shorter viewport leaves the height of the last layout', () => {
  const last = { width: 390, height: 700 };
  assert.strictEqual(R.layoutHeight(true, last, 390, 420), 700, 'the keyboard shrank the viewport: the layout stays');
  assert.strictEqual(R.layoutHeight(false, last, 390, 420), 420, 'with no field focused the layout follows the viewport');
  assert.strictEqual(R.layoutHeight(true, last, 844, 390), 390, 'a change of width lays out again');
  assert.strictEqual(R.layoutHeight(true, null, 390, 420), 420, 'with no layout yet there is nothing to keep');
  assert.strictEqual(R.layoutHeight(true, last, 390, 700), 700, 'a viewport as tall as the layout was laid out for is laid out');
  assert.strictEqual(R.layoutHeight(true, last, 390, 760), 760, 'the keyboard closed while the field kept the focus: the layout follows the taller viewport');
});

test('sector names offer their units in words first, then a fraction of workers, then the bare counts', () => {
  const runway = { workers: 2, cap: 6 };
  assert.deepStrictEqual(R.sectorNames('alpha', 3, runway), ['alpha · 3 sessions · 2 of 6 workers', 'alpha · 3 sessions · 2/6 workers', 'alpha · 3 · 2/6']);
  assert.deepStrictEqual(R.sectorNames('alpha', 1, { workers: 0, cap: 1 }), ['alpha · 1 session · 0 of 1 workers', 'alpha · 1 session · 0/1 workers', 'alpha · 1 · 0/1']);
  assert.deepStrictEqual(R.sectorNames('beta', 0, runway), ['beta · 2 of 6 workers', 'beta · 2/6 workers', 'beta · 2/6'], 'a machine with no session leaves out its count');
  assert.deepStrictEqual(R.sectorNames('example', 4, null), ['example · 4 sessions', 'example · 4'], 'a project has no runway, and equal forms are given once');
  assert.deepStrictEqual(R.sectorNames('beta', 0, null), ['beta']);
});

test('the sweep lights what it has just passed and never what is ahead of it', () => {
  const sweep = 1;
  assert.strictEqual(R.sweepLight(sweep, sweep), 1);
  assert.ok(Math.abs(R.sweepLight(sweep, sweep - R.SWEEP_TAIL / 2) - 0.5) < 1e-9);
  assert.strictEqual(R.sweepLight(sweep, sweep - R.SWEEP_TAIL), 0);
  assert.strictEqual(R.sweepLight(sweep, sweep + 0.01), 0, 'just ahead of the line is a whole turn behind it');
  assert.strictEqual(R.sweepLight(sweep + 2 * Math.PI, sweep), 1, 'the angle wraps');
  for (let a = -7; a < 7; a += 0.1) {
    const light = R.sweepLight(sweep, a);
    assert.ok(light >= 0 && light <= 1);
  }
});

test('the scope keeps its lines in a hierarchy, with the rim, the 30° ticks and runway tracks at 3:1 on Night', () => {
  const luminance = (c) => 0.2126 * channel(c[0]) + 0.7152 * channel(c[1]) + 0.0722 * channel(c[2]);
  function channel(v) { v /= 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); }
  const contrast = (a, b) => { const x = luminance(a), y = luminance(b); return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05); };
  // The screen is Night at the rim and a lighter blue at the centre; a line must hold on both.
  const screens = [[7, 11, 20], [15, 29, 49]];
  const on = (alpha) => Math.min(...screens.map((bg) => contrast(R.SCOPE_INK.map((v, i) => bg[i] + alpha * (v - bg[i])), bg)));
  const L = R.SCOPE_LINES;
  assert.ok(on(L.rim) >= 3, 'rim ' + on(L.rim));
  assert.ok(on(L.track) >= 3, 'track ' + on(L.track));
  assert.ok(on(L.ticks[0].alpha) >= 3, '30° ticks ' + on(L.ticks[0].alpha));
  assert.ok(on(L.idle) >= 2, 'idle ring ' + on(L.idle));
  assert.ok(on(L.dotted) >= 1.6, 'dotted rings ' + on(L.dotted));
  assert.ok(L.spoke < L.dotted && L.dotted < L.idle && L.idle < L.rim, 'spokes, dotted rings, the idle ring and the rim grow stronger');
  assert.deepStrictEqual(L.ticks.map((t) => t.every), [30, 10, 5]);
  for (let i = 1; i < L.ticks.length; i++) {
    const [a, b] = [L.ticks[i - 1], L.ticks[i]];
    assert.ok(a.width > b.width && a.length > b.length && a.alpha > b.alpha, 'ticks at ' + a.every + '° outweigh those at ' + b.every + '°');
  }
});
