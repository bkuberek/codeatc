'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const R = require('./roles.js');

const project = {
  slug: 'lyra', home_repository: 'lyra',
  repositories: [{ slug: 'lyra', home: true }, { slug: 'site' }],
  folders: [{ slug: 'notes', name: 'Notes' }],
};

test('templates fill the planner, the reviewer and a folder manager', () => {
  const t = R.templates(project);
  assert.equal(t.planner.lifecycle, 'standing');
  assert.equal(t.planner.home, 'lyra');
  assert.equal(t.reviewer.lifecycle, 'on_demand');
  assert.equal(t.reviewer.provider, 'other');
  assert.equal(t.reviewer.mode, 'worktree');
  assert.ok(t.reviewer.reviews);
  assert.equal(t.manager.home, 'notes');
  assert.equal(t.manager.mode, 'directory');
  assert.equal(t.manager.slug, 'notes-manager');
  assert.ok(t.manager.manages);
});

test('a home is a repository or a folder, by slug', () => {
  assert.deepEqual(R.homeOptions(project).map((o) => o[0]), ['lyra', 'site', 'notes']);
  assert.equal(R.homeKind(project, 'notes'), 'folder');
  assert.equal(R.homeKind(project, 'site'), 'repository');
});

test('roleBody sends every field when adding, and the changed ones when editing', () => {
  const v = { slug: 'planner', name: ' Planner ', lifecycle: 'standing', home: 'lyra', mode: 'checkout', provider: 'claude', max_sessions: '1', coordinator_may_start: true, folders: ['notes'] };
  const body = R.roleBody(v, null, project);
  assert.equal(body.slug, 'planner');
  assert.equal(body.name, 'Planner');
  assert.deepEqual(body.folders, ['notes']);
  assert.equal(body.max_sessions, 1);
  // A folder home runs in the folder, whatever the mode field says.
  assert.equal(R.roleBody(Object.assign({}, v, { home: 'notes', mode: 'worktree' }), null, project).mode, 'directory');
  // Its home is not one of its folders too.
  assert.deepEqual(R.roleBody(Object.assign({}, v, { home: 'notes' }), null, project).folders, []);
  const stored = { slug: 'planner', name: 'Planner', description: '', instructions: '', lifecycle: 'standing', home: 'lyra', mode: 'checkout',
    provider: 'claude', model: '', machine_id: null, max_sessions: 1, coordinator_may_start: true, reviews: false, folders: ['notes'] };
  assert.deepEqual(R.roleBody(v, stored, project), {});
  assert.deepEqual(R.roleBody(Object.assign({}, v, { provider: 'codex' }), stored, project), { provider: 'codex' });
});

test('roleBody refuses what the console would', () => {
  const v = { slug: 'planner', name: 'Planner', home: 'lyra', max_sessions: 1 };
  for (const slug of ['', 'Planner', '1x', 'owner', 'coordinator']) {
    assert.throws(() => R.roleBody(Object.assign({}, v, { slug }), null, project), /slug/);
  }
  assert.throws(() => R.roleBody(Object.assign({}, v, { name: '' }), null, project), /name/);
  assert.throws(() => R.roleBody(Object.assign({}, v, { home: '' }), null, project), /home/);
  assert.throws(() => R.roleBody(Object.assign({}, v, { max_sessions: 6 }), null, project), /1 to 5/);
  assert.throws(() => R.roleBody(Object.assign({}, v, { description: 'two\nlines' }), null, project), /one line/);
});

// The store refuses any control character in a name and a description (unicode.IsControl), so the form does too.
test('roleBody refuses every control character in a name and a description', () => {
  const v = { slug: 'planner', name: 'Planner', home: 'lyra', max_sessions: 1 };
  for (const c of ['\t', '\0', '\x1b', '\x7f', '\x85', '\x9f', '\n', '\r']) {
    assert.throws(() => R.roleBody(Object.assign({}, v, { name: 'a' + c + 'b' }), null, project), /name is one line/, JSON.stringify(c));
    assert.throws(() => R.roleBody(Object.assign({}, v, { description: 'a' + c + 'b' }), null, project), /description is one line/, JSON.stringify(c));
  }
  assert.doesNotThrow(() => R.roleBody(Object.assign({}, v, { name: 'Plänner é', description: 'a, b' }), null, project));
});

test('a card offers what its role allows', () => {
  const standing = { lifecycle: 'standing', max_sessions: 1, sessions: [] };
  assert.deepEqual(R.actions(standing), ['start', 'adopt', 'edit', 'delete']);
  assert.deepEqual(R.actions(Object.assign({}, standing, { lane_id: 'L', adopted: false })), ['restart', 'adopt', 'release', 'edit', 'delete']);
  assert.deepEqual(R.actions(Object.assign({}, standing, { lane_id: 'L', sessions: [{ state: 'idle' }] })), ['release', 'message', 'edit', 'delete']);
  const onDemand = { lifecycle: 'on_demand', max_sessions: 2, sessions: [{ state: 'working' }] };
  assert.deepEqual(R.actions(onDemand), ['launch', 'edit', 'delete']);
  assert.deepEqual(R.actions(Object.assign({}, onDemand, { max_sessions: 1 })), ['edit', 'delete']);
});

test('the summary names the provider, the machine and the home', () => {
  assert.equal(R.summary({ provider: 'other', lifecycle: 'on_demand', max_sessions: 2, home: 'lyra', home_kind: 'repository', mode: 'worktree', machine: '' }),
    'The other provider · on the coordinator’s machine · in a worktree of lyra · up to 2 at once');
  assert.equal(R.summary({ provider: 'claude', model: 'opus', lifecycle: 'standing', home: 'notes', home_kind: 'folder', machine: 'alpha' }),
    'Claude Code (opus) · on alpha · in the folder notes');
});

test('random is a provider, and Coordinator chooses is a choice of the provider list for on-demand roles', function () {
  const project = { repositories: [{ slug: 'example' }] };
  const values = { slug: 'reviewer', name: 'Reviewer', lifecycle: 'on_demand', home: 'example', provider: 'random' };
  const random = R.roleBody(values, null, project);
  assert.equal(random.provider, 'random');
  assert.equal(random.coordinator_chooses, false);
  const chooses = R.roleBody({ ...values, provider: R.CHOOSES, model: 'some-model' }, null, project);
  assert.equal(chooses.provider, 'other');
  assert.equal(chooses.model, '');
  assert.equal(chooses.coordinator_chooses, true);
  assert.equal(R.providerChoice({ ...chooses }), R.CHOOSES);
  assert.equal(R.providerChoice({ provider: 'codex' }), 'codex');
  assert.match(R.summary({ ...chooses, home_kind: 'repository' }), /^The coordinator chooses the provider and model/);
  assert.throws(() => R.roleBody({ ...values, provider: R.CHOOSES, lifecycle: 'standing' }, null, project), /on-demand/);
  // Leaving Coordinator chooses for a provider of its own turns the choice off.
  assert.equal(R.roleBody({ ...values, provider: 'codex' }, { ...chooses, machine_id: '' }, project).coordinator_chooses, false);
});

test('reviewer template supports branch review with commit-pinned approval', () => {
 const reviewer = R.templates({}).reviewer;
 assert.ok(reviewer.instructions.includes('pull request or branch and exact commit'));
 assert.ok(reviewer.instructions.includes('[review approve] <branch>@<sha>'));
});

test('machine choice is independent of provider choice and round trips edits', () => {
  const v = { slug: 'planner', name: 'Planner', lifecycle: 'standing', home: 'lyra', provider: 'claude', machine: 'choose' };
  const body = R.roleBody(v, null, project);
  assert.equal(body.machine_choice, 'choose');
  assert.equal(body.machine, '');
  assert.equal(body.coordinator_chooses, false);
  const stored = { ...body, machine_id: null };
  assert.deepEqual(R.roleBody(v, stored, project), {});
  assert.deepEqual(R.roleBody({ ...v, machine: 'alpha' }, stored, project), { machine: 'alpha', machine_choice: 'configured' });
  assert.deepEqual(R.roleBody({ ...v, machine: '' }, stored, project), { machine_choice: 'configured' });
  assert.match(R.summary({ ...stored, home_kind: 'repository' }), /coordinator chooses the machine/);
});

// The store counts the name, description and instructions in UTF-8 bytes (protocol.MaxRole*), so the browser does too.
test('roleBody refuses a name, description or instructions over the store’s byte limits', () => {
  const v = { slug: 'planner', name: 'Planner', home: 'lyra', max_sessions: 1 };
  const description = 'é'.repeat(300); // 300 characters, 600 bytes
  assert.equal(Buffer.byteLength(description), 600);
  assert.throws(() => R.roleBody(Object.assign({}, v, { description }), null, project), /description is one line of at most 500 bytes/);
  assert.doesNotThrow(() => R.roleBody(Object.assign({}, v, { description: 'é'.repeat(250) }), null, project));
  assert.throws(() => R.roleBody(Object.assign({}, v, { name: 'é'.repeat(101) }), null, project), /name is one line of at most 200 bytes/);
  assert.doesNotThrow(() => R.roleBody(Object.assign({}, v, { name: 'é'.repeat(100) }), null, project));
  assert.throws(() => R.roleBody(Object.assign({}, v, { instructions: '€'.repeat(22000) }), null, project), /64 KiB/);
  assert.doesNotThrow(() => R.roleBody(Object.assign({}, v, { instructions: '€'.repeat(21845) }), null, project));
});

test('the start dialog says when a review is sized to the work, and which tier it takes', () => {
  const on = { economy: { review_sizing: true } }, off = { economy: { review_sizing: false } };
  const lane = { handle: 'example-worker-1', tier: 'light' };
  const chooses = { reviews: true, coordinator_chooses: true, tier: '' };
  const deep = { reviews: true, coordinator_chooses: false, tier: 'deep' };
  const own = { reviews: true, coordinator_chooses: false, tier: '', model: 'sonnet' };
  assert.equal(R.reviewTier(on, chooses, lane).sized, 'light');
  assert.match(R.reviewTier(on, deep, lane).text, /runs at Light, the tier of example-worker-1, unless you pick a tier/);
  assert.equal(R.reviewTier(on, own, lane).sized, '');
  assert.match(R.reviewTier(on, own, lane).text, /keeps them/);
  assert.equal(R.reviewTier(on, deep, null).sized, '');
  assert.match(R.reviewTier(on, deep, null).text, /Otherwise its own tier, Deep/);
  assert.equal(R.reviewTier(on, deep, { handle: 'example', tier: 'coordinator' }).sized, '');
  assert.equal(R.reviewTier(off, deep, lane).sized, '');
  assert.equal(R.reviewTier(off, deep, lane).text, 'Blank: its own tier, Deep.');
  assert.equal(R.reviewTier(on, { ...deep, reviews: false }, lane).sized, '');
});

test('a standing stream coordinator card offers start, adopt, release and message as its state allows', () => {
  const streams = [{ slug: 'billing', lead: 'standing' }, { slug: 'web', lead: 'none' }, { slug: 'search', lead: 'standing' }];
  assert.deepEqual(R.standingStreams({ streams }).map((s) => s.slug), ['billing', 'search']);
  assert.deepEqual(R.standingStreams({}), []);
  assert.deepEqual(R.streamActions({ lead: 'standing', coordinator_lane_id: null, state: '' }, true), ['start', 'adopt']);
  assert.deepEqual(R.streamActions({ lead: 'standing', coordinator_lane_id: 'L1', state: 'idle' }, true), ['release', 'message']);
  assert.deepEqual(R.streamActions({ lead: 'standing', coordinator_lane_id: 'L1', state: 'pending' }, true), ['release', 'message']);
  assert.deepEqual(R.streamActions({ lead: 'standing', coordinator_lane_id: 'L1', state: 'ended' }, true), ['restart', 'adopt', 'release']);
  assert.deepEqual(R.streamActions({ lead: 'standing', coordinator_lane_id: 'L1', coordinator_adopted: true, state: 'ended' }, true), ['start', 'adopt', 'release']);
  // With standing_leads_allowed off the stream keeps the one it has and gets no new one.
  assert.deepEqual(R.streamActions({ lead: 'standing', coordinator_lane_id: null, state: '' }, false), []);
  assert.deepEqual(R.streamActions({ lead: 'standing', coordinator_lane_id: 'L1', state: 'working' }, false), ['release', 'message']);
});

test('a stream adopts a live worker or session of the owner, of the stream or of none', () => {
  const sessions = [
    { lane_id: 'a', state: 'idle', role: 'worker' },
    { lane_id: 'b', state: 'idle', role: 'driven', stream: { slug: 'billing' } },
    { lane_id: 'c', state: 'idle', role: 'worker', stream: { slug: 'web' } },
    { lane_id: 'd', state: 'idle', role: 'coordinator' },
    { lane_id: 'e', state: 'pending', role: 'worker' },
    { lane_id: 'f', state: 'ended', role: 'worker' },
  ];
  assert.deepEqual(R.streamCandidates({ slug: 'billing' }, sessions).map((s) => s.lane_id), ['a', 'b']);
});

// Go's strings.TrimSpace strips U+0085 (next line); the form trims the same, so the store sees what the form checked.
test('roleBody trims U+0085 as the store does', () => {
  const b = R.roleBody(Object.assign({ slug: 'planner', lifecycle: 'standing', home: 'lyra', mode: 'checkout', provider: 'claude', max_sessions: '1' }, { name: '\u0085Lead\u0085' }), null, project);
  assert.equal(b.name, 'Lead');
});
