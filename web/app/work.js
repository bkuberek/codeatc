// The Work view (work.md, "The Work view"; console-api.md, "Work in the UI"): a project's tracker, read by the tracker
// machine's atcd while its Work page is open, as a list, columns or a radar, with the ready queue, filters, the sessions
// on each item and an item's detail; and the one line of a project's work on the project list. The first half is the
// logic that node tests (filters, sorting, columns, the ready queue, the radar's groups, the texts); the second draws
// the panel. Text from a tracker
// goes into the page as text, and an item's body through markdown.js, never as markup.
(function (root) {
  'use strict';

  var STATES = [['backlog', 'Backlog'], ['todo', 'To do'], ['in_progress', 'In progress'], ['blocked', 'Blocked'],
    ['in_review', 'In review'], ['done', 'Done'], ['canceled', 'Canceled'], ['unknown', 'Unknown']];
  var STATE_NAME = {};
  STATES.forEach(function (s) { STATE_NAME[s[0]] = s[1]; });
  // MEANING is what each board column holds (work.md, "The Work page"), its heading's tooltip.
  var MEANING = {
    backlog: 'Pending, in the queue', todo: 'Opened, or next in line, for workers to claim', in_progress: 'A session works on it',
    blocked: 'Waits on something it cannot do itself', in_review: 'Its work is with a reviewer', done: 'Finished',
    canceled: 'Will not be done', unknown: 'A state the tracker\u2019s mapping does not know: map it in Settings',
  };
  var STATE_KIND = { backlog: 'dim', todo: 'muted', in_progress: 'accent', in_review: 'warn', blocked: 'bad', done: 'ok', canceled: 'dim', unknown: 'warn' };
  var PREFS_KEY = 'lab-ui-project-work';
  var READY_SHOWN = 10;
  var DAY = 86400000;
  var TRACKER_NAME = { none: 'No tracker', beads: 'Beads', files: 'Task files', github: 'GitHub', youtrack: 'YouTrack', gitlab: 'GitLab' };
  // The Work page's views: the mode stored in the preferences, and its name.
  var MODES = [['list', 'List'], ['board', 'Columns'], ['radar', 'Radar']];

  // What a read's error means to the owner, by code (work.md, "The work relay").
  var ERROR_HELP = {
    credential_missing: 'Log gh in on {machine}, or set a read-only credential file there.',
    credential_refused: 'Check the credential file’s kind, API URL, mode 0600 and its directory’s mode 0700 on {machine}.',
    unauthorized: 'The tracker credential on {machine} was refused; renew it there.',
    scope_missing: 'Check read permissions on {machine}; GitHub Projects needs read:project.',
    rate_limited: 'The tracker rate limit was reached on {machine}; reads resume after its retry delay.',
    unreachable: 'The tracker API could not be reached from {machine}.',
    invalid_response: 'The tracker returned a response this daemon could not read on {machine}.',
    response_too_large: 'The tracker response exceeded the read limit on {machine}.',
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

  function errorHelp(code, machine, kind) {
    var text = ERROR_HELP[code];
    if (kind === 'gitlab' && code === 'credential_missing') text = 'Set a private GitLab credential file with kind gitlab, the exact API base, and a read_api token on {machine}.';
    if (kind === 'gitlab' && code === 'scope_missing') text = 'Check GitLab project access and read_api permission on {machine}.';
    return text ? text.replace('{machine}', machine || 'the tracker machine') : '';
  }

  // MULTI are the filters that take several values: an item passes one when it has any of its values.
  var MULTI = ['lane', 'stream', 'state', 'label', 'assignee'];

  function defaultPrefs() { return { mode: '', text: '', state: [], label: [], assignee: [], lane: [], stream: [], group: '', sectors: '', session: '', ready: false, older: false, sort: 'priority', dir: 'asc', owner: '' }; }

  // chosen is a multi-value filter's values: an array of non-empty strings, from an array or an earlier version's single
  // value ('' is no choice); anything else is no choice.
  function chosen(v) {
    if (typeof v === 'string') return v ? [v] : [];
    if (!Array.isArray(v)) return [];
    var seen = Object.create(null);
    return v.filter(function (x) { if (typeof x !== 'string' || !x || seen[x]) return false; seen[x] = true; return true; });
  }

  // loadPrefs reads the filters and the mode from localStorage; anything unreadable is the default. A multi-value
  // filter saved as a single value reads as a one-value array.
  function loadPrefs(storage) {
    var p = defaultPrefs();
    try {
      var saved = JSON.parse((storage && storage.getItem(PREFS_KEY)) || '{}');
      if (!saved || typeof saved !== 'object') saved = {};
      Object.keys(p).forEach(function (k) {
        if (MULTI.indexOf(k) >= 0) { if (saved[k] !== undefined) p[k] = chosen(saved[k]); return; }
        if (saved[k] !== undefined && typeof saved[k] === typeof p[k]) p[k] = saved[k];
      });
    } catch (e) { /* the default */ }
    return p;
  }

  // hidesDone says whether the state filter leaves done out: Hide done is that choice, not a preference of its own.
  function hidesDone(f) {
    var states = chosen(f.state);
    return states.length > 0 && states.indexOf('done') < 0;
  }

  // hideDoneStates is the state filter after Hide done is checked (on) or cleared: checking it takes done out of the
  // choice, and no choice (or Done alone) becomes every open state (neither done nor canceled, which shows only when
  // ticked); clearing it puts done back, and every state but canceled becomes no choice again.
  function hideDoneStates(f, on) {
    var states = chosen(f.state);
    var open = STATES.map(function (x) { return x[0]; }).filter(function (x) { return !isClosed(x); });
    if (on) {
      var rest = states.filter(function (x) { return x !== 'done'; });
      return rest.length ? rest : open;
    }
    if (states.indexOf('done') < 0) states = states.concat(['done']);
    var shown = STATES.map(function (x) { return x[0]; }).filter(function (x) { return states.indexOf(x) >= 0; });
    return states.indexOf('canceled') < 0 && open.every(function (x) { return states.indexOf(x) >= 0; }) ? [] : shown;
  }

  // filterCount is how many filters have a choice, the radar's Filters badge: a multi-value filter counts once, however
  // many values it has.
  function filterCount(f) {
    return [(f.text || '').trim(), chosen(f.state).length, chosen(f.label).length, chosen(f.assignee).length, chosen(f.lane).length, chosen(f.stream).length,
      f.session, f.ready].filter(Boolean).length;
  }

  function savePrefs(storage, p) {
    // A key that starts with _ is the page's own state for this draw, never a preference.
    var kept = {};
    Object.keys(p).forEach(function (k) { if (k.charAt(0) !== '_') kept[k] = p[k]; });
    try { if (storage) storage.setItem(PREFS_KEY, JSON.stringify(kept)); } catch (e) { /* private mode */ }
  }

  // matches says whether an item passes the filters: every filter with a choice, and of a multi-value filter any value.
  function matches(item, f) {
    var text = (f.text || '').trim().toLowerCase();
    if (text && (item.id + ' ' + (item.title || '')).toLowerCase().indexOf(text) < 0) return false;
    var states = chosen(f.state), labels = chosen(f.label), assignees = chosen(f.assignee), laneKeys = chosen(f.lane), streams = chosen(f.stream);
    if (states.length && states.indexOf(item.state) < 0) return false;
    if (labels.length && !(item.labels || []).some(function (l) { return labels.indexOf(l) >= 0; })) return false;
    if (assignees.length && assignees.indexOf(item.assignee) < 0) return false;
    if (laneKeys.length && laneKeys.indexOf(laneKey(item, f._streams)) < 0) return false;
    if (streams.length && streams.indexOf(item.stream || NO_STREAM) < 0) return false;
    var n = (item.sessions || []).length;
    if (f.session === 'has' && !n) return false;
    if (f.session === 'none' && n) return false;
    if (f.ready && !item.ready) return false;
    return true;
  }

  // ARCHIVE is a project's archive of done items when it says nothing: done items stay 7 days, at most 20 of them.
  var ARCHIVE = { days: 7, max: 20 };

  // archiveLimits are a project's "Keep done items on the board for N days" and "Show at most M done items" (work.md,
  // "The Work page", Archived done items): {days, max}, each the default when the project has no whole number for it.
  function archiveLimits(project) {
    function whole(v, d) { return typeof v === 'number' && v >= 0 && Math.floor(v) === v ? v : d; }
    return { days: whole(project && project.done_keep_days, ARCHIVE.days), max: whole(project && project.done_max_items, ARCHIVE.max) };
  }

  function doneTime(it) { return it.closed_at || it.updated_at || 0; }
  // newestDone orders done items newest first by their close (or last change) time, ties by ID; no time is the oldest.
  function newestDone(a, b) { return doneTime(b) - doneTime(a) || a.id.localeCompare(b.id, undefined, { numeric: true }); }
  function itemKey(it) { return (it.project_id || '') + '\u0000' + it.id; }

  // archived answers which done items of the whole snapshot are archived, a set of itemKey: those older than the days
  // (none of unknown age), every one when the days are 0, and past the newest max, counted per lane when perLane is
  // true (Columns and List) and in total otherwise (Radar). Archiving filters: it changes no item.
  function archived(items, limits, now, perLane) {
    limits = limits || ARCHIVE;
    var out = Object.create(null), kept = Object.create(null);
    (items || []).forEach(function (it) {
      if (it.state !== 'done') return;
      var t = doneTime(it);
      if (limits.days === 0 || (t && now - t > limits.days * DAY)) { out[itemKey(it)] = true; return; }
      var k = perLane ? laneKey(it) : '';
      (kept[k] = kept[k] || []).push(it);
    });
    Object.keys(kept).forEach(function (k) {
      kept[k].sort(newestDone).slice(limits.max).forEach(function (it) { out[itemKey(it)] = true; });
    });
    return out;
  }

  // filterItems is what a view shows: the items that pass the filters, without the archived done items unless the owner
  // shows them (f.older, the "N archived · Show" line). The archive is worked out on all the items, before the filters.
  function filterItems(items, f, now, limits, perLane) {
    now = now === undefined ? Date.now() : now;
    var gone = f.older ? null : archived(items, limits, now, perLane !== false);
    return (items || []).filter(function (it) { return !(gone && gone[itemKey(it)]) && matches(it, f); });
  }

  // archivedCounts counts the archived items that pass the filters, which "N archived · Show" reveals: {total, lanes}
  // with lanes by laneKey.
  function archivedCounts(items, f, now, limits, perLane) {
    var gone = archived(items, limits, now === undefined ? Date.now() : now, perLane !== false);
    var out = { total: 0, lanes: {} };
    (items || []).forEach(function (it) {
      if (!gone[itemKey(it)] || !matches(it, f)) return;
      out.total++;
      out.lanes[laneKey(it)] = (out.lanes[laneKey(it)] || 0) + 1;
    });
    return out;
  }

  // archivedText is the line that reveals or hides the archived items: "3 archived".
  function archivedText(n) { return n + ' archived'; }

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

  // columns groups items into the board's columns: Backlog to Done, Canceled only when the state filter includes it, and
  // Unknown only when an item is; done newest first. The items are already filtered (filterItems), the archive included.
  function columns(items, f) {
    var cols = STATES.map(function (s) { return { state: s[0], name: s[1], meaning: MEANING[s[0]], items: [], more: 0 }; });
    var at = {};
    cols.forEach(function (c) { at[c.state] = c; });
    (items || []).forEach(function (it) { (at[it.state] || at.unknown).items.push(it); });
    var done = at.done;
    done.items = done.items.slice().sort(newestDone);
    cols.forEach(function (c) { if (c.state !== 'done') c.items = sortItems(c.items, 'priority', 'asc'); });
    return cols.filter(function (c) {
      if (c.state === 'canceled') return chosen(f.state).indexOf('canceled') >= 0;
      if (c.state === 'unknown') return c.items.length > 0;
      return true;
    });
  }

  // listShown is what List draws: the filtered items, with the canceled ones left out unless the state filter's choices
  // include Canceled, as Columns and the radar leave them out (work.md, "Filters").
  function listShown(items, f, now, limits) {
    var keep = chosen(f.state).indexOf('canceled') >= 0;
    return filterItems(items, f, now, limits, true).filter(function (it) { return keep || it.state !== 'canceled'; });
  }

  // radarShown is what the radar shows of all the items: what the columns would, with the radar's archive (its cap counts
  // every done item together) and the canceled state filter.
  function radarShown(items, f, now, limits) {
    var out = [];
    columns(filterItems(items, f, now, limits, false), f).forEach(function (c) { out = out.concat(c.items); });
    return out;
  }

  // radarGroups are the sectors of the Work radar. The distance already says the state, so the angle says what an item
  // is about: its first label. The RADAR_GROUPS most common first labels each have a sector, in name order; the rest
  // share "other labels", and items with no label "no label" (or "every item" when no item has one). It answers the
  // sectors, {key, name, count}, and keyOf(item), the key of an item's sector.
  var RADAR_GROUPS = 7;
  function radarGroups(items, streams) {
    if (streams && streams.length) return streamSectors(items, streams);
    if ((items || []).some(function(it){return !!it.project_id;})) {
      var projects = new Map();
      (items || []).forEach(function(it){var key = it.project_id || '~none'; if (!projects.has(key)) projects.set(key, {key: 'project:' + key, name: it.project_name || it.project_id || 'No project', count: 0}); projects.get(key).count++;});
      var ranked = Array.from(projects.values()).sort(function(a,b){return b.count - a.count || a.name.localeCompare(b.name);});
      var selected = ranked.slice(0, RADAR_GROUPS);
      var keys = new Set(selected.map(function(p){return p.key;}));
      var rest = ranked.slice(RADAR_GROUPS);
      var sectors = selected.sort(function(a,b){return a.name.localeCompare(b.name);});
      if (rest.length) sectors.push({key: '~other', name: 'other projects (+' + rest.length + ')', count: rest.reduce(function(n,p){return n+p.count;},0)});
      return {sectors: sectors, keyOf: function(it){var key = 'project:' + (it.project_id || '~none'); return keys.has(key) ? key : '~other';}};
    }
    var counts = {};
    (items || []).forEach(function (it) { var g = (it.labels && it.labels[0]) || ''; counts[g] = (counts[g] || 0) + 1; });
    var named = Object.keys(counts).filter(function (k) { return k !== ''; })
      .sort(function (a, b) { return counts[b] - counts[a] || (a < b ? -1 : 1); });
    var top = {};
    named.slice(0, RADAR_GROUPS).forEach(function (k) { top[k] = true; });
    function keyOf(it) {
      var g = (it.labels && it.labels[0]) || '';
      return g === '' ? '~none' : top[g] ? 'label:' + g : '~other';
    }
    var tally = {};
    (items || []).forEach(function (it) { var k = keyOf(it); tally[k] = (tally[k] || 0) + 1; });
    var sectors = Object.keys(top).sort().map(function (k) { return { key: 'label:' + k, name: k, count: tally['label:' + k] }; });
    if (tally['~other']) sectors.push({ key: '~other', name: 'other labels', count: tally['~other'] });
    if (tally['~none']) sectors.push({ key: '~none', name: named.length ? 'no label' : 'every item', count: tally['~none'] });
    return { sectors: sectors, keyOf: keyOf };
  }

  // LEDGER_HEAD is how atcd writes a ledger row's body (work.md, "One table"): a two-column table of the row's cells.
  var LEDGER_HEAD = /^\| Column \| Value \|\r?\n\|---\|---\|\r?\n/;

  // ledgerFields reads a ledger row's body into its fields, [{name, value}], each value markdown with its pipes
  // restored; null when the body is not a ledger row's.
  function ledgerFields(body) {
    var s = String(body || '');
    var head = LEDGER_HEAD.exec(s);
    if (!head) return null;
    var out = [];
    s.slice(head[0].length).split(/\r?\n/).forEach(function (line) {
      if (!/^\|.*\|\s*$/.test(line)) return;
      var inner = line.replace(/\s*$/, '').slice(1, -1);
      var parts = [], buf = '';
      for (var i = 0; i < inner.length; i++) {
        var c = inner.charAt(i);
        if (c === '\\' && inner.charAt(i + 1) === '|') { buf += '|'; i++; continue; }
        if (c === '|') { parts.push(buf); buf = ''; continue; }
        buf += c;
      }
      parts.push(buf);
      if (parts.length < 2) return;
      out.push({ name: parts[0].trim(), value: parts.slice(1).join('|').trim() });
    });
    return out;
  }

  // bodyWithoutTitle is an item's body without a first heading that only repeats its title, which the sheet shows above.
  function bodyWithoutTitle(body, title) {
    var s = String(body || '');
    var m = /^\s*#{1,6}[ \t]+(.*?)[ \t#]*(?:\r?\n|$)/.exec(s);
    if (m && title && m[1].trim() === String(title).trim()) s = s.slice(m[0].length);
    return /\S/.test(s) ? s : '';
  }

  // COLUMN_PAGE is how many cards a board column draws at a time; "Show more" draws the next page.
  var COLUMN_PAGE = 50;

  // columnPage is what a column draws with a limit: its first cards, and how many wait for "Show more".
  function columnPage(items, limit) {
    var n = Math.max(COLUMN_PAGE, limit || 0);
    return { shown: items.slice(0, n), rest: Math.max(0, items.length - n) };
  }

  // showsReady says whether the Work page shows its ready queue with launch buttons: only for a manual project, which
  // has no coordinator to launch its workers (work.md, "The Work page").
  function showsReady(project) { return !!project && project.autonomy === 'manual'; }

  // laneKey is an item's lane: by stream when streams are given (the project has streams and the page groups by them):
  // its stream, else its Linear project with no stream, else No stream; otherwise by Linear project, else assignee.
  function laneKey(item, streams) {
    if (streams && streams.length) return item.stream ? 'stream:' + item.stream : item.project_id ? 'project:' + item.project_id : 'stream:' + NO_STREAM;
    if (item.project_id) return 'project:' + item.project_id;
    var name = (item.assignee || '').trim();
    return name ? 'assigned:' + name : 'unassigned';
  }

  // Keep the snapshot's lanes stable while filters change the rows within them. selected is the lane filter's keys (one
  // key or an array): only those lanes show, each even when it is missing from the snapshot.
  function lanes(items, all, selected, streams) {
    if (streams && streams.length) return streamLanes(items, all, selected, streams);
    var picked = chosen(selected);
    var groups = new Map();
    function add(key, name) {
      if (!groups.has(key)) groups.set(key, { key: key, name: name, items: [], counts: { in_progress: 0, in_review: 0, blocked: 0 } });
      return groups.get(key);
    }
    if (!(all || items || []).some(function(it){return !!it.project_id;})) add('unassigned', 'Unassigned');
    (all || items || []).forEach(function (it) { add(laneKey(it), it.project_name || it.project_id || (it.assignee || '').trim() || 'Unassigned'); });
    picked.forEach(function (key) { if (!groups.has(key)) add(key, key.replace(/^(assigned|project):/, '')); });
    (items || []).forEach(function (it) {
      var group = add(laneKey(it), it.project_name || it.project_id || (it.assignee || '').trim() || 'Unassigned');
      group.items.push(it);
      if (Object.prototype.hasOwnProperty.call(group.counts, it.state)) group.counts[it.state]++;
    });
    return Array.from(groups.values()).filter(function (g) { return !picked.length || picked.indexOf(g.key) >= 0; }).sort(function (a, b) {
      if (a.key === 'unassigned') return b.key === 'unassigned' ? 0 : 1;
      if (b.key === 'unassigned') return -1;
      return a.name.localeCompare(b.name, undefined, { numeric: true });
    });
  }

  // NO_STREAM is the key of an item no stream claims, in the stream filter and the stream lanes and sectors.
  var NO_STREAM = '~none';

  // streamLanes are the lanes by stream (work.md, "Streams"): every stream in the owner's order, even when empty, then
  // each Linear project no stream claims by name (with Make a stream), then No stream, always last.
  function streamLanes(items, all, selected, streams) {
    var picked = chosen(selected);
    var groups = new Map();
    function add(key, name, extra) {
      if (!groups.has(key)) groups.set(key, Object.assign({ key: key, name: name, items: [], counts: { in_progress: 0, in_review: 0, blocked: 0 } }, extra || {}));
      return groups.get(key);
    }
    var order = {};
    streams.forEach(function (s, i) { order['stream:' + s.slug] = i; add('stream:' + s.slug, s.name, { stream: s }); });
    function groupOf(it) {
      var key = laneKey(it, streams);
      return add(key, key.indexOf('project:') === 0 ? it.project_name || it.project_id : 'No stream',
        key.indexOf('project:') === 0 ? { proposal: { id: it.project_id, name: it.project_name || it.project_id } } : null);
    }
    (all || items || []).forEach(groupOf);
    add('stream:' + NO_STREAM, 'No stream');
    picked.forEach(function (key) { if (!groups.has(key)) add(key, key.replace(/^(stream|project):/, '')); });
    (items || []).forEach(function (it) {
      var group = groupOf(it);
      group.items.push(it);
      if (Object.prototype.hasOwnProperty.call(group.counts, it.state)) group.counts[it.state]++;
    });
    function rank(g) { return g.key === 'stream:' + NO_STREAM ? 2 : Object.prototype.hasOwnProperty.call(order, g.key) ? 0 : 1; }
    return Array.from(groups.values()).filter(function (g) { return !picked.length || picked.indexOf(g.key) >= 0; }).sort(function (a, b) {
      return rank(a) - rank(b) || (rank(a) === 0 ? order[a.key] - order[b.key] : a.name.localeCompare(b.name, undefined, { numeric: true }));
    });
  }

  // streamSectors are the Work radar's sectors by stream: one per stream in the owner's order that has a shown item, then
  // No stream. It answers what radarGroups does.
  function streamSectors(items, streams) {
    var tally = {};
    (items || []).forEach(function (it) { var k = 'stream:' + (it.stream || NO_STREAM); tally[k] = (tally[k] || 0) + 1; });
    var sectors = streams.filter(function (s) { return tally['stream:' + s.slug]; })
      .map(function (s) { return { key: 'stream:' + s.slug, name: s.name, count: tally['stream:' + s.slug] }; });
    if (tally['stream:' + NO_STREAM]) sectors.push({ key: 'stream:' + NO_STREAM, name: 'No stream', count: tally['stream:' + NO_STREAM] });
    return { sectors: sectors, keyOf: function (it) { return 'stream:' + (it.stream || NO_STREAM); } };
  }

  // groupStreams is what the lanes group by: the view's streams when it has some and the owner groups by stream (the
  // default), else null (lanes by assignee, or by Linear project).
  function groupStreams(view, f) {
    var streams = (view && view.streams) || [];
    return streams.length && (f.group || 'stream') === 'stream' ? streams : null;
  }

  // sectorStreams is what the Work radar's sectors are by: the view's streams when it has some and the owner chose
  // Streams (the default), else null (labels).
  function sectorStreams(view, f) {
    var streams = (view && view.streams) || [];
    return streams.length && (f.sectors || 'streams') === 'streams' ? streams : null;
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
    var config = Object.assign({}, form.apiConfig || {});
    if (kind !== 'none') {
      if (form.stateMap && Object.keys(form.stateMap).length) config.state_map = form.stateMap;
      if (kind === 'files' && form.layout === 'table') {
        config.layout = 'table';
        var cols = {};
        ['id', 'state', 'depends_on', 'owner', 'owner_heading'].forEach(function (k) { if (form.columns && form.columns[k]) cols[k] = form.columns[k]; });
        if (Object.keys(cols).length) config.columns = cols;
      }
    }
    var ref = kind === 'beads' ? (form.beadsOwn ? '.beads' : (form.ref || '').trim()) : kind !== 'none' ? (form.ref || '').trim() : '';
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

  // itemProgress is how far an item has come: its own checklist when it has one, else the steps its live sessions
  // reported with atc_progress --done/--total (the newest report), so a tracker with no checklists still shows progress.
  function itemProgress(it) {
    if (it.progress && it.progress.total >= 1) return it.progress;
    var best = null;
    (it.sessions || []).forEach(function (s) {
      if (s.state === 'ended' || !(s.work_total >= 1) || s.work_done === null || s.work_done === undefined) return;
      if (!best || (s.work_at || 0) > (best.work_at || 0)) best = s;
    });
    return best ? { done: Math.min(best.work_done, best.work_total), total: best.work_total, from: best.handle } : null;
  }

  // isOwnerItem says whether an item is an owner item: a decision or a task only the owner can settle (work.md, "Owner
  // items").
  function isOwnerItem(it) { return !!it && it.kind === 'owner'; }

  function isClosed(state) { return state === 'done' || state === 'canceled'; }

  // unblockCounts counts, by owner item, the items that wait on it (their waits_on_owner names it).
  function unblockCounts(items) {
    var n = {};
    (items || []).forEach(function (it) { (it.waits_on_owner || []).forEach(function (id) { n[id] = (n[id] || 0) + 1; }); });
    return n;
  }

  // openRequests are an item's attached requests that the page has not answered yet (answered holds the IDs it did).
  function openRequests(it, answered) {
    return (it.requests || []).filter(function (r) { return !(answered && answered[r.id]); });
  }

  // ownerQueue is the Waiting on you strip: the open owner items, the most rows unblocked first, then by ID, each
  // {item, unblocks, request} with its first open request, or null when it was not asked yet. total counts every owner
  // item, open or not, so the strip shows (collapsed) for a tracker whose owner items are all settled.
  function ownerQueue(items, answered) {
    var counts = unblockCounts(items), total = 0;
    var open = (items || []).filter(function (it) {
      if (!isOwnerItem(it)) return false;
      total++;
      return !isClosed(it.state);
    }).map(function (it) {
      return { item: it, unblocks: counts[it.id] || 0, request: openRequests(it, answered)[0] || null };
    }).sort(function (a, b) { return b.unblocks - a.unblocks || a.item.id.localeCompare(b.item.id, undefined, { numeric: true }); });
    return { open: open, total: total };
  }

  // workAttention says why an item needs the owner: {reason, rank (0 first), tone}, or null. An open owner item and an item
  // that waits on one come first, then blocked and in review.
  function workAttention(it) {
    var open = !isClosed(it.state);
    if (isOwnerItem(it) && open) return { reason: 'Waiting on you', rank: 0, tone: 'warn' };
    if ((it.waits_on_owner || []).length && open) return { reason: 'Waiting on you', rank: 1, tone: 'warn' };
    if (it.state === 'blocked') return { reason: 'Blocked', rank: 2, tone: 'warn' };
    if (it.state === 'in_review') return { reason: 'In review', rank: 3, tone: 'info' };
    return null;
  }

  // blockReason says why an item is blocked, for its card and its sheet (work.md, "The Work page"): {kind, text,
  // owners, blockers, more}. kind is owner (it waits on owner items: owners are [{id, title}]), blockers (open blockers,
  // as IDs), outside (a reason outside the tracker), unresolved, note (a blocked item's latest atc_progress note) or ''
  // when nothing blocks it. An owner item has none: it is the reason. byId finds an item by ID.
  function blockReason(it, byId) {
    var none = { kind: '', text: '', owners: [], blockers: [], more: 0 };
    if (!it || isOwnerItem(it) || isClosed(it.state)) return none;
    var owners = (it.waits_on_owner || []).map(function (id) {
      var o = byId && byId[id];
      return { id: id, title: (o && o.title) || id };
    });
    if (owners.length) {
      return { kind: 'owner', text: owners[0].title, owners: owners, blockers: [], more: owners.length - 1 };
    }
    var blockers = (it.blocked_by || []).slice();
    if (blockers.length) {
      return { kind: 'blockers', text: 'Waits on ' + blockers.slice(0, 3).join(', '), owners: [], blockers: blockers.slice(0, 3), more: Math.max(0, blockers.length - 3) };
    }
    var out = it.outside || [];
    if (out.length) {
      return { kind: 'outside', text: 'Waits on the ' + out[0].who + ': ' + out[0].what, owners: [], blockers: [], more: out.length - 1 };
    }
    if (it.state !== 'blocked') return none;
    var u = it.unresolved || [];
    if (u.length) return { kind: 'unresolved', text: u[0], owners: [], blockers: [], more: u.length - 1 };
    var note = latestNote(it);
    if (note) return { kind: 'note', text: note, owners: [], blockers: [], more: 0 };
    return none;
  }

  // unblocksText is an owner item's count of the items waiting on it.
  function unblocksText(n) { return n === 1 ? 'unblocks 1 item' : 'unblocks ' + n + ' items'; }

  // headText keeps the full commit in the tooltip and never describes unknown refs as fresh.
  function headText(item) {
    var head = item && item.head;
    if (!head || !/^[a-f0-9]{7,64}$/i.test(head.commit || '')) return null;
    return { short: head.commit.slice(0, 12), full: head.commit, stale: !!head.stale,
      reason: head.reason || (head.stale ? 'This head is stale.' : ''), branch: head.branch || '',
      tip: head.tip || '', base: head.base || '', baseTip: head.base_tip || '' };
  }

  function omissionNotice(view) {
    if (!view || !view.dropped) return '';
    var count = view.dropped;
    var kind = view.tracker && view.tracker.kind;
    var cap = ['github', 'linear', 'youtrack', 'jira'].indexOf(kind) >= 0 ? '500' :
      ['files', 'beads'].indexOf(kind) >= 0 ? '2,000' : '';
    return (view.dropped_lower_bound ? 'At least ' : '') + count +
      (count === 1 ? ' item is' : ' items are') + ' not shown or not scanned.' +
      ' Causes: ' + (cap ? 'the reader limit of ' + cap + ' items, ' : '') + 'a size limit, an item the reader refused, or an item that is not valid.';
  }

  var X = { headText: headText, omissionNotice: omissionNotice,
    isOwnerItem: isOwnerItem, unblockCounts: unblockCounts, openRequests: openRequests, ownerQueue: ownerQueue, workAttention: workAttention, blockReason: blockReason,
    unblocksText: unblocksText, laneKey: laneKey, lanes: lanes,
    STATES: STATES, MEANING: MEANING, PREFS_KEY: PREFS_KEY, loadPrefs: loadPrefs, savePrefs: savePrefs, chosen: chosen, hidesDone: hidesDone, hideDoneStates: hideDoneStates, filterCount: filterCount, matches: matches, filterItems: filterItems,
    ARCHIVE: ARCHIVE, archiveLimits: archiveLimits, archived: archived, archivedCounts: archivedCounts, archivedText: archivedText,
    sortItems: sortItems, readyQueue: readyQueue, columns: columns, choices: choices, summaryText: summaryText, noteLine: noteLine,
    latestNote: latestNote, itemProgress: itemProgress, unresolvedNote: unresolvedNote, errorHelp: errorHelp, trackerPatch: trackerPatch,
    groupStreams: groupStreams, sectorStreams: sectorStreams, NO_STREAM: NO_STREAM,
    listShown: listShown, radarShown: radarShown, radarGroups: radarGroups, ledgerFields: ledgerFields, bodyWithoutTitle: bodyWithoutTitle,
    COLUMN_PAGE: COLUMN_PAGE, columnPage: columnPage, showsReady: showsReady, RADAR_GROUPS: RADAR_GROUPS, MODES: MODES,
  };
  if (typeof module !== 'undefined' && module.exports) { module.exports = X; return; }

  // --- the panel ---

  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI;
  // SL is the streams logic (streams.js), loaded before this file.
  var SL = root.LabStreams && root.LabStreams.logic;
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

  // panel is a project's Work page: list, columns or radar. It reads only while shown: show() opens the stream, hide() and stop() close it.
  function panel(project) {
    var p = project, ctx = null;
    var prefs = loadPrefs(root.localStorage);
    var view = null, source = null, retry = null, shown = false, status = '';
    var openedFromAddress = false;
    var node = h('div', { class: 'work' });
    var head = h('div', { class: 'work-head' });
    var body = h('div', { class: 'work-body' }, UI.loading());
    node.appendChild(head);
    node.appendChild(body);
    var modeButtons = {};
    var modes = h('div', { class: 'view-toggle', role: 'group', 'aria-label': 'Show as' }, MODES.map(function (x) {
      var button = h('button', { type: 'button', class: 'seg-btn', 'data-mode': x[0], text: x[1], onclick: function () { prefs.mode = x[0]; save(); draw(); } });
      modeButtons[x[0]] = button;
      return button;
    }));
    var refreshControl = UI.action('button', { class: 'btn small', type: 'button', text: 'Refresh', onclick: refresh });
    var headerControls = h('div', { class: 'page-head-actions' }, modes, refreshControl);

    function save() { savePrefs(root.localStorage, prefs); }
    function mode() { return prefs.mode || (phone() ? 'list' : 'board'); }

    function open() {
      if (source || !shown || document.hidden) return;   // a hidden tab opens it when it is shown (onVisibility)
      status = '';
      source = new root.EventSource(API.workStreamURL(p.id));
      source.addEventListener('snapshot', function (e) {
        try { view = JSON.parse(e.data); } catch (err) { return; }
        status = '';
        draw();
        // Proposal 0016's prototype: #/projects/<id>/work?item=<id> opens the item's sheet once.
        var want = root.LabDesign && root.LabDesign.on() && (/[?&]item=([^&]+)/.exec(root.location.hash) || [])[1];
        if (want && !openedFromAddress) {
          var it = (view.items || []).filter(function (x) { return x.id === decodeURIComponent(want); })[0];
          if (it) { openedFromAddress = true; detail(it); }
        }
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
      node.classList.toggle('work-as-radar', mode() === 'radar');
      U.clear(head);
      var t = (view && view.tracker) || { kind: p.tracker_kind, ref: p.tracker_ref };
      var m = view && view.machine;
      var parts = [h('strong', { text: TRACKER_NAME[t.kind] || t.kind }), t.ref ? h('code', { class: 'work-ref', text: t.ref }) : null];
      if (m) parts.push(h('span', { class: 'sub', text: 'on ' + m.name + (t.machine_default ? ' (default)' : '') + ' · ' + m.status }));
      if (view && view.at_ms && t.kind !== 'none') parts.push(h('span', { class: 'sub', text: 'as of ' + U.clock(view.at_ms) }));
      Object.keys(modeButtons).forEach(function (key) {
        modeButtons[key].setAttribute('aria-pressed', String(mode() === key));
        modeButtons[key].classList.toggle('active', mode() === key);
      });
      refreshControl.hidden = t.kind === 'none';
      head.appendChild(h('div', { class: 'work-tracker' }, parts));
      if (view && view.error) {
        var help = errorHelp(view.error.code, m && m.name, t.kind);
        head.appendChild(h('p', { class: 'error work-error', role: 'alert' }, view.error.message, help ? h('span', { class: 'sub', text: ' ' + help }) : null));
      }
      if (status) head.appendChild(h('p', { class: 'note', text: status }));
    }

    function filters(items) {
      var c = choices(items);
      // A saved lane missing from the snapshot stays a choice, so it can be cleared.
      prefs._streams = groupStreams(view, prefs);
      var laneOptions = lanes([], items, null, prefs._streams).map(function (g) { return [g.key, g.name]; });
      var streams = view.streams || [];
      chosen(prefs.lane).forEach(function (key) {
        if (!laneOptions.some(function (o) { return o[0] === key; })) laneOptions.push([key, key === 'unassigned' ? 'Unassigned' : key.replace(/^(assigned|project|stream):/, '')]);
      });
      function multi(key, name, any, noun, options) {
        return UI.multiSelect({ key: key, name: name, any: any, noun: noun, options: options, selected: prefs[key], focusKey: 'work-' + key,
          onChange: function (values) { prefs[key] = values; save(); draw(); } });
      }
      function sel(key, label, options) {
        var s = h('select', { 'aria-label': label, 'data-focus-key': 'work-' + key }, h('option', { value: '', text: label }),
          options.map(function (o) { return h('option', { value: o[0], text: o[1] }); }));
        s.value = prefs[key];
        s.addEventListener('change', function () { prefs[key] = s.value; save(); draw(); });
        return s;
      }
      // sel2 is a choice that always has a value: the select shows it, with no empty option.
      function sel2(key, label, options, value) {
        var s = h('select', { 'aria-label': label, 'data-focus-key': 'work-' + key }, options.map(function (o) { return h('option', { value: o[0], text: o[1] }); }));
        s.value = value;
        s.addEventListener('change', function () { prefs[key] = s.value; prefs.lane = []; save(); draw(); });
        return s;
      }
      var text = h('input', { type: 'search', placeholder: 'Find by ID or title', 'aria-label': 'Find by ID or title', 'data-focus-key': 'work-text', value: prefs.text });
      text.addEventListener('input', function () { prefs.text = text.value; save(); drawItems(); });
      var ready = h('input', { type: 'checkbox', id: 'work-ready-only', checked: prefs.ready });
      ready.addEventListener('change', function () { prefs.ready = ready.checked; save(); draw(); });
      var hideDone = h('input', { type: 'checkbox', id: 'work-hide-done', 'data-focus-key': 'work-hide-done', checked: hidesDone(prefs) });
      hideDone.addEventListener('change', function () { prefs.state = hideDoneStates(prefs, hideDone.checked); save(); draw(); });
      return h('div', { class: 'work-filters' }, text,
        streams.length ? sel2('group', 'Group by', [['stream', 'Group by stream'], ['assignee', 'Group by assignee']], prefs.group || 'stream') : null,
        streams.length && mode() === 'radar' ? sel2('sectors', 'Radar sectors', [['streams', 'Sectors: streams'], ['labels', 'Sectors: labels']], prefs.sectors || 'streams') : null,
        multi('lane', 'Lane', 'Any lane', ['lane', 'lanes'], laneOptions),
        streams.length || prefs.stream.length ? multi('stream', 'Stream', 'Any stream', ['stream', 'streams'], streams.map(function (s) { return [s.slug, s.name]; }).concat([[NO_STREAM, 'No stream']])) : null,
        multi('state', 'State', 'Any state', ['state', 'states'], STATES.map(function (s) { return [s[0], s[1]]; })),
        c.labels.length || prefs.label.length ? multi('label', 'Label', 'Any label', ['label', 'labels'], c.labels.map(function (l) { return [l, l]; })) : null,
        c.assignees.length || prefs.assignee.length ? multi('assignee', 'Assignee', 'Anyone', ['assignee', 'assignees'], c.assignees.map(function (a) { return [a, a]; })) : null,
        sel('session', 'With or without a session', [['has', 'Has a session'], ['none', 'No session']]),
        h('label', { class: 'work-check', for: 'work-ready-only' }, ready, 'Ready only'),
        h('label', { class: 'work-check', for: 'work-hide-done' }, hideDone, 'Hide done'));
    }

    // byId finds an item of the view by ID; counts are the owner items' unblock counts. Both are made once per draw.
    var byId = {}, counts = {};
    function index() {
      byId = {};
      (view.items || []).forEach(function (it) { if (!byId[it.id]) byId[it.id] = it; });
      counts = unblockCounts(view.items);
    }

    // inert says whether a click landed on a control inside a card (a link to a blocker, Answer), which acts on its own.
    function inert(e) { return !!e.target.closest('a, button, select, input, textarea'); }

    // ownerMark is an owner item's badge and how many items wait on it.
    function ownerMark(item) {
      return h('span', { class: 'work-owner-mark' }, UI.badge('Owner', 'warn'), h('span', { class: 'sub', text: unblocksText(counts[item.id] || 0) }));
    }

    // reasonNode says why an item is blocked: "Waiting on you" and the owner item's title, its blockers as links, an
    // outside reason, the unresolved text or the latest note. links makes the blockers buttons that open their sheets.
    function reasonNode(item, links) {
      var why = blockReason(item, byId);
      if (!why.kind) return null;
      var more = why.more ? h('span', { class: 'sub', text: ' +' + why.more }) : null;
      if (why.kind === 'owner') {
        return h('span', { class: 'work-reason work-reason-owner' }, UI.badge('Waiting on you', 'bad'), ' ',
          links ? itemLink(why.owners[0].id, why.owners[0].title) : h('span', { text: why.text }), more);
      }
      if (why.kind === 'blockers') {
        var parts = ['Waits on '];
        why.blockers.forEach(function (id, i) { if (i) parts.push(', '); parts.push(links ? itemLink(id) : h('code', { text: id })); });
        return h('span', { class: 'work-reason' }, parts, more);
      }
      return h('span', { class: 'work-reason' + (why.kind === 'note' ? ' work-note' : ''), text: why.text }, more);
    }

    // answerButton opens an item's first open request inline; none when it has none.
    function answerButton(item, inSheet) {
      var r = openRequests(item, reqState.answered)[0];
      if (!r) return null;
      return h('button', { class: 'btn small work-answer', type: 'button', text: 'Answer', 'data-request': r.id, title: r.question,
        onclick: function (e) { e.stopPropagation(); answer(r, inSheet ? e.target : null); } });
    }

    function headNode(item) {
      var head = headText(item);
      if (!head) return null;
      var title = head.full + (head.branch ? ' on ' + head.branch : '') + (head.tip ? '' : ' (branch tip unavailable)');
      return h('span', { class: 'work-head-commit', 'data-head': head.full },
        h('code', { title: title, text: head.short }),
        head.stale ? h('span', { class: 'badge badge-warn', title: head.reason, 'aria-label': 'stale: ' + head.reason, text: 'stale' }) : null);
    }

    function card(item) {
      var note = latestNote(item);
      var owner = isOwnerItem(item);
      var why = blockReason(item, byId).kind;
      var reason = reasonNode(item, true);
      var node = h('div', { class: 'work-card' + (owner ? ' work-card-owner' : '') + (reason ? ' work-card-blocked' : ''), role: 'button', tabindex: '0',
        'data-focus-key': 'card-' + item.id, 'data-item': item.id },
        h('span', { class: 'work-card-top' }, h('code', { class: 'work-id', text: item.id }),
          item.priority !== undefined && item.priority !== null ? UI.badge('P' + item.priority, item.priority <= 1 ? 'warn' : 'muted') : null,
          item.ready ? UI.badge('ready', 'ok') : null),
        owner ? ownerMark(item) : null,
        reason,
        h('span', { class: 'work-title', text: item.title || item.id }),
        headNode(item),
        (item.labels || []).length ? h('span', { class: 'work-labels' }, item.labels.map(function (l) { return UI.badge(l, 'dim'); })) : null,
        item.assignee ? h('span', { class: 'sub', text: item.assignee }) : null,
        (item.sessions || []).length ? h('span', { class: 'work-chips' }, item.sessions.map(sessionChip)) : null,
        note && why !== 'note' ? h('span', { class: 'work-note', text: note }) : null,
        progressBar(itemProgress(item)),
        unresolvedNote(item) && why !== 'unresolved' ? h('span', { class: 'work-note work-unresolved', title: (item.unresolved || []).join('\n'), text: unresolvedNote(item) }) : null,
        answerButton(item, false));
      node.addEventListener('click', function (e) { if (!inert(e)) detail(item); });
      node.addEventListener('keydown', function (e) {
        if (e.target === node && (e.key === 'Enter' || e.key === ' ')) { e.preventDefault(); detail(item); }
      });
      return node;
    }

    // ownerStrip is the Waiting on you strip: the open owner items, the most rows unblocked first, each with Answer when
    // a request waits, else "Not asked yet". It is open while any waits, unless the owner closed it (prefs.owner, kept in
    // localStorage, so it stays closed after a reload), and closed and empty when every owner item is settled; a tracker
    // with no owner item has none.
    function ownerStrip(items) {
      var q = ownerQueue(items, reqState.answered);
      if (!q.total) return null;
      var open = prefs.owner !== 'closed' && q.open.length > 0;
      var d = h('details', { class: 'work-owner', 'data-owner-strip': '' },
        h('summary', { text: 'Waiting on you (' + q.open.length + ')', onclick: function () {
          // The toggle event fires after the click's task; a redraw in between builds a new strip from prefs, so the
          // choice is kept at the click, from the state the click is about to flip.
          if (q.open.length) { prefs.owner = d.open ? 'closed' : 'open'; save(); }
        } }),
        q.open.length ? h('ol', { class: 'work-owner-list' }, q.open.map(function (o) {
          return h('li', { 'data-item': o.item.id },
            h('button', { type: 'button', class: 'work-ready-item', onclick: function () { detail(o.item); } },
              h('span', { class: 'work-title', text: o.item.title || o.item.id }),
              h('span', { class: 'sub work-unblocks', text: unblocksText(o.unblocks) })),
            o.request ? h('button', { class: 'btn small work-answer', type: 'button', text: 'Answer', 'data-request': o.request.id, title: o.request.question,
              onclick: function () { answer(o.request, null); } })
              : h('span', { class: 'sub work-not-asked', text: 'Not asked yet' }));
        })) : h('p', { class: 'note', text: 'Nothing waits on you.' }));
      // Only the summary's click stores the choice: a toggle event also follows d.open = open here, and can reach a strip
      // a redraw has replaced.
      d.open = open;
      return d;
    }

    // answer opens a request inline: the Approvals page's card (requests.js), with its options, detail and files, in a
    // dialog of its own, or below the Answer button when in is that button inside the item's sheet. Answering uses the
    // answer route; the card then says "Answered", and the page stops attaching the request at once.
    function answer(r, inside) {
      var host = h('div', { class: 'work-request' }, UI.loading());
      var dlg = null;
      if (inside) {
        var old = inside.parentNode.querySelector('.work-request');
        if (old) old.remove();
        inside.insertAdjacentElement('afterend', host);
      } else {
        var closeBtn = UI.action('button', { class: 'btn small', type: 'button', text: 'Close', 'aria-label': 'Close the request' });
        dlg = h('dialog', { class: 'modal work-answer-sheet', 'aria-label': 'Answer: ' + r.question },
          h('div', { class: 'form' }, h('div', { class: 'work-sheet-head' }, h('h2', { text: 'Answer' }), closeBtn), host));
        closeBtn.addEventListener('click', function () { dlg.close(); });
        dlg.addEventListener('click', function (e) { if (e.target === dlg) dlg.close(); });
        dlg.addEventListener('close', function () { dlg.remove(); if (view) draw(); });
        document.body.appendChild(dlg);
        dlg.showModal();
      }
      var withCtx = ctx ? Promise.resolve(ctx) : root.LabSessions.context();
      Promise.all([API.request(r.id), withCtx]).then(function (got) {
        ctx = ctx || got[1];
        U.clear(host);
        host.appendChild(root.LabRequests.card(got[0].request, ctx, reqState, { expand: true, onAnswered: function () { if (!dlg) draw(); } }));
      }, function (err) {
        U.clear(host);
        host.appendChild(UI.errorBox(err));
      });
    }

    // board is the columns in a frame that scrolls sideways when they do not fit: a thin scrollbar stays visible, and
    // the frame's edge fades on the side where more columns are.
    // A column scrolls inside itself and draws COLUMN_PAGE cards at a time, so a long one does not make the page long.
    // archiveLine is "N archived · Show" (or Hide while they show), which reveals the archived done items in every view
    // and lane (work.md, "The Work page", Archived done items); nothing when there are none.
    function archiveLine(n, lane) {
      if (!n) return null;
      return h('p', { class: 'work-archived', 'data-lane': lane }, h('span', { text: archivedText(n) + ' · ' }),
        h('button', { class: 'btn small', type: 'button', 'data-focus-key': 'work-archived-' + lane, 'aria-pressed': String(!!prefs.older),
          'aria-label': (prefs.older ? 'Hide ' : 'Show ') + archivedText(n) + ' done items', text: prefs.older ? 'Hide' : 'Show',
          onclick: function () { prefs.older = !prefs.older; save(); drawItems(); } }));
    }

    // radarArchive is the radar panel's archive line, one node kept across draws, so a press on it that a snapshot's
    // redraw falls into still clicks.
    var radarArchiveLine = null;
    function radarArchive(n) {
      if (!radarArchiveLine) {
        var text = h('span'), button = h('button', { class: 'btn small', type: 'button', 'data-focus-key': 'work-archived-radar',
          onclick: function () { prefs.older = !prefs.older; save(); drawItems(); } });
        radarArchiveLine = { node: h('p', { class: 'work-archived', 'data-lane': 'radar' }, text, button), text: text, button: button };
      }
      var l = radarArchiveLine;
      l.node.hidden = !n;
      l.text.textContent = archivedText(n) + ' · ';
      l.button.textContent = prefs.older ? 'Hide' : 'Show';
      l.button.setAttribute('aria-pressed', String(!!prefs.older));
      l.button.setAttribute('aria-label', (prefs.older ? 'Hide ' : 'Show ') + archivedText(n) + ' done items');
      return l.node;
    }

    function board(items, lane, archivedN) {
      var grid = h('div', { class: 'work-board', 'data-scroll-key': 'work-board-' + lane }, columns(items, prefs).map(function (col) {
        var key = lane + ':' + col.state;
        var page = columnPage(col.items, colLimit[key]);
        var more = page.rest ? h('button', { class: 'btn small work-more', type: 'button', 'data-focus-key': 'work-more-' + key,
          text: 'Show ' + Math.min(COLUMN_PAGE, page.rest) + ' more (' + page.rest + ' left)',
          onclick: function () { colLimit[key] = page.shown.length + COLUMN_PAGE; drawItems(); } }) : null;
        return h('section', { class: 'work-col', 'aria-label': col.name },
          h('h3', { title: col.meaning }, col.name, h('span', { class: 'sub', text: ' ' + (col.items.length + col.more) +
            (col.state === 'done' && archivedN ? ' · ' + archivedText(archivedN) : '') })),
          h('div', { class: 'work-col-body', 'data-scroll-key': 'work-col-' + key },
            col.items.length ? page.shown.map(card) : h('p', { class: 'note', text: 'Nothing here.' }), more,
            col.more ? h('p', { class: 'note', text: 'and ' + col.more + ' more' }) : null,
            col.state === 'done' ? archiveLine(archivedN, lane) : null));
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

    function list(items, lane) {
      var rows = sortItems(items, prefs.sort, prefs.dir);
      return UI.table([
        { label: 'ID', sort: 'id', cell: function (it) { return h('code', { class: 'work-id', text: it.id }); } },
        { label: 'Title', cls: 'main', cell: function (it) {
          var note = latestNote(it);
          var waits = unresolvedNote(it);
          var reason = reasonNode(it, false);
          return h('div', null, isOwnerItem(it) ? ownerMark(it) : null, reason ? h('div', null, reason) : null, h('span', { text: it.title || it.id }), headNode(it),
            answerButton(it, false), note ? h('div', { class: 'work-note', text: note }) : null,
            waits ? h('div', { class: 'work-note work-unresolved', title: it.unresolved.join('\n'), text: waits }) : null, progressBar(itemProgress(it)));
        } },
        { label: 'Priority', sort: 'priority', cell: function (it) { return it.priority === undefined || it.priority === null ? '' : 'P' + it.priority; } },
        { label: 'State', sort: 'state', cell: function (it) { return h('span', null, stateBadge(it), it.ready ? UI.badge('ready', 'ok') : null); } },
        { label: 'Updated', sort: 'updated', cell: function (it) { return it.updated_at ? U.clock(it.updated_at) : ''; } },
        { label: 'Sessions', sort: 'session', cell: function (it) {
          return (it.sessions || []).length ? h('span', { class: 'work-chips' }, it.sessions.map(sessionChip)) : (it.assignee || '');
        } },
      ], rows, {
        empty: 'No item matches the filters.', scrollKey: 'work-list-' + lane, cls: 'work-list', onRow: detail,
        sort: { order: prefs.sort, dir: prefs.dir, onSort: function (k) {
          prefs.dir = prefs.sort === k && prefs.dir === 'asc' ? 'desc' : 'asc';
          prefs.sort = k; save(); draw();
        } },
      });
    }

    // readyPanel is a manual project's ready queue, a strip closed until opened, with a launch per item; a project with
    // a coordinator has none, since the coordinator launches, and its ready items carry their badge.
    function readyPanel(items) {
      var queue = readyQueue(items);
      if (!queue.length || !showsReady(p)) return null;
      var total = items.filter(function (it) { return it.ready; }).length;
      return h('details', { class: 'work-ready', 'data-key': 'work-ready' }, h('summary', { text: 'Ready (' + total + ')' + (total > queue.length ? ', the first ' + queue.length + ' by priority' : '') }),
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

    // --- the radar ---

    var radar = null, radarBox = null;
    // reqState is what the request cards keep between draws (requests.js): drafts, opened details and the requests
    // answered here, which the page stops attaching at once.
    var reqState = root.LabRequests ? root.LabRequests.newState() : { drafts: {}, expanded: {}, answered: {}, refused: {}, sending: {} };
    // colLimit is how many cards each board column draws, by state, after its "Show more".
    var colLimit = {};

    // itemCard is the card of an item; look is the blip the radar draws for it, which the card's glyph draws too.
    function itemCard(it, look) {
      var note = latestNote(it);
      return h('div', { class: 'rc' },
        h('div', { class: 'rc-head' }, root.LabRadar.glyph(look, 36), stateBadge(it), it.priority !== undefined && it.priority !== null ? UI.badge('P' + it.priority, it.priority <= 1 ? 'warn' : 'muted') : null,
          it.ready ? UI.badge('ready', 'ok') : null),
        h('div', { class: 'rc-name', text: it.id }),
        isOwnerItem(it) ? h('div', { class: 'rc-meta' }, ownerMark(it)) : null,
        reasonNode(it, false) ? h('div', { class: 'rc-meta' }, reasonNode(it, false)) : null,
        h('div', { class: 'rc-title', text: it.title || '' }),
        headNode(it),
        itemProgress(it) ? h('div', { class: 'rc-work' }, progressBar(itemProgress(it))) : null,
        note ? h('div', { class: 'rc-note', text: note }) : null,
        (it.sessions || []).length ? h('div', { class: 'work-chips rc-chips' }, it.sessions.map(sessionChip)) : null,
        answerButton(it, false),
        h('div', { class: 'rc-meta rc-always', text: [(it.labels || []).join(', '), it.assignee].filter(Boolean).join(' · ') }));
    }

    function itemText(it) {
      return [it.id, it.title, STATE_NAME[it.state] || it.state, it.priority !== undefined && it.priority !== null ? 'priority ' + it.priority : '',
        it.ready ? 'ready' : '', it.progress && it.progress.total ? it.progress.done + ' of ' + it.progress.total + ' done' : '',
        (it.sessions || []).length ? (it.sessions.length === 1 ? '1 session: ' : it.sessions.length + ' sessions: ') + it.sessions.map(function (x) { return x.handle; }).join(', ') : '',
        (it.labels || []).length ? 'labels ' + it.labels.join(', ') : ''].filter(Boolean).join(', ');
    }

    // ownerRequests are the requests that the owner items' rows answer, by ID.
    var ownerRequests = {};
    // ownerRows are the rows of Needs attention for every open owner item, the Waiting on you strip's, whatever the filters
    // show: the item's blip is selected from its row while it is shown, and Answer opens its request.
    function ownerRows() {
      ownerRequests = {};
      return ownerQueue(view.items, reqState.answered).open.map(function (o) {
        if (o.request) ownerRequests[o.request.id] = o.request;
        return { key: 'item:' + o.item.id, badge: 'Waiting on you', text: o.item.id, sub: [o.item.title || '', unblocksText(o.unblocks)].filter(Boolean).join(' · '),
          blip: o.item.id, answer: o.request ? { id: o.request.id, question: o.request.question } : null };
      });
    }

    // radarView draws the filtered items on the radar, which keeps its canvas between draws: by state from the edge
    // (backlog) to the centre (done), in a sector per first label, with a provider mark per session on the item.
    function radarView(all, now, limits) {
      var R = root.LabRadar;
      if (!radar) {
        var legend = workLegend();
        radar = R.scope({ onAnswer: function (id) { if (ownerRequests[id]) answer(ownerRequests[id], null); }, itemGroups: [['in_review', 'In review'], ['in_progress', 'In progress'], ['blocked', 'Blocked'], ['todo', 'To do'], ['backlog', 'Backlog'], ['done', 'Done'], ['canceled', 'Canceled'], ['unknown', 'Unknown']], toolbar: { storageKey: PREFS_KEY + '-radar', legend: legend }, states: R.READOUT.work, label: 'Work items on the radar', empty: 'No item matches the filters.', groupWords: { warn: 'blocked' }, onOpen: function (b) { detail(b.item); } });
        radarBox = h('div', { class: 'radar-layout' }, radar.node);
      }
      radar.setOwnerItems(ownerRows());
      radar.setFilterCount(filterCount(prefs));
      var shown = radarShown(all, prefs, now, limits);
      var archivedN = archivedCounts(all, prefs, now, limits, false).total;
      var groups = radarGroups(shown, sectorStreams(view, prefs));
      var tones = {};
      var blips = shown.map(function (it) {
        var tone = R.itemTone(it);
        tones[it.state] = (tones[it.state] || 0) + 1;
        var live = (it.sessions || []).filter(function (x) { return x.state !== 'ended'; });
        var need = workAttention(it);
        var look = { id: it.id, tone: tone, shape: isOwnerItem(it) ? 'square' : 'circle', ring: live.length ? '#e8edf7' : '', marks: live.map(function (x) { return R.providerMark(x.provider); }) };
        return {
          id: it.id, item: it, state: it.state, title: it.title || '', progress: itemProgress(it), markLabels: live.map(function (x) { return (x.provider === 'codex' ? 'Codex' : 'Claude Code') + ' · ' + x.handle + ' · ' + x.state; }), attention: need ? need.reason : '', attentionRank: need ? need.rank : 9, attentionTone: need ? need.tone : '', sector: groups.keyOf(it), r: R.itemRadius({ state: it.state, progress: itemProgress(it) }), tone: tone, shape: isOwnerItem(it) ? 'square' : 'circle', size: shown.length > 300 ? 2.6 : 3.6,
          ring: live.length ? '#e8edf7' : '', marks: live.map(function (x) { return R.providerMark(x.provider); }),
          label: it.id, sub: (it.title || '').length > 30 ? it.title.slice(0, 29) + '…' : it.title || '', rank: -(live.length * 1e13 + (it.updated_at || 0)),
          text: itemText(it), card: function () { return itemCard(it, look); },
        };
      });
      var words = STATES.filter(function (st) { return tones[st[0]]; }).map(function (st) { return tones[st[0]] + ' ' + st[1].toLowerCase(); });
      var caption = shown.length ? shown.length + (shown.length === 1 ? ' item' : ' items') + ' in ' + groups.sectors.length +
        (groups.sectors.length === 1 ? ' group' : ' groups') + ': ' + words.join(', ') + '. The closer to the centre, the nearer done.' : '';
      caption += ' ' + shown.length + ' of ' + view.items.length + ' shown.';
      if (radarBox.parentNode !== itemsHost) { itemsHost.appendChild(radarBox); radar.attached(); }
      var head = R.panelHead({ count: shown.length, noun: ['item', 'items'], sectors: groups.sectors.length, sectorNoun: ['group', 'groups'], total: view.items.length, extras: [] });
      if (archivedN) caption += ' ' + archivedText(archivedN) + (prefs.older ? ', shown.' : ', not shown.');
      radar.update(blips, groups.sectors.map(function (g) { return { key: g.key, name: g.name + ' · ' + g.count }; }), caption, { head: head, headAction: radarArchive(archivedN) });
    }

    // workLegend explains the work radar with the radar's own drawing of each mark.
    function workLegend() {
      var G = root.LabRadar.glyph;
      function key(blip, text) { return h('li', null, G(Object.assign({ id: text }, blip), 28), h('span', { text: text })); }
      return h('aside', { class: 'radar-legend', 'aria-label': 'Legend' },
        h('h2', { text: 'Reading the radar' }),
        h('p', { text: 'An item comes in from the edge as it moves on: backlog outside, then to do, in progress (further in as its checklist fills, or its session reports steps), in review, and done at the centre. Each sector is a first label.' }),
        h('ul', { class: 'rl-keys' },
          key({ tone: 'faint' }, 'Backlog or unknown, the outer ring'), key({ tone: 'idle' }, 'To do'), key({ tone: 'ok' }, 'In progress'),
          key({ tone: 'warn' }, 'Blocked, held mid-way: it pings'), key({ tone: 'info' }, 'In review, near the centre'), key({ tone: 'done' }, 'Done, at the centre')),
        h('ul', { class: 'rl-keys' },
          key({ tone: 'ok', ring: '#e8edf7', marks: [root.LabRadar.providerMark('claude')] }, 'A session works on it; the mark on the ring is its provider: a round dot for Claude Code'),
          key({ tone: 'ok', ring: '#e8edf7', marks: [root.LabRadar.providerMark('codex')] }, 'A square mark on the ring: a Codex session'),
          key({ tone: 'warn', shape: 'square' }, 'An owner item: a decision only you can make'),
          key({ tone: 'idle', group: 12 }, 'A group: items with no free place of their own; hover over it or tap it for the list')),
        h('p', { class: 'note', text: 'Hover over an item for its card; click to pin it, then use Open or Enter for its sheet. Arrow keys move between items.' }));
    }

    // makeStreamButton makes a stream of a Linear project no stream claims (work.md, "Streams"); the next view shows it.
    function makeStreamButton(proposal) {
      return h('button', { class: 'btn small work-make-stream', type: 'button', text: 'Make a stream', 'data-project': proposal.id,
        title: 'Make a stream of the Linear project ' + proposal.name, onclick: function (e) {
          e.stopPropagation();
          e.target.disabled = true;
          UI.run(API.addStream(p.id, SL.proposalBody(proposal)), 'Made the stream ' + proposal.name + '.').then(function (r) { if (!r) e.target.disabled = false; });
        } });
    }

    // dismissButton adds a Linear project the line proposes to the project's stream_skip (work.md, "Streams"): it is not
    // proposed again until the owner clears the list in Settings or makes a stream for it.
    function dismissButton(proposal) {
      var name = proposal.name || proposal.id;
      return h('button', { class: 'btn small work-dismiss-stream', type: 'button', text: 'Dismiss', 'data-dismiss': proposal.id,
        'aria-label': 'Dismiss the Linear project ' + name + ': do not propose a stream for it', onclick: function (e) {
          e.stopPropagation();
          e.target.disabled = true;
          UI.run(API.skipTrackerProject(p.id, proposal.id), 'Dismissed ' + name + '.').then(function (r) { if (!r) e.target.disabled = false; });
        } });
    }

    // proposalLine lists the Linear projects among the items that no stream claims, each with Make a stream and Dismiss.
    function proposalLine() {
      var list = (view && view.stream_proposals) || [];
      if (!list.length || !SL) return null;
      var parts = [list.length + (list.length === 1 ? ' Linear project has' : ' Linear projects have') + ' no stream: '];
      list.forEach(function (x, i) {
        if (i) parts.push(', ');
        parts.push(h('span', { class: 'work-proposal', text: (x.name || x.id) + ' (' + x.count + ') ' }), makeStreamButton(x), ' ', dismissButton(x));
      });
      return h('p', { class: 'note work-proposals', role: 'status' }, parts);
    }

    var itemsHost = h('div');
    function drawItems() {
      index();
      prefs._streams = groupStreams(view, prefs);
      var now = Date.now(), limits = archiveLimits(p);
      if (mode() === 'radar') {
        if (!radarBox || radarBox.parentNode !== itemsHost) U.clear(itemsHost);
        radarView(view.items, now, limits);
        return;
      }
      var items = mode() === 'board' ? filterItems(view.items, prefs, now, limits, true) : listShown(view.items, prefs, now, limits);
      var archivedN = archivedCounts(view.items, prefs, now, limits, true).lanes;
      var restore = UI.captureState(itemsHost);
      U.clear(itemsHost);
      itemsHost.appendChild(h('div', { class: 'work-lanes' }, lanes(items, view.items, prefs.lane, prefs._streams).map(function (lane) {
        var counts = lane.counts, gone = archivedN[lane.key] || 0;
        return h('section', { class: 'work-lane', 'data-lane': lane.key, 'aria-label': lane.name },
          h('div', { class: 'work-lane-head' }, h('h2', { text: lane.name }),
            lane.stream ? h('span', { class: 'sub work-lane-scope', text: lane.stream.scope_kind === 'tracker_project' ? 'Linear project' : lane.stream.scope_kind === 'label' ? 'label ' + lane.stream.scope_ref : 'paths only' }) : null,
            lane.proposal ? makeStreamButton(lane.proposal) : null,
            h('span', { class: 'work-lane-counts', text: counts.in_progress + ' in progress · ' + counts.in_review + ' in review · ' + counts.blocked + ' blocked' +
              (gone ? ' · ' + archivedText(gone) : '') })),
          lane.items.length ? (mode() === 'board' ? board(lane.items, lane.key, gone) : h('div', null, list(lane.items, lane.key), archiveLine(gone, lane.key))) :
            h('div', null, h('p', { class: 'note empty', text: 'No items in this lane match the filters.' }), archiveLine(gone, lane.key)));
      })));

      restore();
    }

    function draw() {
      if (!shown) return;
      header();
      if (radar && mode() !== 'radar') radar.hideControls();
      var restore = UI.captureState(body);
      // The items host, and the radar in it, stays in the page while it shows again: a press on the radar (or on its bar)
      // that a redraw falls into does not click if the radar is taken out of the page and put back, however briefly. What
      // lies above it is rebuilt before it, and what lies below it is added after it, which is the order of a clean page.
      var keep = view && view.items.length ? itemsHost : null;
      Array.prototype.slice.call(body.childNodes).forEach(function (child) { if (child !== keep) body.removeChild(child); });
      var before = keep && keep.parentNode === body ? keep : null;
      function put(node) { body.insertBefore(node, before); }
      if (!view) { body.appendChild(UI.loading()); return; }
      if (view.tracker && view.tracker.kind === 'none') {
        put(h('p', { class: 'note', text: 'This project has no tracker: the items are what its sessions named with atc_progress. Choose Beads or task files in Settings to see the whole backlog.' }));
      } else if (view.reading && !view.items.length) {
        put(h('p', { class: 'note', text: 'Reading the tracker…' }));
      }
      if (view.dropped) put(h('p', { class: 'note', text: omissionNotice(view) }));
      var proposals = proposalLine();
      if (proposals) put(proposals);
      index();
      var ready = readyPanel(view.items);
      if (ready && mode() !== 'radar') put(ready);
      var strip = ownerStrip(view.items);
      if (strip && mode() !== 'radar') put(strip);
      if (view.items.length) {
        var controls = filters(view.items);
        // The radar takes the controls into its options once it has drawn, and they are never in the page above it while it
        // measures: they would take room from its square, which it would give back at the next frame.
        if (mode() !== 'radar') put(controls);
        if (itemsHost.parentNode !== body) body.appendChild(itemsHost);
        drawItems();
        if (radar && mode() === 'radar') radar.setControls([controls]);
        else if (radar) radar.hideControls();
      } else if (!view.reading && view.tracker && view.tracker.kind !== 'none' && !view.error) {
        put(h('p', { class: 'note empty', text: 'The tracker holds no item.' }));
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
      var closeBtn = UI.action('button', { class: 'btn small', type: 'button', text: 'Close', 'aria-label': 'Close the item' });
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

    // itemLink opens an item's sheet, from a card or from another sheet; text is the link's text, the ID by default.
    function itemLink(id, text) {
      var target = byId[id] || (view.items || []).filter(function (x) { return x.id === id; })[0];
      if (!target) return h('code', { text: text || id });
      return h('button', { type: 'button', class: 'link-btn' + (text && text !== id ? ' link-title' : ''), text: text || id, 'data-item-link': id, onclick: function (e) {
        e.stopPropagation();
        var d = e.target.closest('dialog');
        if (d) d.close();
        detail(target);
      } });
    }

    function fill(content, item, err) {
      U.clear(content);
      var children = (view.items || []).filter(function (x) { return x.parent === item.id; });
      var waitedBy = (view.items || []).filter(function (x) { return (x.blocked_by || []).indexOf(item.id) >= 0; });
      var reason = reasonNode(item, true);
      if (isOwnerItem(item)) content.appendChild(h('p', { class: 'work-sheet-reason' }, ownerMark(item)));
      if (reason) content.appendChild(h('p', { class: 'work-sheet-reason' }, reason));
      var requests = openRequests(item, reqState.answered);
      if (requests.length) {
        content.appendChild(h('div', { class: 'work-sheet-requests' }, requests.map(function (r) {
          return h('div', { class: 'work-sheet-request' }, h('span', { class: 'sub', text: 'Asked: ' }), h('span', { text: r.question }), ' ',
            h('button', { class: 'btn small work-answer', type: 'button', text: 'Answer', 'data-request': r.id, onclick: function (e) { answer(r, e.target); } }));
        })));
      } else if (isOwnerItem(item) && !isClosed(item.state)) {
        content.appendChild(h('p', { class: 'note work-not-asked', text: 'Not asked yet: no open request names this owner item.' }));
      }
      content.appendChild(UI.facts([
        ['State', h('span', null, stateBadge(item), item.state_label && item.state !== 'unknown' ? h('span', { class: 'sub', text: ' ' + item.state_label }) : null, item.ready ? UI.badge('ready', 'ok') : null)],
        ['Head', headNode(item)],
        ['Review', item.head && item.head.stale ? item.head.reason : ''],
        ['Branch', item.head && item.head.branch || ''],
        ['Branch tip', item.head && item.head.tip ? h('code', { class: 'work-commit-full', text: item.head.tip }) : ''],
        ['Base', item.head && item.head.base || ''],
        ['Base tip', item.head && item.head.base_tip ? h('code', { class: 'work-commit-full', text: item.head.base_tip }) : ''],
        ['Priority', item.priority === undefined || item.priority === null ? '' : 'P' + item.priority],
        ['Type', item.type || ''],
        ['Labels', (item.labels || []).join(', ')],
        ['Assignee', item.assignee || ''],
        ['File', fileLink(item)],
        ['Parent', item.parent ? itemLink(item.parent) : ''],
        ['Children', children.length ? h('span', { class: 'work-links' }, children.map(function (c) { return itemLink(c.id); })) : ''],
        ['Waiting on you', (item.waits_on_owner || []).length ? h('span', { class: 'work-links' }, item.waits_on_owner.map(function (id) { return itemLink(id, (byId[id] && byId[id].title) || id); })) : ''],
        ['Waits on', (item.blocked_by || []).filter(function (id) { return (item.waits_on_owner || []).indexOf(id) < 0; }).length
          ? h('span', { class: 'work-links' }, item.blocked_by.filter(function (id) { return (item.waits_on_owner || []).indexOf(id) < 0; }).map(function (id) { return itemLink(id); })) : ''],
        ['Outside', (item.outside || []).length ? h('ul', { class: 'work-unresolved-list' }, item.outside.map(function (o) { return h('li', { text: 'the ' + o.who + ': ' + o.what }); })) : ''],
        ['Also waits on', (item.unresolved || []).length ? h('ul', { class: 'work-unresolved-list' }, item.unresolved.map(function (u) { return h('li', { text: u }); })) : ''],
        [isOwnerItem(item) ? 'Unblocks' : 'Waited on by', waitedBy.length ? h('span', { class: 'work-links' }, waitedBy.map(function (w) { return itemLink(w.id); })) : ''],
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
      // The checklist is the body's own when the body is shown, so it shows once.
      var body = bodyWithoutTitle(item.body, item.title);
      if ((item.checklist || []).length && !body) {
        content.appendChild(h('h3', { text: 'Checklist' }));
        content.appendChild(h('ul', { class: 'work-checklist' }, item.checklist.map(function (c) {
          return h('li', { class: c.done ? 'done' : '' }, h('span', { 'aria-hidden': 'true', text: c.done ? '☑ ' : '☐ ' }), c.text);
        })));
      }
      // The body is markdown, rendered safe; a ledger row's is its cells, a field each with its value's markdown.
      var fields = body ? ledgerFields(body) : null;
      if (fields) {
        content.appendChild(h('h3', { text: 'Row' }));
        content.appendChild(h('dl', { class: 'work-fields' }, fields.map(function (f) {
          return [h('dt', { text: f.name }), h('dd', null, f.value ? root.LabMarkdown.render(f.value) : '')];
        })));
      } else if (body) {
        content.appendChild(root.LabMarkdown.render(body));
      }
      if (err) content.appendChild(h('p', { class: 'note', text: 'The body could not be read: ' + UI.messageOf(err) }));
      if (root.LabDesign && root.LabDesign.on()) content.insertBefore(root.LabDesign.itemConversation(p, item), content.firstChild);
    }

    function onVisibility() { if (document.hidden) close(); else if (shown) open(); }
    document.addEventListener('visibilitychange', onVisibility);

    return {
      node: node,
      headerControls: headerControls,
      setContext: function (c) { ctx = c; },
      // update takes the project as read again: a change to its archive limits (G36) redraws the items at once, and one
      // to its autonomy (which the ready queue and its launch buttons follow) redraws the page.
      update: function (project) {
        var before = p;
        p = project || p;
        if (!shown) return;
        if (!view) { header(); return; }
        if (before && before.autonomy !== p.autonomy) { draw(); return; }
        if (before && (before.done_keep_days !== p.done_keep_days || before.done_max_items !== p.done_max_items)) drawItems();
      },
      show: function () { shown = true; draw(); open(); },
      hide: function () { shown = false; close(); },
      stop: function () { shown = false; close(); document.removeEventListener('visibilitychange', onVisibility); if (radar) radar.stop(); },
    };
  }

  root.LabWork = { panel: panel, logic: X, errorHelp: errorHelp, summaryText: summaryText };
})(typeof window !== 'undefined' ? window : globalThis);
