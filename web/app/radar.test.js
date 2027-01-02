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
    normal: false, full: false, sweep: true, titles: true, details: true, sectors: true, legendClosed: false, panel: false, itemsClosed: false, radio: true, team: true, subagents: true, subagentsChosen: false,
  });
  assert.strictEqual(R.displayPrefs({ subagents: false, subagentsChosen: true }, false).subagents, false, 'Subagents off, pressed by the owner, is remembered over the default');
  assert.strictEqual(R.displayPrefs({ subagents: false, sweep: false }, false).subagents, true, 'a Subagents off stored with another control, never pressed, takes the default');
  assert.strictEqual(R.displayPrefs(null, true).sweep, false);
  assert.strictEqual(R.displayPrefs({ full: true, sweep: true }, true).sweep, true);
  assert.strictEqual('teams' in R.displayPrefs({ teams: true }, false), false, 'the old Teams toggle carries no choice');
  assert.strictEqual(R.displayPrefs({ team: false }, false).team, false, 'Light a coordinator\'s project off is remembered');
  assert.strictEqual(R.displayPrefs({ teams: false }, false).team, true, 'the old Teams toggle does not turn the light off');
  // Items and the key are open until the owner closes them: the old keys, which every save wrote, carry no choice.
  const old = R.displayPrefs({ items: false, legend: false }, false);
  assert.strictEqual(old.itemsClosed, false);
  assert.strictEqual(old.legendClosed, false);
  assert.strictEqual('items' in old, false);
  assert.strictEqual('legend' in old, false);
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

test('hovering an Items row selects it for a mouse only, and not within the row, while a blip is pinned or in a one-column panel', () => {
  const row = { contains: (n) => n === 'inside' };
  const over = (extra) => Object.assign({ type: 'pointerover', pointerType: 'mouse', relatedTarget: 'outside' }, extra);
  assert.strictEqual(R.hoverSkips(over(), row, ''), false);
  assert.strictEqual(R.hoverSkips(over({ pointerType: 'touch' }), row, ''), true);
  assert.strictEqual(R.hoverSkips(over({ pointerType: 'pen' }), row, ''), true);
  assert.strictEqual(R.hoverSkips(over({ pointerType: '' }), row, ''), true);
  assert.strictEqual(R.hoverSkips(over(), row, 'lane-1'), true);
  assert.strictEqual(R.hoverSkips(over({ relatedTarget: 'inside' }), row, ''), true);
  // In a one-column panel the card shows above Items: a hover that selected would move the row from under the pointer.
  assert.strictEqual(R.hoverSkips(over(), row, '', true), true);
  assert.strictEqual(R.hoverSkips(over(), row, '', false), false);
  assert.strictEqual(R.hoverSkips({ type: 'click', pointerType: 'mouse' }, row, '', true), false);
  // A click or a focus is never skipped here, whatever the pointer.
  assert.strictEqual(R.hoverSkips({ type: 'click', pointerType: 'touch' }, row, 'lane-1'), false);
  assert.strictEqual(R.hoverSkips({ type: 'focusin' }, row, 'lane-1'), false);
});

test('panel grouping retains unknown states, handles an empty radar, and restores disclosure memory', () => {
  assert.deepStrictEqual(R.groupBlips([], []), []);
  const groups = R.groupBlips([{ id: 'a' }, { id: 'b', state: 'custom_state' }], [['working', 'Working']]);
  assert.deepStrictEqual(groups.map(g => g.name), ['Unknown', 'custom state']);
  assert.strictEqual(R.displayPrefs({ itemsClosed: true }, false).itemsClosed, true);
  assert.strictEqual(R.displayPrefs({ itemsClosed: 'true' }, false).itemsClosed, false);
  assert.strictEqual(R.displayPrefs({ legendClosed: true }, false).legendClosed, true);
});


test('radio uses only fresh event metadata and maps owner/system endpoints to the tower', () => {
  const event = {type:'message.changed',data:{id:'message-1',from_kind:'session',from_id:'a',to_lane_id:'b',created_at:NOW,body:'ignored'}};
  assert.deepStrictEqual(R.radioTransmission(event,NOW),{id:'message-1',from:'a',to:'b',at:NOW});
  assert.strictEqual(R.radioTransmission(event,NOW+4001),null);
  assert.strictEqual(R.radioTransmission({...event,type:'session.changed'},NOW),null);
  assert.deepStrictEqual(R.radioTransmission({...event,data:{...event.data,from_kind:'owner',to_lane_id:null}},NOW),{id:'message-1',from:'',to:'',at:NOW});
});

test('team links touch only the selected endpoint, with filtered endpoints omitted', () => {
  const blips=[{id:'a',team:[]},{id:'b',team:['a']},{id:'c',team:['b','missing','c']}];
  assert.deepStrictEqual(R.teamLinks(blips,''),[]);
  assert.deepStrictEqual(R.teamLinks(blips,'a'),[{from:'b',to:'a'}]);
  assert.strictEqual(R.teamLinks(blips,'b').length,2);
  assert.deepStrictEqual(R.teamLinks(blips,'c'),[{from:'c',to:'b'}]);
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

test('fair shares follow the caps of the reachable machines allowed workers, and flag one a whole worker over', () => {
  const m=(id,workers,cap,extra)=>({id,name:id,live_workers:workers,effective_worker_cap:cap,reachable:true,allow_workers:true,...extra});
  // 8 workers on alpha, 1 on beta and 3 on gamma, every cap 4: a share of 4 each.
  const shares=R.fairShares([m('alpha',8,4),m('beta',1,4),m('gamma',3,4),m('laptop',0,4,{allow_workers:false}),m('down',3,4,{reachable:false})]);
  assert.deepStrictEqual(shares.alpha,{fair:4,over:true});
  assert.deepStrictEqual(shares.beta,{fair:4,over:false});
  assert.deepStrictEqual(shares.laptop,{fair:0,over:false},'a machine outside the pool has no share');
  assert.deepStrictEqual(shares.down,{fair:0,over:false});
  // Caps weigh the share: 3 workers over caps 4 and 2 give 2 and 1, so 3 on the small one is 2 over.
  const weighted=R.fairShares([m('alpha',0,4),m('beta',3,2)]);
  assert.deepStrictEqual(weighted.beta,{fair:1,over:true});
  // Under one worker over its share is rounding, never flagged: 3 workers on two caps of 2 give 1.5 each.
  assert.strictEqual(R.fairShares([m('alpha',2,2),m('beta',1,2)]).alpha.over,false);
  assert.deepStrictEqual(R.fairShares([]),{});
  assert.deepStrictEqual(R.fairShares([m('alpha',0,0)]).alpha,{fair:0,over:false},'no caps in the pool: no share');
  const runway=R.machineRunway({...m('alpha',8,10),capacity_available:true,report:{machine:{memory_available_bytes:8}}},4,shares.alpha);
  assert.strictEqual(runway.over,true);
  assert.strictEqual(runway.blocked,false);
  assert.match(runway.description,/8\/10 workers, over its fair share of 4\.0 — available/);
  assert.deepStrictEqual(R.sectorNames('alpha',0,runway,{coordinators:0,others:0}),['alpha · 8/10 W'],'the rim shows the short form; the description says over its fair share');
  assert.strictEqual(R.machineRunway(m('beta',1,4),4,shares.beta).over,false);
  assert.strictEqual(R.machineRunway(m('beta',1,4),4).over,false,'no share given: not over');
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

test('stream sectors list each project\'s streams in order, then its sessions without a stream, then no project', () => {
  const projects = [{id:'p1',slug:'shop',streams:[{id:'s1',slug:'billing'},{id:'s2',slug:'search'}]}, {id:'p0',slug:'docs'}];
  const sessions = [{project_id:'p1',stream:{id:'s2',slug:'search'}}, {project_id:'p1'}, {project_id:'p1',stream:{id:'s1',slug:'billing'}},
    {project_id:'p1',stream:{id:'s1',slug:'billing'}}, {project_id:'p0'}, {project_id:null}];
  assert.deepStrictEqual(R.streamSectors(projects, sessions).map(g=>[g.key,g.name,g.count]), [
    ['p0','docs',1], ['p1/s1','shop · billing',2], ['p1/s2','shop · search',1], ['p1','shop',1], ['no-project','No project',1],
  ]);
  assert.deepStrictEqual(R.streamSectors(projects, [{project_id:null,stream:{id:'s1',slug:'billing'}}]).map(g=>g.key), ['no-project'], 'a stream needs its project');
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

test('the role is the shape: a coordinator a station, a project role a hexagon, a worker a dot; the provider is not', () => {
  assert.deepStrictEqual(R.roleInfo('coordinator'), {role:'coordinator',label:'Coordinator',coordinator:true});
  const kind = (role, extra) => R.blipKind(Object.assign({ roleInfo: R.roleInfo(role) }, extra));
  assert.strictEqual(kind('coordinator'), 'station');
  assert.strictEqual(kind('planner'), 'hex');
  assert.strictEqual(kind('reviewer'), 'hex');
  assert.strictEqual(kind('folder-manager'), 'hex');
  assert.strictEqual(kind('worker'), 'dot');
  assert.strictEqual(kind('driven'), 'dot');
  assert.strictEqual(kind(null), 'dot');
  assert.strictEqual(kind('worker', { marks: [R.providerMark('codex')] }), 'dot', 'Codex is a dot like Claude Code');
  assert.strictEqual(kind('worker', { satellite: true }), 'satellite');
  assert.strictEqual(R.blipKind({ shape: 'square' }), 'square', 'a Work page\'s owner item');
  assert.strictEqual(R.blipSize({ roleInfo: R.roleInfo('coordinator') }, false), 7.5);
  assert.strictEqual(R.blipSize({ roleInfo: R.roleInfo('worker') }, false), 4.5);
  assert.ok(R.blipSize({ roleInfo: R.roleInfo('reviewer') }, false) > R.blipSize({ roleInfo: R.roleInfo('worker') }, false));
  assert.ok(R.blipSize({ roleInfo: R.roleInfo('worker') }, true) < R.blipSize({ roleInfo: R.roleInfo('worker') }, false), 'a crowded scope draws smaller blips');
  assert.ok(R.blipReach({ roleInfo: R.roleInfo('coordinator'), ring: '#2563eb' }, false) > R.blipReach({ roleInfo: R.roleInfo('worker'), ring: '#2563eb' }, false), 'a station\'s beacon reaches beyond a dot\'s ring');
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

// crowd is a crowded sector: n sessions on one machine of two, at a few progress values, several at each.
function crowd(n, distances, extra, digits) {
  const sector = R.sectors(['alpha', 'beta'])[0], pad = Math.min(sector.width * 0.12, 0.22);
  return Array.from({ length: n }, (_, i) => {
    const id = 'lane-' + String(i).padStart(digits || 2, '0');
    return Object.assign({ id, sector: 'alpha', r: distances[i % distances.length], a: R.angleIn(sector, id), lo: sector.start + pad, hi: sector.start + sector.width - pad, size: 8.4, tier: 2 }, extra ? extra(i) : {});
  });
}
const GEO = { R: 280, T: 14, group: 10 };
// placed answers where each blip of a placement is, and checks that each is either placed or in exactly one group.
function placed(items, out, geo) {
  const grouped = new Map();
  out.groups.forEach((g) => g.ids.forEach((id) => { assert.ok(!grouped.has(id), id + ' is in two groups'); grouped.set(id, g); }));
  items.forEach((it) => assert.ok(!!out.places[it.id] !== grouped.has(it.id), it.id + ' must be placed or grouped, once'));
  assert.strictEqual(Object.keys(out.places).length + grouped.size, items.length);
  return items.filter((it) => out.places[it.id]).map((it) => { const p = out.places[it.id], d = geo.T + p.r * (geo.R - geo.T); return { id: it.id, it, size: it.size, d, d0: geo.T + it.r * (geo.R - geo.T), a: p.a, x: d * Math.cos(p.a), y: d * Math.sin(p.a) }; });
}
// discs are the discs a placement draws: its placed blips and its groups.
function discs(items, out, geo) {
  return placed(items, out, geo).concat(out.groups.map((g) => { const d = geo.T + g.r * (geo.R - geo.T); return { id: g.id, size: g.size, d, a: g.a, x: d * Math.cos(g.a), y: d * Math.sin(g.a) }; }));
}
function overlaps(list) {
  const bad = [];
  for (let i = 0; i < list.length; i++) for (let j = i + 1; j < list.length; j++) {
    if (Math.hypot(list[i].x - list[j].x, list[i].y - list[j].y) < list[i].size + list[j].size + 3 - 1e-6) bad.push(list[i].id + '/' + list[j].id);
  }
  return bad;
}

test('forty sessions in one sector, several at each progress, never overlap and keep their distance band', () => {
  const items = crowd(40, [0.9 * 0.75, 0.6, 0.9 * 0.5, 0.6, 0.9 * 0.25 + 0.1]);
  const out = R.spread(items, GEO), list = placed(items, out, GEO);
  assert.deepStrictEqual(out.groups, [], 'there is room for every one');
  assert.deepStrictEqual(overlaps(list), []);
  const span = GEO.R - GEO.T;
  list.forEach((p) => {
    assert.ok(Math.abs(p.d - p.d0) <= Math.max(0.08 * span, 2 * p.it.size + 3) + 1e-9, p.id + ' moved ' + (p.d - p.d0).toFixed(1) + ' px in or out');
    assert.ok(p.a >= p.it.lo - 1e-9 && p.a <= p.it.hi + 1e-9, p.id + ' left its sector');
  });
  assert.ok(list.some((p) => p.d === p.d0 && p.a !== p.it.a), 'a crowded blip moves along the angle first');
});

test('forty sessions at one distance spread along the angle, then in rows, without overlap', () => {
  const items = crowd(40, [0.6]);
  const out = R.spread(items, GEO), list = placed(items, out, GEO);
  assert.deepStrictEqual(out.groups, []);
  assert.deepStrictEqual(overlaps(list), []);
  const atOwn = list.filter((p) => Math.abs(p.d - p.d0) < 1e-9).length;
  assert.ok(atOwn >= 20, 'the arc at their own distance is filled first: ' + atOwn);
});

test('done sessions fan out round the tower inside the inner ring', () => {
  const items = crowd(30, [0], (i) => ({ size: i % 3 ? 8.4 : 3.5, tier: 3 }));
  const out = R.spread(items, GEO), list = placed(items, out, GEO);
  assert.deepStrictEqual(out.groups, []);
  assert.deepStrictEqual(overlaps(list), []);
  const inner = GEO.T + R.RING.inner * (GEO.R - GEO.T);
  list.forEach((p) => assert.ok(p.d >= GEO.T - 1e-9 && p.d <= inner + 1e-9, p.id + ' left the centre: ' + p.d.toFixed(1)));
});

test('a saturated sector gathers the blips with no free place into one group, which overlaps nothing', () => {
  for (const [n, geo] of [[40, { R: 100, T: 10, group: 10 }], [100, GEO], [400, GEO]]) {
    const items = crowd(n, [0.6], null, 3);
    const out = R.spread(items, geo), all = discs(items, out, geo);
    assert.strictEqual(out.groups.length, 1, n + ' blips: one group for the sector');
    const g = out.groups[0];
    assert.ok(g.ids.length > 0 && g.sector === 'alpha' && g.id === 'group:alpha', n + ' blips: ' + JSON.stringify({ id: g.id, ids: g.ids.length }));
    assert.deepStrictEqual(overlaps(all), [], n + ' blips overlap');
    assert.ok(Math.hypot(all.at(-1).x, all.at(-1).y) + g.size <= geo.R + 1e-9, 'the group stays inside the rim');
    assert.deepStrictEqual(R.spread(items.slice().reverse(), geo), out, n + ' blips in any order land in the same places and the same group');
  }
});

test('the zoom the blips are placed for follows the view with a hysteresis, never above it (G51)', () => {
  const H = R.GROUP_HYSTERESIS;
  assert.ok(H > 1);
  assert.strictEqual(R.placementZoom(1, 1), 1, 'at 1x the blips are placed as they always were');
  // The controls' steps place for the step itself, both ways.
  let zp = 1;
  for (const z of [1.5, 2, 3, 4]) { zp = R.placementZoom(zp, z); assert.strictEqual(zp, z, 'zoom in to ' + z); }
  for (const z of [3, 2, 1.5, 1]) { zp = R.placementZoom(zp, z); assert.strictEqual(zp, z, 'zoom out to ' + z); }
  // A pinch that trembles about a size keeps the places: no split and merge over and over.
  zp = R.placementZoom(1, 2.6);
  assert.strictEqual(zp, 2.6);
  const trembles = [2.55, 2.62, 2.5, 2.58, 2.52, 2.6, 2.51];
  const seen = new Set();
  for (const z of trembles) { zp = R.placementZoom(zp, z); seen.add(zp); assert.ok(zp <= z + 1e-9, 'placed for ' + zp + ' at ' + z + ': discs would overlap'); }
  assert.ok(seen.size <= 1, 'a trembling pinch places once at most: ' + [...seen]);
  // It never places for more than the view's zoom, so the discs keep their gap on the screen.
  for (let z = 1; z <= 4; z += 0.05) for (const from of [1, 1.3, 2, 2.7, 4]) assert.ok(R.placementZoom(from, z) <= z + 1e-9);
  assert.strictEqual(R.placementZoom(2, 2 * H * H - 0.01), 2, 'a little more zoom keeps the places');
  assert.strictEqual(R.placementZoom(2, 2 * H * H), 2 * H * H, 'enough more places again');
  assert.strictEqual(R.placementZoom(2.6, 2.5), 2.5 / H, 'a little less places for less still, with room to tremble');
});

test('a group splits into blips on the screen scale of a zoom that gives them room, and gathers again at 1x (G51)', () => {
  // The scope places on the screen's scale: the rim and the tower at the zoom, the discs at their own size.
  const geo = { R: 100, T: 10, group: 10 }, items = crowd(40, [0.6], null, 3);
  const at = (z) => R.spread(items, { R: geo.R * z, T: geo.T * z, group: geo.group });
  const one = at(1);
  assert.strictEqual(one.groups.length, 1, 'at 1x the sector is full: a group');
  const four = at(4), all = discs(items, four, { R: geo.R * 4, T: geo.T * 4 });
  assert.deepStrictEqual(four.groups, [], 'at 4x every member has room of its own');
  assert.deepStrictEqual(overlaps(all), [], 'and none overlaps another on the screen');
  const two = at(2);
  assert.ok(two.groups.length === 0 || two.groups[0].ids.length < one.groups[0].ids.length, 'at 2x the group is smaller or gone');
  assert.deepStrictEqual(at(1), one, 'back at 1x the same group returns');
});

test('a blip near the centre stays inside its sector when the sector\'s fan is full (X168)', () => {
  // Many sectors make each narrow: its central fan fills, and the blips that do not fit must group, not take a place
  // in another sector.
  const keys = ['a', 'b', 'c', 'd', 'e', 'f', 'g', 'h'], secs = R.sectors(keys), items = [];
  secs.forEach((sec, k) => {
    const pad = Math.min(sec.width * 0.12, 0.22);
    for (let i = 0; i < 40; i++) {
      const id = 'lane-' + k + '-' + String(i).padStart(2, '0');
      items.push({ id, sector: sec.key, r: i % 2 ? 0.05 : 0.2, a: R.angleIn(sec, id), lo: sec.start + pad, hi: sec.start + sec.width - pad, size: 8.4, tier: 2 });
    }
  });
  const out = R.spread(items, GEO), byId = new Map(items.map((it) => [it.id, it]));
  assert.ok(out.groups.length > 0, 'the fans are full, so some blips group');
  const TAU = Math.PI * 2;
  Object.keys(out.places).forEach((id) => {
    const it = byId.get(id), rel = (((out.places[id].a - it.lo) % TAU) + TAU) % TAU;
    assert.ok(rel <= it.hi - it.lo + 1e-9, id + ' left its sector');
  });
});

test('sessions at full progress in a big sector stay out of the small sectors beside it (X168)', () => {
  const secs = R.sectors(['alpha', 'beta', 'gamma']), counts = { alpha: 21, beta: 7, gamma: 1 }, items = [];
  secs.forEach((sec) => {
    const pad = Math.min(sec.width * 0.12, 0.22);
    for (let i = 0; i < counts[sec.key]; i++) {
      const id = sec.key + '-' + String(i).padStart(2, '0');
      items.push({ id, sector: sec.key, r: 0, a: R.angleIn(sec, id), lo: sec.start + pad, hi: sec.start + sec.width - pad, size: 8.4, tier: 2 });
    }
  });
  const geo = { R: 160, T: 14, group: 10 }, out = R.spread(items, geo), TAU = Math.PI * 2;
  items.forEach((it) => {
    const p = out.places[it.id];
    if (p) assert.ok((((p.a - it.lo) % TAU) + TAU) % TAU <= it.hi - it.lo + 1e-9, it.id + ' left its sector');
  });
  out.groups.forEach((g) => g.ids.forEach((id) => assert.ok(id.startsWith(g.sector + '-'), id + ' is in the group of ' + g.sector)));
});

test('a saturated central fan groups its done blips round the tower without overlap', () => {
  const geo = { R: 100, T: 10, group: 10 };
  const items = crowd(200, [0], () => ({ tier: 3 }), 3);
  const out = R.spread(items, geo);
  assert.strictEqual(out.groups.length, 1);
  assert.deepStrictEqual(overlaps(discs(items, out, geo)), []);
});

test('a scope with no free place for a group makes room: the blips placed last join it', () => {
  // Every sector of a small scope is full, at every distance, before the blips of alpha, placed last, run out of room.
  const keys = ['alpha', 'beta', 'gamma', 'delta'], secs = R.sectors(keys), items = [];
  for (let i = 0; i < 2400; i++) {
    const sec = secs[i % 4], pad = Math.min(sec.width * 0.12, 0.22), id = 'x-' + String(i).padStart(4, '0');
    items.push({ id, sector: sec.key, r: (i % 41) / 40, a: R.angleIn(sec, id), lo: sec.start + pad, hi: sec.start + sec.width - pad, size: 3.5, tier: sec.key === 'alpha' ? 2 : 1 });
  }
  const geo = { R: 60, T: 10, group: 10 }, out = R.spread(items, geo);
  assert.deepStrictEqual(overlaps(discs(items, out, geo)), []);
  const alpha = out.groups.find((g) => g.sector === 'alpha');
  // A sector's own blips leave first (X168: no blip takes a place in another sector), so alpha's group needs no other sector's room.
  assert.ok(alpha.ids.every((id) => items.find((it) => it.id === id).sector === 'alpha'));
  // A group as wide as the scope's free room: the blips gather into the few groups there is room for.
  const wide = { R: 60, T: 10, group: 25 }, packed = R.spread(items, wide);
  assert.ok(packed.groups.length >= 1 && packed.groups.length <= 2, 'few groups: ' + packed.groups.length);
  assert.deepStrictEqual(overlaps(discs(items, packed, wide)), []);
});

test('placement is deterministic, keeps a free place, and gives coordinators theirs first', () => {
  const items = crowd(40, [0.6, 0.45], (i) => i === 7 ? { size: 16.25, tier: 0 } : {});
  const out = R.spread(items, GEO);
  assert.deepStrictEqual(R.spread(items.slice().reverse(), GEO), out, 'the same blips in any order land in the same places');
  assert.deepStrictEqual(R.spread(items.map((it) => Object.assign({}, it)), GEO), out, 'and again');
  assert.strictEqual(out.places['lane-07'].a, items[7].a, 'the coordinator keeps its own angle');
  assert.ok(Math.abs(out.places['lane-07'].r - items[7].r) < 1e-12, 'and its own distance');
  const lone = [{ id: 'solo', sector: 'alpha', r: 0.5, a: 0.3, lo: 0, hi: 1, size: 8.4, tier: 2 }];
  const one = R.spread(lone, GEO);
  assert.deepStrictEqual({ ...one.places }, { solo: { r: 0.5, a: 0.3 } });
  assert.deepStrictEqual(one.groups, []);
});

test('a blip that moves where nobody is moves nobody else', () => {
  const items = crowd(24, [0.6, 0.3]);
  const sector = R.sectors(['alpha', 'beta'])[1], pad = Math.min(sector.width * 0.12, 0.22);
  const far = { id: 'zz-far', sector: 'beta', r: 0.8, a: sector.start + 1, lo: sector.start + pad, hi: sector.start + sector.width - pad, size: 8.4, tier: 2 };
  const before = R.spread(items.concat([far]), GEO), after = R.spread(items.concat([Object.assign({}, far, { r: 0.75 })]), GEO);
  items.forEach((it) => assert.deepStrictEqual(after.places[it.id], before.places[it.id], it.id + ' moved'));
});

test('the satellites\' orbit grows with their number, so that neighbours keep their discs apart', () => {
  const parent = { roleInfo: R.roleInfo('worker'), ring: '#123456', marks: ['#ffffff'] }, sat = R.blipReach({ satellite: true }, false);
  assert.strictEqual(sat, 3.4);
  const base = R.blipReach(parent, false) + 6.4;
  assert.strictEqual(R.orbit(parent, 1, false), base, 'one satellite orbits 4 px outside its parent\'s marks');
  for (let n = 2; n <= 40; n++) {
    const orbit = R.orbit(parent, n, false), chord = 2 * orbit * Math.sin(Math.PI / n);
    assert.ok(orbit >= base, n + ' satellites orbit no nearer than one');
    assert.ok(chord >= 2 * sat + R.GAP - 1e-9, n + ' satellites: neighbours ' + chord.toFixed(2) + ' px apart');
    assert.ok(orbit - sat >= R.blipReach(parent, false) + R.GAP - 1e-9, n + ' satellites clear their parent');
  }
  assert.ok(R.orbit(parent, 20, false) > base, 'twenty satellites need a wider orbit');
});

// pen records the calls a drawing makes on a canvas: each call with its arguments and the styles set when it was made.
function pen() {
  const calls = [], styles = { lineDash: [] };
  const g = new Proxy(styles, {
    get(o, key) {
      if (key === 'calls') return calls;
      if (key === 'setLineDash') return (d) => { o.lineDash = d; };
      if (key === 'getLineDash') return () => o.lineDash;
      if (key in o) return o[key];
      return (...args) => { calls.push({ op: key, args, strokeStyle: o.strokeStyle, fillStyle: o.fillStyle, dash: o.lineDash.length > 0, alpha: o.globalAlpha }); };
    },
    set(o, key, v) { o[key] = v; return true; },
  });
  return g;
}
const COL = { ok: '#4de3c1', warn: '#ffb547', bad: '#ff6b6b', info: '#7aa2ff', idle: '#8d9bb8', done: '#4de3c1', ended: '#5b6b8c', faint: '#5b6b8c' };

test('the provider mark is a round dot for Claude Code and a square for Codex, so that the provider shows without its colour', () => {
  const css = require('node:fs').readFileSync(require('node:path').join(__dirname, '../usage/usage.css'), 'utf8');
  for (const p of ['claude', 'codex']) assert.strictEqual(R.providerMark(p), css.match(new RegExp('--' + p + ': (#[0-9a-f]{6})'))[1], p + '\'s fallback is the token of usage.css');
  const marks = (provider) => {
    const g = pen();
    R.drawBlip(g, { id: 'w', tone: 'ok', roleInfo: R.roleInfo('worker'), marks: [R.providerMark(provider)] }, 0, 0, { col: COL, alpha: 1 });
    return { squares: g.calls.filter((c) => c.op === 'fillRect' && c.fillStyle === R.providerMark(provider)), dots: g.calls.filter((c) => c.op === 'arc' && c.args[2] === 2 && c.fillStyle === R.providerMark(provider)) };
  };
  const claude = marks('claude'), codex = marks('codex');
  assert.strictEqual(claude.dots.length, 1, 'Claude Code: one round dot');
  assert.strictEqual(claude.squares.length, 0, 'Claude Code: no square');
  assert.strictEqual(codex.squares.length, 1, 'Codex: one square');
  assert.deepStrictEqual(codex.squares[0].args.slice(2), [4, 4], 'Codex: 4 px, as wide as the dot');
  assert.strictEqual(codex.dots.length, 0, 'Codex: no round dot');
});

test('a selected, chosen and paused satellite keeps the reticle, the chosen ring and the pause bars', () => {
  const g = pen();
  R.drawBlip(g, { id: 'nested', satellite: true, tone: 'ok', paused: true }, 50, 50, { col: COL, alpha: 1, lit: true, marked: true });
  const strokes = g.calls.filter((c) => c.op === 'stroke');
  assert.ok(g.calls.some((c) => c.op === 'arc' && c.args[2] === 2.4), 'the satellite\'s body');
  assert.ok(strokes.some((c) => c.strokeStyle === COL.warn && !c.dash), 'the pause bars');
  assert.ok(strokes.some((c) => c.strokeStyle === COL.warn && c.dash), 'the chosen ring, dashed');
  const ring = g.calls.find((c) => c.op === 'arc' && Math.abs(c.args[2] - (3.4 + 4)) < 1e-9);
  assert.ok(ring && ring.args[0] === 50 && ring.args[1] === 50, 'the chosen ring 4 px outside the satellite\'s disc');
  assert.strictEqual(strokes.filter((c) => c.strokeStyle === '#ffffff').length, 4, 'the reticle\'s four brackets');
});

test('a group draws its count inside a ring of its most urgent member\'s colour, with the owner\'s marks', () => {
  const g = pen();
  const reach = R.drawBlip(g, { id: 'group:alpha', group: 12, tone: 'bad' }, 0, 0, { col: COL, alpha: 1, lit: true, marked: true });
  assert.strictEqual(R.blipKind({ group: 3 }), 'group');
  assert.strictEqual(R.blipReach({ group: 3 }, false), 10);
  assert.ok(g.calls.some((c) => c.op === 'fillText' && c.args[0] === '+12'), 'its count');
  assert.ok(g.calls.some((c) => c.op === 'stroke' && c.strokeStyle === COL.bad && !c.dash), 'its ring in the colour of a lost member');
  assert.ok(g.calls.some((c) => c.op === 'stroke' && c.dash), 'the chosen ring');
  assert.strictEqual(g.calls.filter((c) => c.op === 'stroke' && c.strokeStyle === '#ffffff').length, 4, 'the reticle');
  assert.ok(reach > R.blipReach({ group: 3 }, false));
});

test('a group pings in its colour while a member is lost or waiting, and not otherwise', () => {
  // The ping's two still rings round a group's body (radius 9), as reduced motion draws them.
  const rings = (tone) => {
    const g = pen();
    R.drawBlip(g, { id: 'group:alpha', group: 5, tone }, 0, 0, { col: COL, alpha: 1, moving: false });
    return g.calls.filter((c) => c.op === 'arc' && c.args[2] > 9 + 3).map((c) => c.args[2]);
  };
  for (const tone of ['bad', 'warn']) assert.strictEqual(rings(tone).length, 2, 'a group with a ' + tone + ' member pings');
  for (const tone of ['ok', 'idle', 'info', 'done']) assert.deepStrictEqual(rings(tone), [], 'a group of ' + tone + ' members does not');
  const g = pen();
  R.drawBlip(g, { id: 'group:alpha', group: 5, tone: 'bad' }, 0, 0, { col: COL, alpha: 1, moving: true, now: 900 });
  assert.ok(g.calls.filter((c) => c.op === 'stroke').every((c) => c.strokeStyle === COL.bad || c.strokeStyle === undefined), 'its rings and its ring are red');
  assert.ok(R.extentOf({ group: 5, tone: 'warn' }, false) > R.blipReach({ group: 5 }, false) + 8, 'its glyph makes room for the ping');
  assert.strictEqual(R.extentOf({ group: 5, tone: 'idle' }, false), R.blipReach({ group: 5 }, false));
});

test('a compacting session draws two dashed rings of its colour that close in on its ring, and no other blip does (G43)', () => {
  const worker = { id: 'lane-007', tone: 'ok', compacting: true, ring: '#a0a0ff', marks: ['#d97757'] };
  const ring = 4.5 + 3;
  const dashed = (b, env) => {
    const g = pen();
    R.drawBlip(g, b, 0, 0, Object.assign({ col: COL, alpha: 1 }, env));
    const out = [];
    g.calls.forEach((c, i) => { if (c.op === 'arc' && c.dash && c.strokeStyle === COL.ok) out.push({ r: c.args[2], alpha: c.alpha, i }); });
    return out;
  };
  const still = dashed(worker, { moving: false });
  assert.strictEqual(still.length, 2, 'two still rings without motion');
  assert.ok(still.every((c) => c.r > ring), 'outside its ring');
  const [outer, inner] = still[0].r > still[1].r ? still : [still[1], still[0]];
  assert.ok(inner.alpha > outer.alpha, 'the nearer ring is the brighter: they close in');
  // With motion each ring closes in: a moment later it is nearer the ring, until it starts again outside.
  const at = (now) => dashed(worker, { moving: true, now }).map((c) => c.r);
  const a = at(1000), b = at(1100);
  assert.ok(a.some((r, k) => b[k] < r), 'the rings move inwards over time');
  // A waiting session pings with solid rings, not these; a satellite and a group draw none; idle draws none.
  assert.deepStrictEqual(dashed({ id: 'x', tone: 'warn', ring: '#a0a0ff' }, { moving: false }), []);
  assert.deepStrictEqual(dashed({ id: 'x', tone: 'ok', compacting: true, satellite: true }, { moving: false }), []);
  assert.deepStrictEqual(dashed({ id: 'group:x', tone: 'ok', compacting: true, group: 3 }, { moving: false }), []);
  assert.ok(R.extentOf(worker, false) > R.extentOf(Object.assign({}, worker, { compacting: false }), false), 'its glyph makes room for the rings');
  assert.ok(R.glyphScale(worker, 28) < 1, 'and scales down to fit a legend tile');
});

test('a coordinator\'s beacon turns while it works and stands still while it waits (G43)', () => {
  const starts = (tone, now) => {
    const g = pen();
    R.drawBlip(g, { id: 'coord', tone, roleInfo: { role: 'coordinator', coordinator: true } }, 0, 0, { col: COL, alpha: 1, moving: true, now });
    return g.calls.filter((c) => c.op === 'arc' && Math.abs(c.args[2] - (7.5 + 7.5)) < 1e-9).map((c) => c.args[3]);
  };
  assert.strictEqual(starts('ok', 1000).length, 4, 'four arcs');
  assert.notDeepStrictEqual(starts('ok', 1000), starts('ok', 3000), 'working: the beacon turns');
  assert.deepStrictEqual(starts('warn', 1000), starts('warn', 3000), 'waiting: it stands still');
  assert.deepStrictEqual(starts('idle', 1000), starts('idle', 3000), 'idle: it stands still');
});

test('a legend glyph with the owner\'s marks scales down to keep them on its tile (G43)', () => {
  const b = { id: 'x', tone: 'ok', ring: '#a0a0ff', marks: ['#d97757'] };
  assert.ok(R.glyphScale(b, 28, { marked: true }) < R.glyphScale(b, 28), 'the chosen ring');
  assert.ok(R.glyphScale(b, 28, { lit: true, marked: false }) < R.glyphScale(b, 28, { marked: true }), 'the reticle reaches further');
});

test('labels go to the coordinators, the selected blip, those in trouble, those waiting, then the others', () => {
  const blips = [
    { id: 'idle', tone: 'idle', rank: -9 }, { id: 'ok-old', tone: 'ok', rank: -1 }, { id: 'ok-new', tone: 'ok', rank: -5 },
    { id: 'lost', tone: 'bad', rank: 0 }, { id: 'waiting', tone: 'warn', rank: 0 }, { id: 'coordinator', tone: 'ok' }, { id: 'picked', tone: 'idle' },
  ];
  assert.deepStrictEqual(R.rankLabels(blips, 'picked', new Set(['coordinator'])).map((b) => b.id),
    ['coordinator', 'picked', 'lost', 'waiting', 'ok-new', 'ok-old', 'idle']);
});

test('a glyph whose marks reach past its tile is scaled down whole to fit it', () => {
  const station = { tone: 'ok', roleInfo: R.roleInfo('coordinator'), ring: '#2563eb', marks: ['#d97757'] };
  for (const [blip, name] of [[station, 'a station'], [{ tone: 'warn', ring: '#2563eb', marks: ['#d97757'] }, 'a waiting dot'], [Object.assign({}, station, { tone: 'warn' }), 'a waiting station']]) {
    const k = R.glyphScale(blip, 28);
    assert.ok(k < 1 && k * R.extentOf(blip, false) <= 13 + 1e-9, name + ' fits a 28 px tile: ' + k);
  }
  assert.ok(R.extentOf(station, false) >= 15.75, 'a station reaches to its beacon');
  assert.strictEqual(R.glyphScale({ tone: 'ok', ring: '#2563eb', marks: ['#d97757'] }, 28), 1, 'a worker fits as it is');
  assert.strictEqual(R.glyphScale(station, 36), 1, 'a station fits the card\'s 36 px tile');
});

test('sector names take the short form only: workers over the cap, coordinators, other sessions', () => {
  const runway = { workers: 6, cap: 12 };
  assert.deepStrictEqual(R.sectorNames('alpha', 11, runway, { coordinators: 3, others: 2 }), ['alpha · 6/12 W · 3 C · +2']);
  assert.deepStrictEqual(R.sectorNames('alpha', 6, runway, { coordinators: 0, others: 0 }), ['alpha · 6/12 W'], 'a part that is 0 is left out');
  assert.deepStrictEqual(R.sectorNames('beta', 0, { workers: 0, cap: 4 }, { coordinators: 0, others: 0 }), ['beta · 0/4 W'], 'the runway shows with no session');
  assert.deepStrictEqual(R.sectorNames('beta', 1, null, { coordinators: 1, others: 0 }), ['beta · 1 C'], 'no runway: no W');
  assert.deepStrictEqual(R.sectorNames('example', 4, null), ['example · 4'], 'a project has its name and its sessions');
  assert.deepStrictEqual(R.sectorNames('beta', 0, null), ['beta']);
  assert.doesNotMatch(R.sectorNames('alpha', 9, runway, { coordinators: 3, others: 0 })[0], /session|worker/, 'no unit in words');
});

test('each session is in one bucket of its machine sector: worker (cap-counted), coordinator, other or ended', () => {
  const s = (over) => ({ machine_id: 'alpha', state: 'working', kind: 'managed', role: 'worker', ...over });
  assert.strictEqual(R.sessionBucket(s()), 'worker');
  assert.strictEqual(R.sessionBucket(s({ role: 'reviewer' })), 'worker', 'a project role counts against the cap');
  assert.strictEqual(R.sessionBucket(s({ role: 'coordinator' })), 'coordinator');
  assert.strictEqual(R.sessionBucket(s({ role: 'driven' })), 'other', 'started by the owner');
  assert.strictEqual(R.sessionBucket(s({ kind: 'observed', role: '' })), 'other', 'observed');
  assert.strictEqual(R.sessionBucket(s({ parent_lane_id: 'L1' })), 'other', 'nested');
  assert.strictEqual(R.sessionBucket(s({ state: 'ended', role: 'coordinator' })), 'ended');
  const [alpha] = R.machineSectors([{ id: 'alpha', name: 'alpha' }], [s(), s({ role: 'reviewer' }), s({ role: 'coordinator' }), s({ role: 'driven' }), s({ state: 'ended' })]);
  assert.deepStrictEqual(alpha, { key: 'alpha', name: 'alpha', count: 5, coordinators: 1, others: 1 });
});

test('a machine sector' + "'" + 's description says what its short name counts', () => {
  const runway = { workers: 6, cap: 12, note: ' — available' };
  assert.strictEqual(R.sectorDescription('alpha', runway, { coordinators: 3, others: 2 }), 'alpha: 6 of 12 workers, 3 coordinators, 2 other sessions — available');
  assert.strictEqual(R.sectorDescription('alpha', null, { coordinators: 1, others: 1 }), 'alpha: 1 coordinator, 1 other session');
  assert.strictEqual(R.sectorDescription('beta', null, { coordinators: 0, others: 0 }), 'beta: no sessions');
  const m = { id: 'alpha', name: 'alpha', reachable: true, allow_workers: true, capacity_available: true, live_workers: 8, effective_worker_cap: 10, report: { machine: { memory_available_bytes: 8 } } };
  assert.strictEqual(R.sectorDescription('alpha', R.machineRunway(m, 4, { fair: 4, over: true }), { coordinators: 1, others: 0 }), 'alpha: 8 of 10 workers, 1 coordinator, over its fair share of 4.0 — available');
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

test('Items signatures follow displayed content and ignore placement and callbacks', () => {
  const b = { id: 'one', label: 'alpha', title: 'Task', progress: { done: 1, total: 4 }, marks: ['red'], markLabels: ['Codex'] };
  const sig = R.itemSignature(b);
  assert.equal(R.itemSignature({ ...b, angle: 20, r: () => 0.5, card: () => {} }), sig);
  for (const patch of [{ label: 'beta' }, { title: 'Changed' }, { progress: { done: 2, total: 4 } }, { marks: ['blue'] }, { markLabels: ['Claude Code'] }]) {
    assert.notEqual(R.itemSignature({ ...b, ...patch }), sig);
  }
});

// --- the stage's layout ("Layout and panel", "The bar") ---

const SESSION_WORDS = R.READOUT.sessions.map((s) => s[1]);
const frame = (over) => Object.assign({ width: 1392, height: 760, coarse: false, rem: 16, words: SESSION_WORDS, controls: 4, panelShown: null }, over);

test('the readout names the states of each page, in order', () => {
  assert.deepStrictEqual(R.READOUT.sessions.map((s) => s[1]), ['waiting', 'in trouble', 'working', 'starting', 'idle', 'done', 'ended']);
  assert.deepStrictEqual(R.READOUT.work.map((s) => s[1]), ['blocked', 'in review', 'in progress', 'to do', 'backlog', 'done', 'canceled']);
  // Every tone a blip can take has a count on its page, and no tone has two.
  for (const states of [R.READOUT.sessions, R.READOUT.work]) {
    assert.strictEqual(new Set(states.map((s) => s[0])).size, states.length);
  }
  const sessionTones = new Set(R.READOUT.sessions.map((s) => s[0]));
  for (const tone of ['warn', 'bad', 'ok', 'info', 'idle', 'done', 'ended']) assert.ok(sessionTones.has(tone), tone);
  const workTones = new Set(R.READOUT.work.map((s) => s[0]));
  for (const state of ['todo', 'in_progress', 'blocked', 'in_review', 'done', 'canceled', 'backlog', 'unknown']) {
    assert.ok(workTones.has(R.itemTone({ state })), 'a work item in ' + state + ' has a count');
  }
});

test('a count is named and titled by its state and its number, pressed or not', () => {
  assert.deepStrictEqual(R.readoutNames(3, 'working', false), { name: 'Spotlight 3 working', title: 'Spotlight the working ones' });
  assert.deepStrictEqual(R.readoutNames(1, 'waiting', true), { name: 'Show all; spotlighting 1 waiting', title: 'Show every blip' });
});

test('a spotlight keeps lit the blips in its state, a team light those in the team, and both together those in both', () => {
  const working = { id: 'a', tone: 'ok' }, waiting = { id: 'b', tone: 'warn' };
  assert.strictEqual(R.spotlit(working, '', null), true, 'no spotlight and no team: every blip is lit');
  assert.strictEqual(R.spotlit(working, 'warn', null), false);
  assert.strictEqual(R.spotlit(waiting, 'warn', null), true);
  assert.strictEqual(R.spotlit(working, '', new Set(['a'])), true);
  assert.strictEqual(R.spotlit(waiting, '', new Set(['a'])), false);
  assert.strictEqual(R.spotlit(working, 'ok', new Set(['b'])), false, 'in the state but not in the team');
  assert.strictEqual(R.spotlit(waiting, 'warn', new Set(['b'])), true, 'in both');
  assert.strictEqual(R.spotlit(waiting, 'ok', new Set(['b'])), false, 'in the team but not in the state');
});

test('a coordinator lights its project, its linked team, and their satellites and nested sessions', () => {
  const coord = { coordinator: true }, role = { role: 'planner' }, worker = { role: 'worker' };
  const blips = [
    { id: 'c1', roleInfo: coord, project: 'alpha' },
    // A planner whose for_lane names the coordinator's old lane, and a worker the owner launched: no link, same project.
    { id: 'planner', roleInfo: role, project: 'alpha', team: ['old-c1'] },
    { id: 'owned', roleInfo: worker, project: 'alpha', team: [] },
    // A worker it launched in another project, its satellite and a session nested under that satellite.
    { id: 'linked', roleInfo: worker, project: 'beta', team: ['c1'] },
    { id: 'sat', roleInfo: worker, satellite: true, parent: 'linked', project: 'beta' },
    { id: 'deep', roleInfo: worker, satellite: true, parent: 'sat', project: '' },
    // Another project's coordinator and worker.
    { id: 'c2', roleInfo: coord, project: 'beta' },
    { id: 'other', roleInfo: worker, project: 'beta', team: ['c2'] },
    { id: 'lone', roleInfo: coord, project: 'gamma' },
    { id: 'noproject', roleInfo: coord, project: '' },
    { id: 'stray', roleInfo: worker, project: '', team: [] },
  ];
  const ids = (set) => set && [...set].sort();
  assert.deepStrictEqual(ids(R.lightSet(blips, 'c1')), ['c1', 'deep', 'linked', 'owned', 'planner', 'sat']);
  assert.deepStrictEqual(ids(R.lightSet(blips, 'c2')), ['c2', 'deep', 'linked', 'other', 'sat'], 'its project takes in the other coordinator\'s worker there');
  assert.deepStrictEqual(ids(R.lightSet(blips, 'lone')), ['lone'], 'a lone coordinator still lights itself');
  assert.deepStrictEqual(ids(R.lightSet(blips, 'noproject')), ['noproject'], 'no project: only its links, not every session without one');
  assert.strictEqual(R.lightSet(blips, 'linked'), null, 'a worker lights nothing');
  assert.strictEqual(R.lightSet(blips, 'missing'), null);
});

test('the circle is half the square less 26 px, or 20 px under 420 px, and no control bounds it', () => {
  assert.strictEqual(R.rimOf(800), 374);
  assert.strictEqual(R.rimOf(420), 184);
  assert.strictEqual(R.rimOf(419), 189.5);
  assert.strictEqual(R.rimOf(390), 175);
});

test('the bar is 44 px thick, or 48 px for a coarse pointer', () => {
  assert.strictEqual(R.barThickness(false), 44);
  assert.strictEqual(R.barThickness(true), 48);
});

test('the corners hold the bar clear only on a large square, and the place never depends on the counts', () => {
  const model = R.barModel(false, SESSION_WORDS, 4);
  assert.strictEqual(model.readout.h, 8 * 28 + 7 * 4, 'a full column of counts, the attention count and every state, each 28 px, 4 px apart so that their 32 px hit areas meet');
  assert.strictEqual(model.controls.w, 4 * 32 + 3 * 2 + 8);
  const clear = [];
  for (let side = 240; side <= 2400; side++) clear.push(R.cornersHold(side, model));
  const first = clear.indexOf(true) + 240;
  assert.ok(first > R.BAR_OVER, 'no square under 640 px holds it, and the smallest that does is larger: ' + first);
  assert.ok(clear.slice(first - 240).every(Boolean), 'every larger square holds it too');
  // The nearest point of each group's rectangle is at least 8 px outside the rim wherever the corners hold it.
  for (const side of [first, first + 1, 1400, 2000]) {
    const c = side / 2, rim = R.rimOf(side);
    for (const r of R.cornerRects(side, model)) {
      const nx = Math.max(r.x, Math.min(c, r.x + r.w)), ny = Math.max(r.y, Math.min(c, r.y + r.h));
      assert.ok(Math.hypot(c - nx, c - ny) >= rim + 8, 'square ' + side);
    }
  }
  // A square just under holds it no more: some rectangle comes within 8 px of the rim.
  const under = first - 1, c = under / 2;
  assert.ok(R.cornerRects(under, model).some((r) => {
    const nx = Math.max(r.x, Math.min(c, r.x + r.w)), ny = Math.max(r.y, Math.min(c, r.y + r.h));
    return Math.hypot(c - nx, c - ny) < R.rimOf(under) + 8;
  }));
});

test('a coarse pointer has larger controls and counts in the model', () => {
  const fine = R.barModel(false, SESSION_WORDS, 4), coarse = R.barModel(true, SESSION_WORDS, 4);
  assert.strictEqual(coarse.readout.h, 8 * 36 + 7 * 8, 'counts 36 px, 8 px apart for 44 px hit areas');
  assert.strictEqual(coarse.controls.w, 4 * 40 + 3 * 4 + 8, 'a coarse pointer has 40 px controls 4 px apart, whose 44 px hit areas meet');
  assert.ok(coarse.controls.h > fine.controls.h);
  assert.ok(R.barModel(false, SESSION_WORDS, 3).controls.w < fine.controls.w, 'Work has no Message sessions control');
});

test('Below: an upright frame has the square at the full width, with a row above it where the corners do not hold the bar', () => {
  const phone = R.layoutFrame(frame({ width: 390, height: 700 }));
  // A row is one line, B tall: the readout at its left and the controls at its right.
  assert.deepStrictEqual([phone.layout, phone.dock, phone.size, phone.bar, phone.rail], ['below', 'top', 390, 44, 0]);
  // The zoom controls are in the square's corner for a fine pointer; a coarse one pinches and drags and has none.
  assert.strictEqual(phone.zoom, 'corner');
  assert.strictEqual(phone.panelHeight, Math.max(700 - 390 - 44 - 16, 20 * 16), 'the room left, or 20 rem');
  assert.strictEqual(phone.height, 44 + 390 + 16 + phone.panelHeight);
  assert.strictEqual(R.layoutFrame(frame({ width: 390, height: 700, coarse: true })).zoom, 'none');
  assert.strictEqual(phone.panelShown, true, 'a Below panel is shown unless the owner hid it');
  // H ≥ 0.85 W is the line: a frame as tall as that is Below, a shade shorter is not.
  assert.strictEqual(R.layoutFrame(frame({ width: 1000, height: 850 })).layout, 'below');
  assert.notStrictEqual(R.layoutFrame(frame({ width: 1000, height: 849 })).layout, 'below');
  const tablet = R.layoutFrame(frame({ width: 768, height: 1000 }));
  assert.deepStrictEqual([tablet.layout, tablet.dock, tablet.size, tablet.bar], ['below', 'top', 768, 44], 'a 768 px square is under what the corners need');
  const huge = R.layoutFrame(frame({ width: 1400, height: 1400 }));
  assert.deepStrictEqual([huge.layout, huge.dock, huge.size, huge.bar], ['below', 'over', 1400, 0]);
  assert.strictEqual(huge.panelHeight, 20 * 16, 'a panel is at least 20 rem tall');
  assert.strictEqual(R.layoutFrame(frame({ width: 390, height: 700, coarse: true })).bar, 48);
  // A Below panel takes the room the window gives it once the page is scrolled to it, so that a card shows whole.
  assert.strictEqual(R.layoutFrame(frame({ width: 390, height: 600, panelRoom: 544 })).panelHeight, 544);
  assert.strictEqual(R.layoutFrame(frame({ width: 390, height: 600, panelRoom: 200 })).panelHeight, 20 * 16, 'never under 20 rem');
  assert.strictEqual(R.layoutFrame(frame({ width: 390, height: 700, panelShown: false })).height, 44 + 390, 'a hidden panel takes no room');
});

test('an upright window is Below whatever room is left under the frame, so an upright frame is never a drawer', () => {
  // 768 x 1024 with 500 px above the frame leaves H = 504 < 0.85 W: on its side that is a Drawer, upright it is Below.
  assert.strictEqual(R.layoutFrame(frame({ width: 736, height: 504 })).layout, 'drawer');
  const up = R.layoutFrame(frame({ width: 736, height: 504, upright: true }));
  assert.deepStrictEqual([up.layout, up.dock, up.size], ['below', 'top', 736]);
  const phone = R.layoutFrame(frame({ width: 448, height: 300, coarse: true, upright: true }));
  assert.deepStrictEqual([phone.layout, phone.size, phone.panelShown], ['below', 448, true]);
});

test('a rail is one column where it holds the controls and every count, else two where the width spares the second', () => {
  const fine = R.barModel(false, SESSION_WORDS, 4), coarse = R.barModel(true, SESSION_WORDS, 5);
  assert.strictEqual(fine.rail, 42 + 7 * 35 + 7 * 4 + 6, 'the attention count is its glyph above its number, 42 px; a state count its dot above its number, 35 px; and the readout has 3 px of padding at each end');
  assert.strictEqual(coarse.rail, 42 + 7 * 36 + 7 * 8 + 8, 'a state count is 36 px for a coarse pointer');
  // One column holds 6 + the controls + 6 + every count + 6.
  const need = 6 + coarse.controls.w + 6 + coarse.rail + 6;
  assert.strictEqual(R.railHolds(need, coarse), true);
  assert.strictEqual(R.railHolds(need - 1, coarse), false);
  // An Android phone on its side in Chrome (1040 x 300) and in the app (1040 x 420): two columns, the square the full height.
  for (const height of [292, 412]) {
    const fit = R.layoutFrame(frame({ width: 992, height, coarse: true, controls: 5 }));
    assert.deepStrictEqual([fit.layout, fit.dock, fit.columns, fit.rail, fit.size], ['beside', 'side', 2, 96, height], 'height ' + height);
  }
  // 844 x 390: a second column would take 48 px from the square, so the rail keeps one and the readout scrolls with its cue.
  const narrow = R.layoutFrame(frame({ width: 804, height: 382, coarse: true, controls: 5 }));
  assert.deepStrictEqual([narrow.columns, narrow.rail, narrow.size], [1, 48, 382]);
  // A rail that holds everything keeps one column.
  const desk = R.layoutFrame(frame({ width: 1392, height: 760 }));
  assert.deepStrictEqual([desk.columns, desk.rail], [1, 44]);
  // A drawer's second column takes no width from the square either.
  const drawer = R.layoutFrame(frame({ width: 700, height: 400 }));
  assert.deepStrictEqual([drawer.layout, drawer.columns, drawer.rail, drawer.size], ['drawer', 2, 88, 400]);
  // Over the corners and in a row there are no columns.
  assert.strictEqual(R.layoutFrame(frame({ width: 2500, height: 1300 })).columns, 0);
  assert.strictEqual(R.layoutFrame(frame({ width: 390, height: 700 })).columns, 0);
});

test('Beside: a 22 rem panel and a square of at least 85% of min(H, 480 px) fit side by side', () => {
  const panel = 22 * 16 + 16;
  // The line between Beside and Drawer, at the width the rail leaves: W - B - P ≥ 0.85 × min(H, 480).
  const line = Math.ceil(0.85 * 480) + panel + 44;
  assert.strictEqual(R.layoutFrame(frame({ width: line, height: 600 })).layout, 'beside');
  assert.strictEqual(R.layoutFrame(frame({ width: line - 1, height: 600 })).layout, 'drawer');
  // The square is min(H, W - B - P) beside the panel, and the rail is B wide.
  const desk = R.layoutFrame(frame({ width: 1392, height: 760 }));
  assert.deepStrictEqual([desk.layout, desk.dock, desk.size, desk.rail, desk.bar], ['beside', 'side', 760, 44, 0]);
  assert.strictEqual(desk.panelHeight, 760);
  assert.strictEqual(desk.height, 760);
  const narrow = R.layoutFrame(frame({ width: 900, height: 600 }));
  assert.deepStrictEqual([narrow.layout, narrow.dock, narrow.size], ['beside', 'side', 900 - 44 - panel], 'the width is the limit');
  // Hiding Details gives the square the panel's width, up to H.
  const hidden = R.layoutFrame(frame({ width: 900, height: 600, panelShown: false }));
  assert.deepStrictEqual([hidden.layout, hidden.size, hidden.panelShown], ['beside', 600, false]);
});

test('Beside with a very large square holds the bar over the corners, and the rail is what the other places use', () => {
  const wide = R.layoutFrame(frame({ width: 2500, height: 1300 }));
  assert.deepStrictEqual([wide.layout, wide.dock, wide.size, wide.rail], ['beside', 'over', 1300, 0]);
  // With the bar over the corners the panel takes the width, and no rail takes any: the square is min(H, W - P).
  const limited = R.layoutFrame(frame({ width: 1700, height: 1400 }));
  assert.deepStrictEqual([limited.layout, limited.dock, limited.size], ['beside', 'over', 1700 - 22 * 16 - 16]);
  // The same frame a little narrower cannot hold it over the corners, so the bar is a rail, which takes its width from the square.
  const railed = R.layoutFrame(frame({ width: 1400, height: 1150 }));
  assert.deepStrictEqual([railed.layout, railed.dock, railed.size], ['beside', 'side', 1400 - 44 - 22 * 16 - 16]);
});

test('Drawer: the square takes the room and the panel is a drawer over its right side', () => {
  const drawer = R.layoutFrame(frame({ width: 700, height: 400 }));
  assert.deepStrictEqual([drawer.layout, drawer.dock, drawer.size, drawer.rail, drawer.panelShown], ['drawer', 'side', 400, 88, false], 'a Drawer starts hidden');
  assert.strictEqual(drawer.height, 400);
  assert.strictEqual(R.layoutFrame(frame({ width: 700, height: 400, panelShown: true })).panelShown, true);
  assert.strictEqual(R.layoutFrame(frame({ width: 700, height: 400, panelShown: true })).size, 400, 'the drawer covers the square, it takes no width');
});

test('the square is a whole number of pixels and never less than min(240 px, W): a short frame scrolls', () => {
  const short = R.layoutFrame(frame({ width: 756, height: 0 }));
  assert.strictEqual(short.size, 240);
  assert.strictEqual(short.height, 240, 'the frame is as tall as its square');
  assert.strictEqual(R.layoutFrame(frame({ width: 200, height: 500 })).size, 200, 'a frame under 240 px wide takes its width');
  assert.strictEqual(R.layoutFrame(frame({ width: 1000.7, height: 900.9 })).size % 1, 0);
  assert.strictEqual(R.layoutFrame(frame({ width: 1392, height: 760.9 })).size, 760);
});

test('the layout never depends on which states are present: it takes the words of the page, not its counts', () => {
  const a = R.layoutFrame(frame({ width: 1392, height: 760, words: SESSION_WORDS }));
  const b = R.layoutFrame(frame({ width: 1392, height: 760, words: SESSION_WORDS.slice() }));
  assert.deepStrictEqual(a, b);
  const work = R.layoutFrame(frame({ width: 1392, height: 760, words: R.READOUT.work.map((s) => s[1]), controls: 3 }));
  assert.strictEqual(work.layout, a.layout);
  assert.strictEqual(work.size, a.size);
});

test('a layout that is no square larger than the frame lets no part of the bar lie on the circle', () => {
  for (let width = 300; width <= 2600; width += 37) {
    for (const height of [0, 210, 390, 600, 760, 900, 1200, 1500]) {
      for (const coarse of [false, true]) {
        const fit = R.layoutFrame(frame({ width, height, coarse }));
        assert.ok(fit.size >= Math.min(240, width) && fit.size % 1 === 0, JSON.stringify([width, height, fit]));
        if (fit.dock === 'over') {
          assert.ok(fit.size >= R.BAR_OVER && fit.bar === 0 && fit.rail === 0, JSON.stringify([width, height, fit]));
          assert.ok(R.cornersHold(fit.size, R.barModel(coarse, SESSION_WORDS, 4)), JSON.stringify([width, height, fit]));
        } else {
          if (fit.dock === 'top') assert.strictEqual(fit.bar, R.barThickness(coarse), 'a row is one line, B tall');
          else assert.strictEqual(fit.rail, fit.columns * R.barThickness(coarse), 'a rail is B a column');
          // A rail of one column holds the controls and every count, or a second column would cost the square or the layout.
          if (fit.dock === 'side' && fit.columns === 1 && !R.railHolds(fit.size, R.barModel(coarse, SESSION_WORDS, 4))) {
            const two = R.layoutFrame(frame({ width: width - R.barThickness(coarse), height, coarse, panelShown: fit.panelShown }));
            assert.ok(two.size < fit.size || two.layout !== fit.layout || two.dock !== 'side', JSON.stringify([width, height, coarse, fit, two]));
          }
          assert.strictEqual(fit.dock === 'top' ? fit.rail : fit.bar, 0);
          assert.strictEqual(fit.dock === 'top', fit.layout === 'below', 'a row above in Below, a rail beside or in a drawer');
        }
      }
    }
  }
});

test('a drawer starts beneath the bar and ends 8 px above the square, wherever the options are', () => {
  assert.deepStrictEqual(R.drawerSpan(700, 'over', 48), { top: 56, height: 700 - 56 - 8 }, 'B + 8 px below the top when the bar is over the corners');
  assert.deepStrictEqual(R.drawerSpan(400, 'side', 48), { top: 8, height: 400 - 8 - 8 }, '8 px below the top beside a rail');
  assert.deepStrictEqual(R.drawerSpan(400, 'side', 48, 120), { top: 8, height: 384 }, 'the open options cover it and do not move it');
  assert.strictEqual(R.drawerSpan(10, 'side', 48).height, 0, 'never negative');
});

test('the open options fill the square, clear of the controls over the corners, 8 px from its top and bottom', () => {
  assert.deepStrictEqual(R.optionsSpan(480, 'top', 56), { top: 8, height: 464 }, 'under a row: the whole square less 8 px at each end');
  assert.deepStrictEqual(R.optionsSpan(400, 'side', 48), { top: 8, height: 384 }, 'beside a rail');
  assert.deepStrictEqual(R.optionsSpan(700, 'over', 48), { top: 56, height: 636 }, 'over the corners: from B + 8 px, under the controls');
  assert.strictEqual(R.optionsSpan(10, 'top', 48).height, 0, 'never negative');
});

// --- the bar's place keeps itself: the corners hold on until they fail and are taken back with room to spare ---

// smallest is the smallest square whose corners hold the bar clear, for the model of the given words and controls.
function smallest(words, controls, coarse) {
  const model = R.barModel(!!coarse, words, controls);
  for (let side = R.BAR_OVER; side < 4000; side++) if (R.cornersHold(side, model)) return side;
  throw new Error('no square holds the bar');
}

test('the bar leaves the corners as soon as they fail and returns only with BAR_RETURN px of the square to spare', () => {
  const T = smallest(SESSION_WORDS, 4);
  assert.ok(R.BAR_RETURN > 52, 'more than a banner is tall');
  // A Beside frame on a wide window: the square is min(H, W - P), so H sets it.
  const at = (height, dock) => R.layoutFrame(frame({ width: 2560, height, dock }));
  // With no memory, or the corners as the last place, the rule is the plain one.
  for (const dock of [undefined, 'over']) {
    assert.deepStrictEqual([at(T, dock).dock, at(T, dock).size], ['over', T]);
    assert.strictEqual(at(T - 1, dock).dock, 'side', 'one px under, the corners are left');
  }
  // From a rail or a row, the corners are taken back only when they hold on a square BAR_RETURN px smaller.
  for (const dock of ['side', 'top']) {
    assert.strictEqual(at(T, dock).dock, 'side', 'a square that holds the bar is not enough to go back');
    assert.strictEqual(at(T + R.BAR_RETURN - 1, dock).dock, 'side');
    assert.strictEqual(at(T + R.BAR_RETURN, dock).dock, 'over');
    assert.strictEqual(at(T - 1, dock).dock, 'side');
  }
});

test('a banner appearing and going does not move the bar, and a large change of room does', () => {
  const T = smallest(SESSION_WORDS, 4), banner = 52;
  const place = (height, dock) => R.layoutFrame(frame({ width: 2560, height, dock })).dock;
  // The review's case: the corners hold with 19 px to spare, and a banner takes 52.
  for (const spare of [0, 1, 19, 51, 52, 63]) {
    const open = T + spare;
    let dock = place(open, undefined);
    assert.strictEqual(dock, 'over', 'the corners hold at ' + open);
    for (let round = 0; round < 3; round++) {
      const withBanner = place(open - banner, dock);
      assert.strictEqual(withBanner, spare >= banner ? 'over' : 'side', 'a banner under ' + open);
      const gone = place(open, withBanner);
      assert.strictEqual(gone, withBanner, 'the banner going leaves the bar where it was (spare ' + spare + ')');
      dock = gone;
    }
  }
  // A real change of room moves it: 200 px more or less.
  assert.strictEqual(place(T + 200, 'side'), 'over');
  assert.strictEqual(place(T - 200, 'over'), 'side');
  // A narrower window moves it too (Below: the square is the width).
  assert.strictEqual(R.layoutFrame(frame({ width: T + 200, height: T + 200, dock: 'top' })).dock, 'over');
  assert.strictEqual(R.layoutFrame(frame({ width: T - 200, height: T + 200, dock: 'over' })).dock, 'top');
});

test('the bar never changes place on its own: the place of the rule is a fixed point at every size', () => {
  for (const words of [SESSION_WORDS, R.READOUT.work.map((s) => s[1])]) {
    for (let width = 300; width <= 2800; width += 29) {
      for (const height of [0, 210, 390, 600, 900, 1100, 1300, 1500, 2000]) {
        for (const first of [undefined, 'over', 'top', 'side']) {
          const once = R.layoutFrame(frame({ width, height, words, dock: first }));
          const twice = R.layoutFrame(frame({ width, height, words, dock: once.dock }));
          assert.strictEqual(twice.dock, once.dock, JSON.stringify([width, height, first, once.dock]));
          assert.strictEqual(twice.layout, once.layout);
          assert.strictEqual(twice.size, once.size);
        }
      }
    }
  }
});

test('the place with a memory is still a place the corners hold, or a row or a rail', () => {
  for (let width = 300; width <= 2800; width += 31) {
    for (const height of [0, 390, 900, 1300, 2000]) {
      for (const dock of ['over', 'top', 'side']) {
        const fit = R.layoutFrame(frame({ width, height, dock }));
        if (fit.dock === 'over') {
          assert.ok(R.cornersHold(fit.size, R.barModel(false, SESSION_WORDS, 4)), JSON.stringify([width, height, dock, fit]));
          assert.ok(fit.bar === 0 && fit.rail === 0);
        } else {
          assert.strictEqual(fit.dock === 'top' ? fit.bar : fit.rail, fit.dock === 'top' ? 44 : 44 * fit.columns);
        }
      }
    }
  }
});

test("the panel's head counts what the scope shows, and says what the filters hide", () => {
  const sessions = (over) => Object.assign({ count: 8, noun: ['session', 'sessions'], sectors: 2, sectorNoun: ['machine', 'machines'], total: 8, extras: [] }, over);
  assert.deepStrictEqual(R.panelHead(sessions()), { title: '8 sessions · 2 machines', sub: '' });
  assert.deepStrictEqual(R.panelHead(sessions({ count: 1, sectors: 1, total: 1 })), { title: '1 session · 1 machine', sub: '' });
  assert.deepStrictEqual(R.panelHead(sessions({ count: 0, sectors: 0, sectorNoun: ['project', 'projects'] })), { title: '0 sessions · 0 projects', sub: '0 of 8 shown' });
  assert.strictEqual(R.panelHead(sessions({ count: 3, extras: ['2 coordinators', '1 paused', 'Hands off'] })).sub, '2 coordinators · 1 paused · Hands off · 3 of 8 shown');
  assert.strictEqual(R.panelHead(sessions({ extras: ['', '1 paused', ''] })).sub, '1 paused');
  assert.strictEqual(R.panelHead(sessions({ count: 3, total: undefined })).sub, '', 'no total: no shown part');
  assert.strictEqual(R.countWords(1, 'item', 'items'), '1 item');
  assert.strictEqual(R.countWords(0, 'item', 'items'), '0 items');
});

test('a session needs attention when it waits, is blocked, or is in trouble, and never once it ended', () => {
  const got = (s) => { const a = R.sessionAttention(s); return a && [a.reason, a.rank, a.tone]; };
  assert.deepStrictEqual(got({ state: 'waiting_for_input' }), ['Waiting for input', 0, 'warn']);
  assert.deepStrictEqual(got({ state: 'working', work_state: 'blocked' }), ['Blocked', 1, 'warn']);
  assert.deepStrictEqual(got({ state: 'working', unreachable: true }), ['Unreachable', 2, 'bad']);
  assert.deepStrictEqual(got({ state: 'waiting_for_input', unreachable: true }), ['Unreachable', 2, 'bad'], 'one row, the worse reason');
  assert.deepStrictEqual(got({ state: 'working', stalled: true }), ['Stalled', 3, 'bad']);
  assert.deepStrictEqual(got({ state: 'failed' }), ['Failed', 4, 'bad']);
  assert.strictEqual(got({ state: 'ended', unreachable: true }), null);
  for (const state of ['working', 'idle', 'starting']) assert.strictEqual(got({ state }), null, state);
  assert.deepStrictEqual(got({ state: 'waiting_for_input', work_state: 'done' }), ['Waiting for input', 0, 'warn']);
});

test("Needs attention goes by rank, then in the keyboard's order, at most twenty", () => {
  const b = (id, rank) => ({ id, attention: 'x', attentionRank: rank });
  assert.deepStrictEqual(R.attentionList([{ id: 'none' }, b('a', 2), b('b', 0), b('c', 0), b('d', 1)]).rows.map(x => x.id), ['b', 'c', 'd', 'a']);
  assert.deepStrictEqual(R.attentionList([b('late', undefined), b('four', 4)]).rows.map(x => x.id), ['four', 'late'], 'a missing rank sorts last');
  const many = Array.from({ length: 25 }, (_, i) => b('s' + i, 0));
  const list = R.attentionList(many, R.ATTENTION_CAP);
  assert.strictEqual(list.rows.length, 20);
  assert.strictEqual(list.more, 5);
  assert.deepStrictEqual(list.rows.map(x => x.id), many.slice(0, 20).map(x => x.id));
  assert.deepStrictEqual(R.attentionList([]), { rows: [], more: 0 });
  assert.deepStrictEqual(R.attentionList(many, 0), { rows: [], more: 25 });
  assert.deepStrictEqual(R.attentionList([b('a', 0), b('b', 1)], 20, { a: true }).rows.map(x => x.id), ['b'], 'a blip the owner rows list is left out');
});

test("a Needs attention row's signature follows what it shows and ignores placement and callbacks", () => {
  const base = () => ({ id: 'x', label: 'x', sub: 's', attention: 'Blocked', attentionTone: 'warn', tone: 'warn', ring: '', marks: ['#fff'], context: { fraction: 0.5, hot: false },
    roleInfo: { role: 'worker' }, shape: 'circle', paused: false, angle: 1, r: 0.4, card() {}, actions() {}, satellite: false, size: 4 });
  const sig = R.attentionSignature(base());
  for (const [k, v] of [['angle', 2], ['r', 0.9], ['card', () => 1], ['actions', () => 2], ['satellite', true], ['size', 9]]) {
    assert.strictEqual(R.attentionSignature(Object.assign(base(), { [k]: v })), sig, k + ' is placement or a callback');
  }
  for (const [k, v] of [['label', 'y'], ['sub', 't'], ['attention', 'Failed'], ['attentionTone', 'bad'], ['tone', 'bad'], ['ring', '#000'], ['marks', ['#000']],
    ['context', { fraction: 0.6, hot: false }], ['roleInfo', { role: 'coordinator', coordinator: true }], ['shape', 'square'], ['paused', true]]) {
    assert.notStrictEqual(R.attentionSignature(Object.assign(base(), { [k]: v })), sig, k + ' is shown');
  }
});

test("a row's glyph is its role's shape at its uncrowded size", () => {
  const glyph = R.attentionGlyph({ id: 'x', tone: 'ok', roleInfo: { role: 'reviewer' }, shape: 'circle', ring: '#fff', marks: ['#000'], context: { fraction: 1 }, paused: true,
    satellite: true, group: 3, size: 9, parent: 'p' });
  assert.deepStrictEqual(Object.keys(glyph).sort(), ['context', 'id', 'marks', 'paused', 'ring', 'roleInfo', 'shape', 'tone']);
  assert.strictEqual(R.blipKind(R.attentionGlyph({ satellite: true, roleInfo: { role: 'reviewer' } })), 'hex');
});

test("the inbox's and the approvals' counts are the owner's rows", () => {
  assert.deepStrictEqual(R.inboxRows(0, 0), []);
  assert.deepStrictEqual(R.inboxRows(1, 0), [{ key: 'inbox', badge: 'Inbox', href: '#/inbox', text: '1 message waits for your answer' }]);
  assert.deepStrictEqual(R.inboxRows(2, 3).map(r => [r.key, r.href, r.text]), [
    ['inbox', '#/inbox', '2 messages wait for your answer'], ['approvals', '#/approvals', '3 launches wait for your approval']]);
  assert.strictEqual(R.inboxRows(0, 1)[0].text, '1 launch waits for your approval');
  // A request that waits on the owner has no inbox message unless approvals_in_inbox is on: it has its own row.
  assert.deepStrictEqual(R.inboxRows(0, 0, 1), [{ key: 'requests', badge: 'Approvals', href: '#/approvals', text: '1 request waits for your answer' }]);
  assert.deepStrictEqual(R.inboxRows(1, 2, 3).map(r => [r.key, r.text]), [
    ['inbox', '1 message waits for your answer'], ['approvals', '2 launches wait for your approval'], ['requests', '3 requests wait for your answer']]);
  assert.deepStrictEqual(R.inboxRows(0, 0, 0), []);
});

test('the attention control names the rows of Needs attention', () => {
  assert.strictEqual(R.attentionLabel(1), '1 needs your attention');
  assert.strictEqual(R.attentionLabel(3), '3 need your attention');
  assert.strictEqual(R.attentionLabel(0), 'Nothing needs your attention');
});

test('the attention control is dim at 0, plain while a row shows and amber while rows wait off screen', () => {
  assert.strictEqual(R.attentionState(0, false), 'none');
  assert.strictEqual(R.attentionState(0, true), 'none');
  assert.strictEqual(R.attentionState(2, true), 'shown');
  assert.strictEqual(R.attentionState(2, false), 'waiting');
});

// oldLightSet is lightSet as X70 first wrote it (quadratic on a reverse-ordered chain), kept to check the linear one.
function oldLightSet(blips, id) {
  const b = blips.find((o) => o.id === id);
  if (!b || R.blipKind(b) !== 'station') return null;
  const set = new Set([id]);
  blips.forEach((o) => { if ((b.project && o.project === b.project) || (o.team || []).indexOf(id) >= 0) set.add(o.id); });
  for (let grew = true; grew;) {
    grew = false;
    blips.forEach((o) => { if (o.parent && !set.has(o.id) && set.has(o.parent)) { set.add(o.id); grew = true; } });
  }
  return set;
}

test('the linear light lights what the first one did, on the fixture and on random teams', () => {
  const coord = { coordinator: true }, worker = { role: 'worker' };
  const ids = (set) => set && [...set].sort();
  const fixture = [
    { id: 'c1', roleInfo: coord, project: 'alpha' },
    { id: 'planner', roleInfo: { role: 'planner' }, project: 'alpha', team: ['old-c1'] },
    { id: 'owned', roleInfo: worker, project: 'alpha', team: [] },
    { id: 'linked', roleInfo: worker, project: 'beta', team: ['c1'] },
    { id: 'sat', roleInfo: worker, satellite: true, parent: 'linked', project: 'beta' },
    { id: 'deep', roleInfo: worker, satellite: true, parent: 'sat', project: '' },
    { id: 'c2', roleInfo: coord, project: 'beta' },
    { id: 'other', roleInfo: worker, project: 'beta', team: ['c2'] },
    { id: 'lone', roleInfo: coord, project: 'gamma' },
    { id: 'noproject', roleInfo: coord, project: '' },
    { id: 'stray', roleInfo: worker, project: '', team: [] },
  ];
  // A seeded generator, so that a failure repeats.
  let seed = 7;
  const rand = (n) => { seed = (seed * 1103515245 + 12345) % 2147483648; return seed % n; };
  const lists = [fixture];
  for (let k = 0; k < 50; k++) {
    const list = [];
    for (let i = 0; i < 40; i++) {
      const id = 'b' + i, kind = rand(4);
      list.push({ id, roleInfo: kind === 0 ? coord : worker, project: ['', 'alpha', 'beta'][rand(3)],
        team: rand(2) ? ['b' + rand(40)] : [], parent: kind === 3 ? 'b' + rand(40) : undefined, satellite: kind === 3 });
    }
    lists.push(list);
  }
  lists.forEach((list) => {
    const index = R.lightIndex(list);
    list.concat([{ id: 'missing' }]).forEach((b) => {
      assert.deepStrictEqual(ids(R.lightSet(list, b.id)), ids(oldLightSet(list, b.id)), b.id);
      assert.deepStrictEqual(ids(R.lightSet(list, b.id, index)), ids(oldLightSet(list, b.id)), b.id + ' with an index');
    });
  });
});

test('a coordinator lights a reverse-ordered chain of 1,000 nested sessions in linear work', () => {
  // The coordinator comes last and each session's parent comes after it, so the first light admitted one a pass.
  // Each blip counts the fields read from it, a measure of the work that no load on the machine changes.
  let reads = 0;
  const count = (o) => new Proxy(o, { get(t, k) { reads++; return t[k]; } });
  const n = 1000, blips = [];
  for (let i = n - 1; i >= 1; i--) blips.push(count({ id: 's' + i, roleInfo: { role: 'worker' }, satellite: true, parent: i === 1 ? 'c' : 's' + (i - 1), project: '' }));
  blips.push(count({ id: 'c', roleInfo: { coordinator: true }, project: 'alpha' }));
  const set = R.lightSet(blips, 'c');
  assert.strictEqual(set.size, n);
  assert.ok(reads < 20 * n, reads + ' reads for ' + n + ' blips');
  reads = 0;
  oldLightSet(blips, 'c');
  assert.ok(reads > 100 * n, 'the first light read ' + reads + ': the bound would catch it');
});

test('a session\'s active subagents are moons round its disc, which the disc and its satellites\' orbit make room for', () => {
  const worker = { id: 'lane-w', tone: 'ok', ring: '#88f', marks: ['#d97757'] };
  const own = R.blipReach(worker, false);
  const mooned = Object.assign({}, worker, { moons: 3 });
  const reach = R.blipReach(mooned, false);
  assert.ok(Math.abs(reach - (own + 2.6 + R.MOON_SIZE + 0.5)) < 1e-9, 'the disc reaches round the moons: ' + reach);
  assert.ok(R.orbit(mooned, 1, false) > R.orbit(worker, 1, false), 'satellites orbit outside the moons');
  assert.ok(R.extentOf(mooned, false) >= reach, 'the extent covers the moons');
  assert.ok(R.MOON_SIZE < 2.4, 'a moon is smaller than a satellite');

  const points = R.moonPoints(mooned, false, 0, false);
  assert.strictEqual(points.length, 3);
  points.forEach((p) => assert.ok(Math.abs(Math.hypot(p.x, p.y) - (own + 2.6)) < 1e-9, 'each moon on its circle'));
  const spread = Math.hypot(points[0].x - points[1].x, points[0].y - points[1].y);
  assert.ok(Math.abs(spread - 2 * (own + 2.6) * Math.sin(Math.PI / 3)) < 1e-9, 'spread evenly');
  assert.deepStrictEqual(R.moonPoints(mooned, false, 5000, false), points, 'still without motion');
  assert.notDeepStrictEqual(R.moonPoints(mooned, false, 3000, true), points, 'turning with motion');
  assert.strictEqual(R.moonPoints(Object.assign({}, worker, { moons: 40 }), false, 0, false).length, R.MAX_MOONS, 'at most eight drawn');
  assert.strictEqual(R.moonPoints(worker, false, 0, false).length, 0, 'no subagent, no moon');
  assert.strictEqual(R.moonPoints({ id: 'n', satellite: true, tone: 'ok', moons: 2 }, false, 0, false).length, 0, 'a satellite has none');
  assert.strictEqual(R.moonPoints({ id: 'g', group: 4, tone: 'ok', moons: 2 }, false, 0, false).length, 0, 'a group has none');
  const station = { id: 'c', tone: 'ok', ring: '#88f', roleInfo: { role: 'coordinator', coordinator: true }, moons: 1 };
  assert.ok(R.blipReach(station, false) > R.blipReach(Object.assign({}, station, { moons: 0 }), false), 'a coordinator\'s moons ride outside its beacon');

  const g = pen();
  const drawn = R.drawBlip(g, mooned, 10, 20, { col: COL, alpha: 1 });
  const dots = g.calls.filter((c) => c.op === 'arc' && c.args[2] === R.MOON_SIZE);
  assert.strictEqual(dots.length, 3, 'three moons drawn');
  dots.forEach((d, i) => {
    assert.ok(Math.abs(d.args[0] - (10 + points[i].x)) < 1e-9 && Math.abs(d.args[1] - (20 + points[i].y)) < 1e-9, 'where moonPoints says');
  });
  assert.ok(drawn >= reach - 1e-9, 'the reach a label clears covers the moons');
});

test('the budget guard flags windows as owner rows after the inbox and approvals, linked to Usage', () => {
  assert.deepStrictEqual(R.guardRows(null), []);
  const rows = R.guardRows([
    { provider: 'claude', window: 'weekly', machine: 'alpha', level: 'hard', ahead: false, used_pct: 95.4, even_pct: 60 },
    { provider: 'codex', window: 'five_hour', machine: 'beta', level: 'soft', ahead: false, used_pct: 75, even_pct: 90 },
    { provider: 'claude', window: 'five_hour', machine: 'alpha', level: 'soft', ahead: true, used_pct: 40, even_pct: 20.4 },
  ]);
  assert.deepStrictEqual(rows.map(r => [r.key, r.badge, r.href, r.text]), [
    ['guard:alpha:claude:weekly', 'Budget', '#/usage', 'Claude weekly window on alpha is past the hard threshold at 95%'],
    ['guard:beta:codex:five_hour', 'Budget', '#/usage', 'Codex five hour window on beta is past the soft threshold at 75%'],
    ['guard:alpha:claude:five_hour', 'Budget', '#/usage', 'Claude five hour window on alpha is ahead of pace at 40% (pace 20%)'],
  ]);
});

test('a sector name curves along the circle, centred on its middle, each glyph on the circle and turned to it', () => {
  const widths = [6, 6, 6, 6, 6], gap = 1, at = 200, C = 250, mid = -Math.PI / 2;
  const arc = R.arcGlyphs(widths, gap, mid, at, C, C);
  assert.strictEqual(arc.length, 34);
  assert.strictEqual(arc.lower, false);
  assert.strictEqual(arc.glyphs.length, 5);
  arc.glyphs.forEach((q, i) => {
    assert.ok(Math.abs(Math.hypot(q.x - C, q.y - C) - at) < 1e-9, 'glyph ' + i + ' sits on the circle');
    assert.ok(Math.abs(q.turn - (q.a + Math.PI / 2)) < 1e-12, 'glyph ' + i + ' turns to the tangent');
    if (i) assert.ok(Math.abs((q.a - arc.glyphs[i - 1].a) * at - 7) < 1e-9, 'one width and the gap along the circle between two glyphs');
  });
  assert.ok(Math.abs(arc.glyphs[2].a - mid) < 1e-12, 'the middle glyph is at the middle bearing');
  assert.ok(Math.abs(arc.glyphs[0].a - mid + (arc.glyphs[4].a - mid)) < 1e-12, 'the run is centred on the middle bearing');
  assert.ok(arc.glyphs[0].x < arc.glyphs[4].x && arc.glyphs[0].y > arc.glyphs[2].y, 'at the top it reads left to right, bending down at both ends');
});

test('a name on the lower half runs anticlockwise along the inside of its arc, never upside down', () => {
  const widths = [7, 7, 7], C = 250, at = 200;
  const arc = R.arcGlyphs(widths, 1, Math.PI / 2, at, C, C);
  assert.strictEqual(arc.lower, true);
  assert.ok(arc.glyphs[0].a > arc.glyphs[1].a && arc.glyphs[1].a > arc.glyphs[2].a, 'anticlockwise');
  assert.ok(arc.glyphs[0].x < arc.glyphs[2].x, 'left to right at the bottom');
  assert.ok(arc.glyphs[0].y < arc.glyphs[1].y, 'bending up at both ends, along the inside of the arc');
  arc.glyphs.forEach((q) => assert.ok(Math.abs(q.turn - (q.a - Math.PI / 2)) < 1e-12));
  // Round the whole circle: the middle glyph stands upright or on its side, and the run reads in its own direction.
  for (let deg = -180; deg < 180; deg += 7.5) {
    const mid = deg * Math.PI / 180;
    if (Math.abs(Math.sin(mid)) < 0.05) continue;
    const run = R.arcGlyphs([6, 6, 6, 6, 6], 1, mid, at, C, C), q = run.glyphs[2], first = run.glyphs[0], last = run.glyphs[4];
    assert.ok(Math.cos(q.turn) > 0, deg + '°: never upside down');
    assert.ok((last.x - first.x) * Math.cos(q.turn) + (last.y - first.y) * Math.sin(q.turn) > 0, deg + '°: reads from its first glyph to its last');
    assert.strictEqual(run.lower, Math.sin(mid) > 0.01, deg + '°: the lower half is below the centre');
  }
});

test('glyph widths are measured once per font and character', () => {
  const asked = [];
  const ctx = { font: 'mono', measureText(ch) { asked.push(this.font + ':' + ch); return { width: this.font === 'mono' ? 6 : 8 }; } };
  const cache = Object.create(null);
  assert.deepStrictEqual(R.glyphWidths(ctx, 'ALPHA', cache), [6, 6, 6, 6, 6]);
  assert.deepStrictEqual(R.glyphWidths(ctx, 'ALPHA · 3…', cache), [6, 6, 6, 6, 6, 6, 6, 6, 6, 6]);
  assert.deepStrictEqual(asked, ['mono:A', 'mono:L', 'mono:P', 'mono:H', 'mono: ', 'mono:·', 'mono:3', 'mono:…']);
  ctx.font = 'wide';
  assert.deepStrictEqual(R.glyphWidths(ctx, 'AA', cache), [8, 8]);
  assert.strictEqual(asked[asked.length - 1], 'wide:A', 'another font is measured again');
  assert.strictEqual(asked.length, 9);
});

test("a turned glyph's box holds its turned corners", () => {
  const flat = R.glyphBox(100, 50, 6, 14, 0);
  assert.deepStrictEqual(flat, { x: 97, y: 43, w: 6, h: 14 });
  const side = R.glyphBox(100, 50, 6, 14, Math.PI / 2);
  assert.ok(Math.abs(side.w - 14) < 1e-9 && Math.abs(side.h - 6) < 1e-9);
  const slant = R.glyphBox(0, 0, 10, 10, Math.PI / 4);
  assert.ok(Math.abs(slant.w - 10 * Math.SQRT2) < 1e-9 && Math.abs(slant.x + 5 * Math.SQRT2) < 1e-9);
});

test('the zoom steps through 1x to 4x, and its view is a clamped transform of the scope', () => {
  assert.deepStrictEqual(R.ZOOM_STEPS, [1, 1.5, 2, 3, 4]);
  assert.strictEqual(R.zoomStep(1, 1), 1.5);
  assert.strictEqual(R.zoomStep(1.7, 1), 2);
  assert.strictEqual(R.zoomStep(4, 1), 4);
  assert.strictEqual(R.zoomStep(2.5, -1), 2);
  assert.strictEqual(R.zoomStep(1.5, -1), 1);
  assert.strictEqual(R.zoomStep(1, -1), 1);
  // The pan keeps the zoomed square over the square: at most side/2 × (z − 1) either way, none at 1x.
  assert.deepStrictEqual(R.clampView({ z: 2, x: 500, y: -500 }, 400), { z: 2, x: 200, y: -200 });
  assert.deepStrictEqual(R.clampView({ z: 1, x: 30, y: 30 }, 400), { z: 1, x: 0, y: 0 });
  assert.deepStrictEqual(R.clampView({ z: 9, x: 0, y: 0 }, 400), { z: 4, x: 0, y: 0 });
  assert.deepStrictEqual(R.clampView({ z: 0.5, x: 0, y: 0 }, 400), { z: 1, x: 0, y: 0 });
  // Zooming about a point keeps that point of the scope where it is on the screen.
  const side = 400, view = R.zoomAbout({ z: 1, x: 0, y: 0 }, side, 2, 300, 120);
  const under = R.scopePoint(view, side, 300, 120);
  assert.ok(Math.abs(under.x - 300) < 1e-9 && Math.abs(under.y - 120) < 1e-9);
  const back = R.viewPoint(view, side, under.x, under.y);
  assert.ok(Math.abs(back.x - 300) < 1e-9 && Math.abs(back.y - 120) < 1e-9);
  // The centre of a view zoomed about the centre stays the centre.
  assert.deepStrictEqual(R.zoomAbout({ z: 1, x: 0, y: 0 }, side, 3, 200, 200), { z: 3, x: 0, y: 0 });
  // A zoom near an edge is clamped so that the scope does not leave the square.
  const edge = R.zoomAbout({ z: 1, x: 0, y: 0 }, side, 4, 0, 0);
  assert.deepStrictEqual(edge, { z: 4, x: 600, y: 600 });
  // The controls: a row of round buttons in the bottom-left corner, 10 px in, of three while zoomed and two at 1x, 24 px
  // across and 8 px apart (28 px, 16 px apart for a coarse pointer), so that their 32 px (44 px) hit areas meet.
  assert.deepStrictEqual(R.zoomRect(400, false, 3), { x: 10, y: 400 - 10 - 24, w: 3 * 24 + 2 * 8, h: 24 });
  assert.deepStrictEqual(R.zoomRect(400, true, 3), { x: 10, y: 400 - 10 - 28, w: 3 * 28 + 2 * 16, h: 28 });
  assert.deepStrictEqual(R.zoomRect(400, false, 2), { x: 10, y: 400 - 10 - 24, w: 56, h: 24 });
  assert.deepStrictEqual(R.zoomRect(400, true, 2), { x: 10, y: 400 - 10 - 28, w: 72, h: 28 });
  // Where they go: the corner for a fine pointer; a coarse one has no buttons (owner, G50: pinch and drag).
  assert.strictEqual(R.zoomPlace(false), 'corner');
  assert.strictEqual(R.zoomPlace(true), 'none');
});
