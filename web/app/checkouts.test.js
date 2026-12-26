'use strict';
// Run with `node --test web/app`.
const test = require('node:test');
const assert = require('node:assert/strict');
const C = require('./checkouts.js');

test('each state has a badge whose text says it, so it never rests on colour', () => {
  assert.deepEqual(C.stateBadge('ready').text, 'Ready');
  assert.equal(C.stateBadge('ready').kind, 'ok');
  assert.equal(C.stateBadge('missing').text, 'Missing');
  assert.equal(C.stateBadge('missing').kind, 'warn');
  assert.equal(C.stateBadge('not_repository').text, 'Not a repository');
  assert.equal(C.stateBadge('different_remote').text, 'Different remote');
  assert.equal(C.stateBadge('unknown').text, 'Not checked');
  // A state a newer console sends reads as not checked.
  assert.equal(C.stateBadge('something_new').text, 'Not checked');
  for (const s of ['ready', 'missing', 'not_repository', 'different_remote', 'unknown']) assert.ok(C.stateBadge(s).help);
});

test('the project path says where it came from', () => {
  assert.equal(C.sourceText('owner'), 'set for every machine');
  assert.equal(C.sourceText('coordinator'), 'from the coordinator’s machine');
  assert.equal(C.sourceText('url'), 'from the URL');
  assert.equal(C.sourceText(''), '');
});

test('Clone here is offered only for a missing checkout with a path and no clone running', () => {
  assert.equal(C.canClone({ path: '/home/user/development/acme', state: 'missing', clone: null }), true);
  assert.equal(C.canClone({ path: '/home/user/development/acme', state: 'missing', clone: { state: 'failed', finished_at: 1 } }), true);
  assert.equal(C.canClone({ path: '/home/user/development/acme', state: 'missing', clone: { state: 'cloning' } }), false);
  // Cloned since the report: the next report says ready.
  assert.equal(C.canClone({ path: '/home/user/development/acme', state: 'missing', clone: { state: 'cloned', finished_at: 1 } }), false);
  assert.equal(C.canClone({ path: '', state: 'missing' }), false);
  for (const state of ['ready', 'not_repository', 'different_remote', 'unknown']) {
    assert.equal(C.canClone({ path: '/srv/acme', state }), false, state);
  }
});

test('a clone reads as one line: its progress, then how it ended', () => {
  assert.equal(C.cloneText({ state: 'starting' }), 'Asking the machine to clone…');
  assert.equal(C.cloneText({ state: 'cloning' }), 'Cloning…');
  assert.equal(C.cloneText({ state: 'cloning', phase: 'Receiving objects', percent: 45 }), 'Cloning: Receiving objects 45%');
  assert.equal(C.cloneText({ state: 'cloned', finished_at: 1 }), 'Cloned.');
  assert.match(C.cloneText({ state: 'refused', reason: 'exists', finished_at: 1 }), /already holds something/);
  assert.match(C.cloneText({ state: 'refused', reason: 'credentials_in_url', finished_at: 1 }), /user or password/);
  assert.match(C.cloneText({ state: 'failed', reason: 'git_failed', message: "fatal: repository 'x' not found", finished_at: 1 }),
    /Git could not clone the repository\. fatal: repository 'x' not found/);
  assert.equal(C.cloneText(null), '');
  assert.equal(C.cloneKind({ state: 'cloned' }), 'ok');
  assert.equal(C.cloneKind({ state: 'failed' }), 'bad');
  assert.equal(C.cloneKind({ state: 'cloning' }), 'muted');
  assert.equal(C.cloneRunning({ state: 'starting' }), true);
  assert.equal(C.cloneRunning({ state: 'cloning', finished_at: 5 }), false);
});

test('a path for every machine is checked as the store checks it', () => {
  for (const ok of ['', '~/development/example/acme', '/srv/src/acme']) assert.equal(C.checkPath(ok), '', ok);
  for (const bad of ['acme', '~', '~/', '/', '~/a//b', '~/a/', '/a/../b', '~/development/.worktrees', '~/development/.worktrees/x',
    '/home/user/development/.worktrees', '/Users/user/development/.worktrees/acme']) {
    assert.notEqual(C.checkPath(bad), '', bad);
  }
});
