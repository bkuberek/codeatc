// A project's Overview tab (console-api.md, "The project page"; work.md, "Streams"): Needs you, Work with its streams,
// Crew, and a side column of Capacity, Spend, Rules and Recent. The first half is the logic that node tests; the second
// draws. Every text from the project, its sessions and its messages goes into the page as text, never as markup.
(function (root) {
  'use strict';

  // WORK_ORDER is the Work page's columns in its order, each with its words; unknown counts as backlog.
  var WORK_ORDER = [
    ['in_progress', 'in progress'], ['in_review', 'in review'], ['ready', 'ready'], ['todo', 'to do'],
    ['backlog', 'backlog'], ['blocked', 'blocked'], ['done', 'done'],
  ];
  var NEEDS_SHOWN = 4;
  var RECENT = 6;
  var AUTONOMY = { manual: 'Manual', supervised: 'Supervised', autonomous: 'Autonomous' };
  var PROVIDERS = { claude: 'Claude Code', codex: 'Codex' };
  var TRACKERS = { beads: 'Beads', files: 'Task files', github: 'GitHub', gitlab: 'GitLab', linear: 'Linear', youtrack: 'YouTrack', jira: 'Jira' };
  var REQUEST_KINDS = { decision: 'Decision', approval: 'Approval', check: 'Check' };

  function plural(n, one, many) { return n + ' ' + (n === 1 ? one : (many || one + 's')); }
  function capitalise(s) { s = String(s || ''); return s.charAt(0).toUpperCase() + s.slice(1); }
  function money(n) {
    n = Number(n) || 0;
    if (n >= 10000) return '$' + Math.round(n / 1000) + 'k';
    if (n >= 1000) return '$' + (n / 1000).toFixed(1).replace(/\.0$/, '') + 'k';
    return '$' + Math.round(n);
  }

  // workCounts turns a summary's counts ({counts, ready}: the project's or one stream's) into the Work page's columns:
  // the ready items leave to do, unknown joins backlog, and canceled is left out. null for no summary.
  function workCounts(s) {
    if (!s || !s.counts) return null;
    var c = s.counts, out = {};
    var ready = s.ready || 0;
    out.in_progress = c.in_progress || 0;
    out.in_review = c.in_review || 0;
    out.ready = ready;
    out.todo = Math.max(0, (c.todo || 0) - ready);
    out.backlog = (c.backlog || 0) + (c.unknown || 0);
    out.blocked = c.blocked || 0;
    out.done = c.done || 0;
    return out;
  }
  function workTotal(c) { return c ? WORK_ORDER.reduce(function (a, k) { return a + (c[k[0]] || 0); }, 0) : 0; }
  // workSegments are the bar's parts in order, each with its count and words; a column with no item has none.
  function workSegments(c) {
    return WORK_ORDER.filter(function (k) { return c && c[k[0]]; }).map(function (k) { return { key: k[0], n: c[k[0]], words: k[1] }; });
  }
  function workWords(c) { return workSegments(c).map(function (s) { return s.n + ' ' + s.words; }).join(' · ') || 'No item'; }

  // tone is a session's state as the radar's colours say it: work, wait, bad, idle or off.
  function tone(s) {
    if (!s || s.state === 'ended') return 'off';
    if (s.stalled || s.unreachable || s.state === 'failed') return 'bad';
    if (s.state === 'waiting_for_input' || s.state === 'needs_input' || s.state === 'waiting') return 'wait';
    if (s.state === 'working' || s.state === 'starting') return 'work';
    return 'idle';
  }
  function stateWords(s) { return !s ? 'no session' : s.stalled ? 'stalled' : s.unreachable ? 'unreachable' : String(s.state || '').replace(/_/g, ' '); }
  function coordinatorOf(p, sessions) {
    return (sessions || []).filter(function (s) { return s.lane_id && s.lane_id === p.coordinator_lane_id; })[0] || null;
  }
  function needsCoordinator(p, sessions) { return p.autonomy !== 'manual' && !coordinatorOf(p, sessions); }

  // needs is what waits for the owner, in the order the Overview shows it: a missing coordinator first, then the
  // project's requests at the owner (soonest expiry first), its launch approvals, the threads that wait on the owner,
  // and its held launches. d: {project, sessions, requests, approvals, threads, queue}.
  function needs(d) {
    var p = d.project, rows = [];
    if (needsCoordinator(p, d.sessions)) rows.push({ kind: 'coordinator', restart: !!(p.coordinator_lane_id && !p.coordinator_adopted && p.coordinator_state === 'ended') });
    (d.requests || []).filter(function (r) { return r.state === 'at_owner'; }).slice().sort(function (a, b) {
      return (a.expires_at || Infinity) - (b.expires_at || Infinity) || (a.created_at || 0) - (b.created_at || 0);
    }).forEach(function (r) { rows.push({ kind: 'request', request: r }); });
    (d.approvals || []).forEach(function (a) { rows.push({ kind: 'approval', approval: a }); });
    (d.threads || []).filter(function (t) { return t.awaiting; }).forEach(function (t) { rows.push({ kind: 'thread', thread: t }); });
    (d.queue || []).forEach(function (q) { rows.push({ kind: 'queued', entry: q }); });
    return rows;
  }
  // Read every cursor before publishing attention; a failed page rejects the whole refresh.
  function attentionPages(read, field, params) {
    var rows = [];
    function page(cursor) {
      return read(Object.assign({}, params, { cursor: cursor || '' })).then(function (r) {
        rows = rows.concat(r[field] || []);
        return r.next ? page(r.next) : rows;
      });
    }
    return page('');
  }
  // waitingThreads are the threads of the inbox's messages that need the owner's answer (GET /v1/inbox), newest first:
  // each with its newest such message as its root and how many wait.
  function waitingThreads(messages) {
    var by = {}, out = [];
    (messages || []).forEach(function (m) {
      if (!m.needs_answer) return;
      var key = m.thread_id || m.id;
      if (!by[key]) { by[key] = { thread_id: key, awaiting: 0, last_at: m.created_at, root: m }; out.push(by[key]); }
      by[key].awaiting++;
    });
    return out;
  }
  // needsCounts are the head's links: the launch approvals and held launches (the Approvals tab), the requests (the
  // Approvals page) and the threads (the Inbox tab).
  function needsCounts(rows) {
    var c = { approvals: 0, requests: 0, inbox: 0 };
    rows.forEach(function (r) { if (r.kind === 'approval' || r.kind === 'queued') c.approvals++; else if (r.kind === 'request') c.requests++; else if (r.kind === 'thread') c.inbox++; });
    return c;
  }

  // roleShape is the mark a session or a role is drawn with: the coordinator's station, a reviewer's filled hexagon, a
  // planner's outlined hexagon, else a worker's dot.
  function roleShape(role, reviews) {
    if (role === 'coordinator') return 'coordinator';
    if (reviews || role === 'reviewer') return 'reviewer';
    if (role === 'planner') return 'planner';
    return 'worker';
  }

  // crew is the project's crew in order: the coordinator (its session, or none), then each role with its live sessions
  // or a ghost, then every other live session with the workers first, then the free worker places.
  function crew(p, sessions) {
    sessions = sessions || [];
    var lead = coordinatorOf(p, sessions);
    var taken = {};
    if (lead) taken[lead.lane_id] = true;
    var roles = (p.roles || []).map(function (role) {
      var lanes = {};
      (role.sessions || []).forEach(function (rs) { lanes[rs.lane_id] = true; });
      var live = sessions.filter(function (s) { return lanes[s.lane_id] && !taken[s.lane_id]; });
      live.forEach(function (s) { taken[s.lane_id] = true; });
      return { role: role, sessions: live };
    });
    var rest = sessions.filter(function (s) { return !taken[s.lane_id]; });
    var workers = rest.filter(function (s) { return s.role === 'worker'; }).concat(rest.filter(function (s) { return s.role !== 'worker'; }));
    var busy = sessions.filter(function (s) { return s.role === 'worker'; }).length;
    var cap = p.max_workers || 0;
    return { lead: lead, roles: roles, workers: workers, workerCount: busy, free: Math.max(0, cap - busy), cap: cap };
  }
  function roleLine(role) {
    var provider = role.provider === 'other' ? 'the other provider' : role.provider === 'random' ? 'a random provider' : PROVIDERS[role.provider] || role.provider || '';
    return [role.lifecycle === 'standing' ? 'Standing · not running' : 'On demand · no session', provider ? capitalise(provider) + (role.machine ? ' on ' + role.machine : '') : ''].filter(Boolean).join(' · ');
  }
  // sessionLine is a crew row's third line: provider, tier or model, machine, and its stream.
  function sessionLine(s) {
    return [PROVIDERS[s.provider] || s.provider || '', s.tier || s.launch_model || '', s.machine_name ? 'on ' + s.machine_name : '',
      s.stream && s.stream.name ? 'stream ' + s.stream.name : ''].filter(Boolean).join(' · ');
  }
  // steps is a session's atc_progress steps, or null.
  function steps(s) {
    if (!s || typeof s.work_total !== 'number' || s.work_total <= 0) return null;
    var done = Math.max(0, Math.min(s.work_total, s.work_done || 0));
    return { done: done, total: s.work_total, words: done + ' of ' + s.work_total };
  }
  function contextLevel(pct) { return pct >= 80 ? 'hot' : pct >= 60 ? 'warn' : 'ok'; }

  // streams are the project's streams as the Work section lists them: each with its scope and paths, its lead, its
  // counts from the summary's streams, and its live workers against its cap (the project's when it has none).
  function streamRows(p, summary, sessions) {
    var counts = (summary && summary.summary && summary.summary.streams) || {};
    return (p.streams || []).map(function (st) {
      var scope = st.scope || {};
      var used = (sessions || []).filter(function (s) { return s.role === 'worker' && s.stream && s.stream.slug === st.slug; }).length;
      var cap = typeof st.max_workers === 'number' ? st.max_workers : (p.max_workers || 0);
      var scopeText = scope.kind === 'label' ? 'label ' + scope.ref : scope.kind === 'tracker_project' ? 'Linear project' : '';
      return {
        slug: st.slug, name: st.name || st.slug, scope: [scopeText].concat(st.paths || []).filter(Boolean).join(' · ') || 'paths only',
        lead: st.lead === 'standing' ? 'own coordinator' : st.lead === 'on_demand' ? 'lead on demand' : 'project coordinator',
        counts: workCounts(counts[st.slug]) || workCounts({ counts: {} }), used: used, cap: cap,
      };
    });
  }

  // dayKey is a time's day (YYYY-MM-DD) in a time zone, the console's time_zone, so that "today" is the budget guard's.
  function dayKey(ms, zone) {
    var f;
    try { f = new Intl.DateTimeFormat('en-CA', { timeZone: zone || undefined, year: 'numeric', month: '2-digit', day: '2-digit' }); } catch (e) { f = new Intl.DateTimeFormat('en-CA', { year: 'numeric', month: '2-digit', day: '2-digit' }); }
    return f.format(new Date(ms));
  }
  // spend is the 7-day stats read as days: the week's total, each of the last 7 days split by provider (oldest first,
  // today last), and today's estimate. stats: GET /v1/stats/projects/{id}?range=7d.
  function spend(stats, zone, now) {
    var u = stats && stats.usage;
    var week = u && u.totals && typeof u.totals.cost_usd === 'number' ? u.totals.cost_usd : null;
    var keys = [];
    var today = new Date(dayKey(now, zone) + 'T12:00:00Z');
    for (var i = 6; i >= 0; i--) {
      var date = new Date(today);
      date.setUTCDate(today.getUTCDate() - i);
      keys.push(date.toISOString().slice(0, 10));
    }
    var days = {};
    keys.forEach(function (k) { days[k] = { key: k, claude: 0, codex: 0, total: 0 }; });
    ((u && u.cost) || []).forEach(function (series) {
      (series.points || []).forEach(function (pt) {
        var d = days[dayKey(pt[0], zone)];
        var v = Number(pt[1]) || 0;
        if (!d || !v) return;
        if (series.key === 'claude' || series.key === 'codex') d[series.key] += v;
        d.total += v;
      });
    });
    var list = keys.map(function (k) { return days[k]; });
    return { week: week, days: list, today: list[list.length - 1].total, known: !!u };
  }
  // dailyCap is the budget guard's daily cap in US dollars, or null when the guard is off or has none.
  function dailyCap(p) {
    var e = p.economy || {};
    return e.budget_guard && typeof e.daily_spend_cap_usd === 'number' && e.daily_spend_cap_usd > 0 ? e.daily_spend_cap_usd : null;
  }
  // capTone is a meter's colour against its cap: amber from 70%, red from 90%.
  function capTone(used, cap) { return !cap ? '' : used >= cap * 0.9 ? 'bad' : used >= cap * 0.7 ? 'warn' : ''; }
  function spendFacts(p) {
    var e = p.economy || {};
    var model = p.coordinator_model || '';
    return [
      ['Coordinator', model ? model + (p.coordinator_effort ? ' · ' + p.coordinator_effort : '') : 'The provider’s default'],
      ['Workers', capitalise(e.default_tier || 'standard') + ' tier' + ((e.tier_choice || 'coordinator') === 'coordinator' ? ', the coordinator chooses' : '')],
      ['Order', e.bugs_first ? 'Bugs first' : 'The tracker’s order'],
    ];
  }

  function capacityFacts(p) {
    return [
      ['Launches', p.launches_per_hour ? p.launches_per_hour + ' an hour' : 'No hourly limit'],
      ['Idle workers', p.stop_idle_workers_after_minutes ? 'Stopped after ' + p.stop_idle_workers_after_minutes + ' min' : 'Kept'],
      ['Subscription', 'Up to ' + (p.subscription_ceiling_pct || 0) + '% of a window'],
    ];
  }
  // machines are the project's allowed machines, by name, each with its health and the count of the project's live
  // sessions on it.
  function machineChips(p, machines, sessions) {
    var allowed = {};
    (p.allowed_machine_ids || []).forEach(function (id) { allowed[id] = true; });
    var on = {};
    (sessions || []).forEach(function (s) { on[s.machine_id] = (on[s.machine_id] || 0) + 1; });
    return (machines || []).filter(function (m) { return allowed[m.id] && m.status !== 'revoked'; }).map(function (m) {
      var health = (m.health && m.health.state) || 'unknown';
      return { id: m.id, name: m.name, health: health, sessions: on[m.id] || 0 };
    }).sort(function (a, b) { return a.name.localeCompare(b.name); });
  }

  function trackerName(p) { return TRACKERS[p.tracker_kind] || 'No tracker'; }
  function rules(p) {
    var review = p.review_policy === 'reviewer_role' ? 'The reviewer role' : p.review_policy === 'coordinator_chooses' ? 'A reviewer the coordinator chooses' : 'The other provider';
    return [
      ['Autonomy', AUTONOMY[p.autonomy] || p.autonomy],
      ['Merging', p.merge_policy === 'owner' ? 'You merge' : 'The coordinator, after review'],
      ['Reviews', review],
      ['Tracker', trackerName(p)],
    ];
  }

  var X = {
    WORK_ORDER: WORK_ORDER, NEEDS_SHOWN: NEEDS_SHOWN, workCounts: workCounts, workTotal: workTotal, workSegments: workSegments, workWords: workWords,
    tone: tone, needs: needs, needsCounts: needsCounts, waitingThreads: waitingThreads, attentionPages: attentionPages, crew: crew, roleShape: roleShape, roleLine: roleLine, sessionLine: sessionLine, steps: steps,
    contextLevel: contextLevel, streamRows: streamRows, dayKey: dayKey, spend: spend, dailyCap: dailyCap, capTone: capTone, spendFacts: spendFacts,
    capacityFacts: capacityFacts, machineChips: machineChips, rules: rules, money: money,
  };
  if (typeof module !== 'undefined' && module.exports) module.exports = X;
  if (!root.LabUtil || !root.document) { root.LabProjectOverview = { logic: X }; return; }

  var U = root.LabUtil, UI = root.LabUI;
  var h = U.h;
  var SVG = 'http://www.w3.org/2000/svg';

  function svg(tag, attrs) {
    var n = root.document.createElementNS(SVG, tag);
    Object.keys(attrs || {}).forEach(function (k) { n.setAttribute(k, attrs[k]); });
    return n;
  }
  function hexagon(cx, cy, r) {
    var pts = [];
    for (var i = 0; i < 6; i++) { var a = Math.PI / 3 * i - Math.PI / 2; pts.push((cx + r * Math.cos(a)).toFixed(2) + ',' + (cy + r * Math.sin(a)).toFixed(2)); }
    return pts.join(' ');
  }
  // mark is a session's or a role's sign: its role's shape in the project's colour on a tint of it, with a dot of its
  // state's colour at the corner ('' for a ghost, which has none).
  function mark(p, shape, state, size) {
    var node = paint(h('span', { class: 'pmark pmark-' + (size || 'md') + (state === 'ghost' ? ' ghost' : ''), 'aria-hidden': 'true', 'data-shape': shape }), p);
    if (state && state !== 'ghost') node.setAttribute('data-state', state);
    var s = svg('svg', { viewBox: '0 0 24 24', class: 'pmark-shape' });
    if (shape === 'coordinator') {
      s.appendChild(svg('circle', { cx: '12', cy: '12', r: '7', fill: 'none', 'stroke-width': '1.8' }));
      s.appendChild(svg('circle', { cx: '12', cy: '12', r: '3', class: 'fill' }));
      s.appendChild(svg('path', { d: 'M12 2.5v3.5M12 18v3.5M2.5 12H6M18 12h3.5', fill: 'none', 'stroke-width': '1.8', 'stroke-linecap': 'round' }));
    } else if (shape === 'reviewer') {
      s.appendChild(svg('polygon', { points: hexagon(12, 12, 6.5), class: 'fill' }));
    } else if (shape === 'planner') {
      s.appendChild(svg('polygon', { points: hexagon(12, 12, 6.5), fill: 'none', 'stroke-width': '2' }));
    } else {
      s.appendChild(svg('circle', { cx: '12', cy: '12', r: '4', class: 'fill' }));
    }
    node.appendChild(s);
    return node;
  }
  // paint gives a node the project's colour variables, as its dot has them.
  function paint(node, p) {
    var dot = UI.projectDot(p);
    ['--proj-h', '--proj-color', '--proj-c', '--proj-bg-c'].forEach(function (k) { var v = dot.style.getPropertyValue(k); if (v) node.style.setProperty(k, v); });
    return node;
  }
  // sized sets one style property through the CSSOM: the console's CSP refuses style attributes.
  function sized(node, prop, value) { node.style[prop] = value; return node; }

  function meter(used, total, opts) {
    opts = opts || {};
    var pct = total ? Math.min(100, Math.round(used / total * 100)) : 0;
    return h('span', { class: 'pmeter' + (opts.tone ? ' ' + opts.tone : '') + (opts.big ? ' big' : ''), role: 'meter', 'aria-valuemin': '0',
      'aria-valuemax': String(total || 0), 'aria-valuenow': String(Math.min(used, total || used)), 'aria-label': opts.label || '' },
    sized(h('span', { class: 'pmeter-fill' }), 'width', pct + '%'));
  }
  function workBar(counts, big) {
    var segs = workSegments(counts);
    var bar = h('span', { class: 'pworkbar' + (big ? ' big' : '') + (segs.length ? '' : ' empty'), role: 'img', 'aria-label': workWords(counts) });
    segs.forEach(function (s) { bar.appendChild(sized(h('span', { class: 'pwb pwb-' + s.key, title: s.n + ' ' + s.words }), 'flexGrow', String(s.n))); });
    return bar;
  }
  function facts(list) {
    return h('dl', { class: 'pfacts' }, list.map(function (f) { return [h('dt', { text: f[0] }), h('dd', null, f[1])]; }));
  }
  function itemChip(ref) { return h('span', { class: 'pitem', title: 'Work item ' + ref }, h('span', { class: 'pitem-box', 'aria-hidden': 'true' }), h('span', { text: ref })); }
  function ago(ms, now) { if (!ms) return ''; var a = U.ago(ms, now); return a === 'now' ? 'now' : a + ' ago'; }
  function within(ms, now) {
    var left = ms - now;
    if (left <= 0) return 'now';
    var m = Math.floor(left / 60000);
    return m < 60 ? 'in ' + Math.max(1, m) + 'm' : m < 1440 ? 'in ' + Math.floor(m / 60) + 'h' : 'in ' + Math.floor(m / 1440) + 'd';
  }

  // overview draws the Overview: d is the page's data ({project, ctx, sessions, approvals, queue, summary, events,
  // requests, threads, stats, zone, now}); act: {pick(tab), setupRoles(), startCoordinator(restart), message(), resume(),
  // reload()}.
  function overview(d, act) {
    var PP = root.LabProjectPage;
    var section = PP.section;
    var p = d.project, now = d.now || Date.now();
    var base = '#/projects/' + encodeURIComponent(p.id);
    function tabLink(key, text, label) {
      return h('button', { type: 'button', class: 'psec-link', 'aria-label': label || text, onclick: function () { act.pick(key); } }, text);
    }

    // --- Needs you ---
    function needsSection() {
      var rows = needs(d);
      if (!rows.length) {
        return section('Needs you', null, null, h('div', { class: 'pcalm' }, h('span', { class: 'pcalm-check' }, UI.icon('approvals')),
          h('div', null, h('strong', { text: 'Nothing waits for you' }), h('span', { class: 'sub', text: 'Decisions, questions and held launches of ' + (p.name || p.slug) + ' show here first.' }))), 'pneeds calm');
      }
      var c = needsCounts(rows);
      var links = h('span', { class: 'psec-links' },
        c.requests ? h('a', { class: 'psec-link', href: '#/approvals', 'aria-label': 'Requests at you: ' + c.requests }, 'Requests (' + c.requests + ')') : null,
        c.approvals ? tabLink('approvals', 'Approvals (' + c.approvals + ')') : null, c.inbox ? tabLink('inbox', 'Inbox (' + c.inbox + ')') : null);
      var list = h('div', { class: 'pneeds-list' }, rows.slice(0, NEEDS_SHOWN).map(needRow));
      if (rows.length > NEEDS_SHOWN) {
        var rest = rows.slice(NEEDS_SHOWN), more = '+ ' + rest.length + ' more';
        var where = rest.some(function (r) { return r.kind === 'approval' || r.kind === 'queued'; }) ? 'approvals' : rest.some(function (r) { return r.kind === 'thread'; }) ? 'inbox' : '';
        list.appendChild(where ? tabLink(where, more, 'Show ' + rest.length + ' more') : h('a', { class: 'psec-link', href: '#/approvals' }, more));
      }
      return section('Needs you', plural(rows.length, 'item'), links, list, 'pneeds');
    }
    // senderShape is a message's sender's mark: its session's role, the coordinator's when it is the project's.
    function senderShape(from) {
      if (from.id && from.id === p.coordinator_lane_id) return 'coordinator';
      var s = (d.sessions || []).filter(function (x) { return x.lane_id === from.id; })[0];
      return roleShape(s ? s.role : from.role);
    }
    function needRow(r) {
      if (r.kind === 'coordinator') {
        return h('div', { class: 'pneed pneed-bad', 'data-need': 'coordinator' }, h('span', { class: 'pneed-icon' }, UI.icon('roles')),
          h('div', { class: 'pneed-main' }, h('strong', { text: 'The project has no coordinator' }), h('span', { class: 'sub', text: 'Nothing is launched or reviewed until one runs.' })),
          h('button', { class: 'btn small primary', type: 'button', text: r.restart ? 'Restart coordinator' : 'Start coordinator', onclick: function () { act.startCoordinator(r.restart); } }));
      }
      if (r.kind === 'request') {
        var q = r.request, a = q.asker || {};
        var asker = a.lane_id ? { lane_id: a.lane_id, handle: a.handle } : null;
        return h('a', { class: 'pneed pneed-request', href: '#/approvals', 'data-need': 'request', 'data-request': q.id },
          h('div', { class: 'pneed-main' },
            h('div', { class: 'pneed-tags' }, h('span', { class: 'preq-kind preq-' + (q.kind || 'decision'), text: REQUEST_KINDS[q.kind] || capitalise(q.kind || 'request') }),
              q.item ? itemChip(q.item) : null, h('span', { class: 'grow' }),
              typeof q.expires_at === 'number' ? h('span', { class: 'pneed-when' + (q.expires_at - now < 3600000 ? ' soon' : ''), title: 'Expires ' + new Date(q.expires_at).toLocaleString() }, UI.icon('schedules'), within(q.expires_at, now)) : null),
            h('strong', { class: 'pneed-title', text: q.question || '' }),
            asker ? h('span', { class: 'pneed-from' }, mark(p, roleShape(a.role), '', 'xs'), h('span', { class: 'mono', text: a.handle || U.shortId(a.lane_id) })) : null));
      }
      if (r.kind === 'approval') {
        var ap = r.approval, req = ap.request || {};
        return h('a', { class: 'pneed', href: base + '?tab=approvals', 'data-need': 'approval' }, h('span', { class: 'pneed-icon' }, UI.icon('launch')),
          h('div', { class: 'pneed-main' }, h('strong', { text: 'A launch waits for your approval' + (req.name ? ': ' + req.name : '') }),
            h('span', { class: 'sub', text: [req.provider ? PROVIDERS[req.provider] || req.provider : '', req.issue_ref || '', 'asked ' + ago(ap.created_at, now)].filter(Boolean).join(' · ') })));
      }
      if (r.kind === 'thread') {
        var t = r.thread, m = t.root || {}, from = m.from || {};
        return h('a', { class: 'pneed pneed-thread', href: '#/threads/' + encodeURIComponent(t.thread_id), 'data-need': 'thread' },
          mark(p, from.kind === 'session' ? senderShape(from) : 'coordinator', '', 'md'),
          h('div', { class: 'pneed-main' },
            h('div', { class: 'pneed-tags' }, h('span', { class: 'mono', text: from.handle || from.name || from.kind || '' }), h('span', { class: 'grow' }), h('span', { class: 'sub', text: ago(t.last_at, now) })),
            h('span', { class: 'pneed-body', text: m.body || '' }),
            h('span', { class: 'pneed-tags' }, m.item ? itemChip(m.item) : null, h('span', { class: 'pwaits', text: t.awaiting > 1 ? t.awaiting + ' wait for you' : 'Waits for you' }))));
      }
      var e = r.entry, reason = ((e.last_reasons || [])[0] || {}).message || 'Queued';
      return h('div', { class: 'pneed', 'data-need': 'queued' }, h('span', { class: 'pneed-icon' }, UI.icon('holding')),
        h('div', { class: 'pneed-main' }, h('strong', { text: 'A launch waits: ' + (e.label || 'a launch') }), h('span', { class: 'sub', text: reason })),
        p.paused ? h('button', { class: 'btn small', type: 'button', text: 'Resume project', onclick: act.resume }) : null);
    }

    // --- Work ---
    function workSection() {
      var counts = workCounts(d.summary && d.summary.summary);
      var href = base + '/work';
      var content = h('div', { class: 'pwork' });
      if (counts) {
        content.appendChild(workBar(counts, true));
        content.appendChild(h('div', { class: 'plegend' }, workSegments(counts).map(function (s) {
          return h('a', { class: 'plegend-item', href: href }, h('span', { class: 'pwb-dot pwb-' + s.key, 'aria-hidden': 'true' }), h('strong', { text: String(s.n) }), ' ' + s.words);
        })));
      } else {
        content.appendChild(h('p', { class: 'note', text: p.tracker_kind && p.tracker_kind !== 'none' ? 'The tracker has not been read yet. Open Work to read it.' : 'No tracker: connect one in Settings to see the work here.' }));
      }
      var rows = streamRows(p, d.summary, d.sessions);
      if (rows.length) {
        content.appendChild(h('div', { class: 'pstreams' }, h('h3', { class: 'plabel', text: 'Streams' }), rows.map(function (st) {
          return h('div', { class: 'pstream', 'data-stream': st.slug },
            h('div', { class: 'pstream-main' }, h('strong', { text: st.name }), h('span', { class: 'sub mono', text: st.scope })),
            h('span', { class: 'pstream-lead sub', text: st.lead }),
            workBar(st.counts),
            h('span', { class: 'pstream-cap' }, meter(st.used, st.cap, { label: st.name + ': ' + st.used + ' of ' + st.cap + ' workers', tone: st.cap && st.used > st.cap ? 'bad' : '' }), h('span', { class: 'sub', text: st.used + ' / ' + st.cap })));
        })));
      }
      var sub = counts ? plural(workTotal(counts), 'item') + ' · ' + trackerName(p) : trackerName(p);
      return section('Work', sub, h('a', { class: 'psec-link', href: href, 'aria-label': 'Open the Work page' }, 'Open Work ↗'), content, 'pwork-sec');
    }

    // --- Crew ---
    function crewSection() {
      var c = crew(p, d.sessions);
      var list = h('div', { class: 'pcrew' });
      if (c.lead) list.appendChild(member(c.lead, { lead: true }));
      else {
        var manual = p.autonomy === 'manual';
        list.appendChild(h('div', { class: 'pmember lead empty', 'data-crew': 'coordinator' }, mark(p, 'coordinator', 'ghost', 'lg'),
          h('div', { class: 'pmember-main' }, h('div', { class: 'pmember-top' }, h('strong', { text: 'Coordinator' }), h('span', { class: 'sub mono', text: 'coordinator:' + p.slug })),
            h('span', { class: 'sub', text: manual ? 'Manual autonomy: you launch and merge.' : 'Not running. Nothing is launched or reviewed until one runs.' })),
          h('div', { class: 'pmember-side' }), h('div', { class: 'pmember-actions' }, manual ? null : h('button', { class: 'btn small', type: 'button', text: p.coordinator_state === 'ended' && !p.coordinator_adopted ? 'Restart' : 'Start',
            onclick: function () { act.startCoordinator(p.coordinator_state === 'ended' && !p.coordinator_adopted); } }))));
      }
      c.roles.forEach(function (r) {
        if (r.sessions.length) { r.sessions.forEach(function (s) { list.appendChild(member(s, { role: r.role })); }); return; }
        list.appendChild(h('div', { class: 'pmember ghost', 'data-crew': 'role', 'data-role': r.role.slug }, mark(p, roleShape(r.role.slug, r.role.reviews), 'ghost', 'md'),
          h('div', { class: 'pmember-main' }, h('div', { class: 'pmember-top' }, h('strong', { text: r.role.name || r.role.slug }), h('span', { class: 'sub mono', text: r.role.address || '' })),
            h('span', { class: 'sub', text: roleLine(r.role) })),
          h('div', { class: 'pmember-side' }, h('span', { class: 'pstate pstate-off', text: r.role.lifecycle === 'standing' ? 'stopped' : 'on demand' })), h('div', { class: 'pmember-actions' })));
      });
      if (c.workers.length) list.appendChild(h('h3', { class: 'plabel pcrew-sep', text: 'Workers' }));
      c.workers.forEach(function (s) { list.appendChild(member(s, {})); });
      if (c.free || p.paused) {
        var slots = h('span', { class: 'pslots', 'aria-hidden': 'true' });
        for (var i = 0; i < Math.min(c.free, 8); i++) slots.appendChild(h('span', { class: 'pslot' }));
        list.appendChild(h('div', { class: 'pmember slot', 'data-crew': 'free' }, slots,
          h('span', { class: 'sub', text: plural(c.free, 'free worker place') + ' of ' + c.cap + (p.paused ? ' · paused: nothing launches' : '') })));
      }
      var links = h('span', { class: 'psec-links' }, tabLink('sessions', 'All sessions'), h('button', { type: 'button', class: 'psec-link', onclick: act.setupRoles }, 'Roles'));
      return section('Crew', plural((d.sessions || []).length, 'live session'), links, list, 'pcrew-sec');
    }
    function member(s, opts) {
      var st = steps(s), cx = U.contextInfo(s), t = tone(s);
      var name = opts.lead ? 'Coordinator' : opts.role ? (opts.role.name || opts.role.slug) : (s.handle || U.sessionName(s));
      var title = s.work_note || (s.title && s.title !== s.handle ? s.title : '');
      var shape = opts.lead ? 'coordinator' : roleShape(opts.role ? opts.role.slug : s.role, opts.role && opts.role.reviews);
      var actions = h('div', { class: 'pmember-actions' }, opts.lead ? h('button', { class: 'btn small', type: 'button', text: 'Message', 'aria-label': 'Message the coordinator', onclick: act.message }) : null);
      return h('div', { class: 'pmember' + (opts.lead ? ' lead' : ''), 'data-crew': opts.lead ? 'coordinator' : opts.role ? 'role' : 'worker', 'data-lane': s.lane_id },
        mark(p, shape, t, opts.lead ? 'lg' : 'md'),
        h('div', { class: 'pmember-main' },
          h('div', { class: 'pmember-top' },
            h('a', { class: 'pmember-link', href: U.sessionHref(s) }, h('strong', { text: name })),
            opts.lead || opts.role ? h('span', { class: 'sub mono', text: s.handle || '' }) : null,
            s.issue_ref ? itemChip(s.issue_ref) : null),
          title ? h('span', { class: 'pmember-title', text: title }) : null,
          h('span', { class: 'sub', text: sessionLine(s) })),
        h('div', { class: 'pmember-side' },
          h('span', { class: 'pstate pstate-' + t, text: stateWords(s) }),
          st ? h('span', { class: 'pstep', title: s.work_note || '' }, meter(st.done, st.total, { label: 'Step ' + st.words }), h('span', { class: 'sub', text: st.words })) : h('span', { class: 'pstep none' }),
          cx ? h('span', { class: 'pctx pctx-' + contextLevel(cx.pct), title: cx.tip, text: 'ctx ' + cx.pct + '%' }) : h('span', { class: 'pctx none' }),
          h('span', { class: 'sub pmember-ago', text: ago(s.last_activity_at || s.state_at, now) })),
        actions);
    }

    // --- the side column ---
    function capacitySection() {
      var c = crew(p, d.sessions);
      var chips = machineChips(p, d.ctx && d.ctx.machines, d.sessions);
      return section('Capacity', null, h('a', { class: 'psec-link', href: base + '/settings?section=limits', 'aria-label': 'Edit the limits' }, 'Limits'),
        h('div', { class: 'pside-body' },
          h('div', { class: 'pbignum' }, h('strong', { text: String(c.workerCount) }), h('span', { text: ' of ' + plural(c.cap, 'worker') })),
          meter(c.workerCount, c.cap, { big: true, label: 'Workers: ' + c.workerCount + ' of ' + c.cap, tone: c.cap && c.workerCount >= c.cap ? 'warn' : '' }),
          facts(capacityFacts(p)),
          chips.length ? h('div', { class: 'pmachines' }, chips.map(function (m) {
            return h('a', { class: 'pmachine phealth-' + m.health, href: '#/machines/' + encodeURIComponent(m.id), title: m.name + ' · health ' + m.health + ' · ' + plural(m.sessions, 'session') + ' of the project' },
              h('span', { class: 'pmachine-dot', 'aria-hidden': 'true' }), m.name, m.sessions ? h('span', { class: 'pmachine-n', text: String(m.sessions) }) : null);
          })) : h('p', { class: 'note', text: 'No machine may run the project’s sessions.' })), 'pcapacity');
    }
    function spendSection() {
      var sp = spend(d.stats, d.zone, now);
      var cap = dailyCap(p);
      var max = sp.days.reduce(function (a, x) { return Math.max(a, x.total); }, 0);
      var bars = h('span', { class: 'pspark', 'aria-hidden': 'true' }, sp.days.map(function (day, i) {
        var col = h('span', { class: 'pspark-col' + (i === sp.days.length - 1 ? ' today' : ''), title: day.key + ': ' + money(day.total) });
        ['codex', 'claude'].forEach(function (k) { if (day[k] > 0 && max > 0) col.appendChild(sized(h('span', { class: 'pspark-' + k }), 'height', Math.max(3, day[k] / max * 100) + '%')); });
        return col;
      }));
      var guard = cap ? h('div', { class: 'pguard' },
        h('div', { class: 'prow-between' }, h('span', { class: 'plabel', text: 'Today' }), h('span', { class: 'sub', text: money(sp.today) + ' of ' + money(cap) + ' cap' })),
        meter(sp.today, cap, { tone: capTone(sp.today, cap), label: 'Today’s estimate: ' + money(sp.today) + ' of the ' + money(cap) + ' daily cap' }),
        sp.today >= cap ? h('p', { class: 'sub pguard-held', text: 'At the cap: coordinator launches wait until midnight.' }) : null)
        : h('p', { class: 'note', text: 'No daily cap. ' + ((p.economy || {}).budget_guard ? 'The budget guard has no cap.' : 'The budget guard is off.') });
      return section('Spend', 'API-equivalent, estimate', h('a', { class: 'psec-link', href: '#/usage?project=' + encodeURIComponent(p.slug), 'aria-label': 'Open in Usage' }, 'Usage'),
        h('div', { class: 'pside-body' },
          h('div', { class: 'prow-between' }, h('div', { class: 'pbignum' }, h('strong', { text: sp.week === null ? '—' : money(sp.week) }), h('span', { text: ' in 7 days' })), bars),
          h('div', { class: 'pspark-legend' }, h('span', null, h('i', { class: 'pspark-claude' }), 'Claude Code'), h('span', null, h('i', { class: 'pspark-codex' }), 'Codex')),
          guard, facts(spendFacts(p))), 'pspend');
    }
    function rulesSection() {
      return section('Rules', null, h('a', { class: 'psec-link', href: base + '/settings?section=autonomy', 'aria-label': 'Edit the rules' }, 'Edit'), facts(rules(p)), 'prules');
    }
    function recentSection() {
      var list = PP.logic.history(d.events, RECENT);
      return section('Recent', null, tabLink('activity', 'Activity', 'Open Activity'),
        list.length ? h('ol', { class: 'ptimeline' }, list.map(function (e) {
          var at = e.occurred_at || e.recorded_at;
          return h('li', null, h('span', { class: 'ptl-dot', 'aria-hidden': 'true' }), h('span', { class: 'ptl-text', text: PP.logic.eventText(e) }),
            h('time', { class: 'sub', datetime: at ? new Date(at).toISOString() : '', text: ago(at, now) }));
        })) : h('p', { class: 'note', text: 'No event yet.' }), 'precent');
    }

    return h('div', { class: 'poverview' },
      h('div', { class: 'pov-main' }, needsSection(), workSection(), crewSection()),
      h('aside', { class: 'pov-side', 'aria-label': 'Capacity, spend and rules' }, capacitySection(), spendSection(), rulesSection(), recentSection()));
  }

  root.LabProjectOverview = { logic: X, overview: overview, mark: mark };
})(typeof window !== 'undefined' ? window : globalThis);
