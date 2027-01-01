// A machine's provider accounts (console-api.md, "Subscriptions and provider sign-in"): the Subscriptions panel of the
// machine's page, a card per provider with its sign-in, subscription, windows and sessions, Refresh, and the sign-in
// dialog that runs the provider CLI's login on the machine and shows its link. The first half is the logic that node
// tests; the second draws the panel. Text from the console goes into the page as text, never as markup. The code the
// owner pastes is sent once and never kept or shown again.
(function (root) {
  'use strict';

  var PROVIDERS = { claude: 'Claude Code', codex: 'Codex' };
  var CLI = { claude: 'claude', codex: 'codex' };
  // D is the Usage page's helpers: paceLine writes a window's pace.
  var D = root.LabUsageData || (typeof require === 'function' ? require('../usage/data.js') : {});
  var METHODS = [['claudeai', 'Claude subscription'], ['console', 'Anthropic Console (API billing)']];
  var RUNNING = { starting: true, waiting_for_code: true, waiting_for_browser: true, submitting: true };
  var REASONS = {
    cli_missing: 'The provider’s CLI is not installed on the machine.',
    unparsed: 'The CLI printed no sign-in link CodeATC can read: it may be older or newer than the versions CodeATC was tested with.',
    rejected: 'The CLI did not accept the code. Start again and paste the whole code the page shows.',
    exited: 'The CLI ended without signing in.',
    not_signed_in: 'The CLI ended, but the machine still reports the provider as signed out.',
    busy: 'Another sign-in of this provider was already running on the machine.',
    relay_lost: 'The connection to the machine ended before the sign-in finished: did its atcd stop?',
    machine_unreachable: 'The machine did not answer: is it online, and is its atcd running?',
    spawn_failed: 'The CLI could not be started on the machine.',
    env_refused: 'atcd refused ~/.config/atcd/env on the machine: make it mode 0600 with one KEY=VALUE per line, then try again.',
    timed_out: 'The sign-in took longer than 10 minutes and was stopped.',
    canceled: 'The sign-in was canceled.',
  };

  function providerName(p) { return PROVIDERS[p] || p; }

  // signInBadge is the account's sign-in as a badge's text and kind.
  function signInBadge(a) {
    if (!a.present) return { text: 'not installed', kind: 'muted' };
    if (a.sign_in === 'signed_in') return { text: 'signed in', kind: 'ok' };
    if (a.sign_in === 'signed_out') return { text: 'signed out', kind: 'warn' };
    return { text: 'unknown', kind: 'muted' };
  }

  // running says a login has not finished.
  function running(login) { return !!(login && !login.finished_at && RUNNING[login.state]); }

  // buttonState is the account's sign-in button: its label, and why it is off ('' when it is on).
  function buttonState(a, machine) {
    var label = a.sign_in === 'signed_in' ? 'Switch account' : 'Sign in';
    var reason = '';
    if (!machine.reachable) reason = machine.name + ' is offline: start its atcd to sign in from here.';
    else if (!machine.login_supported) reason = 'Upgrade atcd on ' + machine.name + ' to sign in from here.';
    else if (!a.present) reason = 'The ' + CLI[a.provider] + ' CLI is not installed on ' + machine.name + '.';
    else if (running(a.login)) reason = 'A sign-in of ' + providerName(a.provider) + ' is running on ' + machine.name + '.';
    return { label: label, disabled: reason !== '', reason: reason };
  }

  // refreshState is the panel's Refresh: why it is off ('' when it is on).
  function refreshReason(machine) {
    if (!machine.reachable) return machine.name + ' is offline.';
    if (!machine.login_supported) return 'Upgrade atcd on ' + machine.name + ' to check its providers from here.';
    return '';
  }

  function windowName(name) {
    if (name === 'five_hour') return 'Five hours';
    if (name === 'weekly') return 'Weekly';
    var s = String(name || '').replace(/_/g, ' ');
    return s.charAt(0).toUpperCase() + s.slice(1);
  }

  // windowText is a window's line: its name, its use and when it resets, and, while a project's budget guard is on
  // (pace_guard), its pace (coordinators.md, "Budget guard").
  function windowText(w, now, until) {
    var pct = w.used_pct === null || w.used_pct === undefined ? 'unknown' : (w.at_least ? 'at least ' : '') + Math.round(w.used_pct) + '%';
    var resets = w.resets_at ? ' · resets in ' + until(w.resets_at, now) : '';
    var pace = w.pace_guard ? D.paceLine(w.used_pct, w.even_pct) : '';
    return windowName(w.window_name) + ' ' + pct + resets + (pace ? ' · ' + pace : '');
  }

  // meterKind is the colour of a window's bar.
  function meterKind(w) {
    if (w.used_pct === null || w.used_pct === undefined) return 'unknown';
    if (w.used_pct >= 95) return 'bad';
    if (w.used_pct >= 80) return 'warn';
    return 'ok';
  }

  // subscriptionText names the account's subscription with its plan and whether the owner assigned it.
  function subscriptionText(a) {
    var s = a.subscription;
    if (!s) return 'Unattributed';
    return (s.name || 'Unnamed') + (s.plan_type ? ' · ' + s.plan_type : '') + (s.manual ? ' · manual' : '');
  }

  // sessionsSentence names the sessions that use the provider on the machine, for the confirm step.
  function sessionsSentence(sessions) {
    if (!sessions || !sessions.length) return 'No session uses it there now.';
    var names = sessions.map(function (s) { return s.handle; });
    return (sessions.length === 1 ? '1 session uses it: ' : sessions.length + ' sessions use it: ') + names.join(', ') +
      '. ' + (sessions.length === 1 ? 'It keeps its' : 'They keep their') + ' current sign-in until ' + (sessions.length === 1 ? 'it restarts.' : 'they restart.');
  }

  // stateSentence says where a login is, for the dialog and the card.
  function stateSentence(login, machineName) {
    switch (login.state) {
      case 'starting': return 'Starting the sign-in on ' + machineName + '…';
      case 'waiting_for_code': return 'Waiting for the code from the sign-in page.';
      case 'waiting_for_browser': return 'Waiting for you to finish on the sign-in page…';
      case 'submitting': return 'Finishing the sign-in on ' + machineName + '…';
      case 'signed_in': return providerName(login.provider) + ' on ' + machineName + ' is signed in.';
      case 'canceled': return 'The sign-in was canceled.';
      case 'timed_out': return REASONS.timed_out;
    }
    return REASONS[login.reason] || 'The sign-in did not finish' + (login.reason ? ' (' + login.reason + ').' : '.');
  }

  // envNote is what the panel says while the machine's atcd refuses its env file, or '' when it does not. It names the
  // file and what stops, never its contents.
  function envNote(machine) {
    if (!machine.env_refused) return '';
    return 'atcd on ' + machine.name + ' refuses ~/.config/atcd/env: its group or others can read it, or a line is not KEY=VALUE. ' +
      'Until it is mode 0600 with one KEY=VALUE per line, sign-in checks are unknown, subscription detection waits, and Sign in refuses to start.';
  }

  // safeLink answers an https link with no credentials, or '' for anything else.
  function safeLink(url) {
    try {
      var u = new URL(url);
      return u.protocol === 'https:' && !u.username && !u.password && u.hostname ? u.href : '';
    } catch (e) { return ''; }
  }

  // codeProblem says what is wrong with a pasted code before it is sent, or '' when nothing is. The console checks it
  // again and never repeats it.
  function codeProblem(code) {
    var c = String(code || '').trim();
    if (!c) return 'Paste the code the sign-in page shows.';
    if (c.length > 2048) return 'That is longer than a sign-in code.';
    if (/[^\x21-\x7e]/.test(c)) return 'A sign-in code has no spaces or line breaks: copy it again.';
    return '';
  }

  // A check timestamp changes the age text, not the account or its controls.
  function cardSignature(machine, account) {
    return JSON.stringify([machine.id, machine.name, machine.reachable, machine.login_supported,
      account.provider, account.present, account.version, account.sign_in, !!account.checked_at,
      account.subscription && [account.subscription.id, subscriptionText(account)],
      (account.windows || []).map(function (w) { return [w.window_name, w.used_pct, w.at_least, !!w.resets_at, w.pace_guard && w.even_pct !== null && w.even_pct !== undefined ? Math.round(w.even_pct) : null]; }),
      (account.sessions || []).map(function (s) { return [s.lane_id, s.handle, s.state]; }),
      account.login && [account.login.id, running(account.login), stateSentence(account.login, machine.name)]]);
  }

  var X = {
    PROVIDERS: PROVIDERS, METHODS: METHODS, REASONS: REASONS, providerName: providerName, signInBadge: signInBadge, running: running,
    buttonState: buttonState, refreshReason: refreshReason, windowName: windowName, windowText: windowText, meterKind: meterKind,
    subscriptionText: subscriptionText, sessionsSentence: sessionsSentence, stateSentence: stateSentence, safeLink: safeLink,
    codeProblem: codeProblem, envNote: envNote, cardSignature: cardSignature,
  };

  if (typeof module !== 'undefined' && module.exports) { module.exports = X; return; }

  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, placeChildren = root.LabPlace.placeChildren;
  var h = U.h;

  // --- the sign-in dialog ---

  // signInDialog runs one sign-in: Confirm, then the link and the code, then the result. It opens on a running login
  // when one is given. It answers a promise that settles when the dialog closes.
  function signInDialog(machine, account, current, onChange) {
    return new Promise(function (resolve) {
      var provider = account.provider;
      var dlg = h('dialog', { class: 'modal login-dialog', 'aria-label': 'Sign in ' + providerName(provider) + ' on ' + machine.name });
      var body = h('div', { class: 'form' });
      var stepHost = h('div', { class: 'login-step', 'aria-live': 'polite' });
      var error = h('p', { class: 'form-error', role: 'alert' });
      var actions = h('div', { class: 'actions' });
      body.appendChild(h('h2', { text: (account.sign_in === 'signed_in' ? 'Switch the ' : 'Sign in ') + providerName(provider) + (account.sign_in === 'signed_in' ? ' account' : '') + ' on ' + machine.name }));
      body.appendChild(stepHost);
      body.appendChild(error);
      body.appendChild(actions);
      dlg.appendChild(body);

      var login = current || null;
      var shown = '';
      var timer = null;
      var closed = false;
      var asking = false;

      function close() {
        closed = true;
        root.clearTimeout(timer);
        dlg.close();
      }

      function setActions(nodes) {
        U.clear(actions);
        nodes.forEach(function (n) { if (n) actions.appendChild(n); });
      }

      function button(text, cls, onclick, attrs) {
        return h('button', Object.assign({ type: 'button', class: cls || 'btn', text: text, onclick: onclick }, attrs || {}));
      }

      function cancelLogin() {
        if (!login) return Promise.resolve();
        return API.cancelLogin(machine.id, login.id).then(function (res) { login = res.login; render(); onChange(); }, function (e) { error.textContent = UI.messageOf(e); });
      }

      // askClose asks what to do with a running sign-in when the owner leaves the dialog.
      function askClose() {
        if (!running(login)) { close(); return; }
        asking = true;
        error.textContent = '';
        setActions([
          h('p', { class: 'note login-leave', text: 'The sign-in is still running on ' + machine.name + '. You can come back to it from the ' + providerName(provider) + ' card.' }),
          button('Keep it running', 'btn', function () { close(); }),
          button('Cancel the sign-in', 'btn danger', function () { asking = false; cancelLogin().then(close); }),
        ]);
      }

      function confirmStep() {
        shown = 'confirm';
        U.clear(stepHost);
        error.textContent = '';
        var method = null;
        stepHost.appendChild(h('p', { text: 'Signing in replaces the account ' + providerName(provider) + ' uses on ' + machine.name + ' now.' }));
        stepHost.appendChild(h('p', { class: 'note login-sessions', text: sessionsSentence(account.sessions) }));
        if (provider === 'claude') {
          method = h('select', { id: 'login-method', name: 'method' }, METHODS.map(function (m) { return h('option', { value: m[0], text: m[1] }); }));
          stepHost.appendChild(h('div', { class: 'field' }, h('label', { for: 'login-method', text: 'Account' }), method));
        } else {
          stepHost.appendChild(h('p', { class: 'note', text: 'Codex signs in with a one-time code you enter on OpenAI’s page.' }));
        }
        var start = button('Sign in on ' + machine.name, 'btn primary', function () {
          start.disabled = true;
          error.textContent = '';
          API.startLogin(machine.id, { provider: provider, method: method ? method.value : undefined, confirm: true }).then(function (res) {
            login = res.login;
            onChange();
            render();
          }, function (e) {
            start.disabled = false;
            error.textContent = UI.messageOf(e);
          });
        });
        setActions([button('Cancel', 'btn', close), start]);
        if (method && root.matchMedia && !root.matchMedia('(pointer: coarse)').matches) method.focus();
      }

      function linkNode(l) {
        var href = safeLink(l.url);
        if (!href) return h('span', { class: 'form-error', text: 'The machine sent no usable link.' });
        return h('span', { class: 'login-link-row' },
          h('a', { class: 'btn primary login-link', href: href, target: '_blank', rel: 'noopener noreferrer', referrerpolicy: 'no-referrer', text: 'Open the sign-in page' }),
          h('span', { class: 'note mono', text: l.url_host || new URL(href).hostname }));
      }

      function codeStep(l) {
        var input = h('input', {
          // A text field, not a password one: no password manager offers to keep the code.
          id: 'login-code', type: 'text', name: 'login-code', autocomplete: 'off', autocapitalize: 'off', autocorrect: 'off', spellcheck: 'false',
          'data-1p-ignore': 'true', 'data-lpignore': 'true', class: 'mono', 'aria-describedby': 'login-code-help',
        });
        var send = button('Send', 'btn primary', null, { disabled: true });
        input.addEventListener('input', function () { send.disabled = input.value.trim() === ''; });
        var form = h('form', { class: 'login-code-form', novalidate: true },
          h('label', { for: 'login-code', text: 'Code' }),
          h('div', { class: 'login-code-row' }, input, send),
          h('p', { id: 'login-code-help', class: 'note', text: 'It is sent once to ' + machine.name + ' and never shown again.' }));
        form.addEventListener('submit', function (e) {
          e.preventDefault();
          var problem = codeProblem(input.value);
          if (problem) { error.textContent = problem; return; }
          var code = input.value.trim();
          input.value = '';
          send.disabled = true;
          input.disabled = true;
          error.textContent = '';
          API.sendLoginCode(machine.id, l.id, code).then(function (res) { login = res.login; render(); }, function (err) {
            if (err.status === 400) { input.disabled = false; input.focus(); }
            error.textContent = UI.messageOf(err);
          });
        });
        send.type = 'submit';
        return h('ol', { class: 'login-steps' },
          h('li', null, h('p', { text: 'Open the sign-in page and sign in.' }), linkNode(l)),
          h('li', null, h('p', { text: 'Copy the code the page shows, and paste it here.' }), form));
      }

      function deviceStep(l) {
        return h('ol', { class: 'login-steps' },
          h('li', null, h('p', { text: 'Open the sign-in page and sign in.' }), linkNode(l)),
          h('li', null, h('p', { text: 'Enter this code on the page.' }),
            h('div', { class: 'device-code-row' }, h('code', { class: 'device-code', text: l.device_code || '' }), UI.copyButton(function () { return l.device_code || ''; }, 'Copy the code'))),
          h('li', null, h('p', { class: 'note', text: stateSentence(l, machine.name) })));
      }

      function resultStep(l) {
        var ok = l.state === 'signed_in';
        var nodes = [h('p', { class: ok ? 'login-result ok' : 'login-result', role: 'status' }, UI.badge(ok ? 'signed in' : l.state.replace(/_/g, ' '), ok ? 'ok' : (l.state === 'canceled' ? 'muted' : 'bad')), ' ', stateSentence(l, machine.name))];
        if (!ok && l.message) nodes.push(h('pre', { class: 'login-message', text: l.message }));
        return h('div', null, nodes);
      }

      // render draws the login's step when it changed, so a poll never clears what the owner is typing.
      function render() {
        if (!login || closed) return;
        var key = login.state + '|' + (login.url || '') + '|' + (login.device_code || '') + '|' + (login.finished_at || '');
        if (key !== shown) {
          shown = key;
          U.clear(stepHost);
          if (login.state === 'waiting_for_code') stepHost.appendChild(codeStep(login));
          else if (login.state === 'waiting_for_browser') stepHost.appendChild(deviceStep(login));
          else if (running(login)) stepHost.appendChild(h('div', null, h('p', { text: stateSentence(login, machine.name) }), UI.loading()));
          else stepHost.appendChild(resultStep(login));
          if (!asking) {
            if (running(login)) setActions([button('Close', 'btn', askClose), button('Cancel sign-in', 'btn danger-text', function () { cancelLogin(); })]);
            else setActions([button('Close', 'btn', close), login.state === 'signed_in' ? null : button('Try again', 'btn primary', confirmStep)]);
          }
          var code = stepHost.querySelector('#login-code');
          if (code && root.matchMedia && !root.matchMedia('(pointer: coarse)').matches) code.focus();
        }
        root.clearTimeout(timer);
        if (running(login)) timer = root.setTimeout(poll, 1000);
        else onChange();
      }

      function poll() {
        if (!login || closed) return;
        API.login(machine.id, login.id).then(function (res) { login = res.login; render(); }, function (e) {
          error.textContent = UI.messageOf(e);
          timer = root.setTimeout(poll, 3000);
        });
      }

      dlg.addEventListener('cancel', function (e) { if (running(login)) { e.preventDefault(); askClose(); } });
      dlg.addEventListener('close', function () { closed = true; root.clearTimeout(timer); dlg.remove(); resolve(login); });
      document.body.appendChild(dlg);
      dlg.showModal();
      if (login) render(); else confirmStep();
    });
  }

  // --- the panel ---

  function windowsNode(a) {
    if (!a.windows.length) return h('p', { class: 'note', text: a.subscription ? 'No window reading yet.' : 'No window reading for this machine.' });
    var now = Date.now();
    return h('ul', { class: 'account-windows' }, a.windows.map(function (w) {
      var pct = w.used_pct === null || w.used_pct === undefined ? 0 : Math.max(0, Math.min(100, w.used_pct));
      // The bar's width is set through the style object: the page's policy allows no style attribute.
      var fill = h('span');
      fill.style.width = pct + '%';
      // The pace mark: where use would be now on an even pace through the window, while a budget guard is on.
      var mark = null;
      if (w.pace_guard && w.even_pct !== null && w.even_pct !== undefined && w.used_pct !== null && w.used_pct !== undefined) {
        mark = h('i', { class: 'meter-pace' });
        mark.style.left = Math.max(0, Math.min(100, w.even_pct)) + '%';
      }
      return h('li', null,
        h('span', { class: 'account-window-text', text: windowText(w, now, U.until) }),
        h('span', { class: 'meter meter-' + meterKind(w), 'aria-hidden': 'true' }, fill, mark));
    }));
  }

  function sessionsNode(a) {
    if (!a.sessions.length) return h('p', { class: 'note', text: 'No session of ' + providerName(a.provider) + ' runs here.' });
    return h('ul', { class: 'account-sessions' }, a.sessions.map(function (s) {
      return h('li', null, UI.stateBadge(s.state), ' ', UI.link(U.sessionHref({ handle: s.handle, lane_id: s.lane_id }), s.handle, 'mono'));
    }));
  }

  function card(current, onChange) {
    var machine = current.machine, a = current.account;
    var badge = signInBadge(a);
    var state = buttonState(a, machine);
    var actions = h('div', { class: 'btn-row wrap' });
    var sign = h('button', { type: 'button', class: 'btn', text: state.label, disabled: state.disabled, title: state.reason || null, 'data-provider': a.provider });
    sign.addEventListener('click', function () { signInDialog(current.machine, current.account, null, onChange); });
    actions.appendChild(sign);
    if (running(a.login)) {
      actions.appendChild(h('button', { type: 'button', class: 'btn primary', text: 'Continue', onclick: function () { signInDialog(current.machine, current.account, current.account.login, onChange); } }));
    }
    var checked = a.checked_at ? 'checked ' + U.ago(a.checked_at) + (U.ago(a.checked_at) === 'now' ? '' : ' ago') : 'not checked yet';
    return h('article', { class: 'account-card', 'data-provider': a.provider },
      h('header', { class: 'account-head' },
        h('div', { class: 'account-title' }, UI.providerBadge(a.provider), ' ', UI.badge(badge.text, badge.kind)),
        h('span', { class: 'note account-checked', text: [a.version ? CLI[a.provider] + ' ' + a.version : '', checked].filter(Boolean).join(' · ') })),
      h('p', { class: 'account-sub' }, h('span', { class: 'note', text: 'Subscription ' }), h('strong', { text: subscriptionText(a) })),
      windowsNode(a),
      sessionsNode(a),
      a.login ? h('p', { class: 'note account-login', text: 'Sign-in: ' + stateSentence(a.login, machine.name) }) : null,
      state.reason && !running(a.login) ? h('p', { class: 'note', text: state.reason }) : null,
      actions);
  }

  // panel builds the Subscriptions panel of a machine's page once; update reads it again on the page's refresh.
  function panel(m) {
    var body = h('div', null, UI.loading());
    var refresh = UI.action('button', { class: 'btn small', type: 'button', text: 'Refresh', title: 'Check the providers on this machine now' });
    var node = UI.panel('Subscriptions', body, refresh);
    node.classList.add('accounts-panel');
    var machineID = m.id;
    var reads = root.LabSelection.reads();
    var cards = Object.create(null);
    var host = h('div', { class: 'account-cards' });
    var warning = null, readError = null;
    U.clear(body); body.appendChild(host);

    function draw(view) {
      var focusedNode = body.contains(document.activeElement) ? document.activeElement : null;
      if (readError) { readError.remove(); readError = null; }
      var ref = view.machine;
      var reason = refreshReason(ref);
      refresh.disabled = !!reason;
      refresh.title = reason || 'Check the providers on this machine now';
      var note = envNote(ref);
      if (note) {
        if (!warning) { warning = h('p', { class: 'account-warning', role: 'status' }, UI.badge('env_refused', 'warn'), ' ', h('span')); body.insertBefore(warning, host); }
        warning.lastChild.textContent = note;
      } else if (warning) { warning.remove(); warning = null; }
      var keep = Object.create(null), want = [];
      view.providers.forEach(function (account) {
        (account.windows || []).forEach(function (w) { w.pace_guard = !!view.pace_guard; });
        var sig = cardSignature(ref, account), old = cards[account.provider];
        if (!old || old.sig !== sig) {
          var focused = old && old.node.contains(document.activeElement);
          var current = { machine: ref, account: account };
          var node = card(current, read);
          if (old) old.node.replaceWith(node);
          cards[account.provider] = { sig: sig, node: node, current: current };
          if (focused) node.querySelector('button').focus({ preventScroll: true });
        } else {
          old.current.machine = ref; old.current.account = account;
          var checked = account.checked_at ? 'checked ' + U.ago(account.checked_at) + (U.ago(account.checked_at) === 'now' ? '' : ' ago') : 'not checked yet';
          old.node.querySelector('.account-checked').textContent = [account.version ? CLI[account.provider] + ' ' + account.version : '', checked].filter(Boolean).join(' · ');
          old.node.querySelectorAll('.account-window-text').forEach(function (n, j) { n.textContent = windowText(account.windows[j], Date.now(), U.until); });
        }
        want.push(cards[account.provider].node);
        keep[account.provider] = true;
      });
      Object.keys(cards).forEach(function (id) { if (!keep[id]) delete cards[id]; });
      placeChildren(host, want);
      if (focusedNode && focusedNode.isConnected && document.activeElement !== focusedNode) focusedNode.focus({ preventScroll: true });
    }

    function read() {
      return reads.refresh(function () {
        return API.machineSubscriptions(machineID).then(draw, function (e) {
          if (readError) readError.remove();
          readError = UI.errorBox(e); body.insertBefore(readError, host);
        });
      });
    }

    refresh.addEventListener('click', function () {
      refresh.disabled = true;
      API.refreshSubscriptions(machineID).then(function () { UI.toast('Checked the providers.'); }, function (e) { UI.toast(UI.messageOf(e), 'error'); })
        .then(read);
    });
    read();
    return { node: node, update: read };
  }

  root.LabAccounts = { panel: panel, signInDialog: signInDialog, logic: X };
})(typeof window !== 'undefined' ? window : globalThis);
