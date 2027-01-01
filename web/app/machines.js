// The machines (console-api.md, "Machines", "Join tokens and revocation"): the list, one machine with its sessions, the
// join token that enrols a machine, and revocation.
(function (root) {
  'use strict';
  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, Live = root.LabLive, S = root.LabSessions;
  var h = U.h;

  var STATUS_KIND = { reachable: 'ok', unreachable: 'bad', revoked: 'dim' };
  function flagBadge(flag) {
    if (!flag) return null;
    var b = UI.badge(flag.text, flag.kind);
    b.title = flag.title;
    return b;
  }

  function statusBadge(m) { return UI.badge(m.status, STATUS_KIND[m.status] || 'muted'); }

  function addMachineDialog() {
    return UI.form({
      title: 'Add a machine',
      submit: 'Make a join token',
      intro: 'The token is for one machine name and works once, for an hour. The console shows it only now.',
      fields: [{ name: 'name', label: 'Machine name', required: true, placeholder: 'beta', help: 'A short lowercase host name.' }],
      onSubmit: function (v) { return API.createJoinToken(v.name.trim().toLowerCase()); },
    }).then(function (res) {
      if (!res || !res.join_string) return res;
      var box = h('textarea', { class: 'secret', readonly: true, rows: 4, 'aria-label': 'Join string' });
      box.value = res.join_string;
      return UI.notice('Join string', h('div', null,
        h('p', { class: 'note', text: 'Run this on the machine, then close this window. It is not shown again.' }),
        h('pre', { class: 'screen small', text: 'atcd join <the join string>' }), box,
        UI.action('button', { class: 'btn', type: 'button', text: 'Copy', onclick: function () {
          box.select();
          if (root.navigator.clipboard) root.navigator.clipboard.writeText(box.value).then(function () { UI.toast('Copied.'); }, function () { UI.toast('Select the text and copy it by hand.'); });
        } })));
    });
  }

  function revokeDialog(m) {
    return UI.form({
      title: 'Revoke ' + m.name,
      danger: true,
      submit: 'Revoke',
      intro: 'Its daemon is disconnected and its sessions stop being tracked. Their processes keep running on the machine.',
      confirmText: { label: 'Type the machine name to confirm', expect: m.name },
      onSubmit: function () { return API.revokeMachine(m.id); },
    }).then(function (res) { if (res) UI.toast(m.name + ' revoked.'); return res; });
  }

  function machinesView(host) {
    var body = h('div', null, UI.loading());
    var summaryHost = h('p', { class: 'fleet-summary' });
    host.appendChild(h('div', { class: 'page-head machines-head' }, h('h1', { text: 'Machines' }), summaryHost,
      h('button', { class: 'btn primary', type: 'button', text: 'Add a machine', onclick: function () { addMachineDialog().then(load); } })));
    host.appendChild(body);
    var Fleet = root.LabFleet;
    var tip = Fleet.tipper(), detailTip = Fleet.detailTipper();

    // Each read takes the console's version afresh, so a tab left open across an upgrade of the console compares
    // each atcd with the console that runs now.
    function load() {
      return Promise.all([
        API.machines(false),
        API.consoleInfo(true).then(function (c) { return c.version || ''; }, function () { return ''; }),
        API.joinTokens().then(function (r) { return r.join_tokens || []; }, function () { return []; }),
        API.usageWindows().then(function (r) { return r.windows || []; }, function () { return []; }),
        API.settings().then(function (r) { return r.settings.memory_floor_bytes; }, function () { return null; }),
      ]).then(function (r) {
        var restore = UI.captureState(body);
        var machines = r[0].machines || [];
        U.clear(body);
        var now = Date.now();
        var next = Fleet.summaryLine(machines);
        summaryHost.replaceWith(next);
        summaryHost = next;
        body.appendChild(Fleet.listTable({ machines: machines, windows: r[3], consoleVersion: r[1], now: now, memoryFloor: r[4] }, tip, detailTip));
        if (r[2].length) {
          body.appendChild(UI.panel('Join tokens waiting to be used', UI.table([
            { label: 'Machine', cell: function (g) { return g.machine_name; } },
            { label: 'Made', cell: function (g) { return U.ago(g.created_at, now) + ' ago'; } },
            { label: 'Expires in', cell: function (g) { return U.until(g.expires_at, now); } },
            { label: '', cls: 'row-actions', cell: function (g) { return h('button', { class: 'btn small danger-text', type: 'button', text: 'Revoke', onclick: function () { UI.run(API.revokeJoinToken(g.id), 'Token revoked.').then(load); } }); } },
          ], r[2])));
        }
        restore();
        tip.reopen();
        detailTip.reopen();
      }, function (e) { U.clear(body); body.appendChild(UI.errorBox(e)); });
    }
    load();
    var stop = Live.watch({ types: ['machine.', 'join_grant.'], every: 20000 }, load);
    return function () { stop(); tip.stop(); detailTip.stop(); };
  }

  function terminalReason(m, count) {
    if (m.status !== 'reachable') return 'Machine ' + m.status + '.';
    if (!m.manifest || (m.manifest.features || []).indexOf('terminals') < 0) return 'This version of atcd does not support terminals.';
    if (count >= 4) return 'Close a terminal to open another. The limit is four.';
    return '';
  }

  function terminalPanel(m, terminals, load) {
    var reason = terminalReason(m, terminals.length);
    var create = h('button', { class: 'btn primary', type: 'button', text: 'New terminal', onclick: function () {
      UI.form({
        title: 'New terminal on ' + m.name, submit: 'Open',
        fields: [{ name: 'cwd', label: 'Directory', placeholder: 'Home directory', help: 'Optional absolute path on ' + m.name }],
        onSubmit: function (v) { return API.openTerminal(m.id, v.cwd); },
      }).then(function (r) { if (r) root.location.href = '/terminal?terminal=' + encodeURIComponent(r.terminal.id); });
    } });
    create.disabled = !!reason;
    function actions(t) {
      var close = UI.action('button', { class: 'btn small danger-text', type: 'button', text: 'Close', onclick: function () {
        UI.form({
          title: 'Close terminal on ' + m.name + '?', danger: true, submit: 'Close',
          intro: 'This ends the shell and its foreground jobs in ' + (t.cwd || 'the home directory') + '.',
          onSubmit: function () { return API.closeTerminal(t.id); },
        }).then(function (r) { if (r) load(); });
      } });
      if (t.close_requested_at) return 'Closing…';
      return h('div', { class: 'btn-row' }, UI.link('/terminal?terminal=' + encodeURIComponent(t.id), 'Open'), close);
    }
    var table = UI.table([
      { label: 'Directory', cls: 'main', cell: function (t) { return t.cwd || 'Home directory'; } },
      { label: 'Opened', cell: function (t) { return t.opened_at ? U.clock(t.opened_at) : 'Opening…'; } },
      { label: 'Attached', cell: function (t) { return String(t.attached); } },
      { label: '', cls: 'row-actions', cell: actions },
    ], terminals, { empty: 'No open terminals.' });
    return UI.panel('Terminals', h('div', null, reason ? h('p', { class: 'note', text: reason }) : null, table), create);
  }

  function machineView(host, params) {
    var id = params.id;
    var head = h('div', { class: 'page-head' });
    var body = h('div');
    var rows = h('div', null, UI.loading());
    // The report is built once and updated in place, so a refresh keeps it open and scrolled where the reader left it.
    var reportText = h('pre', { class: 'screen small' });
    var reportPanel = UI.panel('Report', h('details', null, h('summary', { text: 'Last heartbeat report' }), reportText),
      UI.copyButton(function () { return reportText.textContent; }));
    reportPanel.classList.add('hidden');
    // The Stats panel is built once, from the first read, between the live sessions and the report; each refresh of
    // the page updates its live tiles in place.
    var statsHost = h('div');
    var stats = null;
    // The Health panel is built once, from the first read, at the top of the page (console-api.md, "Health in the UI").
    var healthHost = h('div');
    var health = null;
    body.appendChild(healthHost);
    // The Subscriptions panel is built once, after Details, and reads its own data on each refresh of the page.
    var accounts = null;
    var accountsHost = h('div');
    // The Checkouts panel is built once, after Subscriptions, and updated by each refresh (console-api.md, "Checkouts in
    // the UI"); it is hidden while the machine reports no checkout.
    var checkouts = null;
    body.appendChild(rows);
    body.appendChild(statsHost);
    body.appendChild(reportPanel);
    host.appendChild(head);
    host.appendChild(body);

    // While the owner types a worker cap, a refresh waits, so it neither drops the value nor the focus.
    var editing = false;

    // capEditor is the machine's worker cap, editable in place: empty is the default cap, saved with
    // PUT /v1/machines/{id}/worker-cap as the Settings page does.
    function capEditor(m) {
      var own = m.worker_cap !== null && m.worker_cap !== undefined;
      if (m.status === 'revoked') return m.effective_worker_cap + (own ? '' : ' (the default)');
      var input = h('input', { type: 'number', min: '0', max: '100', step: '1', class: 'narrow', placeholder: own ? '' : String(m.effective_worker_cap),
        'aria-label': 'Worker cap of ' + m.name, 'data-focus-key': 'cap-' + m.id });
      input.value = own ? m.worker_cap : '';
      input.addEventListener('focus', function () { editing = true; });
      input.addEventListener('blur', function () { editing = false; });
      function save() {
        // A number field holding text it cannot parse reads as empty, which would clear the cap: refuse it instead.
        if (input.validity && input.validity.badInput) { UI.toast('The cap is a whole number from 0 to 100, or empty for the default.', 'error'); return; }
        var value = input.value === '' ? null : Number(input.value);
        editing = false;
        UI.run(API.setWorkerCap(m.id, value), value === null ? m.name + ' takes the default cap.' : m.name + ' takes ' + value + ' workers.').then(load);
      }
      input.addEventListener('keydown', function (e) { if (e.key === 'Enter') { e.preventDefault(); save(); } });
      return h('span', { class: 'btn-row' }, input,
        h('span', { class: 'note', text: own ? 'effective ' + m.effective_worker_cap : 'the default, ' + m.effective_worker_cap }),
        h('button', { class: 'btn small', type: 'button', text: 'Save', onmousedown: function (e) { e.preventDefault(); }, onclick: save }));
    }

    function rootEditor(m) {
      if (m.status === 'revoked') return m.effective_worktree_root || '';
      var input = h('input', { type: 'text', 'aria-label': 'Worktree root of ' + m.name, placeholder: m.effective_worktree_root || 'Default', 'data-focus-key': 'worktree-root-' + m.id });
      input.value = m.worktree_root || '';
      input.addEventListener('focus', function () { editing = true; });
      input.addEventListener('blur', function () { editing = false; });
      function save() {
        editing = false;
        UI.run(API.setWorktreeRoot(m.id, input.value || null), 'Worktree root saved.').then(load);
      }
      input.addEventListener('keydown', function (e) { if (e.key === 'Enter') { e.preventDefault(); save(); } });
      return h('span', { class: 'btn-row' }, input, h('button', { class: 'btn small', type: 'button', text: 'Save', onmousedown: function (e) { e.preventDefault(); }, onclick: save }));
    }

    function load() {
      if (editing) return Promise.resolve();
      return Promise.all([API.machine(id), API.sessions({ machine: id, live: '1', limit: 1000 }), S.context(), API.terminals(id), API.consoleInfo(true).then(function (c) { return c.version || ''; }, function () { return ''; }), API.launchQueue({ machine: id }).catch(function () { return { entries: [] }; })]).then(function (r) {
        if (gone) return;
        var m = r[0], sessions = r[1].sessions || [], ctx = r[2];
        var now = Date.now();
        U.clear(head);
        head.appendChild(h('div', null, h('p', { class: 'crumbs' }, UI.link('#/machines', 'Machines'), ' / ', m.name),
          h('h1', null, m.name, ' ', statusBadge(m))));
        var actions = h('div', { class: 'btn-row wrap' });
        if (m.status !== 'revoked') {
          actions.appendChild(h('button', { class: 'btn primary', type: 'button', text: 'Launch here', onclick: function () { S.launchDialog(ctx, { machine: m.name }); } }));
          actions.appendChild(h('button', {
            class: 'btn', type: 'button', text: m.allow_workers ? 'Stop taking workers' : 'Take workers',
            title: 'Whether coordinators may launch workers on this machine. Your own launches are not limited by it.',
            onclick: function () { UI.run(API.allowWorkers(m.id, !m.allow_workers), m.allow_workers ? m.name + ' takes no new workers.' : m.name + ' takes workers.').then(load); },
          }));
          actions.appendChild(h('button', { class: 'btn danger-text', type: 'button', text: 'Revoke', onclick: function () { revokeDialog(m).then(function (res) { if (res) load(); }); } }));
        }
        head.appendChild(actions);
        if (!health) { health = root.LabHealth.machinePanel(m); healthHost.appendChild(health.node); }
        health.update({ machine: m });

        U.clear(rows);
        rows.appendChild(UI.panel('Details', UI.facts([
          ['Heard', m.last_beat_at ? U.ago(m.last_beat_at, now) + ' ago' : 'never'],
          ['System', [m.os, m.arch].filter(Boolean).join('/')],
          ['atcd', m.labd_version ? h('span', null, m.labd_version + (m.protocol ? ' (protocol ' + m.protocol + ')' : ''), ' ', flagBadge(U.atcdFlag(r[4], m.labd_version))) : ''],
          ['Subscriptions', (m.subscriptions || []).map(function (s) { return s.provider + ': ' + (s.name || 'Unattributed') + (s.manual ? ' (manual)' : ''); }).join(' · ') || 'Unattributed'],
          ['Takes workers', m.allow_workers ? 'yes' : 'no'],
          ['Worker cap', capEditor(m)],
          ['Worktree root', rootEditor(m)],
          ['Has capacity', m.capacity_available ? 'yes' : 'no'],
          ['Warnings', (m.warnings || []).join(', ')],
          ['Joined', U.clock(m.created_at)],
          ['Revoked', m.revoked_at ? U.clock(m.revoked_at) : ''],
        ])));
        if (m.status !== 'revoked') {
          if (!accounts) { accounts = root.LabAccounts.panel(m); accountsHost.appendChild(accounts.node); } else accounts.update();
          rows.appendChild(accountsHost);
        }
        if (!checkouts) checkouts = root.LabCheckouts.machinePanel(m); else checkouts.update(m);
        rows.appendChild(checkouts.node);
        var queued = root.LabLaunch.queuePanel(r[5].entries, load);
        if (queued) rows.appendChild(queued);
        rows.appendChild(terminalPanel(m, r[3].terminals, load));
        rows.appendChild(UI.panel('Live sessions', UI.table([
          { label: 'State', cell: function (s) { return UI.stateBadge(s.state); } },
          { label: 'Session', cls: 'main', cell: function (s) { return UI.link(U.sessionHref(s), U.sessionName(s)); } },
          { label: 'Project', cell: function (s) { return S.projectChip(ctx, s.project_id); } },
          { label: 'Provider', cell: function (s) { return UI.providerBadge(s.provider); } },
          { label: 'Active', cell: function (s) { return U.ago(s.last_activity_at || s.state_at, now); } },
        ], U.sortSessions(sessions), { empty: 'No live session on this machine.' })));
        if (!stats) { stats = root.LabStats.machinePanel(m); statsHost.appendChild(stats.node); }
        stats.update({ machine: m, sessions: sessions });
        var text = U.reportText(m.report);
        U.setText(reportText, text);
        reportPanel.classList.toggle('hidden', !text);
      }, function (e) {
        if (gone) return;
        U.clear(rows); U.clear(head);
        reportPanel.classList.add('hidden');
        head.appendChild(h('h1', { text: 'Machine' }));
        rows.appendChild(UI.errorBox(e.status === 404 ? 'This machine is not known to the console.' : e));
      });
    }
    // A page left before its first read answers builds no panel: the Stats and Health panels start timers, listeners and
    // a live watch when they are made (console-api.md, "Leaving a page").
    var gone = false;
    load();
    var stop = Live.watch({ types: ['machine.', 'session.', 'terminal.', 'launch.', 'provider.'], every: 30000 }, load);
    return function () { gone = true; stop(); if (stats) stats.stop(); if (health) health.stop(); };
  }

  root.LabMachines = { terminalPanel: terminalPanel, machinesView: machinesView, machineView: machineView };
})(window);
