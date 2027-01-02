// A project's page frame (console-api.md, "Projects in the UI"; coordinators.md, "The project page"): the header with
// the project's state in one line, Pause or Resume, Launch a worker and a menu; the tab bar under it, sticky and
// addressed by ?tab=; and the Activity and Setup tabs. The first half is the logic that node tests; the second draws.
// Every text from the project goes into the page as text, never as markup.
(function (root) {
  'use strict';

  // TABS is the tab bar, in order. A tab is drawn by the page; a link opens a page of its own. A new tab is one entry.
  var TABS = [
    { key: 'overview', label: 'Overview' },
    { key: 'sessions', label: 'Sessions' },
    { key: 'inbox', label: 'Inbox' },
    { key: 'approvals', label: 'Approvals' },
    { key: 'files', label: 'Files' },
    { key: 'work', label: 'Work', link: true },
    { key: 'activity', label: 'Activity' },
    { key: 'setup', label: 'Setup' },
  ];
  var DEFAULT_TAB = 'overview';
  var TAB_KEY = 'lab-ui-project-tab';
  var AUTONOMY = { manual: 'Manual', supervised: 'Supervised', autonomous: 'Autonomous' };
  var PROVIDERS = { claude: 'Claude Code', codex: 'Codex', other: 'The other provider', random: 'Random' };
  var HISTORY_LIMIT = 40;

  function isTab(key) { return TABS.some(function (t) { return t.key === key && !t.link; }); }

  // tabOf is the tab a page opens on: the address's ?tab=, else the one the browser last showed for this project, else
  // Overview. Work is a page of its own, never a tab the page opens on.
  function tabOf(query, kept) {
    if (query && isTab(query.tab)) return query.tab;
    if (isTab(kept)) return kept;
    return DEFAULT_TAB;
  }
  function tabStoreKey(projectId) { return TAB_KEY + ':' + projectId; }

  // tabHash is a tab's address. Overview is the project's own address; Files keeps the place it shows.
  function tabHash(projectId, key) {
    var base = '#/projects/' + encodeURIComponent(projectId);
    return key === DEFAULT_TAB ? base : base + '?tab=' + key;
  }

  function plural(n, one, many) { return n + ' ' + (n === 1 ? one : (many || one + 's')); }

  // money is an estimate in dollars: $412, $1.8k, $18k.
  function money(n) {
    n = Number(n) || 0;
    if (n >= 10000) return '$' + Math.round(n / 1000) + 'k';
    if (n >= 1000) return '$' + (n / 1000).toFixed(1).replace(/\.0$/, '') + 'k';
    return '$' + Math.round(n);
  }

  // stateLine is the header's one line: the coordinator, the workers against the cap, the work, and the week's
  // API-equivalent estimate. Parts it has no read for are left out.
  function stateLine(p, sessions, work, weekCost) {
    var parts = [];
    var c = (sessions || []).filter(function (s) { return s.lane_id && s.lane_id === p.coordinator_lane_id; })[0];
    if (c) parts.push('Coordinator ' + String(c.state || '').replace(/_/g, ' ') + (c.machine_name ? ' on ' + c.machine_name : ''));
    else if (p.autonomy === 'manual') parts.push('You coordinate');
    else parts.push('No coordinator');
    var workers = (sessions || []).filter(function (s) { return s.role === 'worker'; });
    var working = workers.filter(function (s) { return s.state === 'working'; }).length;
    parts.push(workers.length + ' of ' + plural(p.max_workers || 0, 'worker') + (working ? ', ' + working + ' working' : ''));
    if (work) parts.push(work);
    if (typeof weekCost === 'number') parts.push(money(weekCost) + ' this week');
    return parts.join(' · ');
  }

  // weekCost is the 7-day range's API-equivalent total from GET /v1/stats/projects/{id}?range=7d, or null.
  function weekCost(stats) {
    var t = stats && stats.usage && stats.usage.totals;
    return t && typeof t.cost_usd === 'number' ? t.cost_usd : null;
  }

  // eventText says a project's event in the owner's words.
  var EVENT_WORDS = {
    'project.created': 'created the project', 'project.updated': 'changed the settings', 'project.paused': 'paused the project',
    'project.resumed': 'resumed the project', 'project.autonomy_changed': 'changed the autonomy', 'project.workers_stopped': 'stopped the workers',
    'folder.created': 'added a folder', 'folder.updated': 'changed a folder', 'folder.deleted': 'removed a folder',
    'role.created': 'added a role', 'role.updated': 'changed a role', 'role.deleted': 'removed a role',
    'stream.created': 'added a stream', 'stream.updated': 'changed a stream', 'stream.deleted': 'removed a stream',
  };
  function actorText(e) {
    var k = e && e.actor && e.actor.kind;
    return k === 'owner' ? 'You' : k === 'session' ? 'A session' : 'The console';
  }
  function eventText(e) {
    var d = (e && e.data) || {};
    var t = (e && e.type) || '';
    var words = EVENT_WORDS[t] ? actorText(e) + ' ' + EVENT_WORDS[t] : actorText(e) + ': ' + t.replace(/[._]/g, ' ');
    return words + (d.from !== undefined && d.to !== undefined && d.from !== null && d.to !== null ? ': ' + d.from + ' → ' + d.to : '');
  }
  // history is the last events, newest first.
  function history(events, limit) { return (events || []).slice(-(limit || HISTORY_LIMIT)).reverse(); }

  // checkoutTone is a checkout's state as the matrix marks it: ready, missing, warn (there but not the repository or
  // another remote) or unknown (not reported yet).
  function checkoutTone(state) {
    if (state === 'ready') return 'ready';
    if (state === 'missing') return 'missing';
    if (state === 'not_repository' || state === 'different_remote') return 'warn';
    return 'unknown';
  }
  var CHECKOUT_WORDS = { ready: 'checked out', missing: 'missing', not_repository: 'not a Git repository', different_remote: 'another remote', unknown: 'not reported yet' };

  // checkoutMatrix is the project's repositories against the machines that are not revoked, from each repository's
  // machines (console-api.md, the project's repositories): a cell per machine, with its path and state.
  function checkoutMatrix(p, machines) {
    var names = {};
    (machines || []).filter(function (m) { return m.status !== 'revoked'; }).forEach(function (m) { names[m.name] = m.id; });
    (p.repositories || []).forEach(function (r) { (r.machines || []).forEach(function (m) { if (m.machine && !(m.machine in names)) names[m.machine] = m.machine_id; }); });
    var cols = Object.keys(names).sort().map(function (n) { return { name: n, id: names[n] }; });
    var rows = (p.repositories || []).map(function (r) {
      var by = {};
      (r.machines || []).forEach(function (m) { by[m.machine] = m; });
      return { slug: r.slug, name: r.name || r.slug, home: !!r.home, cells: cols.map(function (c) {
        var m = by[c.name];
        var state = m ? m.state || 'unknown' : 'unknown';
        return { machine: c.name, machine_id: c.id, path: m ? m.path || '' : '', state: state, tone: m ? checkoutTone(state) : 'none',
          words: m ? CHECKOUT_WORDS[state] || state.replace(/_/g, ' ') : 'not known' };
      }) };
    });
    return { machines: cols, rows: rows };
  }

  function trackerText(p) {
    var k = p.tracker_kind, ref = p.tracker_ref || '';
    if (k === 'beads') return 'Beads · ' + (ref === '.beads' ? 'the checkout’s .beads' : ref);
    if (k === 'files') return 'Task files · ' + ref;
    if (k === 'github') return 'GitHub · ' + ref;
    if (k === 'gitlab') return 'GitLab · ' + ref;
    if (k === 'linear') return 'Linear · ' + ((p.tracker_config || {}).scope === 'mine' ? 'My projects' : ref || 'Selected projects');
    if (k === 'youtrack') return 'YouTrack · ' + ref;
    if (k === 'jira') return 'Jira · ' + ref;
    return 'None';
  }
  function reviewText(policy) {
    return policy === 'reviewer_role' ? 'The reviewer role' : policy === 'coordinator_chooses' ? 'A reviewer the coordinator chooses' : 'The other provider';
  }
  function minutes(n) { return n ? plural(n, 'minute') : 'Never'; }
  function economyValue(p, k, fallback) {
    var e = p.economy || {}, d = p.economy_defaults || {};
    if (e[k] !== undefined && e[k] !== null) return e[k];
    if (d[k] !== undefined && d[k] !== null) return d[k];
    return fallback;
  }
  function capitalise(s) { s = String(s || ''); return s.charAt(0).toUpperCase() + s.slice(1); }

  // setupCards is every section of the project's Settings, in the settings page's order after Repositories and
  // Folders (which the matrix shows), each with its facts: [label, text]. A card links to its section.
  function setupCards(p, machines, notifications) {
    var byId = {};
    (machines || []).forEach(function (m) { byId[m.id] = m.name; });
    var allowed = (p.allowed_machines && p.allowed_machines.length ? p.allowed_machines : (p.allowed_machine_ids || []).map(function (id) { return byId[id] || id; }));
    var guard = economyValue(p, 'budget_guard', false);
    var cap = economyValue(p, 'daily_spend_cap_usd', null);
    var streams = p.streams || [];
    return [
      { id: 'general', title: 'General', facts: [['Name', p.name || p.slug], ['Colour', ''], ['Home', p.home_repository || 'None'], ['Goal', p.coordinator_brief || 'Not set']] },
      { id: 'autonomy', title: 'Autonomy and merging', facts: [['Autonomy', AUTONOMY[p.autonomy] || p.autonomy], ['Merging', p.merge_policy === 'owner' ? 'You merge' : 'The coordinator, after review'], ['Review', reviewText(p.review_policy)]] },
      { id: 'limits', title: 'Limits and machines', facts: [['Workers', 'At most ' + (p.max_workers || 0)], ['Launches', p.launches_per_hour ? p.launches_per_hour + ' an hour' : 'No limit'],
        ['Idle stop', minutes(p.stop_idle_workers_after_minutes)], ['Machines', allowed.length ? allowed.join(', ') : 'None'], ['Ceiling', (p.subscription_ceiling_pct || 0) + '%']] },
      { id: 'coordinator', title: 'Coordinator', facts: [['Provider', PROVIDERS[p.coordinator_provider] || 'Not set'], ['Machine', p.coordinator_machine || 'Any allowed'],
        ['Model', p.coordinator_model || 'Default'], ['Resume', p.coordinator_restart_resume ? 'On restart' : 'Fresh start']] },
      { id: 'economy', title: 'Models and tiers', facts: [['Default tier', capitalise(economyValue(p, 'default_tier', 'standard'))],
        ['Tier chosen by', economyValue(p, 'tier_choice', 'coordinator') === 'owner' ? 'You' : capitalise(String(economyValue(p, 'tier_choice', 'coordinator')).replace(/_/g, ' '))],
        ['Budget guard', guard ? (typeof cap === 'number' && cap > 0 ? 'On · ' + money(cap) + ' a day' : 'On') : 'Off'],
        ['Escalation', capitalise(String(economyValue(p, 'escalation', 'coordinator')).replace(/_/g, ' '))]] },
      { id: 'workers', title: 'Workers', facts: [['Claude', p.claude_permission_mode || 'default'], ['Codex', p.codex_permission_mode || 'default'], ['Own worktrees', p.trust_own_worktrees ? 'Trusted' : 'Asked']] },
      { id: 'tracker', title: 'Tracker', facts: [['Tracker', trackerText(p)], p.tracker_kind && p.tracker_kind !== 'none' ? ['Machine', p.tracker_machine || 'The default'] : null].filter(Boolean) },
      { id: 'work', title: 'Work', facts: [['Done kept', p.done_keep_days ? plural(p.done_keep_days, 'day') : 'Always'], ['At most', p.done_max_items ? plural(p.done_max_items, 'done item') : 'No limit']] },
      { id: 'streams', title: 'Streams', facts: [['Streams', streams.length ? streams.map(function (s) { return s.name || s.slug; }).join(', ') : 'One stream'], ['Leads', p.leads_allowed ? 'Up to ' + (p.max_leads || 0) : 'Not allowed']] },
      { id: 'memory', title: 'Memory', facts: [['Memory', p.memory_kind === 'engram' ? 'Engram · ' + (p.memory_ref || p.slug) : 'None']] },
      { id: 'notifications', title: 'Notifications', facts: [['Alerts', notifications || 'The console’s defaults']] },
    ];
  }

  var X = {
    TABS: TABS, DEFAULT_TAB: DEFAULT_TAB, isTab: isTab, tabOf: tabOf, tabStoreKey: tabStoreKey, tabHash: tabHash,
    money: money, stateLine: stateLine, weekCost: weekCost, eventText: eventText, history: history,
    checkoutTone: checkoutTone, checkoutMatrix: checkoutMatrix, setupCards: setupCards, trackerText: trackerText,
  };
  if (typeof module !== 'undefined' && module.exports) module.exports = X;
  if (!root.LabUtil || !root.document) { root.LabProjectPage = { logic: X }; return; }

  var U = root.LabUtil, UI = root.LabUI;
  var h = U.h;

  function keptTab(projectId) { try { return root.localStorage.getItem(tabStoreKey(projectId)) || ''; } catch (e) { return ''; } }
  function keepTab(projectId, key) { try { root.localStorage.setItem(tabStoreKey(projectId), key); } catch (e) { /* private mode */ } }

  // header draws the project's header: crumbs, dot, name, autonomy and Paused, the state line, and the actions.
  // opts: line (text), onPause, onResume, onLaunch, onStop.
  function header(p, opts) {
    var settings = '#/projects/' + encodeURIComponent(p.id) + '/settings';
    var more = h('button', { type: 'button', class: 'btn icon-btn phead-more', 'aria-label': 'More actions', title: 'More actions', 'aria-haspopup': 'dialog' }, UI.icon('more'));
    more.addEventListener('click', function () {
      var dlg = UI.sheet('Project', h('div', { class: 'sheet-menu' }, h('nav', { class: 'sheet-list', 'aria-label': 'Project actions' },
        h('a', { class: 'sheet-item', href: settings }, UI.icon('settings'), 'Settings'),
        h('a', { class: 'sheet-item', href: '#/usage?project=' + encodeURIComponent(p.slug) }, UI.icon('usage'), 'Open in Usage'),
        h('button', { type: 'button', class: 'sheet-item danger-text', onclick: function () { dlg.close(); opts.onStop(); } }, UI.icon('stop'), 'Stop workers'))));
    });
    var pause = p.paused
      ? h('button', { class: 'btn phead-pause', type: 'button', 'aria-label': 'Resume', title: 'Resume the project', onclick: opts.onResume }, UI.icon('play'), h('span', { class: 'phead-label', text: 'Resume' }))
      : h('button', { class: 'btn phead-pause', type: 'button', 'aria-label': 'Pause', title: 'Pause the project', onclick: opts.onPause }, UI.icon('pause'), h('span', { class: 'phead-label', text: 'Pause' }));
    var launch = h('button', { class: 'btn primary phead-launch', type: 'button', 'aria-label': 'Launch a worker', onclick: opts.onLaunch },
      UI.icon('launch'), h('span', { class: 'phead-label-long', text: 'Launch a worker' }), h('span', { class: 'phead-label-short', 'aria-hidden': 'true', text: 'Launch' }));
    return h('div', { class: 'phead' },
      h('div', { class: 'phead-main' },
        h('p', { class: 'crumbs' }, UI.link('#/projects', 'Projects'), ' / ', p.slug),
        h('div', { class: 'phead-title' }, UI.projectDot(p), h('h1', { text: p.name || p.slug }),
          h('span', { class: 'ptag ptag-' + p.autonomy, text: AUTONOMY[p.autonomy] || p.autonomy }),
          p.paused ? h('span', { class: 'ptag ptag-paused' }, UI.icon('pause'), 'Paused') : null),
        h('p', { class: 'phead-line', text: opts.line || '' })),
      h('div', { class: 'phead-actions' }, pause, launch, more));
  }

  // tabBar is the sticky bar of tabs. onPick(key) is called for a tab; counts: {key: {n, hot}}.
  function tabBar(p, onPick) {
    var node = h('nav', { class: 'project-tabs', role: 'tablist', 'aria-label': 'Project' });
    var buttons = {};
    TABS.forEach(function (t) {
      var attrs = { class: 'project-tab', 'data-tab': t.key };
      if (t.link) {
        node.appendChild(h('a', Object.assign(attrs, { href: '#/projects/' + encodeURIComponent(p.id) + '/work' }), h('span', { text: t.label }), h('span', { class: 'project-tab-out', 'aria-hidden': 'true', text: '↗' })));
        return;
      }
      var count = h('span', { class: 'project-tab-count hidden' });
      var b = h('button', Object.assign(attrs, { type: 'button', role: 'tab', id: 'project-tab-' + t.key, 'aria-selected': 'false', 'aria-controls': 'project-tab-panel', tabindex: '-1' }), h('span', { text: t.label }), count);
      b.addEventListener('click', function () { onPick(t.key); });
      buttons[t.key] = { node: b, count: count };
      node.appendChild(b);
    });
    // Arrow keys move between the tabs (WAI-ARIA tabs pattern); Home and End go to the first and last.
    node.addEventListener('keydown', function (e) {
      var keys = Object.keys(buttons);
      var at = keys.indexOf((e.target.getAttribute && e.target.getAttribute('data-tab')) || '');
      if (at < 0) return;
      var to = e.key === 'ArrowRight' ? (at + 1) % keys.length : e.key === 'ArrowLeft' ? (at - 1 + keys.length) % keys.length : e.key === 'Home' ? 0 : e.key === 'End' ? keys.length - 1 : -1;
      if (to < 0) return;
      e.preventDefault();
      buttons[keys[to]].node.focus();
      onPick(keys[to]);
    });
    return {
      node: node,
      select: function (key, smooth) {
        Object.keys(buttons).forEach(function (k) {
          buttons[k].node.setAttribute('aria-selected', String(k === key));
          buttons[k].node.setAttribute('tabindex', k === key ? '0' : '-1');
        });
        var sel = buttons[key] && buttons[key].node;
        // The chosen tab stays in view in a bar that scrolls sideways, without scrolling the page.
        if (sel && node.scrollWidth > node.clientWidth && node.scrollTo) node.scrollTo({ left: Math.max(0, sel.offsetLeft - (node.clientWidth - sel.offsetWidth) / 2), behavior: smooth ? 'smooth' : 'auto' });
      },
      counts: function (counts) {
        Object.keys(buttons).forEach(function (k) {
          var c = counts[k], el = buttons[k].count;
          el.textContent = c && c.n ? String(c.n) : '';
          el.classList.toggle('hidden', !(c && c.n));
          el.classList.toggle('hot', !!(c && c.n && c.hot));
          buttons[k].node.setAttribute('aria-label', TABS.filter(function (t) { return t.key === k; })[0].label + (c && c.n ? ', ' + c.n + (c.hot ? ' waiting' : '') : ''));
        });
      },
    };
  }

  function section(title, sub, action, content, cls) {
    return h('section', { class: 'psec' + (cls ? ' ' + cls : '') },
      h('header', { class: 'psec-head' }, h('h2', { text: title }), sub ? h('span', { class: 'psec-sub', text: sub }) : null, h('span', { class: 'grow' }), action || null),
      content);
  }

  // activityHistory is the History section: the last events as a timeline in the owner's words with their time.
  function activityHistory(events) {
    var list = history(events);
    return section('History', list.length ? (events.length > list.length ? 'The last ' + list.length + ' of ' + events.length + ' events' : plural(list.length, 'event')) : null, null,
      list.length ? h('ol', { class: 'ptimeline' }, list.map(function (e) {
        var at = e.occurred_at || e.recorded_at;
        return h('li', null, h('span', { class: 'ptl-dot', 'aria-hidden': 'true' }), h('span', { class: 'ptl-text', text: eventText(e) }),
          h('time', { class: 'sub', datetime: at ? new Date(at).toISOString() : '', title: at ? new Date(at).toLocaleString() : '', text: at ? U.clock(at) : '' }));
      })) : h('p', { class: 'note', text: 'No event yet.' }), 'phistory');
  }

  // setup draws the Setup tab: the repositories and checkouts matrix with the folders, then a card per section.
  // openFiles({machine, root, path}) opens the Files tab at a place.
  function setup(p, machines, openFiles) {
    var base = '#/projects/' + encodeURIComponent(p.id) + '/settings?section=';
    var m = checkoutMatrix(p, machines);
    var table = m.rows.length ? h('table', { class: 'pcheckouts' },
      h('caption', { class: 'sr-only', text: 'Where each repository is checked out, by machine' }),
      h('thead', null, h('tr', null, h('th', { scope: 'col', text: 'Repository' }), m.machines.map(function (c) { return h('th', { scope: 'col', class: 'mono', text: c.name }); }))),
      h('tbody', null, m.rows.map(function (r) {
        return h('tr', { 'data-repository': r.slug }, h('th', { scope: 'row' }, h('span', { class: 'mono', text: r.slug }), r.home ? h('span', { class: 'ptag', text: 'home' }) : null),
          r.cells.map(function (c) {
            var label = r.slug + ' on ' + c.machine + ': ' + c.words + (c.path ? ' · ' + c.path : '');
            var glyph = c.tone === 'ready' ? '✓' : c.tone === 'missing' ? '—' : c.tone === 'warn' ? '!' : '·';
            var mark = c.tone === 'ready' || c.tone === 'warn'
              ? h('button', { type: 'button', class: 'pco pco-' + c.tone, 'aria-label': 'Browse ' + label, title: label, onclick: function () { openFiles({ machine: c.machine_id, root: r.slug, path: '' }); } }, glyph)
              : h('span', { class: 'pco pco-' + c.tone, role: 'img', 'aria-label': label, title: label, text: glyph });
            return h('td', { 'data-machine': c.machine, 'data-state': c.state }, mark);
          }));
      }))) : h('p', { class: 'note', text: 'No repositories yet.' });
    var folders = (p.folders || []).length ? h('ul', { class: 'pfolders' }, p.folders.map(function (f) {
      var paths = f.paths || [];
      return h('li', { class: 'pfolder', 'data-folder': f.slug }, UI.icon('files'),
        h('span', { class: 'pfolder-text' }, h('strong', { text: f.name || f.slug }), h('span', { class: 'sub', text: f.access + ' · ' + plural(paths.length, 'machine') })),
        paths.length ? h('span', { class: 'pfolder-paths' }, paths.map(function (path) {
          var name = path.machine || U.shortId(path.machine_id);
          return h('button', { type: 'button', class: 'pfolder-path', title: path.path, 'aria-label': 'Browse ' + (f.name || f.slug) + ' on ' + name, onclick: function () { openFiles({ machine: path.machine_id, root: f.slug, path: '' }); } }, name);
        })) : null);
    })) : null;
    var repos = section('Repositories and checkouts', plural((p.repositories || []).length, 'repository', 'repositories') + ' · ' + plural((p.folders || []).length, 'folder'),
      h('a', { class: 'psec-link', href: base + 'repositories', 'aria-label': 'Edit repositories', text: 'Edit' }),
      h('div', null, h('div', { class: 'pscroll-x' }, table), folders,
        h('p', { class: 'psetup-folders-edit' }, h('a', { class: 'psec-link', href: base + 'folders', 'aria-label': 'Edit folders', text: (p.folders || []).length ? 'Edit folders' : 'No folders yet. Add one in Settings' }))), 'psetup-repos');
    var cards = setupCards(p, machines, root.LabNotifications ? root.LabNotifications.summary(p.id, true) : '');
    return h('div', { class: 'psetup' }, repos, h('div', { class: 'psetup-grid' }, cards.map(function (c) {
      return h('a', { class: 'psetup-card', href: base + c.id, 'data-section': c.id, 'aria-label': c.title + ': edit in Settings' },
        h('header', null, h('strong', { text: c.title }), h('span', { class: 'psetup-edit', 'aria-hidden': 'true' }, UI.icon('edit'), 'Edit')),
        h('dl', { class: 'pfacts' }, c.facts.map(function (f) {
          var value = f[0] === 'Colour'
            ? h('span', { class: 'color-fact' }, UI.projectDot(p), UI.projectColor(p) || 'Automatic')
            : f[0] === 'Goal' ? h('span', { class: 'pclamp', text: f[1] }) : f[1];
          return [h('dt', { text: f[0] }), h('dd', null, value)];
        })));
    })));
  }

  root.LabProjectPage = { logic: X, header: header, tabBar: tabBar, section: section, activityHistory: activityHistory, setup: setup, keptTab: keptTab, keepTab: keepTab };
})(typeof window !== 'undefined' ? window : globalThis);
