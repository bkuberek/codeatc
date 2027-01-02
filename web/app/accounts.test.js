'use strict';
// Run with `node --test web/app`.
const test = require('node:test');
const assert = require('node:assert/strict');
const A = require('./accounts.js');

const alpha = { id: 'm1', name: 'alpha', reachable: true, login_supported: true };

test('the sign-in badge follows the CLI and its sign-in', () => {
  assert.deepEqual(A.signInBadge({ present: true, sign_in: 'signed_in' }), { text: 'signed in', kind: 'ok' });
  assert.deepEqual(A.signInBadge({ present: true, sign_in: 'signed_out' }), { text: 'signed out', kind: 'warn' });
  assert.deepEqual(A.signInBadge({ present: true, sign_in: 'unknown' }), { text: 'unknown', kind: 'muted' });
  assert.deepEqual(A.signInBadge({ present: false, sign_in: 'unknown' }), { text: 'not installed', kind: 'muted' });
});

test('the button says what it does and why it is off', () => {
  const out = { provider: 'claude', present: true, sign_in: 'signed_out', login: null };
  assert.deepEqual(A.buttonState(out, alpha), { label: 'Sign in', disabled: false, reason: '' });
  assert.equal(A.buttonState(Object.assign({}, out, { sign_in: 'signed_in' }), alpha).label, 'Switch account');
  assert.match(A.buttonState(out, Object.assign({}, alpha, { reachable: false })).reason, /alpha is offline/);
  assert.match(A.buttonState(out, Object.assign({}, alpha, { login_supported: false })).reason, /Upgrade atcd on alpha/);
  assert.match(A.buttonState(Object.assign({}, out, { provider: 'codex', present: false }), alpha).reason, /codex CLI is not installed on alpha/);
  const running = Object.assign({}, out, { login: { state: 'waiting_for_code', finished_at: null } });
  assert.equal(A.buttonState(running, alpha).disabled, true);
  const finished = Object.assign({}, out, { login: { state: 'failed', finished_at: 5 } });
  assert.equal(A.buttonState(finished, alpha).disabled, false);
  assert.equal(A.refreshReason(alpha), '');
  assert.match(A.refreshReason(Object.assign({}, alpha, { reachable: false })), /offline/);
});

test('a window reads as its name, its use and its reset', () => {
  const until = (at, now) => Math.round((at - now) / 60000) + 'm';
  assert.equal(A.windowText({ window_name: 'five_hour', used_pct: 42.4, resets_at: 600000 }, 0, until), 'Five hours 42% · resets in 10m');
  assert.equal(A.windowText({ window_name: 'weekly', used_pct: 61, at_least: true }, 0, until), 'Weekly at least 61%');
  assert.equal(A.windowText({ window_name: 'seven_day_opus', used_pct: null }, 0, until), 'Seven day opus unknown');
  assert.equal(A.meterKind({ used_pct: 12 }), 'ok');
  assert.equal(A.meterKind({ used_pct: 85 }), 'warn');
  assert.equal(A.meterKind({ used_pct: 99 }), 'bad');
  assert.equal(A.meterKind({ used_pct: null }), 'unknown');
});

test('the subscription and the sessions are named', () => {
  assert.equal(A.subscriptionText({ subscription: null }), 'Unattributed');
  assert.equal(A.subscriptionText({ subscription: { name: 'Team plan', plan_type: 'max', manual: true } }), 'Team plan · max · manual');
  assert.equal(A.subscriptionText({ subscription: { name: 'alice@example.com', plan_type: 'pro', manual: false } }), 'alice@example.com · pro');
  assert.equal(A.sessionsSentence([]), 'No session uses it there now.');
  assert.equal(A.sessionsSentence([{ handle: 'beta-worker-3' }]), '1 session uses it: beta-worker-3. It keeps its current sign-in until it restarts.');
  assert.equal(A.sessionsSentence([{ handle: 'a' }, { handle: 'b' }]), '2 sessions use it: a, b. They keep their current sign-in until they restart.');
});

test('each state and reason has a sentence', () => {
  assert.equal(A.stateSentence({ state: 'starting' }, 'alpha'), 'Starting the sign-in on alpha…');
  assert.equal(A.stateSentence({ state: 'signed_in', provider: 'codex' }, 'alpha'), 'Codex on alpha is signed in.');
  assert.equal(A.stateSentence({ state: 'failed', reason: 'rejected' }, 'alpha'), A.REASONS.rejected);
  assert.equal(A.stateSentence({ state: 'failed', reason: 'something_new' }, 'alpha'), 'The sign-in did not finish (something_new).');
  for (const reason of ['cli_missing', 'unparsed', 'rejected', 'exited', 'not_signed_in', 'busy', 'env_refused', 'relay_lost', 'machine_unreachable', 'spawn_failed', 'timed_out', 'canceled']) {
    assert.ok(A.REASONS[reason], reason);
  }
  assert.equal(A.running({ state: 'submitting', finished_at: null }), true);
  assert.equal(A.running({ state: 'signed_in', finished_at: 1 }), false);
  assert.equal(A.running(null), false);
});

test('only an https link with no credentials is a link', () => {
  assert.equal(A.safeLink('https://claude.ai/oauth/authorize?code=true'), 'https://claude.ai/oauth/authorize?code=true');
  assert.equal(A.safeLink('http://claude.ai/oauth'), '');
  assert.equal(A.safeLink('javascript:alert(1)'), '');
  assert.equal(A.safeLink('https://user:pw@claude.ai/'), '');
  assert.equal(A.safeLink('not a url'), '');
});

test('a pasted code is checked before it is sent, without repeating it', () => {
  assert.equal(A.codeProblem('  abc#def \n'), '');
  assert.match(A.codeProblem(''), /Paste/);
  assert.match(A.codeProblem('two words'), /no spaces/);
  assert.match(A.codeProblem('x'.repeat(2049)), /longer/);
  assert.ok(!A.codeProblem('two secretwords').includes('secretwords'));
});

test('a refused env file is said, without its contents', () => {
  assert.equal(A.envNote({ name: 'alpha', env_refused: false }), '');
  const note = A.envNote({ name: 'alpha', env_refused: true });
  assert.match(note, /atcd on alpha refuses ~\/\.config\/atcd\/env/);
  assert.match(note, /sign-in checks are unknown, subscription detection waits/);
});

test('card signatures ignore check timestamps but include account and machine changes', () => {
  const machine = { name: 'alpha', reachable: true, login_supported: true };
  const account = { provider: 'codex', checked_at: 1, sign_in: 'signed_in', subscription: { id: 'one' }, windows: [] };
  const sig = A.cardSignature(machine, account);
  assert.equal(A.cardSignature(machine, { ...account, checked_at: 2000 }), sig);
  assert.notEqual(A.cardSignature(machine, { ...account, subscription: { id: 'two' } }), sig);
  assert.notEqual(A.cardSignature({ ...machine, reachable: false }, account), sig);
  assert.notEqual(A.cardSignature(machine, { ...account, checked_at: null }), sig);
  const withWindow = { ...account, windows: [{ window_name: 'weekly', used_pct: 10, observed_at: 1, resets_at: 1000 }] };
  assert.equal(A.cardSignature(machine, withWindow), A.cardSignature(machine, { ...withWindow, windows: [{ ...withWindow.windows[0], observed_at: 2, resets_at: 2000 }] }));
  assert.notEqual(A.cardSignature(machine, withWindow), A.cardSignature(machine, { ...withWindow, windows: [{ ...withWindow.windows[0], used_pct: 20 }] }));
});

test('a window shows its pace only while a budget guard is on', () => {
  const until = (at, now) => Math.round((at - now) / 60000) + 'm';
  assert.equal(A.windowText({ window_name: 'weekly', used_pct: 62, even_pct: 40, resets_at: 600000 }, 0, until), 'Weekly 62% · resets in 10m');
  assert.equal(A.windowText({ window_name: 'weekly', used_pct: 62, even_pct: 40, resets_at: 600000, pace_guard: true }, 0, until),
    'Weekly 62% · resets in 10m · Pace 40%, 22 points ahead');
  assert.equal(A.windowText({ window_name: 'weekly', used_pct: null, even_pct: null, pace_guard: true }, 0, until), 'Weekly unknown');
});
