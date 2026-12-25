'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const U = require('./util.js');

test('nested sessions follow their parent in stable sibling order', () => {
 const parent = {lane_id:'parent'}, other = {lane_id:'other'};
 const child = {lane_id:'child', parent_lane_id:'parent'}, grandchild = {lane_id:'grandchild', parent_lane_id:'child'};
 const sibling = {lane_id:'sibling', parent_lane_id:'parent'};
 assert.deepEqual(U.nestSessions([grandchild, other, child, parent, sibling]), [other, parent, child, grandchild, sibling]);
});

test('a filtered-out parent and malformed cycles do not hide or duplicate rows', () => {
 const orphan = {lane_id:'child',parent_lane_id:'missing'};
 const a = {lane_id:'a',parent_lane_id:'b'}, b = {lane_id:'b',parent_lane_id:'a'};
 assert.deepEqual(U.nestSessions([orphan,a,b]),[orphan,a,b]);
});
