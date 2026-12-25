// Terminal links use xterm.js's public link and buffer APIs; OSC 8 stays with its built-in provider.
(function (root) {
  'use strict';
  function destination(text) {
    try {
      var url = new URL(/^www\./i.test(text) ? 'https://' + text : text);
      return /^https?:$/.test(url.protocol) && url.hostname && !url.username && !url.password ? url.href : null;
    } catch (e) { return null; }
  }
  function install(term, host, open) {
    var hovered = null;
    function activate(e, text) {
      var url = destination(text);
      if (url) open(url, '_blank', 'noopener,noreferrer');
    }
    var handler = {
      activate: activate,
      hover: function (e, text, range) { hovered = { text: text, range: range }; },
      leave: function () { hovered = null; },
    };
    function link(text, range) {
      return { text: text, range: range, activate: activate,
        hover: function (e) { handler.hover(e, text, range); }, leave: handler.leave };
    }
    term.options.linkHandler = handler;
    term.registerLinkProvider({ provideLinks: function (row, callback) {
      var buf = term.buffer.active, first = row - 1, last = first;
      while (first > 0 && buf.getLine(first).isWrapped) first--;
      while (last + 1 < buf.length && buf.getLine(last + 1).isWrapped) last++;
      var text = '', cells = [];
      for (var y = first; y <= last; y++) {
        var line = buf.getLine(y);
        for (var x = 0; x < term.cols; x++) {
          var cell = line.getCell(x);
          if (!cell || cell.getWidth() === 0) continue;
          var chars = cell.getChars() || ' ';
          for (var n = 0; n < chars.length; n++) cells.push({ x: x + 1, y: y + 1 });
          text += chars;
        }
      }
      var links = [], pattern = /(?:https?:\/\/|www\.)[^\s<>]+/gi, match;
      while ((match = pattern.exec(text))) {
        var raw = match[0].replace(/[.,;:!?'"\]}]+$/, '');
        while (raw.endsWith(')') && raw.split(')').length > raw.split('(').length) raw = raw.slice(0, -1);
        if (!destination(raw)) continue;
        var range = { start: cells[match.index], end: cells[match.index + raw.length - 1] };
        if (range.start.y <= row && range.end.y >= row) links.push(link(raw, range));
      }
      callback(links);
    } });
    // Touch has no hover. Feed its position through xterm's linkifier so both providers resolve the same link.
    function point(t) {
      term.element.querySelector('.xterm-screen').dispatchEvent(new MouseEvent('mousemove', { bubbles: true, clientX: t.clientX, clientY: t.clientY }));
    }
    function at(t) {
      if (!hovered) return null;
      var box = term.element.querySelector('.xterm-screen').getBoundingClientRect();
      var x = Math.floor((t.clientX - box.left) / (box.width / term.cols)) + 1;
      var y = Math.floor((t.clientY - box.top) / (box.height / term.rows)) + 1 + term.buffer.active.viewportY;
      var r = hovered.range;
      return y >= r.start.y && y <= r.end.y && (y !== r.start.y || x >= r.start.x) &&
        (y !== r.end.y || x <= r.end.x) ? hovered : null;
    }
    var touch = null;
    host.addEventListener('touchstart', function (e) {
      touch = e.touches.length === 1 ? { x: e.touches[0].clientX, y: e.touches[0].clientY, moved: false } : null;
      if (touch) point(e.touches[0]);
    }, { capture: true, passive: true });
    host.addEventListener('touchmove', function (e) {
      if (touch && (e.touches.length !== 1 || Math.hypot(e.touches[0].clientX - touch.x, e.touches[0].clientY - touch.y) >= 8)) touch.moved = true;
    }, { capture: true, passive: true });
    host.addEventListener('touchend', function (e) {
      var link = touch && !touch.moved && e.changedTouches.length === 1 && at(e.changedTouches[0]);
      touch = null;
      if (!link) return;
      e.preventDefault();
      e.stopImmediatePropagation();
      activate(e, link.text);
    }, { capture: true, passive: false });
    host.addEventListener('touchcancel', function () { touch = null; }, { passive: true });
  }
  var api = { destination: destination, install: install };
  if (typeof module !== 'undefined' && module.exports) module.exports = api; else root.LabTermLinks = api;
})(typeof window !== 'undefined' ? window : globalThis);
