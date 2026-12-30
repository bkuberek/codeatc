'use strict';
// Run with `node --test web/app`.
const test = require('node:test');
const assert = require('node:assert/strict');
const P = require('./place.js');

test('a reorder moves only the nodes whose place changed', () => {
  assert.deepStrictEqual(P.stayingPlaces([]), []);
  assert.deepStrictEqual(P.stayingPlaces([0, 1, 2]), [true, true, true]);
  assert.deepStrictEqual(P.stayingPlaces([1, 2, 0]), [true, true, false], 'a row that drops moves alone');
  assert.deepStrictEqual(P.stayingPlaces([2, 0, 1]), [false, true, true], 'a row that rises moves alone');
  assert.deepStrictEqual(P.stayingPlaces([-1, 0, -1, 1]), [false, true, false, true], 'new rows are inserted');
  // A parent with the little of the DOM placeChildren uses, which records every node it moves.
  const moved = [];
  const parent = { children: [], insertBefore(n, ref) {
    const was = this.children.indexOf(n); if (was >= 0) { this.children.splice(was, 1); moved.push(n.id); }
    this.children.splice(ref ? this.children.indexOf(ref) : this.children.length, 0, n); return n; } };
  const node = id => ({ id, remove() { parent.children.splice(parent.children.indexOf(this), 1); } });
  const [inbox, approvals, one, two, three] = ['inbox', 'approvals', 'one', 'two', 'three'].map(node);
  parent.children.push(inbox, approvals, one, two);
  P.placeChildren(parent, [approvals, one, two]);
  assert.deepStrictEqual(parent.children.map(n => n.id), ['approvals', 'one', 'two']);
  assert.deepStrictEqual(moved, [], 'removing a row in front moves none of the rows after it');
  P.placeChildren(parent, [one, two, three, approvals]);
  assert.deepStrictEqual(parent.children.map(n => n.id), ['one', 'two', 'three', 'approvals']);
  assert.deepStrictEqual(moved, ['approvals'], 'a row that drops moves alone; the rows it passes stay');
});
