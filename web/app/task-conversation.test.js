'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const C = require('./task-conversation.js');
test('task links encode project and item separately', () => {
 assert.equal(C.href({id:'alpha', slug:'example'}, 'TASK-1'), '#/projects/alpha/work?item=TASK-1');
 assert.equal(C.href({slug:'example'}, 'TASK-1'), '#/projects/example/work?item=TASK-1');
 assert.equal(C.href('example/repo', 'A & B/1'), '#/projects/example%2Frepo/work?item=A%20%26%20B%2F1');
});
test('conversation files include replies and decisions without duplicate IDs', () => {
 const files = C.files([{attachments:[{id:'one'},{id:'two'}]}], [[{attachments:[{id:'two'},{id:'three'}]},{}]]);
 assert.deepEqual(files.map(x=>x.id), ['one','two','three']);
});
