// The Health panel of a machine's page and the health cells of the Machines list (metrics.md, "Machine health";
// console-api.md, "Health in the UI"). The first half is the logic that node tests: the badge of a state, the tiles'
// texts and marks, the list's key numbers and which charts the ring answer draws. The second half draws with the
// stats panels' parts (LabStats.logic's scheduler and ring helpers, LabCharts.line, LabUsageData, the .stats tiles and
// .chart boxes). Text from the data goes into the page as text, never as markup.
(function (root) {
  'use strict';

  var D = root.LabUsageData || (typeof require === 'function' ? require('../usage/data.js') : {});
  var SL = (root.LabStats && root.LabStats.logic) || (typeof require === 'function' ? require('./stats.js') : {});
  var REFRESH_MS = 5 * 60000;
  var NO_STATE = { state: 'unknown', reasons: [], readings: {} };
  var RANK = { warning: 1, critical: 2 };
  var DARWIN_SWAP = 'macOS grows swap as it needs it; health does not count it.';

  function present(v) { return v !== null && v !== undefined; }
  function bytes(v) { return D.formatValue(v, 'bytes'); }
  function healthOf(machine) { return (machine && machine.health) || NO_STATE; }
  function reportOf(machine) { return (machine && machine.report) || null; }

  // stateBadge is the badge of a health state: its text and its badge kind.
  function stateBadge(state) {
    switch (state) {
      case 'ok': return { text: 'healthy', kind: 'ok' };
      case 'warning': return { text: 'warning', kind: 'warn' };
      case 'critical': return { text: 'critical', kind: 'bad' };
      default: return { text: 'unknown', kind: 'muted' };
    }
  }

  // markOf is the worst state ('critical', 'warning' or '') among the reasons of a metric. For disk, a path limits it to
  // the reasons of that volume; without one, any disk reason counts.
  function markOf(reasons, metric, path) {
    var worst = '';
    (reasons || []).forEach(function (r) {
      if (r.metric !== metric || !RANK[r.state]) return;
      if (metric === 'disk' && present(path) && r.path !== path) return;
      if (RANK[r.state] > (RANK[worst] || 0)) worst = r.state;
    });
    return worst;
  }

  // uptimeText writes an uptime in milliseconds: "12 d 4 h", "5 h 3 min", "12 min"; nothing when it is absent.
  function uptimeText(ms) {
    if (!present(ms)) return '';
    var min = Math.floor(ms / 60000);
    var days = Math.floor(min / 1440), hours = Math.floor((min % 1440) / 60);
    if (days >= 1) return days + ' d ' + hours + ' h';
    if (min >= 60) return hours + ' h ' + (min % 60) + ' min';
    return min + ' min';
  }

  function trimOne(v) { return (Math.round(v * 10) / 10).toString(); }
  function firstDecimal(v) { return v.toFixed(1); }

  // tiles are the Health panel's tiles in their order: {key, label, value, sub, mark, title, muted}.
  function tiles(machine) {
    var report = reportOf(machine), mc = report && report.machine;
    var health = healthOf(machine);
    var muted = health.state === 'unknown';
    function tile(key, label, metric, value, sub, extra, path) {
      var t = { key: key, label: label, value: value, sub: sub, mark: markOf(health.reasons, metric, path), muted: muted };
      if (extra) t.title = extra;
      return t;
    }
    if (!mc) {
      var none = function (key, label, metric) { return tile(key, label, metric, '—', 'no report'); };
      return [none('cpu', 'CPU', 'cpu'), none('load', 'Load', 'load'), none('memory', 'Memory', 'memory'), none('swap', 'Swap', 'swap'),
        none('pressure', 'Pressure', 'pressure'), none('disk', 'Disk', 'disk'), none('uptime', 'Uptime', 'uptime'),
        none('sessions', 'Agent sessions', 'sessions')];
    }
    var absent = function (key, label, metric, extra) { return tile(key, label, metric, '—', 'not reported', extra); };
    var out = [];

    out.push(present(mc.cpu_used_pct)
      ? tile('cpu', 'CPU', 'cpu', Math.round(mc.cpu_used_pct) + '%', mc.cores > 0 ? mc.cores + ' cores' : '')
      : absent('cpu', 'CPU', 'cpu'));

    out.push(mc.cores > 0 && present(mc.load_5)
      ? tile('load', 'Load', 'load', (mc.load_5 / mc.cores).toFixed(2) + ' per core',
        'load ' + [mc.load_1, mc.load_5, mc.load_15].filter(present).map(trimOne).join(' · '))
      : absent('load', 'Load', 'load'));

    out.push(mc.memory_total_bytes > 0 && present(mc.memory_available_bytes)
      ? tile('memory', 'Memory', 'memory', Math.round(100 * (mc.memory_total_bytes - mc.memory_available_bytes) / mc.memory_total_bytes) + '% used',
        bytes(mc.memory_available_bytes) + ' available of ' + bytes(mc.memory_total_bytes))
      : absent('memory', 'Memory', 'memory'));

    var swapTitle = machine.os === 'darwin' ? DARWIN_SWAP : '';
    if (!present(mc.swap_total_bytes)) out.push(absent('swap', 'Swap', 'swap', swapTitle));
    else if (!(mc.swap_total_bytes > 0)) out.push(tile('swap', 'Swap', 'swap', 'none', 'no swap', swapTitle));
    else if (!present(mc.swap_used_bytes)) out.push(absent('swap', 'Swap', 'swap', swapTitle));
    else out.push(tile('swap', 'Swap', 'swap', Math.round(100 * mc.swap_used_bytes / mc.swap_total_bytes) + '% used',
      bytes(mc.swap_used_bytes) + ' of ' + bytes(mc.swap_total_bytes), swapTitle));

    var stalls = [['memory', mc.memory_pressure_some_avg60], ['cpu', mc.cpu_pressure_some_avg60], ['io', mc.io_pressure_some_avg60]]
      .filter(function (s) { return present(s[1]); });
    if (stalls.length) {
      var rest = stalls.slice(1).map(function (s) { return s[0] + ' ' + firstDecimal(s[1]) + '%'; }).join(' · ');
      out.push(tile('pressure', 'Pressure', 'pressure', firstDecimal(stalls[0][1]) + '% ' + stalls[0][0], (rest ? rest + ' ' : '') + 'over 1 min'));
    } else if (mc.memory_pressure && mc.memory_pressure !== 'unknown') {
      out.push(tile('pressure', 'Pressure', 'pressure', mc.memory_pressure, machine.os === 'darwin' ? 'macOS memory level' : 'memory level'));
    } else {
      out.push(absent('pressure', 'Pressure', 'pressure'));
    }

    var volumes = mc.volumes || [];
    if (!volumes.length) out.push(absent('disk', 'Disk', 'disk'));
    volumes.forEach(function (v) {
      var label = 'Disk' + ((v.roles || []).length ? ' · ' + v.roles.join(', ') : '');
      var key = 'disk:' + v.path;
      if (v.total_bytes > 0) {
        var t = tile(key, label, 'disk', Math.round(100 * v.free_bytes / v.total_bytes) + '% free', bytes(v.free_bytes) + ' free of ' + bytes(v.total_bytes), v.path, v.path);
        out.push(t);
      } else {
        var a = absent(key, label, 'disk', v.path);
        a.mark = markOf(health.reasons, 'disk', v.path);
        out.push(a);
      }
    });

    out.push(present(mc.uptime_ms) ? tile('uptime', 'Uptime', 'uptime', uptimeText(mc.uptime_ms), '') : absent('uptime', 'Uptime', 'uptime'));
    out.push(present(report.sessions_running)
      ? tile('sessions', 'Agent sessions', 'sessions', String(report.sessions_running), 'running')
      : absent('sessions', 'Agent sessions', 'sessions'));
    return out;
  }

  // listParts are the key numbers of a machine's Resources cell, from the readings of its health, in order; a reading
  // that is null is left out. Swap is not among them.
  function listParts(machine) {
    var health = healthOf(machine), r = health.readings || {};
    var spec = [
      ['cpu_used_pct', 'cpu', function (v) { return 'CPU ' + Math.round(v) + '%'; }],
      ['load_per_core', 'load', function (v) { return 'load ' + v.toFixed(2); }],
      ['memory_used_pct', 'memory', function (v) { return 'mem ' + Math.round(v) + '%'; }],
      ['disk_free_pct_min', 'disk', function (v) { return 'disk ' + Math.round(v) + '% free'; }],
    ];
    var out = [];
    spec.forEach(function (s) {
      if (!present(r[s[0]])) return;
      out.push({ metric: s[1], text: s[2](r[s[0]]), mark: markOf(health.reasons, s[1]) });
    });
    return out;
  }

  // isMuted is true while the machine's state is unknown: its numbers are the last report's.
  function isMuted(machine) { return healthOf(machine).state === 'unknown'; }

  function hasValue(col) { return Array.isArray(col) && col.some(present); }

  // chartPlan is the keys of the charts that a resources answer draws, in order: none for an empty ring; CPU and
  // Pressure only when the ring holds one.
  function chartPlan(res) {
    if (!res || !res.t || !res.t.length) return [];
    var plan = [];
    if (hasValue(res.cpu_used_pct)) plan.push('cpu');
    plan.push('load', 'memory');
    if (hasValue(res.cpu_pressure_some_avg60_max) || hasValue(res.memory_pressure_some_avg60_max) || hasValue(res.io_pressure_some_avg60_max)) plan.push('pressure');
    plan.push('sessions');
    return plan;
  }

  // readsRing is false for a revoked machine, whose panel shows no charts.
  function readsRing(machine) { return !machine.revoked_at; }

  var X = {
    REFRESH_MS: REFRESH_MS, stateBadge: stateBadge, markOf: markOf, uptimeText: uptimeText, tiles: tiles, listParts: listParts,
    isMuted: isMuted, chartPlan: chartPlan, readsRing: readsRing,
  };
  if (typeof module !== 'undefined' && module.exports) { module.exports = X; return; }

  // ----- DOM -----

  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, C = root.LabCharts;
  var h = U.h;

  function badgeNode(state, extra) {
    var b = stateBadge(state);
    return h('span', { class: 'badge badge-' + b.kind + (extra ? ' ' + extra : ''), text: b.text });
  }

  // setValue writes a tile's value with its unit ("per core", "used", "free") in a smaller type so the number leads;
  // the text stays the same, and it is written only when it changed.
  function setValue(node, text) {
    if (node.textContent === text) return;
    U.clear(node);
    var m = /^(.+?)( (?:per core|used|free|memory|cpu|io))$/.exec(text);
    if (!m) { node.textContent = text; return; }
    node.appendChild(h('span', { class: 'stat-main', text: m[1] }));
    node.appendChild(h('span', { class: 'stat-of', text: m[2] }));
  }

  function tileNode(t) {
    var label = h('div', { class: 'stat-label' });
    var value = h('div', { class: 'stat-value' });
    var sub = h('div', { class: 'stat-sub' });
    var node = h('div', { class: 'stat', 'data-tile': t.key }, label, value, sub);
    function set(next) {
      U.setText(label, next.label);
      setValue(value, next.value);
      U.setText(sub, next.sub || '');
      node.classList.toggle('marked-warning', next.mark === 'warning');
      node.classList.toggle('marked-critical', next.mark === 'critical');
      node.classList.toggle('muted', !!next.muted);
      if (next.title) { if (node.title !== next.title) node.title = next.title; } else node.removeAttribute('title');
    }
    set(t);
    return { node: node, set: set };
  }

  // tileSet keeps the tiles of a host by key and order, writing only what changed.
  function tileSet(host) {
    var nodes = {};
    return function (list) {
      var keep = {};
      list.forEach(function (t, i) {
        keep[t.key] = true;
        if (!nodes[t.key]) nodes[t.key] = tileNode(t);
        nodes[t.key].set(t);
        if (host.children[i] !== nodes[t.key].node) host.insertBefore(nodes[t.key].node, host.children[i] || null);
      });
      Object.keys(nodes).forEach(function (k) {
        if (!keep[k]) { host.removeChild(nodes[k].node); delete nodes[k]; }
      });
    };
  }

  function chartBox(title, xs, ys, labels, format) {
    var box = h('div', { class: 'chart' });
    return { node: box, chart: C.line(box, { title: title, xs: xs, ys: ys, labels: labels, format: format, height: 180 }) };
  }

  // drawCharts draws the charts of a resources answer, in the plan's order.
  function drawCharts(res, plan, grid, charts) {
    var pct = function (v) { return D.formatValue(v, 'pct'); };
    var count = function (v) { return D.formatNumber(v); };
    var cols = {
      cpu: plan.indexOf('cpu') >= 0 && SL.ringColumns(res, ['cpu_used_pct', 'cpu_used_pct_max']),
      load: SL.ringColumns(res, ['load_1', 'load_1_max', 'cores']),
      memory: SL.ringColumns(res, ['memory_available_min_bytes']),
      pressure: plan.indexOf('pressure') >= 0 && SL.ringColumns(res, ['cpu_pressure_some_avg60_max', 'memory_pressure_some_avg60_max', 'io_pressure_some_avg60_max']),
      sessions: SL.ringColumns(res, ['sessions_running_max']),
    };
    plan.forEach(function (key) {
      var c = cols[key], b;
      if (key === 'cpu') b = chartBox('CPU', c.xs, c.ys, ['CPU use', 'highest of the step'], pct);
      else if (key === 'load') b = chartBox('Load', c.xs, c.ys, ['load_1', 'highest of the step', 'cores'], count);
      else if (key === 'memory') b = chartBox('Memory available', c.xs, [c.ys[0], SL.constantSeries(c.xs, res.memory_floor_bytes)], ['lowest of the step', 'memory floor'], bytes);
      else if (key === 'pressure') b = chartBox('Pressure', c.xs, c.ys, ['cpu', 'memory', 'io'], pct);
      else b = chartBox('Sessions running', c.xs, c.ys, ['most of the step'], count);
      charts.push(b.chart);
      grid.appendChild(b.node);
    });
  }

  // machinePanel is the Health panel of a machine's page. update({machine}) is the page's own refresh: it changes the
  // head, the reasons and the tiles in place, and never reads the ring or redraws a chart.
  function machinePanel(machine) {
    var m = machine;
    var title = h('h2', { text: 'Health' });
    var badge = badgeNode('unknown');
    var asOf = h('span', { class: 'note health-asof' });
    var head = h('div', { class: 'panel-head health-head' }, title, badge, asOf);
    var reasons = h('ul', { class: 'health-reasons' });
    var tilesHost = h('div', { class: 'stats health-tiles' });
    var setTiles = tileSet(tilesHost);
    var node = h('section', { class: 'panel health-panel', 'aria-label': 'Health' }, head, reasons, tilesHost);
    var reasonsKey = null;

    function draw() {
      var state = healthOf(m);
      var next = badgeNode(state.state);
      if (badge.className !== next.className || badge.textContent !== next.textContent) { head.replaceChild(next, badge); badge = next; }
      U.setText(asOf, m.reported_at ? 'as of ' + SL.timeText(m.reported_at) : '');
      var key = JSON.stringify((state.reasons || []).map(function (r) { return [r.state, r.text]; }));
      if (key !== reasonsKey) {
        reasonsKey = key;
        U.clear(reasons);
        (state.reasons || []).forEach(function (r) {
          reasons.appendChild(h('li', { class: 'health-reason' }, badgeNode(r.state), h('span', { text: r.text })));
        });
      }
      setTiles(tiles(m));
    }

    // ----- the charts: the resource ring, read when the panel comes into view and every 5 minutes -----
    var charts = [], generation = 0, sched = null, observer = null, refresh = null, onVisibility = null;
    var note = h('span', { class: 'note' });
    var body = h('div', { class: 'health-body' }, h('p', { class: 'note health-loading', text: 'Loading the last 24 hours…' }));
    var section = h('section', { class: 'health-charts' },
      h('div', { class: 'stats-section-head' }, h('h3', { class: 'stats-subtitle', text: 'Last 24 hours, from heartbeats' }), note), body);

    function destroyCharts() {
      charts.forEach(function (c) { if (c && c.destroy) c.destroy(); });
      charts = [];
    }

    function send() {
      var mine = ++generation;
      API.machineResources(m.id).then(function (res) {
        if (mine !== generation) return;
        destroyCharts();
        U.clear(body);
        U.setText(note, SL.resourcesNote(res));
        var plan = chartPlan(res);
        if (!plan.length) return;
        var grid = h('div', { class: 'stats-grid stats-grid-3' });
        body.appendChild(grid);
        drawCharts(res, plan, grid, charts);
      }, function (e) {
        if (mine !== generation) return;
        destroyCharts();
        U.clear(body);
        body.appendChild(h('div', { class: 'stats-error' }, UI.errorBox(e),
          h('button', { class: 'btn small', type: 'button', text: 'Try again', onclick: function () { sched.retry(); } })));
      });
    }

    function startReading() {
      node.appendChild(section);
      sched = SL.createScheduler({
        send: send, now: function () { return Date.now(); },
        setTimeout: function (fn, ms) { return root.setTimeout(fn, ms); }, clearTimeout: function (t) { root.clearTimeout(t); },
        hidden: function () { return document.visibilityState === 'hidden'; },
      });
      if (root.IntersectionObserver) {
        observer = new root.IntersectionObserver(function (entries) {
          if (entries.some(function (e) { return e.isIntersecting; })) { sched.shown(); observer.disconnect(); observer = null; }
        });
        observer.observe(node);
      } else {
        sched.shown();
      }
      onVisibility = function () { sched.visible(); };
      document.addEventListener('visibilitychange', onVisibility);
      refresh = root.setInterval(function () { sched.tick(); }, REFRESH_MS);
    }

    function stopReading() {
      generation++;
      if (sched) sched.stop();
      if (observer) observer.disconnect();
      if (onVisibility) document.removeEventListener('visibilitychange', onVisibility);
      if (refresh !== null) root.clearInterval(refresh);
      sched = observer = onVisibility = refresh = null;
      destroyCharts();
    }

    draw();
    if (readsRing(m)) startReading();
    return {
      node: node,
      update: function (data) {
        m = (data && data.machine) || m;
        draw();
        if (sched && !readsRing(m)) { stopReading(); if (section.parentNode) node.removeChild(section); }
      },
      stop: stopReading,
    };
  }

  // healthCell is the Health cell of the Machines list: the state's badge, the reasons' texts as its title, and the
  // first reason's text under it while the state is a warning or critical.
  function healthCell(machine) {
    var state = healthOf(machine);
    var texts = (state.reasons || []).map(function (r) { return r.text; });
    var first = state.reasons && state.reasons[0];
    var cell = h('span', { class: 'machine-health', title: texts.length ? texts.join('\n') : null }, badgeNode(state.state));
    if ((state.state === 'warning' || state.state === 'critical') && first) cell.appendChild(h('span', { class: 'note machine-health-note', text: first.text }));
    return cell;
  }

  // resourcesCell is the Resources cell: the key numbers, each in its reason's colour, the whole muted while unknown.
  function resourcesCell(machine) {
    var cell = h('span', { class: 'machine-resources' + (isMuted(machine) ? ' muted' : '') });
    listParts(machine).forEach(function (p, i) {
      if (i) cell.appendChild(document.createTextNode(' · '));
      cell.appendChild(h('span', { class: 'part' + (p.mark ? ' mark-' + p.mark : ''), 'data-metric': p.metric, text: p.text }));
    });
    return cell;
  }

  root.LabHealth = { machinePanel: machinePanel, healthCell: healthCell, resourcesCell: resourcesCell, logic: X };
})(typeof window !== 'undefined' ? window : globalThis);
