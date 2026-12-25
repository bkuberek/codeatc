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

  // --- the scope ---

  var TONE_VAR = { ok: '--radar-400', warn: '--beacon-400', bad: '--red-400', info: '--sky-400', idle: '--ink-300', done: '--radar-400', ended: '--ink-400', faint: '--ink-400' };
  var LABEL_ORDER = { bad: 0, warn: 1, ok: 2, info: 3, idle: 4, done: 5, faint: 6, ended: 7 };

  function cssVar(name, fallback) {
    var v = root.getComputedStyle ? root.getComputedStyle(root.document.documentElement).getPropertyValue(name).trim() : '';
    return v || fallback;
  }

  // scope builds a radar. opts: {label (the list's name), empty (the text when there is no blip), onOpen(blip)}. Its
  // update(blips, sectorList, caption) draws the blips: each {id, sector (a key), r (a radius, or a function of now),
  // drift, tone, shape ('circle', 'diamond' or 'square', a Work page's owner item), ring (a colour or ''), marks (colours), size, label, sub, text (what
  // a screen reader hears), card() (the node the card shows), attention (a reason, or ''), href}.
  // toolbar: {storageKey, legend}; setControls(nodes, activeFilterCount) moves the page's controls into the scope overlay.
  // hideControls() restores them when switching views; stop() removes listeners and restores controls.
  function displayPrefs(saved, reduced) {
    var defaults = { normal: false, full: false, sweep: !reduced, titles: true, details: true, sectors: true, legend: false, panel: false, items: false, radio: true, teams: false };
    Object.keys(defaults).forEach(function (k) { if (saved && typeof saved[k] === 'boolean') defaults[k] = saved[k]; });
    return defaults;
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
    var overview = h('div', { class: 'radar-panel-overview' }, caption, prompt, card,
      h('section', { 'aria-label': 'Needs attention' }, h('h2', { text: 'Needs attention' }), attention), legendDisclosure);
    var panelBody = h('div', { class: 'radar-panel-body' }, overview, itemsDisclosure);
    var panel = h('details', { id: controlsId + '-panel', class: 'radar-panel' }, h('summary', { text: 'Radar details' }), panelBody);
    var panelVisible = savedDisplay && typeof savedDisplay.panel === 'boolean' ? display.panel : false;
    var panelInitialized = !!(savedDisplay && typeof savedDisplay.panel === 'boolean');
    display.panel = panelVisible;
    panel.open = panelVisible;
    var drawerButton = h('button', { type: 'button', class: 'radar-panel-toggle', 'aria-controls': controlsId + '-panel', 'aria-label': 'Details', title: 'Details', 'aria-expanded': String(panelVisible), onclick: function () {
      panelVisible = !panelVisible; display.panel = panelVisible; persistDisplay();
      syncPanel(); resize(); redraw();
    } }, controlIcon('panel'));
    function controlIcon(name) {
      return root.LabUI && root.LabUI.icon ? root.LabUI.icon(name) : h('span', { 'aria-hidden': 'true', text: name === 'panel' ? '☰' : '▽' });
    }
    function syncPanel() {
      panel.open = panelVisible;
      panel.hidden = !panelVisible;
      frameEl.classList.toggle('radar-drawer-open', panelVisible);
      drawerButton.setAttribute('aria-expanded', String(panelVisible));
    }
    panel.addEventListener('toggle', function () {
      if (panel.open === panelVisible) return;
      panelVisible = panel.open; display.panel = panelVisible; persistDisplay();
      syncPanel(); resize(); redraw();
    });
    frameEl.appendChild(panel);
    actions.appendChild(optionsButton); actions.appendChild(drawerButton); actions.appendChild(fullButton);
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
    var state = {};
    var itemRows = Object.create(null), selectedRow = null;
    var active = '', hover = '', pinned = false, touchMode = false;
    var running = false, raf = 0, last = 0, stopped = false, visible = true, dataNow = Date.now(), shown = false;
    var col = {}, transmissions = [], seenRadio = new Map(), radioTimer = null, handsOff = false;

    function readColours() {
      Object.keys(TONE_VAR).forEach(function (k) { col[k] = cssVar(TONE_VAR[k], '#8d9bb8'); });
      col.ring = '#1d2a44'; col.ring2 = '#26344f'; col.label = cssVar('--ink-300', '#8d9bb8'); col.text = '#e8edf7';
      col.tower = cssVar('--beacon-400', '#ffb547'); col.sweep = cssVar('--radar-400', '#4de3c1');
    }

    // --- geometry ---

    var controlBounds = null;
    function overlapsControls(rect) {
      var c = controlBounds;
      return c && rect.x < c.x + c.w && c.x < rect.x + rect.w && rect.y < c.y + c.h && c.y < rect.y + rect.h;
    }
    function px(r) { return T + r * (R - T); }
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
      var height = Math.max(0, root.innerHeight - Math.max(0, rect.top) - (isFull() ? top + bottom : 24));
      var controlRow = root.matchMedia && root.matchMedia('(pointer: coarse)').matches ? 58 : 52;
      frameEl.style.setProperty('--radar-content-top', top + 'px');
      frameEl.style.setProperty('--radar-inset', left + 'px');
      var portrait = height - 16 - 160 >= width;
      var panelWidth = 22 * (parseFloat(root.getComputedStyle(root.document.documentElement).fontSize) || 16) + 16;
      var landscapeFull = isFull() && root.innerWidth > root.innerHeight;
      var beside = !portrait && (landscapeFull ? width - height >= panelWidth : width >= 1100);
      frameEl.classList.toggle('radar-below', portrait);
      frameEl.classList.toggle('radar-beside', beside);
      frameEl.classList.toggle('radar-drawer', !portrait && !beside);
      if (!panelInitialized) {
        panelInitialized = true;
        panelVisible = portrait || beside;
        display.panel = panelVisible;
        syncPanel();
      }
      var side = Math.floor(Math.max(Math.min(240, width), portrait ? width : Math.min(height, width - (beside && panelVisible ? panelWidth : 0))));
      frameEl.style.setProperty('--radar-size', side + 'px');
      frameEl.style.setProperty('--radar-height', Math.max(height, side) + 'px');
      frameEl.style.setProperty('--radar-panel-height', Math.max(0, height - side - 16) + 'px');
      var drawerOffset = controlRow + (toolbarControls.hidden ? 0 : Math.ceil(toolbarControls.getBoundingClientRect().height) + 8);
      frameEl.style.setProperty('--radar-drawer-top', top + drawerOffset + 'px');
      frameEl.style.setProperty('--radar-drawer-height', Math.max(0, side - drawerOffset - 6) + 'px');
      var scopeRect = box.getBoundingClientRect(), controlsRect = actions.getBoundingClientRect();
      controlBounds = { x: controlsRect.left - scopeRect.left - 4, y: controlsRect.top - scopeRect.top - 4, w: controlsRect.width + 8, h: controlsRect.height + 8 };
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
      [canvas, bg].forEach(function (c) { c.width = Math.round(W * dpr); c.height = Math.round(W * dpr); });
      canvas.style.width = W + 'px'; canvas.style.height = W + 'px';
      C = W / 2; R = C - (W < 420 ? 20 : 26);
      if (isFull() && root.matchMedia('(pointer: coarse) and (orientation: landscape) and (max-height: 600px)').matches && controlBounds) {
        // Keep the rim outside the corner controls, including their four-pixel label exclusion margin.
        var nearestX = Math.max(controlBounds.x, Math.min(C, controlBounds.x + controlBounds.w));
        var nearestY = Math.max(controlBounds.y, Math.min(C, controlBounds.y + controlBounds.h));
        R = Math.min(R, Math.hypot(C - nearestX, C - nearestY) - 8);
      }
      T = Math.max(10, R * 0.05);
      drawStatic();
      return true;
    }

    // drawStatic draws what does not move into bg: the rings, the bearing ticks, the sectors and their names.
    function drawStatic() {
      var g = bg.getContext('2d');
      g.setTransform(dpr, 0, 0, dpr, 0, 0);
      g.clearRect(0, 0, W, W);
      var grad = g.createRadialGradient(C, C, 0, C, C, R + 20);
      grad.addColorStop(0, '#0d1a2b'); grad.addColorStop(1, '#070b14');
      g.fillStyle = grad; g.beginPath(); g.arc(C, C, R, 0, TAU); g.fill();
      g.lineWidth = 1;
      [RING.inner, RING.idle - 0.1, 0.75, 1].forEach(function (r, i) {
        g.strokeStyle = i === 3 ? col.ring2 : col.ring;
        g.beginPath(); g.arc(C, C, px(r), 0, TAU); g.stroke();
      });
      g.strokeStyle = col.ring;
      for (var d = 0; d < 360; d += 10) {
        var a = d * Math.PI / 180, l = d % 30 === 0 ? 7 : 3.5;
        g.beginPath(); g.moveTo(C + Math.cos(a) * R, C + Math.sin(a) * R);
        g.lineTo(C + Math.cos(a) * (R - l), C + Math.sin(a) * (R - l)); g.stroke();
      }
      if (secs.length > 1) {
        g.setLineDash([2, 5]); g.strokeStyle = col.ring2;
        secs.forEach(function (s) {
          g.beginPath(); g.moveTo(C + Math.cos(s.start) * T, C + Math.sin(s.start) * T);
          g.lineTo(C + Math.cos(s.start) * R, C + Math.sin(s.start) * R); g.stroke();
        });
        g.setLineDash([]);
      }
      secs.forEach(function (sector) {
        if (!sector.runway) return;
        var runway = sector.runway, pad = Math.min(0.06, sector.width / 8);
        var start = sector.start + pad, end = sector.start + sector.width - pad;
        g.lineWidth = 4; g.strokeStyle = col.ring2;
        g.beginPath(); g.arc(C, C, R - 10, start, end); g.stroke();
        g.strokeStyle = runway.blocked ? col.bad : col.ok;
        g.beginPath(); g.arc(C, C, R - 10, start, runway.blocked ? end : start + (end - start) * runway.fill); g.stroke();
        g.lineWidth = 1;
      });
      // Each sector's name sits outside the ring at its middle, along the ring as a bearing is, so that a long name
      // takes no more room at the sides than at the top; names in the lower half turn to read left to right.
      g.font = '500 ' + (W < 420 ? 9.5 : 11) + 'px "JetBrains Mono Variable", ui-monospace, monospace';
      g.textBaseline = 'middle'; g.textAlign = 'center'; g.fillStyle = col.label;
      (display.sectors ? secs : []).forEach(function (s) {
        var at = R + (W < 420 ? 10 : 13);
        var name = s.name || String(s.key);
        var room = Math.min(s.width * at - 16, W * 0.6) - (s.color ? 12 : 0);
        while (name.length > 3 && g.measureText(name).width > room) name = name.slice(0, -2) + '…';
        var angle = s.mid, turn, labelBox;
        var textWidth = g.measureText(name).width, textHeight = W < 420 ? 12 : 14;
        for (var attempt = 0; attempt <= 8; attempt++) {
          angle = s.mid + (attempt % 2 ? 1 : -1) * Math.ceil(attempt / 2) * s.width / 10;
          turn = angle + Math.PI / 2;
          if (Math.sin(angle) > 0.01) turn -= Math.PI;
          var rw = Math.abs(Math.cos(turn)) * textWidth + Math.abs(Math.sin(turn)) * textHeight;
          var rh = Math.abs(Math.sin(turn)) * textWidth + Math.abs(Math.cos(turn)) * textHeight;
          labelBox = { x: C + Math.cos(angle) * at - rw / 2, y: C + Math.sin(angle) * at - rh / 2, w: rw, h: rh };
          if (!overlapsControls(labelBox)) break;
        }
        if (overlapsControls(labelBox)) labelBox.y = controlBounds.y + controlBounds.h + 4;
        g.save();
        g.translate(labelBox.x + labelBox.w / 2, labelBox.y + labelBox.h / 2);
        g.rotate(turn);
        if (s.color) {
          g.fillStyle = s.color; g.beginPath(); g.arc(-textWidth / 2 - 7, 0, 3, 0, TAU); g.fill();
          g.fillStyle = col.label;
        }
        g.fillText(name, 0, 0);
        g.restore();
      });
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
        g.addColorStop(trail / TAU, handsOff ? 'rgba(255,107,107,.2)' : 'rgba(77,227,193,.2)');
        g.addColorStop(trail / TAU + 0.0001, 'rgba(77,227,193,0)');
        ctx.fillStyle = g;
        ctx.beginPath(); ctx.moveTo(C, C); ctx.arc(C, C, R, sweep - trail, sweep); ctx.closePath(); ctx.fill();
        ctx.strokeStyle = handsOff ? col.bad : col.sweep; ctx.globalAlpha = 0.8; ctx.lineWidth = 1.5;
        ctx.beginPath(); ctx.moveTo(C, C); ctx.lineTo(C + Math.cos(sweep) * R, C + Math.sin(sweep) * R); ctx.stroke();
        ctx.globalAlpha = 1;
      }
      // the tower
      ctx.fillStyle = col.tower; ctx.beginPath(); ctx.arc(C, C, 4, 0, TAU); ctx.fill();
      ctx.strokeStyle = col.tower; ctx.globalAlpha = 0.35; ctx.lineWidth = 1; ctx.beginPath(); ctx.arc(C, C, T, 0, TAU); ctx.stroke();
      ctx.globalAlpha = 1;

      var many = blips.length > 300;
      var lit = activeId();
      drawConnections(now, lit);
      blips.forEach(function (b) {
        var st = state[b.id];
        if (!st) return;
        var a = Math.atan2(st.y - C, st.x - C);
        var behind = ((sweep - a) % TAU + TAU) % TAU;
        var glow = sweeping ? 0.72 + 0.28 * Math.max(0, 1 - behind / 2.4) : 1;
        var size = b.size || (many ? 3 : 4.5);
        var c = col[b.tone] || col.idle;
        ctx.globalAlpha = st.al * glow;
        if (b.tone === 'warn') {
          var phase = moving ? ((now / 1600 + (hash32(b.id) % 100) / 100) % 1) : 0.5;
          ctx.strokeStyle = c; ctx.lineWidth = 1.5; ctx.globalAlpha = st.al * (1 - phase) * 0.7;
          ctx.beginPath(); ctx.arc(st.x, st.y, size + 3 + phase * 9, 0, TAU); ctx.stroke();
          ctx.globalAlpha = st.al * glow;
        }
        if (b.ring) {
          ctx.strokeStyle = b.ring; ctx.lineWidth = many ? 1.5 : 2;
          var ringRadius = size + (b.shape === 'diamond' ? 4 : 3);
          if (b.context) {
            ctx.globalAlpha = st.al * 0.25;
            ctx.beginPath(); ctx.arc(st.x, st.y, ringRadius, 0, TAU); ctx.stroke();
            ctx.globalAlpha = st.al * glow;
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
        if (b.id === lit) {
          ctx.globalAlpha = 1; ctx.strokeStyle = '#ffffff'; ctx.lineWidth = 1.5;
          ctx.beginPath(); ctx.arc(st.x, st.y, size + 8, 0, TAU); ctx.stroke();
        }
      });
      ctx.globalAlpha = 1;
      if (display.titles || blips.some(function (b) { return b.roleInfo && b.roleInfo.coordinator; })) drawLabels(lit);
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
        var tw = ctx.measureText(b.label).width;
        ctx.font = '500 ' + (big - 1) + 'px "JetBrains Mono Variable", ui-monospace, monospace';
        var sw = sub ? ctx.measureText(sub).width : 0;
        var w = Math.max(tw, sw), hgt = sub ? 26 : 14;
        var gap = mandatory ? 22 : 12;
        var left = st.x + gap + w > W - 4;
        var bx = { x: left ? st.x - gap - w : st.x + gap, y: st.y - hgt / 2, w: w, h: hgt };
        if (overlapsControls(bx)) bx.y = controlBounds.y + controlBounds.h + 4;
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
        ctx.fillStyle = col.text; ctx.fillText(b.label, bx.x, sub ? bx.y + hgt / 2 - 6 : bx.y + hgt / 2);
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
      redraw();
    }

    function showCard() {
      var b = byId[activeId()];
      syncItemSelection();
      U.clear(card);
      prompt.hidden = !!b;
      if (!b || !b.card) { card.classList.add('hidden'); return; }
      card.appendChild(b.card());
      var actions = h('div', { class: 'btn-row radar-card-actions' },
        h('button', { class: 'btn small radar-open', type: 'button', text: 'Open', onclick: function () { open(b); } }));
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
      return row;
    }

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
    function selectItem(e) {
      var row = e.target.closest('.radar-item');
      if (!row || !itemsList.contains(row) || (e.type === 'pointerover' && (pinned || row.contains(e.relatedTarget)))) return;
      select(row.getAttribute('data-blip'), true);
    }
    itemsList.addEventListener('pointerover', selectItem);
    itemsList.addEventListener('focusin', selectItem);
    itemsList.addEventListener('click', selectItem);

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
      select(b ? b.id : '', true);
    });
    canvas.addEventListener('pointerdown', function (e) { touchMode = e.pointerType !== 'mouse'; });

    box.addEventListener('keydown', function (e) {
      if (!e.metaKey && !e.ctrlKey && !e.altKey) {
        if (e.key.toLowerCase() === 't') { e.preventDefault(); toggleToolbar(); return; }
        if (e.key.toLowerCase() === 'f') { e.preventDefault(); toggleFull(); return; }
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
      newSecs.forEach(function (s, i) { s.name = sectorList[i].name; s.color = sectorList[i].color; s.count = sectorList[i].count; s.runway = sectorList[i].runway; s.description = sectorList[i].description; keyed[s.key] = s; });
      var changedSecs = JSON.stringify(newSecs.map(function (s) { return [s.key, s.name, s.runway, s.color]; })) !== JSON.stringify(secs.map(function (s) { return [s.key, s.name, s.runway, s.color]; }));
      secs = newSecs; secByKey = keyed;
      blips = list.filter(function (b) { return secByKey[b.sector]; });
      byId = {};
      blips.forEach(function (b) { b.angle = angleIn(secByKey[b.sector], b.id); byId[b.id] = b; });
      Object.keys(state).forEach(function (id) { if (!byId[id]) delete state[id]; });
      // The keyboard's order: sector by sector, clockwise, and outside in within a sector.
      var secIndex = {};
      secs.forEach(function (s, i) { secIndex[s.key] = i; });
      order = blips.slice().sort(function (a, b) { return secIndex[a.sector] - secIndex[b.sector] || a.angle - b.angle; });
      U.clear(options);
      order.forEach(function (b) {
        b.optionId = optionId(b);
        options.appendChild(h('div', { id: b.optionId, role: 'option', 'aria-selected': b.id === active ? 'true' : 'false', class: 'sr-only', text: b.text || b.label }));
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
      drawItems(); showCard(); drawAttention();
      if (!running) resume();
    }

    var ro = root.ResizeObserver ? new root.ResizeObserver(function () { if (resize()) redraw(); }) : null;
    if (ro) { ro.observe(frameEl); ro.observe(node); ro.observe(toolbarControls); }
    function onResize() { if (resize()) redraw(); }
    root.addEventListener('resize', onResize);
    var io = root.IntersectionObserver ? new root.IntersectionObserver(function (es) { visible = es[0].isIntersecting; if (visible) resume(); else pause(); }) : null;
    if (io) io.observe(box);
    function onVisibility() { if (root.document.hidden) pause(); else resume(); }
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
      attached: function () { W = 0; resize(); resume(); },
      stop: function () {
        stopped = true; pause(); root.clearTimeout(radioTimer);
        if (isFull()) { if (root.document.fullscreenElement === frameEl && root.document.exitFullscreen) root.document.exitFullscreen().catch(function () {}); setFull(false); }
        restoreControls();
        root.removeEventListener('resize', onResize);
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
    roleInfo: roleInfo, teamColor: teamColor, contextFill: contextFill, sessionActions: sessionActions, RADIO_MS: RADIO_MS, radioTransmission: radioTransmission, teamLinks: teamLinks, machineRunway: machineRunway, RING: RING, DRIFT_HALF_MS: DRIFT_HALF_MS, hash32: hash32, steps: steps, band: band, finished: finished,
    sessionRadius: sessionRadius, sessionDrifts: sessionDrifts, sessionTone: sessionTone, itemRadius: itemRadius, itemTone: itemTone,
    sectors: sectors, angleIn: angleIn, machineSectors: machineSectors, projectSectors: projectSectors, displayPrefs: displayPrefs, groupBlips: groupBlips, scope: scope,
  };
  if (typeof module !== 'undefined' && module.exports) module.exports = Radar; else root.LabRadar = Radar;
})(typeof window !== 'undefined' ? window : globalThis);
