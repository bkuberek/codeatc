// The live feed: one server-sent event stream of the console's event log (console-api.md, "Events"), shared by every
// view. A view asks to be told when something it shows may have changed, and reads again; the events carry no
// state of their own, so a missed event costs nothing. The browser reconnects by itself and sends Last-Event-ID.
(function (root) {
  'use strict';

  var source = null;
  var listeners = [];
  var status = 'connecting';
  var statusListeners = [];
  var retry = null;
  var backoff = 5000; // the next wait before asking again: 5 s doubling to 60 s, back to 5 s once a stream opens

  function setStatus(next) {
    if (next === status) return;
    var was = status;
    status = next;
    statusListeners.slice().forEach(function (fn) { fn(next, was); });
  }

  function start() {
    if (source) return;
    root.clearTimeout(retry);
    source = new root.EventSource(root.LabAPI.eventStreamURL);
    source.addEventListener('event', function (e) {
      var ev;
      try { ev = JSON.parse(e.data); } catch (err) { return; }
      listeners.slice().forEach(function (fn) { fn(ev); });
    });
    source.onopen = function () { backoff = 5000; setStatus('live'); };
    source.onerror = function () {
      if (source.readyState !== root.EventSource.CLOSED) { setStatus('reconnecting'); return; }
      // The browser gave up: the session may be over. Ask, which sends a signed-out browser to sign in.
      setStatus('closed');
      source = null;
      check();
    };
  }

  // check asks for the session after a wait and opens the feed again when it answers. The wait starts at 5 seconds and
  // doubles up to a minute, with 20 % of jitter either way so tabs left open through a console restart do not retry
  // together. It is not reset by an answer, only by a stream that opens, so a console that answers but whose stream
  // keeps closing (a proxy that refuses SSE) is asked less and less often. A signed-out browser is on its way to sign
  // in (LabAPI sends it); any other failure asks again.
  function check() {
    var wait = backoff;
    backoff = Math.min(backoff * 2, 60000);
    root.clearTimeout(retry);
    retry = root.setTimeout(function () {
      root.LabAPI.session().then(start, function (e) {
        if (source || (e && e.status === 401 && e.code === 'session_required')) return;
        check();
      });
    }, Math.round(wait * (0.8 + 0.4 * root.Math.random())));
  }

  // watch calls fn (debounced) when an event whose type starts with one of the prefixes arrives, when the feed comes
  // back after a break, and every `every` milliseconds as a fallback. It answers a function that stops it.
  function watch(opts, fn) {
    var wait = opts.delay || 400;
    var timer = null;
    function soon() {
      if (timer) return;
      timer = root.setTimeout(function () { timer = null; fn(); }, wait);
    }
    function onEvent(ev) {
      if (!opts.types || opts.types.some(function (p) { return ev.type.indexOf(p) === 0; })) {
        if (!opts.match || opts.match(ev)) soon();
      }
    }
    function onStatus(now, was) { if (now === 'live' && was !== 'connecting') soon(); }
    listeners.push(onEvent);
    statusListeners.push(onStatus);
    var poll = opts.every ? root.setInterval(fn, opts.every) : null;
    start();
    return function stop() {
      listeners = listeners.filter(function (l) { return l !== onEvent; });
      statusListeners = statusListeners.filter(function (l) { return l !== onStatus; });
      root.clearTimeout(timer);
      if (poll) root.clearInterval(poll);
    };
  }

  // subscribe delivers each event without debounce; consumers retain only the metadata they need.
  function subscribe(fn) {
    listeners.push(fn);
    start();
    return function () { listeners = listeners.filter(function (listener) { return listener !== fn; }); };
  }

  function onStatus(fn) {
    statusListeners.push(fn);
    fn(status, status);
    start();
  }

  root.LabLive = { watch: watch, subscribe: subscribe, onStatus: onStatus, status: function () { return status; } };
})(window);
