'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const W = require('./work.js');

test('YouTrack Settings preserves its reference and API configuration across saves', () => {
  const config = { url: 'https://tracker.example.com/youtrack', token_file: '/config/youtrack.toml' };
  const form = { kind: 'youtrack', ref: 'PRJ', apiConfig: config, machine: '', stateMap: { triage: 'backlog' } };
  const patch = W.trackerPatch({ tracker_kind: 'none' }, form);
  assert.deepEqual(patch, { tracker_kind: 'youtrack', tracker_ref: 'PRJ', tracker_config: { ...config, state_map: { triage: 'backlog' } } });
  assert.deepEqual(W.trackerPatch(patch, form), {});
});
