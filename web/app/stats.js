// The Stats panels of a machine's page and a project's page (metrics.md, "Stats panels"; console-api.md, "Stats in the
// UI"). The first half is the logic that node tests: the scheduler that decides when the panel reads its range (lazily,
// throttled to once a minute, every 5 minutes, never while the tab is hidden), the tiles' texts, the constant series of
// the cap and the floor, and the 5-minute steps of the resource ring. The second half draws the panels with the usage
// page's parts (LabCharts.line, LabUsageData, the .stats tiles and .chart boxes of usage.css). Text from the data goes
// into the page as text, never as markup.
(function (root) {
  'use strict';

  var D = root.LabUsageData || (typeof require === 'function' ? require('../usage/data.js') : {});

  var RANGES = [['24h', '24 h'], ['7d', '7 d'], ['30d', '30 d']];
  var DEFAULT_RANGE = '7d';
  var RANGE_KEY = 'lab-ui-stats-range';
  var THROTTLE_MS = 60000;
  var REFRESH_MS = 5 * 60000;
  var ESTIMATE = 'API-equivalent (estimate)';
  var PROVIDER_NAME = { claude: 'Claude Code', codex: 'Codex' };
  // The events that change a panel's range numbers (metrics.md, "When the panels read").
  var MACHINE_TRIGGERS = ['session.launch_requested', 'session.launch_started', 'session.launch_failed', 'session.ended',
    'machine.reachable', 'machine.unreachable', 'machine.session_opened'];
  var PROJECT_TRIGGERS = ['session.launch_requested', 'session.launch_started', 'session.launch_failed', 'session.ended',
    'approval.', 'request.', 'schedule.fired'];
  var TELEMETRY_WARNINGS = ['otlp_unavailable', 'telemetry_content_enabled'];

  // createScheduler decides when a panel sends its range request. deps: send() sends it; now() is the clock;
  // setTimeout and clearTimeout; hidden() says whether the document is hidden. It sends nothing until the panel first
  // comes into view (shown()), then on a range change (at once), on a trigger (at most once a minute: a trigger within
  // 60 seconds of the last request waits, and several make one request), and every 5 minutes (tick()). While the
  // document is hidden it sends nothing; when it shows again (visible()) it sends one request if a trigger or the
  // refresh fell due meanwhile.
  function createScheduler(deps) {
    var seen = false, last = -Infinity, timer = null, due = false;
    function sendNow() {
      if (timer !== null) { deps.clearTimeout(timer); timer = null; }
      due = false;
      last = deps.now();
      deps.send();
    }
    // request sends now, or when the minute since the last request is over.
    function request() {
      if (!seen) return;
      if (deps.hidden()) { due = true; return; }
      var wait = last + THROTTLE_MS - deps.now();
      if (wait <= 0) { sendNow(); return; }
      if (timer !== null) return;
      timer = deps.setTimeout(function () {
        timer = null;
        if (deps.hidden()) { due = true; return; }
        sendNow();
      }, wait);
    }
    return {
      // shown is the first time the panel comes into view; later calls do nothing.
      shown: function () { if (seen) return; seen = true; if (deps.hidden()) { due = true; return; } sendNow(); },
      // rangeChanged sends at once: the owner asked.
      rangeChanged: function () { if (!seen) { seen = true; } if (deps.hidden()) { due = true; return; } sendNow(); },
      retry: function () { if (deps.hidden()) { due = true; return; } sendNow(); },
      trigger: request,
      tick: request,
      visible: function () { if (due && !deps.hidden()) { due = false; request(); } },
      stop: function () { if (timer !== null) deps.clearTimeout(timer); timer = null; },
      state: function () { return { seen: seen, last: last, waiting: timer !== null, due: due }; },
    };
  }

  // createPanelCore is a panel without its DOM: the scheduler, the live tiles the page's refresh sets, and the range
  // answer. deps are the scheduler's, with render(tiles), which draws the tiles, and rangeTiles(answer). setLive draws
  // the tiles again and never sends a request.
  function createPanelCore(deps) {
    var live = [], answer = null;
    var sched = createScheduler(deps);
    function tiles() { return live.concat(deps.rangeTiles(answer)); }
    return {
      sched: sched,
      tiles: tiles,
      setLive: function (next) { live = next; deps.render(tiles()); },
      setAnswer: function (a) { answer = a; deps.render(tiles()); },
      answer: function () { return answer; },
    };
  }

  // savedRange is the range kept in localStorage, shared by both pages.
  function savedRange(storage) {
    try {
      var v = storage && storage.getItem(RANGE_KEY);
      return RANGES.some(function (r) { return r[0] === v; }) ? v : DEFAULT_RANGE;
    } catch (e) { return DEFAULT_RANGE; }
  }

  function plural(n, one, many) { return n + ' ' + (n === 1 ? one : (many || one + 's')); }

  // statesLine is the live sessions' states: "2 working · 1 waiting".
  function statesLine(sessions) {
    var order = ['working', 'waiting_for_input', 'idle', 'starting', 'pending'];
    var counts = {};
    sessions.forEach(function (s) { counts[s.state] = (counts[s.state] || 0) + 1; });
    var keys = Object.keys(counts).sort(function (a, b) {
      var ia = order.indexOf(a), ib = order.indexOf(b);
      return (ia < 0 ? 99 : ia) - (ib < 0 ? 99 : ib) || (a < b ? -1 : 1);
    });
    return keys.map(function (k) { return counts[k] + ' ' + (k === 'waiting_for_input' ? 'waiting' : k.replace(/_/g, ' ')); }).join(' · ');
  }

  // workers are the live managed workers: the count the limits apply (pending launches count).
  function workers(sessions) {
    return sessions.filter(function (s) { return s.kind === 'managed' && s.role === 'worker' && s.state !== 'ended'; });
  }

  // workersTile is the Workers tile of a machine: "2 of 3", "takes no workers" under it when it takes none.
  function machineWorkersTile(sessions, m) {
    var n = workers(sessions).length;
    return { label: 'Workers', value: n + ' of ' + (m.effective_worker_cap === undefined ? '?' : m.effective_worker_cap), sub: m.allow_workers === false ? 'takes no workers' : '' };
  }

  // loadTile is the machine's load now: load_1 against the cores, load_5 and load_15 under it.
  function loadTile(report) {
    var mc = report && report.machine;
    if (!mc || mc.load_1 === undefined) return { label: 'Load', value: '—', sub: 'no report' };
    return { label: 'Load', value: trimNum(mc.load_1) + ' of ' + plural(mc.cores, 'core'), sub: trimNum(mc.load_5) + ' · ' + trimNum(mc.load_15), marked: mc.cores > 0 && mc.load_1 > mc.cores };
  }

  function trimNum(v) { return v === null || v === undefined ? '' : (Math.round(v * 10) / 10).toString(); }

  // memoryTile is the memory available now, marked when the pressure is warn or critical or the memory is under the floor.
  function memoryTile(report, floor) {
    var mc = report && report.machine;
    if (!mc || !mc.memory_total_bytes) return { label: 'Memory available', value: '—', sub: 'no report' };
    var pressure = mc.memory_pressure || 'unknown';
    var low = floor > 0 && mc.memory_available_bytes < floor;
    return {
      label: 'Memory available', value: D.formatValue(mc.memory_available_bytes, 'bytes') + ' of ' + D.formatValue(mc.memory_total_bytes, 'bytes'),
      sub: 'pressure ' + pressure + (low ? ' · under the floor' : ''), marked: pressure === 'warn' || pressure === 'critical' || low,
    };
  }

  // reachableTile is the share of the range the machine was reachable, with since when it is connected or not.
  function reachableTile(r, m) {
    if (!r) return { label: 'Reachable', value: '…' };
    var sub = '';
    if (r.reachable === false && r.spans.length && r.spans[0].to === null) sub = 'unreachable since ' + timeText(r.spans[0].from);
    else if (r.connected_since) sub = 'connected since ' + timeText(r.connected_since);
    else if (m && !m.last_beat_at) sub = 'no heartbeat yet';
    return { label: 'Reachable', value: pctText(r.reachable_pct), sub: sub, marked: r.reachable === false };
  }

  function pctText(p) { return (Math.round(p * 10) / 10) + '%'; }

  // launchesHourTile is the project's worker launches in the last hour against launches_per_hour (0: no limit).
  function launchesHourTile(l) {
    if (!l || l.last_hour_worker_launches === undefined) return { label: 'Launches in the last hour', value: '…' };
    var n = l.last_hour_worker_launches, limit = l.launches_per_hour;
    return { label: 'Launches in the last hour', value: limit > 0 ? n + ' of ' + limit : n + ', no limit', marked: limit > 0 && n >= limit };
  }

  function costText(v) { return v === null || v === undefined ? 'n/a' : D.formatValue(v, 'usd'); }

  // rangeTiles are the tiles of a range answer, after the live ones. live.pending is the project's pending approvals,
  // which the page reads itself.
  function rangeTiles(kind, a, live) {
    live = live || {};
    if (!a) {
      var labels = kind === 'machine' ? ['Tokens', ESTIMATE, 'Launches', 'Reachable'] : ['Tokens', ESTIMATE, 'Launches in the range', 'Approvals', 'Owner requests'];
      return labels.map(function (l) { return { label: l, value: '…' }; });
    }
    var u = a.usage, l = a.launches;
    var subs = kind === 'machine'
      ? (u.by_provider || []).map(function (p) { return p.label + ' ' + D.formatNumber(p.total_tokens); }).join(' · ')
      : plural((u.by_machine || []).reduce(function (s, r) { return s.indexOf(r.machine) < 0 ? s.concat([r.machine]) : s; }, []).length, 'machine');
    var tiles = [
      { label: 'Tokens', value: D.formatNumber(u.totals.total_tokens) || '0', sub: subs },
      { label: ESTIMATE, value: costText(u.totals.cost_usd), sub: 'not billing', title: u.totals.cost_usd === null ? 'No model of these rows has a price.' : u.estimator },
      { label: kind === 'machine' ? 'Launches' : 'Launches in the range', value: String(l.total), sub: l.failed ? l.failed + ' failed' : '', marked: l.failed > 0 },
    ];
    if (kind === 'machine') tiles.push(reachableTile(a.reachability));
    else {
      tiles.push({ label: 'Approvals', value: String(a.approvals.total), sub: [live.pending ? live.pending + ' pending' : '', medianText(a.approvals.decide_ms_median, 'to a decision')].filter(Boolean).join(' · ') });
      tiles.push({ label: 'Owner requests', value: String(a.requests.total), sub: [a.requests.escalated ? a.requests.escalated + ' escalated' : '', medianText(a.requests.answer_ms_median, 'to an answer')].filter(Boolean).join(' · ') });
    }
    return tiles;
  }

  function medianText(ms, what) { return ms === null || ms === undefined ? '' : 'median ' + D.formatDuration(ms) + ' ' + what; }

  // constantSeries is a flat line at v over xs: the cores on the load chart, the floor on the memory chart.
  function constantSeries(xs, v) { return xs.map(function () { return v === undefined ? null : v; }); }

  // ringColumns turns the resources answer into aligned arrays on a grid of its steps: a time with no sample is a gap.
  function ringColumns(res, columns) {
    var series = columns.map(function (c) {
      return { key: c, label: c, points: (res.t || []).map(function (t, i) { return [t, res[c][i]]; }) };
    });
    return D.align({ step_ms: res.step_ms, series: series, breaks: [] });
  }

  // resourcesNote says since when the ring holds samples, when the console started less than a day ago, or that it
  // holds none.
  function resourcesNote(res) {
    if (!res.t || !res.t.length) return 'No report since the console started at ' + timeText(res.console_started_at) + '.';
    if (res.computed_at - res.console_started_at < res.kept_ms) return 'Since the console started at ' + timeText(res.console_started_at) + '.';
    return '';
  }

  // usageEmpty is the text of a panel with no usage in the range.
  function usageEmpty(kind, name, warnings) {
    if (kind === 'project') return ['No usage labelled ' + name + ' in this range. Sessions count when their directory resolves to this project.'];
    var out = ['No usage on ' + name + ' in this range.'];
    var w = (warnings || []).filter(function (x) { return TELEMETRY_WARNINGS.indexOf(x) >= 0; });
    if (w.length) out.push('Telemetry does not reach atcd on this machine (' + w.join(', ') + ').');
    return out;
  }

  function approvalsEmpty(project) {
    var out = ['No approval in this range.'];
    if (project && project.autonomy !== 'supervised') out.push('Coordinators ask for approval only at supervised autonomy.');
    return out;
  }

  function timeText(ms) {
    if (ms === null || ms === undefined) return '';
    var d = new Date(ms);
    var today = new Date();
    var time = d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
    if (d.toDateString() === today.toDateString()) return time;
    return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' }) + ' ' + time;
  }

  function usageHref(kind, name) { return '#/usage?' + kind + '=' + encodeURIComponent(name); }

  var X = {
    RANGES: RANGES, RANGE_KEY: RANGE_KEY, THROTTLE_MS: THROTTLE_MS, REFRESH_MS: REFRESH_MS, MACHINE_TRIGGERS: MACHINE_TRIGGERS, PROJECT_TRIGGERS: PROJECT_TRIGGERS,
    createScheduler: createScheduler, createPanelCore: createPanelCore, savedRange: savedRange, statesLine: statesLine, workers: workers, machineWorkersTile: machineWorkersTile,
    loadTile: loadTile, memoryTile: memoryTile, reachableTile: reachableTile, launchesHourTile: launchesHourTile, rangeTiles: rangeTiles,
    constantSeries: constantSeries, ringColumns: ringColumns, resourcesNote: resourcesNote, usageEmpty: usageEmpty, approvalsEmpty: approvalsEmpty,
    usageHref: usageHref,
  };

  if (typeof module !== 'undefined' && module.exports) { module.exports = X; return; }

  // ----- the panels -----

  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, Live = root.LabLive, C = root.LabCharts;
  var h = U.h;

  function brandColor(provider) {
    return provider ? getComputedStyle(document.documentElement).getPropertyValue('--' + provider).trim() : '';
  }

  function tileNode(t) {
    var label = h('div', { class: 'stat-label' });
    var value = h('div', { class: 'stat-value' });
    var sub = h('div', { class: 'stat-sub' });
    var node = h('div', { class: 'stat' }, label, value, sub);
    function set(next) {
      U.setText(label, next.label);
      setValue(value, next.value === undefined ? '…' : String(next.value));
      U.setText(sub, next.sub || '');
      node.classList.toggle('marked', !!next.marked);
      if (next.title) node.title = next.title; else node.removeAttribute('title');
    }
    set(t);
    return { node: node, set: set };
  }

  // setValue writes a tile's value, with an " of <total>" tail in a smaller type so "42.0 GiB of 64.0 GiB" fits one
  // line; the text stays the same. It writes only when the text changed, so a refresh does not touch the DOM.
  function setValue(node, text) {
    if (node.textContent === text) return;
    U.clear(node);
    var at = text.indexOf(' of ');
    if (at < 0) { node.textContent = text; return; }
    node.appendChild(h('span', { class: 'stat-main', text: text.slice(0, at) }));
    node.appendChild(h('span', { class: 'stat-of', text: text.slice(at) }));
  }

  // tiles keeps a row of tiles by position and updates them in place.
  function tileRow(host) {
    var nodes = [];
    return function (list) {
      list.forEach(function (t, i) {
        if (!nodes[i]) { nodes[i] = tileNode(t); host.appendChild(nodes[i].node); }
        nodes[i].set(t);
      });
      while (nodes.length > list.length) host.removeChild(nodes.pop().node);
    };
  }

  function block(title, content, cls) {
    return h('section', { class: 'stats-block' + (cls ? ' ' + cls : '') }, h('h3', { text: title }), content);
  }

  function notes(lines) { return h('div', null, lines.map(function (l) { return h('p', { class: 'note', text: l }); })); }

  // chart draws a series list of an answer into a .chart box.
  function chart(title, unit, step, series, opts) {
    opts = opts || {};
    var box = h('div', { class: 'chart' });
    var aligned = D.align({ step_ms: step, series: series, breaks: opts.breaks || [], exact: step >= 86400000 });
    var c = C.line(box, {
      title: title, xs: aligned.xs, ys: aligned.ys.concat(opts.extraYs || []), labels: aligned.labels.concat(opts.extraLabels || []),
      colors: opts.byProvider ? aligned.keys.map(function (k) { return brandColor(D.providerOf(k)); }) : null,
      format: function (v) { return D.formatValue(v, unit); }, height: 200,
    });
    return { node: box, chart: c };
  }

  // collapsible shows the first 5 rows of a table on a phone, with "Show all".
  function collapsible(table, rows) {
    if (rows <= 5) return table;
    var wrap = h('div', { class: 'stats-collapsed' }, table);
    wrap.appendChild(h('button', { class: 'btn small stats-show-all', type: 'button', text: 'Show all ' + rows, onclick: function () { wrap.classList.remove('stats-collapsed'); } }));
    return wrap;
  }

  function countTable(label, map, empty) {
    var rows = Object.keys(map || {}).map(function (k) { return { key: k, count: map[k] }; }).sort(function (a, b) { return b.count - a.count; });
    return UI.table([
      { label: label, cls: 'main', cell: function (r) { return r.key.replace(/_/g, ' '); } },
      { label: 'Count', cell: function (r) { return String(r.count); } },
    ], rows, { empty: empty });
  }

  function failuresTable(l, scopeWord) {
    if (!l.total && !l.failures_by_code.length) return h('p', { class: 'note empty', text: 'No launch ' + scopeWord + ' in this range.' });
    return UI.table([
      { label: 'Code', cls: 'main', cell: function (r) { return r.code; } },
      { label: 'Count', cell: function (r) { return String(r.count); } },
    ], l.failures_by_code, { empty: 'No launch failed in this range.' });
  }

  function recentTable(a, ctx, showProject) {
    var rows = a.sessions.recent;
    var table = UI.table([
      { label: 'Session', cls: 'main', cell: function (s) { return UI.link(U.sessionHref(s), s.handle || U.shortId(s.lane_id)); } },
      showProject ? { label: 'Project', cell: function (s) { return root.LabSessions.projectChip(ctx, s.project_id); } } : null,
      { label: 'Provider', cell: function (s) { return UI.providerBadge(s.provider, PROVIDER_NAME[s.provider]); } },
      { label: 'Role', cell: function (s) { return s.role; } },
      { label: 'Ended', cell: function (s) { return timeText(s.ended_at); } },
      { label: 'Reason', cell: function (s) { return (s.end_reason || '').replace(/_/g, ' '); } },
      { label: 'Ran', cell: function (s) { return s.ended_at ? D.formatDuration(Math.max(0, s.ended_at - s.started_at)) : ''; } },
    ].filter(Boolean), rows, { empty: 'No session ended in this range.' });
    return collapsible(table, rows.length);
  }

  // panelShell builds what both panels share: the head with the range buttons, "as of" and the Usage link, the tiles,
  // the range part and its error box, and the scheduler with its observers. read(range) answers the range part's data;
  // draw(answer) fills the range part.
  function panelShell(opts) {
    var range = savedRange(root.localStorage);
    var asOf = h('span', { class: 'stats-asof note' });
    var buttons = RANGES.map(function (r) {
      return h('button', { class: 'tab', type: 'button', text: r[1], 'aria-pressed': r[0] === range ? 'true' : 'false', 'data-range': r[0], onclick: function () { pick(r[0]); } });
    });
    var ranges = h('div', { class: 'stats-ranges', role: 'group', 'aria-label': 'Range' }, buttons);
    var usageLink = UI.link(opts.usageHref, 'Open in Usage', 'stats-usage-link');
    var tilesHost = h('div', { class: 'stats' });
    var setTiles = tileRow(tilesHost);
    var part = h('div', { class: 'stats-part' }, h('p', { class: 'note stats-loading', text: 'Loading the range…' }));
    var node = h('section', { class: 'panel stats-panel', 'aria-label': 'Stats' },
      h('div', { class: 'panel-head stats-head' }, h('h2', { text: 'Stats' }), ranges, asOf, usageLink), tilesHost, part);
    var generation = 0, charts = [];

    function pick(next) {
      if (next === range) return;
      range = next;
      try { root.localStorage.setItem(RANGE_KEY, range); } catch (e) { /* private mode */ }
      buttons.forEach(function (b) { b.setAttribute('aria-pressed', b.getAttribute('data-range') === range ? 'true' : 'false'); });
      core.setAnswer(null);
      core.sched.rangeChanged();
    }

    function send() {
      var mine = ++generation;
      opts.read(range).then(function (a) {
        if (mine !== generation) return;
        U.setText(asOf, 'as of ' + timeText(a.answer.computed_at));
        core.setAnswer(a.answer);
        charts.forEach(function (c) { if (c && c.destroy) c.destroy(); });
        charts = [];
        U.clear(part);
        opts.draw(part, a, charts);
      }, function (e) {
        if (mine !== generation) return;
        U.clear(part);
        part.appendChild(h('div', { class: 'stats-error' }, UI.errorBox(e),
          h('button', { class: 'btn small', type: 'button', text: 'Try again', onclick: function () { core.sched.retry(); } })));
      });
    }

    var core = createPanelCore({
      send: send, now: function () { return Date.now(); },
      setTimeout: function (fn, ms) { return root.setTimeout(fn, ms); }, clearTimeout: function (t) { root.clearTimeout(t); },
      hidden: function () { return document.visibilityState === 'hidden'; },
      render: setTiles, rangeTiles: opts.rangeTiles,
    });
    var sched = core.sched;
    var observer = null;
    if (root.IntersectionObserver) {
      observer = new root.IntersectionObserver(function (entries) {
        if (entries.some(function (e) { return e.isIntersecting; })) { sched.shown(); observer.disconnect(); observer = null; }
      });
      observer.observe(node);
    } else {
      sched.shown();
    }
    function onVisibility() { sched.visible(); }
    document.addEventListener('visibilitychange', onVisibility);
    var refresh = root.setInterval(function () { sched.tick(); }, REFRESH_MS);
    var stopLive = Live.watch({ types: opts.triggers, match: opts.match, delay: 50 }, function () { sched.trigger(); });

    core.setLive([]);
    return {
      node: node,
      // setLive changes the live tiles in place; it never reads the range or redraws a chart.
      setLive: core.setLive,
      answer: core.answer,
      stop: function () {
        sched.stop();
        if (observer) observer.disconnect();
        document.removeEventListener('visibilitychange', onVisibility);
        root.clearInterval(refresh);
        stopLive();
        charts.forEach(function (c) { if (c && c.destroy) c.destroy(); });
      },
    };
  }

  // machinePanel is the machine page's panel. update({machine, sessions}) is the page's own refresh.
  function machinePanel(machine) {
    var m = machine, sessions = [], floor = 0, ctx = null;
    var shell = panelShell({
      usageHref: usageHref('machine', machine.name),
      triggers: MACHINE_TRIGGERS,
      match: function (ev) { return !ev.subject || ev.subject.kind !== 'machine' || ev.subject.id === machine.id; },
      rangeTiles: function (a) { return rangeTiles('machine', a); },
      read: function (range) {
        return Promise.all([
          API.machineStats(machine.id, range),
          m.revoked_at ? Promise.resolve(null) : API.machineResources(machine.id).catch(function () { return null; }),
          ctx ? Promise.resolve(ctx) : root.LabSessions.context().then(function (c) { ctx = c; return c; }, function () { return { projectsById: {} }; }),
        ]).then(function (r) {
          if (r[1]) { floor = r[1].memory_floor_bytes; liveTiles(); }
          return { answer: r[0], resources: r[1] };
        });
      },
      draw: function (part, data, charts) {
        var a = data.answer, res = data.resources;
        var grid = h('div', { class: 'stats-grid' });
        part.appendChild(grid);
        if (!a.usage.totals.total_tokens) {
          grid.appendChild(block('Tokens by provider', notes(usageEmpty('machine', m.name, m.warnings))));
        } else {
          var tok = chart('Tokens by provider', 'tokens', a.step_ms, a.usage.tokens, { byProvider: true, breaks: a.usage.breaks });
          var cost = chart(ESTIMATE + ' by provider', 'usd', a.step_ms, a.usage.cost, { byProvider: true, breaks: a.usage.breaks });
          cost.node.title = a.usage.estimator;
          charts.push(tok.chart, cost.chart);
          grid.appendChild(tok.node);
          grid.appendChild(cost.node);
        }
        if (res) {
          var note = resourcesNote(res);
          var cols = ringColumns(res, ['load_1', 'load_1_max', 'memory_available_min_bytes', 'sessions_running_max', 'cores']);
          var resGrid = h('div', { class: 'stats-grid stats-grid-3' });
          var section = h('section', { class: 'stats-resources' },
            h('div', { class: 'stats-section-head' }, h('h3', { class: 'stats-subtitle', text: 'Last 24 hours, from heartbeats' }),
              note ? h('span', { class: 'note', text: note }) : null), resGrid);
          if (res.t.length) {
            var load = h('div', { class: 'chart' });
            charts.push(C.line(load, { title: 'Load', xs: cols.xs, ys: [cols.ys[0], cols.ys[1], cols.ys[4]], labels: ['load_1', 'highest of the step', 'cores'],
              format: function (v) { return D.formatNumber(v); }, height: 180 }));
            var mem = h('div', { class: 'chart' });
            charts.push(C.line(mem, { title: 'Memory available', xs: cols.xs, ys: [cols.ys[2], constantSeries(cols.xs, res.memory_floor_bytes)], labels: ['lowest of the step', 'memory floor'],
              format: function (v) { return D.formatValue(v, 'bytes'); }, height: 180 }));
            var run = h('div', { class: 'chart' });
            charts.push(C.line(run, { title: 'Sessions running', xs: cols.xs, ys: [cols.ys[3]], labels: ['most of the step'],
              format: function (v) { return D.formatNumber(v); }, height: 180 }));
            resGrid.appendChild(load); resGrid.appendChild(mem); resGrid.appendChild(run);
          }
          part.appendChild(section);
        }
        var tables = h('div', { class: 'stats-grid stats-grid-3' });
        part.appendChild(tables);
        tables.appendChild(block('Launch failures', failuresTable(a.launches, 'on this machine')));
        tables.appendChild(block('Ended sessions by reason', countTable('Reason', a.sessions.by_end_reason, 'No session ended in this range.')));
        var r = a.reachability;
        tables.appendChild(block('Unreachable spans', r.spans.length ? UI.table([
          { label: 'From', cls: 'main', cell: function (s) { return timeText(s.from); } },
          { label: 'To', cell: function (s) { return s.to === null ? 'still' : timeText(s.to); } },
          { label: 'For', cell: function (s) { return D.formatDuration((s.to === null ? a.to : s.to) - s.from); } },
        ], r.spans) : h('p', { class: 'note empty', text: m.last_beat_at ? 'Reachable the whole range.' : 'No heartbeat yet.' })));
        part.appendChild(block('Recent sessions', recentTable(a, ctx || { projectsById: {} }, true), 'full'));
      },
    });
    function liveTiles() {
      shell.setLive([
        { label: 'Live sessions', value: String(sessions.length), sub: statesLine(sessions) },
        machineWorkersTile(sessions, m), loadTile(m.report), memoryTile(m.report, floor),
      ]);
    }
    liveTiles();
    return {
      node: shell.node,
      update: function (data) { m = data.machine || m; sessions = data.sessions || sessions; liveTiles(); },
      stop: shell.stop,
    };
  }

  // projectPanel is the project page's panel. update({project, sessions, approvals, ctx}) is the page's own refresh.
  function projectPanel(project) {
    var p = project, sessions = [], approvals = [], ctx = { machines: [], projectsById: {} };
    var shell = panelShell({
      usageHref: usageHref('project', project.slug),
      triggers: PROJECT_TRIGGERS,
      match: function (ev) { return !ev.subject || ev.subject.kind !== 'project' || ev.subject.id === project.id; },
      rangeTiles: function (a) { return [launchesHourTile(a && a.launches)].concat(rangeTiles('project', a, { pending: approvals.length })); },
      read: function (range) {
        return API.projectStats(project.id, range).then(function (a) { return { answer: a }; });
      },
      draw: function (part, data, charts) {
        var a = data.answer;
        var grid = h('div', { class: 'stats-grid' });
        part.appendChild(grid);
        if (!a.usage.totals.total_tokens) {
          grid.appendChild(block('Tokens by machine', notes(usageEmpty('project', p.slug))));
        } else {
          var tok = chart('Tokens by machine', 'tokens', a.step_ms, a.usage.tokens);
          var cost = chart(ESTIMATE + ' by provider', 'usd', a.step_ms, a.usage.cost, { byProvider: true });
          cost.node.title = a.usage.estimator;
          charts.push(tok.chart, cost.chart);
          grid.appendChild(tok.node);
          grid.appendChild(cost.node);
        }
        var tables = h('div', { class: 'stats-grid' });
        part.appendChild(tables);
        tables.appendChild(block('Usage by machine', UI.table([
          { label: 'Machine', cls: 'main', cell: function (r) { return UI.link('#/machines/' + encodeURIComponent(r.machine_id), r.machine); } },
          { label: 'Provider', cell: function (r) { return UI.providerBadge(r.provider, PROVIDER_NAME[r.provider]); } },
          { label: 'Tokens', cell: function (r) { return D.formatNumber(r.total_tokens); } },
          { label: 'Input', cell: function (r) { return D.formatNumber(r.input_tokens); } },
          { label: 'Output', cell: function (r) { return D.formatNumber(r.output_tokens); } },
          { label: 'Cache read', cell: function (r) { return D.formatNumber(r.cache_read_tokens); } },
          { label: 'Cache creation', cell: function (r) { return D.formatNumber(r.cache_creation_tokens); } },
          { label: ESTIMATE, cell: function (r) { return costText(r.cost_usd); } },
        ], a.usage.by_machine || [], { empty: usageEmpty('project', p.slug)[0] }), 'wide'));
        tables.appendChild(block('Launch failures', failuresTable(a.launches, 'in this project')));
        tables.appendChild(block('Ended sessions by reason', countTable('Reason', a.sessions.by_end_reason, 'No session ended in this range.')));
        tables.appendChild(block('Recent sessions', recentTable(a, ctx, false), 'wide'));
        tables.appendChild(block('Approvals by state', a.approvals.total ? countTable('State', a.approvals.by_state) : notes(approvalsEmpty(p))));
        tables.appendChild(block('Owner requests by state', a.requests.total ? countTable('State', a.requests.by_state) : notes(['No owner request in this range.'])));
        var list = a.schedules.schedules;
        tables.appendChild(block('Schedules', list.length ? collapsible(UI.table([
          { label: 'Schedule', cls: 'main', cell: function (s) { return h('span', null, UI.link('#/schedules/' + encodeURIComponent(s.name), s.name), s.paused ? ' ' : null, s.paused ? UI.badge('paused', 'muted') : null); } },
          { label: 'Action', cell: function (s) { return s.kind; } },
          { label: 'Done', cell: function (s) { return String(s.runs.done); } },
          { label: 'Skipped', cell: function (s) {
            var reasons = Object.keys(s.skipped_by_reason).map(function (k) { return k.replace(/_/g, ' ') + ' ' + s.skipped_by_reason[k]; }).join(', ');
            return h('span', { text: String(s.runs.skipped), title: reasons || null });
          } },
          { label: 'Failed', cell: function (s) { return String(s.runs.failed); } },
          { label: 'Last run', cell: function (s) { return s.last_run_at ? timeText(s.last_run_at) + (s.last_outcome ? ' · ' + s.last_outcome : '') : (s.runs.done + s.runs.skipped + s.runs.failed ? '' : 'No run in this range.'); } },
          { label: 'Next run', cell: function (s) { return s.next_run_at ? timeText(s.next_run_at) : ''; } },
        ], list), list.length) : notes(['No schedule acts on this project.']), 'wide'));
      },
    });
    function liveTiles() {
      var w = workers(sessions);
      var names = w.map(function (s) { return s.machine_name || ((ctx.machines || []).filter(function (m) { return m.id === s.machine_id; })[0] || {}).name || ''; })
        .filter(function (n, i, all) { return n && all.indexOf(n) === i; });
      shell.setLive([
        { label: 'Live sessions', value: String(sessions.length), sub: statesLine(sessions) },
        { label: 'Workers', value: w.length + ' of ' + p.max_workers, sub: names.join(', ') },
      ]);
    }
    liveTiles();
    return {
      node: shell.node,
      update: function (data) {
        p = data.project || p; sessions = data.sessions || sessions; approvals = data.approvals || approvals; ctx = data.ctx || ctx;
        liveTiles();
      },
      stop: shell.stop,
    };
  }

  root.LabStats = { machinePanel: machinePanel, projectPanel: projectPanel, logic: X };
})(typeof window !== 'undefined' ? window : globalThis);
