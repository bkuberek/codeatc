'use strict';
// Run with `node --test web/app`.
const test = require('node:test');
const assert = require('node:assert/strict');
const F = require('./folders.js');

test('a folder path has the shape of a launch directory', () => {
  assert.equal(F.pathProblem('/home/user/notes'), '');
  assert.match(F.pathProblem('notes'), /absolute/);
  assert.match(F.pathProblem('/home/user/notes/'), /clean/);
  assert.match(F.pathProblem('/home/user/../etc'), /clean/);
  assert.match(F.pathProblem('/home/user/a\tb'), /control/);
});

test('adding sends every field; editing only what changed', () => {
  const added = F.folderBody({ slug: 'notes', name: ' Notes ', purpose: 'notes', description: '', access: 'read', attach: 'on_request', git_push: true });
  assert.deepEqual(added, { slug: 'notes', name: 'Notes', purpose: 'notes', description: '', access: 'read', attach: 'on_request', git_push: false });
  assert.throws(() => F.folderBody({ slug: 'Not A Slug', name: 'x' }), /slug/);
  assert.throws(() => F.folderBody({ slug: 'x', name: ' ' }), /name/);
  assert.throws(() => F.folderBody({ slug: 'x', name: 'x', description: 'x'.repeat(2001) }), /2000/);
  const f = { name: 'Notes', purpose: 'notes', description: 'd', access: 'read', attach: 'on_request', git_push: false };
  assert.deepEqual(F.folderBody({ name: 'Notes', purpose: 'notes', description: 'd', access: 'read', attach: 'on_request', git_push: false }, f), {});
  assert.deepEqual(F.folderBody({ name: 'Notes', purpose: 'notes', description: 'd', access: 'write', attach: 'always', git_push: true }, f),
    { access: 'write', attach: 'always', git_push: true });
  // A writer that becomes a reader stops pushing.
  assert.deepEqual(F.folderBody({ name: 'Notes', purpose: 'notes', description: 'd', access: 'read', attach: 'on_request', git_push: true },
    Object.assign({}, f, { access: 'write', git_push: true })), { access: 'read', git_push: false });
});

test('paths set what changed and remove what was cleared', () => {
  const f = { paths: [{ machine_id: 'a', path: '/home/user/notes' }, { machine_id: 'b', path: '/srv/notes' }] };
  assert.deepEqual(F.pathChanges({ a: '/home/user/notes', b: '', c: '/c/notes' }, f), { set: { c: '/c/notes' }, remove: ['b'] });
  assert.deepEqual(F.pathChanges({ a: '' }, null), { set: {}, remove: [] });
  assert.throws(() => F.pathChanges({ a: 'relative' }, f), /absolute/);
});

test('paths show each machine and its state', () => {
  const rows = F.pathRows({ paths: [{ machine_id: 'm2', machine: 'gamma', path: '/x' }, { machine_id: 'm1', machine: 'alpha', path: '/y' }] },
    [{ id: 'm1', name: 'alpha', status: 'reachable' }, { id: 'm2', name: 'gamma', status: 'unreachable' }]);
  assert.deepEqual(rows.map((r) => r.machine + ' ' + r.state), ['alpha online', 'gamma offline']);
});

test('Check reads as a sentence per machine', () => {
  assert.equal(F.checkLine({ machine: 'gamma', status: 'ok', path: '/n', real_path: '/n', git: { branch: 'main', remote: 'git@github.com:me/n.git' } }),
    'gamma: found; a Git checkout on main, remote git@github.com:me/n.git.');
  assert.equal(F.checkLine({ machine: 'gamma', status: 'ok', path: '/n', real_path: '/data/n', git: null }), 'gamma: at /data/n; not a Git checkout.');
  assert.equal(F.checkLine({ machine: 'alpha', status: 'refused', message: 'the path is ~/.ssh' }), 'alpha: refused: the path is ~/.ssh.');
  assert.equal(F.checkLine({ machine: 'alpha', status: 'unsupported' }), 'alpha: atcd too old.');
});

test('a launch runs in a folder or takes folders', () => {
  const p = { folders: [{ slug: 'notes', name: 'Notes', attach: 'always', access: 'read', paths: [{ machine: 'gamma' }] }, { slug: 'data', name: 'Data', attach: 'on_request', access: 'write', paths: [{ machine: 'alpha' }] }] };
  assert.deepEqual(F.launchFolders(p, 'gamma').map((f) => f.slug), ['notes']);
  assert.deepEqual(F.launchFolders(p, '').map((f) => f.always), [true, false]);
  assert.deepEqual(F.folderLaunch({ machine: 'gamma', mode: 'worktree', branch: 'x' }, 'notes', ['notes', 'data']), { machine: 'gamma', folder: 'notes', folders: ['data'] });
  assert.deepEqual(F.folderLaunch({ machine: 'gamma', mode: 'worktree' }, '', []), { machine: 'gamma', mode: 'worktree' });
});

test('an edit sets or clears the folder manager by its slug, and only when it changes', () => {
  const f = { name: 'Notes', purpose: '', description: '', access: 'write', attach: 'on_request', git_push: false, manager_role: 'keeper' };
  const v = { name: 'Notes', purpose: '', description: '', access: 'write', attach: 'on_request', git_push: false };
  assert.deepEqual(F.folderBody(Object.assign({}, v, { manager_role: 'keeper' }), f), {});
  assert.deepEqual(F.folderBody(Object.assign({}, v, { manager_role: '' }), f), { manager_role: '' });
  assert.deepEqual(F.folderBody(Object.assign({}, v, { manager_role: 'planner' }), f), { manager_role: 'planner' });
  assert.equal(F.folderBody(Object.assign({ slug: 'notes' }, v, { manager_role: 'planner' }), null).manager_role, undefined);
});
