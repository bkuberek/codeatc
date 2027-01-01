'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');

// settings.js keeps the Defaults for new projects panel across a refresh only while it holds unsaved changes.
const window = { LabUtil: { h() {} }, LabUI: {}, LabAPI: {}, LabLive: {} };
vm.runInNewContext(fs.readFileSync(require.resolve('./settings.js'), 'utf8'), { window });
const S = window.LabSettings;

test('a refresh keeps the defaults panel while it holds unsaved changes and redraws the rest', () => {
  const hold = S.newProjectsHold();
  let built = 0;
  const build = () => ({ n: ++built });
  hold.pick(build);
  hold.pick(build);
  assert.equal(built, 2, 'a clean panel is drawn anew');
  hold.unsaved = true;
  const kept = hold.pick(build);
  assert.equal(hold.pick(build), kept);
  assert.equal(built, 2, 'an edited panel is not built again');
});

test('Discard and a save return the panel to the saved settings', () => {
  const hold = S.newProjectsHold();
  const edited = hold.pick(() => ({ n: 1 }));
  hold.unsaved = true;
  hold.discard();
  assert.equal(hold.unsaved, false);
  const fresh = hold.pick(() => ({ n: 2 }));
  assert.notEqual(fresh, edited);
});
