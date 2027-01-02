// The owner's broadcasts in the web UI (messaging.md, "Owner broadcasts"; console-api.md, "Broadcasts in the UI", "The
// radar"): the composer that the Sessions radar's panel and the Sessions page's dialog share, and the pages #/broadcasts
// and #/broadcasts/{id}. The first half is pure and tested by broadcast.test.js: the selection in words, the filter, the
// chosen set, the Send button's state, the preview's notes and the confirmation's text. The second is the DOM.
(function (root) {
  'use strict';
  var Sel = root.LabSelection || (typeof require === 'function' ? require('./selection.js') : {});
  var Conv = root.LabConversation || (typeof require === 'function' ? require('./conversation.js') : {});

  var CAP = 50;                       // recipients of one broadcast, and sessions chosen on the radar
  var FILTER_KEY = 'lab-ui-broadcast-filter';
  var PREVIEW_DELAY = 300;            // after a change of the selection
  var LIVE_DELAY = 1000;              // after a session, project, machine or hands-off event, and after a message event
  var MIN_ROWS = 4, MAX_ROWS = 10;    // the message box's height in rows: from 4, growing with its text to 10
  var RATE_SLACK = 250;               // past the end of a rate limit's wait, before the preview is read again
  var ROLES = [['all', 'All roles'], ['coordinators', 'Coordinators'], ['workers', 'Workers'], ['roles', 'Project roles'], ['driven', 'My own sessions']];
  var STATES = [['starting', 'Starting'], ['working', 'Working'], ['waiting_for_input', 'Waiting for input'], ['idle', 'Idle']];
  var ROLE_WORDS = { all: 'All sessions', coordinators: 'Coordinators', workers: 'Workers', roles: 'Project roles', driven: 'My own sessions' };
  var STATE_WORDS = { starting: 'starting', working: 'working', waiting_for_input: 'waiting for input', idle: 'idle' };
  var PLAIN_ROLES = { coordinator: 1, worker: 1, driven: 1 };

  // --- the selection ---

  function defaultFilter() { return { role: 'all', role_slug: '', project: '', stream: '', machine: '', states: [], include_nested: false }; }

  // normalizeFilter reads a remembered filter, keeping only what the form can show.
  function normalizeFilter(saved) {
    var f = defaultFilter();
    if (!saved || typeof saved !== 'object') return f;
    if (ROLES.some(function (r) { return r[0] === saved.role; })) f.role = saved.role;
    if (f.role === 'roles' && typeof saved.role_slug === 'string') f.role_slug = saved.role_slug;
    if (typeof saved.project === 'string') f.project = saved.project;
    if (f.project && typeof saved.stream === 'string') f.stream = saved.stream;
    if (typeof saved.machine === 'string') f.machine = saved.machine;
    if (Array.isArray(saved.states)) f.states = STATES.map(function (s) { return s[0]; }).filter(function (s) { return saved.states.indexOf(s) >= 0; });
    f.include_nested = saved.include_nested === true;
    return f;
  }

  // selectionOf is the filter as the routes take it: a field that names nothing is left out.
  function selectionOf(filter) {
    var f = normalizeFilter(filter), select = {};
    if (f.role !== 'all') select.role = f.role;
    if (f.role === 'roles' && f.role_slug) select.role_slug = f.role_slug;
    if (f.project) select.project = f.project;
    if (f.project && f.stream) select.stream = f.stream;
    if (f.machine) select.machine = f.machine;
    if (f.states.length) select.states = f.states.slice();
    if (f.include_nested) select.include_nested = true;
    return select;
  }

  function lanesSelection(ids) { return { lanes: (ids || []).slice() }; }

  // describe is a selection in words: the role, the project, the machine, the states and the nested sessions, joined with
  // " · "; a filter that names nothing is "All sessions"; chosen sessions are counted.
  function describe(select) {
    select = select || {};
    if (select.lanes && select.lanes.length) return select.lanes.length + (select.lanes.length === 1 ? ' chosen session' : ' chosen sessions');
    var parts = [];
    if (select.role === 'roles' && select.role_slug) parts.push('Role ' + select.role_slug);
    else if (select.role && select.role !== 'all' && ROLE_WORDS[select.role]) parts.push(ROLE_WORDS[select.role]);
    if (select.project) parts.push(select.project + (select.stream ? ' · stream ' + select.stream : ''));
    if (select.machine) parts.push('on ' + select.machine);
    var states = (select.states || []).map(function (s) { return STATE_WORDS[s] || String(s).replace(/_/g, ' '); });
    if (states.length) parts.push(states.join(' or '));
    if (select.include_nested) parts.push('with nested');
    return parts.length ? parts.join(' · ') : ROLE_WORDS.all;
  }

  // roleSlugs are the roles of the live sessions that are neither a coordinator, a worker nor the owner's own, sorted.
  function roleSlugs(sessions) {
    var seen = {};
    (sessions || []).forEach(function (s) { if (isLive(s) && s.role && !PLAIN_ROLES[s.role]) seen[s.role] = true; });
    return Object.keys(seen).sort();
  }

  // --- the chosen sessions ---

  function isLive(s) { return !!s && s.state !== 'ended' && s.state !== 'failed'; }

  // toggleChosen adds the lane to the chosen set or takes it out. The set holds at most 50; a toggle past that is
  // refused and changes nothing. The answer is {ids, added (true, false, or null when refused), refused}.
  function toggleChosen(ids, lane, max) {
    var list = (ids || []).slice(), at = list.indexOf(lane), limit = max || CAP;
    if (at >= 0) { list.splice(at, 1); return { ids: list, added: false, refused: false }; }
    if (list.length >= limit) return { ids: list, added: null, refused: true };
    list.push(lane);
    return { ids: list, added: true, refused: false };
  }

  // pruneChosen drops the chosen lanes that are not live in the sessions read: {ids: what stays, left: what left}.
  function pruneChosen(ids, sessions) {
    var live = {};
    (sessions || []).forEach(function (s) { if (isLive(s)) live[s.lane_id] = true; });
    var stay = [], left = [];
    (ids || []).forEach(function (id) { (live[id] ? stay : left).push(id); });
    return { ids: stay, left: left };
  }

  function chosenWords(n) { return n + (n === 1 ? ' session chosen' : ' sessions chosen'); }

  // chosenRows describes the chosen sessions for the composer: from what is known of each, and hidden when the page's
  // filters do not show it.
  function chosenRows(ids, known, shown) {
    return (ids || []).map(function (id) {
      var s = known[id] || {};
      return { id: id, handle: s.handle || id, project: s.project || '', state: s.state || '', hidden: !!shown && !shown.has(id) };
    });
  }

  // --- the preview and Send ---

  function sessionsWord(n) { return n + (n === 1 ? ' session' : ' sessions'); }

  function atLimit(rate) { return !!rate && typeof rate.max === 'number' && rate.used >= rate.max; }

  // rateWait is how many milliseconds of a rate limit's wait are left, elapsed after the rate was read: 0 while the owner
  // is under the limit or the rate names no wait.
  function rateWait(rate, elapsed) {
    if (!atLimit(rate) || !(rate.retry_after_ms > 0)) return 0;
    return Math.max(0, rate.retry_after_ms - (elapsed || 0));
  }

  // rateLine is the sentence of the rate limit, or '' while the owner is under it.
  function rateLine(rate, now) {
    if (!atLimit(rate)) return '';
    var at = Conv.timeLabel((now === undefined ? Date.now() : now) + (rate.retry_after_ms || 0), now);
    return 'You sent ' + rate.max + ' broadcasts in the last hour. The next can go at ' + at + '.';
  }

  // previewNotes is what the preview says about itself: the count, the flags, the hands-off note, how many recipients
  // the page's filters hide (shown is a set of the lanes the radar shows, or null where there is none), and the empty
  // and over-cap sentences.
  function previewNotes(p, shown, now) {
    p = p || {};
    var recipients = p.recipients || [];
    var paused = recipients.filter(function (r) { return r.paused; }).length;
    var unreachable = recipients.filter(function (r) { return r.unreachable; }).length;
    var flags = [];
    if (paused) flags.push(paused + ' paused');
    if (unreachable) flags.push(unreachable + ' unreachable');
    var hidden = shown ? recipients.filter(function (r) { return !shown.has(r.lane_id); }).length : 0;
    var count = typeof p.count === 'number' ? p.count : recipients.length;
    return {
      count: sessionsWord(count), flags: flags.join(' · '),
      handsOff: p.hands_off ? 'Hands off is on; owner messages still reach sessions.' : '',
      hidden: hidden ? hidden + ' of them are hidden by the page\'s filters' : '',
      empty: count === 0 ? 'No session matches.' : '',
      overCap: p.over_cap ? 'At most ' + (p.cap || CAP) + ' sessions. Narrow the filter.' : '',
      rate: rateLine(p.rate, now),
    };
  }

  // sendState says what the Send button is: "Send to <n>" ("Send" while there is none), and on only with recipients
  // that are within the cap, under the rate limit, with text, and a preview that is read (reading: there is none yet),
  // is not of a selection that has changed since (pending) and has not failed.
  function sendState(s) {
    var n = s.count || 0;
    var enabled = n > 0 && !s.over_cap && !atLimit(s.rate) && String(s.body || '').trim() !== '' && !s.reading && !s.pending && !s.failed && !s.sending;
    return { label: n ? 'Send to ' + sessionsWord(n) : 'Send', enabled: enabled };
  }

  // confirmText is the confirmation of a send: its title, which names the count, and its lines.
  function confirmText(preview, select) {
    var n = (preview && preview.count) || 0;
    var skipped = ((preview && preview.skipped) || []).length;
    var paused = ((preview && preview.recipients) || []).filter(function (r) { return r.paused; }).length;
    var lines = [describe(select), 'Each session gets this message as its own copy.'];
    if (skipped) lines.push(skipped === 1 ? '1 matching session cannot receive and is skipped.' : skipped + ' matching sessions cannot receive and are skipped.');
    if (paused) lines.push(paused === 1 ? '1 is in a paused project.' : paused + ' are in a paused project.');
    return { title: 'Send to ' + sessionsWord(n) + '?', submit: 'Send to ' + n, lines: lines };
  }

  // skippedText is a skipped session: its handle (the text given, for a session that was not found) and its sentence.
  function skippedText(s) { return (s.handle || s.lane_id) + ': ' + s.reason; }

  // idKeeper makes the broadcast's ID at the first confirmation and keeps it for every retry, until the broadcast is
  // sent or what it names (the text, the files or the selection) changes.
  function idKeeper(make) {
    var id = '', sig = '';
    return {
      take: function (signature) {
        if (!id || sig !== signature) { id = make(); sig = signature; }
        return id;
      },
      reset: function () { id = ''; sig = ''; },
    };
  }

  function signature(select, body, files) {
    return JSON.stringify([select, body, (files || []).map(function (f) { return [f.name, f.size, f.lastModified]; })]);
  }

  // --- counts and the pages ---

  // countParts are the counts of a broadcast as "4 sent · 2 replied · 1 waiting": a part is left out when it is 0.
  function countParts(c) {
    c = c || {};
    return [[c.recipients, 'sent', false], [c.replied, 'replied', false], [c.waiting, 'waiting', false], [c.failed, 'failed', true], [c.skipped, 'skipped', false]]
      .filter(function (p) { return p[0] > 0; }).map(function (p) { return { text: p[0] + ' ' + p[1], bad: p[2] }; });
  }
  function countsText(c) { return countParts(c).map(function (p) { return p.text; }).join(' · '); }

  // lastLine is the line under Send about the broadcast just sent.
  function lastLine(b) {
    var c = (b && b.counts) || {};
    return 'Last broadcast: ' + (c.recipients || 0) + ' sent · ' + (c.replied || 0) + ' replied · ' + (c.waiting || 0) + ' waiting';
  }

  function cutText(text, n) {
    var chars = Array.from(String(text || '').replace(/\s+/g, ' ').trim());
    return chars.length > n ? chars.slice(0, n).join('') + '…' : chars.join('');
  }

  // newestReply is the last of a recipient's replies (they come oldest first), or null.
  function newestReply(row) {
    var replies = (row && row.replies) || [];
    return replies.length ? replies[replies.length - 1] : null;
  }

  // --- the DOM ---

  function stored() {
    try { return normalizeFilter(JSON.parse(root.localStorage.getItem(FILTER_KEY) || '{}')); } catch (e) { return defaultFilter(); }
  }
  function keep(filter) { try { root.localStorage.setItem(FILTER_KEY, JSON.stringify(filter)); } catch (e) { /* private mode */ } }

  // composer builds the form of a broadcast and the list of its recipients, which the radar's panel puts in two columns
  // and the dialog stacks. opts: {mode ('panel' or 'dialog'), source ('filter' or 'chosen'), data() answering
  // {projects, machines, sessions}, chosen {ids(), known(id), remove(id), clear()} (the radar's), shown() (a set of the
  // lanes the page shows, or null), onPreview(ids) (the recipients of the newest preview), onSent({select, result}),
  // onCancel(), onClose() (the panel's Close icon button in the form's head)}. It answers {form, recipients, stop(), refresh(), source(), setSource(source)}.
  function composer(opts) {
    var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, Live = root.LabLive, M = root.LabMessages, h = U.h;
    var panel = opts.mode !== 'dialog';
    var filter = stored();
    var source = panel && opts.source === 'chosen' ? 'chosen' : 'filter';
    var preview = null, failed = null, reading = false, pending = false, seq = 0, selection = 0, sending = false, rateOverride = null, rateRead = 0, sendError = '';
    var keeper = idKeeper(U.ulid), uploaded = null, last = null;
    var timer = null, rateTimer = null, stopLast = null, stopped = false;

    // --- the recipients ---
    var countNode = h('p', { class: 'bc-count', role: 'status', 'aria-live': 'polite' });
    var flagsNode = h('p', { class: 'note bc-flags' });
    var infoNode = h('div', { class: 'bc-info' });
    var listNode = h('ul', { class: 'bc-list', 'data-scroll-key': 'bc-recipients' });
    var skippedNode = h('details', { class: 'bc-skipped', open: true });
    var recipients = h('section', { class: 'bc-recipients', 'aria-label': 'Recipients' }, countNode, flagsNode, infoNode, listNode, skippedNode);

    function roleLabel(role) { return root.LabRadar ? root.LabRadar.roleInfo(role).label : role; }

    function drawRecipients() {
      var data = opts.data();
      var byProject = {};
      (data.projects || []).forEach(function (p) { byProject[p.slug] = p; });
      var notes = previewNotes(preview && Object.assign({}, preview, rateOverride ? { rate: rateOverride } : {}), opts.shown ? opts.shown() : null, rateRead || Date.now());
      var hasPreview = !!preview;
      countNode.textContent = hasPreview ? notes.count : (reading || pending ? 'Reading…' : '');
      flagsNode.textContent = notes.flags;
      flagsNode.classList.toggle('hidden', !notes.flags);
      U.clear(infoNode);
      [notes.handsOff, notes.hidden, hasPreview ? notes.empty : '', notes.overCap, notes.rate].filter(Boolean).forEach(function (t) { infoNode.appendChild(h('p', { class: 'note', text: t })); });
      if (failed) infoNode.appendChild(h('p', { class: 'form-error', role: 'alert', text: UI.messageOf(failed) }));
      U.clear(listNode);
      ((preview && preview.recipients) || []).forEach(function (r) {
        listNode.appendChild(h('li', { class: 'bc-row' },
          h('span', { class: 'handle', text: r.handle }),
          h('span', { class: 'sub', text: roleLabel(r.role) }),
          r.project ? UI.projectChip(byProject[r.project] || { slug: r.project }) : null,
          h('span', { class: 'sub', text: r.machine }),
          UI.stateBadge(r.state),
          r.paused ? UI.badge('Paused', 'warn') : null, r.unreachable ? UI.badge('Unreachable', 'bad') : null));
      });
      listNode.classList.toggle('hidden', !listNode.children.length);
      U.clear(skippedNode);
      var skipped = (preview && preview.skipped) || [];
      skippedNode.classList.toggle('hidden', !skipped.length);
      if (skipped.length) {
        skippedNode.appendChild(h('summary', { text: 'Skipped (' + skipped.length + ')' }));
        skippedNode.appendChild(h('ul', { class: 'bc-skip-list' }, skipped.map(function (s) { return h('li', { text: skippedText(s) }); })));
      }
    }

    // --- the selection ---
    function chosenIds() { return opts.chosen ? opts.chosen.ids() : []; }
    function currentSelect() { return source === 'chosen' ? lanesSelection(chosenIds()) : selectionOf(filter); }

    var sourceGroup = panel ? h('div', { class: 'bc-source view-toggle', role: 'group', 'aria-label': 'Recipients' }) : null;
    var filterBox = h('div', { class: 'bc-filter' });
    var chosenBox = h('div', { class: 'bc-chosen' });
    var roleSelect = h('select', { 'aria-label': 'Role', onchange: function () { filter.role = roleSelect.value; filter.role_slug = ''; changed(); } },
      ROLES.map(function (r) { return h('option', { value: r[0], text: r[1] }); }));
    var slugSelect = h('select', { 'aria-label': 'Project role', onchange: function () { filter.role_slug = slugSelect.value; changed(); } });
    var projectSelect = h('select', { 'aria-label': 'Project', onchange: function () { filter.project = projectSelect.value; filter.stream = ''; changed(); } });
    var streamSelect = h('select', { 'aria-label': 'Stream', onchange: function () { filter.stream = streamSelect.value; changed(); } });
    var streamField = h('label', { class: 'bc-field' }, h('span', { text: 'Stream' }), streamSelect);
    var machineSelect = h('select', { 'aria-label': 'Machine', onchange: function () { filter.machine = machineSelect.value; changed(); } });
    var nestedBox = h('input', { type: 'checkbox', onchange: function () { filter.include_nested = nestedBox.checked; changed(); } });
    var stateChips = h('div', { class: 'chips bc-states', role: 'group', 'aria-label': 'State' }, STATES.map(function (s) {
      return h('button', { type: 'button', class: 'chip', 'data-state': s[0], text: s[1], 'aria-pressed': 'false', onclick: function () {
        var at = filter.states.indexOf(s[0]);
        if (at >= 0) filter.states.splice(at, 1); else filter.states.push(s[0]);
        filter.states = STATES.map(function (x) { return x[0]; }).filter(function (x) { return filter.states.indexOf(x) >= 0; });
        changed();
      } });
    }));
    var slugField = h('label', { class: 'bc-field' }, h('span', { text: 'Project role' }), slugSelect);
    var roleHint = h('p', { class: 'note bc-role-hint', id: 'bc-role-hint-' + U.ulid(), text: 'All roles leaves out your own sessions.' });
    roleSelect.setAttribute('aria-describedby', roleHint.id);
    filterBox.appendChild(h('label', { class: 'bc-field' }, h('span', { text: 'Role' }), roleSelect));
    filterBox.appendChild(roleHint);
    filterBox.appendChild(slugField);
    filterBox.appendChild(h('label', { class: 'bc-field' }, h('span', { text: 'Project' }), projectSelect));
    filterBox.appendChild(streamField);
    filterBox.appendChild(h('label', { class: 'bc-field' }, h('span', { text: 'Machine' }), machineSelect));
    filterBox.appendChild(h('div', { class: 'bc-field' }, h('span', { text: 'State' }), stateChips));
    filterBox.appendChild(h('label', { class: 'toggle bc-nested' }, nestedBox, ' Include nested sessions'));

    function setOptions(select, options, value) {
      U.clear(select);
      options.forEach(function (o) { select.appendChild(h('option', { value: o[0], text: o[1] })); });
      select.value = value;
      return select.value === value;
    }

    // syncFilter fills the menus from what the page knows now and shows the filter in them. A project, machine or role
    // that is not offered any more falls back to the default, and the remembered filter follows.
    function syncFilter() {
      var data = opts.data();
      var projects = (data.projects || []).filter(function (p) { return !p.archived_at; }).map(function (p) { return p.slug; }).sort();
      var machines = (data.machines || []).filter(function (m) { return m.status !== 'revoked'; }).map(function (m) { return m.name; }).sort();
      var slugs = roleSlugs(data.sessions);
      var fixed = false;
      if (!setOptions(projectSelect, [['', 'All projects']].concat(projects.map(function (p) { return [p, p]; })), filter.project)) { filter.project = ''; fixed = true; }
      // A project with streams offers them (messaging.md, "Owner broadcasts"); a project without hides the field.
      var chosenProject = (data.projects || []).filter(function (p) { return p.slug === filter.project; })[0];
      var streams = ((chosenProject && chosenProject.streams) || []).map(function (s) { return s.slug; });
      if (!setOptions(streamSelect, [['', 'Any stream']].concat(streams.map(function (s) { return [s, s]; })), filter.stream)) { filter.stream = ''; fixed = true; }
      streamField.classList.toggle('hidden', !streams.length);
      if (!setOptions(machineSelect, [['', 'Any machine']].concat(machines.map(function (m) { return [m, m]; })), filter.machine)) { filter.machine = ''; fixed = true; }
      if (!setOptions(slugSelect, [['', 'Any project role']].concat(slugs.map(function (s) { return [s, s]; })), filter.role_slug)) { filter.role_slug = ''; fixed = true; }
      roleSelect.value = filter.role;
      slugField.classList.toggle('hidden', filter.role !== 'roles');
      Array.prototype.forEach.call(stateChips.children, function (chip) { chip.setAttribute('aria-pressed', String(filter.states.indexOf(chip.getAttribute('data-state')) >= 0)); });
      nestedBox.checked = filter.include_nested;
      if (fixed) keep(filter);
    }

    // The chosen sessions and the source buttons are built once and updated in place, so that a refresh keeps the focus
    // and the press that is under way on the button it lands on.
    var chosenList = h('ul', { class: 'bc-chosen-list' });
    var chosenClear = h('button', { type: 'button', class: 'btn small', text: 'Clear', onclick: function () { opts.chosen.clear(); } });
    var chosenHint = h('p', { class: 'note' });
    var chosenRowsById = Object.create(null);
    if (panel && opts.chosen) {
      chosenBox.appendChild(chosenList);
      chosenBox.appendChild(h('div', { class: 'btn-row' }, chosenClear));
      chosenBox.appendChild(chosenHint);
    }
    var sourceButtons = Object.create(null);
    if (sourceGroup) {
      [['filter', 'By filter'], ['chosen', 'Chosen']].forEach(function (s) {
        sourceButtons[s[0]] = h('button', { type: 'button', class: 'seg-btn', 'data-source': s[0], onclick: function () { setSource(s[0]); } });
        sourceGroup.appendChild(sourceButtons[s[0]]);
      });
    }

    // fillRow shows what is known of a chosen session in its row, in front of the row's button, which stays as it is.
    function fillRow(entry, r, byProject) {
      Array.prototype.slice.call(entry.li.children).forEach(function (c) { if (c !== entry.button) c.remove(); });
      [h('span', { class: 'handle', text: r.handle }),
        r.project ? UI.projectChip(byProject[r.project] || { slug: r.project }) : null,
        r.state ? UI.stateBadge(r.state) : null,
        r.hidden ? h('span', { class: 'sub', text: 'hidden by filters' }) : null].forEach(function (n) { if (n) entry.li.insertBefore(n, entry.button); });
      entry.button.setAttribute('aria-label', 'Remove ' + r.handle);
      entry.button.setAttribute('title', 'Remove ' + r.handle);
    }

    function drawChosen() {
      if (!panel || !opts.chosen) return;
      var ids = chosenIds(), known = {};
      ids.forEach(function (id) { known[id] = opts.chosen.known(id); });
      var rows = chosenRows(ids, known, opts.shown ? opts.shown() : null);
      var data = opts.data(), byProject = {};
      (data.projects || []).forEach(function (p) { byProject[p.slug] = p; });
      var coarse = root.matchMedia && root.matchMedia('(pointer: coarse)').matches;
      var active = root.document.activeElement, held = -1, wanted = {};
      rows.forEach(function (r) { wanted[r.id] = true; });
      // Rows of sessions that are no longer chosen leave; the focus they held goes to the row after (or before) them.
      Object.keys(chosenRowsById).forEach(function (id) {
        var entry = chosenRowsById[id];
        if (wanted[id]) return;
        if (active && entry.li.contains(active)) held = Array.prototype.indexOf.call(chosenList.children, entry.li);
        entry.li.remove();
        delete chosenRowsById[id];
      });
      var want = [];
      rows.forEach(function (r) {
        var entry = chosenRowsById[r.id];
        if (!entry) {
          var button = UI.action('button', { type: 'button', class: 'btn small', text: 'Close', onclick: function () { opts.chosen.remove(r.id); } });
          entry = chosenRowsById[r.id] = { li: h('li', { class: 'bc-row' }, button), button: button, sig: '' };
        }
        var sig = [r.handle, r.project, r.state, r.hidden, byProject[r.project] ? byProject[r.project].color || '' : ''].join('|');
        if (entry.sig !== sig) { fillRow(entry, r, byProject); entry.sig = sig; }
        want.push(entry.li);
      });
      root.LabPlace.placeChildren(chosenList, want);
      if (held >= 0) {
        var near = chosenList.children[Math.min(held, chosenList.children.length - 1)];
        var target = near ? near.querySelector('button') : sourceButtons.chosen;
        if (target) target.focus({ preventScroll: true });
      }
      chosenClear.disabled = !rows.length;
      chosenHint.textContent = coarse ? 'Tap sessions on the radar to choose them.' : 'Click sessions on the radar to choose them. Shift-click works any time.';
    }

    function drawSource() {
      if (sourceGroup) {
        [['filter', 'By filter'], ['chosen', 'Chosen (' + chosenIds().length + ')']].forEach(function (s) {
          var b = sourceButtons[s[0]];
          b.classList.toggle('active', source === s[0]);
          b.setAttribute('aria-pressed', String(source === s[0]));
          if (b.textContent !== s[1]) b.textContent = s[1];
        });
      }
      filterBox.classList.toggle('hidden', source !== 'filter');
      chosenBox.classList.toggle('hidden', source !== 'chosen');
    }

    function changed() { keep(filter); syncFilter(); bodyChanged(); schedule(PREVIEW_DELAY); }

    function setSource(next) {
      if (!panel || next === source) return;
      source = next; drawSource(); drawChosen(); bodyChanged(); schedule(0);
    }

    // --- the preview ---

    // schedule asks for the preview of the selection after delay. A change of the selection (the default) leaves the
    // preview that shows as one of a selection the owner has left: Send waits until the preview of the new one has been
    // read. A refresh (refresh: true) asks for the same selection again, on the live feed's word, and leaves Send as it is.
    function schedule(delay, refresh) {
      root.clearTimeout(timer);
      if (stopped) return;
      if (!refresh) { pending = true; selection++; }
      syncSend();
      timer = root.setTimeout(readPreview, delay);
    }

    // readPreview reads the preview of the selection; only the newest answer is applied, and none of a selection that
    // has changed since.
    function readPreview() {
      var select = currentSelect();
      var mine = ++seq, of = selection;
      if (source === 'chosen' && !select.lanes.length) {
        preview = { recipients: [], skipped: [], count: 0, cap: CAP, over_cap: false, hands_off: false, rate: preview && preview.rate };
        reading = false; pending = false; failed = null; applied(); return;
      }
      reading = true; syncSend();
      API.broadcastPreview(select).then(function (r) {
        if (mine !== seq || of !== selection || stopped) return;
        preview = r; reading = false; pending = false; failed = null; rateOverride = null; applied();
      }, function (err) {
        if (mine !== seq || of !== selection || stopped) return;
        reading = false; pending = false; failed = err; preview = null; applied();
      });
    }

    function applied() {
      rateRead = Date.now();
      watchRate();
      drawRecipients(); syncSend();
      if (opts.onPreview) opts.onPreview(((preview && preview.recipients) || []).map(function (r) { return r.lane_id; }));
    }

    // watchRate reads the preview again once the wait of a rate limit has passed, so that Send comes back by itself.
    function watchRate() {
      root.clearTimeout(rateTimer); rateTimer = null;
      if (stopped) return;
      var wait = rateWait(rateOverride || (preview && preview.rate), Date.now() - rateRead);
      if (wait > 0) rateTimer = root.setTimeout(function () { rateTimer = null; rateOverride = null; schedule(0, true); }, Math.min(wait + RATE_SLACK, 2147483647));
    }

    // --- the message and Send ---

    var files = M.attachPicker();
    var textarea = h('textarea', { id: 'bc-text-' + U.ulid(), class: 'bc-text', rows: '4', 'aria-label': 'Message', spellcheck: 'false' });
    textarea.addEventListener('input', function () { grow(); bodyChanged(); });
    textarea.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); confirmSend(); }
    });
    // grow makes the box as tall as its text, from 4 rows to 10; past that the text scrolls inside it.
    function grow() {
      textarea.rows = MIN_ROWS;
      while (textarea.rows < MAX_ROWS && textarea.scrollHeight > textarea.clientHeight + 1) textarea.rows++;
    }
    var send = h('button', { type: 'button', class: 'btn primary icon-btn bc-send', 'aria-label': 'Send', title: 'Send', onclick: confirmSend }, UI.icon('send'));
    var box = h('div', { class: 'bc-box' }, textarea, send);
    var errorLine = h('p', { class: 'form-error bc-error', role: 'alert' });
    var lastNode = h('p', { class: 'note bc-last hidden' });
    var actions = !panel && opts.onCancel ? h('div', { class: 'btn-row bc-actions' },
      h('button', { type: 'button', class: 'btn', text: 'Cancel', onclick: opts.onCancel })) : null;
    var head = panel && opts.onClose ? h('div', { class: 'bc-head' }, h('h2', { text: 'Broadcast' }),
      UI.action('button', { type: 'button', class: 'btn small', text: 'Close', onclick: opts.onClose })) : null;
    var form = h('form', { class: 'bc-form', onsubmit: function (e) { e.preventDefault(); confirmSend(); } },
      head, sourceGroup, filterBox, chosenBox,
      h('label', { class: 'bc-field', for: textarea.id }, h('span', { text: 'Message' })), box, files.node,
      h('p', { class: 'note', text: 'Each session gets its own copy. Do not put secrets in messages.' }),
      actions, errorLine, lastNode);
    files.mount(form);

    function bodyChanged() { sendError = ''; errorLine.textContent = ''; syncSend(); }

    function syncSend() {
      var rate = rateOverride || (preview && preview.rate);
      var state = sendState({ count: preview ? preview.count : 0, over_cap: preview && preview.over_cap, rate: rate, body: textarea.value, reading: reading && !preview, pending: pending, failed: failed, sending: sending });
      send.setAttribute('aria-label', state.label);
      send.title = state.label;
      send.disabled = !state.enabled;
      errorLine.textContent = sendError;
    }

    function confirmSend() {
      var select = currentSelect();
      var state = sendState({ count: preview ? preview.count : 0, over_cap: preview && preview.over_cap, rate: rateOverride || (preview && preview.rate), body: textarea.value, reading: reading && !preview, pending: pending, failed: failed, sending: sending });
      if (!state.enabled) return;
      var text = confirmText(preview, select);
      var recipientIds = preview.recipients.map(function (r) { return r.lane_id; });
      var sig = signature(select, textarea.value, files.files());
      keeper.take(sig);
      UI.form({
        title: text.title, submit: text.submit, cls: 'bc-confirm',
        intro: h('div', { class: 'bc-confirm-lines' }, text.lines.map(function (l) { return h('p', { text: l }); })),
        fields: [], onSubmit: function () { return true; },
      }).then(function (ok) { if (ok) doSend(select, recipientIds, sig); });
    }

    // doSend sends the confirmed broadcast. The composer may close while it is in flight (Cancel, Close, leaving the
    // radar): the send still completes, and says how it went in a toast, since the form is gone.
    function doSend(select, recipientIds, sig) {
      var body = textarea.value, picked = files.files();
      sending = true; sendError = ''; syncSend();
      var upload = uploaded && uploaded.sig === sig ? Promise.resolve(uploaded.ids) : M.uploadAll(picked).then(function (ids) { uploaded = { sig: sig, ids: ids }; return ids; });
      upload.then(function (ids) {
        var req = { id: keeper.take(sig), select: select, recipients: recipientIds, body: body };
        if (ids.length) req.attachments = ids;
        return API.sendBroadcast(req);
      }).then(function (result) {
        sending = false;
        var n = (result.messages || []).length;
        UI.toast('Sent to ' + sessionsWord(n) + '.', '', { text: 'View', href: '#/broadcasts/' + encodeURIComponent(result.broadcast_id) });
        keeper.reset(); uploaded = null;
        if (!stopped) {
          // What the owner typed while the send was in flight stays.
          if (Conv.sameDraft({ body: body, files: picked }, { body: textarea.value, files: files.files() })) { textarea.value = ''; grow(); files.clear(); }
          last = { id: result.broadcast_id, broadcast: null, n: n };
          readLast(); watchLast();
        }
        if (opts.onSent) opts.onSent({ select: select, result: result });
        if (!stopped) { syncSend(); schedule(0, true); }
      }, function (err) {
        sending = false;
        if (stopped) { UI.toast(UI.messageOf(err), 'error'); return; }
        if (err && err.code === 'recipients_changed') {
          var fresh = (err.body && err.body.preview) || (err.detail && err.detail.preview);
          if (fresh) { seq++; preview = fresh; reading = false; failed = null; applied(); }
          sendError = 'The recipients changed. Check them and send again.';
        } else if (err && err.code === 'limit_reached') {
          var wait = err.detail && err.detail.retry_after_ms || err.body && err.body.retry_after_ms || 0;
          var max = preview && preview.rate ? preview.rate.max : 30;
          if (wait > 0) {
            rateOverride = { used: max, max: max, retry_after_ms: wait };
            rateRead = Date.now();
            watchRate(); drawRecipients();
            sendError = rateLine(rateOverride, rateRead);
          } else {
            sendError = UI.messageOf(err); schedule(0, true);
          }
        } else {
          if (err && err.code === 'invalid') uploaded = null;
          sendError = UI.messageOf(err);
        }
        syncSend();
      });
    }

    // readLast reads the broadcast just sent again, and shows how it stands under Send.
    function readLast() {
      if (!last || stopped) return;
      var id = last.id;
      API.broadcast(id).then(function (r) {
        if (!last || last.id !== id || stopped) return;
        last.broadcast = r.broadcast;
        drawLast();
      }, function () { /* the line keeps what it had */ });
      drawLast();
    }
    function drawLast() {
      U.clear(lastNode);
      if (!last) { lastNode.classList.add('hidden'); return; }
      var b = last.broadcast || { counts: { recipients: last.n, waiting: last.n } };
      lastNode.classList.remove('hidden');
      lastNode.appendChild(h('a', { href: '#/broadcasts/' + encodeURIComponent(last.id), text: lastLine(b) }));
    }
    function watchLast() {
      if (stopLast || stopped) return;
      stopLast = Live.watch({ types: ['message.'], delay: LIVE_DELAY }, readLast);
    }

    // --- start ---
    var stopLive = Live.watch({ types: ['session.', 'project.', 'machine.', 'console.hands_off_changed'], delay: LIVE_DELAY }, function () { syncFilter(); schedule(0, true); });
    syncFilter(); drawSource(); drawChosen(); drawRecipients(); syncSend();
    readPreview();

    return {
      form: form, recipients: recipients,
      source: function () { return source; },
      setSource: setSource,
      // refresh follows what the page shows; with selectionChanged (the chosen set moved) the preview is read again too.
      refresh: function (selectionChanged) {
        drawSource(); drawChosen();
        if (selectionChanged && source === 'chosen') { bodyChanged(); schedule(PREVIEW_DELAY); } else drawRecipients();
      },
      focus: function () { textarea.focus({ preventScroll: true }); },
      stop: function () {
        stopped = true; seq++;
        root.clearTimeout(timer); root.clearTimeout(rateTimer);
        stopLive();
        if (stopLast) { stopLast(); stopLast = null; }
        if (opts.onPreview) opts.onPreview([]);
      },
    };
  }

  // dialog opens the composer in a dialog (a bottom sheet on a phone): the filter only, the recipients under the form,
  // Cancel beside Send. opts: {data()}.
  function dialog(opts) {
    var U = root.LabUtil, h = U.h;
    var dlg = null;
    var c = composer({ mode: 'dialog', data: opts.data, onCancel: function () { dlg.close(); }, onSent: function () { dlg.close(); } });
    dlg = h('dialog', { class: 'modal broadcast-dialog', 'aria-label': 'Broadcast' }, h('div', { class: 'form' }, h('h2', { text: 'Broadcast' }), c.form, c.recipients));
    dlg.addEventListener('close', function () { c.stop(); dlg.remove(); });
    root.document.body.appendChild(dlg);
    dlg.showModal();
    return dlg;
  }

  // --- the pages ---

  function countsNode(counts) {
    var h = root.LabUtil.h, parts = countParts(counts), out = h('span', { class: 'bc-counts' });
    parts.forEach(function (p, i) {
      if (i) out.appendChild(root.document.createTextNode(' · '));
      out.appendChild(h('span', { class: p.bad ? 'bc-failed' : null, text: p.text }));
    });
    return out;
  }

  function crumbs(h, UI, tail) {
    var items = [UI.link('#/inbox', 'Inbox'), ' / ', tail ? UI.link('#/broadcasts', 'Broadcasts') : 'Broadcasts'];
    if (tail) items.push(' / ', tail);
    return h('p', { class: 'crumbs' }, items);
  }

  // listView is #/broadcasts: the owner's broadcasts, newest first.
  function listView(host) {
    var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, Live = root.LabLive, h = U.h;
    var PAGE = 20, MOST = 100;
    var items = [], next = '';
    var body = h('div', null, UI.loading());
    var more = h('div', { class: 'btn-row' });
    host.appendChild(h('div', { class: 'page-head' }, h('div', null, crumbs(h, UI, null), h('h1', { text: 'Broadcasts' }))));
    host.appendChild(body);
    host.appendChild(more);

    function draw() {
      var restore = UI.captureState(host);
      U.clear(body); U.clear(more);
      body.appendChild(UI.table([
        { label: 'Sent', cell: function (b) { return UI.link('#/broadcasts/' + encodeURIComponent(b.id), U.clock(b.created_at)); } },
        { label: 'To', cell: function (b) { return describe(b.select); } },
        { label: 'Message', cls: 'main', cell: function (b) { return cutText(b.body, 120); } },
        { label: 'Result', cell: function (b) { return countsNode(b.counts); } },
      ], items, { empty: 'No broadcast yet.', onRow: function (b) { root.location.hash = '#/broadcasts/' + encodeURIComponent(b.id); } }));
      if (next) more.appendChild(h('button', { class: 'btn', type: 'button', text: 'Older broadcasts', onclick: older }));
      restore();
    }
    function load() {
      return API.broadcasts({ limit: Sel.refreshLimit(items.length, PAGE, MOST) }).then(function (r) { items = r.broadcasts || []; next = r.next || ''; draw(); },
        function (e) { U.clear(body); body.appendChild(UI.errorBox(e)); });
    }
    function older() {
      return API.broadcasts({ limit: PAGE, cursor: next }).then(function (r) { items = items.concat(r.broadcasts || []); next = r.next || ''; draw(); },
        function (e) { UI.toast(UI.messageOf(e), 'error'); });
    }
    load();
    return Live.watch({ types: ['message.'], every: 30000 }, load);
  }

  // detailView is #/broadcasts/{id}: the message, the selection, each recipient's delivery and newest reply, and the
  // skipped sessions.
  function detailView(host, params) {
    var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, Live = root.LabLive, M = root.LabMessages, h = U.h;
    var id = params.id;
    var head = h('div', { class: 'page-head' }, h('div', null, crumbs(h, UI, U.shortId(id)), h('h1', { text: 'Broadcast' })));
    var body = h('div', null, UI.loading());
    host.appendChild(head);
    host.appendChild(body);
    var known = { projectOf: {} };
    // The recipients' rows name no project, so the sessions and projects say which each belongs to.
    var ready = Promise.all([
      API.projects().then(function (r) { return r.projects || []; }, function () { return []; }),
      API.sessions({ limit: 1000, live: '0' }).then(function (r) { return r.sessions || []; }, function () { return []; }),
    ]).then(function (r) {
      var byId = {};
      r[0].forEach(function (p) { byId[p.id] = p; });
      r[1].forEach(function (s) { if (s.project_id && byId[s.project_id]) known.projectOf[s.lane_id] = byId[s.project_id]; });
    });

    function recipientRow(row) {
      var reply = newestReply(row), m = row.message || {};
      var project = known.projectOf[row.session && row.session.id];
      return { row: row, reply: reply, message: m, project: project };
    }

    function draw(b) {
      var restore = UI.captureState(host);
      U.clear(body);
      U.clear(head);
      head.appendChild(h('div', null, crumbs(h, UI, U.clock(b.created_at)), h('h1', { text: 'Broadcast' })));
      body.appendChild(UI.panel('Message', h('div', null,
        h('div', { class: 'body' }, root.LabMarkdown.linkFragment(b.body || '', null, null)),
        root.LabFiles.node(b.attachments, null, { from: 'you', at: b.created_at }),
        UI.facts([['To', describe(b.select)], ['Sent', U.clock(b.created_at)], ['Kind', b.kind], ['Result', countsNode(b.counts)]]),
        b.kept === false ? h('p', { class: 'note', text: 'The messages of this broadcast are no longer kept.' }) : null)));
      var rows = (b.recipients || []).map(recipientRow);
      if (b.kept !== false) {
        body.appendChild(UI.panel('Recipients', UI.table([
          { label: 'Session', cls: 'main', cell: function (r) { return UI.link(U.sessionHref({ handle: r.row.handle, lane_id: r.row.session && r.row.session.id }), r.row.handle || (r.row.session && r.row.session.name)); } },
          { label: 'Project', cls: 'proj-cell', cell: function (r) { return r.project ? UI.projectChip(r.project, { href: '#/projects/' + r.project.id }) : ''; } },
          { label: 'Machine', cls: 'meta', cell: function (r) { return r.row.session && r.row.session.machine; } },
          { label: 'State', cell: function (r) {
            var reason = r.message.reason ? String(r.message.reason).replace(/_/g, ' ') : '';
            return h('span', null, M.stateBadge(r.message), (r.message.state === 'refused' || r.message.state === 'expired') && reason ? h('span', { class: 'sub', text: reason }) : null);
          } },
          { label: 'Newest reply', cls: 'main', cell: function (r) {
            if (!r.reply) return h('span', { class: 'sub', text: 'No reply' });
            return h('div', null, h('span', { text: cutText(r.reply.body, 200) }),
              h('div', { class: 'sub' }, Conv.timeLabel(r.reply.created_at, Date.now()), ' · ', UI.link('#/threads/' + encodeURIComponent(r.reply.thread_id), 'Thread')),
              Sel.awaiting(r.reply) ? UI.action('button', { class: 'btn small', type: 'button', text: 'Reply', onclick: function () { M.replyDialog(r.reply).then(function (res) { if (res) load(); }); } }) : null);
          } },
        ], rows, { empty: 'No recipient.' })));
      }
      if ((b.skipped || []).length) {
        body.appendChild(UI.panel('Skipped', h('ul', { class: 'bc-skip-list' }, b.skipped.map(function (s) { return h('li', { text: skippedText(s) }); }))));
      }
      restore();
    }

    function load() {
      return ready.then(function () { return API.broadcast(id); }).then(function (r) { draw(r.broadcast); },
        function (e) { U.clear(body); body.appendChild(UI.errorBox(e.status === 404 ? 'This broadcast is not known to the console.' : e)); });
    }
    load();
    return Live.watch({ types: ['message.'], every: 30000 }, load);
  }

  var B = {
    CAP: CAP, FILTER_KEY: FILTER_KEY, ROLES: ROLES, STATES: STATES,
    defaultFilter: defaultFilter, normalizeFilter: normalizeFilter, selectionOf: selectionOf, lanesSelection: lanesSelection, describe: describe,
    roleSlugs: roleSlugs, isLive: isLive, toggleChosen: toggleChosen, pruneChosen: pruneChosen, chosenWords: chosenWords, chosenRows: chosenRows,
    atLimit: atLimit, rateWait: rateWait, rateLine: rateLine, previewNotes: previewNotes, sendState: sendState, confirmText: confirmText, skippedText: skippedText,
    idKeeper: idKeeper, signature: signature, countParts: countParts, countsText: countsText, lastLine: lastLine, cutText: cutText, newestReply: newestReply,
    composer: composer, dialog: dialog, listView: listView, detailView: detailView,
  };
  if (typeof module !== 'undefined' && module.exports) module.exports = B; else root.LabBroadcast = B;
})(typeof window !== 'undefined' ? window : globalThis);
