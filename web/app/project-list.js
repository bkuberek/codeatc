// The Projects list (proposal 0017, slice P3; console-api.md, "The Projects list"): a card per project that says
// whether it is healthy, whether it needs the owner, whether work moves and what it costs, with the filters All, Needs
// you, Working and Paused, a search, Refresh work and New project. The first half is the logic that node tests (the
// model of a project's card from the console's reads); the second half draws it. read() is the one place the list's
// data comes from: it takes GET /v1/projects?with=summary's per-project summary when the console sends one (slice P4),
// and otherwise reads the waiting counts and the week's spend route by route.
(function (root) {
  'use strict';

  var AUTONOMY = { manual: 'Manual', supervised: 'Supervised', autonomous: 'Autonomous' };
  // The tracker's states in the Work page's order, as the card's stacked bar draws them.
  var WORK_ORDER = [['in_progress', 'in progress'], ['in_review', 'in review'], ['ready', 'ready'], ['todo', 'to do'], ['backlog', 'backlog'],
    ['blocked', 'blocked'], ['done', 'done']];
  var FILTERS = [['all', 'All'], ['needs', 'Needs you'], ['working', 'Working'], ['paused', 'Paused']];
  var FILTER_KEY = 'lab-ui-projects-filter';
  var DAY = 86400000;
  // MARKS is the most session marks and free places a card draws; the count beside them says the rest.
  var MARKS = 10;

  function plural(n, one, many) { return n + ' ' + (n === 1 ? one : (many || one + 's')); }
  function waitsText(n) { return n + (n === 1 ? ' waits' : ' wait') + ' for you'; }
  // money is a dollar amount as the card prints it: $994, $1.8k, $12k.
  function money(n) {
    n = Number(n) || 0;
    if (n >= 10000) return '$' + Math.round(n / 1000) + 'k';
    if (n >= 1000) return '$' + (n / 1000).toFixed(1).replace(/\.0$/, '') + 'k';
    return '$' + Math.round(n);
  }

  // stateTone is a session's state as the radar's colours say it: work (green), wait (amber), bad (red), idle, off.
  function stateTone(s) {
    if (!s || s.ended_at || s.state === 'ended') return 'off';
    if (s.stalled || s.unreachable) return 'bad';
    if (s.state === 'waiting_for_input') return 'wait';
    if (s.state === 'working' || s.state === 'starting') return 'work';
    return 'idle';
  }
  function stateText(s) { return String((s && s.state) || '').replace(/_/g, ' '); }

  // workCounts is a work summary's counts for the stacked bar: ready items counted apart from the other to-do items.
  // null while the tracker has not been read.
  function workCounts(row) {
    if (!row || !row.summary) return null;
    var c = {};
    Object.keys(row.summary.counts || {}).forEach(function (k) { c[k] = row.summary.counts[k] || 0; });
    c.ready = row.summary.ready || 0;
    c.todo = Math.max(0, (c.todo || 0) - c.ready);
    return c;
  }
  function workTotal(counts) {
    var t = 0;
    WORK_ORDER.forEach(function (k) { t += (counts && counts[k[0]]) || 0; });
    return t;
  }

  // spendFromStats is the week of a project's stats answer (GET /v1/stats/projects/{id}?range=7d) as the card draws
  // it: the total and seven days, oldest first, each with its API-equivalent estimate by provider.
  function spendFromStats(stats) {
    if (!stats || !stats.usage) return null;
    var step = stats.step_ms || DAY, from = stats.from || 0;
    var days = [];
    for (var i = 0; i < 7; i++) days.push({ day: from + i * step, by_provider: {} });
    (stats.usage.cost || []).forEach(function (series) {
      (series.points || []).forEach(function (pt) {
        var at = Math.round((pt[0] - from) / step);
        if (at < 0 || at > 6 || pt[1] === undefined) return;
        // A null is usage with no estimate: kept as null, so the card says "no estimate" rather than $0.
        var was = days[at].by_provider[series.key];
        days[at].by_provider[series.key] = pt[1] === null ? (was === undefined ? null : was) : (was || 0) + pt[1];
      });
    });
    var week = stats.usage.totals && stats.usage.totals.cost_usd;
    if (week === undefined) week = null;
    return { week: weekOf(week, days), days: days };
  }
  // spendFromSummary is the same from a project's summary (slice P4): {week_usd, days: [{day, by_provider}]}.
  function spendFromSummary(spend) {
    if (!spend) return null;
    var days = (spend.days || []).slice(-7).map(function (d) { return { day: d.day, by_provider: d.by_provider || {} }; });
    return { week: weekOf(spend.week_usd, days), days: days };
  }
  // weekOf is the week's total: the answer's own, else the sum of what was priced. A week with no usage is $0; only a
  // week whose usage has no estimate at all has none (null).
  function weekOf(total, days) {
    if (total !== null && total !== undefined) return total;
    var priced = false, unpriced = false;
    days.forEach(function (d) { Object.keys(d.by_provider).forEach(function (k) { if (d.by_provider[k] === null) unpriced = true; else priced = true; }); });
    return unpriced && !priced ? null : days.reduce(function (a, d) { return a + dayTotal(d); }, 0);
  }
  // unestimated says whether a day had usage that no estimator priced (a provider whose value is null).
  function unestimated(d) { return Object.keys(d.by_provider || {}).some(function (p) { return d.by_provider[p] === null; }); }
  function dayTotal(d) {
    var t = 0;
    Object.keys(d.by_provider || {}).forEach(function (p) { t += d.by_provider[p] || 0; });
    return t;
  }

  // entry is the model of one project's card. reads holds the fleet-wide reads (sessions, approvals, requests, launch
  // queue, work summaries) and per-project ones (stats, inbox) by project ID; a project's summary, when the console sent
  // one, replaces the per-project reads.
  function entry(p, reads) {
    var sessions = (reads.sessions || []).filter(function (s) { return s.project_id === p.id; });
    var coordinator = p.coordinator_lane_id ? sessions.filter(function (s) { return s.lane_id === p.coordinator_lane_id; })[0] || null : null;
    var workers = sessions.filter(function (s) { return s.role === 'worker'; });
    var summary = p.summary || null;
    var waiting;
    if (summary && summary.waiting) {
      waiting = { requests: summary.waiting.requests || 0, threads: summary.waiting.threads || 0, launches: summary.waiting.launch_approvals || 0, held: summary.waiting.held_launches || 0 };
    } else {
      var inbox = (reads.inbox || {})[p.id] || [];
      waiting = {
        requests: (reads.requests || []).filter(function (r) { return r.project_id === p.id && r.state === 'at_owner'; }).length,
        // A conversation waits on the owner while a coordinator's instruction in the inbox has no answer; a request's
        // message is counted with the request, and an approval's with the approval.
        threads: inbox.filter(function (m) { return m.needs_answer && !m.request_id && !m.approval_pending; }).length,
        launches: (reads.approvals || []).filter(function (a) { return a.project_id === p.id; }).length,
        held: (reads.queue || []).filter(function (q) { return q.project_id === p.id; }).length,
      };
    }
    // The Work line: the summary's stored row (null before the first read), else GET /v1/work/summaries's.
    var row = summary && summary.work !== undefined ? summary.work : (reads.summaries || []).filter(function (w) { return w.project_id === p.id; })[0] || null;
    var spend = summary && summary.spend ? spendFromSummary(summary.spend) : spendFromStats((reads.stats || {})[p.id]);
    return {
      project: p, sessions: sessions, coordinator: coordinator, workers: workers, waiting: waiting,
      waits: waiting.requests + waiting.threads + waiting.launches,
      work: row, counts: workCounts(row), spend: spend,
      lastActivity: sessions.reduce(function (a, s) { return Math.max(a, s.last_activity_at || 0); }, 0),
    };
  }
  function needsCoordinator(e) { return e.project.autonomy !== 'manual' && !e.coordinator && !e.project.paused; }
  function needsYou(e) { return e.waits > 0 || e.waiting.held > 0 || needsCoordinator(e); }
  function working(e) { return !e.project.paused && e.sessions.some(function (s) { return stateTone(s) === 'work'; }); }

  // groups are the filters' projects; each filter's count is its group's length.
  function groups(entries) {
    return {
      all: entries,
      needs: entries.filter(needsYou),
      working: entries.filter(working),
      paused: entries.filter(function (e) { return e.project.paused; }),
    };
  }
  // shown is the cards a filter and a search leave, by name: a card keeps its place as its state changes, and the
  // filters and the amber border say what needs the owner.
  function shown(entries, filter, query) {
    var q = String(query || '').trim().toLowerCase();
    var list = (groups(entries)[filter] || entries).filter(function (e) {
      return !q || ((e.project.name || '') + ' ' + e.project.slug).toLowerCase().indexOf(q) >= 0;
    });
    return list.slice().sort(function (a, b) {
      return String(a.project.name || a.project.slug).localeCompare(String(b.project.name || b.project.slug));
    });
  }
  // lede is the line under the title: "5 projects · 6 sessions working · 8 wait for you".
  function lede(entries) {
    var busy = 0, waits = 0;
    entries.forEach(function (e) { busy += e.sessions.filter(function (s) { return stateTone(s) === 'work'; }).length; waits += e.waits; });
    return { text: plural(entries.length, 'project') + ' · ' + plural(busy, 'session') + ' working', waits: waits ? waitsText(waits) : '' };
  }
  // alert is the chip at the card's top right: what waits on the owner (a link to the tab that answers it), else the
  // held launches, else a missing coordinator.
  function alert(e) {
    var base = '#/projects/' + encodeURIComponent(e.project.id);
    if (e.waits) return { kind: 'waits', text: waitsText(e.waits), href: base + '?tab=' + (e.waiting.requests || e.waiting.launches ? 'approvals' : 'inbox') };
    if (e.waiting.held) return { kind: 'queued', text: plural(e.waiting.held, 'launch', 'launches') + ' queued', href: base };
    if (needsCoordinator(e)) return { kind: 'queued', text: 'No coordinator', href: base };
    return null;
  }
  // activity is "active now" while a session works, else the time of the last activity.
  function activity(e, now, ago) {
    if (working(e) || (e.coordinator && stateTone(e.coordinator) === 'work')) return 'active now';
    if (!e.lastActivity) return '';
    var a = ago(e.lastActivity, now);
    return a === 'now' ? 'active now' : 'active ' + a + ' ago';
  }
  // crew is the card's crew strip: the coordinator's line, the other sessions' marks and the free worker places, at most
  // MARKS in all.
  function crew(e) {
    var p = e.project, c = e.coordinator;
    var lead = c ? { name: 'Coordinator', sub: stateText(c) + (c.machine_name ? ' on ' + c.machine_name : ''), session: c }
      : p.autonomy === 'manual' ? { name: 'You drive it', sub: 'manual' } : { name: 'No coordinator', sub: p.paused ? 'paused' : 'none running' };
    var others = e.sessions.filter(function (s) { return s !== c; });
    var marks = others.slice(0, MARKS);
    var free = Math.max(0, Math.min((p.max_workers || 0) - e.workers.length, MARKS - marks.length));
    return { lead: lead, marks: marks, more: others.length - marks.length, free: free, count: e.workers.length + ' / ' + (p.max_workers || 0) + ' workers' };
  }

  var X = {
    AUTONOMY: AUTONOMY, WORK_ORDER: WORK_ORDER, FILTERS: FILTERS, FILTER_KEY: FILTER_KEY,
    plural: plural, money: money, stateTone: stateTone, workCounts: workCounts, workTotal: workTotal,
    spendFromStats: spendFromStats, spendFromSummary: spendFromSummary, dayTotal: dayTotal, unestimated: unestimated,
    entry: entry, needsYou: needsYou, working: working, groups: groups, shown: shown, lede: lede, alert: alert, activity: activity, crew: crew,
  };
  if (typeof module !== 'undefined' && module.exports) { module.exports = X; return; }

  // --- the page ---

  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, Live = root.LabLive;
  var h = U.h;
  var SVG = 'http://www.w3.org/2000/svg';

  // read is the list's data: the projects and the fleet-wide reads, then per project what its summary does not carry.
  // With slice P4's summary it is one read of the projects and the fleet-wide ones; without it, a stats read per
  // project for the week's spend, and, while a coordinator's instruction waits in the inbox, an inbox read per project.
  function read(opts) {
    var none = function () { return []; };
    var sessions = API.sessions({ live: '1', limit: 1000 }).then(function (r) { return r.sessions || []; }, none);
    return API.projects({ with: 'summary' }).then(function (r) {
      var projects = (r.projects || []).filter(function (p) { return !p.archived_at; });
      var summed = projects.length > 0 && projects.every(function (p) { return p.summary; });
      var zero = function () { return summed ? Promise.resolve([]) : null; };
      return Promise.all([
        projects, sessions,
        zero() || API.approvals('pending').then(function (x) { return x.approvals || []; }, none),
        zero() || API.requests({ state: 'at_owner', limit: 1000 }).then(function (x) { return x.requests || []; }, none),
        zero() || API.launchQueue({}).then(function (x) { return x.entries || []; }, none),
        zero() || API.workSummaries().then(function (x) { return x.summaries || []; }, none),
        summed ? 0 : API.inbox({ limit: 1 }).then(function (x) { return x.awaiting || 0; }, function () { return 0; }),
      ]);
    }).then(function (r) {
      var projects = r[0];
      var reads = { sessions: r[1], approvals: r[2], requests: r[3], queue: r[4], summaries: r[5], stats: {}, inbox: {} };
      var plain = projects.filter(function (p) { return !p.summary; });
      return Promise.all(plain.map(function (p) {
        return Promise.all([
          opts.spend ? API.projectStats(p.id, '7d').catch(function () { return null; }) : null,
          r[6] ? API.inbox({ project: p.id, limit: 100 }).then(function (x) { return x.messages || []; }, none) : [],
        ]).then(function (both) { reads.stats[p.id] = both[0]; reads.inbox[p.id] = both[1]; });
      })).then(function () { return { entries: projects.map(function (p) { return entry(p, reads); }), now: Date.now() }; });
    });
  }

  // mark is a session's sign: its role's shape (a coordinator's station, a worker's dot, a reviewer's filled hexagon, a
  // planner's outlined one) in the project's colour, with a dot in its state's colour.
  var SHAPES = {
    coordinator: [['circle', { cx: 12, cy: 12, r: 8.5, fill: 'none', stroke: 'currentColor', 'stroke-width': 1.6 }], ['circle', { cx: 12, cy: 12, r: 4.2, fill: 'currentColor' }],
      ['path', { d: 'M12 1.8v3M12 19.2v3M1.8 12h3M19.2 12h3', stroke: 'currentColor', 'stroke-width': 1.6, 'stroke-linecap': 'round' }]],
    worker: [['circle', { cx: 12, cy: 12, r: 6.5, fill: 'currentColor' }]],
    reviewer: [['path', { d: 'M12 3.5 19.4 7.8v8.4L12 20.5 4.6 16.2V7.8z', fill: 'currentColor' }]],
    planner: [['path', { d: 'M12 3.5 19.4 7.8v8.4L12 20.5 4.6 16.2V7.8z', fill: 'none', stroke: 'currentColor', 'stroke-width': 2 }]],
    driven: [['rect', { x: 6, y: 6, width: 12, height: 12, rx: 3, fill: 'currentColor' }]],
  };
  function mark(p, s, size) {
    var role = s && SHAPES[s.role] ? s.role : 'worker';
    var node = UI.paintProject(h('span', { class: 'pl-mark pl-mark-' + size, 'data-role': role, 'data-state': s ? stateTone(s) : 'off', 'aria-hidden': 'true' }), p);
    var svg = document.createElementNS(SVG, 'svg');
    svg.setAttribute('viewBox', '0 0 24 24');
    SHAPES[role].forEach(function (shape) {
      var el = document.createElementNS(SVG, shape[0]);
      Object.keys(shape[1]).forEach(function (k) { el.setAttribute(k, String(shape[1][k])); });
      svg.appendChild(el);
    });
    node.appendChild(svg);
    return node;
  }

  // sized sets one style property through the CSSOM: the console's CSP refuses style attributes.
  function sized(node, prop, value) { node.style[prop] = value; return node; }

  // workBar is a tracker's counts as one stacked bar, in the Work page's order.
  function workBar(counts) {
    var total = workTotal(counts);
    var label = WORK_ORDER.filter(function (k) { return counts && counts[k[0]]; }).map(function (k) { return counts[k[0]] + ' ' + k[1]; }).join(', ');
    var bar = h('span', { class: 'pl-workbar' + (total ? '' : ' empty'), role: 'img', 'aria-label': total ? 'Work: ' + label : 'No item read' });
    if (total) WORK_ORDER.forEach(function (k) {
      var n = counts[k[0]] || 0;
      if (n) bar.appendChild(sized(h('span', { class: 'pl-wb pl-wb-' + k[0], title: n + ' ' + k[1] }), 'flexGrow', String(n)));
    });
    return bar;
  }

  // spark is a week of API-equivalent spend as seven bars, each split by provider; today's is lighter, being partial.
  function spark(spend) {
    var max = 0;
    spend.days.forEach(function (d) { max = Math.max(max, dayTotal(d)); });
    var node = h('span', { class: 'pl-spark', 'aria-hidden': 'true' });
    spend.days.forEach(function (d, i) {
      var col = h('span', { class: 'pl-spark-col' + (i === spend.days.length - 1 ? ' today' : ''), title: new Date(d.day).toLocaleDateString(undefined, { weekday: 'short' }) + ' · ' + money(dayTotal(d)) + (unestimated(d) ? ' · some usage has no estimate' : '') });
      ['codex', 'claude'].forEach(function (pr) {
        var v = d.by_provider[pr] || 0;
        if (v && max) col.appendChild(sized(h('span', { class: 'pl-spark-' + pr }), 'height', Math.max(4, v / max * 100) + '%'));
      });
      if (!col.firstChild) col.appendChild(h('span', { class: unestimated(d) ? 'pl-spark-unknown' : 'pl-spark-none' }));
      node.appendChild(col);
    });
    return node;
  }

  // card is one project on the list. The whole card opens the project; the chip and the Work link keep their targets.
  function card(e, now, opts) {
    var p = e.project;
    var href = '#/projects/' + encodeURIComponent(p.id);
    var a = alert(e);
    var node = UI.paintProject(h('article', { class: 'pl-card' + (p.paused ? ' paused' : '') + (e.waits ? ' waits' : ''), 'data-project': p.slug }), p);
    node.appendChild(h('a', { class: 'pl-card-link', href: href, 'aria-label': 'Open ' + (p.name || p.slug) }));
    node.appendChild(h('header', { class: 'pl-card-head' },
      h('span', { class: 'pl-card-title' }, UI.projectDot(p), h('strong', { text: p.name || p.slug }), h('span', { class: 'pl-slug', text: p.slug })),
      a ? h('a', { class: 'pl-chip pl-chip-' + a.kind, href: a.href, text: a.text }) : null));
    var act = activity(e, now, U.ago);
    node.appendChild(h('div', { class: 'pl-card-tags' },
      h('span', { class: 'pl-tag pl-tag-' + p.autonomy, text: AUTONOMY[p.autonomy] || p.autonomy }),
      p.paused ? h('span', { class: 'pl-tag pl-tag-paused' }, UI.icon('pause'), 'Paused') : null,
      (p.streams || []).length ? h('span', { class: 'pl-tag', text: plural(p.streams.length, 'stream') }) : null,
      h('span', { class: 'pl-grow' }),
      act ? h('span', { class: 'pl-active', text: act }) : null));
    var c = crew(e);
    var dots = h('span', { class: 'pl-crew-dots' });
    c.marks.forEach(function (s) { var m = mark(p, s, 'xs'); m.setAttribute('title', (s.handle || U.shortId(s.lane_id)) + ' · ' + s.role + ' · ' + stateText(s)); dots.appendChild(m); });
    if (c.more) dots.appendChild(h('span', { class: 'pl-more', text: '+' + c.more }));
    for (var i = 0; i < c.free; i++) dots.appendChild(h('span', { class: 'pl-slot', title: 'A free worker place' }));
    node.appendChild(h('div', { class: 'pl-crew' + (e.coordinator ? '' : ' none') },
      h('span', { class: 'pl-crew-lead' }, mark(p, c.lead.session || { role: 'coordinator', state: 'ended' }, 'sm'),
        h('span', { class: 'pl-crew-text' }, h('span', { class: 'pl-crew-name', text: c.lead.name }), h('span', { class: 'pl-crew-sub', text: c.lead.sub }))),
      h('span', { class: 'pl-crew-right' }, dots, h('span', { class: 'pl-crew-count', text: c.count }))));
    // The work: the tracker's line (work.md, "On the project list") and its stacked bar.
    var workHref = href + '/work';
    var line;
    if (p.tracker_kind === 'none') line = h('a', { class: 'pl-work-link work-summary-link', href: workHref, text: 'No tracker' });
    else if (!e.work) line = h('a', { class: 'pl-work-link work-summary-link muted', href: workHref, text: 'Not read yet' });
    else line = h('a', { class: 'pl-work-link work-summary work-summary-link', href: workHref }, e.work.error_code ? UI.badge(e.work.error_code.replace(/_/g, ' '), 'warn') : null, root.LabWork.summaryText(e.work, now));
    node.appendChild(h('div', { class: 'pl-card-work' }, h('div', { class: 'pl-row' }, h('span', { class: 'pl-label', text: 'Work' }), line), workBar(e.counts)));
    // The week's spend, an estimate (metrics.md: the words never stand alone), unless the owner turned it off.
    if (opts.spend && e.spend) {
      node.appendChild(h('footer', { class: 'pl-card-foot' },
        h('span', { class: 'pl-foot-label' }, h('span', { class: 'pl-label', text: 'Last 7 days' }), h('span', { class: 'pl-estimate', text: 'API-equivalent (estimate)' })),
        spark(e.spend),
        h('span', { class: 'pl-money', title: 'API-equivalent (estimate) of the last 7 days', text: e.spend.week === null ? 'no estimate' : money(e.spend.week) })));
    }
    return node;
  }

  // view is #/projects. createDialog is the New project dialog (projects.js).
  function view(host, createDialog) {
    var filter = 'all', query = '', data = null, spendOn = true, gone = false;
    try { var kept = root.localStorage.getItem(FILTER_KEY); if (FILTERS.some(function (f) { return f[0] === kept; })) filter = kept; } catch (e) { /* the default */ }
    var ledeNode = h('p', { class: 'pl-lede' });
    var search = h('input', { type: 'search', placeholder: 'Search projects', 'aria-label': 'Search projects', autocomplete: 'off',
      oninput: function () { query = search.value; draw(); } });
    var refresh = h('button', { type: 'button', class: 'pl-icon-btn', title: 'Read every project’s tracker once', 'aria-label': 'Refresh work', onclick: function () {
      UI.run(API.refreshWorkSummaries()).then(function (res) {
        if (!res) return;
        UI.toast(res.projects ? 'Reading ' + res.projects + ' trackers…' : 'No project has a tracker to read.');
        [3000, 10000].forEach(function (ms) { root.setTimeout(function () { if (!gone) load(); }, ms); });
      });
    } }, UI.icon('refresh'));
    var add = h('button', { type: 'button', class: 'btn primary pl-new', 'aria-label': 'New project', onclick: function () { createDialog().then(function (r) { if (r) load(); }); } },
      UI.icon('add'), h('span', { class: 'pl-new-text', text: 'New project' }));
    var bar = h('div', { class: 'pl-filters', role: 'tablist', 'aria-label': 'Show projects' });
    var grid = h('div', { class: 'pl-grid', 'aria-live': 'polite' }, UI.loading());
    var page = h('div', { class: 'pl-page' },
      h('div', { class: 'page-head pl-head' }, h('div', { class: 'pl-head-main' }, h('h1', { text: 'Projects' }), ledeNode),
        h('div', { class: 'pl-tools' }, h('label', { class: 'pl-search' }, UI.icon('filter'), search), refresh, add)),
      bar, grid);
    host.appendChild(page);

    function pick(f) {
      filter = f;
      try { root.localStorage.setItem(FILTER_KEY, f); } catch (e) { /* private mode */ }
      draw();
    }
    function drawBar(counts) {
      U.clear(bar);
      FILTERS.forEach(function (f) {
        bar.appendChild(h('button', { type: 'button', role: 'tab', class: 'pl-filter' + (f[0] === filter ? ' on' : ''), 'data-filter': f[0], 'aria-selected': String(f[0] === filter), onclick: function () { pick(f[0]); } },
          h('span', { text: f[1] }), h('span', { class: 'pl-count', text: String(counts[f[0]].length) })));
      });
    }
    function draw() {
      if (!data) return;
      var l = lede(data.entries);
      U.clear(ledeNode);
      ledeNode.appendChild(document.createTextNode(l.text));
      if (l.waits) ledeNode.appendChild(h('span', null, ' · ', h('span', { class: 'pl-lede-wait', text: l.waits })));
      drawBar(groups(data.entries));
      var list = shown(data.entries, filter, query);
      U.clear(grid);
      if (!data.entries.length) { grid.appendChild(h('div', { class: 'pl-empty' }, h('strong', { text: 'No project yet' }), h('span', { text: 'Create one to launch work into it.' }))); return; }
      if (!list.length) { grid.appendChild(h('div', { class: 'pl-empty' }, h('strong', { text: query.trim() ? 'No project matches “' + query.trim() + '”' : 'No project here' }))); return; }
      list.forEach(function (e) { grid.appendChild(card(e, data.now, { spend: spendOn })); });
    }
    var version = 0;
    function load() {
      var mine = ++version;
      return API.settings().then(function (r) { return !(r.settings && r.settings.show_project_spend === false); }, function () { return spendOn; }).then(function (on) {
        spendOn = on;
        return read({ spend: on });
      }).then(function (d) {
        if (gone || mine !== version) return;
        data = d;
        draw();
      }, function (err) { if (gone || mine !== version) return; U.clear(grid); grid.appendChild(UI.errorBox(err)); });
    }
    function saved() { if (!gone) load(); }
    root.addEventListener('atc:settings-saved', saved);
    load();
    var stop = Live.watch({ types: ['project.', 'approval.', 'session.', 'launch.', 'request.', 'message.', 'console.settings_changed'], every: 30000 }, load);
    return function () { gone = true; stop(); root.removeEventListener('atc:settings-saved', saved); };
  }

  root.LabProjectList = { view: view, card: card, read: read, logic: X };
})(typeof window !== 'undefined' ? window : globalThis);
