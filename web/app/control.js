// What the owner decides and watches: launch approvals, the kill switches (coordinators.md, "Autonomy levels",
// "Kill switches"), and the usage views, which T8's component draws (metrics.md, "Console charts").
(function (root) {
  'use strict';
  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, Live = root.LabLive, S = root.LabSessions, LL = root.LabLaunch;
  var h = U.h;

  var APPROVAL_KIND = { pending: 'warn', approved: 'ok', denied: 'bad', expired: 'dim', canceled: 'dim' };

  // --- approvals ---

  function denyDialog(a) {
    return UI.form({
      title: 'Deny this launch',
      danger: true,
      submit: 'Deny',
      fields: [{ name: 'note', label: 'Note for the coordinator (optional)', type: 'textarea', rows: 3 }],
      onSubmit: function (v) { return API.decideApproval(a.id, false, v.note); },
    });
  }

  // relaunchFacts are the rows of an approval of kind relaunch (coordinators.md, "Autonomy"): the lane and the
  // generation it starts, whether it resumes, the prompt's size, and the launch options it carries.
  function relaunchFacts(a, req, machine) {
    var prompt = req.prompt === undefined || req.prompt === null ? (req.resume ? 'none' : 'the last task again') : (req.prompt ? U.bytes(req.prompt.length) : 'none');
    return [
      ['Relaunch', h('span', null, req.provider ? UI.providerBadge(req.provider) : null, ' ',
        UI.link(U.sessionHref({ handle: req.handle, lane_id: req.lane_id }), LL.relaunchApprovalTitle(req)), machine ? ' on ' + machine : '')],
      ['Conversation', req.resume ? 'resumed' : 'started fresh'],
      ['Opening prompt', prompt],
    ].concat(LL.optionsFacts(req.launch_options));
  }

  function approvalCard(a, ctx, onChange) {
    var req = a.request || {};
    var relaunch = a.kind === 'relaunch';
    var project = ctx.projectsById[a.project_id];
    var machine = req.machine || (ctx.machines.filter(function (m) { return m.id === req.machine_id; })[0] || {}).name;
    var defaultPermission = project && project[req.provider === 'codex' ? 'codex_permission_mode' : 'claude_permission_mode'];
    var permission = req.permission_mode || defaultPermission;
    if (req.permission_mode && defaultPermission) permission += ' (project default ' + defaultPermission + ')';
    var pending = a.state === 'pending';
    var now = Date.now();
    var card = h('article', { class: 'message' + (pending ? ' needs-answer' : '') },
      h('header', null,
        h('strong', null, project ? UI.link('#/projects/' + project.id, project.slug) : U.shortId(a.project_id)),
        h('span', { class: 'sub', text: ' · ' + U.ago(a.created_at, now) + ' ago' }),
        UI.badge(a.state, APPROVAL_KIND[a.state] || 'muted'),
        pending ? h('span', { class: 'sub', text: ' expires in ' + U.until(a.expires_at, now) }) : null),
      UI.facts((relaunch ? relaunchFacts(a, req, machine) : [
        ['Launch', h('span', null, req.provider ? UI.providerBadge(req.provider) : null, ' ' + [machine ? 'on ' + machine : '', req.mode].filter(Boolean).join(' '))],
        ['Queue if blocked', req.queue ? 'Yes, for up to ' + (req.ttl || '30m') + ' after approval' : ''],
        ['Repository', req.repository || (req.role ? 'the role’s home' : req.directory ? '' : 'the home repository')],
        ['Role', req.role], ['For lane', req.for_lane], ['Permission mode', permission],
        ['Name', req.name], ['Stream', req.inherited_stream ? req.inherited_stream + ' (inherited from the session it serves)' : req.lead && req.stream ? req.stream + ' (a lead of the stream)' : req.stream], ['Directory', req.directory], ['Issue', req.issue_ref || req.beads_issue], ['Branch', req.branch], ['Model', req.model],
      ].concat(LL.optionsFacts({ add_dirs: req.add_dirs, codex_config: req.codex_config }))).concat([
        ['Asked by', a.requested_by_lane_id ? UI.link('#/sessions/' + a.requested_by_lane_id, 'coordinator ' + U.shortId(a.requested_by_lane_id)) : ''],
        ['Decided', a.decided_at ? U.clock(a.decided_at) + (a.decided_by ? ' by ' + a.decided_by : '') : ''],
        ['Note', a.note ? h('span', null, root.LabMarkdown.linkFragment(a.note, null, null)) : ''],
        ['Session', a.resulting_lane_id ? UI.link('#/sessions/' + a.resulting_lane_id, U.shortId(a.resulting_lane_id)) : ''],
      ])),
      req.prompt ? h('details', { 'data-key': 'prompt-' + a.id }, h('summary', { text: 'Opening prompt (' + U.bytes(req.prompt.length) + ')' }), h('div', { class: 'body' }, root.LabMarkdown.linkFragment(req.prompt, null, null))) : null,
      pending ? h('footer', { class: 'btn-row' },
        h('button', { class: 'btn primary', type: 'button', text: 'Approve', onclick: function () { UI.run(API.decideApproval(a.id, true, '')).then(function (r) { if (r) { UI.toast(r.queued ? 'Approved. The launch is queued for room.' : 'Approved. The launch is on its way.'); onChange(); } }); } }),
        h('button', { class: 'btn danger-text', type: 'button', text: 'Deny', onclick: function () { denyDialog(a).then(function (r) { if (r) { UI.toast('Denied.'); onChange(); } }); } })) : null);
    if (root.LabNotifications && pending) root.LabNotifications.observeAttention(card, 'approval', a.id);
    return card;
  }

  function approvalList(approvals, ctx, onChange) {
    var list = h('div');
    approvals.forEach(function (a) { list.appendChild(approvalCard(a, ctx, onChange)); });
    return list;
  }

  // The Approvals page is approvals.js (owner-requests.md, "The Approvals page"); the project page still lists its
  // pending launch approvals with approvalList.

  // --- kill switches ---

  function switchesView(host) {
    var body = h('div', null, UI.loading());
    host.appendChild(h('div', { class: 'page-head' }, h('h1', { text: 'Switches' })));
    host.appendChild(body);

    function confirm(title, intro, submit, call, ok) {
      return UI.form({ title: title, intro: intro, submit: submit, danger: true, onSubmit: call }).then(function (r) { if (r) { UI.toast(ok); load(); } });
    }

    function load() {
      return Promise.all([API.handsOff(), API.projects()]).then(function (r) {
        var on = !!r[0].on;
        var projects = (r[1].projects || []).filter(function (p) { return !p.archived_at; });
        U.clear(body);
        body.appendChild(UI.panel('Hands off', h('div', null,
          h('p', { text: on ? 'Every coordinator in every project is paused. Sessions you drive are not affected.' : 'Pauses every coordinator in every project at once. Sessions you drive are not affected. Pending approvals are canceled.' }),
          on
            ? h('button', { class: 'btn primary', type: 'button', text: 'Resume coordinators', onclick: function () { UI.run(API.setHandsOff(false), 'Hands off is off.').then(load); } })
            : h('button', { class: 'btn danger', type: 'button', text: 'Hands off', onclick: function () {
              confirm('Hands off', 'Pauses every coordinator in every project and cancels the pending approvals.', 'Hands off', function () { return API.setHandsOff(true); }, 'Hands off is on.');
            } })), on ? h('span', { class: 'badge badge-bad', text: 'ON' }) : null));
        body.appendChild(UI.panel('Projects', UI.table([
          { label: 'Project', cls: 'main', cell: function (p) { return UI.link('#/projects/' + p.id, p.name || p.slug); } },
          { label: 'State', cell: function (p) { return p.paused ? UI.badge('paused', 'bad') : UI.badge(p.autonomy, 'muted'); } },
          { label: '', cls: 'row-actions', cell: function (p) {
            return h('span', { class: 'btn-row' },
              p.paused
                ? UI.action('button', { class: 'btn small', type: 'button', text: 'Resume', onclick: function () { UI.run(API.resumeProject(p.id), p.slug + ' resumed.').then(load); } })
                : UI.action('button', { class: 'btn small', type: 'button', text: 'Pause', onclick: function () { UI.run(API.pauseProject(p.id), p.slug + ' paused.').then(load); } }),
              UI.action('button', { class: 'btn small danger-text', type: 'button', text: 'Stop workers', onclick: function () {
                confirm('Stop the workers of ' + p.slug, 'Every worker of the project stops now. Worktrees stay for inspection.', 'Stop workers', function () { return API.stopProjectWorkers(p.id); }, 'Workers are being stopped.');
              } }));
          } },
        ], projects, { empty: 'No project yet.' })));
        body.appendChild(h('p', { class: 'note', text: 'Pause: no new launches or coordinator messages, and running workers finish their turn. Stop workers: every worker of the project stops now. Every switch is recorded as an event.' }));
      }, function (e) { U.clear(body); body.appendChild(UI.errorBox(e)); });
    }
    load();
    return Live.watch({ types: ['console.', 'project.'], every: 20000 }, load);
  }

  // --- usage ---

  var uplot = null;
  // loadUPlot adds the vendored uPlot release once; the charts need it, and the tables work without it.
  function loadUPlot() {
    if (uplot) return uplot;
    uplot = new Promise(function (resolve) {
      var css = h('link', { rel: 'stylesheet', href: '/ui/vendor/uplot/uPlot.min.css' });
      var script = h('script', { src: '/ui/vendor/uplot/uPlot.iife.min.js' });
      script.addEventListener('load', function () { resolve(true); });
      script.addEventListener('error', function () { script.remove(); resolve(false); });
      document.head.appendChild(css);
      document.head.appendChild(script);
    });
    return uplot;
  }

  // usageView mounts the usage views; a query of the hash (#/usage?machine=beta or ?project=codeatc) sets their filter.
  function usageView(host, query) {
    var mountPoint = h('div', { class: 'usage-mount' });
    host.appendChild(h('div', { class: 'page-head' }, h('h1', { text: 'Usage' })));
    host.appendChild(mountPoint);
    var alive = true;
    var scope = query && (query.machine || query.project) ? { machine: query.machine || '', project: query.project || '' } : null;
    loadUPlot().then(function () { if (alive) root.LabUsage.mount(mountPoint, { scope: scope }); });
    return function () { alive = false; };
  }

  root.LabControl = { approvalList: approvalList, switchesView: switchesView, usageView: usageView };
})(window);
