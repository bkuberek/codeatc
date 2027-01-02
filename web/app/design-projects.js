// Prototype of proposal 0017 (projects), behind the design flag: #/projects?design=0017 turns it on, ?design=off turns
// it off (kept in localStorage, as 0016's flag). It redraws the Projects list and a project's page: a header with the
// project's state in one line, the tab bar at the top (Overview, Sessions, Inbox, Approvals, Artifacts, Files, Work,
// Activity, Setup), and an Overview of what needs the owner, the crew, the work, capacity and spend. The Inbox,
// Approvals and Artifacts tabs are proposal 0016's (design.js); Sessions, Files and Activity mount the app's own
// panels. It reads the demo console; the streams and the budget it shows for a project with none are invented
// (STREAMS, BUDGET below). Design branch only; never merged.
(function (root) {
  'use strict';
  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, Live = root.LabLive;
  var h = U.h;
  var FLAG = 'codeatc-design', TAB_KEY = 'codeatc-d17-tab', FILTER_KEY = 'codeatc-d17-filter';
  var AUTONOMY = { manual: 'Manual', supervised: 'Supervised', autonomous: 'Autonomous' };
  var WORK_ORDER = [['in_progress', 'in progress'], ['ready', 'ready'], ['todo', 'to do'], ['backlog', 'backlog'], ['blocked', 'blocked'], ['done', 'done']];

  // Invented streams (proposal 0012) and a budget (proposal 0011) for the demo's projects, which have none, so the
  // prototype can show how they read. A project with streams or a daily cap of its own shows its own.
  var STREAMS = {
    harbor: [
      { slug: 'payments', name: 'Payments', scope: 'label payments', paths: 'services/api/payments/', cap: 2, lead: 'none', counts: { in_progress: 1, ready: 2, blocked: 1, done: 2 } },
      { slug: 'orders', name: 'Orders', scope: 'label orders', paths: 'services/api/orders/', cap: 2, lead: 'on_demand', counts: { in_progress: 1, ready: 1, done: 1 } },
      { slug: 'web', name: 'Web', scope: 'harbor-web', paths: '', cap: 1, lead: 'none', counts: { todo: 2, backlog: 1 } },
    ],
  };
  var BUDGET = { harbor: 320, lumen: 180, tidewater: 150 };

  function on() {
    var m = /[?&]design=([^&]+)/.exec(root.location.hash || '');
    if (m) { try { if (m[1] === 'off') root.localStorage.removeItem(FLAG); else root.localStorage.setItem(FLAG, m[1]); } catch (e) { /* private mode */ } }
    try { return root.localStorage.getItem(FLAG) === '0017'; } catch (e) { return false; }
  }
  function phone() { return root.matchMedia ? root.matchMedia('(max-width: 720px)').matches : false; }
  function parts() { return root.LabDesign && root.LabDesign.parts; }
  function store(key, fallback) { try { return root.localStorage.getItem(key) || fallback; } catch (e) { return fallback; } }
  function keep(key, v) { try { root.localStorage.setItem(key, v); } catch (e) { /* private mode */ } }
  function money(n) { return n >= 1000 ? '$' + (n / 1000).toFixed(n >= 10000 ? 0 : 1) + 'k' : '$' + Math.round(n); }
  function plural(n, one, many) { return n + ' ' + (n === 1 ? one : (many || one + 's')); }
  function ago(ms, now) { if (!ms) return ''; var a = U.ago(ms, now || Date.now()); return a === 'now' ? 'now' : a + ' ago'; }
  function providerName(p) { return p === 'codex' ? 'Codex' : p === 'claude' ? 'Claude Code' : p || ''; }
  function paint(node, p) {
    var dot = UI.projectDot(p);
    ['--proj-h', '--proj-color'].forEach(function (k) { var v = dot.style.getPropertyValue(k); if (v) node.style.setProperty(k, v); });
    if (dot.style.getPropertyValue('--proj-color')) node.classList.add('custom');
    return node;
  }
  function icon(name) { return UI.icon(name); }
  // sized sets one style property through the CSSOM: the console's CSP refuses style attributes.
  function sized(node, prop, value) { node.style[prop] = value; return node; }

  // mark is a session's sign: its role's shape (0016's avatars) with a ring in the colour of its state.
  function mark(p, s, size) {
    var P = parts();
    var role = s.role === 'coordinator' || s.role === 'worker' || s.role === 'reviewer' || s.role === 'planner' ? s.role : s.kind === 'observed' ? 'driven' : 'worker';
    var node = P ? P.avatar({ bySlug: {} }, { kind: 'session', role: role }, size) : h('span', { class: 'd16-avatar' });
    paint(node, p);
    node.classList.add('d17-mark');
    node.setAttribute('data-state', stateTone(s));
    return node;
  }
  function stateTone(s) {
    if (!s || s.ended_at) return 'off';
    if (s.stalled || s.unreachable) return 'bad';
    if (s.state === 'waiting' || s.state === 'needs_input' || s.state === 'blocked') return 'wait';
    if (s.state === 'working' || s.state === 'busy') return 'work';
    return 'idle';
  }
  function statePill(s) {
    var tone = stateTone(s);
    var text = !s ? 'no session' : s.stalled ? 'stalled' : s.unreachable ? 'unreachable' : String(s.state || '').replace(/_/g, ' ');
    return h('span', { class: 'd17-state d17-state-' + tone, text: text });
  }
  function meter(used, total, opts) {
    opts = opts || {};
    var pct = total ? Math.min(100, Math.round(used / total * 100)) : 0;
    return h('span', { class: 'd17-meter' + (opts.tone ? ' ' + opts.tone : '') + (opts.big ? ' big' : ''), role: 'meter', 'aria-valuemin': '0', 'aria-valuemax': String(total || 0), 'aria-valuenow': String(used), 'aria-label': opts.label || '' },
      sized(h('span', { class: 'd17-meter-fill' }), 'width', pct + '%'));
  }
  // workBar is a tracker's counts as one stacked bar, in the Work page's order.
  function workBar(counts, opts) {
    opts = opts || {};
    var total = 0;
    WORK_ORDER.forEach(function (k) { total += counts[k[0]] || 0; });
    var bar = h('span', { class: 'd17-workbar' + (opts.big ? ' big' : ''), role: 'img', 'aria-label': workText(counts) || 'No item' });
    WORK_ORDER.forEach(function (k) {
      var n = counts[k[0]] || 0;
      if (n) bar.appendChild(sized(h('span', { class: 'd17-wb d17-wb-' + k[0], title: n + ' ' + k[1] }), 'flexGrow', String(n)));
    });
    if (!total) bar.classList.add('empty');
    return bar;
  }
  function workText(counts, keys) {
    return (keys || ['in_progress', 'ready', 'blocked']).filter(function (k) { return counts[k]; }).map(function (k) {
      return counts[k] + ' ' + WORK_ORDER.filter(function (w) { return w[0] === k; })[0][1];
    }).join(' · ');
  }
  function countsOf(summary) {
    if (!summary || !summary.summary) return null;
    var c = Object.assign({}, summary.summary.counts || {});
    c.ready = summary.summary.ready || 0;
    c.todo = Math.max(0, (c.todo || 0) - c.ready);
    return c;
  }
  // spark is a week of API-equivalent cost as bars, one per day, each split by provider.
  function spark(series, opts) {
    opts = opts || {};
    var days = {};
    (series || []).forEach(function (s) { (s.points || []).forEach(function (pt) { days[pt[0]] = days[pt[0]] || {}; days[pt[0]][s.key] = pt[1]; }); });
    var keys = Object.keys(days).sort();
    var max = 0;
    keys.forEach(function (k) { var t = 0; Object.keys(days[k]).forEach(function (p) { t += days[k][p]; }); max = Math.max(max, t); });
    var node = h('span', { class: 'd17-spark' + (opts.big ? ' big' : ''), 'aria-hidden': 'true' });
    keys.forEach(function (k, i) {
      var col = h('span', { class: 'd17-spark-col' + (i === keys.length - 1 ? ' today' : ''), title: new Date(+k).toLocaleDateString(undefined, { weekday: 'short' }) });
      ['codex', 'claude'].forEach(function (p) {
        var v = days[k][p] || 0;
        if (v) col.appendChild(sized(h('span', { class: 'd17-spark-' + p }), 'height', Math.max(2, v / max * 100) + '%'));
      });
      node.appendChild(col);
    });
    return node;
  }
  function costTotal(stats) { return stats && stats.usage && stats.usage.totals ? stats.usage.totals.cost_usd || 0 : 0; }
  function costToday(stats) {
    var t = 0;
    ((stats && stats.usage && stats.usage.cost) || []).forEach(function (s) { var pts = s.points || []; if (pts.length) t += pts[pts.length - 1][1]; });
    return t;
  }

  // --- the data both pages read ---

  var askedRead = false;
  function fleet() {
    var P = parts();
    return Promise.all([
      API.projects().then(function (r) { return (r.projects || []).filter(function (p) { return !p.archived_at; }); }),
      API.sessions({ live: '1', limit: 1000 }).then(function (r) { return r.sessions || []; }, function () { return []; }),
      API.approvals('pending').then(function (r) { return r.approvals || []; }, function () { return []; }),
      API.workSummaries().then(function (r) { return r.summaries || []; }, function () { return []; }),
      P ? P.load(true) : Promise.resolve(null),
      API.launchQueue({}).then(function (r) { return r.entries || []; }, function () { return []; }),
    ]).then(function (r) {
      var projects = r[0];
      return Promise.all(projects.map(function (p) { return API.projectStats(p.id, '7d').catch(function () { return null; }); })).then(function (stats) {
        var by = {};
        projects.forEach(function (p, i) {
          var sessions = r[1].filter(function (s) { return s.project_id === p.id; });
          var summary = r[3].filter(function (w) { return w.project_id === p.id; })[0];
          var m = r[4];
          var requests = m ? m.requests.filter(function (x) { return x.project === p.slug && x.state === 'at_owner'; }) : [];
          var threads = m ? m.threads.filter(function (t) { return t.project === p.slug && t.waiting; }) : [];
          var queued = r[5].filter(function (q) { return q.project_id === p.id; });
          by[p.id] = {
            project: p, sessions: sessions, stats: stats[i], summary: summary, counts: countsOf(summary), requests: requests, threads: threads, queued: queued,
            coordinator: sessions.filter(function (s) { return s.lane_id === p.coordinator_lane_id; })[0] || null,
            workers: sessions.filter(function (s) { return s.role === 'worker'; }),
            waits: requests.length + threads.length,
          };
        });
        // A tracker never read is read once per visit, as proposal 0017's slice P4 would on a schedule.
        var unread = projects.some(function (p) { return p.tracker_kind !== 'none' && !by[p.id].summary; });
        var reading = unread && !askedRead;
        if (reading) { askedRead = true; API.refreshWorkSummaries().catch(function () { /* the next visit asks again */ }); }
        return { projects: projects, by: by, model: r[4], now: Date.now(), reading: reading };
      });
    });
  }

  // --- the Projects list ---

  function listView(host) {
    var filter = store(FILTER_KEY, 'all'), q = '';
    var node = h('div', { class: 'd17 d17-list-page' });
    var lede = h('p', { class: 'd16-lede' });
    var search = h('input', { type: 'search', placeholder: 'Search projects', 'aria-label': 'Search projects', oninput: function () { q = search.value.trim().toLowerCase(); draw(); } });
    var segHost = h('div', { class: 'd17-list-bar' });
    var grid = h('div', { class: 'd17-grid' }, UI.loading());
    node.appendChild(h('div', { class: 'page-head d16-head' },
      h('div', null, h('h1', { text: 'Projects' }), lede),
      h('div', { class: 'd16-head-tools' },
        h('label', { class: 'd16-search' }, icon('filter'), search),
        h('button', { type: 'button', class: 'd16-icon-btn', title: 'Read every project’s tracker once', 'aria-label': 'Refresh work', onclick: function () { UI.run(API.refreshWorkSummaries()).then(function () { root.setTimeout(load, 3000); }); } }, icon('refresh')),
        h('button', { type: 'button', class: 'btn primary', onclick: function () { var P = root.LabProjects.parts; if (P) P.createDialog().then(function (r) { if (r) load(); }); }, 'aria-label': 'New project' }, icon('add'), h('span', { class: 'd17-hide-phone', text: 'New project' })))));
    node.appendChild(segHost);
    node.appendChild(grid);
    host.appendChild(node);
    var data = null;

    function draw() {
      if (!data) return;
      var all = data.projects.map(function (p) { return data.by[p.id]; });
      var working = 0, waits = 0;
      all.forEach(function (x) { working += x.sessions.filter(function (s) { return stateTone(s) === 'work'; }).length; waits += x.waits; });
      U.clear(lede);
      lede.appendChild(document.createTextNode(plural(all.length, 'project') + ' · ' + plural(working, 'session') + ' working'));
      if (waits) lede.appendChild(h('span', null, ' · ', h('span', { class: 'd17-lede-wait', text: waits + ' wait' + (waits === 1 ? 's' : '') + ' for you' })));
      var groups = {
        all: all,
        needs: all.filter(function (x) { return x.waits || x.queued.length || needsCoordinator(x); }),
        active: all.filter(function (x) { return !x.project.paused && x.sessions.some(function (s) { return stateTone(s) === 'work'; }); }),
        paused: all.filter(function (x) { return x.project.paused; }),
      };
      U.clear(segHost);
      segHost.appendChild(parts().seg([['all', 'All', groups.all.length], ['needs', 'Needs you', groups.needs.length], ['active', 'Working', groups.active.length], ['paused', 'Paused', groups.paused.length]], filter, function (f) { filter = f; keep(FILTER_KEY, f); draw(); }, 'Show'));
      var shown = (groups[filter] || all).filter(function (x) { return !q || (x.project.name + ' ' + x.project.slug).toLowerCase().indexOf(q) >= 0; });
      U.clear(grid);
      if (!shown.length) { grid.appendChild(h('div', { class: 'd16-clear' }, h('span', { class: 'd16-check big' }, icon('projects')), h('strong', { text: q ? 'No project matches “' + q + '”' : 'Nothing here' }))); return; }
      shown.forEach(function (x) { grid.appendChild(projectCard(x, data.now)); });
    }
    function load() {
      return fleet().then(function (d) { data = d; draw(); if (d.reading) root.setTimeout(load, 4000); }, function (e) { U.clear(grid); grid.appendChild(UI.errorBox(e)); });
    }
    load();
    return Live.watch({ types: ['project.', 'approval.', 'session.', 'launch.', 'request.'], every: 30000 }, load);
  }
  function needsCoordinator(x) { return x.project.autonomy !== 'manual' && !x.coordinator; }

  // projectCard is one project on the list: who runs it, what waits, the work, and the week's spend.
  function projectCard(x, now) {
    var p = x.project;
    var href = '#/projects/' + encodeURIComponent(p.id);
    var card = paint(h('article', { class: 'd17-card' + (p.paused ? ' paused' : '') + (x.waits ? ' waits' : ''), 'data-project': p.slug }), p);
    var c = x.coordinator;
    var alert = x.waits ? h('a', { class: 'd17-waits-chip', href: href + '?tab=' + (x.requests.length ? 'approvals' : 'inbox'), text: x.waits + ' wait' + (x.waits === 1 ? 's' : '') + ' for you' })
      : x.queued.length ? h('span', { class: 'd17-queued-chip', text: plural(x.queued.length, 'launch', 'launches') + ' queued' })
        : needsCoordinator(x) ? h('span', { class: 'd17-queued-chip', text: 'No coordinator' }) : null;
    var active = x.sessions.reduce(function (a, s) { return Math.max(a, s.last_activity_at || 0); }, 0);
    card.appendChild(h('a', { class: 'd17-card-link', href: href, 'aria-label': p.name || p.slug }));
    card.appendChild(h('header', { class: 'd17-card-head' },
      h('span', { class: 'd17-card-title' }, UI.projectDot(p), h('strong', { text: p.name || p.slug }), h('span', { class: 'd17-slug', text: p.slug })),
      alert));
    card.appendChild(h('div', { class: 'd17-card-tags' },
      h('span', { class: 'd17-tag d17-tag-' + p.autonomy, text: AUTONOMY[p.autonomy] || p.autonomy }),
      p.paused ? h('span', { class: 'd17-tag d17-tag-paused' }, icon('pause'), 'Paused') : null,
      (p.streams || []).length || STREAMS[p.slug] ? h('span', { class: 'd17-tag', text: plural(((p.streams || []).length ? p.streams : STREAMS[p.slug]).length, 'stream') }) : null,
      h('span', { class: 'grow' }),
      active ? h('span', { class: 'sub', text: stateTone(c) === 'work' || x.workers.some(function (s) { return stateTone(s) === 'work'; }) ? 'active now' : 'active ' + ago(active, now) }) : null));
    // The crew: the coordinator first, then every live session, then the empty places under the worker cap.
    var crew = h('div', { class: 'd17-crew' });
    if (c) crew.appendChild(h('span', { class: 'd17-crew-coord', title: c.handle + ' · ' + c.state }, mark(p, c, 'sm'), h('span', null, h('span', { class: 'd17-crew-name', text: 'Coordinator' }), h('span', { class: 'sub', text: c.state + (c.machine_name ? ' on ' + c.machine_name : '') }))));
    else crew.appendChild(h('span', { class: 'd17-crew-coord none' }, mark(p, { role: 'coordinator', ended_at: 1 }, 'sm'), h('span', null, h('span', { class: 'd17-crew-name', text: p.autonomy === 'manual' ? 'You drive it' : 'No coordinator' }), h('span', { class: 'sub', text: p.autonomy === 'manual' ? 'manual' : 'start one' }))));
    var dots = h('span', { class: 'd17-crew-dots' });
    x.sessions.filter(function (s) { return s !== c; }).slice(0, 10).forEach(function (s) { var d = mark(p, s, 'xs'); d.title = s.handle + ' · ' + s.role + ' · ' + s.state; dots.appendChild(d); });
    for (var i = x.workers.length; i < Math.min(p.max_workers, 10); i++) dots.appendChild(h('span', { class: 'd17-slot', title: 'A free worker place' }));
    crew.appendChild(h('span', { class: 'd17-crew-right' }, dots, h('span', { class: 'sub d17-crew-count', text: x.workers.length + ' / ' + p.max_workers + ' workers' })));
    card.appendChild(crew);
    // The work.
    var counts = x.counts;
    card.appendChild(h('div', { class: 'd17-card-work' },
      h('div', { class: 'd17-row-between' }, h('span', { class: 'd17-label', text: 'Work' }),
        h('a', { class: 'd17-sub-link', href: href + '/work', text: counts ? (workText(counts) || plural(counts.done || 0, 'item') + ' done') : p.tracker_kind === 'none' ? 'No tracker' : 'Not read yet' })),
      counts ? workBar(counts) : h('span', { class: 'd17-workbar empty' })));
    // The week's spend.
    var total = costTotal(x.stats);
    card.appendChild(h('footer', { class: 'd17-card-foot' },
      h('span', { class: 'd17-label', text: 'Last 7 days' }),
      x.stats ? spark(x.stats.usage.cost) : null,
      h('span', { class: 'd17-money', title: 'API-equivalent (estimate)', text: money(total) })));
    return card;
  }

  // --- a project's page ---

  var TABS = [['overview', 'Overview'], ['sessions', 'Sessions'], ['inbox', 'Inbox'], ['approvals', 'Approvals'], ['artifacts', 'Artifacts'], ['files', 'Files'], ['work', 'Work'], ['activity', 'Activity'], ['setup', 'Setup']];

  function projectView(host, params) {
    var query = params.query || {};
    var node = h('div', { class: 'd17 d17-project' }, UI.loading());
    host.appendChild(node);
    var gone = false, stopTab = null, stopWatch = null, data = null, ctx = null, tab = null, events = [];
    var head = h('div', { class: 'd17-phead' });
    var tabbar = h('nav', { class: 'd17-tabs', role: 'tablist', 'aria-label': 'Project' });
    var body = h('div', { class: 'd17-tabbody' });
    var sessionsList = null, browse = null, stats = null;

    Promise.all([API.project(params.id), root.LabSessions.context()]).then(function (r) {
      if (gone) return;
      var p = r[0].project || r[0];
      ctx = r[1];
      params.pid = p.id;
      U.clear(node);
      node.appendChild(head);
      node.appendChild(tabbar);
      node.appendChild(body);
      tab = TABS.some(function (t) { return t[0] === query.tab; }) ? query.tab : store(TAB_KEY + ':' + p.id, 'overview');
      if (tab === 'work') tab = 'overview';
      refresh(p);
      stopWatch = Live.watch({ types: ['project.', 'approval.', 'session.', 'launch.', 'request.', 'message.'], every: 30000 }, function () { refresh(); });
    }, function (e) { U.clear(node); node.appendChild(UI.errorBox(e && e.status === 404 ? 'This project is not known to the console.' : e)); });

    function refresh(first) {
      return Promise.all([fleet(), API.eventsFor('project', params.pid).catch(function () { return []; })]).then(function (r) {
        if (gone) return;
        data = r[0];
        events = r[1];
        if (data.reading) root.setTimeout(function () { if (!gone) refresh(); }, 4000);
        var x = data.by[params.pid];
        if (!x) return;
        drawHead(x);
        drawTabs(x);
        if (first || tab === 'overview') pick(tab, true);
        else if (tab === 'activity' && stats) stats.update({ project: x.project, sessions: x.sessions, approvals: [], ctx: ctx });
      });
    }

    function drawHead(x) {
      var p = x.project, c = x.coordinator;
      U.clear(head);
      var working = x.sessions.filter(function (s) { return stateTone(s) === 'work'; }).length;
      var line = [];
      line.push(c ? 'Coordinator ' + c.state + (c.machine_name ? ' on ' + c.machine_name : '') : p.autonomy === 'manual' ? 'You coordinate' : 'No coordinator');
      line.push(x.workers.length + ' of ' + p.max_workers + ' workers' + (working ? ', ' + working + ' working' : ''));
      if (x.counts) line.push(workText(x.counts, ['in_progress', 'ready']) || 'no open item');
      line.push(money(costTotal(x.stats)) + ' this week');
      var more = h('button', { type: 'button', class: 'd16-icon-btn', 'aria-label': 'More', title: 'More', onclick: function () { menu(p); } }, icon('more'));
      head.appendChild(h('div', { class: 'd17-phead-main' },
        h('p', { class: 'crumbs' }, UI.link('#/projects', 'Projects'), ' / ', p.slug),
        h('div', { class: 'd17-phead-title' }, UI.projectDot(p), h('h1', { text: p.name || p.slug }),
          h('span', { class: 'd17-tag d17-tag-' + p.autonomy, text: AUTONOMY[p.autonomy] }), p.paused ? h('span', { class: 'd17-tag d17-tag-paused' }, icon('pause'), 'Paused') : null),
        h('p', { class: 'd17-phead-line', text: line.join(' · ') })));
      head.appendChild(h('div', { class: 'd17-phead-actions' },
        p.paused
          ? h('button', { class: 'btn', type: 'button', onclick: function () { UI.run(API.resumeProject(p.id), 'Project resumed.').then(function () { refresh(); }); } }, icon('play'), h('span', { class: 'd17-hide-phone', text: 'Resume' }))
          : h('button', { class: 'btn', type: 'button', onclick: function () { UI.run(API.pauseProject(p.id), 'Project paused.').then(function () { refresh(); }); } }, icon('pause'), h('span', { class: 'd17-hide-phone', text: 'Pause' })),
        h('button', { type: 'button', class: 'btn primary', onclick: function () { root.LabSessions.launchDialog(ctx, { project: p.slug }); } }, icon('launch'), h('span', { text: phone() ? 'Launch' : 'Launch a worker' })),
        more));
    }
    function menu(p) {
      var dlg = UI.sheet('Project', h('div', { class: 'sheet-menu' }, h('nav', { class: 'sheet-list', 'aria-label': 'Project' },
        h('a', { class: 'sheet-item', href: '#/projects/' + encodeURIComponent(p.id) + '/settings' }, icon('settings'), 'Settings'),
        h('a', { class: 'sheet-item', href: '#/usage?project=' + encodeURIComponent(p.slug) }, icon('usage'), 'Open in Usage'),
        h('button', { type: 'button', class: 'sheet-item danger-text', onclick: function () { dlg.close(); UI.form({ title: 'Stop the workers of ' + p.name, danger: true, submit: 'Stop workers', intro: 'Every worker of the project is stopped now. Worktrees stay for inspection. The coordinator keeps running.', onSubmit: function () { return API.stopProjectWorkers(p.id); } }); } }, icon('stop'), 'Stop workers'))));
    }

    function drawTabs(x) {
      var p = x.project;
      var counts = {
        sessions: x.sessions.length, inbox: x.threads.length, approvals: x.requests.length,
        artifacts: data.model ? Object.keys(data.model.artifacts).filter(function (k) { return data.model.artifacts[k].project === p.slug; }).length : 0,
      };
      U.clear(tabbar);
      TABS.forEach(function (t) {
        var n = counts[t[0]];
        var hot = (t[0] === 'inbox' || t[0] === 'approvals') && n;
        var attrs = { class: 'd17-tab', role: 'tab', 'aria-selected': String(tab === t[0]), 'data-tab': t[0] };
        var inner = [h('span', { text: t[1] }), n ? h('span', { class: 'd16-count' + (hot ? ' hot' : ''), text: String(n) }) : null];
        if (t[0] === 'work') tabbar.appendChild(h('a', Object.assign(attrs, { href: '#/projects/' + encodeURIComponent(p.id) + '/work', role: 'link' }), inner, h('span', { class: 'd17-tab-out', 'aria-hidden': 'true', text: '↗' })));
        else tabbar.appendChild(h('button', Object.assign(attrs, { type: 'button', onclick: function () { pick(t[0]); } }), inner));
      });
    }

    function pick(key, redraw) {
      var x = data.by[params.pid], p = x.project;
      var same = key === tab && !redraw;
      tab = key;
      keep(TAB_KEY + ':' + p.id, key);
      tabbar.querySelectorAll('[data-tab]').forEach(function (b) { b.setAttribute('aria-selected', String(b.getAttribute('data-tab') === key)); });
      var sel = tabbar.querySelector('[aria-selected=true]');
      // The chosen tab stays in view in a bar that scrolls sideways (a phone), without scrolling the page.
      if (sel) tabbar.scrollTo({ left: sel.offsetLeft - (tabbar.clientWidth - sel.offsetWidth) / 2, behavior: redraw ? 'auto' : 'smooth' });
      if (same) return;
      // Sessions, Files and Activity keep their panels between visits; the others are drawn again.
      if (stopTab) { stopTab(); stopTab = null; }
      if (browse && key !== 'files') browse.hide();
      var restore = key === 'overview' && redraw ? UI.captureState(body) : null;
      U.clear(body);
      var hash = '#/projects/' + encodeURIComponent(p.id) + (key === 'overview' ? '' : '?tab=' + key);
      if (root.location.hash !== hash && root.history && root.history.replaceState) root.history.replaceState(null, '', hash);
      if (key === 'overview') { body.appendChild(overview(x)); if (restore) restore(); return; }
      if (key === 'sessions') {
        if (!sessionsList) sessionsList = root.LabSessions.sessionList({ key: 'codeatc-d17-sessions', project: p.id, empty: 'No live session in this project.', coordinator: function () { return p.coordinator_lane_id || ''; } });
        sessionsList.setContext(ctx);
        body.appendChild(h('section', { class: 'panel d17-tabpanel' }, sessionsList.node));
        return;
      }
      if (key === 'files') {
        if (!browse) { browse = root.LabBrowse.panel(p); browse.open(query); }
        browse.update(p);
        body.appendChild(h('section', { class: 'panel d17-tabpanel' }, browse.node));
        browse.show();
        return;
      }
      if (key === 'activity') { body.appendChild(activity(x)); return; }
      if (key === 'setup') { body.appendChild(setup(x)); return; }
      var d = root.LabDesign ? root.LabDesign.projectTabs(p).filter(function (t) { return t[0] === key; })[0] : null;
      if (d) { var host2 = h('div', { class: 'ptab-body d17-d16' }); body.appendChild(host2); stopTab = d[3](host2) || null; }
    }

    // overview is the project at a glance: what needs the owner, the crew, the work, capacity, spend and the latest
    // events, in the order the owner reads them.
    function overview(x) {
      var p = x.project;
      var main = h('div', { class: 'd17-ov-main' }, needsYou(x), work(x), crew(x));
      var side = h('aside', { class: 'd17-ov-side' }, capacity(x), spend(x), policy(x), recent(x));
      return h('div', { class: 'd17-overview' }, main, side);
    }
    function section(title, sub, action, content, extra) {
      return h('section', { class: 'd17-sec' + (extra ? ' ' + extra : '') },
        h('header', { class: 'd17-sec-head' }, h('h2', { text: title }), sub ? h('span', { class: 'd17-sec-sub', text: sub }) : null, h('span', { class: 'grow' }), action || null),
        content);
    }
    function tabLink(key, text) { return h('button', { type: 'button', class: 'd17-sub-link', onclick: function () { pick(key); root.scrollTo({ top: 0, behavior: 'smooth' }); } }, text); }

    function needsYou(x) {
      var P = parts(), p = x.project, m = data.model;
      var rows = [];
      x.requests.slice().sort(function (a, b) { return (a.expires_at || Infinity) - (b.expires_at || Infinity); }).forEach(function (r) { rows.push(P.queueRow(m, r, false)); });
      x.threads.forEach(function (t) { rows.push(P.threadRow(m, t, false)); });
      x.queued.forEach(function (q) {
        rows.push(h('div', { class: 'd17-alert' }, h('span', { class: 'd17-alert-icon' }, icon('holding')),
          h('div', { class: 'd17-alert-main' }, h('strong', { text: 'A launch waits: ' + q.label }), h('span', { class: 'sub', text: ((q.last_reasons || [])[0] || {}).message || 'queued' })),
          p.paused ? h('button', { class: 'btn small', type: 'button', text: 'Resume project', onclick: function () { UI.run(API.resumeProject(p.id), 'Project resumed.').then(function () { refresh(); }); } }) : null));
      });
      if (needsCoordinator(x)) rows.unshift(h('div', { class: 'd17-alert bad' }, h('span', { class: 'd17-alert-icon' }, icon('roles')),
        h('div', { class: 'd17-alert-main' }, h('strong', { text: 'The project has no coordinator' }), h('span', { class: 'sub', text: 'Nothing is launched or reviewed until one runs.' })),
        h('button', { class: 'btn small primary', type: 'button', text: 'Start coordinator', onclick: function () { root.LabProjects.parts.confirmStart(p, ctx.machines, false).then(function () { refresh(); }); } })));
      var total = x.requests.length + x.threads.length;
      var action = total ? h('span', { class: 'd17-links' }, x.requests.length ? tabLink('approvals', 'Approvals (' + x.requests.length + ')') : null, x.threads.length ? tabLink('inbox', 'Inbox (' + x.threads.length + ')') : null) : null;
      if (!rows.length) {
        return section('Needs you', null, null, h('div', { class: 'd17-calm' }, h('span', { class: 'd16-check' }, icon('approvals')), h('div', null, h('strong', { text: 'Nothing waits for you' }), h('span', { class: 'sub', text: 'Decisions, questions and held launches of ' + p.name + ' show here first.' }))), 'd17-needs calm');
      }
      var shown = rows.slice(0, 4);
      return section('Needs you', plural(rows.length, 'item'), action, h('div', { class: 'd17-needs-list' }, shown, rows.length > 4 ? h('p', { class: 'sub', text: '+ ' + (rows.length - 4) + ' more' }) : null), 'd17-needs');
    }

    function crew(x) {
      var p = x.project, c = x.coordinator, now = data.now;
      var list = h('div', { class: 'd17-crew-list' });
      // The coordinator.
      list.appendChild(c ? crewRow(p, c, now, { lead: true }) : h('div', { class: 'd17-member lead empty' },
        mark(p, { role: 'coordinator', ended_at: 1 }),
        h('div', { class: 'd17-member-main' }, h('div', { class: 'd17-member-top' }, h('strong', { text: 'Coordinator' }), h('span', { class: 'sub mono', text: 'coordinator:' + p.slug })),
          h('span', { class: 'sub', text: p.autonomy === 'manual' ? 'Manual autonomy: you launch and merge.' : 'Not running. ' + (p.coordinator_provider ? 'A new one is ' + providerName(p.coordinator_provider) + (p.coordinator_machine ? ' on ' + p.coordinator_machine : '') + '.' : '') })),
        p.autonomy === 'manual' ? null : h('button', { class: 'btn small', type: 'button', text: 'Start', onclick: function () { root.LabProjects.parts.confirmStart(p, ctx.machines, !!p.coordinator_lane_id).then(function () { refresh(); }); } })));
      // Streams with a lead of their own, and roles, each with its live sessions or its empty place.
      (p.roles || []).forEach(function (role) {
        var live = x.sessions.filter(function (s) { return (role.sessions || []).some(function (rs) { return rs.lane_id === s.lane_id; }); });
        if (live.length) live.forEach(function (s) { list.appendChild(crewRow(p, s, now, { role: role })); });
        else list.appendChild(h('div', { class: 'd17-member ghost' },
          mark(p, { role: role.reviews ? 'reviewer' : role.slug === 'planner' ? 'planner' : 'worker', state: 'off', ended_at: 1 }),
          h('div', { class: 'd17-member-main' }, h('div', { class: 'd17-member-top' }, h('strong', { text: role.name }), h('span', { class: 'sub mono', text: role.address })),
            h('span', { class: 'sub', text: (role.lifecycle === 'standing' ? 'Standing, not running' : 'On demand · no session') + ' · ' + providerName(role.provider) + (role.machine ? ' on ' + role.machine : '') })),
          h('span', { class: 'd17-state d17-state-off', text: role.lifecycle === 'standing' ? 'stopped' : 'on demand' })));
      });
      var roleLanes = {};
      (p.roles || []).forEach(function (r) { (r.sessions || []).forEach(function (s) { roleLanes[s.lane_id] = true; }); });
      var others = x.sessions.filter(function (s) { return s !== c && !roleLanes[s.lane_id]; });
      var workers = others.filter(function (s) { return s.role === 'worker'; }), rest = others.filter(function (s) { return s.role !== 'worker'; });
      if (workers.length || rest.length) list.appendChild(h('div', { class: 'd17-crew-sep', text: 'Workers' }));
      workers.concat(rest).forEach(function (s) { list.appendChild(crewRow(p, s, now, {})); });
      var free = Math.max(0, p.max_workers - x.workers.length);
      if (free) { var slots = h('span', { class: 'd17-slots' }); for (var i = 0; i < Math.min(free, 6); i++) slots.appendChild(h('span', { class: 'd17-slot' })); list.appendChild(h('div', { class: 'd17-member slot' }, slots, h('span', { class: 'sub', text: plural(free, 'free worker place') + ' of ' + p.max_workers + (p.paused ? ' · paused: nothing launches' : '') }))); }
      var sub = plural(x.sessions.length, 'live session');
      return section('Crew', sub, h('span', { class: 'd17-links' }, tabLink('sessions', 'All sessions'), h('a', { class: 'd17-sub-link', href: '#/projects/' + encodeURIComponent(p.id) + '/settings?section=coordinator', text: 'Roles' })), list, 'd17-crew-sec');
    }
    function crewRow(p, s, now, opts) {
      var P = parts();
      var item = s.issue_ref;
      var progress = s.work_total ? h('span', { class: 'd17-progress', title: (s.work_note || '') }, meter(s.work_done || 0, s.work_total, { label: 'Step ' + (s.work_done || 0) + ' of ' + s.work_total }), h('span', { class: 'sub', text: (s.work_done || 0) + ' of ' + s.work_total })) : null;
      var ctxInfo = U.contextInfo(s);
      return h('a', { class: 'd17-member' + (opts.lead ? ' lead' : ''), href: U.sessionHref(s), 'data-lane': s.lane_id },
        mark(p, s, opts.lead ? null : 'sm'),
        h('div', { class: 'd17-member-main' },
          h('div', { class: 'd17-member-top' },
            h('strong', { text: opts.lead ? 'Coordinator' : opts.role ? opts.role.name : s.handle }),
            h('span', { class: 'sub mono', text: opts.lead || opts.role ? s.handle : '' }),
            item && P ? P.itemChip(data.model, p.slug, item) : null),
          h('span', { class: 'd17-member-title', text: s.work_note || (s.title !== s.handle ? s.title : '') || '' }),
          h('span', { class: 'sub', text: [providerName(s.provider), s.tier || s.launch_model || '', s.machine_name ? 'on ' + s.machine_name : '', s.stream ? 'stream ' + s.stream : ''].filter(Boolean).join(' · ') })),
        h('div', { class: 'd17-member-side' },
          statePill(s),
          progress,
          ctxInfo ? h('span', { class: 'd17-ctx d17-ctx-' + ctxInfo.level, title: ctxInfo.tip, text: 'ctx ' + ctxInfo.pct + '%' }) : null,
          h('span', { class: 'sub', text: ago(s.last_activity_at, now) })));
    }

    function work(x) {
      var p = x.project, counts = x.counts;
      var href = '#/projects/' + encodeURIComponent(p.id) + '/work';
      var content = h('div', { class: 'd17-work' });
      if (counts) {
        var total = 0;
        WORK_ORDER.forEach(function (k) { total += counts[k[0]] || 0; });
        content.appendChild(workBar(counts, { big: true }));
        content.appendChild(h('div', { class: 'd17-legend' }, WORK_ORDER.filter(function (k) { return counts[k[0]]; }).map(function (k) {
          return h('a', { class: 'd17-legend-item', href: href }, h('span', { class: 'd17-wb-dot d17-wb-' + k[0] }), h('strong', { text: String(counts[k[0]]) }), ' ' + k[1]);
        })));
      } else {
        content.appendChild(h('p', { class: 'sub', text: p.tracker_kind === 'none' ? 'No tracker: connect one in Setup to see the work here.' : 'The tracker has not been read yet.' }));
      }
      var streams = (p.streams || []).length ? p.streams : STREAMS[p.slug];
      if (streams && streams.length) {
        var busy = {};
        x.sessions.forEach(function (s) { if (s.stream) busy[s.stream] = (busy[s.stream] || 0) + 1; });
        content.appendChild(h('div', { class: 'd17-streams' },
          h('div', { class: 'd17-crew-sep', text: 'Streams' }),
          streams.map(function (st, i) {
            var used = busy[st.slug] !== undefined ? busy[st.slug] : Math.min(st.cap || 0, i === 2 ? 0 : 1);
            var c = st.counts || {};
            return h('div', { class: 'd17-stream' },
              h('div', { class: 'd17-stream-main' }, h('strong', { text: st.name }), h('span', { class: 'sub', text: [st.scope, st.paths].filter(Boolean).join(' · ') })),
              h('span', { class: 'd17-stream-lead sub', text: st.lead === 'standing' ? 'own coordinator' : st.lead === 'on_demand' ? 'lead on demand' : 'project coordinator' }),
              workBar(c),
              h('span', { class: 'd17-stream-cap' }, meter(used, st.cap || p.max_workers, { label: used + ' of ' + (st.cap || p.max_workers) + ' workers' }), h('span', { class: 'sub', text: used + ' / ' + (st.cap || p.max_workers) })));
          }),
          (p.streams || []).length ? null : h('p', { class: 'd17-fixture-note', text: 'Streams invented by the prototype: the demo’s projects have none.' })));
      }
      return section('Work', counts ? plural(Object.keys(counts).reduce(function (a, k) { return a + (k === 'ready' ? 0 : counts[k] || 0); }, 0) + (counts.ready || 0), 'item') + ' · ' + trackerName(p) : trackerName(p), h('a', { class: 'd17-sub-link', href: href, text: 'Open Work ↗' }), content);
    }

    function capacity(x) {
      var p = x.project;
      var byMachine = {};
      x.sessions.forEach(function (s) { byMachine[s.machine_name] = (byMachine[s.machine_name] || 0) + 1; });
      var machines = (ctx.machines || []).filter(function (m) { return (p.allowed_machine_ids || []).indexOf(m.id) >= 0; });
      return section('Capacity', null, h('a', { class: 'd17-sub-link', href: '#/projects/' + encodeURIComponent(p.id) + '/settings?section=limits', text: 'Limits' }),
        h('div', { class: 'd17-cap' },
          h('div', { class: 'd17-bignum' }, h('strong', { text: String(x.workers.length) }), h('span', { text: ' of ' + p.max_workers + ' workers' })),
          meter(x.workers.length, p.max_workers, { big: true, label: 'Workers' }),
          h('dl', { class: 'd17-facts' },
            h('dt', { text: 'Launches' }), h('dd', { text: p.launches_per_hour ? p.launches_per_hour + ' an hour' : 'No hourly limit' }),
            h('dt', { text: 'Idle workers' }), h('dd', { text: p.stop_idle_workers_after_minutes ? 'Stopped after ' + p.stop_idle_workers_after_minutes + ' min' : 'Kept' }),
            h('dt', { text: 'Subscription' }), h('dd', { text: 'Up to ' + p.subscription_ceiling_pct + '% of a window' })),
          h('div', { class: 'd17-machines' }, machines.map(function (m) {
            var n = byMachine[m.name] || 0;
            var health = (m.health && m.health.level) || m.health_level || 'ok';
            return h('a', { class: 'd17-machine d17-health-' + health, href: '#/machines/' + encodeURIComponent(m.id), title: m.name + ' · ' + health }, h('span', { class: 'd17-machine-dot' }), m.name, n ? h('span', { class: 'd17-machine-n', text: String(n) }) : null);
          }))));
    }

    function spend(x) {
      var p = x.project, st = x.stats;
      var e = p.economy || {};
      var cap = e.daily_spend_cap_usd || BUDGET[p.slug] || 0;
      var today = costToday(st);
      var tiers = e.tiers || {};
      var coord = tiers.coordinator && tiers.coordinator[p.coordinator_provider || 'claude'];
      return section('Spend', 'API-equivalent, estimate', h('a', { class: 'd17-sub-link', href: '#/usage?project=' + encodeURIComponent(p.slug), text: 'Usage' }),
        h('div', { class: 'd17-spend' },
          h('div', { class: 'd17-row-between' }, h('div', { class: 'd17-bignum' }, h('strong', { text: money(costTotal(st)) }), h('span', { text: ' in 7 days' })), st ? spark(st.usage.cost, { big: true }) : null),
          h('div', { class: 'd17-spark-legend' }, h('span', null, h('i', { class: 'd17-spark-claude' }), 'Claude Code'), h('span', null, h('i', { class: 'd17-spark-codex' }), 'Codex')),
          cap ? h('div', { class: 'd17-guard' },
            h('div', { class: 'd17-row-between' }, h('span', { class: 'd17-label', text: 'Today' }), h('span', { class: 'sub', text: money(today) + ' of ' + money(cap) + ' cap' })),
            meter(today, cap, { tone: today > cap * 0.9 ? 'bad' : today > cap * 0.7 ? 'warn' : '', label: 'Today’s spend' }),
            e.daily_spend_cap_usd ? null : h('p', { class: 'd17-fixture-note', text: 'Daily cap invented by the prototype.' }))
            : h('p', { class: 'sub', text: 'No daily cap. The budget guard is off.' }),
          h('dl', { class: 'd17-facts' },
            h('dt', { text: 'Coordinator' }), h('dd', { text: coord && coord.model ? coord.model + (coord.effort ? ' · ' + coord.effort : '') : 'the provider’s default' }),
            h('dt', { text: 'Workers' }), h('dd', { text: (e.default_tier || 'standard') + ' tier' + (e.tier_choice === 'coordinator' ? ', the coordinator chooses' : '') }),
            h('dt', { text: 'Order' }), h('dd', { text: e.bugs_first ? 'Bugs first' : 'Tracker order' }))));
    }

    function policy(x) {
      var p = x.project;
      var merge = p.merge_policy === 'owner' ? 'You merge' : 'The coordinator, after review';
      var review = p.review_policy === 'reviewer_role' ? 'The Reviewer role' : p.review_policy === 'other_provider' ? 'The other provider' : p.review_policy || 'None';
      return section('Rules', null, h('a', { class: 'd17-sub-link', href: '#/projects/' + encodeURIComponent(p.id) + '/settings?section=autonomy', text: 'Edit' }),
        h('dl', { class: 'd17-facts' },
          h('dt', { text: 'Autonomy' }), h('dd', { text: AUTONOMY[p.autonomy] }),
          h('dt', { text: 'Merging' }), h('dd', { text: merge }),
          h('dt', { text: 'Reviews' }), h('dd', { text: review }),
          h('dt', { text: 'Tracker' }), h('dd', { text: trackerName(p) })));
    }

    function recent(x) {
      var list = events.slice(-6).reverse();
      return section('Recent', null, tabLink('activity', 'Activity'),
        list.length ? h('ol', { class: 'd17-timeline' }, list.map(function (e) {
          return h('li', null, h('span', { class: 'd17-tl-dot' }), h('span', { class: 'd17-tl-text', text: eventText(e) }), h('span', { class: 'sub', text: ago(e.occurred_at || e.recorded_at, data.now) }));
        })) : h('p', { class: 'sub', text: 'No event yet.' }));
    }

    function activity(x) {
      var p = x.project;
      if (!stats) stats = root.LabStats.projectPanel(p);
      stats.update({ project: p, sessions: x.sessions, approvals: [], ctx: ctx });
      var list = events.slice(-40).reverse();
      return h('div', { class: 'd17-activity' },
        stats.node,
        section('History', plural(events.length, 'event'), null, h('ol', { class: 'd17-timeline long' }, list.map(function (e) {
          return h('li', null, h('span', { class: 'd17-tl-dot' }), h('span', { class: 'd17-tl-text', text: eventText(e) }), h('span', { class: 'sub', text: U.clock(e.occurred_at || e.recorded_at) }));
        })), 'd17-history'));
    }

    // setup is every setting of the project in one grid of cards, each with its section's summary and Edit.
    function setup(x) {
      var p = x.project;
      var base = '#/projects/' + encodeURIComponent(p.id) + '/settings?section=';
      function card(id, title, lines, wide) {
        return h('a', { class: 'd17-setup-card' + (wide ? ' wide' : ''), href: base + id },
          h('header', null, h('strong', { text: title }), h('span', { class: 'd17-edit' }, icon('edit'), 'Edit')),
          h('dl', { class: 'd17-facts' }, lines.filter(Boolean).map(function (l) { return [h('dt', { text: l[0] }), h('dd', null, l[1])]; })));
      }
      var machines = ctx.machines || [];
      // Checkouts: each repository against each machine, as the console last checked it.
      var names = machines.filter(function (m) { return m.status !== 'revoked'; }).map(function (m) { return m.name; }).sort();
      var grid = h('table', { class: 'd17-checkouts' },
        h('thead', null, h('tr', null, h('th', { text: 'Repository' }), names.map(function (n) { return h('th', { text: n }); }))),
        h('tbody', null, (p.repositories || []).map(function (r) {
          var by = {};
          (r.machines || []).forEach(function (m) { by[m.machine] = m; });
          return h('tr', null, h('th', null, h('span', { class: 'mono', text: r.slug }), r.home ? h('span', { class: 'd17-tag', text: 'home' }) : null),
            names.map(function (n) {
              var m = by[n];
              var state = !m ? 'none' : m.state === 'missing' ? 'missing' : m.state === 'ok' || m.state === 'different_remote' ? 'ok' : m.state;
              return h('td', { title: m ? m.path + ' · ' + m.state.replace(/_/g, ' ') : 'not checked' }, h('span', { class: 'd17-co d17-co-' + state, text: state === 'ok' ? '✓' : state === 'missing' ? '—' : '·' }));
            }));
        })));
      var streams = (p.streams || []).length ? p.streams : STREAMS[p.slug] || [];
      return h('div', { class: 'd17-setup' },
        h('section', { class: 'd17-sec d17-setup-repos' },
          h('header', { class: 'd17-sec-head' }, h('h2', { text: 'Repositories and checkouts' }), h('span', { class: 'd17-sec-sub', text: plural((p.repositories || []).length, 'repository', 'repositories') + ' · ' + plural((p.folders || []).length, 'folder') }), h('span', { class: 'grow' }), h('a', { class: 'd17-sub-link', href: base + 'repositories', text: 'Edit' })),
          h('div', { class: 'd17-scroll-x' }, grid),
          h('div', { class: 'd17-folders' }, (p.folders || []).map(function (f) {
            return h('a', { class: 'd17-folder', href: base + 'folders' }, icon('files'), h('span', null, h('strong', { text: f.name }), h('span', { class: 'sub', text: f.access + ' · ' + plural((f.paths || []).length, 'machine') })));
          }))),
        h('div', { class: 'd17-setup-grid' },
          card('general', 'General', [['Name', p.name], ['Colour', h('span', { class: 'color-fact' }, UI.projectDot(p), UI.projectColor(p) || 'automatic')], ['Home', p.home_repository], ['Goal', p.coordinator_brief ? h('span', { class: 'd17-clamp', text: p.coordinator_brief }) : 'Not set']]),
          card('autonomy', 'Autonomy and merging', [['Autonomy', AUTONOMY[p.autonomy]], ['Merging', p.merge_policy === 'owner' ? 'You merge' : 'The coordinator, after review']]),
          card('limits', 'Limits and machines', [['Workers', 'At most ' + p.max_workers], ['Launches', p.launches_per_hour ? p.launches_per_hour + ' an hour' : 'No limit'], ['Machines', (p.allowed_machines || []).join(', ')], ['Ceiling', p.subscription_ceiling_pct + '%']]),
          card('coordinator', 'Coordinator', [['Provider', providerName(p.coordinator_provider) || 'Not set'], ['Machine', p.coordinator_machine || 'Any'], ['Resume', p.coordinator_restart_resume ? 'On restart' : 'Fresh start']]),
          card('economy', 'Models and tiers', [['Preset', (p.economy || {}).preset || 'Custom'], ['Default tier', (p.economy || {}).default_tier || 'standard'], ['Budget guard', (p.economy || {}).budget_guard ? 'On' : 'Off'], ['Escalation', (p.economy || {}).escalation || '—']]),
          card('workers', 'Workers', [['Claude', p.claude_permission_mode], ['Codex', p.codex_permission_mode], ['Own worktrees', p.trust_own_worktrees ? 'Trusted' : 'Asked']]),
          card('tracker', 'Tracker', [['Tracker', trackerName(p)], ['Machine', p.tracker_machine || 'The default']]),
          card('streams', 'Streams', [['Streams', streams.length ? streams.map(function (s) { return s.name; }).join(', ') : 'One stream'], ['Leads', p.leads_allowed ? 'Up to ' + p.max_leads : 'Not allowed']]),
          card('work', 'Work', [['Done kept', p.done_keep_days ? p.done_keep_days + ' days' : 'Always'], ['At most', p.done_max_items ? p.done_max_items + ' done items' : 'No limit']]),
          card('memory', 'Memory', [['Memory', p.memory_kind === 'engram' ? 'Engram · ' + p.memory_ref : 'None']]),
          card('notifications', 'Notifications', [['Alerts', root.LabNotifications ? root.LabNotifications.summary(p.id) : 'Global defaults']])));
    }

    return function () { gone = true; if (stopWatch) stopWatch(); if (stopTab) stopTab(); if (sessionsList) sessionsList.stop(); if (browse) browse.stop(); if (stats) stats.stop(); };
  }

  function trackerName(p) {
    var k = p.tracker_kind;
    return k === 'beads' ? 'Beads' : k === 'files' ? 'Task files' : k === 'github' ? 'GitHub' : k === 'gitlab' ? 'GitLab' : k === 'linear' ? 'Linear' : k === 'youtrack' ? 'YouTrack' : k === 'jira' ? 'Jira' : 'No tracker';
  }
  // eventText says an event in the owner's words.
  function eventText(e) {
    var d = e.data || {};
    var by = e.actor && e.actor.kind === 'owner' ? 'You' : e.actor && e.actor.kind === 'session' ? 'A session' : 'The console';
    var t = e.type || '';
    var words = {
      'project.created': by + ' created the project', 'project.updated': by + ' changed the settings', 'project.paused': by + ' paused the project', 'project.resumed': by + ' resumed the project',
      'role.created': by + ' added a role', 'role.updated': by + ' changed a role', 'folder.created': by + ' added a folder', 'repository.created': by + ' added a repository',
      'coordinator.adopted': by + ' chose a coordinator', 'coordinator.released': by + ' released the coordinator',
    };
    return (words[t] || t.replace(/[._]/g, ' ')) + (d.from && d.to ? ': ' + d.from + ' → ' + d.to : '');
  }

  function routes() {
    return [
      { re: /^projects$/, nav: 'projects', wide: true, view: function (el) { return listView(el); } },
      { re: /^projects\/([^/]+)$/, nav: 'projects', wide: true, title: 'Project', up: '#/projects', view: function (el, m, q) { return projectView(el, { id: m[1], query: q }); } },
    ];
  }

  root.LabDesign17 = { on: on, routes: routes };
})(window);
