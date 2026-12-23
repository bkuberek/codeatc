'use strict';
const test = require('node:test');
const assert = require('node:assert');
const S = require('./termsize.js');

test('pageBox follows the visible viewport, so a keyboard shrinks the page and a scrolled one moves it', () => {
  assert.deepStrictEqual(S.pageBox({ height: 412.4, offsetTop: 0 }), { height: 412, top: 0 });
  assert.deepStrictEqual(S.pageBox({ height: 300, offsetTop: 120.6 }), { height: 300, top: 121 });
  assert.deepStrictEqual(S.pageBox({ height: 300, offsetTop: -3 }), { height: 300, top: 0 });
});

test('pageBox answers null when there is no visual viewport to follow', () => {
  assert.strictEqual(S.pageBox(undefined), null);
  assert.strictEqual(S.pageBox({ height: 0, offsetTop: 0 }), null);
});

test('paneFont fits the window\'s columns to the width in half pixel steps, at most the default size', () => {
  // 360 px, 80 columns of 0.6 em: 7.5 px would fit, which is below the least, so it pans at 9 px.
  assert.deepStrictEqual(S.paneFont(360, 80, 0.6, 13), { size: 9, pan: true });
  // 412 px, 60 columns: 11.44 px fits, rounded down to 11.
  assert.deepStrictEqual(S.paneFont(412, 60, 0.6, 13), { size: 11, pan: false });
  // A narrow window never grows past the default size.
  assert.deepStrictEqual(S.paneFont(412, 30, 0.6, 13), { size: 13, pan: false });
  // 412 px, 76 columns: 9.03 px fits, so no panning at the least size.
  assert.deepStrictEqual(S.paneFont(412, 76, 0.6, 13), { size: 9, pan: false });
});

test('paneFont uses the measured cell ratio, and survives a width or column count it cannot use', () => {
  assert.deepStrictEqual(S.paneFont(400, 50, 0.5, 14), { size: 14, pan: false });
  assert.deepStrictEqual(S.paneFont(400, 100, 0.55, 14), { size: 9, pan: true });
  assert.deepStrictEqual(S.paneFont(0, 80, 0.6, 13), { size: 13, pan: false });
  assert.deepStrictEqual(S.paneFont(360, 0, 0.6, 13), { size: 13, pan: false });
});

test('keyboardShown needs the visible viewport well short of its full height, not just a focused input', () => {
  assert.strictEqual(S.keyboardShown({ height: 420 }, 780), true);
  assert.strictEqual(S.keyboardShown({ height: 724 }, 780), false);
  assert.strictEqual(S.keyboardShown({ height: 780 }, 780), false);
  assert.strictEqual(S.keyboardShown(undefined, 780), false);
  assert.strictEqual(S.keyboardShown({ height: 0 }, 780), false);
});

test('FullHeight keeps the tallest height at a width and starts again when the phone turns', () => {
  const full = new S.FullHeight();
  assert.strictEqual(full.see({ width: 390, height: 780 }), 780);
  assert.strictEqual(full.see({ width: 390, height: 420 }), 780);
  assert.strictEqual(full.see({ width: 844, height: 300 }), 300);
  assert.strictEqual(full.see({ width: 844, height: 350 }), 350);
  assert.strictEqual(full.see(undefined), 350);
});
