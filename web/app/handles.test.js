'use strict';
const test = require('node:test');
const assert = require('node:assert');
const U = require('./util.js');

const LANE = '01JF2ZX4Q8M7C0V9T3N5R6B1KD';
const session = { lane_id: LANE, handle: 'codeatc-worker-3', title: 'Fix the parser', provider: 'claude', machine_name: 'alpha', branch: 'al-3-fix', state: 'idle' };

test('a session is linked by its handle, in every link the UI makes', () => {
  assert.strictEqual(U.sessionRef(session), 'codeatc-worker-3');
  assert.strictEqual(U.sessionHref(session), '#/sessions/codeatc-worker-3');
  assert.strictEqual(U.sessionPaneHref(session), '#/sessions/codeatc-worker-3/pane');
  assert.strictEqual(U.sessionTerminalHref(session), '/terminal?lane=codeatc-worker-3');
});

test('a session with no handle is linked by its lane ID, which the console takes too', () => {
  const bare = { lane_id: LANE, title: 'old' };
  assert.strictEqual(U.sessionRef(bare), LANE);
  assert.strictEqual(U.sessionHref(bare), '#/sessions/' + LANE);
  assert.strictEqual(U.sessionPaneHref(bare), '#/sessions/' + LANE + '/pane');
  assert.strictEqual(U.sessionTerminalHref(bare), '/terminal?lane=' + LANE);
});

test('a link is encoded, so a value from data cannot add a path, a query or markup', () => {
  const odd = { lane_id: LANE, handle: 'a/b?c#d' };
  assert.strictEqual(U.sessionHref(odd), '#/sessions/a%2Fb%3Fc%23d');
  assert.strictEqual(U.sessionTerminalHref(odd), '/terminal?lane=a%2Fb%3Fc%23d');
});

test('the table search matches the handle, and the fields it matched before', () => {
  assert.ok(U.sessionMatches(session, 'worker-3'));
  assert.ok(U.sessionMatches(session, 'codeatc-w'));
  assert.ok(U.sessionMatches(session, 'parser'));
  assert.ok(U.sessionMatches(session, 'al-3-fix'));
  assert.ok(U.sessionMatches(session, 'orion', ['orion']));
  assert.ok(!U.sessionMatches(session, 'worker-4'));
  assert.ok(U.sessionMatches(session, ''));
  assert.ok(!U.sessionMatches({ lane_id: LANE }, 'worker'));
});

test('the Rename dialog sends the name and the handle only when each changed', () => {
  assert.deepStrictEqual(U.renameBody(session, { name: 'Fix the parser', handle: 'codeatc-worker-3' }), {});
  assert.deepStrictEqual(U.renameBody(session, { name: 'Fix the lexer', handle: 'codeatc-worker-3' }), { name: 'Fix the lexer' });
  assert.deepStrictEqual(U.renameBody(session, { name: 'Fix the parser', handle: 'parser' }), { handle: 'parser' });
  assert.deepStrictEqual(U.renameBody(session, { name: 'Fix the lexer', handle: 'lexer' }), { name: 'Fix the lexer', handle: 'lexer' });
});

test('the Rename dialog trims both fields before it compares them', () => {
  assert.deepStrictEqual(U.renameBody(session, { name: '  Fix the parser ', handle: ' codeatc-worker-3 ' }), {});
  assert.deepStrictEqual(U.renameBody(session, { name: ' New ', handle: ' h-1 ' }), { name: 'New', handle: 'h-1' });
});

test('the Rename dialog handles a session with no handle or no title', () => {
  const bare = { lane_id: LANE };
  assert.deepStrictEqual(U.renameBody(bare, { name: '', handle: '' }), {});
  assert.deepStrictEqual(U.renameBody(bare, { name: 'x', handle: 'y' }), { name: 'x', handle: 'y' });
});

test('a refused handle is shown under the Handle field, and other refusals at the foot', () => {
  const taken = { status: 409, code: 'handle_taken', message: 'the handle parser is held by another session' };
  assert.strictEqual(U.renameErrorField(taken, { handle: 'parser' }), 'handle');
  assert.strictEqual(U.renameErrorField(taken, { name: 'x', handle: 'parser' }), 'handle');
  const invalid = { status: 400, code: 'invalid', message: 'handle must be lowercase letters, digits and hyphens' };
  assert.strictEqual(U.renameErrorField(invalid, { handle: 'Parser' }), 'handle');
  assert.strictEqual(U.renameErrorField(invalid, { name: 'x', handle: 'Parser' }), 'handle');
  const badName = { status: 400, code: 'invalid', message: 'name is at most 64 characters' };
  assert.strictEqual(U.renameErrorField(badName, { name: 'x'.repeat(80), handle: 'ok' }), null);
  assert.strictEqual(U.renameErrorField(badName, { name: 'x'.repeat(80) }), null);
  assert.strictEqual(U.renameErrorField({ status: 404, code: 'not_found', message: 'no session' }, { handle: 'x' }), null);
  assert.strictEqual(U.renameErrorField(new Error('Change the name or the handle first.'), {}), null);
});

test('the rename notice says what changed, from the console\'s answer', () => {
  assert.strictEqual(U.renameNotice({ name: 'N', handle: 'h' }, { name: 'N' }), 'Renamed N.');
  assert.strictEqual(U.renameNotice({ name: 'N', handle: 'h' }, { handle: 'h' }), 'Handle is now h.');
  assert.strictEqual(U.renameNotice({ name: 'N', handle: 'h' }, { name: 'N', handle: 'h' }), 'Renamed N. Handle is now h.');
});

test('a lane resumed here is marked resumed on its card and row', () => {
  assert.ok(U.sessionFlags({ resumed_from_lane_id: LANE }).includes('resumed'));
  assert.ok(!U.sessionFlags({}).includes('resumed'));
});
