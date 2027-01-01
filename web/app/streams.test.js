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
  assert.throws(() => S.streamBody({ name: 'x', paths: 'a/', slug: 'Billing' }, null), /slug/);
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
