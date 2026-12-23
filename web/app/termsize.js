// The sizing math of the terminal page (terminal.md, "Attach relay"), apart from the DOM so that node can test it:
// where the page sits above a phone's keyboard, and how large the font of a read-only terminal is so that the
// columns of the tmux window fit the screen's width.
(function (root) {
  'use strict';

  // The smallest font a read-only terminal uses to fit the window's columns; a window wider than that is panned.
  var MIN_FONT = 9;
  // The width of a cell as a share of the font size, when the page has not measured the font.
  var DEFAULT_RATIO = 0.6;

  // pageBox says where the page sits: the visible viewport's height, and how far down the layout viewport the visible
  // one starts (a keyboard that does not resize the layout viewport can scroll it). The terminal gets what the header
  // and the key bar leave of that height. It answers null for a browser with no visual viewport, or one that reports
  // none, and then the page keeps its CSS height.
  function pageBox(viewport) {
    if (!viewport || !(viewport.height > 0)) return null;
    return { height: Math.round(viewport.height), top: Math.max(0, Math.round(viewport.offsetTop || 0)) };
  }

  // paneFont chooses the font size at which `cols` columns of a cell `ratio` wide (as a share of the font size) fit
  // `width` pixels: the largest in steps of half a pixel, at most `max` and at least MIN_FONT. `pan` says the columns
  // do not fit even at the least size, so the screen scrolls sideways.
  function paneFont(width, cols, ratio, max) {
    var ceiling = Math.max(max || MIN_FONT, MIN_FONT);
    if (!(width > 0) || !(cols > 0)) return { size: ceiling, pan: false };
    var fit = Math.floor((width / (cols * (ratio > 0 ? ratio : DEFAULT_RATIO))) * 2) / 2;
    return { size: Math.min(ceiling, Math.max(MIN_FONT, fit)), pan: fit < MIN_FONT };
  }

  // keyboardShown says whether a phone's keyboard is up: the visible viewport is shorter than `fullHeight`, its
  // height with no keyboard, by at least KEYBOARD_MIN px (more than a browser's toolbar). The page resizes its
  // content for the keyboard, so the layout viewport shrinks too and cannot be the measure. An input can keep the
  // focus with the keyboard closed (Back on Android), so the focus alone does not say it. No viewport: not shown.
  var KEYBOARD_MIN = 120;
  function keyboardShown(viewport, fullHeight) {
    if (!viewport || !(viewport.height > 0) || !(fullHeight > 0)) return false;
    return fullHeight - viewport.height >= KEYBOARD_MIN;
  }

  // FullHeight remembers the visible viewport's height with no keyboard: the tallest it has been at this width. A
  // new width (the phone turned) starts again from the height now.
  function FullHeight() { this.width = 0; this.height = 0; }
  FullHeight.prototype.see = function (viewport) {
    if (!viewport || !(viewport.height > 0)) return this.height;
    if (Math.round(viewport.width) !== this.width) { this.width = Math.round(viewport.width); this.height = 0; }
    this.height = Math.max(this.height, viewport.height);
    return this.height;
  };

  var S = { MIN_FONT: MIN_FONT, DEFAULT_RATIO: DEFAULT_RATIO, pageBox: pageBox, paneFont: paneFont, keyboardShown: keyboardShown, FullHeight: FullHeight };
  if (typeof module !== 'undefined' && module.exports) module.exports = S; else root.LabTermSize = S;
})(typeof window !== 'undefined' ? window : globalThis);
