// Keyed redraws (console-api.md, "Kept cards"): a list that is drawn again keeps the nodes it already has, and a node
// moves only when its place changes, so a kept node keeps its focus and a press held on it. The pure part, stayingPlaces,
// runs under `node --test web/app`.
(function (root) {
  'use strict';

  // stayingPlaces says which nodes of a wanted order keep their place: places[i] is the current index of the i-th wanted
  // node (-1 for a new one), and the nodes that stay are a longest run whose current indices rise, so the fewest move.
  function stayingPlaces(places) {
    var tails = [], prev = new Array(places.length), stay = places.map(function () { return false; });
    places.forEach(function (p, i) {
      if (p < 0) return;
      var lo = 0, hi = tails.length;
      while (lo < hi) { var mid = (lo + hi) >> 1; if (places[tails[mid]] < p) lo = mid + 1; else hi = mid; }
      prev[i] = lo > 0 ? tails[lo - 1] : -1;
      tails[lo] = i;
    });
    for (var i = tails.length ? tails[tails.length - 1] : -1; i >= 0; i = prev[i]) stay[i] = true;
    return stay;
  }

  // placeChildren makes parent's children the nodes of want, in order: the children not wanted are removed first, and
  // only the nodes whose place changed are moved, so a kept node that did not move keeps its focus and a press on it.
  function placeChildren(parent, want) {
    var wanted = new Set(want);
    Array.prototype.slice.call(parent.children).forEach(function (c) { if (!wanted.has(c)) c.remove(); });
    var at = new Map();
    Array.prototype.forEach.call(parent.children, function (c, i) { at.set(c, i); });
    var stay = stayingPlaces(want.map(function (n) { return at.has(n) ? at.get(n) : -1; }));
    for (var i = want.length - 1, next = null; i >= 0; i--) {
      if (!stay[i]) parent.insertBefore(want[i], next);
      next = want[i];
    }
  }

  var P = { stayingPlaces: stayingPlaces, placeChildren: placeChildren };
  if (typeof module !== 'undefined' && module.exports) module.exports = P; else root.LabPlace = P;
})(typeof window !== 'undefined' ? window : globalThis);
