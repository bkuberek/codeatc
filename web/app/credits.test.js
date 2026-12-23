'use strict';
const test = require('node:test');
const assert = require('node:assert');
const C = require('./credits.js');

test('the author link carries UTM tags for where it was clicked', () => {
  const u = new URL(C.authorURL('footer'));
  assert.strictEqual(u.origin, 'https://bkuberek.com');
  assert.strictEqual(u.searchParams.get('utm_source'), 'codeatc-app');
  assert.strictEqual(u.searchParams.get('utm_medium'), 'referral');
  assert.strictEqual(u.searchParams.get('utm_campaign'), 'codeatc-app');
  assert.strictEqual(u.searchParams.get('utm_content'), 'footer');
});

test('the sponsor links are https', () => {
  assert.ok(C.SPONSORS.length >= 2);
  for (const s of C.SPONSORS) assert.match(s.url, /^https:\/\//);
});
