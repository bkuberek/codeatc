'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const C = require('./termcompose.js');

// Three lines queued, and the socket drops before their turn: they come back as they were queued.
test('restoreLine puts queued lines back in order', () => {
  let s = { value: '', kept: '' };
  for (const text of ['A', 'B', 'C']) s = Object.assign(s, C.restoreLine(s.value, s.kept, text));
  assert.equal(s.value, 'A\nB\nC');
});

test('restoreLine keeps what the owner typed since after the restored lines', () => {
  let s = C.restoreLine('draft', '', 'A');
  assert.equal(s.value, 'A\ndraft');
  s = C.restoreLine(s.value, s.kept, 'B');
  assert.equal(s.value, 'A\nB\ndraft');
});

test('restoreLine ignores a kept text that the owner has since edited away', () => {
  assert.equal(C.restoreLine('new', 'A', 'B').value, 'B\nnew');
});

// A stale kept text (the owner sent the restored lines, then typed the same text again) must not put the new draft
// ahead of a queued line: terminal.js clears kept on submit, so the next restore starts from nothing.
test('restoreLine puts a queued line ahead of a draft equal to a stale kept text', () => {
  let s = C.restoreLine('', '', 'y');
  assert.equal(s.kept, 'y');
  // submit: the owner sends the restored line; terminal.js resets kept to ''.
  const kept = '';
  assert.equal(C.restoreLine('y', kept, 'ls').value, 'ls\ny');
  assert.equal(C.restoreLine('y', 'y', 'ls').value, 'y\nls', 'the stale kept text is what put the draft first');
});
