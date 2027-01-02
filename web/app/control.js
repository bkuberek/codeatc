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
        ['Name', req.name], ['Stream', req.lead && req.stream ? req.stream + ' (a lead of the stream)' : req.stream], ['Directory', req.directory], ['Issue', req.issue_ref || req.beads_issue], ['Branch', req.branch], ['Model', req.model],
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

  // --- the Approvals page with owner requests (owner-requests.md, "The Approvals page") ---

  // loadRequests reads the open requests, and with `decided` those closed in the last 7 days, following the cursor.
  // A refusal is answered as {error}, so that the launch approvals still show.
  function loadRequests(decided) {
    var R = root.LabRequests;
    var all = [];
    function page(cursor, left) {
      var params = { state: 'open', limit: 100, cursor: cursor || '' };
      if (decided) params.closed_since = R.closedSince(Date.now());
      return API.requests(params).then(function (r) {
        all = all.concat(r.requests || []);
        return r.next && left > 1 ? page(r.next, left - 1) : { requests: all };
      });
    }
    return page('', 5).catch(function (e) { return { requests: all, error: e }; });
  }

  // approvalsPage is the Approvals page: the requests that wait on the owner (oldest first), the launch approvals, the
  // requests of "Waiting on coordinators" in a closed section, and with "Show decided" the requests closed in the last
  // 7 days. #/approvals?request=<id> scrolls to a request's card and opens it, in its section too; with &review=<file>
  // the request's file opens beside it on a desk (review.js), where a card's file opens (on a phone, as the review page).
  function approvalsPage(host, query) {
    var R = root.LabRequests;
    var filter = 'all', decided = false;
    var focusId = (query && query.request) || '';
    var reviewReq = (query && query.review && query.request) || '';
    var reviewFile = reviewReq ? query.review : '';
    var beside = null;    // the file beside its request, drawn once: a refresh draws the rail again, not the viewer
    var reviewed = null;  // the request under review as last read, kept when a read of it fails
    var fetched = '';          // the request asked for by the address, when the list did not hold it
    var pageState = R.newState();
    var data = null;
    var chips = h('div', { class: 'chips', role: 'group', 'aria-label': 'Show' });
    var list = h('div', null, UI.loading());
    host.appendChild(h('div', { class: 'page-head' }, h('h1', { text: 'Approvals' }),
      h('label', { class: 'toggle' }, h('input', { type: 'checkbox', onchange: function (e) { decided = e.target.checked; load(); } }), ' Show decided')));
    host.appendChild(chips);
    host.appendChild(list);

    function drawChips() {
      U.clear(chips);
      R.FILTERS.forEach(function (f) {
        chips.appendChild(h('button', { type: 'button', class: 'chip' + (filter === f[0] ? ' active' : ''), 'aria-pressed': filter === f[0] ? 'true' : 'false', text: f[1],
          onclick: function () { filter = f[0]; drawChips(); draw(); } }));
      });
    }

    // drawBeside draws the request's file beside it, or only its rail again once it is drawn, open or decided alike
    // (withTarget reads the request on every refresh). When the request or its file is gone it closes the view
    // (closeBeside); without review.js it answers false, so the page draws its list.
    function drawBeside() {
      var RV = root.LabReview;
      if (!RV) return false;
      var r = data.requests.filter(function (x) { return x.id === reviewReq; })[0];
      var file = r ? RV.fileOf(r, reviewFile) : null;
      if (!file) { closeBeside(); return true; }
      if (!beside && RV.phone()) { root.location.replace(RV.href(r.id, file.id, true)); return true; }
      if (beside) { beside.update(r); return true; }
      U.clear(list);
      chips.classList.add('hidden');
      // Slice S2's decision pane, once it is on the page, draws the rail itself (LabApprovals.reviewBeside, which calls
      // LabReview.beside with its pane); until then the rail is today's request card.
      var LA = root.LabApprovals;
      if (LA && typeof LA.reviewBeside === 'function') {
        var handle = LA.reviewBeside(list, r, file) || {};
        beside = { update: handle.update || function () {}, destroy: handle.destroy || function () {} };
        return true;
      }
      beside = RV.beside(list, r, file, {
        rail: function (req) { return R.card(req, data.ctx, pageState, { now: Date.now(), onFile: RV.open, onAnswered: function () { load(); } }); },
        onClose: function () { root.location.hash = RV.backHref(reviewReq); },
      });
      return true;
    }

    // closeBeside ends the view of a file whose request or file is gone: the viewer and its keys go, the chips come
    // back, and the address drops the file (in place), which draws the request's card, or says it is not known.
    function closeBeside() {
      if (beside) { beside.destroy(); beside = null; }
      chips.classList.remove('hidden');
      root.location.replace(root.LabReview.backHref(reviewReq));
    }

    function draw() {
      if (!data) return;
      if (reviewReq && drawBeside()) return;
      var restore = UI.captureState(list);
      U.clear(list);
      var now = Date.now();
      var ctx = data.ctx;
      var g = R.groups(data.requests, filter);
      var launches = R.filterLaunchApprovals(data.approvals, filter);
      var target = focusId;
      function cardOf(r) { return R.card(r, ctx, pageState, { now: now, expand: r.id === target, onFile: root.LabReview ? root.LabReview.open : null }); }
      if (data.error) list.appendChild(UI.errorBox(data.error));
      g.atOwner.forEach(function (r) { list.appendChild(cardOf(r)); });
      if (launches.length) list.appendChild(approvalList(launches, ctx, load));
      if (!g.atOwner.length && !launches.length && !g.decided.length) {
        list.appendChild(h('p', { class: 'note empty', text: decided ? 'Nothing decided yet.' : 'Nothing waits for your decision.' }));
      }
      if (g.decided.length) {
        list.appendChild(h('h2', { class: 'req-section', text: 'Decided requests' }));
        g.decided.forEach(function (r) { list.appendChild(cardOf(r)); });
      }
      if (g.atCoordinator.length) {
        var section = h('details', { class: 'req-coordinators', 'data-key': 'req-coordinators' },
          h('summary', { text: 'Waiting on coordinators (' + g.atCoordinator.length + ')' }));
        g.atCoordinator.forEach(function (r) { section.appendChild(cardOf(r)); });
        if (g.atCoordinator.some(function (r) { return r.id === target; })) section.open = true;
        list.appendChild(section);
      }
      restore();
      if (target) {
        var el = document.getElementById('request-' + target);
        if (el) {
          focusId = ''; // once: a refresh does not scroll the page again
          el.setAttribute('tabindex', '-1');
          el.scrollIntoView({ block: 'start' }); // below the sticky bars: the card's scroll-margin-top
          el.focus({ preventScroll: true });
        } else if (fetched === target) {
          focusId = '';
          list.insertBefore(h('p', { class: 'note empty', text: 'That request is not known to the console.' }), list.firstChild);
        }
      }
    }

    // withTarget adds the request the address names when the list does not hold it. The request under review is read
    // on every refresh, so its file stays beside it once it is decided, or when it was decided before; a failed read
    // keeps the last one, and only an unknown request drops it. Any other request the address names is read once (a
    // decided one, with "Show decided" off), and a filter that would hide it is dropped.
    function withTarget(requests) {
      if (reviewReq) {
        var held = requests.filter(function (r) { return r.id === reviewReq; })[0];
        if (held) { reviewed = held; return Promise.resolve(requests); }
        return API.request(reviewReq).then(function (r) {
          reviewed = (r && r.request) || null;
          return reviewed ? requests.concat([reviewed]) : requests;
        }, function (e) {
          if (e && e.status === 404) reviewed = null;
          return reviewed ? requests.concat([reviewed]) : requests;
        });
      }
      if (!focusId) return Promise.resolve(requests);
      var found = requests.filter(function (r) { return r.id === focusId; })[0];
      if (found) {
        if (!R.matchesFilter(filter, found.kind)) { filter = 'all'; drawChips(); }
        return Promise.resolve(requests);
      }
      if (fetched === focusId) return Promise.resolve(requests);
      fetched = focusId;
      return API.request(focusId).then(function (r) {
        if (r && r.request) { filter = 'all'; drawChips(); return requests.concat([r.request]); }
        return requests;
      }, function () { return requests; });
    }

    function load() {
      return Promise.all([loadRequests(decided), API.approvals(decided ? '' : 'pending').catch(function (e) { return { approvals: [], error: e }; }), S.context()]).then(function (r) {
        return withTarget(r[0].requests).then(function (requests) {
          var approvals = (r[1].approvals || []).slice().sort(function (a, b) { return b.created_at - a.created_at; });
          data = { requests: requests, approvals: approvals, ctx: r[2], error: r[0].error || r[1].error };
          draw();
        });
      }, function (e) {
        if (beside) return; // a refresh that fails keeps the file beside its request as it is
        U.clear(list);
        list.appendChild(UI.errorBox(e));
      });
    }
    drawChips();
    load();
    var stopWatch = Live.watch({ types: ['request.', 'approval.', 'project.', 'launch.'], every: 20000 }, load);
    return function () { if (typeof stopWatch === 'function') stopWatch(); if (beside) beside.destroy(); };
  }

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

  root.LabControl = { approvalsPage: approvalsPage, approvalList: approvalList, switchesView: switchesView, usageView: usageView };
})(window);
