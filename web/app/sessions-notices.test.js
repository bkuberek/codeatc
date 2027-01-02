'use strict';
// The Sessions page's notices reload on a subscription window's change only while a budget guard is on
// (console-api.md, "The radar").
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

function load() {
  const ctx = vm.createContext({ console, Date, JSON, Object, Array, String, Math, Promise, setTimeout, clearTimeout, document: {} });
  ctx.window = ctx;
  for (const f of ['util.js', 'ui.js', 'launch.js', 'sessions.js']) {
    vm.runInContext(fs.readFileSync(path.join(__dirname, f), 'utf8'), ctx, { filename: f });
  }
  return ctx.LabSessions;
}

const matches = (opts, type) => (!opts.types || opts.types.some((p) => type.indexOf(p) === 0)) && (!opts.match || opts.match({ type }));

test('a window change reloads the notices only while a budget guard is on', () => {
  const S = load();
  let guardOn = false;
  const [inbox, windows] = S.noticeWatches(() => guardOn);
  assert.ok(matches(inbox, 'message.created') && matches(inbox, 'approval.decided'));
  assert.strictEqual(inbox.every, 30000);
  assert.ok(!matches(inbox, 'usage.window'), 'the inbox watch must not reload on a window change');
  assert.ok(!matches(windows, 'usage.window'), 'every guard off: a window change reloads nothing');
  assert.ok(!windows.every, 'the window watch adds no poll');
  guardOn = true;
  assert.ok(matches(windows, 'usage.window'), 'a guard on: a window change reloads the notices');
  assert.ok(!matches(windows, 'message.created'));
});
