'use strict';
const test = require('node:test');
const assert = require('node:assert');
const X = require('./schedules.js');

const ZONE = 'America/New_York';
// 2026-12-22T03:30:00Z is Monday 2026-12-21 22:30 in New York (UTC-5).
const SLOT = Date.UTC(2026, 11, 22, 3, 30);

function launchAction(over) {
  return Object.assign({ kind: 'launch', machine: 'M1', machine_name: 'beta', project: 'P1', project_slug: 'codeatc', provider: 'codex', mode: 'worktree', prompt: 'Review the PRs' }, over);
}
function sched(action, over) {
  return Object.assign({ id: 'S1', name: 'nightly-review', cron: '30 22 * * 1-5', at: null, time_zone: ZONE, timing_text: 'At 22:30, Monday through Friday', action, paused: false, next_run_at: SLOT, last_run_at: null, last_outcome: null }, over);
}
function draft(over) {
  return Object.assign({ name: 'nightly-review', paused: false, timing: { mode: 'cron', cron: '30 22 * * 1-5', at: '' }, action: { kind: 'launch', request: X.requestFromAction(launchAction()) } }, over);
}

// --- one line per action ---

test('an action in one line, as the spec writes them', () => {
  assert.strictEqual(X.actionSummary({ kind: 'send', to: 'lane:L1', to_handle: 'codeatc-worker-3' }), 'send → handle:codeatc-worker-3');
  assert.strictEqual(X.actionSummary({ kind: 'send', to: 'coordinator:codeatc' }), 'send → coordinator:codeatc');
  assert.strictEqual(X.actionSummary(launchAction()), 'launch Codex on beta in codeatc');
  assert.strictEqual(X.actionSummary(Object.assign(launchAction(), { provider: 'claude' })), 'launch Claude Code on beta in codeatc');
  assert.strictEqual(X.actionSummary({ kind: 'coordinator', project: 'P1', project_slug: 'codeatc' }), 'start the codeatc coordinator');
  assert.strictEqual(X.actionSummary({ kind: 'resume', lane_id: 'L1', handle: 'codeatc-worker-12' }), 'resume codeatc-worker-12');
});

test('the parts name the provider and the project so the list can draw their label and chip', () => {
  assert.deepStrictEqual(X.actionParts(launchAction()), ['launch ', { provider: 'codex' }, ' on beta in ', { project: { id: 'P1', slug: 'codeatc' } }]);
  assert.deepStrictEqual(X.actionParts({ kind: 'coordinator', project: 'P1', project_slug: 'codeatc' }), ['start the ', { project: { id: 'P1', slug: 'codeatc' } }, ' coordinator']);
  assert.deepStrictEqual(X.actionParts({ kind: 'send', to: 'lane:L1', to_handle: 'w3' }), ['send → handle:w3']);
});

test('a list row has no body or prompt; the page facts do', () => {
  const parts = JSON.stringify(X.actionParts(launchAction({ prompt: 'SECRET PROMPT' })));
  assert.ok(!parts.includes('SECRET'));
  const facts = X.actionFacts({ kind: 'send', to: 'lane:L1', to_handle: 'w3', body: 'do the thing', message_kind: 'notice' });
  assert.deepStrictEqual(facts.map((f) => [f.label, f.value]), [['Sends to', 'handle:w3'], ['Message kind', 'notice'], ['Message', 'do the thing']]);
  assert.ok(facts[2].block);
  const c = X.actionFacts({ kind: 'coordinator', project_slug: 'codeatc', prompt: '', if_running: 'send', add_dirs: ['/srv/a'] });
  assert.deepStrictEqual(c.map((f) => [f.label, f.value]), [['Project', 'codeatc'], ['Opening prompt', 'None'], ['If the coordinator is running', 'Send it the prompt'], ['Extra directories', '/srv/a']]);
  const r = X.actionFacts({ kind: 'resume', lane_id: 'L1', handle: 'w12', prompt: 'go on' });
  assert.strictEqual(r[0].href, '#/sessions/L1');
});

// --- times in the console's zone ---

test('times are written in the console zone, not the browser one', () => {
  const now = Date.UTC(2026, 11, 21, 12);
  assert.strictEqual(X.formatWhen(SLOT, ZONE, { now }), 'Mon, Dec 21, 22:30');
  assert.strictEqual(X.formatWhen(SLOT, 'Europe/London', { now }), 'Tue, Dec 22, 03:30');
  assert.strictEqual(X.formatWhen(SLOT, ZONE, { now: Date.UTC(2027, 5, 1) }), 'Mon, Dec 21, 2026, 22:30');
  assert.strictEqual(X.formatWhen(SLOT + 7000, ZONE, { now, seconds: true }), 'Mon, Dec 21, 22:30:07');
  assert.strictEqual(X.formatWhen(null, ZONE), '');
});

test('the Once value is the local date and time in the zone, as the console reads it', () => {
  assert.strictEqual(X.onceValue(SLOT, ZONE), '2026-12-21T22:30');
  assert.strictEqual(X.onceValue(Date.UTC(2026, 11, 24, 14, 0), ZONE), '2026-12-24T09:00');
  assert.strictEqual(X.onceValue(Date.UTC(2026, 11, 24, 5, 0), ZONE), '2026-12-24T00:00', 'midnight is 00, not 24');
  assert.strictEqual(X.onceValue(Date.UTC(2026, 6, 1, 12), 'Europe/London'), '2026-07-01T13:00');
  assert.strictEqual(X.onceValue(null, ZONE), '');
});

test('the next run: in the zone, "paused", or "done" for a once-schedule that ran', () => {
  const now = SLOT - 3 * 3600_000;
  assert.strictEqual(X.nextRunText(sched(launchAction()), ZONE, now), 'Mon, Dec 21, 22:30 (in 3h 0m)');
  assert.strictEqual(X.nextRunText(sched(launchAction(), { paused: true, next_run_at: null }), ZONE, now), 'paused');
  assert.strictEqual(X.nextRunText(sched(launchAction(), { cron: null, at: SLOT, next_run_at: null }), ZONE, now), 'done');
  assert.strictEqual(X.scheduleState(sched(launchAction(), { cron: null, at: SLOT, next_run_at: null })), 'finished');
  assert.strictEqual(X.scheduleState(sched(launchAction(), { paused: true, next_run_at: null })), 'paused');
  assert.strictEqual(X.scheduleState(sched(launchAction())), 'active');
});

test('the timing in words, with the expression or the date under it', () => {
  assert.deepStrictEqual(X.timingLine(sched(launchAction()), ZONE), { text: 'At 22:30, Monday through Friday', detail: '30 22 * * 1-5' });
  const once = sched(launchAction(), { cron: null, at: SLOT, timing_text: 'Once, on Mon Dec 21 at 22:30' });
  assert.deepStrictEqual(X.timingLine(once, ZONE, SLOT), { text: 'Once, on Mon Dec 21 at 22:30', detail: 'Mon, Dec 21, 22:30' });
  // A date in another year than now names its year.
  assert.deepStrictEqual(X.timingLine(once, ZONE, Date.UTC(2027, 0, 1, 12)), { text: 'Once, on Mon Dec 21 at 22:30', detail: 'Mon, Dec 21, 2026, 22:30' });
});

test('the last outcome carries its reason', () => {
  assert.strictEqual(X.lastRunText(sched(launchAction(), { last_outcome: 'skipped', last_reason: 'limit_reached' })), 'skipped · a limit was reached');
  assert.strictEqual(X.lastRunText(sched(launchAction(), { last_outcome: 'done', last_reason: null })), 'done');
  assert.strictEqual(X.lastRunText(sched(launchAction())), 'never ran');
  assert.strictEqual(X.reasonText('conversation_in_use'), 'conversation in use');
  assert.strictEqual(X.outcomeKind('failed'), 'bad');
});

// --- runs ---

test('a run links to the session and the threads it made', () => {
  assert.deepStrictEqual(X.runLinks({ lane_id: '01JF2ABCDEF', message_ids: ['01JF4XYZ123', 'M2'] }).map((l) => l.href),
    ['#/sessions/01JF2ABCDEF', '#/threads/01JF4XYZ123', '#/threads/M2']);
  assert.deepStrictEqual(X.runLinks({ lane_id: null, launch_id: 'LA1', message_ids: [] }), []);
  assert.deepStrictEqual(X.runLinks({ lane_id: null, message_ids: null }), []);
  assert.strictEqual(X.triggerText('manual'), 'Run now');
});

test('a refresh keeps the older pages the reader opened', () => {
  const run = (id) => ({ id });
  assert.deepStrictEqual(X.mergeRuns([run('c'), run('b'), run('a')], [run('d'), run('c')]).map((r) => r.id), ['d', 'c', 'b', 'a']);
  assert.deepStrictEqual(X.mergeRuns(null, [run('a')]).map((r) => r.id), ['a']);
});

// --- the directory's choices ---

test('the send address offers coordinators and sessions by handle, never the owner or a project', () => {
  const dir = {
    projects: [{ slug: 'codeatc', coordinator: 'coordinator:codeatc', broadcast: 'project:codeatc' }],
    sessions: [
      { lane_id: 'L1', name: 'worker three', machine: 'beta', handle: 'codeatc-worker-3', can_receive: true, addresses: ['name:worker three', 'handle:codeatc-worker-3', 'lane:L1'] },
      { lane_id: 'L2', machine: 'alpha', can_receive: false, addresses: ['lane:L2'] },
      { lane_id: 'L3', addresses: [] },
    ],
    owner: 'owner',
  };
  assert.deepStrictEqual(X.addressChoices(dir), [
    ['coordinator:codeatc', 'Coordinator of codeatc'], ['handle:codeatc-worker-3', 'worker three · beta'], ['lane:L2', 'L2 · alpha (cannot receive)'],
  ]);
  assert.deepStrictEqual(X.addressChoices(null), []);
});

test('the resume field offers managed sessions by handle, live and ended, and finds one by handle or lane', () => {
  const sessions = [
    { lane_id: 'L2', handle: 'w2', title: 'two', machine_name: 'beta', state: 'ended', kind: 'managed' },
    { lane_id: 'L1', handle: 'w1', title: 'one', machine_name: 'alpha', state: 'waiting_for_input', kind: 'managed' },
  ];
  assert.deepStrictEqual(X.sessionChoices(sessions), [['w1', 'one · alpha · waiting for input'], ['w2', 'two · beta · ended']]);
  assert.strictEqual(X.findLane(sessions, 'w2').lane_id, 'L2');
  assert.strictEqual(X.findLane(sessions, 'handle:w1').lane_id, 'L1');
  assert.strictEqual(X.findLane(sessions, 'lane:L2').handle, 'w2');
  assert.strictEqual(X.findLane(sessions, 'nope'), null);
  assert.strictEqual(X.findLane(sessions, ' '), null);
});

// --- create ---

test('a create sends the name, one timing, the action with its kind, and paused', () => {
  const body = X.buildCreate(draft({ paused: true }));
  assert.deepStrictEqual(body, {
    name: 'nightly-review', cron: '30 22 * * 1-5', paused: true,
    action: { kind: 'launch', machine: 'beta', project: 'codeatc', provider: 'codex', mode: 'worktree', prompt: 'Review the PRs' },
  });
  const once = X.buildCreate(draft({ timing: { mode: 'at', cron: 'ignored', at: '2026-12-24T09:00' } }));
  assert.strictEqual(once.at, '2026-12-24T09:00');
  assert.ok(!('cron' in once));
  const send = X.buildCreate(draft({ action: { kind: 'send', request: { to: 'handle:w3', body: 'hi', message_kind: 'notice' } } }));
  assert.deepStrictEqual(send.action, { kind: 'send', to: 'handle:w3', body: 'hi', message_kind: 'notice' });
});

test('the browser refuses what the console would, with a message', () => {
  const bad = (d, re) => assert.throws(() => X.buildCreate(d), re);
  bad(draft({ name: 'Nightly' }), /lowercase letters/);
  bad(draft({ name: '-x' }), /lowercase letters/);
  bad(draft({ name: 'a'.repeat(65) }), /lowercase letters/);
  bad(draft({ timing: { mode: 'cron', cron: '  ', at: '' } }), /cron expression/);
  bad(draft({ timing: { mode: 'cron', cron: '0 '.repeat(70), at: '' } }), /at most 128/);
  bad(draft({ timing: { mode: 'at', cron: '', at: '' } }), /date and the time/);
  const send = (r) => draft({ action: { kind: 'send', request: r } });
  bad(send({ to: '', body: 'x' }), /who the message/);
  bad(send({ to: 'owner', body: 'x' }), /not to the owner/);
  bad(send({ to: 'project:codeatc', body: 'x' }), /not to a project/);
  bad(send({ to: 'w3', body: '  ' }), /Write the message/);
  bad(send({ to: 'w3', body: 'é'.repeat(4097) }), /8 KiB/);
  const coordinator = (r) => draft({ action: { kind: 'coordinator', request: r } });
  bad(coordinator({ project: '', if_running: 'skip' }), /project/);
  bad(coordinator({ project: 'p', if_running: 'send', prompt: 'x'.repeat(65 * 1024) }), /64 KiB/);
  assert.doesNotThrow(() => X.buildCreate(coordinator({ project: 'p', if_running: 'skip', prompt: 'x'.repeat(65 * 1024) })));
  const resume = (r) => draft({ action: { kind: 'resume', request: r } });
  bad(resume({ lane: '', if_running: 'skip' }), /session to resume/);
  bad(resume({ lane: 'w1', if_running: 'send' }), /needs a prompt/);
  bad(resume({ lane: 'w1', if_running: 'send', prompt: 'x'.repeat(65 * 1024) }), /64 KiB/);
  bad(draft({ action: { kind: 'launch', request: { machine: '', project: 'p', provider: 'claude' } } }), /machine/);
});

// --- edit ---

test('an edit with nothing changed patches nothing', () => {
  assert.deepStrictEqual(X.buildPatch(sched(launchAction()), draft(), ZONE), {});
});

test('an edit sends the name, the timing and the action fields that changed, and the kind with them', () => {
  const s = sched(launchAction());
  const d = draft({ name: 'morning-review' });
  d.action.request.prompt = 'Review the issues';
  d.action.request.model = 'opus';
  assert.deepStrictEqual(X.buildPatch(s, d, ZONE), { name: 'morning-review', action: { kind: 'launch', prompt: 'Review the issues', model: 'opus' } });
  assert.deepStrictEqual(X.buildPatch(s, draft({ timing: { mode: 'cron', cron: ' 0 9 * * * ', at: '' } }), ZONE), { cron: '0 9 * * *' });
});

test('changing Repeats to Once sends at, which replaces the cron; a once date is compared in the zone', () => {
  const s = sched(launchAction());
  assert.deepStrictEqual(X.buildPatch(s, draft({ timing: { mode: 'at', cron: '', at: '2026-12-24T09:00' } }), ZONE), { at: '2026-12-24T09:00' });
  const once = sched(launchAction(), { cron: null, at: SLOT });
  assert.deepStrictEqual(X.buildPatch(once, draft({ timing: { mode: 'at', cron: '', at: '2026-12-21T22:30' } }), ZONE), {});
  assert.deepStrictEqual(X.buildPatch(once, draft({ timing: { mode: 'at', cron: '', at: '2026-12-21T23:30' } }), ZONE), { at: '2026-12-21T23:30' });
  assert.deepStrictEqual(X.buildPatch(once, draft({ timing: { mode: 'cron', cron: '@daily', at: '' } }), ZONE), { cron: '@daily' });
});

test('a field the form emptied is cleared: null, or an empty list or settings for launch options', () => {
  const s = sched(launchAction({ model: 'opus', add_dirs: ['/srv/a'], codex_config: { project_root_markers: ['go.mod'] } }));
  const d = draft();
  d.action.request = { machine: 'beta', project: 'codeatc', provider: 'codex', mode: 'worktree', prompt: 'Review the PRs' };
  assert.deepStrictEqual(X.buildPatch(s, d, ZONE).action, { kind: 'launch', model: null, add_dirs: [], codex_config: {} });
});

test('a stored action reads back as the form builds it, so a form left alone changes nothing', () => {
  assert.deepStrictEqual(X.requestFromAction({ kind: 'send', to: 'lane:L1', to_handle: 'w3', body: 'hi' }), { to: 'handle:w3', body: 'hi', message_kind: 'instruction' });
  assert.deepStrictEqual(X.requestFromAction({ kind: 'send', to: 'coordinator:P1', body: 'hi', message_kind: 'notice' }), { to: 'coordinator:P1', body: 'hi', message_kind: 'notice' });
  assert.deepStrictEqual(X.requestFromAction({ kind: 'resume', lane_id: 'L1', handle: 'w12' }), { lane: 'w12', if_running: 'skip' });
  assert.deepStrictEqual(X.requestFromAction({ kind: 'coordinator', project: 'P1', project_slug: 'codeatc', prompt: '', if_running: 'send' }), { project: 'codeatc', prompt: '', if_running: 'send' });
  assert.deepStrictEqual(X.requestFromAction({ kind: 'coordinator', project: 'P1', project_slug: 'codeatc' }), { project: 'codeatc', if_running: 'skip' });
  assert.deepStrictEqual(X.requestFromAction(launchAction({ directory: '/srv/x', mode: 'directory' })).directory, '/srv/x');
  assert.strictEqual(X.requestFromAction(launchAction({ mode: undefined })).mode, 'worktree');
});

test('a coordinator prompt moves between absent, empty and written, and an edit says which', () => {
  const s = sched({ kind: 'coordinator', project: 'P1', project_slug: 'codeatc', if_running: 'skip' });
  const d = (request) => draft({ action: { kind: 'coordinator', request } });
  assert.deepStrictEqual(X.buildPatch(s, d({ project: 'codeatc', if_running: 'skip', prompt: '' }), ZONE).action, { kind: 'coordinator', prompt: '' });
  const withPrompt = sched({ kind: 'coordinator', project: 'P1', project_slug: 'codeatc', if_running: 'skip', prompt: 'hello' });
  assert.deepStrictEqual(X.buildPatch(withPrompt, d({ project: 'codeatc', if_running: 'skip' }), ZONE).action, { kind: 'coordinator', prompt: null });
});

test('the kind cannot change on an edit', () => {
  const d = draft({ action: { kind: 'send', request: { to: 'w3', body: 'x', message_kind: 'instruction' } } });
  assert.throws(() => X.buildPatch(sched(launchAction()), d, ZONE), /cannot change/);
});

// --- a refusal under the field it names ---

test('a refusal is shown under the field its words name', () => {
  const e = (code, message, status) => ({ code: code, message: message, status: status || 400 });
  assert.strictEqual(X.errorField(e('name_taken', 'a schedule named nightly-review exists', 409), 'send', 'cron'), 'name');
  assert.strictEqual(X.errorField(e('invalid', 'cron expression has 6 fields; seconds are not allowed'), 'send', 'cron'), 'timing');
  assert.strictEqual(X.errorField(e('invalid', 'time 2026-03-08T02:30 is in a spring-forward gap'), 'send', 'at'), 'timing');
  assert.strictEqual(X.errorField(e('not_found', 'no session with handle w3', 404), 'send', 'cron'), 'send.to');
  assert.strictEqual(X.errorField(e('too_large', 'body is longer than 8 KiB'), 'send', 'cron'), 'send.body');
  assert.strictEqual(X.errorField(e('not_found', 'machine beta not found', 404), 'launch', 'cron'), 'launch.machine');
  assert.strictEqual(X.errorField(e('not_found', 'project codeatc not found', 404), 'launch', 'cron'), 'launch.project');
  assert.strictEqual(X.errorField(e('invalid', 'add_dirs: /x is not a clean path'), 'launch', 'cron'), 'launch.options');
  assert.strictEqual(X.errorField(e('invalid', 'observed session cannot be resumed'), 'resume', 'cron'), 'resume.lane');
  assert.strictEqual(X.errorField(e('too_large', 'prompt too large for if_running send'), 'coordinator', 'cron'), 'coordinator.if_running');
  assert.strictEqual(X.errorField(e('internal', 'something broke', 500), 'launch', 'cron'), null);
  assert.strictEqual(X.errorField(null, 'launch', 'cron'), null);
});

// promptPartCount counts the messages as the console's promptParts (internal/console/schedules/action.go) does; the
// expected counts are what promptParts answers for the same text.
test('a prompt sent to a running session is split into parts as the console splits it', () => {
  const line = 'b'.repeat(4999) + '\n';
  const cases = [
    ['x'.repeat(8192), 1],
    ['a'.repeat(65424), 8],
    ['a'.repeat(65425), 9],
    [line.repeat(12), 12],
    ['€'.repeat(21808), 8],
    ['€'.repeat(21809), 9],
    [('ab€😀\n' + 'z'.repeat(3000)).repeat(20), 10],
  ];
  for (const [text, parts] of cases) assert.strictEqual(X.promptPartCount(text), parts, Buffer.byteLength(text) + ' bytes');
});

test('checkAction refuses a send-if-running prompt the console would split into more than 8 parts', () => {
  for (const kind of ['coordinator', 'resume']) {
    const base = kind === 'coordinator' ? { project: 'p' } : { lane: 'w1' };
    const req = (prompt, ifRunning) => Object.assign({}, base, { if_running: ifRunning, prompt });
    assert.throws(() => X.checkAction(kind, req('a'.repeat(65500), 'send')), /at most 8 messages of 8 KiB \(about 64 KiB\), and this one would take 9/);
    // 60,000 bytes of 5,000-byte lines: under 64 KiB, but a part holds one line, so it takes 12.
    assert.throws(() => X.checkAction(kind, req(('b'.repeat(4999) + '\n').repeat(12), 'send')), /would take 12/);
    assert.doesNotThrow(() => X.checkAction(kind, req('a'.repeat(65424), 'send')));
    assert.doesNotThrow(() => X.checkAction(kind, req('a'.repeat(65500), 'skip')));
  }
});
