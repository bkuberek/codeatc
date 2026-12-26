// Checkouts (console-api.md, "Checkouts in the UI"; data-model.md, "Checkout paths"): where each repository of a
// project is on each machine, what the machine's atcd found there, and Clone here for a missing one. The first half is
// the logic that node tests; the second draws the list of a repository's machines on the project's Settings page and
// the Checkouts panel of a machine's page. Text from the console goes into the page as text, never as markup.
(function (root) {
  'use strict';

  // The states atcd reports, as a badge's text and kind; the text carries the state, so it never rests on colour.
  var STATES = {
    ready: { text: 'Ready', kind: 'ok' },
    missing: { text: 'Missing', kind: 'warn' },
    not_repository: { text: 'Not a repository', kind: 'bad' },
    different_remote: { text: 'Different remote', kind: 'bad' },
    unknown: { text: 'Not checked', kind: 'muted' },
  };

  // What each state means, for the badge's title.
  var STATE_HELP = {
    ready: 'The path holds a checkout of this repository.',
    missing: 'Nothing is at the path yet, or only other checkouts of the projects: Clone here, or a launch, clones it.',
    not_repository: 'The path holds something that is not a checkout of its own: move it, or set another path.',
    different_remote: 'The path holds a checkout of another repository: no remote names this one.',
    unknown: 'The machine has not reported this path yet.',
  };

  var REASONS = {
    exists: 'The path already holds something: a clone goes only where nothing is, or around other checkouts of the projects.',
    not_registered: 'The machine has no path for this repository yet. Try again in a moment.',
    credentials_in_url: 'The repository URL carries a user or password. Use an SSH URL, or the machine’s Git credential helper.',
    busy: 'Another clone of this path is running on the machine.',
    git_failed: 'Git could not clone the repository.',
    timed_out: 'The clone took longer than 10 minutes and was stopped.',
    relay_lost: 'The connection to the machine ended before the clone finished.',
    machine_unreachable: 'The machine did not answer: is it online, and is its atcd running?',
  };

  var SOURCES = {
    owner: 'set for every machine',
    coordinator: 'from the coordinator’s machine',
    url: 'from the URL',
  };

  // stateBadge is a checkout's state as a badge's text, kind and help.
  function stateBadge(state) {
    var s = STATES[state] || STATES.unknown;
    return { text: s.text, kind: s.kind, help: STATE_HELP[state] || STATE_HELP.unknown };
  }

  // sourceText says where a repository's project path came from.
  function sourceText(source) { return SOURCES[source] || ''; }

  // cloneRunning says a clone has not finished.
  function cloneRunning(clone) { return !!(clone && !clone.finished_at && (clone.state === 'starting' || clone.state === 'cloning')); }

  // cloneText is a clone's state as one line: its progress while it runs, then how it ended.
  function cloneText(clone) {
    if (!clone) return '';
    switch (clone.state) {
      case 'starting': return 'Asking the machine to clone…';
      case 'cloning':
        if (clone.phase) return 'Cloning: ' + clone.phase + (typeof clone.percent === 'number' ? ' ' + clone.percent + '%' : '');
        return 'Cloning…';
      case 'cloned': return 'Cloned.';
      case 'refused':
      case 'failed': {
        var why = REASONS[clone.reason] || (clone.state === 'refused' ? 'The machine refused the clone.' : 'The clone failed.');
        return why + (clone.message ? ' ' + clone.message : '');
      }
    }
    return '';
  }

  // cloneKind is the tone of a clone's line.
  function cloneKind(clone) {
    if (!clone) return '';
    if (clone.state === 'cloned') return 'ok';
    if (clone.state === 'refused' || clone.state === 'failed') return 'bad';
    return 'muted';
  }

  // canClone says whether a checkout row offers Clone here: a missing checkout with a path, no clone running, and none
  // that cloned it since the machine's report (the next report says ready).
  function canClone(row) {
    return !!(row && row.path && row.state === 'missing' && !cloneRunning(row.clone) && !(row.clone && row.clone.state === 'cloned'));
  }

  // checkPath says why a path for every machine is refused, '' when it is fine: blank (the default), ~/ and a relative
  // path, or an absolute path, clean, and not the home, / or the worktree root (store.ValidateCheckoutPath).
  function checkPath(p) {
    p = String(p || '').trim();
    if (!p) return '';
    var rel;
    if (p.indexOf('~/') === 0) rel = p.slice(2);
    else if (p.charAt(0) === '/') rel = p.slice(1);
    else return 'Start the path with ~/ (below each machine’s home) or / (the same absolute path everywhere).';
    if (!rel) return 'Name a directory, not the home directory or /.';
    if (rel.split('/').some(function (s) { return s === '' || s === '.' || s === '..'; })) return 'Use a clean path: no empty, . or .. part and no trailing slash.';
    var segs = rel.split('/');
    for (var i = 1; i < segs.length; i++) {
      if (segs[i] === '.worktrees' && segs[i - 1] === 'development') return 'The worktree root ~/development/.worktrees holds worktrees, not checkouts.';
    }
    return '';
  }

  var X = { stateBadge: stateBadge, sourceText: sourceText, cloneRunning: cloneRunning, cloneText: cloneText, cloneKind: cloneKind, canClone: canClone, checkPath: checkPath };
  if (typeof module !== 'undefined' && module.exports) { module.exports = X; return; }

  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI;
  var h = U.h;

  function badge(state) {
    var b = stateBadge(state);
    var node = UI.badge(b.text, b.kind);
    node.title = b.help;
    node.classList.add('checkout-state');
    return node;
  }

  // follow polls a clone once a second until it finishes, drawing its line in status and telling seen of each state;
  // done runs once at the end.
  function follow(projectId, repositoryId, machineId, status, done, seen) {
    var stopped = false;
    function draw(clone) {
      if (seen && clone) seen(clone);
      U.setText(status, cloneText(clone));
      status.className = 'checkout-clone note ' + (cloneKind(clone) ? 'checkout-clone-' + cloneKind(clone) : '');
    }
    function tick() {
      if (stopped || !status.isConnected) return;
      API.checkoutClone(projectId, repositoryId, machineId).then(function (r) {
        draw(r.clone);
        if (cloneRunning(r.clone)) root.setTimeout(tick, 1000);
        else { stopped = true; if (done) done(r.clone); }
      }, function (e) {
        U.setText(status, UI.messageOf ? UI.messageOf(e) : String(e && e.message || e));
        stopped = true;
        if (done) done(null);
      });
    }
    return { draw: draw, start: function () { root.setTimeout(tick, 500); } };
  }

  // cloneControl is Clone here, or the line of a clone that runs or ended, for one checkout. seen, when given, hears of
  // each state of the clone, so a page that redraws the row can give it back.
  function cloneControl(projectId, repositoryId, machineId, machineName, row, onDone, seen) {
    var status = h('span', { class: 'checkout-clone note', role: 'status' });
    var wrap = h('div', { class: 'checkout-actions' });
    var tracker = follow(projectId, repositoryId, machineId, status, function () { if (onDone) onDone(); }, seen);
    if (row.clone) {
      tracker.draw(row.clone);
      if (cloneRunning(row.clone)) tracker.start();
    }
    if (canClone(row)) {
      var button = h('button', { class: 'btn small', type: 'button', text: 'Clone here', 'aria-label': 'Clone here on ' + machineName, onclick: function () {
        button.disabled = true;
        API.cloneCheckout(projectId, repositoryId, machineId).then(function (r) {
          button.remove();
          tracker.draw(r.clone);
          tracker.start();
        }, function (e) {
          button.disabled = false;
          UI.toast(UI.messageOf ? UI.messageOf(e) : String(e && e.message || e), 'error');
        });
      } });
      wrap.appendChild(button);
    }
    wrap.appendChild(status);
    return wrap;
  }

  // checkoutRow is one machine's checkout of a repository: the name, the path, the badge and Clone here.
  function checkoutRow(label, row, control) {
    return h('li', { class: 'checkout-row' },
      h('span', { class: 'checkout-name', text: label }),
      row.path
        ? h('span', { class: 'checkout-path mono', text: row.path }, row.own ? h('span', { class: 'note', text: ' (own path)' }) : null)
        : h('span', { class: 'checkout-path note', text: 'No path yet: the machine has not reported its home directory.' }),
      badge(row.path ? row.state : 'unknown'),
      control);
  }

  // repositoryMachines is the list of a repository's machines on the Settings page.
  function repositoryMachines(p, r, onDone) {
    var rows = (r.machines || []).map(function (m) {
      return checkoutRow(m.machine, m, cloneControl(p.id, r.id, m.machine_id, m.machine, m, onDone));
    });
    var path = r.project_checkout_path
      ? h('div', { class: 'sub' }, h('span', { text: 'Every machine: ' }), h('span', { class: 'mono', text: r.project_checkout_path }),
        h('span', { class: 'note', text: ' (' + sourceText(r.checkout_path_source) + ')' }))
      : h('div', { class: 'sub', text: 'Every machine: no default path (the URL names no owner and repository)' });
    return h('div', { class: 'checkouts' }, path,
      rows.length ? h('ul', { class: 'checkout-list' }, rows) : h('p', { class: 'note', text: 'No machine has joined yet.' }));
  }

  // pathDialog sets a repository's path on every machine; blank brings back the default.
  function pathDialog(p, r) {
    var input = h('input', { type: 'text', 'aria-label': 'Path on every machine', autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false',
      placeholder: r.checkout_path ? '' : (r.project_checkout_path || '~/development/owner/repo') });
    input.value = r.checkout_path || '';
    return UI.form({
      title: 'Path of ' + r.slug + ' on every machine',
      submit: 'Save',
      intro: 'A machine with a path of its own keeps it. The others take this one, with ~/ as their own home directory.',
      fields: [{
        name: 'path', label: 'Path', type: 'custom', node: input, get: function () { return input.value; },
        help: 'Blank: the coordinator’s machine’s layout, else ~/development/<owner>/<repo> from the URL.',
      }],
      onSubmit: function (v) {
        var why = checkPath(v.path);
        if (why) return Promise.reject(new Error(why));
        var next = v.path.trim();
        if (next === (r.checkout_path || '')) return true;
        return API.updateRepository(p.id, r.id, { checkout_path: next || null });
      },
    });
  }

  // machinePanel is the Checkouts panel of a machine's page, built once and updated by the page's refresh. It is
  // hidden while the machine reports no checkout.
  function machinePanel(m) {
    var list = h('ul', { class: 'checkout-list' });
    var node = UI.panel('Checkouts', h('div', { class: 'checkouts' },
      h('p', { class: 'note', text: 'Each repository of the projects on this machine, as its atcd last found it.' }), list));
    node.classList.add('checkouts-panel');
    var clones = {}; // the clone each row started, so a refresh keeps its line
    function update(next) {
      m = next || m;
      var rows = m.checkouts || [];
      node.classList.toggle('hidden', !rows.length);
      U.clear(list);
      rows.forEach(function (c) {
        var row = { path: c.path, state: c.state, clone: clones[c.repository_id] || null };
        list.appendChild(checkoutRow(c.project + ' / ' + c.repository, row,
          m.status === 'revoked' ? null : cloneControl(c.project_id, c.repository_id, m.id, m.name, row, null,
            function (clone) { clones[c.repository_id] = clone; })));
      });
    }
    update(m);
    return { node: node, update: update };
  }

  root.LabCheckouts = Object.assign({}, X, { repositoryMachines: repositoryMachines, pathDialog: pathDialog, machinePanel: machinePanel });
})(typeof window !== 'undefined' ? window : globalThis);
