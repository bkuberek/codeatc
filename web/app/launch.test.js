'use strict';
const test = require('node:test');
const assert = require('node:assert');
const L = require('./launch.js');

test('the Options section gives add_dirs, and project root markers only for Codex', () => {
  assert.deepStrictEqual(L.optionsBody([' /srv/a ', '', '/srv/b'], '.git, go.mod', 'codex', false),
    { add_dirs: ['/srv/a', '/srv/b'], codex_config: { project_root_markers: ['.git', 'go.mod'] } });
  assert.deepStrictEqual(L.optionsBody(['/srv/a'], '.git', 'claude', false), { add_dirs: ['/srv/a'] });
  assert.deepStrictEqual(L.optionsBody([], '', 'codex', false), {});
});

test('a relaunch or a restart sends empty options, which clear the last ones', () => {
  assert.deepStrictEqual(L.optionsBody([], '', 'codex', true), { add_dirs: [], codex_config: {} });
  assert.deepStrictEqual(L.optionsBody([], '', 'claude', true), { add_dirs: [] });
});

test('the browser refuses the shapes the console refuses, with a message', () => {
  const nine = ['/a', '/b', '/c', '/d', '/e', '/f', '/g', '/h', '/i'];
  for (const [dirs, markers, want] of [
    [['src'], '', /absolute/],
    [['/srv/../etc'], '', /clean/],
    [['/srv/a/'], '', /clean/],
    [['/srv//a'], '', /clean/],
    [['/srv/a\nb'], '', /control/],
    [['/srv/a', '/srv/a'], '', /twice/],
    [nine, '', /At most 8/],
    [[], 'a/b', /not a file or directory name/],
    [[], '..', /not a file or directory name/],
    [[], 'a"b', /not a file or directory name/],
  ]) {
    assert.throws(() => L.optionsBody(dirs, markers, 'codex', false), want, JSON.stringify([dirs, markers]));
  }
  assert.strictEqual(L.dirProblem('/'), '');
});

test('a session page and an approval show the options it had', () => {
  assert.deepStrictEqual(L.optionsFacts({ add_dirs: ['/srv/a', '/srv/b'], codex_config: { project_root_markers: ['.git', 'go.mod'] } }),
    [['Extra directories', '/srv/a, /srv/b'], ['Codex settings', 'project_root_markers = .git, go.mod']]);
  assert.deepStrictEqual(L.optionsFacts(null), [['Extra directories', ''], ['Codex settings', '']]);
});

test('the restart dialog offers to resume, off with the reason, ticked when the project resumes', () => {
  const ended = { kind: 'managed', state: 'ended', provider_session_id: 'c-1', end_reason: 'exited', generation: 2, context_pct: 41.5 };
  const gens = [{ generation: 1, start_reason: 'initial' }, { generation: 2, start_reason: 'relaunch' }];
  assert.deepStrictEqual(L.coordinatorResume(ended, gens, { coordinator_restart_resume: true }),
    { possible: true, reason: '', checked: true, contextPct: 41.5 });
  assert.strictEqual(L.coordinatorResume(ended, gens, { coordinator_restart_resume: false }).checked, false);
  const noID = Object.assign({}, ended, { provider_session_id: null });
  assert.deepStrictEqual(L.coordinatorResume(noID, gens, { coordinator_restart_resume: true }),
    { possible: false, reason: 'no provider session ID', checked: false, contextPct: 41.5 });
  const failed = Object.assign({}, noID, { end_reason: 'launch_failed' });
  const resumed = [{ generation: 1, start_reason: 'initial' }, { generation: 2, start_reason: 'resume' }];
  assert.strictEqual(L.coordinatorResume(failed, resumed, {}).reason, 'the last resume failed');
  assert.strictEqual(L.coordinatorResume(null, [], {}).possible, false);
});

test('the resume notice is the console’s', () => {
  assert.strictEqual(L.resumeNotice(3, 'exited'), 'The console restarted you as generation 3 of this session, resuming your conversation, after the previous one ended (exited). ' +
    'Check your workers with atc_sessions and your messages, then go on where you left off.');
});

test('Resume here shows on an ended observed session with a provider session and a directory, off when it ended dormant', () => {
  const s = { kind: 'observed', state: 'ended', provider_session_id: 'p', cwd: '/home/user/x', end_reason: 'exited' };
  assert.deepStrictEqual(L.resumeHereState(s), { shown: true, reason: '' });
  assert.ok(L.resumeHereState(Object.assign({}, s, { end_reason: 'dormant' })).reason.includes('dormant'));
  for (const off of [{ kind: 'managed' }, { state: 'idle' }, { provider_session_id: '' }, { cwd: null }]) {
    assert.strictEqual(L.resumeHereState(Object.assign({}, s, off)).shown, false, JSON.stringify(off));
  }
});

test('an approval of a relaunch reads Relaunch <handle> as generation <n + 1>', () => {
  assert.strictEqual(L.relaunchApprovalTitle({ handle: 'codeatc-worker-3', generation: 2 }), 'Relaunch codeatc-worker-3 as generation 3');
});

test('effort values follow provider, including its CLI default', function () {
  assert.deepEqual(L.effortValues('claude'), ['low', 'medium', 'high', 'xhigh', 'max']);
  assert.deepEqual(L.effortValues('codex'), ['low', 'medium', 'high', 'xhigh', 'max', 'ultra']);
});

test('coordinator directory follows project machine, console default, checkout fallback and last generation', function () {
  var p = { home_repository_id: 'repo', repositories: [{ id: 'repo', checkouts: [{ machine_id: 'alpha', path: '/srv/example' }, { machine_id: 'beta', path: '/srv/other' }] }] };
  var machines = [{ id: 'alpha' }, { id: 'beta' }];
  assert.equal(L.coordinatorDirectory(p, machines, {}), '/srv/example');
  assert.equal(L.coordinatorDirectory(p, machines, { default_coordinator_machine: 'beta' }), '/srv/other');
  p.coordinator_machine_id = 'alpha';
  assert.equal(L.coordinatorDirectory(p, machines, { default_coordinator_machine: 'beta' }), '/srv/example');
  assert.equal(L.coordinatorDirectory(p, machines, {}, { cwd: '/srv/worktree' }), '/srv/worktree');
});

test('coordinator directory uses computed checkout defaults and a failed launch directory', function () {
  var p = { coordinator_machine_id: 'alpha', repositories: [{ home: true, repo_url: 'https://github.com/example/repo' }] };
  assert.equal(L.coordinatorDirectory(p, [{ id: 'alpha' }], {}, null, function () { return '/home/user/development/example/repo'; }), '/home/user/development/example/repo');
  assert.equal(L.coordinatorDirectory(p, [], {}, { launch_directory: '/srv/last-generation' }), '/srv/last-generation');
});

test('unknown Codex effort survives edits and directory prefers launch settings', function () {
 assert.ok(L.effortValues('codex', 'persistent').includes('persistent'));
 assert.ok(!L.effortValues('claude', 'persistent').includes('persistent'));
 assert.equal(L.coordinatorDirectory({}, [], {}, {launch_directory:'/srv/checkout',cwd:'/srv/discovered'}), '/srv/checkout');
});

test('coordinator checkout fallback skips revoked machines and orders by machine ID', function () {
 const p = { coordinator_machine_id: 'retired', repositories: [{home:true,checkouts:[{machine_id:'beta',path:'/srv/beta'},{machine_id:'alpha',path:'/srv/alpha'},{machine_id:'retired',path:'/srv/old'}]}] };
 const machines = [{id:'retired',revoked_at:1},{id:'beta'},{id:'alpha'}];
 assert.equal(L.coordinatorDirectory(p,machines,{}), '/srv/alpha');
 assert.equal(L.coordinatorDirectory(p,machines,{default_coordinator_machine:'beta'}), '/srv/beta');
});
