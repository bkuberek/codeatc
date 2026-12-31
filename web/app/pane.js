// The pane view (terminal.md, "Pane view"): a session's screen as text, for a phone or a quick look, with a field and
// a few keys to type into it. The screen arrives as server-sent events and is drawn from its colour codes into
// classes; nothing from the screen is ever put in as markup.
(function (root) {
  'use strict';
  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI;
  var h = U.h;

  // The keys of the key bar, in the pane's key grammar (internal/protocol/panekeys.go).
  var KEYS = [['Esc', 'Escape'], ['Tab', 'Tab'], ['↑', 'Up'], ['↓', 'Down'], ['←', 'Left'], ['→', 'Right'], ['Enter', 'Enter'], ['^C', 'Ctrl-C'], ['^D', 'Ctrl-D'], ['y', 'y'], ['n', 'n']];

  function drawScreen(pre, text) {
    U.clear(pre);
    U.ansiSegments(text).forEach(function (seg) {
      pre.appendChild(seg.cls ? h('span', { class: seg.cls, text: seg.text }) : document.createTextNode(seg.text));
    });
  }

  function paneView(host, params) {
    var lane = params.lane;
    var session = null;
    var source = null;
    var screen = h('pre', { class: 'screen', tabindex: '0', 'aria-label': 'Session screen' }, 'Connecting…');
    var status = h('p', { class: 'note' });
    var observedBox = h('input', { type: 'checkbox', id: 'observed-ok' });
    var observedRow = h('label', { class: 'toggle hidden' }, observedBox, ' I know this session was not started by the console, and I want to type into it');
    var field = h('input', { type: 'text', class: 'grow', placeholder: 'Type to the session', 'aria-label': 'Text to type', autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false' });
    var title = h('h1', { text: 'Pane' });
    var scrollback = h('pre', { class: 'screen small hidden' });

    // send types the input into the session and answers whether it went: null when it was refused before it left
    // (an observed session without the confirmation), else a promise of true when the console took it and false when
    // it failed, with the failure shown.
    function send(input) {
      var observed = session && session.kind === 'observed';
      if (observed && !observedBox.checked) { UI.toast('Tick the confirmation first.', 'error'); return null; }
      return API.paneInput(lane, input, observed).then(function () { return true; }, function (err) { UI.toast(UI.messageOf(err), 'error'); return false; });
    }

    // A text send takes at least 700 ms (the Enter follows the text), so a second Enter or a double tap on Send would
    // type the text twice: while one is out, Send is off and a submit does nothing. The field is cleared only when the
    // text went, and only if the owner has not typed more meanwhile. The keys stay repeatable.
    var sending = false;
    var sendButton = h('button', { class: 'btn primary', type: 'submit', text: 'Send' });
    var form = h('form', { class: 'pane-input', onsubmit: function (e) {
      e.preventDefault();
      if (sending) return;
      var text = field.value;
      if (text === '') { send({ key: 'Enter' }); return; }
      var out = send({ text: text, enter: true });
      if (!out) return;
      sending = true;
      sendButton.disabled = true;
      out.then(function (sent) {
        sending = false;
        sendButton.disabled = false;
        if (sent && field.value === text) field.value = '';
      });
    } }, field, sendButton);
    var keys = h('div', { class: 'keys' }, KEYS.map(function (k) {
      return h('button', { class: 'btn small', type: 'button', text: k[0], onclick: function () { send({ key: k[1] }); } });
    }));

    // The links name the session as the address did; once the session is read they are written with its handle.
    var sessionLink = UI.link('#/sessions/' + encodeURIComponent(lane), 'session');
    var terminalLink = UI.action('a', { class: 'btn', href: '/terminal?lane=' + encodeURIComponent(lane), text: 'Terminal' });
    host.appendChild(h('div', { class: 'page-head' }, h('div', null,
      h('p', { class: 'crumbs' }, UI.link('#/', 'Sessions'), ' / ', sessionLink, ' / pane'), title),
      h('div', { class: 'btn-row' },
        terminalLink,
        h('button', { class: 'btn', type: 'button', text: 'Scrollback', onclick: loadScrollback }))));
    host.appendChild(status);
    host.appendChild(scrollback);
    host.appendChild(screen);
    host.appendChild(observedRow);
    host.appendChild(form);
    host.appendChild(keys);

    function loadScrollback() {
      UI.run(API.paneScrollback(lane, 200)).then(function (r) {
        if (!r) return;
        scrollback.classList.remove('hidden');
        drawScreen(scrollback, r.lines || '');
        scrollback.scrollTop = scrollback.scrollHeight;
      });
    }

    // explain finds out why the stream could not open: an EventSource does not show the refusal it was given.
    function explain() {
      var ctl = new AbortController();
      root.fetch(API.paneURL(lane), { credentials: 'same-origin', headers: { Accept: 'application/json' }, signal: ctl.signal }).then(function (r) {
        if (r.ok) { ctl.abort(); status.textContent = 'The connection was lost. Reload the page to try again.'; return null; }
        return r.json().then(function (b) { status.textContent = (b.error && b.error.message) || ('HTTP ' + r.status); }, function () { status.textContent = 'HTTP ' + r.status; });
      }).catch(function () { status.textContent = 'The console could not be reached.'; });
    }

    function open() {
      source = new root.EventSource(API.paneURL(lane));
      source.addEventListener('screen', function (e) {
        status.textContent = '';
        try { drawScreen(screen, JSON.parse(e.data).screen || ''); } catch (err) { /* a bad frame is skipped */ }
      });
      source.addEventListener('lane', function (e) {
        try { status.textContent = 'This session has no screen to show now (' + JSON.parse(e.data).state + ').'; } catch (err) { /* skipped */ }
      });
      source.onerror = function () {
        if (source.readyState === root.EventSource.CLOSED) { source = null; explain(); }
      };
    }

    // The view may be left before the session is read: it then opens no stream (console-api.md, "Leaving a page").
    var gone = false;
    API.sessionDetail(lane).then(function (r) {
      if (gone) return;
      session = r.session;
      title.textContent = U.sessionName(session) + ' · ' + session.machine_name;
      sessionLink.setAttribute('href', U.sessionHref(session));
      terminalLink.setAttribute('href', U.sessionTerminalHref(session));
      if (session.kind === 'observed') observedRow.classList.remove('hidden');
      if (session.state === 'ended') status.textContent = 'This session has ended. Its last screen may still show.';
      open();
    }, function (e) { if (!gone) status.textContent = UI.messageOf(e); });

    return function () { gone = true; if (source) { source.close(); source = null; } };
  }

  root.LabPane = { paneView: paneView };
})(window);
