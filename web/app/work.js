// The Work view (work.md, "The Work view"; console-api.md, "Work in the UI"): a project's tracker, read by the tracker
// machine's atcd while the tab is shown, as a board and a list, with the ready queue, filters, the sessions on each item
// and an item's detail; and the one line of a project's work on the project list. The first half is the logic that
// node tests (filters, sorting, columns, the ready queue, the texts); the second draws the panel. Text from a tracker
// goes into the page as text, and an item's body through markdown.js, never as markup.
(function (root) {
  'use strict';

  var STATES = [['backlog', 'Backlog'], ['todo', 'To do'], ['in_progress', 'In progress'], ['in_review', 'In review'],
    ['blocked', 'Blocked'], ['done', 'Done'], ['canceled', 'Canceled'], ['unknown', 'Unknown']];
  var STATE_NAME = {};
  STATES.forEach(function (s) { STATE_NAME[s[0]] = s[1]; });
  var STATE_KIND = { backlog: 'dim', todo: 'muted', in_progress: 'accent', in_review: 'warn', blocked: 'bad', done: 'ok', canceled: 'dim', unknown: 'warn' };
  var PREFS_KEY = 'lab-ui-project-work';
  var DONE_SHOWN = 30;
  var READY_SHOWN = 10;
  var DAY = 86400000;
  var TRACKER_NAME = { none: 'No tracker', beads: 'Beads', files: 'Task files' };

  // What a read's error means to the owner, by code (work.md, "The work relay").
  var ERROR_HELP = {
    bd_missing: 'Install bd on {machine}, or choose another tracker machine.',
    bd_failed: 'bd failed on {machine}.',
    database_not_found: 'No Beads database in the checkout on {machine}: run bd init there, or choose another machine.',
    checkout_missing: 'The console does not know the home repository’s checkout on {machine}: set its checkout path in Repositories.',
    glob_matched_nothing: 'No file matches the tracker’s glob in the checkout on {machine}.',
    file_refused: 'A task file was refused by the path check on {machine}.',
    parse_failed: 'A task file could not be read on {machine}.',
    too_many_files: 'More than 1,000 files match: narrow the glob.',
    no_tracker_machine: 'No machine reads the tracker: choose one in Settings.',
    labd_too_old: 'Upgrade atcd on {machine} to read the tracker.',
    machine_unreachable: '{machine} is not answering: is its atcd running?',
    too_many_relays: '{machine} reads as many trackers as it may: try again shortly.',
  };

  function errorHelp(code, machine) {
    var text = ERROR_HELP[code];
    return text ? text.replace('{machine}', machine || 'the tracker machine') : '';
  }

  function defaultPrefs() { return { mode: '', text: '', state: '', label: '', assignee: '', session: '', ready: false, sort: 'priority', dir: 'asc' }; }

  // loadPrefs reads the filters and the mode from localStorage; anything unreadable is the default.
  function loadPrefs(storage) {
    var p = defaultPrefs();
    try {
      var saved = JSON.parse((storage && storage.getItem(PREFS_KEY)) || '{}');
      Object.keys(p).forEach(function (k) { if (saved[k] !== undefined && typeof saved[k] === typeof p[k]) p[k] = saved[k]; });
    } catch (e) { /* the default */ }
    return p;
  }

  function savePrefs(storage, p) {
    try { if (storage) storage.setItem(PREFS_KEY, JSON.stringify(p)); } catch (e) { /* private mode */ }
  }

  // matches says whether an item passes the filters.
  function matches(item, f) {
    var text = (f.text || '').trim().toLowerCase();
    if (text && (item.id + ' ' + (item.title || '')).toLowerCase().indexOf(text) < 0) return false;
    if (f.state && item.state !== f.state) return false;
    if (f.label && (item.labels || []).indexOf(f.label) < 0) return false;
    if (f.assignee && item.assignee !== f.assignee) return false;
    var n = (item.sessions || []).length;
    if (f.session === 'has' && !n) return false;
    if (f.session === 'none' && n) return false;
    if (f.ready && !item.ready) return false;
    return true;
  }

  function filterItems(items, f) { return (items || []).filter(function (it) { return matches(it, f); }); }

  function prio(it) { return it.priority === undefined || it.priority === null ? 9 : it.priority; }
  function stateRank(s) { for (var i = 0; i < STATES.length; i++) if (STATES[i][0] === s) return i; return STATES.length; }
  function age(it) { return it.created_at || it.updated_at || 0; }

  // sortItems orders items by a key (id, priority, state, updated, session) and a direction.
  function sortItems(items, key, dir) {
    var sign = dir === 'desc' ? -1 : 1;
    var by = {
      id: function (a, b) { return a.id.localeCompare(b.id, undefined, { numeric: true }); },
      priority: function (a, b) { return prio(a) - prio(b) || stateRank(a.state) - stateRank(b.state); },
      state: function (a, b) { return stateRank(a.state) - stateRank(b.state); },
      updated: function (a, b) { return (b.updated_at || 0) - (a.updated_at || 0); },
      session: function (a, b) { return (b.sessions || []).length - (a.sessions || []).length; },
    }[key] || function () { return 0; };
    return items.slice().sort(function (a, b) { return sign * by(a, b) || a.id.localeCompare(b.id, undefined, { numeric: true }); });
  }

  // readyQueue is the ready items by priority, then age, at most 10.
  function readyQueue(items) {
    return (items || []).filter(function (it) { return it.ready; }).sort(function (a, b) {
      return prio(a) - prio(b) || (age(a) || Infinity) - (age(b) || Infinity) || a.id.localeCompare(b.id, undefined, { numeric: true });
    }).slice(0, READY_SHOWN);
  }

  // columns groups items into the board's columns: Backlog to Done, Canceled only when the state filter names it, and
  // Unknown only when an item is. Done keeps what closed in the last 7 days, or what has no close time, the most recent
  // first, at most 30, and counts the rest.
  function columns(items, f, now) {
    var cols = STATES.map(function (s) { return { state: s[0], name: s[1], items: [], more: 0 }; });
    var at = {};
    cols.forEach(function (c) { at[c.state] = c; });
    (items || []).forEach(function (it) { (at[it.state] || at.unknown).items.push(it); });
    var done = at.done;
    done.items = done.items.filter(function (it) { return !it.closed_at || now - it.closed_at <= 7 * DAY; })
      .sort(function (a, b) { return (b.closed_at || b.updated_at || 0) - (a.closed_at || a.updated_at || 0); });
    if (done.items.length > DONE_SHOWN) { done.more = done.items.length - DONE_SHOWN; done.items = done.items.slice(0, DONE_SHOWN); }
    cols.forEach(function (c) { if (c.state !== 'done') c.items = sortItems(c.items, 'priority', 'asc'); });
    return cols.filter(function (c) {
      if (c.state === 'canceled') return f.state === 'canceled';
      if (c.state === 'unknown') return c.items.length > 0;
      return true;
    });
  }

  // choices lists the distinct labels and assignees of the items, for the filters.
  function choices(items) {
    var labels = {}, assignees = {};
    (items || []).forEach(function (it) {
      (it.labels || []).forEach(function (l) { labels[l] = true; });
      if (it.assignee) assignees[it.assignee] = true;
    });
    return { labels: Object.keys(labels).sort(), assignees: Object.keys(assignees).sort() };
  }

  // summaryText is a project's line on the list: "3 in progress · 5 ready · 1 blocked", and its age past an hour.
  function summaryText(row, now) {
    if (!row || !row.summary) return '';
    var s = row.summary, c = s.counts || {}, parts = [];
    if (c.in_progress) parts.push(c.in_progress + ' in progress');
    if (c.in_review) parts.push(c.in_review + ' in review');
    if (s.ready) parts.push(s.ready + ' ready');
    if (c.blocked) parts.push(c.blocked + ' blocked');
    if (s.unknown) parts.push(s.unknown + ' unknown');
    if (!parts.length) parts.push((s.total || 0) + ' items');
    var text = parts.join(' · ');
    if (row.changed_at && now - row.changed_at > 3600000) text += ' · ' + ageText(now - row.changed_at) + ' old';
    return text;
  }

  function ageText(ms) {
    if (ms < 3600000) return Math.max(1, Math.round(ms / 60000)) + ' min';
    if (ms < 2 * DAY) return Math.round(ms / 3600000) + ' h';
    return Math.round(ms / DAY) + ' d';
  }

  // noteLine is a session's word on its item: "worker-a3: in review — PR #41 open".
  function noteLine(s) {
    if (!s.work_state && !s.work_note) return '';
    var line = s.handle + ':';
    if (s.work_state) line += ' ' + s.work_state.replace(/_/g, ' ');
    if (s.work_note) line += (s.work_state ? ' — ' : ' ') + s.work_note;
    return line;
  }

  // unresolvedNote is what an item waits on that names no item, as one line: "also waits on: the owner: signing (+1)".
  function unresolvedNote(item) {
    var u = item.unresolved || [];
    if (!u.length) return '';
    return 'also waits on: ' + u[0] + (u.length > 1 ? ' (+' + (u.length - 1) + ')' : '');
  }

  // latestNote is the newest note of an item's sessions.
  function latestNote(item) {
    var best = null;
    (item.sessions || []).forEach(function (s) { if ((s.work_state || s.work_note) && (!best || (s.work_at || 0) > (best.work_at || 0))) best = s; });
    return best ? noteLine(best) : '';
  }

  // trackerConfigPatch is the Settings change of the tracker: what differs from the project, or {} when nothing does.
  function trackerPatch(p, form) {
    var patch = {};
    var kind = form.kind || 'none';
    var config = {};
    if (kind !== 'none') {
      if (form.stateMap && Object.keys(form.stateMap).length) config.state_map = form.stateMap;
      if (kind === 'files' && form.layout === 'table') {
        config.layout = 'table';
        var cols = {};
        ['id', 'state', 'depends_on', 'owner'].forEach(function (k) { if (form.columns && form.columns[k]) cols[k] = form.columns[k]; });
        if (Object.keys(cols).length) config.columns = cols;
      }
    }
    var ref = kind === 'beads' ? (form.beadsOwn ? '.beads' : (form.ref || '').trim()) : kind === 'files' ? (form.ref || '').trim() : '';
    if (kind !== (p.tracker_kind || 'none')) patch.tracker_kind = kind;
    if (kind !== 'none' && (patch.tracker_kind || ref !== (p.tracker_ref || ''))) patch.tracker_ref = ref;
    if (kind !== 'none' && (patch.tracker_kind || JSON.stringify(sortKeys(config)) !== JSON.stringify(sortKeys(p.tracker_config || {})))) patch.tracker_config = config;
    var machine = form.machine || '';
    if (machine !== (p.tracker_machine_id || '')) patch.tracker_machine_id = machine || null;
    return patch;
  }

  function sortKeys(v) {
    if (!v || typeof v !== 'object' || Array.isArray(v)) return v;
    var out = {};
    Object.keys(v).sort().forEach(function (k) { out[k] = sortKeys(v[k]); });
    return out;
  }

  var X = {
    STATES: STATES, PREFS_KEY: PREFS_KEY, loadPrefs: loadPrefs, savePrefs: savePrefs, matches: matches, filterItems: filterItems,
    sortItems: sortItems, readyQueue: readyQueue, columns: columns, choices: choices, summaryText: summaryText, noteLine: noteLine,
    latestNote: latestNote, unresolvedNote: unresolvedNote, errorHelp: errorHelp, trackerPatch: trackerPatch,
  };
  if (typeof module !== 'undefined' && module.exports) { module.exports = X; return; }

  // --- the panel ---

  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI;
  var h = U.h;
  var PROVIDER_NAME = { claude: 'Claude Code', codex: 'Codex' };

  function phone() { return root.matchMedia && root.matchMedia('(max-width: 720px)').matches; }

  function stateBadge(item) {
    return UI.badge(item.state === 'unknown' && item.state_label ? item.state_label : STATE_NAME[item.state] || item.state, STATE_KIND[item.state]);
  }

  function sessionChip(s) {
    var dot = h('span', { class: 'work-dot state-' + s.state, title: s.state.replace(/_/g, ' ') });
    var name = UI.link(U.sessionHref(s), s.handle, 'work-chip-name');
    name.title = s.handle;
    return h('span', { class: 'work-chip', title: (PROVIDER_NAME[s.provider] || s.provider) + ' · ' + s.state.replace(/_/g, ' ') + (s.via ? ' · by ' + s.via : '') },
      h('span', { class: 'work-prov prov-' + s.provider, role: 'img', 'aria-label': PROVIDER_NAME[s.provider] || s.provider }), name, dot);
  }

  function progressBar(p) {
    if (!p || !p.total) return null;
    var bar = h('span', { class: 'work-bar', role: 'img', 'aria-label': p.done + ' of ' + p.total + ' done' }, h('span'));
    bar.firstChild.style.width = Math.round(100 * p.done / p.total) + '%';
    return h('span', { class: 'work-progress' }, bar, h('span', { class: 'sub', text: p.done + '/' + p.total }));
  }

  // panel is a project's Work tab. It reads only while shown: show() opens the stream, hide() and stop() close it.
  function panel(project) {
    var p = project, ctx = null;
    var prefs = loadPrefs(root.localStorage);
    var view = null, source = null, retry = null, shown = false, status = '';
    var node = h('div', { class: 'work' });
    var head = h('div', { class: 'work-head' });
    var body = h('div', { class: 'work-body' }, UI.loading());
    node.appendChild(head);
    node.appendChild(body);

    function save() { savePrefs(root.localStorage, prefs); }
    function mode() { return prefs.mode || (phone() ? 'list' : 'board'); }

    function open() {
      if (source || !shown) return;
      status = '';
      source = new root.EventSource(API.workStreamURL(p.id));
      source.addEventListener('snapshot', function (e) {
        try { view = JSON.parse(e.data); } catch (err) { return; }
        status = '';
        draw();
      });
      source.onerror = function () {
        if (!source || source.readyState !== root.EventSource.CLOSED) return;
        source = null;
        status = 'The connection was lost; trying again.';
        draw();
        retry = root.setTimeout(function () { retry = null; open(); }, 5000);
      };
    }

    function close() {
      if (source) { source.close(); source = null; }
      if (retry) { root.clearTimeout(retry); retry = null; }
    }

    function refresh() {
      UI.run(API.workRefresh(p.id)).then(function (r) { if (r && !r.refreshed) UI.toast('Nothing to refresh: the tracker is not being read.'); });
    }

    function header() {
      U.clear(head);
      var t = (view && view.tracker) || { kind: p.tracker_kind, ref: p.tracker_ref };
      var m = view && view.machine;
      var parts = [h('strong', { text: TRACKER_NAME[t.kind] || t.kind }), t.ref ? h('code', { class: 'work-ref', text: t.ref }) : null];
      if (m) parts.push(h('span', { class: 'sub', text: 'on ' + m.name + (t.machine_default ? ' (default)' : '') + ' · ' + m.status }));
      if (view && view.at_ms && t.kind !== 'none') parts.push(h('span', { class: 'sub', text: 'as of ' + U.clock(view.at_ms) }));
      var modes = h('div', { class: 'stats-ranges', role: 'group', 'aria-label': 'Show as' }, [['board', 'Board'], ['list', 'List']].map(function (x) {
        return h('button', { type: 'button', class: 'tab', 'aria-pressed': String(mode() === x[0]), text: x[1], onclick: function () { prefs.mode = x[0]; save(); draw(); } });
      }));
      head.appendChild(h('div', { class: 'work-tracker' }, parts));
      head.appendChild(h('div', { class: 'btn-row' }, modes,
        t.kind !== 'none' ? h('button', { class: 'btn small', type: 'button', text: 'Refresh', onclick: refresh }) : null));
      if (view && view.error) {
        var help = errorHelp(view.error.code, m && m.name);
        head.appendChild(h('p', { class: 'error work-error', role: 'alert' }, view.error.message, help ? h('span', { class: 'sub', text: ' ' + help }) : null));
      }
      if (status) head.appendChild(h('p', { class: 'note', text: status }));
    }

    function filters(items) {
      var c = choices(items);
      function sel(key, label, options) {
        var s = h('select', { 'aria-label': label, 'data-focus-key': 'work-' + key }, h('option', { value: '', text: label }),
          options.map(function (o) { return h('option', { value: o[0], text: o[1] }); }));
        s.value = prefs[key];
        s.addEventListener('change', function () { prefs[key] = s.value; save(); draw(); });
        return s;
      }
      var text = h('input', { type: 'search', placeholder: 'Find by ID or title', 'aria-label': 'Find by ID or title', 'data-focus-key': 'work-text', value: prefs.text });
      text.addEventListener('input', function () { prefs.text = text.value; save(); drawItems(); });
      var ready = h('input', { type: 'checkbox', id: 'work-ready-only', checked: prefs.ready });
      ready.addEventListener('change', function () { prefs.ready = ready.checked; save(); draw(); });
      return h('div', { class: 'work-filters' }, text,
        sel('state', 'Any state', STATES.map(function (s) { return [s[0], s[1]]; })),
        c.labels.length ? sel('label', 'Any label', c.labels.map(function (l) { return [l, l]; })) : null,
        c.assignees.length ? sel('assignee', 'Anyone', c.assignees.map(function (a) { return [a, a]; })) : null,
        sel('session', 'With or without a session', [['has', 'Has a session'], ['none', 'No session']]),
        h('label', { class: 'work-check', for: 'work-ready-only' }, ready, 'Ready only'));
    }

    function card(item) {
      var note = latestNote(item);
      var waits = (item.blocked_by || []).length;
      return h('button', { type: 'button', class: 'work-card', 'data-focus-key': 'card-' + item.id, onclick: function () { detail(item); } },
        h('span', { class: 'work-card-top' }, h('code', { class: 'work-id', text: item.id }),
          item.priority !== undefined && item.priority !== null ? UI.badge('P' + item.priority, item.priority <= 1 ? 'warn' : 'muted') : null,
          item.ready ? UI.badge('ready', 'ok') : null),
        h('span', { class: 'work-title', text: item.title || item.id }),
        (item.labels || []).length ? h('span', { class: 'work-labels' }, item.labels.map(function (l) { return UI.badge(l, 'dim'); })) : null,
        item.assignee ? h('span', { class: 'sub', text: item.assignee }) : null,
        (item.sessions || []).length ? h('span', { class: 'work-chips' }, item.sessions.map(sessionChip)) : null,
        note ? h('span', { class: 'work-note', text: note }) : null,
        progressBar(item.progress),
        waits ? h('span', { class: 'sub work-waits', text: 'waits on ' + waits }) : null,
        unresolvedNote(item) ? h('span', { class: 'work-note work-unresolved', title: (item.unresolved || []).join('\n'), text: unresolvedNote(item) }) : null);
    }

    // board is the columns in a frame that scrolls sideways when they do not fit: a thin scrollbar stays visible, and
    // the frame's edge fades on the side where more columns are.
    function board(items, now) {
      var grid = h('div', { class: 'work-board', 'data-scroll-key': 'work-board' }, columns(items, prefs, now).map(function (col) {
        return h('section', { class: 'work-col', 'aria-label': col.name },
          h('h3', null, col.name, h('span', { class: 'sub', text: ' ' + (col.items.length + col.more) })),
          col.items.length ? col.items.map(card) : h('p', { class: 'note', text: 'Nothing here.' }),
          col.more ? h('p', { class: 'note', text: 'and ' + col.more + ' more' }) : null);
      }));
      var frame = h('div', { class: 'work-board-frame' }, grid);
      function edges() {
        var more = grid.scrollWidth - grid.clientWidth;
        frame.classList.toggle('more-right', more > 1 && grid.scrollLeft < more - 1);
        frame.classList.toggle('more-left', grid.scrollLeft > 1);
      }
      grid.addEventListener('scroll', edges, { passive: true });
      root.requestAnimationFrame(edges);
      return frame;
    }

    function list(items) {
      var rows = sortItems(items, prefs.sort, prefs.dir);
      return UI.table([
        { label: 'ID', sort: 'id', cell: function (it) { return h('code', { class: 'work-id', text: it.id }); } },
        { label: 'Title', cls: 'main', cell: function (it) {
          var note = latestNote(it);
          var waits = unresolvedNote(it);
          return h('div', null, h('span', { text: it.title || it.id }), note ? h('div', { class: 'work-note', text: note }) : null,
            waits ? h('div', { class: 'work-note work-unresolved', title: it.unresolved.join('\n'), text: waits }) : null, progressBar(it.progress));
        } },
        { label: 'Priority', sort: 'priority', cell: function (it) { return it.priority === undefined || it.priority === null ? '' : 'P' + it.priority; } },
        { label: 'State', sort: 'state', cell: function (it) { return h('span', null, stateBadge(it), it.ready ? UI.badge('ready', 'ok') : null); } },
        { label: 'Updated', sort: 'updated', cell: function (it) { return it.updated_at ? U.clock(it.updated_at) : ''; } },
        { label: 'Sessions', sort: 'session', cell: function (it) {
          return (it.sessions || []).length ? h('span', { class: 'work-chips' }, it.sessions.map(sessionChip)) : (it.assignee || '');
        } },
      ], rows, {
        empty: 'No item matches the filters.', scrollKey: 'work-list', cls: 'work-list', onRow: detail,
        sort: { order: prefs.sort, dir: prefs.dir, onSort: function (k) {
          prefs.dir = prefs.sort === k && prefs.dir === 'asc' ? 'desc' : 'asc';
          prefs.sort = k; save(); draw();
        } },
      });
    }

    function readyPanel(items) {
      var queue = readyQueue(items);
      if (!queue.length) return null;
      return h('section', { class: 'work-ready', 'aria-label': 'Ready' }, h('h3', null, 'Ready', h('span', { class: 'sub', text: ' next to pick' })),
        h('ol', { class: 'work-ready-list' }, queue.map(function (it) {
          return h('li', null,
            h('button', { type: 'button', class: 'work-ready-item', onclick: function () { detail(it); } },
              h('code', { class: 'work-id', text: it.id }), h('span', { class: 'work-title', text: it.title || it.id }),
              it.priority !== undefined && it.priority !== null ? UI.badge('P' + it.priority, 'muted') : null),
            h('button', { class: 'btn small', type: 'button', text: 'Launch a worker', onclick: function () { launch(it); } }));
        })));
    }

    function launch(item) {
      var withCtx = ctx ? Promise.resolve(ctx) : root.LabSessions.context();
      withCtx.then(function (c) { root.LabSessions.launchDialog(c, { project: p.slug, issue_ref: item.id }); });
    }

    var itemsHost = h('div');
    function drawItems() {
      var restore = UI.captureState(itemsHost);
      U.clear(itemsHost);
      var items = filterItems(view.items, prefs);
      itemsHost.appendChild(mode() === 'board' ? board(items, Date.now()) : list(items));
      restore();
    }

    function draw() {
      if (!shown) return;
      header();
      var restore = UI.captureState(body);
      U.clear(body);
      if (!view) { body.appendChild(UI.loading()); return; }
      if (view.tracker && view.tracker.kind === 'none') {
        body.appendChild(h('p', { class: 'note', text: 'This project has no tracker: the items are what its sessions named with atc_progress. Choose Beads or task files in Settings to see the whole backlog.' }));
      } else if (view.reading && !view.items.length) {
        body.appendChild(h('p', { class: 'note', text: 'Reading the tracker…' }));
      }
      if (view.dropped) body.appendChild(h('p', { class: 'note', text: view.dropped + ' closed items are not shown: the tracker holds more than 2,000.' }));
      var ready = readyPanel(view.items);
      if (ready) body.appendChild(ready);
      if (view.items.length) {
        body.appendChild(filters(view.items));
        body.appendChild(itemsHost);
        drawItems();
      } else if (!view.reading && view.tracker && view.tracker.kind !== 'none' && !view.error) {
        body.appendChild(h('p', { class: 'note empty', text: 'The tracker holds no item.' }));
      }
      var free = view.sessions_free || [];
      if (free.length) {
        body.appendChild(h('details', { class: 'work-free', 'data-key': 'work-free' },
          h('summary', { text: 'Sessions on no item (' + free.length + ')' }),
          h('ul', null, free.map(function (s) { return h('li', null, sessionChip(s), s.branch ? h('span', { class: 'sub', text: ' ' + s.branch }) : null); }))));
      }
      restore();
    }

    // detail opens an item's sheet: what the snapshot has at once, then its body read through the relay.
    function detail(item) {
      var content = h('div', { class: 'work-detail-body' }, UI.loading());
      var closeBtn = h('button', { class: 'btn small', type: 'button', text: 'Close', 'aria-label': 'Close the item' });
      var dlg = h('dialog', { class: 'modal work-sheet', 'aria-label': item.id + ' ' + (item.title || '') },
        h('div', { class: 'form' }, h('div', { class: 'work-sheet-head' }, h('h2', null, h('code', { class: 'work-id', text: item.id }), ' ', item.title || ''), closeBtn), content));
      closeBtn.addEventListener('click', function () { dlg.close(); });
      dlg.addEventListener('click', function (e) { if (e.target === dlg) dlg.close(); });
      dlg.addEventListener('close', function () { dlg.remove(); });
      document.body.appendChild(dlg);
      dlg.showModal();
      fill(content, item, null);
      API.workItem(p.id, item.id).then(function (r) { fill(content, r.item, null); }, function (e) { fill(content, item, e); });
    }

    // fileLink opens a task file's item in the Files view, on the tracker machine and in the tracker's root (files.md,
    // "Links"); none for an item with no file.
    function fileLink(item) {
      if (!item.path || !view || !view.machine || !root.LabBrowse) return '';
      var cfg = (view.tracker && view.tracker.config) || {};
      var at = { machine: view.machine.name, root: cfg.root || p.home_repository || '', path: item.path };
      return h('a', { class: 'mono', href: root.LabBrowse.href(p.slug, at), text: item.path, onclick: function (e) { var d = e.target.closest('dialog'); if (d) d.close(); } });
    }

    function itemLink(id) {
      var target = (view.items || []).filter(function (x) { return x.id === id; })[0];
      if (!target) return h('code', { text: id });
      return h('button', { type: 'button', class: 'link-btn', text: id, onclick: function (e) { e.target.closest('dialog').close(); detail(target); } });
    }

    function fill(content, item, err) {
      U.clear(content);
      var children = (view.items || []).filter(function (x) { return x.parent === item.id; });
      var waitedBy = (view.items || []).filter(function (x) { return (x.blocked_by || []).indexOf(item.id) >= 0; });
      content.appendChild(UI.facts([
        ['State', h('span', null, stateBadge(item), item.state_label && item.state !== 'unknown' ? h('span', { class: 'sub', text: ' ' + item.state_label }) : null, item.ready ? UI.badge('ready', 'ok') : null)],
        ['Priority', item.priority === undefined || item.priority === null ? '' : 'P' + item.priority],
        ['Type', item.type || ''],
        ['Labels', (item.labels || []).join(', ')],
        ['Assignee', item.assignee || ''],
        ['File', fileLink(item)],
        ['Parent', item.parent ? itemLink(item.parent) : ''],
        ['Children', children.length ? h('span', { class: 'work-links' }, children.map(function (c) { return itemLink(c.id); })) : ''],
        ['Waits on', (item.blocked_by || []).length ? h('span', { class: 'work-links' }, item.blocked_by.map(itemLink)) : ''],
        ['Also waits on', (item.unresolved || []).length ? h('ul', { class: 'work-unresolved-list' }, item.unresolved.map(function (u) { return h('li', { text: u }); })) : ''],
        ['Waited on by', waitedBy.length ? h('span', { class: 'work-links' }, waitedBy.map(function (w) { return itemLink(w.id); })) : ''],
        ['Updated', item.updated_at ? U.clock(item.updated_at) : ''],
      ]));
      if ((item.sessions || []).length) {
        content.appendChild(h('h3', { text: 'Sessions' }));
        content.appendChild(h('ul', { class: 'work-sessions' }, item.sessions.map(function (s) {
          var note = noteLine(s);
          return h('li', null, sessionChip(s), h('span', { class: 'sub', text: ' ' + [s.machine_name, s.role, s.via ? 'by ' + s.via : ''].filter(Boolean).join(' · ') }),
            note ? h('div', { class: 'work-note', text: note }) : null);
        })));
      }
      if ((item.checklist || []).length) {
        content.appendChild(h('h3', { text: 'Checklist' }));
        content.appendChild(h('ul', { class: 'work-checklist' }, item.checklist.map(function (c) {
          return h('li', { class: c.done ? 'done' : '' }, h('span', { 'aria-hidden': 'true', text: c.done ? '☑ ' : '☐ ' }), c.text);
        })));
      }
      if (item.body) content.appendChild(root.LabMarkdown.render(item.body));
      if (err) content.appendChild(h('p', { class: 'note', text: 'The body could not be read: ' + UI.messageOf(err) }));
    }

    function onVisibility() { if (document.hidden) close(); else if (shown) open(); }
    document.addEventListener('visibilitychange', onVisibility);

    return {
      node: node,
      setContext: function (c) { ctx = c; },
      update: function (project) { p = project || p; if (shown && !view) header(); },
      show: function () { shown = true; draw(); open(); },
      hide: function () { shown = false; close(); },
      stop: function () { shown = false; close(); document.removeEventListener('visibilitychange', onVisibility); },
    };
  }

  root.LabWork = { panel: panel, logic: X, errorHelp: errorHelp, summaryText: summaryText };
})(typeof window !== 'undefined' ? window : globalThis);
