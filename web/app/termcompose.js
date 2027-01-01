// The compose line's restore rule (terminal.md, "Attach relay"), apart from the DOM so that node can test it.
(function (root) {
  'use strict';

  // restoreLine puts a line that was not sent back into the compose line. Lines come back in the order they were
  // queued: each goes after the lines already restored (kept, the text the compose line starts with), and before
  // whatever the owner typed since. It answers the new value and the new kept text.
  function restoreLine(value, kept, text) {
    var has = !!kept && value.slice(0, kept.length) === kept && (value.length === kept.length || value[kept.length] === '\n');
    var rest = has ? value.slice(kept.length + 1) : value;
    var keptNow = has ? kept + '\n' + text : text;
    return { value: rest ? keptNow + '\n' + rest : keptNow, kept: keptNow };
  }

  var C = { restoreLine: restoreLine };
  if (typeof module !== 'undefined' && module.exports) module.exports = C; else root.LabTermCompose = C;
})(typeof window !== 'undefined' ? window : globalThis);
