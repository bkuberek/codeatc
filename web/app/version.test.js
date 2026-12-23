'use strict';
const test = require('node:test');
const assert = require('node:assert');
const U = require('./util.js');

test('releaseURL links a release to its tag and leaves a dev build bare', () => {
  assert.strictEqual(U.releaseURL('0.4.1'), 'https://github.com/bkuberek/codeatc/releases/tag/v0.4.1');
  assert.strictEqual(U.releaseURL('v0.4.1'), 'https://github.com/bkuberek/codeatc/releases/tag/v0.4.1');
  assert.strictEqual(U.releaseURL('1.0.0-rc.1'), 'https://github.com/bkuberek/codeatc/releases/tag/v1.0.0-rc.1');
  for (const v of ['dev', '', undefined, null, '0.0.0-SNAPSHOT', '0.0.0-snapshot+abc', 'not a version', '../x']) {
    assert.strictEqual(U.releaseURL(v), '', String(v));
  }
});

test('compareVersions orders releases and refuses builds that are not releases', () => {
  assert.strictEqual(U.compareVersions('0.4.1', '0.4.2'), -1);
  assert.strictEqual(U.compareVersions('0.10.0', '0.9.9'), 1);
  assert.strictEqual(U.compareVersions('v1.0.0', '1.0.0'), 0);
  assert.strictEqual(U.compareVersions('1.0.0-rc.1', '1.0.0'), -1);
  assert.strictEqual(U.compareVersions('dev', '1.0.0'), null);
  assert.strictEqual(U.compareVersions('1.0.0', '0.0.0-SNAPSHOT'), null);
});

test('atcdFlag flags an older atcd as an update available and a newer one quietly', () => {
  assert.strictEqual(U.atcdFlag('0.4.2', '0.4.2'), null);
  assert.strictEqual(U.atcdFlag('0.4.2', ''), null);
  assert.strictEqual(U.atcdFlag('dev', '0.4.1'), null);
  assert.strictEqual(U.atcdFlag('0.4.2', 'dev'), null);
  assert.strictEqual(U.atcdFlag('0.4.2', '0.4.1').text, 'update available');
  assert.strictEqual(U.atcdFlag('0.4.2', '0.4.1').kind, 'warn');
  assert.strictEqual(U.atcdFlag('0.4.2', '0.5.0').kind, 'muted');
});

test('buildLine shows the short commit and the date, and nothing for an unstamped build', () => {
  assert.strictEqual(U.buildLine('a830cb4e1f2d', '2026-12-23T10:00:00Z'), 'commit a830cb4, built 2026-12-23T10:00:00Z');
  assert.strictEqual(U.buildLine('none', 'unknown'), '');
  assert.strictEqual(U.buildLine('abc1234', 'unknown'), 'commit abc1234');
  assert.strictEqual(U.buildLine(undefined, undefined), '');
});
