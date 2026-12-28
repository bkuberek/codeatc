// The radar (console-api.md, "The radar"): sessions, or a project's work items, as blips on a scope. The distance from
// the centre is the work left: a blip starts at the edge and comes in as its work gets done, and reaches the centre,
// the tower, when it is finished. The angle is a sector of its group (a machine, a kind of item), and within it a
// place that a hash of the blip's ID fixes, so blips never jump between refreshes. The first half of this file is the
// placement, pure and tested by radar.test.js; the second is the scope, one canvas that draws whatever blips it is
// given, with a list of options for keyboards and screen readers.
(function (root) {
  'use strict';
  var TAU = Math.PI * 2;

  // --- placement ---

  // RING holds the radii, from 1 at the edge to 0 at the centre.
  var RING = { edge: 0.95, outer: 0.9, todo: 0.74, idle: 0.6, active: 0.52, cap: 0.32, inner: 0.25, review: 0.16, centre: 0 };
  // A working session without steps drifts from the outer ring towards the cap: halfway there after DRIFT_HALF_MS.
  var DRIFT_HALF_MS = 30 * 60 * 1000;

  // hash32 is FNV-1a of a text, as LabUtil.projectHue hashes a slug.
  function hash32(text) {
    var s = String(text || '');
    var hash = 2166136261;
    for (var i = 0; i < s.length; i++) {
      hash ^= s.charCodeAt(i);
      hash = Math.imul(hash, 16777619) >>> 0;
    }
    return hash >>> 0;
  }

  // steps are a session's atc_progress steps, {done, total}, or null when it reported none (or ones that make no sense).
  function steps(s) {
    var done = s && s.work_done, total = s && s.work_total;
    if (typeof done !== 'number' || typeof total !== 'number' || total < 1 || done < 0) return null;
    return { done: Math.min(done, total), total: total };
  }

  function startOf(s) { return s.process_started_at || s.started_at || s.created_at || null; }

  // band is the radius of a working session t milliseconds into its run: the outer ring at first, then slowly in,
  // never past the cap before the inner ring. It stands for the session's turns, which the list does not count.
  function band(t) {
    t = Math.max(0, t || 0);
    return RING.outer - (RING.outer - RING.cap) * t / (t + DRIFT_HALF_MS);
  }

  // finished says whether a session has finished its work: it said state done, or all its steps are done.
  function finished(s) {
    var st = steps(s);
    return s.work_state === 'done' || (!!st && st.done >= st.total);
  }

  // sessionRadius places a live or ended session at now (epoch milliseconds). Steps win: a session that reported
  // them sits at the share of its steps left. Without steps its state does: starting at the edge, working on a band
  // that drifts in with time, waiting for input (or blocked) held where it stopped, idle on the mid ring, in review
  // near the inner ring. Finished and ended sessions are at the centre.
  function sessionRadius(s, now) {
    if (s.state === 'ended' || finished(s)) return RING.centre;
    var st = steps(s);
    if (st) return RING.outer * (1 - st.done / st.total);
    if (s.state === 'starting' || s.state === 'pending') return RING.edge;
    if (s.work_state === 'in_review') return RING.review;
    if (s.state === 'idle') return RING.idle;
    var start = startOf(s);
    if (!start) return RING.outer;
    if (s.state === 'waiting_for_input' || s.work_state === 'blocked') {
      var held = (s.state === 'waiting_for_input' ? s.state_at : s.work_at || s.state_at) || now;
      return band(Math.min(now, held) - start);
    }
    return band(now - start);
  }

  // sessionDrifts says whether a session's radius moves with time on its own: a working session without steps.
  function sessionDrifts(s) {
    return s.state === 'working' && !steps(s) && !finished(s) && s.work_state !== 'blocked' && s.work_state !== 'in_review';
  }

  // sessionTone is a session's colour on the radar: bad (unreachable or stalled), done, warn (waiting for input or
  // blocked), ok (working), info (starting), idle, or ended.
  function sessionTone(s) {
    if (s.state === 'ended') return 'ended';
    if (s.unreachable || s.stalled) return 'bad';
    if (finished(s)) return 'done';
    if (s.state === 'waiting_for_input' || s.work_state === 'blocked') return 'warn';
    if (s.state === 'working') return 'ok';
    if (s.state === 'starting' || s.state === 'pending') return 'info';
    return 'idle';
  }

  // itemRadius places a work item by its category (work.md, "The work item"): backlog and unknown on the outer ring,
  // to do inside it, in progress (further in as its checklist fills) and blocked mid-way, in review near the inner
  // ring, and done and canceled at the centre.
  function itemRadius(it) {
    switch (it.state) {
      case 'todo': return RING.todo;
      case 'in_progress': {
        var p = it.progress;
        if (p && p.total >= 1) return RING.active - (RING.active - RING.cap) * Math.min(1, Math.max(0, p.done / p.total));
        return RING.active;
      }
      case 'blocked': return RING.active;
      case 'in_review': return RING.review;
      case 'done': case 'canceled': return RING.centre;
      default: return RING.outer;
    }
  }

  function itemTone(it) {
    switch (it.state) {
      case 'in_progress': return 'ok';
      case 'blocked': return 'warn';
      case 'in_review': return 'info';
      case 'done': return 'done';
      case 'canceled': return 'ended';
      case 'todo': return 'idle';
      default: return 'faint';
    }
  }

  // sectors divides the circle among the keys, in their order, from the top clockwise: each {key, start, width, mid}.
  function sectors(keys) {
    var n = keys.length || 1;
    var width = TAU / n;
    return keys.map(function (key, i) {
      var start = -Math.PI / 2 + i * width;
      return { key: key, start: start, width: width, mid: start + width / 2 };
    });
  }

  // angleIn is the angle of a blip in its sector: a place that the hash of its ID fixes, clear of the sector's edges.
  function angleIn(sector, id) {
    var pad = Math.min(sector.width * 0.12, 0.22);
    return sector.start + pad + (hash32(id) / 4294967296) * (sector.width - 2 * pad);
  }

  // machineSectors are the sectors of the sessions radar: one per machine, by name, the machines that are not revoked
  // and any other a session runs on, each {key: the machine's ID, name, count of its sessions}. A machine with no
  // session keeps its sector, so that the others do not move when it empties.
  function machineSectors(machines, sessions) {
    var byId = {};
    (machines || []).forEach(function (m) { if (m.status !== 'revoked') byId[m.id] = { key: m.id, name: m.name, count: 0 }; });
    (sessions || []).forEach(function (s) {
      if (!byId[s.machine_id]) byId[s.machine_id] = { key: s.machine_id, name: s.machine_name || s.machine_id, count: 0 };
      byId[s.machine_id].count++;
    });
    return Object.keys(byId).map(function (k) { return byId[k]; }).sort(function (a, b) {
      return a.name < b.name ? -1 : a.name > b.name ? 1 : a.key < b.key ? -1 : 1;
    });
  }

  // Only projects represented by the filtered sessions need a sector.
  function projectSectors(projects, sessions) {
    var names = new Map((projects || []).map(function (p) { return [p.id, p.slug]; }));
    var groups = new Map();
    (sessions || []).forEach(function (session) {
      var key = session.project_id || 'no-project';
      if (!groups.has(key)) groups.set(key, { key: key, name: key === 'no-project' ? 'No project' : names.get(key) || key, count: 0 });
      groups.get(key).count++;
    });
    return Array.from(groups.values()).sort(function (a, b) { return a.name.localeCompare(b.name) || a.key.localeCompare(b.key); });
  }

  function contextFill(session) {
    var pct = session.context_pct;
    if (typeof pct !== 'number' || !Number.isFinite(pct)) return null;
    pct = Math.max(0, Math.min(100, pct));
    return { fraction: pct / 100, pct: Math.round(pct), hot: pct >= 80 };
  }

  function sessionActions(session, clearCapability) {
    var live = session.state !== 'ended' && session.state !== 'failed';
    var pane = live && !!session.tmux_target;
    return { message: live, terminal: pane, clear: !!clearCapability && pane && session.state === 'idle' && !session.unreachable };
  }

  function roleInfo(role) {
    role = !role || role === 'driven' ? 'worker' : role;
    return { role: role, label: role.charAt(0).toUpperCase() + role.slice(1).replace(/-/g, ' '),
      coordinator: role === 'coordinator', marker: role === 'coordinator' ? 'double-ring' : role === 'planner' ? 'P' : role === 'reviewer' ? 'R' : '' };
  }

  function teamColor(from, to) { return from && from.ring || to && to.ring || ''; }

  var RADIO_MS = 4000;
  function radioTransmission(event, now) {
    var data = event && event.data;
    if (!data || event.type !== 'message.changed' || !data.id || !data.created_at || now - data.created_at > RADIO_MS || data.created_at > now + 1000) return null;
    return { id: data.id, from: data.from_kind === 'session' ? data.from_id : '', to: data.to_lane_id || '', at: data.created_at };
  }

  function teamLinks(blips, selected, showAll) {
    var visible = new Set(blips.map(function (b) { return b.id; })), seen = new Set(), links = [];
    blips.forEach(function (b) {
      (b.team || []).forEach(function (id) {
        if (id === b.id || !visible.has(id) || (!showAll && selected !== b.id && selected !== id)) return;
        var key = [b.id, id].sort().join(':');
        if (!seen.has(key)) { seen.add(key); links.push({ from: b.id, to: id }); }
      });
    });
    return links;
  }

  function machineRunway(machine, floor) {
    var workers = machine.live_workers || 0, cap = Math.max(0, machine.effective_worker_cap || 0);
    var report = machine.report || {}, load = report.machine || {}, reasons = [];
    if (!machine.reachable) reasons.push('unreachable');
    if (!machine.allow_workers) reasons.push('workers not allowed');
    if (workers >= cap) reasons.push('worker cap reached');
    if (!machine.capacity_available) reasons.push('no capacity');
    if (typeof floor === 'number' && typeof load.memory_available_bytes === 'number' && load.memory_available_bytes < floor) reasons.push('memory low');
    if (load.memory_pressure === 'warn' || load.memory_pressure === 'critical') reasons.push('memory pressure');
    (report.capacity && report.capacity.reasons || []).forEach(function (reason) {
      var text = reason.replace(/_/g, ' ');
      if (reasons.indexOf(text) < 0) reasons.push(text);
    });
    return { workers: workers, cap: cap, fill: cap ? Math.min(1, workers / cap) : 1, blocked: reasons.length > 0,
      description: machine.name + ': ' + workers + '/' + cap + ' workers' + (reasons.length ? ' — ' + reasons.join(', ') : ' — available') };
  }

  // sectorNames are the forms a sector's name takes on the rim, longest first; the scope draws the first that fits its
  // sector: the units in words, then the runway as a fraction of workers, then the bare counts. count is the sessions in
  // the sector (left out when none), runway the machine's (machineRunway), if any.
  function sectorNames(name, count, runway) {
    var sessions = count ? count + (count === 1 ? ' session' : ' sessions') : '';
    var forms = [
      [name, sessions, runway ? runway.workers + ' of ' + runway.cap + ' workers' : ''],
      [name, sessions, runway ? runway.workers + '/' + runway.cap + ' workers' : ''],
      [name, count ? String(count) : '', runway ? runway.workers + '/' + runway.cap : ''],
    ].map(function (parts) { return parts.filter(Boolean).join(' · '); });
    return forms.filter(function (form, i) { return forms.indexOf(form) === i; });
  }

  // SWEEP_TAIL is how far behind the sweep's line, in radians, its light on a blip lasts.
  var SWEEP_TAIL = 2.4;

  // sweepLight is the sweep's light on a blip at an angle: 1 under the line, fading to 0 SWEEP_TAIL behind it. It only
  // ever adds a halo; a blip's own opacity never depends on where the sweep is.
  function sweepLight(sweep, angle) {
    var behind = ((sweep - angle) % TAU + TAU) % TAU;
    return Math.max(0, 1 - behind / SWEEP_TAIL);
  }

  // layoutHeight is the height the frame lays out against. While the owner types in a text field of the panel the
  // height of the viewport shrinks (a phone's keyboard), and the layout would flip between beneath, beside and drawer;
  // so while a field has the focus and the width is the one of the last layout, a shorter viewport leaves that layout's
  // height as it was. A taller one (the keyboard closed while the field kept the focus) is laid out at once. last is
  // {width, height} of the last layout that was not kept, or null.
  function layoutHeight(typing, last, width, measured) {
    if (typing && last && last.width === width && measured < last.height) return last.height;
    return measured;
  }

  // --- the scope ---

  var TONE_VAR = { ok: '--radar-400', warn: '--beacon-400', bad: '--red-400', info: '--sky-400', idle: '--ink-300', done: '--radar-400', ended: '--ink-400', faint: '--ink-400' };
  // RUNWAY_GAP is how far outside the rim a machine's runway runs.
  var RUNWAY_GAP = 4;
  // SCOPE_LINES are the scope's lines in Ink 300 over the Night screen (the same in both themes), as an opacity each, in
  // a hierarchy: hairline spokes, dotted range rings, the solid idle ring, then the rim, which is the strongest; ticks in
  // three weights at 5°, 10° and 30°; and each runway's track. The rim, the 30° ticks and a runway's track are at least
  // 3:1 against Night, as a graphic that carries meaning must be (radar.test.js measures them).
  var SCOPE_INK = [141, 155, 184];
  var SCOPE_LINES = { spoke: 0.22, dotted: 0.35, idle: 0.45, rim: 0.65, track: 0.6,
    ticks: [{ every: 30, length: 6, width: 1.5, alpha: 0.65 }, { every: 10, length: 3.5, width: 1, alpha: 0.45 }, { every: 5, length: 1.75, width: 0.75, alpha: 0.3 }] };
  function scopeInk(alpha) { return 'rgba(' + SCOPE_INK.join(',') + ',' + alpha + ')'; }
  var LABEL_ORDER = { bad: 0, warn: 1, ok: 2, info: 3, idle: 4, done: 5, faint: 6, ended: 7 };

  function cssVar(name, fallback) {
    var v = root.getComputedStyle ? root.getComputedStyle(root.document.documentElement).getPropertyValue(name).trim() : '';
    return v || fallback;
  }

  // fitLabel reuses fitted text and its width until the source, canvas font, or available width changes.
  function fitLabel(ctx, text, limit, cached) {
    if (cached && cached.source === text && cached.font === ctx.font && cached.limit === limit) return cached;
    var fitted = text, width = fitted ? ctx.measureText(fitted).width : 0;
    while (fitted.length > 1 && width > limit) {
      fitted = fitted.slice(0, -2) + '…';
      width = ctx.measureText(fitted).width;
    }
    return { source: text, font: ctx.font, limit: limit, text: fitted, width: width };
  }

  // scope builds a radar. opts: {label (the list's name), empty (the text when there is no blip), onOpen(blip)}. Its
  // update(blips, sectorList, caption) draws the blips: each {id, sector (a key), r (a radius, or a function of now),
  // drift, tone, shape ('circle', 'diamond' or 'square', a Work page's owner item), ring (a colour or ''), marks (colours), size, label, sub, text (what
  // a screen reader hears), card() (the node the card shows), attention (a reason, or ''), href}.
  // toolbar: {storageKey, legend}; setControls(nodes, activeFilterCount) moves the page's controls into the scope overlay.
  // hideControls() restores them when switching views; stop() removes listeners and restores controls.
  // command (the Sessions radar's): {conversation(blip, {onNavigate}) answering {node, start(), stop()}, onToggle(id) (a session
  // is chosen or let go), onMessage() (the Message sessions control and M), isChoosing() (plain clicks choose)}. The page
  // then calls setMarks(chosen, preview, checkable) and setComposer({form, recipients}) as the composer opens and closes.
  function displayPrefs(saved, reduced) {
    var defaults = { normal: false, full: false, sweep: !reduced, titles: true, details: true, sectors: true, legend: false, panel: false, items: false, radio: true, teams: false };
    Object.keys(defaults).forEach(function (k) { if (saved && typeof saved[k] === 'boolean') defaults[k] = saved[k]; });
    return defaults;
  }

  // hoverSkips says that a pointerover on an Items row selects nothing: the pointer is not a mouse (touch and pen select
  // on the tap alone; a touch's pointerover comes right before its click, and selecting then moves the row under it),
  // a blip is pinned, or the pointer only moved within the row.
  function hoverSkips(e, row, pinned) {
    return e.type === 'pointerover' && (e.pointerType !== 'mouse' || !!pinned || row.contains(e.relatedTarget));
  }

  function groupBlips(blips, states) {
    var groups = [], byState = Object.create(null);
    (states || []).forEach(function (state) {
      var group = { key: state[0], name: state[1], blips: [] };
      groups.push(group); byState[group.key] = group;
    });
    blips.forEach(function (blip) {
      var key = blip.state || 'unknown';
      if (!byState[key]) {
        byState[key] = { key: key, name: key === 'unknown' ? 'Unknown' : key.replace(/_/g, ' '), blips: [] };
        groups.push(byState[key]);
      }
      byState[key].blips.push(blip);
    });
    return groups.filter(function (group) { return group.blips.length; });
  }

  function scope(opts) {
    var U = root.LabUtil;
    var h = U.h;
    opts = opts || {};
    var reduce = root.matchMedia ? root.matchMedia('(prefers-reduced-motion: reduce)') : { matches: true, addEventListener: function () {} };
    var canvas = h('canvas', { 'aria-hidden': 'true' });
    var card = h('div', { class: 'radar-card hidden' });
    var options = h('div', { class: 'radar-options' });
    var sectorText = h('ul', { class: 'sr-only radar-sectors', 'aria-label': 'Machine sectors' });
    var radioLog = h('div', { class: 'sr-only radar-radio-log', 'aria-live': 'polite' });
    var box = h('div', {
      class: 'radar-scope', tabindex: '0', role: 'listbox', 'aria-label': opts.label || 'Radar',
      'data-focus-key': 'radar-scope-' + hash32(opts.label || 'Radar').toString(36),
      'aria-roledescription': 'radar', 'aria-describedby': null,
    }, canvas, options, sectorText, radioLog);
    var empty = h('p', { class: 'radar-empty hidden', text: opts.empty || 'Nothing to show.' });
    var caption = h('figcaption', { class: 'radar-caption' });
    // Full screen: the frame takes the whole screen through the Fullscreen API, or, where a browser offers it only to
    // video (iOS Safari), covers the window. The button, F on the scope, and Escape (or the browser's own exit) leave it.
    var fullButton = h('button', { class: 'radar-full', type: 'button' });
    box.appendChild(empty);
    var actions = h('div', { class: 'radar-actions', role: 'group', 'aria-label': 'Radar controls' });
    var frameEl = h('div', { class: 'radar-frame' }, box, actions);
    var toolbarConfig = opts.toolbar || {};
    var savedDisplay;
    try { savedDisplay = JSON.parse(root.localStorage.getItem(toolbarConfig.storageKey) || '{}'); } catch (e) { /* defaults */ }
    var display = displayPrefs(savedDisplay, reduce.matches);
    var controlsId = 'radar-controls-' + hash32(toolbarConfig.storageKey || opts.label || 'radar').toString(36);
    var toolbarControls = h('div', { id: controlsId, class: 'radar-toolbar-controls' });
    var optionsButton = h('button', { type: 'button', class: 'btn radar-toolbar-toggle', 'aria-controls': controlsId, onclick: toggleToolbar });
    var toolbar = h('div', { class: 'radar-toolbar', role: 'group', 'aria-label': 'Radar options' }, toolbarControls);
    var node = h('figure', { class: 'radar' }, frameEl);
    frameEl.appendChild(toolbar);
    var pageControls = [], controlPlaces = [];
    var displayControls = h('div', { class: 'radar-display-controls', role: 'group', 'aria-label': 'Radar display' });
    var legend = toolbarConfig.legend;
    var filterCount = 0;
    var legendDisclosure = h('details', { class: 'radar-reading' }, h('summary', { text: 'Reading the radar' }), legend);
    legendDisclosure.open = display.legend;
    legendDisclosure.addEventListener('toggle', function () { display.legend = legendDisclosure.open; persistDisplay(); });
    var prompt = h('p', { class: 'radar-prompt', text: 'Pick a blip or an attention item to see its details.' });
    var attention = h('div', { class: 'radar-attention' });
    var itemsList = h('div', { class: 'radar-items-list' });
    var itemsDisclosure = h('details', { class: 'radar-items' }, h('summary', { text: 'Items' }), itemsList);
    itemsDisclosure.open = display.items;
    itemsDisclosure.addEventListener('toggle', function () {
      if (panel.classList.contains('radar-panel-wide')) { if (!itemsDisclosure.open) itemsDisclosure.open = true; return; }
      display.items = itemsDisclosure.open; persistDisplay();
    });
    var command = opts.command || null;
    // The conversation of the pinned session sits under its card; the composer takes the panel below its head.
    var convSlot = h('div', { class: 'radar-conversation-slot' });
    var composerForm = h('div', { class: 'radar-composer' });
    var composerList = h('div', { class: 'radar-composer-list' });
    var overview = h('div', { class: 'radar-panel-overview' }, caption, prompt, card, convSlot, composerForm,
      h('section', { 'aria-label': 'Needs attention', class: 'radar-needs' }, h('h2', { text: 'Needs attention' }), attention), legendDisclosure);
    var panelBody = h('div', { class: 'radar-panel-body' }, overview, itemsDisclosure, composerList);
    var panel = h('details', { id: controlsId + '-panel', class: 'radar-panel' }, h('summary', { text: 'Radar details' }), panelBody);
    var panelVisible = savedDisplay && typeof savedDisplay.panel === 'boolean' ? display.panel : false;
    var panelInitialized = !!(savedDisplay && typeof savedDisplay.panel === 'boolean');
    display.panel = panelVisible;
    panel.open = panelVisible;
    var drawerButton = h('button', { type: 'button', class: 'radar-panel-toggle', 'aria-controls': controlsId + '-panel', 'aria-label': 'Details', title: 'Details', 'aria-expanded': String(panelVisible), onclick: function () {
      forcedPanel = false;
      panelVisible = !panelVisible; display.panel = panelVisible; persistDisplay();
      syncPanel(); resize(); redraw();
    } }, controlIcon('panel'));
    var forcedPanel = false;   // the composer opened a hidden panel, which closing it hides again
    // Message sessions: the broadcast composer, with the count of the chosen sessions as its badge.
    var messageButton = null, messageCount = null;
    if (command) {
      messageCount = h('span', { class: 'radar-filter-count radar-chosen-count hidden', 'aria-hidden': 'true' });
      messageButton = h('button', { type: 'button', class: 'radar-message-toggle', 'aria-controls': controlsId + '-panel', 'aria-label': 'Message sessions', title: 'Message sessions (M)', 'aria-expanded': 'false',
        onclick: function () { command.onMessage(); } }, controlIcon('inbox'), messageCount);
    }
    function controlIcon(name) {
      return root.LabUI && root.LabUI.icon ? root.LabUI.icon(name) : h('span', { 'aria-hidden': 'true', text: name === 'panel' ? '☰' : name === 'inbox' ? '✉' : '▽' });
    }
    function syncPanel() {
      panel.open = panelVisible;
      panel.hidden = !panelVisible;
      frameEl.classList.toggle('radar-drawer-open', panelVisible);
      drawerButton.setAttribute('aria-expanded', String(panelVisible));
      syncConversation();
    }
    panel.addEventListener('toggle', function () {
      if (panel.open === panelVisible) return;
      forcedPanel = false;
      panelVisible = panel.open; display.panel = panelVisible; persistDisplay();
      syncPanel(); resize(); redraw();
    });
    frameEl.appendChild(panel);
    actions.appendChild(optionsButton); if (messageButton) actions.appendChild(messageButton); actions.appendChild(drawerButton); actions.appendChild(fullButton);
    var chosenLog = h('div', { class: 'sr-only radar-chosen-log', 'aria-live': 'polite' });
    frameEl.appendChild(chosenLog);
    syncPanel();
    function persistDisplay() {
      try { if (toolbarConfig.storageKey) root.localStorage.setItem(toolbarConfig.storageKey, JSON.stringify(display)); } catch (e) { /* private mode */ }
    }
    function syncToolbar() {
      var expanded = display[isFull() ? 'full' : 'normal'];
      U.clear(optionsButton); optionsButton.appendChild(controlIcon('filter'));
      if (filterCount) optionsButton.appendChild(h('span', { class: 'radar-filter-count', text: String(filterCount), 'aria-hidden': 'true' }));
      optionsButton.setAttribute('aria-label', 'Filters' + (filterCount ? ', ' + filterCount + ' active' : ''));
      optionsButton.title = 'Filters (T)' + (filterCount ? ' · ' + filterCount : '');
      optionsButton.setAttribute('aria-expanded', String(expanded));
      toolbarControls.hidden = !expanded;
      root.requestAnimationFrame(function () { if (!stopped && frameEl.isConnected) onResize(); });
    }
    function toggleToolbar() {
      var mode = isFull() ? 'full' : 'normal';
      display[mode] = !display[mode]; persistDisplay(); syncToolbar();
    }
    var displayEntries = [['sweep', 'Sweep'], ['titles', 'Titles'], ['details', 'Details'], ['sectors', 'Sector names']];
    if (opts.communications) displayEntries.push(['radio', 'Radio'], ['teams', 'Teams']);
    displayEntries.forEach(function (entry) {
      var key = entry[0];
      var button = h('button', { type: 'button', class: 'chip', text: entry[1], 'data-display': key, 'aria-pressed': String(display[key]), onclick: function () {
        display[key] = !display[key];
        if (key === 'radio' && !display.radio) { transmissions = []; U.clear(radioLog); root.clearTimeout(radioTimer); }
        button.setAttribute('aria-pressed', String(display[key]));
        persistDisplay(); syncToolbar(); drawStatic(); draw(Date.now(), sweepAt(Date.now()));
      } });
      displayControls.appendChild(button);
    });
    function placeControls() {
      pageControls.forEach(function (control) { if (control.parentNode !== toolbarControls) toolbarControls.appendChild(control); });
      if (displayControls.parentNode !== toolbarControls) toolbarControls.appendChild(displayControls);
    }
    function restoreControls() {
      pageControls.forEach(function (control, i) {
        var place = controlPlaces[i];
        if (place.parentNode) place.parentNode.replaceChild(control, place);
      });
      pageControls = []; controlPlaces = [];
    }
    function setControls(controls, count) {
      var restore = root.LabUI && root.LabUI.captureState ? root.LabUI.captureState(toolbarControls) : function () {};
      if (count !== undefined) filterCount = count;
      syncToolbar();
      if (controls.length !== pageControls.length || controls.some(function (control, i) { return control !== pageControls[i]; })) {
        pageControls.forEach(function (control, i) {
          var place = controlPlaces[i];
          if (place.parentNode) place.parentNode.replaceChild(control, place);
          else control.remove();
        });
        pageControls = controls;
        controlPlaces = controls.map(function (control) {
          var place = root.document.createComment('radar controls');
          if (control.parentNode) control.parentNode.insertBefore(place, control);
          return place;
        });
      }
      placeControls();
      restore();
    }
    syncToolbar();
    function isFull() { return frameEl.classList.contains('radar-max'); }
    function labelFull() {
      var full = isFull();
      U.clear(fullButton);
      if (root.LabUI && root.LabUI.icon) fullButton.appendChild(root.LabUI.icon(full ? 'shrink' : 'expand'));
      fullButton.setAttribute('aria-label', full ? 'Exit full screen' : 'Full screen');
      fullButton.title = full ? 'Exit full screen (F or Esc)' : 'Full screen (F)';
      fullButton.setAttribute('aria-pressed', full ? 'true' : 'false');
    }
    // While full screen the frame lives under <body>, with a placeholder where it was, so a page that redraws its
    // content (a refresh of the list or of the Work page) cannot detach it: a detached element leaves full screen.
    var placeholder = root.document.createComment('radar');
    function lift() {
      if (frameEl.parentNode === root.document.body) return;
      if (frameEl.parentNode) frameEl.parentNode.replaceChild(placeholder, frameEl);
      root.document.body.appendChild(frameEl);
    }
    function lower() {
      if (frameEl.parentNode !== root.document.body) return;
      if (placeholder.parentNode) placeholder.parentNode.replaceChild(frameEl, placeholder);
      else node.appendChild(frameEl);
    }
    function setFull(on) {
      if (on) lift();
      frameEl.classList.toggle('radar-max', on);
      if (!on) lower();
      syncPanel();
      placeControls();
      syncToolbar();
      root.document.documentElement.classList.toggle('radar-maxed', on && !root.document.fullscreenElement);
      labelFull();
      W = 0; resize(); redraw();
    }
    function toggleFull() {
      var d = root.document;
      if (isFull()) {
        if (d.fullscreenElement === frameEl && d.exitFullscreen) d.exitFullscreen().catch(function () { setFull(false); });
        else setFull(false);
        return;
      }
      lift();
      if (frameEl.requestFullscreen) {
        frameEl.requestFullscreen({ navigationUI: 'hide' }).then(function () { setFull(true); }, function () { setFull(true); });
      } else setFull(true);
      box.focus({ preventScroll: true });
    }
    function onFullscreenChange() { if (root.document.fullscreenElement !== frameEl && isFull() && !root.document.documentElement.classList.contains('radar-maxed')) setFull(false); }
    function onDocKey(e) { if (e.key === 'Escape' && isFull() && !root.document.fullscreenElement && !active) { e.preventDefault(); setFull(false); } }
    fullButton.addEventListener('click', toggleFull);
    root.document.addEventListener('fullscreenchange', onFullscreenChange);
    root.document.addEventListener('keydown', onDocKey);
    labelFull();
    var ctx = canvas.getContext('2d');
    var bg = root.document.createElement('canvas');
    var W = 0, dpr = 1, R = 0, C = 0, T = 0;
    var secs = [], secByKey = {};
    var blips = [], byId = {}, order = [];
    var labelMetrics = Object.create(null);
    var state = {};
    var itemRows = Object.create(null), selectedRow = null;
    var active = '', hover = '', pinned = false, touchMode = false;
    var running = false, raf = 0, last = 0, stopped = false, visible = true, dataNow = Date.now(), shown = false;
    var col = {}, transmissions = [], seenRadio = new Map(), radioTimer = null, handsOff = false;
    // The command center: the chosen sessions and the recipients of the open composer as the page reports them, the
    // composer, the conversation of the pinned session, and whether a text field of the panel has the focus.
    var chosen = new Set(), previewed = new Set(), checkable = false, composing = false, suspended = false, typing = false, lastLayout = null;
    var conv = null, convFor = '', convHint = null, optionNodes = Object.create(null);

    function readColours() {
      Object.keys(TONE_VAR).forEach(function (k) { col[k] = cssVar(TONE_VAR[k], '#8d9bb8'); });
      col.label = cssVar('--ink-300', '#8d9bb8'); col.text = '#e8edf7';
      col.tower = cssVar('--beacon-400', '#ffb547'); col.sweep = cssVar('--radar-400', '#4de3c1');
    }

    // --- geometry ---

    // controlBounds are the rectangles of the frame controls in the scope's own coordinates, each with a four-pixel margin: the
    // right group, and Filters alone in the left corner when the right corner's group would reach the circle.
    var controlBounds = [];
    function overlapsControls(rect) {
      return controlBounds.some(function (c) { return rect.x < c.x + c.w && c.x < rect.x + rect.w && rect.y < c.y + c.h && c.y < rect.y + rect.h; });
    }
    function controlsBottom() { return controlBounds.reduce(function (m, c) { return Math.max(m, c.y + c.h); }, 0); }
    function px(r) { return T + r * (R - T); }
    // fitToolbar bounds the open options by the visible viewport: the room from the options' top edge to the bottom of what
    // the owner sees (a phone's keyboard and browser bars excluded), so that a short viewport scrolls the options inside
    // instead of running past the screen. The style adds the scope's own bound.
    function fitToolbar() {
      if (toolbarControls.hidden) return;
      var vv = root.visualViewport;
      var bottom = vv ? vv.offsetTop + vv.height : root.innerHeight;
      var room = Math.max(0, Math.floor(bottom - toolbarControls.getBoundingClientRect().top - 12));
      toolbarControls.style.setProperty('--radar-toolbar-room', room + 'px');
    }
    function fitLayout() {
      if (!frameEl.isConnected) return;
      var rect = frameEl.getBoundingClientRect();
      var style = root.getComputedStyle(frameEl);
      var left = isFull() ? parseFloat(style.paddingLeft) || 0 : 0;
      var right = isFull() ? parseFloat(style.paddingRight) || 0 : 0;
      var top = isFull() ? parseFloat(style.paddingTop) || 0 : 0;
      var bottom = isFull() ? parseFloat(style.paddingBottom) || 0 : 0;
      var width = Math.max(0, rect.width - left - right);
      if (width <= 0) return;
      var measured = Math.max(0, root.innerHeight - Math.max(0, rect.top) - (isFull() ? top + bottom : 24));
      var height = layoutHeight(typing, lastLayout, width, measured);
      if (height === measured) lastLayout = { width: width, height: height };
      var coarse = root.matchMedia && root.matchMedia('(pointer: coarse)').matches;
      var controlRow = coarse ? 58 : 52;
      var short = !isFull() && coarse && root.innerWidth > root.innerHeight && root.innerHeight <= 500;
      frameEl.classList.toggle('radar-short', short);
      var plotHeight = Math.max(64, height - (short ? controlRow : 0));
      frameEl.style.setProperty('--radar-content-top', top + 'px');
      frameEl.style.setProperty('--radar-inset', left + 'px');
      var portrait = height - 16 - 160 >= width;
      var panelWidth = 22 * (parseFloat(root.getComputedStyle(root.document.documentElement).fontSize) || 16) + 16;
      var landscapeFull = isFull() && root.innerWidth > root.innerHeight;
      var beside = !portrait && (landscapeFull || short ? width - plotHeight >= panelWidth : width >= 1100);
      frameEl.classList.toggle('radar-below', portrait);
      frameEl.classList.toggle('radar-beside', beside);
      frameEl.classList.toggle('radar-drawer', !portrait && !beside);
      if (!panelInitialized) {
        panelInitialized = true;
        panelVisible = portrait || beside;
        display.panel = panelVisible;
        syncPanel();
      }
      var side = Math.floor(Math.max(Math.min(short ? 64 : 240, width), portrait ? width : Math.min(plotHeight, width - (beside && panelVisible ? panelWidth : 0))));
      frameEl.style.setProperty('--radar-size', side + 'px');
      // Where the right corner's group of controls would reach the circle, Filters goes alone to the left corner.
      var btn = (fullButton.getBoundingClientRect().width) || (root.matchMedia && root.matchMedia('(pointer: coarse)').matches ? 44 : 38);
      var count = actions.children.length, mid = side / 2, rim0 = mid - (side < 420 ? 20 : 26);
      var groupWidth = count * btn + (count - 1) * 6;
      var nearX = Math.max(side - 4 - groupWidth - 4, Math.min(mid, side)), nearY = Math.min(mid, 4 + btn + 4);
      var split = !short && count > 2 && Math.hypot(mid - nearX, mid - nearY) - 8 < rim0;
      frameEl.classList.toggle('radar-controls-split', split);
      frameEl.style.setProperty('--radar-height', Math.max(height, side + (short ? controlRow : 0)) + 'px');
      frameEl.style.setProperty('--radar-panel-height', Math.max(0, height - side - 16) + 'px');
      fitToolbar();
      var drawerOffset = controlRow + (toolbarControls.hidden ? 0 : Math.ceil(toolbarControls.getBoundingClientRect().height) + 8);
      frameEl.style.setProperty('--radar-drawer-top', top + drawerOffset + 'px');
      frameEl.style.setProperty('--radar-drawer-height', Math.max(0, side - drawerOffset - 6) + 'px');
      var scopeRect = box.getBoundingClientRect();
      controlBounds = (split ? [optionsButton, actions] : [actions]).map(function (n) {
        var r = n.getBoundingClientRect();
        return { x: r.left - scopeRect.left - 4, y: r.top - scopeRect.top - 4, w: r.width + 8, h: r.height + 8 };
      });
    }
    function syncPanelLayout() {
      var rem = parseFloat(root.getComputedStyle(root.document.documentElement).fontSize) || 16;
      var wide = panel.getBoundingClientRect().width >= 48 * rem;
      if (panel.classList.contains('radar-panel-wide') === wide) return;
      panel.classList.toggle('radar-panel-wide', wide);
      itemsDisclosure.open = wide || display.items;
    }
    function resize() {
      fitLayout();
      syncPanelLayout();
      var rect = box.getBoundingClientRect();
      var w = Math.round(rect.width);
      // A short window can put the normal frame below the viewport during rotation.
      if (w < 64) return false;
      if (w === W && dpr === Math.min(2, root.devicePixelRatio || 1)) return false;
      W = w; dpr = Math.min(2, root.devicePixelRatio || 1);
      labelMetrics = Object.create(null);
      [canvas, bg].forEach(function (c) { c.width = Math.round(W * dpr); c.height = Math.round(W * dpr); });
      canvas.style.width = W + 'px'; canvas.style.height = W + 'px';
      C = W / 2; R = C - (W < 420 ? 20 : 26);
      // Keep the rim clear of every group of controls, including their four-pixel label exclusion margin.
      controlBounds.forEach(function (c) {
        var nearestX = Math.max(c.x, Math.min(C, c.x + c.w)), nearestY = Math.max(c.y, Math.min(C, c.y + c.h));
        R = Math.min(R, Math.hypot(C - nearestX, C - nearestY) - 8);
      });
      R = Math.max(R, 60);
      T = Math.max(10, R * 0.05);
      drawStatic();
      return true;
    }

    // drawStatic draws what does not move into bg: the screen, the sectors as alternating bands split by hairline spokes,
    // the three range rings (the inner ring and the outer ring dotted, the idle ring solid), the rim and its bearing
    // ticks, the runways (each machine's workers against its cap, an arc just outside the rim) and the sectors' names.
    function drawStatic() {
      var g = bg.getContext('2d');
      g.setTransform(dpr, 0, 0, dpr, 0, 0);
      g.clearRect(0, 0, W, W);
      var grad = g.createRadialGradient(C, C, 0, C, C, R);
      grad.addColorStop(0, '#0f1d31'); grad.addColorStop(0.7, '#0a1322'); grad.addColorStop(1, '#070b14');
      g.fillStyle = grad; g.beginPath(); g.arc(C, C, R, 0, TAU); g.fill();
      if (secs.length > 1) {
        g.fillStyle = 'rgba(122,162,255,.035)';
        secs.forEach(function (s, i) {
          if (i % 2) return;
          g.beginPath(); g.moveTo(C, C); g.arc(C, C, R, s.start, s.start + s.width); g.closePath(); g.fill();
        });
        g.strokeStyle = scopeInk(SCOPE_LINES.spoke); g.lineWidth = 1;
        secs.forEach(function (s) {
          g.beginPath(); g.moveTo(C + Math.cos(s.start) * T, C + Math.sin(s.start) * T);
          g.lineTo(C + Math.cos(s.start) * R, C + Math.sin(s.start) * R); g.stroke();
        });
      }
      g.lineWidth = 1;
      [RING.inner, RING.idle, RING.outer].forEach(function (r) {
        g.strokeStyle = scopeInk(r === RING.idle ? SCOPE_LINES.idle : SCOPE_LINES.dotted);
        g.setLineDash(r === RING.idle ? [] : [2, 4]);
        g.beginPath(); g.arc(C, C, px(r), 0, TAU); g.stroke();
      });
      g.setLineDash([]);
      g.strokeStyle = scopeInk(SCOPE_LINES.rim); g.lineWidth = 1.25;
      g.beginPath(); g.arc(C, C, R, 0, TAU); g.stroke();
      for (var d = 0; d < 360; d += 5) {
        var tick = SCOPE_LINES.ticks.find(function (t) { return d % t.every === 0; }), a = d * Math.PI / 180;
        g.strokeStyle = scopeInk(tick.alpha); g.lineWidth = tick.width;
        g.beginPath(); g.moveTo(C + Math.cos(a) * R, C + Math.sin(a) * R);
        g.lineTo(C + Math.cos(a) * (R - tick.length), C + Math.sin(a) * (R - tick.length)); g.stroke();
      }
      g.lineWidth = 1;
      g.lineCap = 'round'; g.lineWidth = 3;
      secs.forEach(function (sector) {
        if (!sector.runway) return;
        var runway = sector.runway, pad = Math.min(0.05, sector.width / 10);
        var start = sector.start + pad, end = sector.start + sector.width - pad, r = R + RUNWAY_GAP;
        g.globalAlpha = 1; g.strokeStyle = scopeInk(SCOPE_LINES.track);
        g.beginPath(); g.arc(C, C, r, start, end); g.stroke();
        g.strokeStyle = runway.blocked ? col.bad : col.ok; g.globalAlpha = 0.85;
        g.beginPath(); g.arc(C, C, r, start, runway.blocked ? end : start + (end - start) * runway.fill); g.stroke();
      });
      g.globalAlpha = 1; g.lineCap = 'butt'; g.lineWidth = 1;
      // Each sector's name sits outside the runway at its middle, along the ring as a bearing is, so that a long name
      // takes no more room at the sides than at the top; names in the lower half turn to read left to right. A name
      // takes the longest of its forms that fits its sector, keeps clear of the controls and stays inside the square;
      // the shortest form is cut with an ellipsis until it does. A name is never pushed inwards onto the runway.
      g.font = '600 ' + (W < 420 ? 9 : 10.5) + 'px "JetBrains Mono Variable", ui-monospace, monospace';
      var spaced = 'letterSpacing' in g;
      if (spaced) g.letterSpacing = W < 420 ? '0.5px' : '1px';
      g.textBaseline = 'middle'; g.textAlign = 'center'; g.fillStyle = col.label;
      var textHeight = W < 420 ? 12 : 14, at = R + (W < 420 ? 13 : 16);
      function inside(box) { return box.x >= 1 && box.y >= 1 && box.x + box.w <= W - 1 && box.y + box.h <= W - 1; }
      // placeName finds where a name goes in its sector: at its middle, else stepping out to either side until it is
      // clear of the controls. When no place is clear it answers null, or with anywhere the last place it tried, moved
      // under the controls.
      function placeName(s, name, anywhere) {
        var textWidth = g.measureText(name).width + (s.color ? 14 : 0), box, turn;
        for (var attempt = 0; attempt <= 8; attempt++) {
          var angle = s.mid + (attempt % 2 ? 1 : -1) * Math.ceil(attempt / 2) * s.width / 10;
          turn = angle + Math.PI / 2;
          if (Math.sin(angle) > 0.01) turn -= Math.PI;
          var rw = Math.abs(Math.cos(turn)) * textWidth + Math.abs(Math.sin(turn)) * textHeight;
          var rh = Math.abs(Math.sin(turn)) * textWidth + Math.abs(Math.cos(turn)) * textHeight;
          box = { x: C + Math.cos(angle) * at - rw / 2, y: C + Math.sin(angle) * at - rh / 2, w: rw, h: rh };
          if (!overlapsControls(box)) return { name: name, box: box, turn: turn };
        }
        if (!anywhere) return null;
        box.y = controlsBottom() + 4;
        return { name: name, box: box, turn: turn };
      }
      (display.sectors ? secs : []).forEach(function (s) {
        var room = Math.min(s.width * at - 16, W * 0.6) - (s.color ? 12 : 0);
        var forms = (s.names && s.names.length ? s.names : [s.name || String(s.key)]).map(function (n) { return String(n).toUpperCase(); });
        var placed = null;
        for (var i = 0; i < forms.length && !placed; i++) {
          if (g.measureText(forms[i]).width > room) continue;
          var p = placeName(s, forms[i]);
          if (p && inside(p.box)) placed = p;
        }
        if (!placed) {
          var name = forms[forms.length - 1];
          for (;;) {
            placed = placeName(s, name, true);
            if (name.length <= 3 || (g.measureText(name).width <= room && inside(placed.box))) break;
            name = name.slice(0, -2) + '…';
          }
        }
        var labelBox = placed.box;
        labelBox.x = Math.max(1, Math.min(W - labelBox.w - 1, labelBox.x));
        labelBox.y = Math.max(1, Math.min(W - labelBox.h - 1, labelBox.y));
        g.save();
        g.translate(labelBox.x + labelBox.w / 2, labelBox.y + labelBox.h / 2);
        g.rotate(placed.turn);
        if (s.color) {
          g.fillStyle = s.color; g.beginPath(); g.arc(-g.measureText(placed.name).width / 2 - 7, 0, 3, 0, TAU); g.fill();
          g.fillStyle = col.label;
        }
        g.fillText(placed.name, 0, 0);
        g.restore();
      });
      if (spaced) g.letterSpacing = '0px';
    }

    // --- motion ---

    function target(b, now) {
      var r = typeof b.r === 'function' ? b.r(b.drift && !reduce.matches ? now : dataNow) : b.r;
      return Math.max(0, Math.min(1, r));
    }

    function baseAlpha(b) { return (b.paused ? 0.35 : 1) * (b.tone === 'ended' ? 0.45 : b.tone === 'faint' ? 0.55 : b.tone === 'done' ? 0.4 : 1); }

    // step moves each blip towards its place: a quick ease when it changes, nothing at all with reduced motion.
    function step(dt, now) {
      var k = reduce.matches ? 1 : 1 - Math.exp(-dt / 0.35);
      var settled = true;
      blips.forEach(function (b) {
        var st = state[b.id];
        var tr = target(b, now), ta = b.angle, tal = baseAlpha(b);
        // A blip of the first picture is there at once; one that comes later fades in.
        if (!st) { st = state[b.id] = { r: tr, a: ta, al: reduce.matches || !shown ? tal : 0 }; }
        var da = ((ta - st.a + Math.PI) % TAU + TAU) % TAU - Math.PI;
        st.r += (tr - st.r) * k; st.a += da * k; st.al += (tal - st.al) * (reduce.matches ? 1 : 1 - Math.exp(-dt / 0.9));
        if (Math.abs(tr - st.r) > 0.001 || Math.abs(da) > 0.001 || Math.abs(tal - st.al) > 0.01) settled = false;
        var rr = px(st.r);
        st.x = C + Math.cos(st.a) * rr; st.y = C + Math.sin(st.a) * rr;
      });
      if (blips.length) shown = true;
      return settled;
    }

    // --- drawing ---

    function shape(b, x, y, size) {
      ctx.beginPath();
      if (b.shape === 'diamond') {
        var d = size * 1.2;
        ctx.moveTo(x, y - d); ctx.lineTo(x + d, y); ctx.lineTo(x, y + d); ctx.lineTo(x - d, y); ctx.closePath();
      } else if (b.shape === 'square') {
        var q = size * 0.95;
        ctx.rect(x - q, y - q, 2 * q, 2 * q);
      } else {
        ctx.arc(x, y, size, 0, TAU);
      }
    }

    function draw(now, sweep) {
      ctx.setTransform(1, 0, 0, 1, 0, 0);
      ctx.clearRect(0, 0, canvas.width, canvas.height);
      ctx.drawImage(bg, 0, 0);
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      var moving = !reduce.matches;
      var sweeping = moving && display.sweep;
      if (sweeping && ctx.createConicGradient) {
        var trail = 1.1;
        var g = ctx.createConicGradient(sweep - trail, C, C);
        g.addColorStop(0, 'rgba(77,227,193,0)');
        g.addColorStop(trail / TAU, handsOff ? 'rgba(255,107,107,.16)' : 'rgba(77,227,193,.13)');
        g.addColorStop(trail / TAU + 0.0001, 'rgba(77,227,193,0)');
        ctx.fillStyle = g;
        ctx.beginPath(); ctx.moveTo(C, C); ctx.arc(C, C, R, sweep - trail, sweep); ctx.closePath(); ctx.fill();
        ctx.strokeStyle = handsOff ? col.bad : col.sweep; ctx.globalAlpha = 0.7; ctx.lineWidth = 1.25;
        ctx.beginPath(); ctx.moveTo(C, C); ctx.lineTo(C + Math.cos(sweep) * R, C + Math.sin(sweep) * R); ctx.stroke();
        ctx.globalAlpha = 1;
      }
      // The tower, the console, at the centre: a Beacon light in a faint ring, red while hands-off holds the fleet.
      var tower = handsOff ? col.bad : col.tower;
      ctx.strokeStyle = tower; ctx.globalAlpha = 0.3; ctx.lineWidth = 1; ctx.beginPath(); ctx.arc(C, C, T, 0, TAU); ctx.stroke();
      ctx.globalAlpha = 0.18; ctx.fillStyle = tower; ctx.beginPath(); ctx.arc(C, C, 8, 0, TAU); ctx.fill();
      ctx.globalAlpha = 1; ctx.beginPath(); ctx.arc(C, C, 3.5, 0, TAU); ctx.fill();
      ctx.fillStyle = '#070b14'; ctx.beginPath(); ctx.arc(C, C, 1.25, 0, TAU); ctx.fill();

      var many = blips.length > 300;
      var lit = activeId();
      drawConnections(now, lit);
      if (sweeping && !many) drawSweepLight(sweep);
      blips.forEach(function (b) {
        var st = state[b.id];
        if (!st) return;
        var size = b.size || (many ? 3 : 4.5);
        var c = col[b.tone] || col.idle;
        ctx.globalAlpha = st.al;
        if (b.tone === 'warn') {
          var phase = moving ? ((now / 1600 + (hash32(b.id) % 100) / 100) % 1) : 0.5;
          ctx.strokeStyle = c; ctx.lineWidth = 1.5; ctx.globalAlpha = st.al * (1 - phase) * 0.7;
          ctx.beginPath(); ctx.arc(st.x, st.y, size + 3 + phase * 9, 0, TAU); ctx.stroke();
          ctx.globalAlpha = st.al;
        }
        var ringRadius = size + (b.shape === 'diamond' ? 4 : 3);
        if (b.ring) {
          ctx.strokeStyle = b.ring; ctx.lineWidth = many ? 1.5 : 2;
          if (b.context) {
            ctx.globalAlpha = st.al * 0.25;
            ctx.beginPath(); ctx.arc(st.x, st.y, ringRadius, 0, TAU); ctx.stroke();
            ctx.globalAlpha = st.al;
            ctx.strokeStyle = b.context.hot ? col.warn : b.ring;
            ctx.beginPath(); ctx.arc(st.x, st.y, ringRadius, -Math.PI / 2, -Math.PI / 2 + TAU * b.context.fraction); ctx.stroke();
          } else {
            ctx.beginPath(); ctx.arc(st.x, st.y, ringRadius, 0, TAU); ctx.stroke();
          }
        }
        ctx.fillStyle = c; shape(b, st.x, st.y, size); ctx.fill();
        if (b.roleInfo && b.roleInfo.coordinator) {
          ctx.strokeStyle = c; ctx.lineWidth = 1.5;
          [size + 6, size + 10].forEach(function (radius) { ctx.beginPath(); ctx.arc(st.x, st.y, radius, 0, TAU); ctx.stroke(); });
        } else if (b.roleInfo && b.roleInfo.marker) {
          var badgeX = st.x - size - 7, badgeY = st.y - size - 7;
          ctx.globalAlpha = 1; ctx.fillStyle = '#10192b'; ctx.beginPath(); ctx.arc(badgeX, badgeY, 7, 0, TAU); ctx.fill();
          ctx.strokeStyle = c; ctx.lineWidth = 1; ctx.stroke();
          ctx.fillStyle = '#e8edf7'; ctx.font = '700 10px "JetBrains Mono Variable", monospace'; ctx.textAlign = 'center'; ctx.textBaseline = 'middle';
          ctx.fillText(b.roleInfo.marker, badgeX, badgeY);
        }
        (b.marks || []).slice(0, 3).forEach(function (m, i) {
          ctx.fillStyle = m; ctx.globalAlpha = st.al;
          ctx.beginPath(); ctx.arc(st.x + size + 3 + i * 5, st.y - size - 2, 2.2, 0, TAU); ctx.fill();
        });
        if (b.paused) {
          ctx.strokeStyle = col.warn; ctx.globalAlpha = 1; ctx.lineWidth = 2;
          ctx.beginPath(); ctx.moveTo(st.x + size + 6, st.y + 2); ctx.lineTo(st.x + size + 6, st.y + 8);
          ctx.moveTo(st.x + size + 10, st.y + 2); ctx.lineTo(st.x + size + 10, st.y + 8); ctx.stroke();
        }
        if (chosen.has(b.id) || previewed.has(b.id)) {
          // A chosen blip: a dashed Beacon ring 4 px outside its project ring, clear of a coordinator's double ring.
          var outer = Math.max(ringRadius + 4, b.roleInfo && b.roleInfo.coordinator ? size + 14 : 0);
          ctx.globalAlpha = Math.max(0.75, st.al); ctx.strokeStyle = col.warn; ctx.lineWidth = 2; ctx.setLineDash([4, 3]);
          ctx.beginPath(); ctx.arc(st.x, st.y, outer, 0, TAU); ctx.stroke(); ctx.setLineDash([]);
        }
        if (b.id === lit) {
          ctx.globalAlpha = 1; ctx.strokeStyle = '#ffffff'; ctx.lineWidth = 1.5;
          ctx.beginPath(); ctx.arc(st.x, st.y, size + 8, 0, TAU); ctx.stroke();
        }
      });
      ctx.globalAlpha = 1;
      if (display.titles || blips.some(function (b) { return b.roleInfo && b.roleInfo.coordinator; })) drawLabels(lit);
    }

    // drawSweepLight is the sweep's light: a soft halo in each blip's colour under the blips it has just passed, under
    // the blips themselves so that it brightens them without covering them or dimming the rest.
    function drawSweepLight(sweep) {
      blips.forEach(function (b) {
        var st = state[b.id];
        if (!st) return;
        var light = sweepLight(sweep, Math.atan2(st.y - C, st.x - C));
        if (light <= 0) return;
        ctx.globalAlpha = st.al * 0.3 * light; ctx.fillStyle = col[b.tone] || col.idle;
        ctx.beginPath(); ctx.arc(st.x, st.y, (b.size || 4.5) + 4, 0, TAU); ctx.fill();
      });
      ctx.globalAlpha = 1;
    }

    function drawConnections(now, selected) {
      function position(id) { return id ? state[id] : { x: C, y: C }; }
      function line(connection, alpha, dashed, color) {
        var from = position(connection.from), to = position(connection.to);
        if (!from || !to) return null;
        ctx.globalAlpha = alpha; ctx.strokeStyle = color || col.info; ctx.lineWidth = dashed ? 1.5 : 1;
        ctx.setLineDash(dashed ? [4, 5] : []);
        ctx.beginPath(); ctx.moveTo(from.x, from.y); ctx.lineTo(to.x, to.y); ctx.stroke(); ctx.setLineDash([]);
        return { from: from, to: to };
      }
      var teams = teamLinks(blips, selected, display.teams);
      teams.forEach(function (connection) { line(connection, 0.22, false, teamColor(byId[connection.from], byId[connection.to]) || col.idle); });
      box.dataset.teamLinks = String(teams.length);
      transmissions = transmissions.filter(function (message) { return now - message.at < RADIO_MS; });
      if (display.radio) transmissions.forEach(function (message) {
        var elapsed = Math.max(0, now - message.at), progress = elapsed / RADIO_MS;
        var ends = line(message, (1 - progress) * 0.8, true);
        if (ends && !reduce.matches) {
          var travel = Math.min(1, elapsed / 1200);
          ctx.fillStyle = col.info; ctx.beginPath();
          ctx.arc(ends.from.x + (ends.to.x - ends.from.x) * travel, ends.from.y + (ends.to.y - ends.from.y) * travel, 2.5, 0, TAU); ctx.fill();
        }
      });
      ctx.globalAlpha = 1;
    }

    function radio(event) {
      if (!display.radio || root.document.hidden || !box.isConnected) return;
      var message = radioTransmission(event, Date.now());
      seenRadio.forEach(function (at, id) { if (Date.now() - at > RADIO_MS * 2) seenRadio.delete(id); });
      if (!message || seenRadio.has(message.id) || (message.from && !byId[message.from]) || (message.to && !byId[message.to])) return;
      seenRadio.set(message.id, message.at);
      while (seenRadio.size > 256) seenRadio.delete(seenRadio.keys().next().value);
      transmissions.push(message); transmissions = transmissions.slice(-64);
      function refreshRadio() {
        var now = Date.now();
        transmissions = transmissions.filter(function (m) { return now - m.at < RADIO_MS; });
        U.clear(radioLog);
        transmissions.forEach(function (m) {
          radioLog.appendChild(h('span', { 'data-radio': m.id, text: 'Message from ' + (m.from && byId[m.from] ? byId[m.from].label : 'tower') + ' to ' + (m.to && byId[m.to] ? byId[m.to].label : 'tower') + '. ' }));
        });
        redraw();
        root.clearTimeout(radioTimer);
        if (transmissions.length) radioTimer = root.setTimeout(refreshRadio, Math.max(1, Math.min.apply(null, transmissions.map(function (m) { return m.at + RADIO_MS - now; }))));
      }
      refreshRadio();
    }

    // drawLabels writes the label and sub-line of as many blips as there is room for, the selected one first, then
    // those that need a person, then the busiest; a label that would cover another is left out.
    function drawLabels(lit) {
      var max = W < 420 ? 5 : W < 720 ? 10 : blips.length > 300 ? 14 : 22;
      var ranked = blips.filter(function (b) { return b.label && state[b.id] && (display.titles || b.roleInfo && b.roleInfo.coordinator); }).sort(function (a, b) {
        var ac = !!(a.roleInfo && a.roleInfo.coordinator), bc = !!(b.roleInfo && b.roleInfo.coordinator);
        if (ac !== bc) return ac ? -1 : 1;
        if (a.id === lit) return -1;
        if (b.id === lit) return 1;
        return (LABEL_ORDER[a.tone] || 9) - (LABEL_ORDER[b.tone] || 9) || (a.rank || 0) - (b.rank || 0);
      });
      var boxes = [];
      var big = W < 420 ? 10 : 11;
      ctx.textBaseline = 'middle';
      for (var i = 0; i < ranked.length; i++) {
        var b = ranked[i], st = state[b.id];
        var mandatory = !!(b.roleInfo && b.roleInfo.coordinator);
        if (boxes.length >= max && !mandatory) continue;
        var sub = display.details && b.sub;
        if (st.al < 0.3 && b.id !== lit && !mandatory) continue;
        ctx.font = '600 ' + big + 'px "JetBrains Mono Variable", ui-monospace, monospace';
        var metrics = labelMetrics[b.id] || (labelMetrics[b.id] = {});
        metrics.title = fitLabel(ctx, b.label, W - 12, metrics.title);
        var title = metrics.title.text, tw = metrics.title.width;
        ctx.font = '500 ' + (big - 1) + 'px "JetBrains Mono Variable", ui-monospace, monospace';
        var sw = 0;
        if (sub) {
          metrics.sub = fitLabel(ctx, sub, W - 12, metrics.sub);
          sub = metrics.sub.text; sw = metrics.sub.width;
        }
        var w = Math.max(tw, sw), hgt = sub ? 26 : 14;
        var gap = mandatory ? 22 : 12;
        var left = st.x + gap + w > W - 4;
        var bx = { x: left ? st.x - gap - w : st.x + gap, y: st.y - hgt / 2, w: w, h: hgt };
        if (overlapsControls(bx)) bx.y = controlsBottom() + 4;
        bx.x = Math.max(4, Math.min(W - w - 4, bx.x));
        bx.y = Math.max(4, Math.min(W - hgt - 4, bx.y));
        function occupied(rect) { return overlapsControls(rect) || boxes.some(function (o) { return rect.x < o.x + o.w + 6 && o.x < rect.x + rect.w + 6 && rect.y < o.y + o.h + 2 && o.y < rect.y + rect.h + 2; }); }
        if (mandatory && occupied(bx)) {
          var found = false;
          for (var offset = 1; offset < W / (hgt + 4) && !found; offset++) {
            for (var sign = -1; sign <= 1; sign += 2) {
              var candidate = { x: Math.max(4, Math.min(W - w - 4, bx.x)), y: st.y - hgt / 2 + sign * offset * (hgt + 4), w: w, h: hgt };
              if (candidate.y >= 4 && candidate.y + hgt <= W - 4 && !occupied(candidate)) { bx = candidate; found = true; break; }
            }
          }
        }
        if (occupied(bx) && !mandatory) continue;
        boxes.push(bx);
        ctx.globalAlpha = Math.max(0.75, st.al);
        ctx.textAlign = 'left';
        ctx.font = '600 ' + big + 'px "JetBrains Mono Variable", ui-monospace, monospace';
        ctx.fillStyle = col.text; ctx.fillText(title, bx.x, sub ? bx.y + hgt / 2 - 6 : bx.y + hgt / 2);
        if (sub) {
          ctx.font = '500 ' + (big - 1) + 'px "JetBrains Mono Variable", ui-monospace, monospace';
          ctx.fillStyle = col.label; ctx.fillText(sub, bx.x, bx.y + hgt / 2 + 7);
        }
      }
      ctx.globalAlpha = 1;
    }

    // --- the loop ---

    function frame(t) {
      if (!running) return;
      var dt = Math.min(0.1, (t - last) / 1000 || 0);
      last = t;
      if (!box.isConnected) { pause(); return; }
      var now = Date.now();
      step(dt, now);
      draw(now, sweepAt(now));
      raf = root.requestAnimationFrame(frame);
    }
    function sweepAt(now) { return ((now / 5500) * TAU - Math.PI / 2) % TAU; }
    function canRun() { return !stopped && !reduce.matches && !root.document.hidden && visible && box.isConnected && blips.length > 0; }
    function resume() {
      if (running) return;
      if (!canRun()) { still(); return; }
      running = true; last = root.performance.now();
      raf = root.requestAnimationFrame(frame);
    }
    function pause() { running = false; root.cancelAnimationFrame(raf); }
    // still draws one frame where every blip is in its place: the picture with reduced motion, or while paused.
    function still() {
      if (!box.isConnected) return;
      resize();
      var keep = reduce;
      if (!running) {
        reduce = { matches: true, addEventListener: function () {} };
        step(1, Date.now());
        reduce = keep;
        draw(Date.now(), -Math.PI / 2);
      }
    }
    function redraw() { if (running) return; still(); }

    // --- selection, the card and the keyboard ---

    function activeId() { return hover || active; }
    function optionId(b) { return 'radar-opt-' + hash32(b.id).toString(36) + '-' + order.indexOf(b); }

    function select(id, pin) {
      active = id || '';
      pinned = !!active && !!pin;
      var b = byId[active];
      options.querySelectorAll('[aria-selected="true"]').forEach(function (o) { o.setAttribute('aria-selected', 'false'); });
      if (b) {
        box.setAttribute('aria-activedescendant', b.optionId);
        var o = root.document.getElementById(b.optionId);
        if (o) o.setAttribute('aria-selected', 'true');
      } else {
        box.removeAttribute('aria-activedescendant');
      }
      if (pin) hover = '';
      showCard();
      syncConversation();
      redraw();
    }

    // --- the conversation of the pinned session ---

    // syncConversation shows the conversation of the pinned session under its card, a hint while a blip is only
    // hovered, and nothing else. The conversation reads and follows the live feed only while it can be seen: the panel
    // shown, the composer closed, the radar on its page, the page visible.
    function syncConversation() {
      if (!command || !command.conversation || !byId) return;
      var b = byId[active];
      var pin = pinned && b ? active : '';
      if (pin !== convFor) {
        if (conv) conv.stop();
        conv = null; convFor = pin; U.clear(convSlot); convHint = null;
        if (pin) { conv = command.conversation(b, { onNavigate: leaveFull, newestFirst: true, disclosureKey: "radar-conversation-collapsed" }); convSlot.appendChild(conv.node); }
      }
      if (!pin && b && !composing) {
        if (!convHint) { U.clear(convSlot); convHint = h('p', { class: 'note radar-conversation-hint', text: 'Click to pin this session and see its conversation.' }); convSlot.appendChild(convHint); }
      } else if (convHint) { U.clear(convSlot); convHint = null; }
      convSlot.hidden = !conv && !convHint;
      if (conv) {
        if (panelVisible && !composing && !suspended && !stopped && !root.document.hidden && frameEl.isConnected) conv.start(); else conv.stop();
      }
    }

    function showCard() {
      var b = byId[activeId()];
      syncItemSelection();
      U.clear(card);
      prompt.hidden = !!b;
      if (!b || !b.card) { card.classList.add('hidden'); return; }
      card.appendChild(b.card());
      var openProps = { class: 'btn small radar-open', type: 'button', text: 'Open', onclick: function () { open(b); } };
      var actions = h('div', { class: 'btn-row radar-card-actions' },
        root.LabUI && root.LabUI.action ? root.LabUI.action('button', openProps) : h('button', openProps));
      if (b.actions) b.actions().forEach(function (action) { actions.appendChild(action); });
      card.appendChild(actions);
      card.classList.remove('hidden');
    }

    function drawAttention() {
      U.clear(attention);
      var needs = blips.filter(function (b) { return b.attention; });
      if (!needs.length) { attention.appendChild(h('p', { class: 'note', text: 'Nothing needs attention.' })); return; }
      needs.forEach(function (b) {
        attention.appendChild(h('button', { type: 'button', class: 'radar-attention-item', 'data-blip': b.id,
          onclick: function () { select(b.id, true); panel.open = true; } },
          h('span', { class: 'badge', text: b.attention }), h('span', { text: b.label }), h('span', { class: 'sub', text: b.sub || '' })));
      });
    }

    function syncItemSelection() {
      var row = itemRows[activeId()] || null;
      if (row === selectedRow) return;
      if (selectedRow) selectedRow.setAttribute('aria-pressed', 'false');
      if (row) row.setAttribute('aria-pressed', 'true');
      selectedRow = row;
    }

    function itemRow(b) {
      var progress = b.progress;
      var bar = null;
      if (progress && progress.total > 0) {
        var done = Math.max(0, Math.min(progress.total, progress.done));
        bar = h('span', { class: 'radar-item-progress', role: 'progressbar', 'aria-label': b.label + ' progress',
          'aria-valuemin': '0', 'aria-valuemax': String(progress.total), 'aria-valuenow': String(done) },
          h('span', { class: 'radar-item-progress-fill' }));
        bar.firstChild.style.width = Math.round(100 * done / progress.total) + '%';
      }
      var row = h('button', { type: 'button', class: 'radar-item', 'data-blip': b.id, 'aria-pressed': 'false' },
        h('span', { class: 'radar-item-id', text: b.label }),
        h('span', { class: 'radar-item-title', text: b.title || b.sub || '' }), bar,
        h('span', { class: 'radar-item-sessions' }, (b.marks || []).map(function (color, i) {
          var label = (b.markLabels || [])[i] || 'Session';
          var dot = h('span', { class: 'radar-item-session', role: 'img', 'aria-label': label, title: label });
          dot.style.backgroundColor = color; return dot;
        })));
      itemRows[b.id] = row;
      markRow(row, b.id);
      return row;
    }

    // --- chosen sessions and the composer's recipients ---

    // markRow shows a chosen row (or the row of a recipient of the open composer) with a check mark before its ID, and
    // ends the name of a chosen one with ", chosen".
    function markRow(row, id) {
      var idNode = row.querySelector('.radar-item-id');
      var on = chosen.has(id) || previewed.has(id);
      var check = row.querySelector('.radar-item-check'), word = row.querySelector('.radar-item-chosen');
      if (on && !check) idNode.insertBefore(h('span', { class: 'radar-item-check', 'aria-hidden': 'true', text: '\u2713 ' }), idNode.firstChild);
      else if (!on && check) check.remove();
      if (chosen.has(id) && !word) row.appendChild(h('span', { class: 'sr-only radar-item-chosen', text: ', chosen' }));
      else if (!chosen.has(id) && word) word.remove();
    }

    // syncMarks puts what is chosen into the listbox (aria-checked, and ", chosen" ending the text), the Items rows, the
    // Message sessions control (its badge and name) and the canvas.
    function syncMarks() {
      order.forEach(function (b) {
        var o = optionNodes[b.id];
        if (!o) return;
        var on = chosen.has(b.id);
        o.textContent = (b.text || b.label) + (on ? ', chosen' : '');
        if (checkable) o.setAttribute('aria-checked', String(on)); else o.removeAttribute('aria-checked');
      });
      Object.keys(itemRows).forEach(function (id) { markRow(itemRows[id], id); });
      if (messageButton) {
        messageCount.textContent = String(chosen.size);
        messageCount.classList.toggle('hidden', !chosen.size);
        messageButton.setAttribute('aria-label', 'Message sessions' + (chosen.size ? ', ' + chosen.size + ' chosen' : ''));
      }
      redraw();
    }

    // setMarks tells the scope which sessions the page has chosen, which the open composer will message, and whether the
    // listbox shows a checked state (the set is not empty, or the composer is on Chosen).
    function setMarks(chosenIds, previewIds, check) {
      chosen = new Set(chosenIds || []); previewed = new Set(previewIds || []);
      checkable = !!check || chosen.size > 0;
      syncMarks();
    }

    function announce(text) {
      U.clear(chosenLog);
      chosenLog.appendChild(h('span', { text: text }));
    }

    // setComposer puts the broadcast composer in the panel below its head (parts: {form, recipients}), or takes it out.
    // Opening shows the panel, a drawer in a drawer layout; closing puts Details back as it was.
    function setComposer(parts) {
      composing = !!parts;
      panel.classList.toggle('radar-composing', composing);
      U.clear(composerForm); U.clear(composerList);
      if (parts) { composerForm.appendChild(parts.form); composerList.appendChild(parts.recipients); }
      if (messageButton) messageButton.setAttribute('aria-expanded', String(composing));
      if (composing && !panelVisible) {
        forcedPanel = true; panelVisible = true; syncPanel(); resize(); redraw();
      } else if (!composing && forcedPanel) {
        forcedPanel = false; panelVisible = false; syncPanel(); resize(); redraw();
      } else syncConversation();
    }

    function leaveFull() { if (isFull()) toggleFull(); }

    function drawItems() {
      var scroll = itemsList.scrollTop;
      var focused = root.document.activeElement;
      var focusedId = focused && itemsList.contains(focused) ? focused.getAttribute('data-blip') : '';
      U.clear(itemsList); itemRows = Object.create(null); selectedRow = null;
      var groups = groupBlips(order, opts.itemGroups);
      groups.forEach(function (group) {
        itemsList.appendChild(h('section', { class: 'radar-item-group', 'data-state': group.key },
          h('h3', { text: group.name + ' · ' + group.blips.length }), group.blips.map(itemRow)));
      });
      if (!groups.length) itemsList.appendChild(h('p', { class: 'note', text: 'No items shown.' }));
      itemsList.scrollTop = scroll;
      if (focusedId && itemRows[focusedId]) itemRows[focusedId].focus({ preventScroll: true });
      syncItemSelection();
    }
    // On the Sessions radar a click on a row with Shift, Ctrl or Cmd, or any click while the composer chooses, chooses
    // the session instead of pinning it. A row that is pressed with such a click is not pinned by the focus it takes.
    var rowPress = false;
    function choosingGesture(e) { return !!command && (e.shiftKey || e.ctrlKey || e.metaKey || command.isChoosing()); }
    function selectItem(e) {
      var row = e.target.closest('.radar-item');
      if (!row || !itemsList.contains(row) || hoverSkips(e, row, pinned)) return;
      var id = row.getAttribute('data-blip');
      if (e.type === 'click' && choosingGesture(e)) { rowPress = false; command.onToggle(id); return; }
      if (e.type === 'focusin' && rowPress) return;
      if (command && e.type !== 'click' && command.isChoosing()) return;
      rowPress = false;
      select(id, true);
    }
    itemsList.addEventListener('pointerover', selectItem);
    itemsList.addEventListener('focusin', selectItem);
    itemsList.addEventListener('click', selectItem);
    itemsList.addEventListener('pointerdown', function (e) { rowPress = choosingGesture(e); });

    function nearest(x, y, reach) {
      var best = null, bestD = reach * reach;
      blips.forEach(function (b) {
        var st = state[b.id];
        if (!st) return;
        var d = (st.x - x) * (st.x - x) + (st.y - y) * (st.y - y);
        if (d <= bestD) { bestD = d; best = b; }
      });
      return best;
    }

    function local(e) {
      var rect = canvas.getBoundingClientRect();
      return { x: e.clientX - rect.left, y: e.clientY - rect.top };
    }

    function open(b) { if (b && opts.onOpen) opts.onOpen(b); else if (b && b.href) root.location.hash = b.href.replace(/^#/, ''); }

    canvas.addEventListener('pointermove', function (e) {
      if (e.pointerType !== 'mouse' || pinned) return;
      var p = local(e), b = nearest(p.x, p.y, 14);
      var id = b ? b.id : '';
      canvas.style.cursor = b ? 'pointer' : '';
      if (id !== hover) { hover = id; select(id, false); }
    });
    canvas.addEventListener('pointerleave', function (e) {
      if (e.pointerType !== 'mouse' || pinned) return;
      hover = ''; select('', false);
    });
    // A click pins the card on mouse and touch alike. Only Open or Enter opens the selected blip.
    canvas.addEventListener('click', function (e) {
      var p = local(e);
      var touch = touchMode;
      var b = nearest(p.x, p.y, touch ? 24 : 14);
      if (command && (e.shiftKey || e.ctrlKey || e.metaKey)) { if (b) command.onToggle(b.id); return; }
      if (command && command.isChoosing() && b) { command.onToggle(b.id); return; }
      select(b ? b.id : '', true);
    });
    canvas.addEventListener('pointerdown', function (e) { touchMode = e.pointerType !== 'mouse'; });

    box.addEventListener('keydown', function (e) {
      if (!e.metaKey && !e.ctrlKey && !e.altKey) {
        if (e.key.toLowerCase() === 't') { e.preventDefault(); toggleToolbar(); return; }
        if (e.key.toLowerCase() === 'f') { e.preventDefault(); toggleFull(); return; }
        if (command && e.key.toLowerCase() === 'm') { e.preventDefault(); command.onMessage(); return; }
      }
      if (!order.length) return;
      var i = order.indexOf(byId[active]);
      var next = null;
      switch (e.key) {
        case 'ArrowRight': case 'ArrowDown': next = order[(i + 1) % order.length]; break;
        case 'ArrowLeft': case 'ArrowUp': next = order[(i - 1 + order.length) % order.length]; break;
        case 'Home': next = order[0]; break;
        case 'End': next = order[order.length - 1]; break;
        // Enter opens on its release, so that the rest of the key does not reach what the opening shows (a dialog's
        // first button would take it and close the dialog).
        case 'Enter': if (byId[active]) { e.preventDefault(); pressed = active; } return;
        case 'Escape': if (active) { e.preventDefault(); select('', true); } return;
        case ' ': if (command && byId[active] && !e.metaKey && !e.ctrlKey && !e.altKey) { e.preventDefault(); command.onToggle(active); } return;
        case 'f': case 'F': if (!e.metaKey && !e.ctrlKey && !e.altKey) { e.preventDefault(); toggleFull(); } return;
        default: return;
      }
      e.preventDefault();
      select(next.id, true);
    });
    var pressed = '';
    box.addEventListener('keyup', function (e) {
      if (e.key === 'Enter' && pressed && pressed === active && byId[pressed]) { e.preventDefault(); var b = byId[pressed]; pressed = ''; open(b); }
      else pressed = '';
    });
    box.addEventListener('focus', function () { if (!active && order.length && !touchMode) select(order[0].id, true); });
    box.addEventListener('blur', function () { hover = ''; });

    // --- updates ---

    function update(list, sectorList, text, environment) {
      handsOff = !!(environment && environment.handsOff);
      box.dataset.handsOff = String(handsOff);
      dataNow = Date.now();
      var keyed = {};
      var newSecs = sectors(sectorList.map(function (s) { return s.key; }));
      newSecs.forEach(function (s, i) { s.name = sectorList[i].name; s.names = sectorList[i].names; s.color = sectorList[i].color; s.count = sectorList[i].count; s.runway = sectorList[i].runway; s.description = sectorList[i].description; keyed[s.key] = s; });
      var changedSecs = JSON.stringify(newSecs.map(function (s) { return [s.key, s.name, s.names, s.runway, s.color]; })) !== JSON.stringify(secs.map(function (s) { return [s.key, s.name, s.names, s.runway, s.color]; }));
      secs = newSecs; secByKey = keyed;
      blips = list.filter(function (b) { return secByKey[b.sector]; });
      byId = {};
      blips.forEach(function (b) { b.angle = angleIn(secByKey[b.sector], b.id); byId[b.id] = b; });
      Object.keys(state).forEach(function (id) { if (!byId[id]) delete state[id]; });
      Object.keys(labelMetrics).forEach(function (id) { if (!byId[id]) delete labelMetrics[id]; });
      // The keyboard's order: sector by sector, clockwise, and outside in within a sector.
      var secIndex = {};
      secs.forEach(function (s, i) { secIndex[s.key] = i; });
      order = blips.slice().sort(function (a, b) { return secIndex[a.sector] - secIndex[b.sector] || a.angle - b.angle; });
      U.clear(options);
      optionNodes = Object.create(null);
      order.forEach(function (b) {
        b.optionId = optionId(b);
        optionNodes[b.id] = h('div', { id: b.optionId, role: 'option', 'aria-selected': b.id === active ? 'true' : 'false', class: 'sr-only', text: b.text || b.label });
        options.appendChild(optionNodes[b.id]);
      });
      if (active && !byId[active]) { active = ''; pinned = false; }
      if (hover && !byId[hover]) hover = '';
      if (active) box.setAttribute('aria-activedescendant', byId[active].optionId); else box.removeAttribute('aria-activedescendant');
      caption.textContent = text || '';
      sectorText.setAttribute('aria-label', environment && environment.sectorLabel || 'Machine sectors');
      U.clear(sectorText);
      secs.forEach(function (sector) { if (sector.description) sectorText.appendChild(h('li', { text: sector.description })); });
      box.title = secs.map(function (sector) { return sector.description; }).filter(Boolean).join(' · ');
      empty.classList.toggle('hidden', blips.length > 0);
      box.setAttribute('aria-label', (opts.label || 'Radar') + (blips.length ? '' : ': ' + (opts.empty || 'nothing to show')));
      readColours();
      if (changedSecs || !W) { W = 0; }
      if (box.isConnected) { resize(); if (changedSecs) drawStatic(); }
      drawItems(); showCard(); drawAttention(); syncConversation(); syncMarks();
      if (!running) resume();
    }

    // While a text field of the panel has the focus the frame keeps its layout, whatever a phone's keyboard does to the
    // viewport's height, and lays out again when the field loses the focus. A focused field scrolls into view on a coarse pointer.
    function isTextField(el) {
      return !!el && (el.tagName === 'TEXTAREA' || (el.tagName === 'INPUT' && !/^(checkbox|radio|button|submit|reset|file|range|color|image|hidden)$/.test(el.type)));
    }
    panel.addEventListener('focusin', function (e) {
      if (!isTextField(e.target)) return;
      typing = true;
      if (root.matchMedia && root.matchMedia('(pointer: coarse)').matches) {
        root.setTimeout(function () { if (root.document.activeElement === e.target) e.target.scrollIntoView({ block: 'nearest' }); }, 120);
      }
    });
    panel.addEventListener('focusout', function (e) {
      if (!typing || (panel.contains(e.relatedTarget) && isTextField(e.relatedTarget))) return;
      typing = false;
      root.setTimeout(onResize, 0);
    });

    var ro = root.ResizeObserver ? new root.ResizeObserver(function () { if (resize()) redraw(); }) : null;
    if (ro) { ro.observe(frameEl); ro.observe(node); ro.observe(toolbarControls); }
    function onResize() { if (resize()) redraw(); }
    function onFonts() { labelMetrics = Object.create(null); if (W) drawStatic(); redraw(); }
    var fonts = root.document.fonts;
    if (fonts && fonts.addEventListener) fonts.addEventListener('loadingdone', onFonts);
    root.addEventListener('resize', onResize);
    root.addEventListener('scroll', fitToolbar, { passive: true });
    if (root.visualViewport) root.visualViewport.addEventListener('resize', onResize);
    var io = root.IntersectionObserver ? new root.IntersectionObserver(function (es) { visible = es[0].isIntersecting; if (visible) resume(); else pause(); }) : null;
    if (io) io.observe(box);
    function onVisibility() { if (root.document.hidden) pause(); else resume(); syncConversation(); }
    function onMotion() { pause(); state = {}; resume(); }
    function onScheme() { readColours(); W = 0; resize(); redraw(); }
    root.document.addEventListener('visibilitychange', onVisibility);
    if (reduce.addEventListener) reduce.addEventListener('change', onMotion);
    var scheme = root.matchMedia ? root.matchMedia('(prefers-color-scheme: dark)') : null;
    if (scheme && scheme.addEventListener) scheme.addEventListener('change', onScheme);
    readColours();

    return {
      node: node,
      update: update,
      radio: radio,
      setControls: setControls,
      setFilterCount: function (count) { filterCount = count; syncToolbar(); },
      hideControls: restoreControls,
      // attached tells the radar that its node is in the page again, after a view put it back.
      attached: function () { suspended = false; W = 0; resize(); resume(); syncConversation(); },
      // suspend ends what the panel keeps running (the conversation's reads) while the radar is not on its page.
      suspend: function () { suspended = true; syncConversation(); },
      setMarks: setMarks, setComposer: setComposer, announce: announce, leaveFull: leaveFull,
      // focusMessageControl puts the focus on the Message sessions control, where a composer that closes sends it back to a page that has no other opener.
      focusMessageControl: function () { if (messageButton && messageButton.isConnected) messageButton.focus({ preventScroll: true }); },
      stop: function () {
        stopped = true; pause(); root.clearTimeout(radioTimer);
        if (conv) { conv.stop(); conv = null; convFor = ''; }
        if (isFull()) { if (root.document.fullscreenElement === frameEl && root.document.exitFullscreen) root.document.exitFullscreen().catch(function () {}); setFull(false); }
        restoreControls();
        root.removeEventListener('resize', onResize);
        if (fonts && fonts.removeEventListener) fonts.removeEventListener('loadingdone', onFonts);
        root.removeEventListener('scroll', fitToolbar);
        if (root.visualViewport) root.visualViewport.removeEventListener('resize', onResize);
        root.document.removeEventListener('fullscreenchange', onFullscreenChange);
        root.document.removeEventListener('keydown', onDocKey);
        if (ro) ro.disconnect();
        if (io) io.disconnect();
        root.document.removeEventListener('visibilitychange', onVisibility);
        if (reduce.removeEventListener) reduce.removeEventListener('change', onMotion);
        if (scheme && scheme.removeEventListener) scheme.removeEventListener('change', onScheme);
      },
    };
  }

  var Radar = {
    roleInfo: roleInfo, teamColor: teamColor, contextFill: contextFill, sessionActions: sessionActions, RADIO_MS: RADIO_MS, radioTransmission: radioTransmission, teamLinks: teamLinks, machineRunway: machineRunway, sectorNames: sectorNames, sweepLight: sweepLight, SWEEP_TAIL: SWEEP_TAIL, SCOPE_INK: SCOPE_INK, SCOPE_LINES: SCOPE_LINES, RING: RING, DRIFT_HALF_MS: DRIFT_HALF_MS, hash32: hash32, steps: steps, band: band, finished: finished,
    sessionRadius: sessionRadius, sessionDrifts: sessionDrifts, sessionTone: sessionTone, itemRadius: itemRadius, itemTone: itemTone,
    fitLabel: fitLabel, layoutHeight: layoutHeight, sectors: sectors, angleIn: angleIn, machineSectors: machineSectors, projectSectors: projectSectors, displayPrefs: displayPrefs, hoverSkips: hoverSkips, groupBlips: groupBlips, scope: scope,
  };
  if (typeof module !== 'undefined' && module.exports) module.exports = Radar; else root.LabRadar = Radar;
})(typeof window !== 'undefined' ? window : globalThis);
