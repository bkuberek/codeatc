'use strict';
// Run with `node --test web/app`.
const test = require('node:test');
const assert = require('node:assert/strict');
const P = require('./projects.js');

const report = (home) => ({ machine: { volumes: [{ path: '/data', roles: ['worktrees'] }, { path: home, roles: ['home', 'worktrees'] }] } });
const machines = [
  { id: 'MA', name: 'alpha', report: report('/home/user') },
  { id: 'MB', name: 'beta', report: JSON.stringify(report('/Users/user/')) },
  { id: 'MC', name: 'gamma' },
];
const repo = {
  slug: 'site', repo_url: 'git@github.com:example/repo.git',
  checkouts: [{ machine_id: 'MB', machine: 'beta', path: '/Users/user/src/repo' }],
};

test('the home is the absolute path of the volume with the home role, from an object or a JSON report', () => {
  assert.equal(P.machineHome(machines[0]), '/home/user');
  assert.equal(P.machineHome(machines[1]), '/Users/user');
  assert.equal(P.machineHome(machines[2]), '');
  assert.equal(P.machineHome({ report: { machine: { volumes: [{ path: 'relative', roles: ['home'] }] } } }), '');
});

test('the default path is ~/development/<owner>/<repo> from the URL, as the store computes it', () => {
  assert.equal(P.defaultCheckoutPath('git@github.com:example/repo.git', '/home/user'), '/home/user/development/example/repo');
  assert.equal(P.defaultCheckoutPath('https://github.com/example/repo', '/home/user'), '/home/user/development/example/repo');
  assert.equal(P.defaultCheckoutPath('https://github.com/example/repo.git/', '/home/user'), '/home/user/development/example/repo');
  assert.equal(P.defaultCheckoutPath('ssh://git@host:22/group/sub/repo.git', '/h'), '/h/development/sub/repo');
  assert.equal(P.defaultCheckoutPath('/srv/git/repo.git', '/h'), '/h/development/git/repo');
  assert.equal(P.defaultCheckoutPath('repo', '/h'), '');
  assert.equal(P.defaultCheckoutPath('git@github.com:example/repo.git', ''), '');
});

test('the dialog opens on the machine with a path set, and shows that path', () => {
  assert.equal(P.checkoutMachine(repo, machines), 'MB');
  assert.deepEqual(P.checkoutPrefill(repo, machines, 'MB'), { path: '/Users/user/src/repo', placeholder: '/Users/user/development/example/repo' });
  // No checkout at all: the first machine.
  assert.equal(P.checkoutMachine({ checkouts: [] }, machines), 'MA');
});

test('another machine is filled again: blank, with its default path as the placeholder', () => {
  assert.deepEqual(P.checkoutPrefill(repo, machines, 'MA'), { path: '', placeholder: '/home/user/development/example/repo' });
  // A machine whose home is not known keeps the generic placeholder.
  assert.deepEqual(P.checkoutPrefill(repo, machines, 'MC'), { path: '', placeholder: '/home/user/development/owner/repo' });
});

test('the placeholder is the path the machine takes without its own, from the repository\'s machines', () => {
  const laid = Object.assign({}, repo, { machines: [
    { machine_id: 'MA', path: '/home/user/development/acme/repo', own: false },
    { machine_id: 'MB', path: '/Users/user/src/repo', own: true },
  ] });
  assert.deepEqual(P.checkoutPrefill(laid, machines, 'MA'), { path: '', placeholder: '/home/user/development/acme/repo' });
  // A machine's own path is no placeholder: the dialog shows it as the value.
  assert.equal(P.checkoutPrefill(laid, machines, 'MB').path, '/Users/user/src/repo');
});

test('review choice summaries distinguish role fallback, coordinator choice and the other provider', () => {
  assert.match(P.reviewPolicyText('reviewer_role'), /reviewer role.*coordinator chooses/);
  assert.match(P.reviewPolicyText('coordinator_chooses'), /provider and model the coordinator chooses/);
  assert.equal(P.reviewPolicyText('other_provider'), 'the other provider');
});

test('clearing the goal sends an empty string while clearing the custom opening prompt sends null', () => {
  assert.deepEqual(P.settingsPatch([
    { name: 'coordinator_brief', type: 'textarea', value: 'Ship reliable handoffs.' },
    { name: 'coordinator_prompt', type: 'custom', value: 'Coordinate the project.' },
  ], { coordinator_brief: '  ', coordinator_prompt: '' }), { coordinator_brief: '', coordinator_prompt: null });
});

test('the Economy group patches only the economy settings that changed', () => {
  const all = ['peer_notice', 'launch_started', 'approval_granted', 'cancellation', 'confirmation', 'console_notice'];
  const current = { digest_hold_minutes: 0, digest_max_items: 10, digest_classes: all };
  assert.equal(P.economyPatch(current, { digest_hold_minutes: '0', digest_max_items: '10', digest_classes: all.slice().reverse() }), null);
  assert.deepEqual(P.economyPatch(current, { digest_hold_minutes: '30', digest_max_items: '10', digest_classes: all }), { digest_hold_minutes: 30 });
  assert.deepEqual(P.economyPatch(current, { digest_hold_minutes: '0', digest_max_items: '5', digest_classes: ['console_notice', 'peer_notice'] }),
    { digest_max_items: 5, digest_classes: ['peer_notice', 'console_notice'] });
  assert.deepEqual(P.economyPatch(current, { digest_hold_minutes: '0', digest_max_items: '10', digest_classes: [] }), { digest_classes: [] });
});

test('the Budget guard group patches only the guard settings that changed, an empty cap as no cap', () => {
  const current = { budget_guard: false, pace: true, pace_margin_pct: 10, soft_pct: 70, hard_pct: 90, provider_by_headroom: true, daily_spend_cap_usd: null };
  const same = { budget_guard: false, pace: true, pace_margin_pct: '10', soft_pct: '70', hard_pct: '90', provider_by_headroom: true, daily_spend_cap_usd: '' };
  assert.equal(P.guardPatch(current, same), null);
  assert.deepEqual(P.guardPatch(current, Object.assign({}, same, { budget_guard: true, soft_pct: '60' })), { budget_guard: true, soft_pct: 60 });
  assert.deepEqual(P.guardPatch(current, Object.assign({}, same, { daily_spend_cap_usd: ' 12.5 ' })), { daily_spend_cap_usd: 12.5 });
  assert.deepEqual(P.guardPatch(Object.assign({}, current, { daily_spend_cap_usd: 12.5 }), same), { daily_spend_cap_usd: null });
  assert.deepEqual(P.guardPatch(current, Object.assign({}, same, { pace: false, provider_by_headroom: false })), { pace: false, provider_by_headroom: false });
});
