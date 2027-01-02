'use strict';
const test = require('node:test');
const assert = require('node:assert');
const RV = require('./review.js');

test('a request file opens beside the question on a desk and as its own page on a phone', () => {
  assert.strictEqual(RV.href('R 1', 'F/2', false), '#/approvals?request=R%201&review=F%2F2');
  assert.strictEqual(RV.href('R1', 'F2', true), '#/approvals/R1/review/F2');
  assert.strictEqual(RV.backHref('R1'), '#/approvals?request=R1');
});

test('a request files carry the asker and the time of the question', () => {
  const r = { id: 'R', created_at: 50, asker: { handle: 'alpha-worker-1' }, attachments: [{ id: 'A', filename: 'a.png' }, { id: 'B', filename: 'b.md', from: 'beta' }] };
  assert.deepStrictEqual(RV.filesOf(r), [
    { id: 'A', filename: 'a.png', from: 'alpha-worker-1', at: 50 },
    { id: 'B', filename: 'b.md', from: 'beta', at: 50 },
  ]);
  assert.strictEqual(RV.fileOf(r, 'B').filename, 'b.md');
  assert.strictEqual(RV.fileOf(r, 'Z'), null);
  assert.deepStrictEqual(RV.filesOf({ id: 'R' }), []);
});

test('the phone bar says Answer… while the request is open, else how it ended', () => {
  globalThis.LabRequests = require('./requests.js');
  assert.strictEqual(RV.answerLabel({ state: 'at_owner', options: ['A', 'B'] }), 'Answer…');
  assert.strictEqual(RV.answerLabel({ state: 'answered', answer: { option: 'A', by: 'owner' } }), 'Answered: A');
  assert.strictEqual(RV.answerLabel({ state: 'expired' }), 'Expired without an answer');
  delete globalThis.LabRequests;
});
