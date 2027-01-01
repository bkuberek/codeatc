'use strict';
// Run with `node --test web/app`.
const test = require('node:test');
const assert = require('node:assert/strict');
const S = require('./streams.js');

const UUID = '0b6f3c1e-1111-4a2b-9c3d-000000000001';

test('a tracker project scope is offered only with Linear, a label with any tracker', () => {
  assert.deepEqual(S.scopeOptions('none').map((o) => o[0]), ['none']);
  assert.deepEqual(S.scopeOptions('github').map((o) => o[0]), ['none', 'label']);
  assert.deepEqual(S.scopeOptions('linear').map((o) => o[0]), ['none', 'tracker_project', 'label']);
});

test('adding sends every field; editing only what changed', () => {
  const added = S.streamBody({ name: ' Billing ', scope_kind: 'tracker_project', scope_ref: UUID, paths: 'services/api/billing/\n\n services/worker/ ', notes_root: 'shop', notes_path: 'docs/billing.md', max_workers: '2' }, null);
  assert.deepEqual(added, { name: 'Billing', scope: { kind: 'tracker_project', ref: UUID }, paths: ['services/api/billing/', 'services/worker/'],
    notes: { root: 'shop', path: 'docs/billing.md' }, max_workers: 2 });
  assert.deepEqual(S.streamBody({ name: 'Web', scope_kind: 'none', paths: 'services/web/', max_workers: '' }, null), { name: 'Web', paths: ['services/web/'] });
  const s = { name: 'Billing', scope: { kind: 'tracker_project', ref: UUID }, paths: ['a/'], notes: { root: 'shop', path: 'n.md' }, max_workers: 2 };
  assert.deepEqual(S.streamBody({ name: 'Billing', scope_kind: 'tracker_project', scope_ref: UUID, paths: 'a/', notes_root: 'shop', notes_path: 'n.md', max_workers: '2' }, s), {});
  assert.deepEqual(S.streamBody({ name: 'Billing', scope_kind: 'tracker_project', scope_ref: UUID, paths: 'a/', notes_root: 'shop', notes_path: '', max_workers: '' }, s),
    { notes: null, max_workers: null });
});

test('a stream refuses what the console would refuse, before anything is sent', () => {
  assert.throws(() => S.streamBody({ name: ' ' }, null), /name/);
  assert.throws(() => S.streamBody({ name: 'x', scope_kind: 'none', paths: '' }, null), /scope or paths/);
  assert.throws(() => S.streamBody({ name: 'x', scope_kind: 'tracker_project', scope_ref: 'billing' }, null), /UUID/);
  assert.throws(() => S.streamBody({ name: 'x', scope_kind: 'label', scope_ref: '' }, null), /label/);
  assert.throws(() => S.streamBody({ name: 'x', paths: 'a/', max_workers: '21' }, null), /cap/);
  assert.throws(() => S.streamBody({ name: 'x', paths: 'a/', max_workers: '-1' }, null, 50), /whole number from 0/);
  assert.throws(() => S.streamBody({ name: 'x', paths: 'a/', max_workers: '2.5' }, null, 50), /whole number from 0/);
  assert.throws(() => S.streamBody({ name: 'x', paths: 'a/', slug: 'Billing' }, null), /slug/);
});

// X166: the ceiling of a stream's cap is the project_worker_cap_max setting, not a fixed 20 (data-model.md,
// "Workstreams"); a cap the stream has above a lowered ceiling stays, and only a new value must fit.
test('a stream cap fits the project_worker_cap_max setting, and one above a lowered setting stays', () => {
  assert.throws(() => S.streamBody({ name: 'x', paths: 'a/', max_workers: '50' }, null, 20), /at most 20, the project_worker_cap_max setting/);
  assert.equal(S.streamBody({ name: 'x', paths: 'a/', max_workers: '50' }, null, 60).max_workers, 50, 'a raised setting lets 50 through');
  assert.equal(S.streamBody({ name: 'x', paths: 'a/', max_workers: '20' }, null).max_workers, 20, 'the default ceiling is 20');
  const s = { name: 'Web', scope: { kind: 'none' }, paths: ['a/'], notes: null, max_workers: 50, lead: 'none' };
  assert.deepEqual(S.streamBody({ name: 'Web 2', scope_kind: 'none', paths: 'a/', max_workers: '50' }, s, 20), { name: 'Web 2' },
    'an unchanged cap above the ceiling saves the other fields');
  assert.throws(() => S.streamBody({ name: 'Web', scope_kind: 'none', paths: 'a/', max_workers: '40' }, s, 20), /project_worker_cap_max/,
    'a different cap above the ceiling is refused');
  assert.deepEqual(S.streamBody({ name: 'Web', scope_kind: 'none', paths: 'a/', max_workers: '10' }, s, 20), { max_workers: 10 });
  assert.deepEqual(S.streamBody({ name: 'Web', scope_kind: 'none', paths: 'a/', max_workers: '' }, s, 20), { max_workers: null });
  assert.equal(S.capAbove(s, 20), true);
  assert.equal(S.capAbove(s, 50), false);
  assert.match(S.capHelp(s, 20), /up to 20 .*50 is above that ceiling/);
  assert.doesNotMatch(S.capHelp(s, 60), /above/);
});

test('Make a stream posts the tracker project as the scope, named by it', () => {
  assert.deepEqual(S.proposalBody({ id: UUID, name: 'Search', count: 7 }), { name: 'Search', scope: { kind: 'tracker_project', ref: UUID } });
  assert.equal(S.scopeText({ scope: { kind: 'label', ref: 'search' } }), 'label search');
  assert.equal(S.scopeText({ scope: { kind: 'none' } }), 'paths only');
});

test('a stream takes a standing lead only while the project allows it, or keeps the one it has', () => {
  assert.deepEqual(S.leadOptions({ standing_leads_allowed: true }, null).map((o) => o[0]), ['none', 'standing', 'on_demand']);
  assert.deepEqual(S.leadOptions({ standing_leads_allowed: false }, null).map((o) => o[0]), ['none', 'on_demand']);
  assert.deepEqual(S.leadOptions({ standing_leads_allowed: false }, { lead: 'standing' }).map((o) => o[0]), ['none', 'standing', 'on_demand']);
  assert.equal(S.streamBody({ name: 'x', paths: 'a/', lead: 'standing' }, null).lead, 'standing');
  assert.equal(S.streamBody({ name: 'x', paths: 'a/', lead: 'none' }, null).lead, undefined);
  const s = { name: 'x', paths: ['a/'], scope: { kind: 'none' }, lead: 'standing' };
  assert.deepEqual(S.streamBody({ name: 'x', paths: 'a/', lead: 'standing' }, s), {});
  assert.deepEqual(S.streamBody({ name: 'x', paths: 'a/', lead: 'none' }, s), { lead: 'none' });
});

test('a stream sends its lead only when it is on demand or changed, and refuses another', () => {
  assert.deepEqual(S.streamBody({ name: 'Web', scope_kind: 'none', paths: 'services/web/', lead: 'on_demand' }, null), { name: 'Web', paths: ['services/web/'], lead: 'on_demand' });
  assert.deepEqual(S.streamBody({ name: 'Web', scope_kind: 'none', paths: 'services/web/', lead: 'none' }, null), { name: 'Web', paths: ['services/web/'] });
  const s = { name: 'Web', scope: { kind: 'none' }, paths: ['services/web/'], notes: null, max_workers: null, lead: 'none' };
  assert.deepEqual(S.streamBody({ name: 'Web', scope_kind: 'none', paths: 'services/web/', lead: 'on_demand' }, s), { lead: 'on_demand' });
  assert.deepEqual(S.streamBody({ name: 'Web', scope_kind: 'none', paths: 'services/web/', lead: 'none' }, s), {});
  assert.throws(() => S.streamBody({ name: 'Web', paths: 'a/', lead: 'sometimes' }, null), /lead/);
});

test('an on-demand stream says leads are off while the project does not allow them', () => {
  const onDemand = { lead: 'on_demand' };
  assert.match(S.leadNote({ leads_allowed: false }, onDemand), /Leads are off/);
  assert.equal(S.leadNote({ leads_allowed: true }, onDemand), '');
  assert.equal(S.leadNote({ leads_allowed: false }, { lead: 'none' }), '');
});
