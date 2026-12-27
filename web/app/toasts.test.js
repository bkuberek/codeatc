'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');

function ui() {
  const window = { LabUtil: {} };
  vm.runInNewContext(fs.readFileSync(require.resolve('./ui.js'), 'utf8'), { window });
  return window.LabUI;
}

// A parent that adopts the nodes appended to it, as the DOM does.
function parent() {
  return { appended: 0, appendChild(n) { n.parentNode = this; this.appended++; return n; } };
}

test('toasts live in the full-screen element while one shows, since nothing else is drawn then', () => {
  const UI = ui();
  const body = parent(), frame = parent();
  assert.equal(UI.toastParent({ body, fullscreenElement: null }), body);
  assert.equal(UI.toastParent({ body, fullscreenElement: frame }), frame);
});

test('the toast host moves into the full-screen element and back, and stays where it already is', () => {
  const UI = ui();
  const body = parent(), frame = parent(), host = { parentNode: null };
  UI.placeToasts(host, { body, fullscreenElement: null });
  assert.equal(host.parentNode, body);
  UI.placeToasts(host, { body, fullscreenElement: null });
  assert.equal(body.appended, 1, 'a host that is in place is not moved');
  UI.placeToasts(host, { body, fullscreenElement: frame });
  assert.equal(host.parentNode, frame, 'full screen starts');
  UI.placeToasts(host, { body, fullscreenElement: null });
  assert.equal(host.parentNode, body, 'full screen ends');
});
