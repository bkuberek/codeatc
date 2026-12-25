'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');

test('all clear-input surfaces share the endpoint response wording', () => {
  const window = {LabUtil: {}};
  vm.runInNewContext(fs.readFileSync(require.resolve('./ui.js'), 'utf8'), {window});
  assert.equal(window.LabUI.clearInputMessage({cleared: 'draft'}), 'Cleared: draft');
  assert.equal(window.LabUI.clearInputMessage({cleared: 'draft…'}), 'Cleared: draft…');
  assert.equal(window.LabUI.clearInputMessage({cleared: ''}), 'Input is empty.');
});
