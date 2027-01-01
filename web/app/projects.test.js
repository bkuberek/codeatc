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

test('the Settings signature ignores what the form does not show, and sees what it does', () => {
  const project = { id: 'P1', name: 'alpha', autonomy: 'manual', coordinator_state: 'idle' };
  const base = P.settingsSignature(project, machines);
  const busy = machines.map((m) => ({ ...m, last_seen: 99, load: 3 }));
  assert.equal(P.settingsSignature({ ...project, coordinator_state: 'working' }, busy), base, 'live state and heartbeats change nothing');
  assert.notEqual(P.settingsSignature({ ...project, autonomy: 'supervised' }, machines), base, 'a project field');
  assert.notEqual(P.settingsSignature(project, machines.map((m, i) => (i ? m : { ...m, name: 'renamed' }))), base, 'a machine name');
  assert.notEqual(P.settingsSignature(project, machines.map((m, i) => (i ? m : { ...m, allow_workers: false }))), base, 'a machine marked for workers');
  assert.notEqual(P.settingsSignature(project, machines.slice(1)), base, 'a machine gone');
});

test('a project read that fails (a 502) is tried again until it resolves, and a 404 is final', async () => {
  const calls = [], seen = [];
  const answers = [{ status: 502 }, { status: 502 }, { project: { id: 'P1', slug: 'site' } }];
  const attempt = P.projectResolver(() => { calls.push(1); const a = answers.shift(); return a.project ? Promise.resolve(a) : Promise.reject(a); }, {
    found: (p) => seen.push('found ' + p.id),
    failed: (e) => seen.push('failed ' + e.status),
  });
  await attempt(); await attempt(); await attempt(); await attempt();
  assert.deepEqual(seen, ['failed 502', 'failed 502', 'found P1']);
  assert.equal(calls.length, 3, 'a resolved project is not read again');

  const gone = [];
  const missing = P.projectResolver(() => { gone.push(1); return Promise.reject({ status: 404 }); }, { found: () => seen.push('wrong'), failed: (e) => seen.push('failed ' + e.status) });
  await missing(); await missing();
  assert.equal(gone.length, 1, 'a 404 is final: no more reads');
  assert.equal(seen[seen.length - 1], 'failed 404');
});

test('reads of a project do not overlap', async () => {
  let release, reads = 0;
  const attempt = P.projectResolver(() => { reads++; return new Promise((r) => { release = r; }); }, { found() {}, failed() {} });
  const first = attempt(); await attempt();
  assert.equal(reads, 1);
  release({ id: 'P1' }); await first;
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

test('the Reviews group patches review_sizing only when it changed', () => {
  assert.equal(P.reviewsPatch({ review_sizing: false }, { review_sizing: false }), null);
  assert.equal(P.reviewsPatch({}, { review_sizing: false }), null);
  assert.deepEqual(P.reviewsPatch({ review_sizing: false }, { review_sizing: true }), { review_sizing: true });
  assert.deepEqual(P.reviewsPatch({ review_sizing: true }, { review_sizing: false }), { review_sizing: false });
});

test('the Escalation group patches only the escalation keys that changed', () => {
  const current = { escalation: 'coordinator', escalate_after_review_rounds: 2 };
  assert.equal(P.escalationPatch(current, { escalation: 'coordinator', escalate_after_review_rounds: '2' }), null);
  assert.deepEqual(P.escalationPatch(current, { escalation: 'owner', escalate_after_review_rounds: '2' }), { escalation: 'owner' });
  assert.deepEqual(P.escalationPatch(current, { escalation: 'coordinator', escalate_after_review_rounds: '3' }), { escalate_after_review_rounds: 3 });
});

test('a blank Economy field saves its default, never 0', () => {
  const all = ['peer_notice', 'launch_started', 'approval_granted', 'cancellation', 'confirmation', 'console_notice'];
  const defaults = { digest_hold_minutes: 0, digest_max_items: 10, digest_classes: all };
  const current = { digest_hold_minutes: 30, digest_max_items: 5, digest_classes: all };
  assert.deepEqual(P.economyPatch(current, { digest_hold_minutes: '', digest_max_items: ' ', digest_classes: all }, defaults),
    { digest_hold_minutes: null, digest_max_items: null });
  // A blank field whose setting is at its default already changes nothing.
  assert.equal(P.economyPatch(defaults, { digest_hold_minutes: '', digest_max_items: '', digest_classes: all }, defaults), null);
});

test('the Tiers group patches only the tier settings that changed, the tiers as their non-default cells', () => {
  const tiers = { light: { claude: { model: '', effort: '' }, codex: { model: '', effort: '' } }, coordinator: { claude: { model: 'sonnet', effort: 'medium' }, codex: { model: '', effort: 'low' } } };
  const current = { tiers, tier_choice: 'coordinator', default_tier: 'standard', risk_labels: { security: 'deep', ui: 'standard' }, bugs_first: true, bug_labels: ['bug', 'regression'] };
  const same = JSON.parse(JSON.stringify(current));
  assert.equal(P.tiersPatch(current, same, tiers), null);
  const edited = JSON.parse(JSON.stringify(current));
  edited.tiers.light.claude = { model: 'haiku', effort: 'low' };
  // Only the cell the owner changed is stored: the coordinator tier left at its default is not pinned.
  assert.deepEqual(P.tiersPatch(current, edited, tiers), { tiers: { light: { claude: { model: 'haiku', effort: 'low' } } } });
  // A stored cell that differs stays in the patch, which replaces the key; one put back to its default leaves it.
  const pinned = JSON.parse(JSON.stringify(edited));
  pinned.tiers.coordinator.codex = { model: '', effort: 'high' };
  assert.deepEqual(P.tiersPatch(edited, pinned, tiers), { tiers: { light: { claude: { model: 'haiku', effort: 'low' } }, coordinator: { codex: { model: '', effort: 'high' } } } });
  // Every cell back at its default resets the stored tiers.
  assert.deepEqual(P.tiersPatch(edited, same, tiers), { tiers: null });
  assert.deepEqual(P.tiersPatch(current, Object.assign({}, same, { tier_choice: 'fixed', bugs_first: false })), { tier_choice: 'fixed', bugs_first: false });
  assert.deepEqual(P.tiersPatch(current, Object.assign({}, same, { risk_labels: P.riskLabels('security, db', 'ui') })), { risk_labels: { security: 'deep', db: 'deep', ui: 'standard' } });
  assert.deepEqual(P.tiersPatch(current, Object.assign({}, same, { bug_labels: P.labelList(' defect, bug, defect ,') })), { bug_labels: ['defect', 'bug'] });
});

test('a label in both risk lists is deep', () => {
  assert.deepEqual(P.riskLabels('db', 'db, ui'), { db: 'deep', ui: 'standard' });
  assert.deepEqual(P.labelList(''), []);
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

test('a blank Escalation rounds field saves its default, never 0', () => {
  const defaults = { escalation: 'coordinator', escalate_after_review_rounds: 2 };
  assert.deepEqual(P.escalationPatch({ escalation: 'coordinator', escalate_after_review_rounds: 4 }, { escalation: 'coordinator', escalate_after_review_rounds: ' ' }, defaults),
    { escalate_after_review_rounds: null });
  assert.equal(P.escalationPatch(defaults, { escalation: 'coordinator', escalate_after_review_rounds: '' }, defaults), null);
});

test('the Short contexts settings patch as whole numbers, only when they change', () => {
  const all = ['peer_notice'];
  const current = { digest_hold_minutes: 0, digest_max_items: 10, digest_classes: all, coordinator_compact_above_tokens: 0, reuse_below_tokens: 0 };
  const values = { digest_hold_minutes: '0', digest_max_items: '10', digest_classes: all, coordinator_compact_above_tokens: '0', reuse_below_tokens: '0' };
  assert.equal(P.economyPatch(current, values), null);
  assert.deepEqual(P.economyPatch(current, Object.assign({}, values, { coordinator_compact_above_tokens: '150000', reuse_below_tokens: '100000' })),
    { coordinator_compact_above_tokens: 150000, reuse_below_tokens: 100000 });
  assert.deepEqual(P.economyPatch(Object.assign({}, current, { reuse_below_tokens: 100000 }), values), { reuse_below_tokens: 0 });
});

// The Models and tiers panel's presets (console-api.md, "Economy presets"), read from the embedded file itself.
const PRESETS = JSON.parse(require('fs').readFileSync(require('path').join(__dirname, '../../internal/console/economy/presets.json'), 'utf8'));
const ECONOMY_DEFAULTS = {
  tiers: PRESETS.presets[0].economy.tiers, tier_choice: 'coordinator', default_tier: 'standard',
  risk_labels: PRESETS.presets[0].economy.risk_labels, bugs_first: true, bug_labels: ['bug', 'regression'],
  escalation: 'coordinator', escalate_after_review_rounds: 2, review_sizing: false, digest_hold_minutes: 0, digest_max_items: 10,
  digest_classes: PRESETS.presets[0].economy.digest_classes, coordinator_compact_above_tokens: 0, reuse_below_tokens: 0,
  budget_guard: false, pace: true, pace_margin_pct: 10, soft_pct: 70, hard_pct: 90, provider_by_headroom: true, daily_spend_cap_usd: null, preset: '',
};

// formValues is what the panel's groups read after a preset filled them: numbers as the fields' text.
function formValues(x) {
  const v = JSON.parse(JSON.stringify(x));
  ['digest_hold_minutes', 'digest_max_items', 'coordinator_compact_above_tokens', 'reuse_below_tokens', 'escalate_after_review_rounds',
    'pace_margin_pct', 'soft_pct', 'hard_pct'].forEach((k) => { v[k] = String(v[k]); });
  v.daily_spend_cap_usd = v.daily_spend_cap_usd === null ? '' : String(v.daily_spend_cap_usd);
  return v;
}

test('a preset fills every setting from the file, a null keeping the default', () => {
  const economy = PRESETS.presets.find((p) => p.name === 'economy');
  const x = P.presetValues(economy, ECONOMY_DEFAULTS);
  assert.equal(x.coordinator_compact_above_tokens, 150000);
  assert.equal(x.reuse_below_tokens, 100000);
  assert.equal(x.digest_hold_minutes, 30);
  assert.equal(x.review_sizing, true);
  assert.deepEqual(x.tiers.deep.claude, { model: 'opus', effort: 'high' });
  assert.equal(x.daily_spend_cap_usd, null);
  assert.equal(x.budget_guard, false, 'no preset turns the budget guard on');
  assert.equal(ECONOMY_DEFAULTS.tiers.deep.claude.model, '', 'filling copies, never changes the defaults');
});

test('the panel says Economy, then Economy, edited once a field differs', () => {
  const economy = PRESETS.presets.find((p) => p.name === 'economy');
  const full = P.presetValues(economy, ECONOMY_DEFAULTS);
  const v = formValues(full);
  assert.equal(P.presetDiffers(economy, full, v, '10'), false);
  const match = (values, idle) => PRESETS.presets.filter((p) => !P.presetDiffers(p, P.presetValues(p, ECONOMY_DEFAULTS), values, idle)).map((p) => p.name)[0];
  assert.equal(P.presetStatus(match(v, '10'), 'economy', PRESETS.presets), 'Economy');
  // The budget guard's switch is not a preset's.
  assert.equal(P.presetDiffers(economy, full, Object.assign({}, v, { budget_guard: true }), '10'), false);
  // One cell of the tiers table, the idle stop, or a digest class edited: Economy, edited.
  const cell = JSON.parse(JSON.stringify(v));
  cell.tiers.light.claude = { model: 'haiku', effort: 'low' };
  assert.equal(P.presetDiffers(economy, full, cell, '10'), true);
  assert.equal(P.presetStatus(match(cell, '10'), 'economy', PRESETS.presets), 'Economy, edited');
  assert.equal(P.presetDiffers(economy, full, v, '15'), true);
  assert.equal(P.presetDiffers(economy, full, Object.assign({}, v, { digest_classes: ['peer_notice'] }), '10'), true);
  // Defaults are a preset too; edited settings that no preset was applied to are Custom.
  const defaults = PRESETS.presets.find((p) => p.name === 'defaults');
  const dv = formValues(P.presetValues(defaults, ECONOMY_DEFAULTS));
  assert.equal(P.presetStatus(match(dv, '30'), '', PRESETS.presets), 'Defaults');
  assert.equal(P.presetStatus(match(cell, '30'), '', PRESETS.presets), 'Custom');
});

// X166: Concurrent workers fits the project_worker_cap_max setting, not a fixed 20 (data-model.md, "Projects"); the
// cap the project has above a lowered setting stays, and only a new value must fit.
test('Concurrent workers fits the project_worker_cap_max setting, and a cap above a lowered setting stays', () => {
  assert.equal(P.workerCapProblem(20, 3), '', 'the default ceiling is 20');
  assert.match(P.workerCapProblem(21, 3), /at most 20, the project_worker_cap_max setting/);
  assert.match(P.workerCapProblem(50, 3, 20), /project_worker_cap_max/);
  assert.equal(P.workerCapProblem(50, 3, 60), '', 'a raised setting lets 50 through');
  assert.equal(P.workerCapProblem(50, 50, 20), '', 'an unchanged cap above a lowered ceiling saves');
  assert.match(P.workerCapProblem(40, 50, 20), /at most 20/, 'a different cap above the ceiling is refused');
  assert.equal(P.workerCapProblem(10, 50, 20), '');
  assert.equal(P.workerCapProblem(0, 3, 20), '');
  for (const bad of [-1, 2.5, '', 'x']) assert.match(P.workerCapProblem(bad, 3, 60), /whole number from 0 to 60/, String(bad));
  assert.match(P.workerCapHelp(3, 20), /at most 20 \(Settings: Most workers a project may allow\)\.$/);
  assert.match(P.workerCapHelp(50, 20), /50 is above that ceiling: it stays until you change it/);
  assert.doesNotMatch(P.workerCapHelp(50, 60), /above/);
});
