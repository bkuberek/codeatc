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
  // and any other a session runs on, each {key: the machine's ID, name, count of its sessions, coordinators and others: its live coordinators and its other
  // live sessions that are not workers (sessionBucket)}. A machine with no
  // session keeps its sector, so that the others do not move when it empties.
  function machineSectors(machines, sessions) {
    var byId = {};
    (machines || []).forEach(function (m) { if (m.status !== 'revoked') byId[m.id] = { key: m.id, name: m.name, count: 0, coordinators: 0, others: 0 }; });
    (sessions || []).forEach(function (s) {
      if (!byId[s.machine_id]) byId[s.machine_id] = { key: s.machine_id, name: s.machine_name || s.machine_id, count: 0, coordinators: 0, others: 0 };
      var sector = byId[s.machine_id], bucket = sessionBucket(s);
      sector.count++;
      if (bucket === 'coordinator') sector.coordinators++;
      else if (bucket === 'other') sector.others++;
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

  // streamSectors is the Sessions radar's Streams mode (console-api.md, "The radar"): a sector per project and stream
  // the sessions show, the project's streams in their order and then its sessions without a stream in a sector named
  // by the project; sessions of no project last. A key is the project's ID, or "<project ID>/<stream ID>".
  function streamSectors(projects, sessions) {
    var byId = new Map((projects || []).map(function (p) { return [p.id, p]; }));
    var groups = new Map();
    (sessions || []).forEach(function (session) {
      var project = session.project_id || '';
      var stream = project && session.stream ? session.stream : null;
      var key = !project ? 'no-project' : stream ? project + '/' + stream.id : project;
      if (!groups.has(key)) {
        var p = byId.get(project);
        var slug = project ? (p && p.slug) || project : '';
        var position = -1;
        if (stream) {
          position = ((p && p.streams) || []).findIndex(function (s) { return s.id === stream.id; });
          if (position < 0) position = 1e6;
        }
        groups.set(key, { key: key, project: project, stream: stream ? stream.slug : '', name: !project ? 'No project' : stream ? slug + ' · ' + stream.slug : slug, slug: slug, position: stream ? position : 1e9, count: 0 });
      }
      groups.get(key).count++;
    });
    return Array.from(groups.values()).sort(function (a, b) {
      if (!a.project !== !b.project) return a.project ? -1 : 1;
      return a.slug.localeCompare(b.slug) || a.project.localeCompare(b.project) || a.position - b.position || a.stream.localeCompare(b.stream);
    }).map(function (g) { return { key: g.key, project: g.project, stream: g.stream, name: g.name, count: g.count }; });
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

  // roleInfo names a session's role: a coordinator, a worker (a session without a role, or a driven one), or a role of
  // its project (a planner, a reviewer, ...), which the radar draws as a station, a dot and a hexagon.
  function roleInfo(role) {
    role = !role || role === 'driven' ? 'worker' : role;
    return { role: role, label: role.charAt(0).toUpperCase() + role.slice(1).replace(/-/g, ' '), coordinator: role === 'coordinator' };
  }

  function teamColor(from, to) { return from && from.ring || to && to.ring || ''; }

  var RADIO_MS = 4000;
  function radioTransmission(event, now) {
    var data = event && event.data;
    if (!data || event.type !== 'message.changed' || !data.id || !data.created_at || now - data.created_at > RADIO_MS || data.created_at > now + 1000) return null;
    return { id: data.id, from: data.from_kind === 'session' ? data.from_id : '', to: data.to_lane_id || '', at: data.created_at };
  }

  // teamLinks are the team lines of the selected (or hovered) blip: from a worker to its coordinator and from a role to
  // the lane it serves, when both ends are shown.
  function teamLinks(blips, selected) {
    var visible = new Set(blips.map(function (b) { return b.id; })), seen = new Set(), links = [];
    blips.forEach(function (b) {
      (b.team || []).forEach(function (id) {
        if (id === b.id || !visible.has(id) || (selected !== b.id && selected !== id)) return;
        var key = [b.id, id].sort().join(':');
        if (!seen.has(key)) { seen.add(key); links.push({ from: b.id, to: id }); }
      });
    });
    return links;
  }

  // fairShares is each machine's fair share of the workers (coordinators.md, "Automatic placement"), by ID: the pool is
  // the reachable machines allowed workers; a machine's share is the pool's live_workers times its cap over the pool's
  // caps (0 outside the pool), and it is over when it runs at least one more than its share.
  function fairShares(machines) {
    var pool = (machines || []).filter(function (m) { return m.reachable && m.allow_workers; });
    var workers = 0, caps = 0, out = {};
    pool.forEach(function (m) { workers += m.live_workers || 0; caps += Math.max(0, m.effective_worker_cap || 0); });
    (machines || []).forEach(function (m) {
      var inPool = pool.indexOf(m) >= 0 && caps > 0;
      var fair = inPool ? workers * Math.max(0, m.effective_worker_cap || 0) / caps : 0;
      out[m.id] = { fair: fair, over: inPool && (m.live_workers || 0) - fair >= 1 };
    });
    return out;
  }

  // machineRunway is a machine's runway: its workers against its cap, blocked with the reasons it takes no worker, and
  // over when share (fairShares) says it runs more than its fair share.
  function machineRunway(machine, floor, share) {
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
    var over = !!(share && share.over);
    var note = (over ? ', over its fair share of ' + share.fair.toFixed(1) : '') + (reasons.length ? ' — ' + reasons.join(', ') : ' — available');
    return { workers: workers, cap: cap, fill: cap ? Math.min(1, workers / cap) : 1, blocked: reasons.length > 0, over: over, note: note,
      description: machine.name + ': ' + workers + '/' + cap + ' workers' + note };
  }

  // sectorDescription says in words what a machine sector's name on the rim counts (sectorNames), for its title, the
  // caption and the screen reader's sector list: "alpha: 2 of 6 workers, 1 coordinator, 1 other session — available".
  // runway is the machine's (machineRunway), if any, crew its live coordinators and other sessions (machineSectors).
  function sectorDescription(name, runway, crew) {
    var c = crew || {}, parts = [];
    if (runway) parts.push(runway.workers + ' of ' + runway.cap + ' workers');
    if (c.coordinators) parts.push(c.coordinators + (c.coordinators === 1 ? ' coordinator' : ' coordinators'));
    if (c.others) parts.push(c.others + (c.others === 1 ? ' other session' : ' other sessions'));
    return name + ': ' + (parts.length ? parts.join(', ') : 'no sessions') + (runway ? runway.note : '');
  }

  // sessionBucket is what a session counts as in its machine sector's name (sectorNames): 'worker' for one the machine's
  // worker cap counts (live, managed, neither a coordinator nor driven, and not nested: workers and project roles alike, as
  // the console counts live_workers, roles.md "Limits"), 'coordinator', 'other' for every other live session (driven by
  // the owner, observed, nested), and 'ended'. Each session is in exactly one.
  function sessionBucket(s) {
    if (s.state === 'ended') return 'ended';
    if (s.role === 'coordinator') return 'coordinator';
    if (s.kind === 'managed' && s.role !== 'driven' && !s.parent_lane_id) return 'worker';
    return 'other';
  }

  // sectorNames are the forms a sector's name takes on the rim; the scope draws the first that fits its sector, else cuts
  // the last with an ellipsis. There is one form, the short one (owner, G50: the long forms in words overlapped on a
  // phone). A machine's (crew given: its sector's live coordinators and other sessions, machineSectors) is the name, the
  // runway's workers over the cap with W (machineRunway, when there is one), the coordinators with C and the other
  // sessions as +N, each left out when 0: "alpha · 2/6 W · 1 C · +1". A project's is its name and its sessions,
  // "harbor · 4". The legend and the sector's description (sectorDescription) say what the numbers are.
  function sectorNames(name, count, runway, crew) {
    var parts = crew ? [name, runway ? runway.workers + '/' + runway.cap + ' W' : '', crew.coordinators ? crew.coordinators + ' C' : '', crew.others ? '+' + crew.others : '']
      : [name, count ? String(count) : '', runway ? runway.workers + '/' + runway.cap : ''];
    return [parts.filter(Boolean).join(' · ')];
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

  // --- the readout ---

  // READOUT are the states a page's readout counts, each [tone, word], in the readout's order. A blip is in the state of
  // its tone. Sessions Radar: waiting (waiting for input or blocked), in trouble (unreachable or stalled), working,
  // starting (starting or pending), idle, done, ended. The Work radar: blocked, in review, in progress, to do, backlog
  // (backlog or unknown), done, canceled.
  var READOUT = {
    sessions: [['warn', 'waiting'], ['bad', 'in trouble'], ['ok', 'working'], ['info', 'starting'], ['idle', 'idle'], ['done', 'done'], ['ended', 'ended']],
    work: [['warn', 'blocked'], ['info', 'in review'], ['ok', 'in progress'], ['idle', 'to do'], ['faint', 'backlog'], ['done', 'done'], ['ended', 'canceled']],
  };

  // readoutNames are what a count says: its accessible name and its title, "Spotlight 3 working" and "Spotlight the
  // working ones", or, while its state is spotlit, "Show all; spotlighting 3 working" and "Show every blip".
  function readoutNames(n, word, pressed) {
    return pressed ? { name: 'Show all; spotlighting ' + n + ' ' + word, title: 'Show every blip' } : { name: 'Spotlight ' + n + ' ' + word, title: 'Spotlight the ' + word + ' ones' };
  }

  // spotlit says whether a blip stays lit under a spotlight (a state, or '' for none) and a team's light (focus, a Set
  // of IDs, or null): only when it is in both.
  function spotlit(b, spot, focus) { return (!focus || focus.has(b.id)) && (!spot || b.tone === spot); }

  // lightSet is what a coordinator (a station) lights, as a Set of blip IDs: itself, every blip of its project (blip.project),
  // the blips linked to it (blip.team), and the satellites and nested sessions of all of them (blip.parent), however deep.
  // The project decides as well as the links, because a link goes stale when a coordinator restarts after its roles or
  // workers launched. Null when id is not a station's; a coordinator with nothing else to light still lights itself.
  // index is lightIndex(blips), built once per list of blips; without it lightSet builds its own. The work is linear in
  // the blips: the seeds come from the indexes and each lit blip's children are visited once.
  function lightSet(blips, id, index) {
    var ix = index || lightIndex(blips), b = ix.byId[id];
    if (!b || blipKind(b) !== 'station') return null;
    var set = new Set([id]), queue = [id];
    function light(o) { if (!set.has(o.id)) { set.add(o.id); queue.push(o.id); } }
    if (b.project) (ix.byProject[b.project] || []).forEach(light);
    (ix.byLink[id] || []).forEach(light);
    for (var i = 0; i < queue.length; i++) (ix.children[queue[i]] || []).forEach(light);
    return set;
  }

  // lightIndex indexes blips for lightSet: each by its ID (the first of an ID), by its project, by each coordinator it
  // links to (blip.team), and under its parent.
  function lightIndex(blips) {
    var ix = { byId: Object.create(null), byProject: Object.create(null), byLink: Object.create(null), children: Object.create(null) };
    function push(map, key, o) { (map[key] || (map[key] = [])).push(o); }
    blips.forEach(function (o) {
      if (!(o.id in ix.byId)) ix.byId[o.id] = o;
      if (o.project) push(ix.byProject, o.project, o);
      (o.team || []).forEach(function (t) { push(ix.byLink, t, o); });
      if (o.parent) push(ix.children, o.parent, o);
    });
    return ix;
  }

  // --- the stage's layout ---
  //
  // One rule lays out the frame (console-api.md, "Layout and panel"): in normal and in full-screen mode, on Sessions and
  // on Work. It picks one of three layouts, Below, Beside or Drawer, and one of three places for the bar (the readout of
  // the states and the controls): over the square's corners, a row above it, or a rail at its left. The rule is pure:
  // layoutFrame takes the measures and answers the layout, the place and the sizes the frame's custom properties carry.

  // BAR_OVER is the smallest square whose corners may hold the bar; BAR_EDGE how far in from the square's top and side
  // edges the bar's groups lie there; CLEAR how far outside the rim the nearest point of each group must be; BAR_RETURN
  // how many px of the square the corners need to spare before the bar goes back to them from a row or a rail (more than
  // a banner is tall, so that one banner appearing and going does not move the bar back and forth).
  var BAR_OVER = 640, BAR_EDGE = 10, CLEAR = 8, BAR_RETURN = 64, PANEL_REM = 22, FRAME_GAP = 16;

  // barThickness is B, the bar's thickness as a row or a rail: 44 px, or 48 px for a coarse pointer.
  function barThickness(coarse) { return coarse ? 48 : 44; }

  // rimOf is the circle's radius on a square of a side: half of it less 26 px, or 20 px on a square under 420 px. No
  // control bounds it.
  function rimOf(side) { return side / 2 - (side < 420 ? 20 : 26); }

  // --- zoom and pan ---

  // The view ("Zoom and pan") is a transform of the drawing, never a layout of its own: the blips keep their places in the
  // scope's own coordinates, worked out for the zoom (placementZoom), and a point (x, y) of the scope is drawn at
  // (c + view.x + (x − c) × view.z, …), c the square's centre. view.z runs from 1 to ZOOM_MAX; the + and − controls
  // and the keys step through ZOOM_STEPS, and a pinch or Ctrl/Cmd and the wheel zoom smoothly between them.
  // view.x and view.y are the pan, clamped so that the zoomed square always covers the square: the scope never leaves
  // its frame.
  var ZOOM_STEPS = [1, 1.5, 2, 3, 4], ZOOM_MAX = 4;
  // clampView is a view kept inside its bounds on a square of a side.
  function clampView(view, side) {
    var z = Math.max(1, Math.min(ZOOM_MAX, Number(view && view.z) || 1)), room = side / 2 * (z - 1);
    function pan(v) { return Math.max(-room, Math.min(room, Number(v) || 0)); }
    return { z: z, x: pan(view && view.x), y: pan(view && view.y) };
  }
  // zoomStep is the next step of ZOOM_STEPS above a zoom (dir 1) or below it (dir −1), or the zoom itself at either end.
  function zoomStep(z, dir) {
    var e = 1e-6;
    if (dir > 0) { for (var i = 0; i < ZOOM_STEPS.length; i++) if (ZOOM_STEPS[i] > z + e) return ZOOM_STEPS[i]; return ZOOM_MAX; }
    for (var j = ZOOM_STEPS.length - 1; j >= 0; j--) if (ZOOM_STEPS[j] < z - e) return ZOOM_STEPS[j];
    return 1;
  }
  // placementZoom is the zoom the blips are placed for ("Zoom and pan", Groups follow the zoom), after zp, the one they
  // were placed for last, when the view's zoom is z. Placed for zp, the discs keep clear of each other at any zoom of
  // zp or more, so it never exceeds z: a zoom under zp places them again for z less GROUP_HYSTERESIS (a step of
  // ZOOM_STEPS at or under z where that is more, so the controls' steps place the same way both ways), and a zoom of at
  // least zp times GROUP_HYSTERESIS squared places them for z; anything in between keeps zp, so that a zoom held
  // still, or a pinch that trembles about a size, never splits and merges a group over and over.
  var GROUP_HYSTERESIS = 1.15;
  function placementZoom(zp, z) {
    var e = 1e-6;
    z = Math.max(1, Math.min(ZOOM_MAX, Number(z) || 1)); zp = Math.max(1, Math.min(ZOOM_MAX, Number(zp) || 1));
    if (z < zp - e) {
      var under = 1;
      ZOOM_STEPS.forEach(function (st) { if (st <= z + e) under = st; });
      return Math.max(1, under, z / GROUP_HYSTERESIS);
    }
    return z >= zp * GROUP_HYSTERESIS * GROUP_HYSTERESIS - e ? z : zp;
  }
  // zoomAbout is the view zoomed to z about a point of the square (px, py), which stays where it is on the screen
  // (the cursor of a wheel, the middle of a pinch, the square's centre for the controls and the keys), clamped.
  function zoomAbout(view, side, z, px, py) {
    var c = side / 2, nz = Math.max(1, Math.min(ZOOM_MAX, z));
    var wx = (px - c - view.x) / view.z + c, wy = (py - c - view.y) / view.z + c;
    return clampView({ z: nz, x: px - c - (wx - c) * nz, y: py - c - (wy - c) * nz }, side);
  }
  // viewPoint is where a point of the scope is drawn under a view; scopePoint is the point of the scope drawn at a point
  // of the square.
  function viewPoint(view, side, x, y) { var c = side / 2; return { x: c + view.x + (x - c) * view.z, y: c + view.y + (y - c) * view.z }; }
  function scopePoint(view, side, x, y) { var c = side / 2; return { x: (x - c - view.x) / view.z + c, y: (y - c - view.y) / view.z + c }; }
  // zoomModel is the zoom controls' group (n buttons: zoom in, zoom out, and fit while the view is zoomed: n is 2 or 3), a
  // row of round buttons 24 px across (28 px for a coarse pointer) as far apart as their hit area (zoomHit: 32 px, or 44 px)
  // less the button, so that neighbouring hit areas meet and never overlap: {w: the row's length, h: a button}. zoomRect is
  // the row in the square's bottom-left corner, ZOOM_EDGE px in from its left and bottom edges, where the sector names and
  // the labels keep clear of it.
  var ZOOM_EDGE = 10;
  function zoomHit(coarse) { return coarse ? 44 : 32; }
  function zoomModel(coarse, n) { var b = coarse ? 28 : 24, k = n || 3; return { w: k * b + (k - 1) * (zoomHit(coarse) - b), h: b, button: b }; }
  function zoomRect(side, coarse, n) { var m = zoomModel(coarse, n); return { x: ZOOM_EDGE, y: side - ZOOM_EDGE - m.h, w: m.w, h: m.h }; }
  // zoomPlace is where the zoom controls go (console-api.md, "Zoom and pan", Controls): 'none' for a coarse pointer (a
  // phone or a tablet, owner G50: two fingers pinch and one drags, and the buttons only covered the circle), so the square
  // keeps all its room; else 'corner', the square's bottom-left corner.
  function zoomPlace(coarse) { return coarse ? 'none' : 'corner'; }

  // barModel is the bar's two groups at their widest: the readout with the attention count and every state of the page
  // present, each count with three digits and the page's longest word, and the controls. The place of the bar is decided from it, never from the
  // counts at the time, so that it does not change when a state appears or disappears. A count is at least 28 px high
  // (36 px for a coarse pointer), as a control is 32 px wide and high, 2 px from the next (40 px, 4 px apart, for a coarse
  // pointer, whose 44 px hit areas then meet); the sizes of the stylesheet are these.
  // words are the readout's words, controls the number of controls. On a rail a count is its dot above its number: 9 px,
  // a 3 px gap, a 13 px number, 4 px of padding above and below and a 1 px border, so 35 px, or 36 px for a coarse
  // pointer; the model's rail is the column of the attention count and every state's count. The attention count leads the
  // readout: its glyph (the waiting blip's dot with its ping rings, 16 px) and its number, with no word, so it is narrower
  // than a state's count, and on a rail its glyph above its number makes it 16 + 3 + 13 + 8 + 2 = 42 px high. A readout
  // that scrolls (a row's or a rail's) has hudPad px of padding round its counts (3 px, or 4 px for a coarse pointer, half the
  // gap between counts), which holds their focus outlines and the edge counts' hit areas whole.
  var DIGITS = 3, DIGIT_PX = 8, WORD_PX = 6.5, RAIL_COUNT = 9 + 3 + 13 + 8 + 2, RAIL_ATTENTION = 16 + 3 + 13 + 8 + 2;
  function hudPad(coarse) { return coarse ? 4 : 3; }
  // countHit is a count's hit area, 32 px or 44 px for a coarse pointer: the counts lie its height less theirs apart (4 px,
  // or 8 px), so that the hit areas of neighbouring counts meet and never overlap.
  function countHit(coarse) { return coarse ? 44 : 32; }
  function barModel(coarse, words, controls) {
    var count = coarse ? 36 : 28, button = coarse ? 40 : 32, gap = coarse ? 4 : 2, between = countHit(coarse) - count, longest = 0, n = (words || []).length;
    (words || []).forEach(function (word) { longest = Math.max(longest, String(word).length); });
    return {
      // dot, number and word with their gaps and padding, one above another with no gap
      readout: { w: 7 + 9 + 6 + DIGITS * DIGIT_PX + 6 + Math.ceil(longest * WORD_PX) + 9 + 2, h: (n + 1) * count + n * between },
      // the buttons with their gap, 3 px of padding and a 1 px border
      controls: { w: controls * button + Math.max(0, controls - 1) * gap + 8, h: button + 8 },
      rail: n * Math.max(count, RAIL_COUNT) + Math.max(count, RAIL_ATTENTION) + n * between + 2 * hudPad(coarse),
    };
  }

  // railHolds says whether one column of a rail holds the bar on a square of a side: the controls' column, 6 px from the
  // rail's top, and under it, 6 px lower, the readout's column with every state of the page present, 6 px clear of its
  // bottom. Like the corners, it never depends on the counts at the time.
  function railHolds(side, model) { return 6 + model.controls.w + 6 + model.rail + 6 <= side; }

  // cornerRects are the rectangles of the bar's groups over the corners of a square of a side, in the square's own
  // coordinates: the readout in the top-left corner and the controls in the top-right, each BAR_EDGE in.
  function cornerRects(side, model) {
    return [
      { x: BAR_EDGE, y: BAR_EDGE, w: model.readout.w, h: model.readout.h },
      { x: side - BAR_EDGE - model.controls.w, y: BAR_EDGE, w: model.controls.w, h: model.controls.h },
    ];
  }

  // cornersHold says whether the corners of a square hold the bar clear of the circle: the nearest point of each group's
  // rectangle to the circle's centre is at least CLEAR outside the rim.
  function cornersHold(side, model) {
    var c = side / 2, limit = rimOf(side) + CLEAR;
    return cornerRects(side, model).every(function (r) {
      var nx = Math.max(r.x, Math.min(c, r.x + r.w)), ny = Math.max(r.y, Math.min(c, r.y + r.h));
      return Math.hypot(c - nx, c - ny) >= limit;
    });
  }

  // layoutFrame lays the frame out. m: {width (W, the frame's width less its padding), height (H: the window's inner
  // height less the frame's top in the page and a 20 px margin; immersive, the window's inner height less 8 px and the
  // tab bar; in full screen less the frame's padding; typing on a phone holds it, layoutHeight), upright (the window is
  // taller than it is wide), coarse, rem (a rem in px), words (the readout's words), controls, panelShown (whether
  // Details shows the panel; null when the owner has not decided and the layout does: shown Below and Beside), panelRoom (the
  // height a Below panel may take in the window once the page is scrolled to it, fitLayout; 0 when not measured), dock (the
  // bar's place at the last layout of the frame in the same mode, 'over', 'top' or 'side'; none for the first)}. The bar
  // leaves the corners as soon as they no longer hold it, and goes back to them from a row or a rail only when they hold
  // it on a square BAR_RETURN px smaller.
  // It answers {layout ('below', 'beside' or 'drawer'), dock ('over', 'top' or 'side'), size (the square's side S),
  // bar (the row above the square, 0 unless the bar is a row: B), rail (the rail at its left, 0
  // unless a rail: B, or 2 B with two columns), columns (a rail's columns, 0 unless a rail), thickness (B), height (the
  // frame's), panelHeight (a Below panel's, else the square's side), panelShown (whether the panel shows) and zoom (where
  // the zoom controls go, zoomPlace)}.
  function layoutFrame(m) {
    var W = Math.max(0, m.width), H = Math.max(0, m.height), rem = m.rem || 16, B = barThickness(m.coarse);
    var panel = PANEL_REM * rem + FRAME_GAP, model = barModel(m.coarse, m.words, m.controls);
    var floor = Math.min(240, W);
    function squareOf(raw) { return Math.max(floor, Math.floor(raw)); }
    var shown = m.panelShown === null || m.panelShown === undefined ? null : !!m.panelShown;
    var out = { layout: 'below', dock: 'over', bar: 0, rail: 0, columns: 0, thickness: B, zoom: zoomPlace(m.coarse) };
    var spare = m.dock === 'top' || m.dock === 'side' ? BAR_RETURN : 0;
    function corners(side) { return side - spare >= BAR_OVER && cornersHold(side - spare, model); }
    // An upright frame is never a drawer: an upright window is Below whatever room is left under the frame's top.
    if (H >= 0.85 * W || m.upright) {
      out.size = squareOf(W);
      if (!corners(out.size)) { out.dock = 'top'; out.bar = B; }
      out.panelShown = shown === null ? true : shown;
      out.panelHeight = Math.max(H - out.size - out.bar - FRAME_GAP, 20 * rem, Math.floor(m.panelRoom || 0));
      out.height = out.bar + out.size + (out.panelShown ? FRAME_GAP + out.panelHeight : 0);
      return out;
    }
    // Beside or Drawer: first with the bar over the corners; where that square is under 640 px or the corners do not hold
    // the bar clear, with a rail B wide, which takes its width from the square and the panel. A rail too short for the
    // controls and every count in one column has two, the controls' and the readout's, 2 B wide, where the width spares
    // the second column without a smaller square or another layout.
    function fit(room) {
      var beside = room - panel >= 0.85 * Math.min(H, 480), show = shown === null ? beside : shown;
      return { beside: beside, shown: show, size: squareOf(Math.min(H, beside && show ? room - panel : room)) };
    }
    var first = fit(W), pick = first;
    if (corners(first.size)) {
      out.dock = 'over';
    } else {
      out.dock = 'side'; out.rail = B; out.columns = 1;
      pick = fit(W - B);
      if (!railHolds(pick.size, model)) {
        var two = fit(W - 2 * B);
        if (two.size >= pick.size && two.beside === pick.beside) { pick = two; out.rail = 2 * B; out.columns = 2; }
      }
    }
    out.layout = pick.beside ? 'beside' : 'drawer';
    out.size = pick.size;
    out.panelShown = shown === null ? pick.beside : shown;
    out.height = Math.max(H, out.size);
    out.panelHeight = out.size;
    return out;
  }

  // drawerSpan is where a Drawer's panel stands in the square, as its top and its height: the drawer starts B + 8 px
  // below the square's top when the bar is over the corners and 8 px below it when the bar is a rail, and ends 8 px
  // above the square's bottom. The open options cover it rather than move it (optionsSpan).
  function drawerSpan(size, dock, thickness) {
    var top = dock === 'over' ? thickness + 8 : 8;
    return { top: top, height: Math.max(0, size - top - 8) };
  }

  // optionsSpan is where the open options stand over the square, as their top and their height: they fill it, from 8 px
  // below its top (B + 8 px when the bar is over the corners, clear of the controls) to 8 px above its bottom, so that
  // they scroll only when their content is taller than that.
  function optionsSpan(size, dock, thickness) {
    var top = dock === 'over' ? thickness + 8 : 8;
    return { top: top, height: Math.max(0, size - top - 8) };
  }

  // --- the blip ---
  //
  // A blip says three things (console-api.md, "A blip"): who the session is by its shape (a worker's dot, a project
  // role's hexagon, a coordinator's station), how it is doing by its colour, fill and motion, and whose it is by the
  // ring in its project's colour, which fills clockwise with its context. The same function draws the scope's blips,
  // the legend's and the card's, so they never disagree.

  // blipKind is the shape of a blip: 'station' for a coordinator, 'hex' for a project role, 'satellite' for a nested
  // session drawn beside its parent, 'square' for a Work page's owner item, 'group' for the marker of the blips that
  // found no free place (its count is b.group), and 'dot' for the rest.
  function blipKind(b) {
    var role = b.roleInfo;
    if (b.group) return 'group';
    if (b.satellite) return 'satellite';
    if (role && role.coordinator) return 'station';
    if (role && role.role && role.role !== 'worker') return 'hex';
    return b.shape === 'square' ? 'square' : 'dot';
  }

  // blipSize is the radius of a blip's body in CSS pixels; many is a crowded scope (more than 300 blips).
  function blipSize(b, many) {
    var kind = blipKind(b);
    if (kind === 'station') return many ? 5.5 : 7.5;
    if (kind === 'group') return many ? 7 : 9;
    if (kind === 'satellite') return 2.4;
    if (kind === 'hex') return many ? 3.6 : 5.2;
    return b.size || (many ? 3 : 4.5);
  }

  function ringRadius(kind, s) { return s + (kind === 'hex' ? 3.4 : 3); }
  function ringWidth(kind, many) { return kind === 'station' ? 2.25 : many ? 1.25 : 1.75; }
  function beaconRadius(s) { return s + 7.5; }

  // HOLLOW tones have no body yet or any more: a session that is starting, one the console cannot hear, one that is done.
  var HOLLOW = { info: true, bad: true, done: true };

  // blipReach is the radius of a blip's disc, what no other blip may overlap: its body and ring, or a station's beacon,
  // and its moons' circle when it has moons. The provider's dot, which sits on the ring, reaches less than the gap
  // between discs beyond it.
  function blipReach(b, many) {
    var own = ownReach(b, many);
    return moonCount(b) ? moonOrbit(own) + MOON_SIZE + 0.5 : own;
  }

  // ownReach is the radius of a blip's body and ring, or a station's beacon, without its moons.
  function ownReach(b, many) {
    var kind = blipKind(b), s = blipSize(b, many);
    if (kind === 'satellite' || kind === 'group') return s + 1;
    if (kind === 'station') return beaconRadius(s) + 0.75;
    if (b.ring || (b.marks && b.marks.length)) return ringRadius(kind, s) + ringWidth(kind, many) / 2;
    return (kind === 'square' ? s * 1.35 : kind === 'hex' ? s * 1.12 : s) + (HOLLOW[b.tone] ? 0.875 : 0);
  }

  // Moons ("A blip", Shape): with Subagents on, each active subagent of a session is a 1.2 px dot on a circle 2.6 px
  // outside the blip's disc, at most MAX_MOONS of them, turning once every MOON_TURN milliseconds. b.moons is how many the
  // scope draws; a satellite and a group draw none.
  var MOON_SIZE = 1.2, MOON_GAP = 2.6, MAX_MOONS = 8, MOON_TURN = 12000;
  function moonCount(b) {
    var kind = blipKind(b);
    return kind === 'satellite' || kind === 'group' ? 0 : Math.max(0, Math.min(MAX_MOONS, b.moons | 0));
  }
  function moonOrbit(own) { return own + MOON_GAP; }

  // moonPoints are where a blip's moons are drawn now, relative to its centre: spread evenly from an angle its ID
  // fixes, turning while the scope moves.
  function moonPoints(b, many, now, moving) {
    var n = moonCount(b), out = [];
    if (!n) return out;
    var orbit = moonOrbit(ownReach(b, many)), base = (hash32(b.id + ':moons') / 4294967296) * TAU + (moving ? (now / MOON_TURN) * TAU : 0);
    for (var k = 0; k < n; k++) {
      var a = base + k * TAU / n;
      out.push({ x: Math.cos(a) * orbit, y: Math.sin(a) * orbit });
    }
    return out;
  }

  // SATELLITE_REACH is the radius of a satellite's disc.
  var SATELLITE_REACH = 3.4;

  // orbitOf is the radius of the orbit of a parent's n satellites ("A blip", Shape): 4 px outside its marks, and wider
  // where the satellites need it, so that neighbouring satellites' discs keep GAP apart.
  function orbitOf(parent, n, many) {
    var orbit = blipReach(parent, many) + 4 + 2.4;
    return n > 1 ? Math.max(orbit, (2 * SATELLITE_REACH + GAP) / (2 * Math.sin(Math.PI / n))) : orbit;
  }

  // pings says whether a blip pings: one waiting for input or blocked, and a group with such a member or a lost one.
  function pings(b, kind) { return b.tone === 'warn' || (kind === 'group' && b.tone === 'bad'); }

  // compacts says whether a blip draws the compaction's mark: a working session that compacts its context ("A blip",
  // Compacting). A satellite and a group have no room for it.
  function compacts(b, kind) { return !!b.compacting && kind !== 'satellite' && kind !== 'group'; }
  // COMPACT_SPAN is how far outside its ring a compaction's rings start (a station's, the others'); COMPACT_TURN the
  // milliseconds one takes to close in; COMPACT_STILL the phases its two rings stand at without motion.
  var COMPACT_SPAN = { station: 10, other: 7 }, COMPACT_TURN = 1600, COMPACT_STILL = [0.3, 0.7];
  function compactRadius(kind, s, phase) { return ringRadius(kind, s) + 1.5 + (1 - phase) * (kind === 'station' ? COMPACT_SPAN.station : COMPACT_SPAN.other); }

  function bodyPath(g, kind, x, y, s) {
    g.beginPath();
    if (kind === 'hex') {
      for (var i = 0; i < 6; i++) {
        var a = -Math.PI / 2 + i * Math.PI / 3, r = s * 1.12;
        if (i) g.lineTo(x + Math.cos(a) * r, y + Math.sin(a) * r); else g.moveTo(x + Math.cos(a) * r, y + Math.sin(a) * r);
      }
      g.closePath();
    } else if (kind === 'square') {
      var q = s * 0.95, k = Math.min(2, q / 2.5);
      if (g.roundRect) g.roundRect(x - q, y - q, 2 * q, 2 * q, k); else g.rect(x - q, y - q, 2 * q, 2 * q);
    } else {
      g.arc(x, y, s, 0, TAU);
    }
  }

  // drawBlip draws one blip at (x, y). env: {col (the tones' colours), now, moving (animation is on), many (a crowded
  // scope), alpha (its opacity now), lit (selected or hovered), marked (chosen, or a recipient of the open composer)}.
  // It answers the radius its marks reach, for the labels. It sets each style it uses and leaves the opacity and colours
  // as it last set them, without a save and restore per blip.
  function drawBlip(g, b, x, y, env) {
    var col = env.col, kind = blipKind(b), s = blipSize(b, env.many), c = col[b.tone] || col.idle;
    var alpha = env.alpha, lit = alpha, now = env.now || 0;
    var seed = (hash32(b.id) % 1000) / 1000;
    var ringColor = b.ring || '';
    var station = kind === 'station';
    var reach = s;
    // A coordinator's territory: a soft light of its project's colour, so that a project gathers round its anchor.
    if (station && !env.many && ringColor && g.createRadialGradient) {
      var light = g.createRadialGradient(x, y, s, x, y, s * 5);
      light.addColorStop(0, ringColor); light.addColorStop(1, 'rgba(0,0,0,0)');
      g.globalAlpha = alpha * 0.16; g.fillStyle = light;
      g.beginPath(); g.arc(x, y, s * 5, 0, TAU); g.fill();
    }
    // Waiting for input or blocked: two rings that ping outwards every 1.8 s, the strongest motion on the scope; two
    // still rings with reduced motion. A group pings too while a member is waiting or lost, in that member's colour.
    if (pings(b, kind)) {
      for (var p = 0; p < 2; p++) {
        var phase = env.moving ? ((now / 1800 + seed + p / 2) % 1) : 0.45 + p * 0.3;
        g.strokeStyle = c; g.lineWidth = 1.5; g.globalAlpha = alpha * (1 - phase) * 0.75;
        g.beginPath(); g.arc(x, y, s + 3 + phase * (station ? 16 : 11), 0, TAU); g.stroke();
      }
    }
    // Compacting: two dashed rings of its colour that close in on the ring every 1.6 s, squeezing its context, the
    // reverse of a ping; two still rings with reduced motion.
    if (compacts(b, kind)) {
      g.lineWidth = 1.25; g.setLineDash([2, 2]); g.strokeStyle = c;
      for (var cp = 0; cp < 2; cp++) {
        var squeeze = env.moving ? ((now / COMPACT_TURN + seed + cp / 2) % 1) : COMPACT_STILL[cp];
        g.globalAlpha = alpha * (0.25 + 0.65 * squeeze);
        g.beginPath(); g.arc(x, y, compactRadius(kind, s, squeeze), 0, TAU); g.stroke();
      }
      g.setLineDash([]);
    }
    g.globalAlpha = lit;
    // The body: solid while the session is alive and heard, hollow while it starts, once it is done, or when it is lost.
    // A group's body is Night, ringed in its most urgent member's colour, with its count inside.
    bodyPath(g, station || kind === 'satellite' || kind === 'group' ? 'dot' : kind, x, y, s);
    if (kind === 'group') {
      g.fillStyle = '#0b1424'; g.fill();
      g.strokeStyle = c; g.lineWidth = 1.75; g.stroke();
      var count = '+' + b.group, fontSize = Math.min(s * 1.05, (2 * s - 3) / (0.62 * count.length));
      g.font = '700 ' + fontSize.toFixed(2) + 'px "JetBrains Mono Variable", ui-monospace, monospace';
      g.textAlign = 'center'; g.textBaseline = 'middle'; g.fillStyle = '#e8edf7';
      g.fillText(count, x, y + 0.5);
    } else if (HOLLOW[b.tone]) {
      g.fillStyle = '#0b1424'; g.fill();
      g.strokeStyle = c; g.lineWidth = kind === 'satellite' ? 1 : 1.75;
      if (b.tone === 'bad') g.setLineDash([2.5, 2]);
      g.stroke(); g.setLineDash([]);
      if (b.tone === 'bad' && kind !== 'satellite') {
        var m = s * 0.45;
        g.beginPath(); g.moveTo(x - m, y - m); g.lineTo(x + m, y + m); g.moveTo(x + m, y - m); g.lineTo(x - m, y + m); g.stroke();
      }
    } else {
      g.fillStyle = c; g.fill();
      if (station) { g.fillStyle = 'rgba(7,11,20,.55)'; g.beginPath(); g.arc(x, y, s * 0.38, 0, TAU); g.fill(); }
    }
    // Starting: a short arc that turns round the hollow body, as a scope acquires a target.
    if (b.tone === 'info' && kind !== 'satellite' && kind !== 'group') {
      var turn = env.moving ? now / 600 : 0;
      g.strokeStyle = c; g.lineWidth = 1.5;
      g.beginPath(); g.arc(x, y, s + 3, turn, turn + 1.4); g.stroke();
    }
    // A satellite and a group have no ring, beacon or provider of their own; they keep the marks below.
    var own = kind !== 'satellite' && kind !== 'group';
    if (!own) reach = s + 1;
    // The project ring, which fills clockwise from the top with the context the session has used.
    var ring = ringRadius(kind, s);
    if (ringColor && own) {
      g.lineWidth = ringWidth(kind, env.many);
      if (b.context) {
        g.globalAlpha = alpha * 0.28; g.strokeStyle = ringColor;
        g.beginPath(); g.arc(x, y, ring, 0, TAU); g.stroke();
        g.globalAlpha = lit; g.strokeStyle = b.context.hot ? col.warn : ringColor;
        g.beginPath(); g.arc(x, y, ring, -Math.PI / 2, -Math.PI / 2 + TAU * b.context.fraction); g.stroke();
      } else {
        g.strokeStyle = ringColor; g.beginPath(); g.arc(x, y, ring, 0, TAU); g.stroke();
      }
      reach = ring + 1;
    }
    // A coordinator's beacon: four arcs round the station, which turn once every 25 s while it works.
    if (station) {
      var spin = env.moving && b.tone === 'ok' ? now / 4000 : 0, br = beaconRadius(s);
      g.strokeStyle = ringColor || c; g.lineWidth = 1.5; g.globalAlpha = lit * 0.85;
      for (var q = 0; q < 4; q++) {
        var a0 = spin + q * Math.PI / 2 + 0.28;
        g.beginPath(); g.arc(x, y, br, a0, a0 + Math.PI / 2 - 0.56); g.stroke();
      }
      reach = br + 1;
    }
    // The provider: a small mark of its brand's colour on the ring, at the top right: a dot for Claude Code, a square for
    // Codex, so that the two differ without their colours.
    (own && b.marks || []).slice(0, 3).forEach(function (mark, i) {
      var a = -Math.PI / 4 + i * 0.5, r = ring + (station ? 0 : 0.5), mx = x + Math.cos(a) * r, my = y + Math.sin(a) * r;
      g.globalAlpha = alpha; g.fillStyle = '#070b14';
      g.beginPath(); g.arc(mx, my, 3, 0, TAU); g.fill();
      g.fillStyle = mark;
      if (markIsSquare(mark)) g.fillRect(mx - 2, my - 2, 4, 4);
      else { g.beginPath(); g.arc(mx, my, 2, 0, TAU); g.fill(); }
    });
    // The moons: the session's active subagents, small dots of its colour round its disc.
    var moons = moonPoints(b, env.many, now, env.moving);
    if (moons.length) {
      g.globalAlpha = lit; g.fillStyle = c;
      moons.forEach(function (m) { g.beginPath(); g.arc(x + m.x, y + m.y, MOON_SIZE, 0, TAU); g.fill(); });
      reach = Math.max(reach, moonOrbit(ownReach(b, env.many)) + MOON_SIZE + 0.5);
    }
    if (b.paused) {
      // Paused: two bars at the blip's top left, clear of its label at the right.
      g.strokeStyle = col.warn; g.globalAlpha = Math.max(alpha, 0.2); g.lineWidth = 1.75;
      var px0 = x - reach * 0.8 - 5, py0 = y - reach * 0.8 - 4;
      g.beginPath(); g.moveTo(px0, py0 - 3); g.lineTo(px0, py0 + 3); g.moveTo(px0 + 3.5, py0 - 3); g.lineTo(px0 + 3.5, py0 + 3); g.stroke();
    }
    if (env.marked) {
      // A chosen blip: a dashed Beacon ring 4 px outside its own marks.
      g.globalAlpha = Math.max(0.75, alpha); g.strokeStyle = col.warn; g.lineWidth = 2; g.setLineDash([4, 3]);
      g.beginPath(); g.arc(x, y, reach + 4, 0, TAU); g.stroke(); g.setLineDash([]);
      reach += 5;
    }
    if (env.lit) {
      // Selected: a lock-on reticle, four brackets round the blip.
      var rr = reach + 5, arm = Math.max(4, rr * 0.45);
      g.globalAlpha = 1; g.strokeStyle = '#ffffff'; g.lineWidth = 1.5;
      [[-1, -1], [1, -1], [1, 1], [-1, 1]].forEach(function (k) {
        g.beginPath(); g.moveTo(x + k[0] * rr, y + k[1] * (rr - arm)); g.lineTo(x + k[0] * rr, y + k[1] * rr); g.lineTo(x + k[0] * (rr - arm), y + k[1] * rr); g.stroke();
      });
      reach = rr + 1;
    }
    return reach;
  }

  // SCREEN are the scope's colours, the brand's tokens: the scope is Night in both themes, and so is a glyph.
  var SCREEN = { ok: '#4de3c1', warn: '#ffb547', bad: '#ff6b6b', info: '#7aa2ff', idle: '#8d9bb8', done: '#4de3c1', ended: '#5b6b8c', faint: '#5b6b8c' };

  // extentOf is how far from its centre anything of a blip is drawn without the owner's marks: its disc, a waiting
  // blip's still pings, a starting blip's arc, the provider's dot and the pause bars. A station's light is a glow that
  // fades out, and is left out.
  function extentOf(b, many) {
    var kind = blipKind(b), s = blipSize(b, many), e = blipReach(b, many);
    if (pings(b, kind)) e = Math.max(e, s + 3 + 0.75 * (kind === 'station' ? 16 : 11) + 0.75);
    if (compacts(b, kind)) e = Math.max(e, compactRadius(kind, s, COMPACT_STILL[0]) + 0.75);
    if (b.tone === 'info' && kind !== 'satellite' && kind !== 'group') e = Math.max(e, s + 3.75);
    if (b.marks && b.marks.length && kind !== 'satellite' && kind !== 'group') e = Math.max(e, ringRadius(kind, s) + (kind === 'station' ? 0 : 0.5) + 3);
    if (b.paused) e = Math.max(e, Math.hypot(e * 0.8 + 6, e * 0.8 + 7.9));
    return e;
  }

  // glyphScale is the scale a glyph draws its blip at on a tile of a size: 1, or less where the blip's drawing would
  // reach past the tile (a station's beacon, a ping), so that it is drawn whole.
  // opts adds the owner's marks: the chosen ring (5 px) and the reticle round it (6 px and its stroke).
  function glyphScale(b, size, opts) {
    var e = extentOf(b, false);
    if (opts && opts.marked) e += 5;
    if (opts && opts.lit) e = (e + 5) * Math.SQRT2 + 1;
    return Math.min(1, (size / 2 - 1) / e);
  }

  // glyph draws one blip on a small Night tile, for the legend and the card: the scope's own drawing of it, scaled down
  // whole where it would not fit the tile. opts: {lit (the owner's reticle), marked (the chosen ring)}, for the legend.
  function glyph(b, size, opts) {
    var doc = root.document, c = doc.createElement('canvas'), dpr = Math.min(3, root.devicePixelRatio || 1);
    size = size || 32;
    c.width = c.height = Math.round(size * dpr);
    c.style.width = c.style.height = size + 'px';
    c.className = 'radar-glyph';
    c.setAttribute('aria-hidden', 'true');
    var g = c.getContext && c.getContext('2d');
    if (!g) return c;
    g.setTransform(dpr, 0, 0, dpr, 0, 0);
    g.fillStyle = '#070b14';
    g.beginPath(); if (g.roundRect) g.roundRect(0, 0, size, size, size / 4); else g.rect(0, 0, size, size); g.fill();
    opts = opts || {};
    var faint = b.tone === 'done' || b.tone === 'ended' || b.tone === 'faint', k = glyphScale(b, size, opts);
    g.translate(size / 2, size / 2); g.scale(k, k);
    drawBlip(g, b, 0, 0, { col: SCREEN, now: 0, moving: false, alpha: faint ? 0.6 : 1, lit: !!opts.lit, marked: !!opts.marked });
    return c;
  }

  // --- placement without overlap ---

  // GAP is the room between two blips' discs, in CSS pixels; BAND is how far a blip may move in or out to find room,
  // as a share of the radius (or one spacing, its disc's diameter and the gap, where that is more); BUCKET is the width of the rings the placed discs are kept in, to find the near ones.
  var GAP = 3, BAND = 0.08, BUCKET = 8;

  // spread places blips so that no two discs overlap (console-api.md, "A blip", No overlap and Groups). items: each {id, r
  // (its distance, 0 at the tower to 1 at the rim), a (its angle), lo and hi (the angles its sector allows, lo < hi),
  // sector (its sector's key), size (its disc's radius in pixels), tier (placed in rising order)}; geo: {R, T (the rim's
  // and the tower's radius in pixels), group (a group's disc radius)}. Each blip keeps its own place when it is free.
  // Otherwise it takes the nearest free angle at its own distance in its sector, then the nearest free angle on a row in
  // or out, rows a third of its spacing apart and at most BAND of the radius or one spacing away. Inside the inner ring
  // the rows fan out from the tower to the inner ring, in its sector only (a full fan groups its blips). Blips are placed by
  // tier, then by ID, so the answer is the same for the same items in any order. A blip with no free place within its
  // bounds joins its sector's group, which takes the free place nearest it in its sector, else anywhere on the scope;
  // where none is free, the blips placed last join the group (its sector's first) until it fits. It answers {places:
  // {id: {r, a}}, groups: [{id, sector, r, a, size, ids}]}, every blip in exactly one of them.
  function spread(items, geo) {
    var T = geo.T, span = Math.max(1, geo.R - T), places = Object.create(null);
    var band = BAND * span, inner = T + RING.inner * span, G = geo.group || 10;
    var order = items.slice().sort(function (p, q) { return (p.tier || 0) - (q.tier || 0) || (p.id < q.id ? -1 : p.id > q.id ? 1 : 0); });
    var biggest = G, buckets = [];
    for (var n = 0; n < order.length; n++) biggest = Math.max(biggest, order[n].size);
    // around collects the placed discs that could touch a disc of radius f at distance d.
    function around(d, f) {
      var reach = f + biggest + GAP, found = [];
      for (var i = Math.max(0, Math.floor((d - reach) / BUCKET)), end = Math.floor((d + reach) / BUCKET); i <= end; i++) {
        var list = buckets[i];
        if (!list) continue;
        for (var j = 0; j < list.length; j++) if (Math.abs(list[j].d - d) < f + list[j].size + GAP) found.push(list[j]);
      }
      return found;
    }
    // nearestFree is the free angle nearest a0 at distance d for a disc of radius f, between lo and lo + L, or NaN: the
    // angles the placed discs block there, as intervals, and the free stretches between them.
    function nearestFree(d, f, a0, lo, L) {
      var near = around(d, f), blocked = [], rel0 = ((a0 - lo) % TAU + TAU) % TAU, t0 = Math.max(0, Math.min(L, rel0)), whole = L >= TAU - 1e-9;
      // at is the angle of a relative one: the blip's own angle, exactly, where it keeps it.
      function at(t) { return t === rel0 ? a0 : lo + t; }
      for (var i = 0; i < near.length; i++) {
        var p = near[i], D = f + p.size + GAP, rel = ((p.a - lo) % TAU + TAU) % TAU;
        // A disc well outside the stretch of angles blocks none of it: no need for its exact angles.
        if (!whole && D < Math.min(d, p.d) && rel > L + 1.6 * D / Math.min(d, p.d) && rel < TAU - 1.6 * D / Math.min(d, p.d)) continue;
        var c = (d * d + p.d * p.d - D * D) / (2 * d * p.d);
        if (c >= 1) continue;
        var h = c <= -1 ? Math.PI : Math.acos(c);
        for (var k = -1; k <= 1; k++) {
          var s = rel + k * TAU - h, e = rel + k * TAU + h;
          if (e > 0 && s < L) blocked.push([s, e]);
        }
      }
      if (!blocked.length) return at(t0);
      blocked.sort(function (u, v) { return u[0] - v[0]; });
      var best = NaN, bestGap = Infinity, cursor = 0;
      function consider(s, e) {
        if (e < s) return;
        var t = Math.max(s, Math.min(e, t0)), g = Math.abs(t - t0);
        if (g < bestGap) { bestGap = g; best = t; }
      }
      for (var b = 0; b < blocked.length && cursor <= L; b++) {
        if (blocked[b][0] > cursor) consider(cursor, Math.min(L, blocked[b][0]));
        cursor = Math.max(cursor, blocked[b][1]);
      }
      if (cursor <= L) consider(cursor, L);
      return best === best ? at(best) : NaN;
    }
    // rows tries rows from d0 outwards and inwards, a step apart, between lowest and highest, and answers the first
    // place it finds, {d, a}, or null.
    // The fans at the centre fill up: once no place is left in one for a disc of a size, none is for a larger disc.
    var full = Object.create(null);
    function fan(f, d0, a0, lo, L) {
      var key = lo + ':' + L;
      if (f >= full[key]) return null;
      var place = rows(f, d0, a0, lo, L, T, inner);
      if (!place) full[key] = Math.min(f, full[key] || Infinity);
      return place;
    }
    function rows(f, d0, a0, lo, L, lowest, highest) {
      var step = Math.max(4, (2 * f + GAP) / 3);
      for (var j = 0; ; j++) {
        var off = Math.ceil(j / 2) * step, row = d0 + (j % 2 ? off : -off);
        if (d0 + off > highest && d0 - off < lowest) return null;
        if (row < lowest || row > highest) continue;
        var a = nearestFree(row, f, a0, lo, L);
        if (a === a) return { d: row, a: a };
      }
    }
    function put(place, f) {
      place.x = place.d * Math.cos(place.a); place.y = place.d * Math.sin(place.a); place.size = f;
      var key = Math.floor(place.d / BUCKET);
      (buckets[key] = buckets[key] || []).push(place);
    }
    function take(place) {
      var list = buckets[Math.floor(place.d / BUCKET)];
      list.splice(list.indexOf(place), 1);
    }
    // taken are the blips' places in the order they were taken, for a group that has to make room.
    var taken = [], bySector = Object.create(null), groups = [];
    // last is the place taken last by a blip of the sector, else by any blip, which leaves it.
    function last(sector) {
      for (var pass = 0; pass < 2; pass++) {
        for (var i = taken.length - 1; i >= 0; i--) {
          if (pass || taken[i].sector === sector) return taken.splice(i, 1)[0];
        }
      }
      return null;
    }
    // groupFor places the group of a sector, for its first blip that found no free place.
    function groupFor(it, sector) {
      var d0 = T + Math.max(0, Math.min(1, it.r)) * span, top = Math.max(T, geo.R - G), group = { id: 'group:' + sector, sector: sector, size: G, ids: [] };
      for (;;) {
        var place = rows(G, d0, it.a, it.lo, it.hi - it.lo, T, top) || rows(G, d0, it.a, -Math.PI, TAU, T, top);
        if (place) break;
        var leaving = last(sector);
        // A scope with no place even for a group once every blip has left: its blips join the first group, or the group
        // takes its first blip's place, with nothing left to overlap.
        if (!leaving) {
          if (groups.length) { groups[0].ids = groups[0].ids.concat(group.ids); return groups[0]; }
          place = { d: d0, a: it.a };
          break;
        }
        take(leaving.place); delete places[leaving.id]; group.ids.push(leaving.id);
        full = Object.create(null);
      }
      put(place, G);
      group.r = (place.d - T) / span; group.a = place.a;
      groups.push(group);
      return group;
    }
    order.forEach(function (it) {
      var f = it.size, d0 = T + Math.max(0, Math.min(1, it.r)) * span, centre = d0 < inner;
      var sector = it.sector !== undefined ? String(it.sector) : it.lo + ':' + it.hi;
      var place = centre
        ? fan(f, d0, it.a, it.lo, it.hi - it.lo)
        : rows(f, d0, it.a, it.lo, it.hi - it.lo, Math.max(T, d0 - Math.max(band, 2 * f + GAP)), Math.min(geo.R, d0 + Math.max(band, 2 * f + GAP)));
      if (!place) {
        var group = bySector[sector] || (bySector[sector] = groupFor(it, sector));
        group.ids.push(it.id);
        return;
      }
      put(place, f);
      taken.push({ id: it.id, sector: sector, place: place });
      places[it.id] = { r: (place.d - T) / span, a: place.a };
    });
    return { places: places, groups: groups };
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
  // toneRank is a tone's place in LABEL_ORDER, the most urgent first: lost, waiting, working, starting, idle, done, ended.
  function toneRank(tone) { return Object.prototype.hasOwnProperty.call(LABEL_ORDER, tone) ? LABEL_ORDER[tone] : 9; }
  // URGENT are the tones a group pings for and counts in its name: lost, then waiting.
  var URGENT = ['bad', 'warn'];

  // rankLabels orders the blips that may be named ("A blip", Labels): the coordinators (stations, a Set of IDs), the
  // selected blip (lit), those in trouble, those waiting, then the others by state and the most recently active first.
  function rankLabels(list, lit, stations) {
    return list.slice().sort(function (a, b) {
      var as = stations.has(a.id), bs = stations.has(b.id);
      if (as !== bs) return as ? -1 : 1;
      if (a.id === lit) return -1;
      if (b.id === lit) return 1;
      return toneRank(a.tone) - toneRank(b.tone) || (a.rank || 0) - (b.rank || 0);
    });
  }

  function cssVar(name, fallback) {
    var v = root.getComputedStyle ? root.getComputedStyle(root.document.documentElement).getPropertyValue(name).trim() : '';
    return v || fallback;
  }

  // providerMark is the colour of a provider's dot: the --claude or --codex token of usage.css (read once it is found,
  // the same in both schemes), or its value there where the page has no stylesheet (a node test). A mark is a colour,
  // and the Codex colour is also drawn as a square, so that the provider shows without its colour (console-api.md,
  // "Providers in the UI").
  var PROVIDER_FALLBACK = { claude: '#d97757', codex: '#a463f2' }, providerSeen = {};
  function providerMark(provider) {
    var name = provider === 'codex' ? 'codex' : 'claude';
    if (providerSeen[name]) return providerSeen[name];
    var v = root.getComputedStyle ? cssVar('--' + name, '').toLowerCase() : '';
    if (v) providerSeen[name] = v;
    return v || PROVIDER_FALLBACK[name];
  }
  function markIsSquare(color) { return String(color).toLowerCase() === providerMark('codex'); }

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

  // glyphWidths answers the width of each character of text in the canvas's font, measured once per font and character:
  // cache is {font: {character: width}}, which the caller clears when the fonts load or the scope's size changes.
  function glyphWidths(ctx, text, cache) {
    var widths = cache[ctx.font] || (cache[ctx.font] = Object.create(null));
    return Array.from(text).map(function (ch) {
      var w = widths[ch];
      if (w === undefined) w = widths[ch] = ctx.measureText(ch).width;
      return w;
    });
  }

  // arcGlyphs lays a run of glyphs along the circle of radius at round (cx, cy), centred on the bearing mid: widths are
  // the glyphs' widths and gap the spacing between two of them, both in pixels along the circle. Each glyph's middle
  // sits on the circle and turns to its tangent. On the upper half the run goes clockwise; on the lower half
  // (sin(mid) > 0.01) it goes anticlockwise with the glyphs' tops towards the centre, so that a name reads left to right
  // and is never upside down. It answers {glyphs: [{a (its bearing), x, y, turn}], length (along the circle), lower}.
  function arcGlyphs(widths, gap, mid, at, cx, cy) {
    var length = widths.reduce(function (s, w) { return s + w; }, 0) + gap * Math.max(0, widths.length - 1);
    var lower = Math.sin(mid) > 0.01, dir = lower ? -1 : 1, along = -length / 2;
    var glyphs = widths.map(function (w) {
      var a = mid + dir * (along + w / 2) / at;
      along += w + gap;
      return { a: a, x: cx + Math.cos(a) * at, y: cy + Math.sin(a) * at, turn: a + (lower ? -1 : 1) * Math.PI / 2 };
    });
    return { glyphs: glyphs, length: length, lower: lower };
  }

  // glyphBox is the upright rectangle that holds a glyph w wide and h high, centred on (x, y) and turned by turn.
  function glyphBox(x, y, w, h, turn) {
    var c = Math.abs(Math.cos(turn)), s = Math.abs(Math.sin(turn));
    var bw = c * w + s * h, bh = s * w + c * h;
    return { x: x - bw / 2, y: y - bh / 2, w: bw, h: bh };
  }

  // scope builds a radar. opts: {label (the list's name), empty (the text when there is no blip), onOpen(blip), groupWords
  // (the words a group's name counts its lost and waiting members with, {bad, warn}), states (the readout's states, each
  // [tone, word]; READOUT.sessions by default), communications (the Radio control and lines), coordinators (the control
  // Light a coordinator's project)}. Its
  // update(blips, sectorList, caption, environment) draws the blips: environment is {head ({title, sub}: the panel's head),
  // handsOff, sectorLabel}; each blip is {id, sector (a key), r (a radius, or a function of now),
  // drift, tone, roleInfo (its role, which sets its shape), shape ('square' for a Work page's owner item), satellite and
  // parent (a nested session drawn beside its parent's blip, or its parent's ID), project (the key a coordinator's light
  // takes in), team (the IDs it serves), ring (a colour or ''), marks (the
  // providers' colours), size, label, sub, anchor (the project a coordinator's plate names on a small scope), text (what
  // a screen reader hears), card() (the node the card shows), attention (a reason, or ''), attentionRank (0 first), attentionTone
  // (the reason badge's tone), href}. setOwnerItems(rows) gives Needs attention the owner's rows, which it lists before the
  // blips': each {key, badge, text, sub, href (a link), blip (the ID of the blip the row stands for, which Needs attention then
  // lists once; the row selects it while it is shown), answer ({id, question}: the Answer control; opts.onAnswer(id) runs it)}.
  // position(id) answers
  // where a blip is drawn, {x, y, reach} in CSS pixels of the canvas, or null.
  // toolbar: {storageKey, legend}; setControls(nodes, activeFilterCount) moves the page's controls into the scope overlay.
  // hideControls() restores them when switching views; stop() removes listeners and restores controls.
  // command (the Sessions radar's): {conversation(blip, {onNavigate}) answering {node, start(), stop()}, onToggle(id) (a session
  // is chosen or let go), onMessage() (the Message sessions control and M), isChoosing() (plain clicks choose)}. The page
  // then calls setMarks(chosen, preview, checkable) and setComposer({form, recipients}) as the composer opens and closes.
  // Subagents is on by default (G43); a stored Subagents counts only when the owner pressed it (subagentsChosen), since
  // every display control is stored whenever one changes and an older page stored it off, its default then.
  function displayPrefs(saved, reduced) {
    var defaults = { normal: false, full: false, sweep: !reduced, titles: true, details: true, sectors: true, legendClosed: false, panel: false, itemsClosed: false, radio: true, team: true, subagents: true, subagentsChosen: false };
    Object.keys(defaults).forEach(function (k) { if (saved && typeof saved[k] === 'boolean') defaults[k] = saved[k]; });
    if (!defaults.subagentsChosen) defaults.subagents = true;
    return defaults;
  }

  // hoverSkips says that a pointerover on an Items row selects nothing: the pointer is not a mouse (touch and pen select
  // on the tap alone; a touch's pointerover comes right before its click, and selecting then moves the row under it),
  // a blip is pinned, the pointer only moved within the row, or the panel has one column (narrow): there the card sits
  // above Items, and showing it would move the row from under the pointer before its click.
  function hoverSkips(e, row, pinned, narrow) {
    return e.type === 'pointerover' && (e.pointerType !== 'mouse' || !!pinned || !!narrow || row.contains(e.relatedTarget));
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

  // countWords is a count with its noun: "1 session", "3 sessions".
  function countWords(n, one, many) { return n + ' ' + (n === 1 ? one : many); }

  // panelHead is what the panel's head says: {title, sub}. p: {count, noun: [one, many], sectors, sectorNoun: [one, many],
  // total (the loaded sessions or items, or undefined), extras (the page's parts, '' for one that does not apply)}.
  function panelHead(p) {
    var title = countWords(p.count, p.noun[0], p.noun[1]) + ' · ' + countWords(p.sectors, p.sectorNoun[0], p.sectorNoun[1]);
    var parts = (p.extras || []).filter(Boolean);
    if (typeof p.total === 'number' && p.count < p.total) parts.push(p.count + ' of ' + p.total + ' shown');
    return { title: title, sub: parts.join(' · ') };
  }

  // sessionAttention says why a session needs the owner: {reason, rank (0 first), tone}, or null. An ended session needs
  // nothing; of the reasons that hold, the first of the list wins.
  function sessionAttention(s) {
    if (s.state === 'ended') return null;
    if (s.unreachable) return { reason: 'Unreachable', rank: 2, tone: 'bad' };
    if (s.stalled) return { reason: 'Stalled', rank: 3, tone: 'bad' };
    if (s.state === 'failed') return { reason: 'Failed', rank: 4, tone: 'bad' };
    if (s.state === 'waiting_for_input') return { reason: 'Waiting for input', rank: 0, tone: 'warn' };
    if (s.work_state === 'blocked') return { reason: 'Blocked', rank: 1, tone: 'warn' };
    return null;
  }

  // inboxRows are the owner's rows of Needs attention and the Sessions page's banners: the messages that wait for an
  // answer, then the launches that wait for approval, then the requests that wait on the owner (which have no inbox
  // message unless the approvals_in_inbox setting is on), each only when there are some.
  function inboxRows(awaiting, approvals, requests) {
    var rows = [];
    if (awaiting > 0) rows.push({ key: 'inbox', badge: 'Inbox', href: '#/inbox', text: awaiting + (awaiting === 1 ? ' message waits' : ' messages wait') + ' for your answer' });
    if (approvals > 0) rows.push({ key: 'approvals', badge: 'Approvals', href: '#/approvals', text: approvals + (approvals === 1 ? ' launch waits' : ' launches wait') + ' for your approval' });
    if (requests > 0) rows.push({ key: 'requests', badge: 'Approvals', href: '#/approvals', text: requests + (requests === 1 ? ' request waits' : ' requests wait') + ' for your answer' });
    return rows;
  }

  // guardRows are the owner's rows of Needs attention for the windows the budget guard flags (coordinators.md, "Budget
  // guard"): each window past hard, past soft or ahead of pace, linked to Usage. They follow inboxRows.
  function guardRows(alerts) {
    var names = { claude: 'Claude', codex: 'Codex' };
    return (alerts || []).map(function (a) {
      var win = String(a.window || '').replace(/_/g, ' ');
      var used = Math.round(a.used_pct) + '%';
      var why = a.level === 'hard' ? 'is past the hard threshold at ' + used
        : a.ahead ? 'is ahead of pace at ' + used + (a.even_pct === null || a.even_pct === undefined ? '' : ' (pace ' + Math.round(a.even_pct) + '%)')
          : 'is past the soft threshold at ' + used;
      return { key: 'guard:' + a.machine + ':' + a.provider + ':' + a.window, badge: 'Budget', href: '#/usage',
        text: (names[a.provider] || a.provider) + ' ' + win + ' window on ' + a.machine + ' ' + why };
    });
  }

  // attentionLabel is the name of the attention control: the number of rows of Needs attention.
  function attentionLabel(n) {
    if (!n) return 'Nothing needs your attention';
    return n + (n === 1 ? ' needs' : ' need') + ' your attention';
  }

  // attentionState is the attention control's look: none when no row waits (a dim 0), shown when a row of Needs
  // attention is on screen (the controls' own style), and waiting (amber) when rows wait off screen.
  function attentionState(n, onScreen) {
    if (!n) return 'none';
    return onScreen ? 'shown' : 'waiting';
  }

  // ATTENTION_CAP is the most rows Needs attention lists (the owner's first, then the blips').
  var ATTENTION_CAP = 20;

  // attentionList is what Needs attention lists of the blips: those with a reason, by rank and then in the order given
  // (the keyboard's), leaving out those in skip (an object of IDs the owner's rows already list), at most cap of them, and
  // how many more there are.
  function attentionList(order, cap, skip) {
    var rows = [];
    (order || []).forEach(function (b, i) {
      if (b.attention && !(skip && skip[b.id])) rows.push({ b: b, i: i, rank: typeof b.attentionRank === 'number' ? b.attentionRank : 9 });
    });
    rows.sort(function (p, q) { return p.rank - q.rank || p.i - q.i; });
    var max = Math.max(0, cap === undefined ? ATTENTION_CAP : cap);
    return { rows: rows.slice(0, max).map(function (r) { return r.b; }), more: Math.max(0, rows.length - max) };
  }

  // attentionGlyph is the blip a row or a card draws: its role's shape, never a satellite's or a group's, at its
  // uncrowded size.
  function attentionGlyph(b) {
    return { id: b.id, tone: b.tone, roleInfo: b.roleInfo, shape: b.shape, ring: b.ring, marks: b.marks, context: b.context, paused: b.paused };
  }

  // attentionSignature is what a Needs attention row shows: its text and what its glyph draws; placement and callbacks
  // are not.
  function attentionSignature(b) {
    return JSON.stringify([b.label, b.sub || '', b.attention, b.attentionTone || 'warn', blipKind(attentionGlyph(b)), b.tone, b.ring || '',
      (b.marks || []).slice(0, 3), b.context ? [b.context.fraction, !!b.context.hot] : null, !!b.paused]);
  }

  function scope(opts) {
    var U = root.LabUtil, placeChildren = root.LabPlace.placeChildren;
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
      'aria-roledescription': 'radar',
    }, canvas, options, sectorText, radioLog);
    var empty = h('p', { class: 'radar-empty hidden', text: opts.empty || 'Nothing to show.' });
    // Full screen: the frame takes the whole screen through the Fullscreen API, or, where a browser offers it only to
    // video (iOS Safari), covers the window. The button, F on the scope, and Escape (or the browser's own exit) leave it.
    var fullButton = h('button', { class: 'radar-full', type: 'button', 'data-focus-key': 'radar-full' });
    box.appendChild(empty);
    var actions = h('div', { class: 'radar-actions', role: 'group', 'aria-label': 'Radar controls' });
    // The bar holds the readout (one count per state) and the controls. The stage is the square with its bar, which lies
    // over the square's corners, or is a row above it or a rail beside it ("Layout and panel"). The scope comes first, then
    // the readout and the controls, which is the tab order.
    var hud = h('div', { class: 'radar-hud', role: 'group', 'aria-label': 'States on the radar' });
    // The more cue follows the readout where its counts do not all fit (a row or a rail): it says how many are out of
    // view, and pressing it scrolls the readout to them, then back to the first.
    var moreCount = h('span', { class: 'radar-hud-more-n' });
    var more = h('button', { type: 'button', class: 'radar-hud-more', 'data-focus-key': 'radar-hud-more', hidden: true, onclick: showMoreStates }, moreCount);
    var bar = h('div', { class: 'radar-bar' }, hud, more, actions);
    var stage = h('div', { class: 'radar-stage' }, box, bar);
    var frameEl = h('div', { class: 'radar-frame' }, stage);
    var toolbarConfig = opts.toolbar || {};
    var savedDisplay;
    try { savedDisplay = JSON.parse(root.localStorage.getItem(toolbarConfig.storageKey) || '{}'); } catch (e) { /* defaults */ }
    var display = displayPrefs(savedDisplay, reduce.matches);
    // The readout's states, as the page names them, and the spotlit state ('' for none).
    var TONES = opts.states || READOUT.sessions, spot = '';
    var controlsId = 'radar-controls-' + hash32(toolbarConfig.storageKey || opts.label || 'radar').toString(36);
    // The caption is the screen reader's description of the scope: the figure's last child, in full screen too, where the
    // frame leaves the figure.
    var caption = h('figcaption', { id: controlsId + '-caption', class: 'radar-caption sr-only' });
    box.setAttribute('aria-describedby', caption.id);
    var headTitle = h('h2', { class: 'radar-panel-title' });
    var headSub = h('p', { class: 'radar-panel-sub', hidden: true });
    // headAction holds a control the page puts in the panel's head (the Work page's archive line), environment.headAction.
    var headAction = h('div', { class: 'radar-panel-action', hidden: true });
    var head = h('header', { class: 'radar-panel-head' }, headTitle, headSub, headAction);
    var toolbarControls = h('div', { id: controlsId, class: 'radar-toolbar-controls', tabindex: '-1' });
    var optionsButton = h('button', { type: 'button', class: 'btn radar-toolbar-toggle', 'data-focus-key': 'radar-filters', 'aria-controls': controlsId, onclick: toggleToolbar });
    var toolbar = h('div', { class: 'radar-toolbar', role: 'group', 'aria-label': 'Radar options' }, toolbarControls);
    var node = h('figure', { class: 'radar' }, frameEl, caption);
    stage.appendChild(toolbar);
    var pageControls = [], controlPlaces = [];
    var displayControls = h('div', { class: 'radar-display-controls', role: 'group', 'aria-label': 'Radar display' });
    var legend = toolbarConfig.legend;
    var filterCount = 0;
    var legendDisclosure = h('details', { class: 'radar-reading' }, h('summary', { text: 'Reading the radar' }), legend);
    legendDisclosure.open = !display.legendClosed;
    // A toggle event also follows the build's own setting of open; only a change is the owner's.
    legendDisclosure.addEventListener('toggle', function () {
      if (display.legendClosed === !legendDisclosure.open) return;
      display.legendClosed = !legendDisclosure.open; persistDisplay();
    });
    var prompt = h('p', { class: 'radar-prompt', text: 'Pick a blip or an attention item to see its details.' });
    var attention = h('div', { class: 'radar-attention' });
    var itemsList = h('div', { class: 'radar-items-list' });
    var itemsDisclosure = h('details', { class: 'radar-items' }, h('summary', { text: 'Items' }), itemsList);
    itemsDisclosure.open = !display.itemsClosed;
    itemsDisclosure.addEventListener('toggle', function () {
      if (panel.classList.contains('radar-panel-wide')) { if (!itemsDisclosure.open) itemsDisclosure.open = true; return; }
      if (display.itemsClosed === !itemsDisclosure.open) return;
      display.itemsClosed = !itemsDisclosure.open; persistDisplay();
    });
    var command = opts.command || null;
    // The conversation of the pinned session sits under its card; the composer takes the panel below its head.
    var convSlot = h('div', { class: 'radar-conversation-slot' });
    var composerForm = h('div', { class: 'radar-composer' });
    var composerList = h('div', { class: 'radar-composer-list' });
    var overview = h('div', { class: 'radar-panel-overview' }, prompt, card, convSlot, composerForm,
      h('section', { 'aria-label': 'Needs attention', class: 'radar-needs' }, h('h2', { text: 'Needs attention' }), attention), legendDisclosure);
    var panelBody = h('div', { class: 'radar-panel-body' }, overview, itemsDisclosure, composerList);
    var panel = h('details', { id: controlsId + '-panel', class: 'radar-panel' }, h('summary', { text: 'Radar details' }), head, panelBody);
    var panelVisible = savedDisplay && typeof savedDisplay.panel === 'boolean' ? display.panel : false;
    var panelInitialized = !!(savedDisplay && typeof savedDisplay.panel === 'boolean');
    // panelChosen: the panel's state is the owner's (stored, or set by their press), not the layout's default, which
    // is never stored.
    var panelChosen = panelInitialized;
    display.panel = panelVisible;
    panel.open = panelVisible;
    // The attention count, the readout's first count, shows how many rows Needs attention lists while any does: the
    // waiting blip's glyph with its ping rings and the number, in the readout's own style while a row is on screen, and
    // in amber while the section is not on screen (the panel hidden, or its rows scrolled away or below the phone's tab
    // bar). At 0 it goes, as a state's count with no blip does; the bar's place reserves its room, so nothing moves. It
    // is built once and changes its text, class and labels in place, so a press on it across an update still clicks.
    // Details stays a plain toggle, and reaches Needs attention when nothing waits.
    var attentionTotal = 0;
    var attentionCount = h('span', { class: 'radar-hud-n radar-attention-count', 'aria-hidden': 'true', text: '0' });
    var attentionButton = h('button', { type: 'button', class: 'radar-hud-attention radar-attention-toggle radar-attention-none', 'data-focus-key': 'radar-attention', 'aria-controls': controlsId + '-panel', 'aria-label': attentionLabel(0), title: attentionLabel(0), hidden: true,
      onclick: showAttention }, h('span', { class: 'radar-hud-ping', 'aria-hidden': 'true' }), attentionCount);
    hud.appendChild(attentionButton);
    // attentionSeen holds the rows of Needs attention that are on screen: at least 90 % of the 44 px row in the viewport,
    // above the tab bar, and inside the panel's scroll box. Without IntersectionObserver the rows count as on screen
    // whenever the panel shows.
    var attentionSeen = new Set(), attentionWatched = new Set(), attentionIO = null, attentionMargin = -1;
    function attentionOnScreen() { return !attentionIO || attentionSeen.size > 0; }
    function watchAttention() {
      if (!root.IntersectionObserver) return;
      var bar = root.document.querySelector('.tabbar'), bottom = 0;
      if (bar && !isFull()) {
        var r = bar.getBoundingClientRect(), cs = root.getComputedStyle(bar);
        if (r.height > 0 && cs.display !== 'none' && cs.visibility !== 'hidden') bottom = Math.max(0, Math.ceil(root.innerHeight - r.top));
      }
      if (!attentionIO || bottom !== attentionMargin) {
        if (attentionIO) attentionIO.disconnect();
        attentionMargin = bottom; attentionSeen.clear(); attentionWatched.clear();
        attentionIO = new root.IntersectionObserver(function (entries) {
          entries.forEach(function (e) { if (e.isIntersecting && e.intersectionRatio >= 0.9) attentionSeen.add(e.target); else attentionSeen.delete(e.target); });
          syncDetails();
        }, { rootMargin: '0px 0px -' + bottom + 'px 0px', threshold: [0, 0.9, 1] });
      }
      var rows = new Set(Array.prototype.filter.call(attention.children, function (c) { return c.classList.contains('radar-attention-item'); }));
      attentionWatched.forEach(function (row) { if (!rows.has(row)) { attentionIO.unobserve(row); attentionWatched.delete(row); attentionSeen.delete(row); } });
      rows.forEach(function (row) { if (!attentionWatched.has(row)) { attentionIO.observe(row); attentionWatched.add(row); } });
    }
    function syncDetails() {
      var n = attentionTotal, state = attentionState(n, panelVisible && attentionOnScreen());
      setCount(attentionCount, n);
      if (attentionButton.hidden !== !n) {
        var had = root.document.activeElement === attentionButton;
        attentionButton.hidden = !n;
        // The attention count that goes with the focus hands it to the first count left, or to the bar's first control.
        if (had && !n) { var next = hud.querySelector('.radar-hud-item:not([hidden])') || actions.querySelector('button'); if (next) next.focus({ preventScroll: true }); }
        syncMore();
      }
      attentionButton.classList.toggle('radar-attention-none', state === 'none');
      attentionButton.classList.toggle('radar-attention-waiting', state === 'waiting');
      var label = attentionLabel(n);
      if (attentionButton.getAttribute('aria-label') !== label) { attentionButton.setAttribute('aria-label', label); attentionButton.title = label; }
    }
    // showAttention opens the panel if it is hidden, brings the first row of Needs attention (or, with none, the
    // section that says nothing waits) to the middle of its scroll boxes and the window, and moves the focus to the row.
    function showAttention() {
      if (!panelVisible) {
        forcedPanel = false;
        panelVisible = true; display.panel = true; panelChosen = true; persistDisplay();
        syncPanel(); resize(); redraw();
      }
      var first = attention.querySelector('.radar-attention-item');
      var target = first && first.matches('a, button') ? first : first && first.querySelector('button, a');
      (first || attention).scrollIntoView({ block: 'center', inline: 'nearest' });
      if (target) target.focus({ preventScroll: true });
    }
    var drawerButton = h('button', { type: 'button', class: 'radar-panel-toggle', 'data-focus-key': 'radar-details', 'aria-controls': controlsId + '-panel', 'aria-label': 'Details', title: 'Details', 'aria-expanded': String(panelVisible), onclick: function () {
      forcedPanel = false;
      panelVisible = !panelVisible; display.panel = panelVisible; panelChosen = true; persistDisplay();
      syncPanel(); resize(); redraw();
    } }, controlIcon('panel'));
    var forcedPanel = false;   // the composer opened a hidden panel, which closing it hides again
    // Message sessions: the broadcast composer, with the count of the chosen sessions as its badge.
    var messageButton = null, messageCount = null;
    if (command) {
      messageCount = h('span', { class: 'radar-filter-count radar-chosen-count hidden', 'aria-hidden': 'true' });
      messageButton = h('button', { type: 'button', class: 'radar-message-toggle', 'data-focus-key': 'radar-message', 'aria-controls': controlsId + '-panel', 'aria-label': 'Message sessions', title: 'Message sessions (M)', 'aria-expanded': 'false',
        onclick: function () { command.onMessage(); } }, controlIcon('inbox'), messageCount);
    }
    // setCount puts a number in a count's own text node, so the count keeps its nodes: the one that was pressed stays the
    // one that is released on.
    function setCount(node, n) {
      var text = String(n), first = node.firstChild;
      if (first && first.nodeType === 3) { if (first.data !== text) first.data = text; }
      else node.textContent = text;
    }
    function controlIcon(name) {
      return root.LabUI && root.LabUI.icon ? root.LabUI.icon(name) : h('span', { 'aria-hidden': 'true', text: name === 'panel' ? '☰' : name === 'inbox' ? '✉' : '▽' });
    }
    function syncPanel() {
      panel.open = panelVisible;
      panel.hidden = !panelVisible;
      frameEl.classList.toggle('radar-drawer-open', panelVisible);
      drawerButton.setAttribute('aria-expanded', String(panelVisible));
      syncDetails();
      syncConversation();
    }
    panel.addEventListener('toggle', function () {
      if (panel.open === panelVisible) return;
      forcedPanel = false;
      panelVisible = panel.open; display.panel = panelVisible; panelChosen = true; persistDisplay();
      syncPanel(); resize(); redraw();
    });
    frameEl.appendChild(panel);
    actions.appendChild(optionsButton); if (messageButton) actions.appendChild(messageButton); actions.appendChild(drawerButton); actions.appendChild(fullButton);
    var chosenLog = h('div', { class: 'sr-only radar-chosen-log', 'aria-live': 'polite' });
    frameEl.appendChild(chosenLog);
    // The list of a group ("A blip", Groups), beside its marker over the scope.
    var groupHead = h('p', { class: 'radar-group-head', 'aria-hidden': 'true' });
    var groupRows = h('ul', { class: 'radar-group-rows' });
    var groupList = h('div', { class: 'radar-group', role: 'group' }, groupHead, groupRows);
    groupList.hidden = true;
    frameEl.appendChild(groupList);
    syncPanel();
    function persistDisplay() {
      if (!toolbarConfig.storageKey) return;
      var stored = Object.assign({}, display);
      if (!panelChosen) delete stored.panel;
      try { root.localStorage.setItem(toolbarConfig.storageKey, JSON.stringify(stored)); } catch (e) { /* private mode */ }
    }
    // The Filters control keeps its icon and its badge, which only change their text and their attributes: a press on a
    // child that an update replaced would not click, and every draw of a page gives the count again.
    optionsButton.appendChild(controlIcon('filter'));
    var filterBadge = h('span', { class: 'radar-filter-count', 'aria-hidden': 'true', hidden: true });
    optionsButton.appendChild(filterBadge);
    function syncToolbar() {
      var expanded = display[isFull() ? 'full' : 'normal'];
      setCount(filterBadge, filterCount);
      filterBadge.hidden = !filterCount;
      optionsButton.setAttribute('aria-label', 'Filters' + (filterCount ? ', ' + filterCount + ' active' : ''));
      optionsButton.title = 'Filters (T)' + (filterCount ? ' · ' + filterCount : '');
      optionsButton.setAttribute('aria-expanded', String(expanded));
      toolbarControls.hidden = !expanded;
      root.requestAnimationFrame(function () { if (!stopped && frameEl.isConnected) onResize(); });
    }
    // toggleToolbar opens or closes the options. Opened, they take the focus (the sheet itself, so that a phone's keyboard
    // stays down) and remember what had it; closed while the focus is inside them, they give it back to that, or to
    // Filters when it is gone.
    var toolbarOpener = null;
    function toggleToolbar() {
      var mode = isFull() ? 'full' : 'normal', held = root.document.activeElement, inside = toolbarControls.contains(held);
      display[mode] = !display[mode]; persistDisplay(); syncToolbar();
      if (display[mode]) {
        toolbarOpener = held && held !== root.document.body ? held : optionsButton;
        toolbarControls.focus({ preventScroll: true });
      } else if (inside) {
        (toolbarOpener && toolbarOpener.isConnected ? toolbarOpener : optionsButton).focus({ preventScroll: true });
        toolbarOpener = null;
      }
    }
    // Escape inside the open options closes them, unless a control of theirs (an open list) used it first.
    toolbarControls.addEventListener('keydown', function (e) {
      if (e.key !== 'Escape' || e.defaultPrevented || toolbarControls.hidden) return;
      e.preventDefault(); e.stopPropagation(); toggleToolbar();
    });
    var displayEntries = [['sweep', 'Sweep'], ['titles', 'Titles'], ['details', 'Details'], ['sectors', 'Sector names']];
    if (opts.communications) displayEntries.push(['radio', 'Radio']);
    if (opts.coordinators) displayEntries.push(['team', 'Light a coordinator\'s project']);
    if (opts.subagents) displayEntries.push(['subagents', 'Subagents']);
    displayEntries.forEach(function (entry) {
      var key = entry[0];
      var button = h('button', { type: 'button', class: 'chip', text: entry[1], 'data-display': key, 'aria-pressed': String(display[key]), onclick: function () {
        display[key] = !display[key];
        if (key === 'radio' && !display.radio) { transmissions = []; U.clear(radioLog); root.clearTimeout(radioTimer); }
        if (key === 'subagents') { display.subagentsChosen = true; setMoons(); if (W) arrange(Date.now()); showCard(); if (!running) resume(); }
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
        else control.remove();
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
      else node.insertBefore(frameEl, caption);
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
      watchAbove();
      lastDock = ''; immersed = false; held = null;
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
    function onDocKey(e) { if (e.key === 'Escape' && !e.defaultPrevented && isFull() && !root.document.fullscreenElement && !active && !spot) { e.preventDefault(); setFull(false); } }
    fullButton.addEventListener('click', toggleFull);
    root.document.addEventListener('fullscreenchange', onFullscreenChange);
    root.document.addEventListener('keydown', onDocKey);
    labelFull();

    // --- zoom and pan ("Zoom and pan") ---

    // The zoom controls, a row in the square's bottom-left corner (none for a coarse pointer, zoomPlace): zoom in, zoom out,
    // and fit while the view is zoomed.
    // A control at its end says so with aria-disabled rather than disabled, so that it keeps the focus and a press on it
    // does nothing; fit, pressed, hands the focus to zoom in as it goes.
    function zoomButton(cls, label, title, iconName, glyph, onclick) {
      var b = h('button', { type: 'button', class: cls, 'data-focus-key': cls, 'aria-label': label, title: title, onclick: onclick });
      b.appendChild(root.LabUI && root.LabUI.icon ? root.LabUI.icon(iconName) : h('span', { 'aria-hidden': 'true', text: glyph }));
      return b;
    }
    var zoomInButton = zoomButton('radar-zoom-in', 'Zoom in', 'Zoom in (+)', 'add', '+', function () { zoomBy(1); });
    var zoomOutButton = zoomButton('radar-zoom-out', 'Zoom out', 'Zoom out (\u2212)', 'minus', '\u2212', function () { zoomBy(-1); });
    var zoomFitButton = zoomButton('radar-zoom-fit', 'Fit the radar', 'Fit (0)', 'fit', '\u25CB', function () { var had = root.document.activeElement === zoomFitButton; setView({ z: 1, x: 0, y: 0 }); if (had) zoomInButton.focus({ preventScroll: true }); });
    var zoomGroup = h('div', { class: 'radar-zoom', role: 'group', 'aria-label': 'Zoom' }, zoomInButton, zoomOutButton, zoomFitButton);
    stage.appendChild(zoomGroup);
    // view is the transform of the drawing (clampView), viewSide the square's side it was set for. staticDirty asks the
    // next frame to draw the static picture again under the view, so that a drag draws it once a frame at most.
    var view = { z: 1, x: 0, y: 0 }, viewSide = 0, staticDirty = false;
    var zoomKey = toolbarConfig.storageKey ? toolbarConfig.storageKey + ':zoom' : '';
    function vx(x) { return C + view.x + (x - C) * view.z; }
    function vy(y) { return C + view.y + (y - C) * view.z; }
    function zoomed() { return view.z > 1 + 1e-6; }
    function syncZoom() {
      zoomInButton.setAttribute('aria-disabled', String(view.z >= ZOOM_MAX - 1e-6));
      zoomOutButton.setAttribute('aria-disabled', String(!zoomed()));
      if (zoomFitButton.hidden === zoomed()) { zoomFitButton.hidden = !zoomed(); placeZoom(); }
      box.classList.toggle('radar-zoomed', zoomed());
      box.dataset.zoom = String(Math.round(view.z * 1000) / 1000);
    }
    // The view is kept per page for the session, with the side of the square it was set for: a page shown again on a
    // square of that side takes it back, any other starts at 1x.
    function saveView() {
      if (!zoomKey || !W) return;
      try { root.sessionStorage.setItem(zoomKey, JSON.stringify({ z: view.z, x: view.x / W, y: view.y / W, side: W })); } catch (e) { /* private mode */ }
    }
    function savedView(side) {
      var saved = null;
      try { saved = zoomKey ? JSON.parse(root.sessionStorage.getItem(zoomKey) || 'null') : null; } catch (e) { /* none */ }
      return saved && saved.side === side ? clampView({ z: saved.z, x: saved.x * side, y: saved.y * side }, side) : { z: 1, x: 0, y: 0 };
    }
    // fitView is called with each new side of the square: the first takes the kept view, a later one (a layout that
    // changes the square: full screen, a rotation, a resize) starts again at 1x.
    function fitView(side) {
      if (side === viewSide) return;
      view = viewSide ? { z: 1, x: 0, y: 0 } : savedView(side);
      viewSide = side; listAt = '';
      syncZoom();
      if (view.z === 1) saveView();
    }
    // setView takes a view, clamped, and redraws; keep false leaves it unsaved (a drag or a pinch saves at its end).
    function setView(next, keep) {
      next = clampView(next, W || 1);
      if (next.z === view.z && next.x === view.x && next.y === view.y) return;
      view = next; staticDirty = true; listAt = '';
      syncZoom();
      if (keep !== false) saveView();
      // A zoom that gives the members of a group room draws them, one that takes it away gathers them again.
      if (W && placementZoom(placeZ, view.z) !== placeZ) arrange(Date.now());
      redraw();
    }
    // placeZoom puts the zoom controls, as many as show, in controlBounds with the bar's groups over the corners
    // (cornerBounds), each with a four-pixel margin, while they show in the square's corner (zoomAt, zoomPlace); for a
    // coarse pointer there are none.
    var cornerBounds = [], zoomCoarse = false, zoomAt = 'corner';
    function zoomBounds(side) {
      if (zoomAt !== 'corner') return [];
      var z = zoomRect(side, zoomCoarse, zoomFitButton.hidden ? 2 : 3);
      return [{ x: z.x - 4, y: z.y - 4, w: z.w + 8, h: z.h + 8 }];
    }
    function placeZoom() {
      if (!W) return;
      controlBounds = cornerBounds.concat(zoomBounds(W));
      staticDirty = true;
    }
    function zoomBy(dir) { if (W) setView(zoomAbout(view, W, zoomStep(view.z, dir), C, C)); }
    // reveal pans a zoomed view the least that brings a pinned blip (its group, for a member) 32 px inside the square.
    function reveal(id) {
      if (!zoomed() || !W) return;
      var st = groupOf[id] ? gstate[groupOf[id].id] : state[id];
      if (!st || st.x === undefined) return;
      var m = Math.min(32, W / 4), x = vx(st.x), y = vy(st.y);
      var dx = x < m ? m - x : x > W - m ? W - m - x : 0, dy = y < m ? m - y : y > W - m ? W - m - y : 0;
      if (dx || dy) setView({ z: view.z, x: view.x + dx, y: view.y + dy });
    }
    syncZoom();
    var ctx = canvas.getContext('2d');
    var bg = root.document.createElement('canvas');
    var W = 0, dpr = 1, R = 0, C = 0, T = 0;
    var secs = [], secByKey = {};
    var blips = [], byId = {}, order = [], drawOrder = [], stations = new Set();
    var labelMetrics = Object.create(null), glyphCache = Object.create(null), drawnNames = '';
    var state = {};
    // places are where each blip sits clear of the others ("A blip", No overlap): {r, a, raw (its own distance then), size
    // (its disc's radius there)}, for a satellite {parent, angle, orbit}, and for a member of a group {group}. groups are
    // the groups ("A blip", Groups): {id, sector, r, a, size, ids (its members, satellites with their parents), blip (what
    // draws it)}, and groupOf the group of each member; gstate is where each group is drawn, as state is for the blips.
    // placements counts the times the places were worked out.
    var places = Object.create(null), satellites = Object.create(null), arranged = {}, lightKey = null;
    var groups = [], groupById = Object.create(null), groupOf = Object.create(null), gstate = Object.create(null), placements = 0;
    // placeZ is the zoom the places were worked out for (placementZoom): they keep 3 px between discs on the screen.
    var placeZ = 1;
    var itemRows = Object.create(null), selectedRow = null;
    var active = '', hover = '', pinned = false, touchMode = false;
    var running = false, raf = 0, last = 0, stopped = false, visible = true, dataNow = Date.now(), shown = false;
    var col = {}, transmissions = [], seenRadio = new Map(), radioTimer = null, handsOff = false;
    // The command center: the chosen sessions and the recipients of the open composer as the page reports them, the
    // composer, the conversation of the pinned session, and whether a text field of the panel has the focus.
    var chosen = new Set(), previewed = new Set(), checkable = false, composing = false, suspended = false, typing = false, lastLayout = null;
    var conv = null, convFor = '', convHint = null, optionNodes = Object.create(null), optionTexts = Object.create(null);
    // The list of a group: the one hovered over, the one opened by a tap or click (it holds the focus), else the group of
    // the selected blip.
    var hoverGroup = '', openGroup = '', listedGroup = '', listedKey = '';

    function readColours() {
      Object.keys(TONE_VAR).forEach(function (k) { col[k] = cssVar(TONE_VAR[k], '#8d9bb8'); });
      col.label = cssVar('--ink-300', '#8d9bb8'); col.text = '#e8edf7';
      col.tower = cssVar('--beacon-400', '#ffb547'); col.sweep = cssVar('--radar-400', '#4de3c1');
    }

    // --- geometry ---

    // controlBounds are the rectangles the bar's groups take over the square's corners, each with a four-pixel margin, in
    // the scope's own coordinates: the sector names and the labels keep clear of them. They are the groups at their widest
    // (barModel), so that they do not change with the counts. A row and a rail lie outside the square and have none.
    var controlBounds = [], boundsKey = '', scopeAt = { x: 0, y: 0 }, pageTop = null, lastDock = '';
    function overlapsControls(rect) {
      return controlBounds.some(function (c) { return rect.x < c.x + c.w && c.x < rect.x + rect.w && rect.y < c.y + c.h && c.y < rect.y + rect.h; });
    }
    function controlsBottom() { return controlBounds.reduce(function (m, c) { return Math.max(m, c.y + c.h); }, 0); }
    function px(r) { return T + r * (R - T); }
    // fitToolbar bounds the open options by the visible viewport: the room from the options' top edge to the bottom of what
    // the owner sees (a phone's keyboard and browser bars excluded), never under 120 px, so that a short viewport scrolls
    // the options inside instead of running past the screen. The style adds the scope's own bound.
    function fitToolbar() {
      if (toolbarControls.hidden) return;
      var vv = root.visualViewport;
      var bottom = vv ? vv.offsetTop + vv.height : root.innerHeight;
      var room = Math.max(120, Math.floor(bottom - toolbarControls.getBoundingClientRect().top - 12));
      toolbarControls.style.setProperty('--radar-toolbar-room', room + 'px');
    }
    // reachOf is how far an element fixed at the window's bottom reaches up into it (the tab bar of a phone, the page's
    // floating Launch): the window's inner height less the element's top, or 0 when it does not show.
    function reachOf(el) {
      if (!el) return 0;
      var cs = root.getComputedStyle(el), r = el.getBoundingClientRect();
      if (cs.position !== 'fixed' || cs.display === 'none' || cs.visibility === 'hidden' || r.height <= 0 || r.top >= root.innerHeight) return 0;
      return Math.max(0, Math.ceil(root.innerHeight - r.top));
    }
    // floatingAction is the page's main action where it floats over the page (a phone's Launch), or null.
    function floatingAction() {
      var found = null;
      Array.prototype.forEach.call(root.document.querySelectorAll('.page-head .btn.primary'), function (b) { if (!found && reachOf(b) > 0) found = b; });
      return found;
    }
    // A frame of 500 px or less on its side is immersive (console-api.md, "Size and full screen"): the page's top bar
    // scrolls away with the page, the page scrolls once so that the frame's top is 4 px under the window's, and the frame
    // takes the window's height less 8 px, following the browser's bars as they show and hide. immersed says the page
    // has scrolled for the frame since it became immersive. The class radar-immersive is the one signal the style sheet
    // reads. While the owner types (a text field of the panel has the focus, or the page marks a phone's keyboard up) and
    // the width is the one of the last layout, the frame keeps the immersive state it had: a keyboard that shortens the
    // window neither makes the frame immersive nor ends it, and the panel's tail stays as it was. held is
    // {width, immersive, tail} of the last layout outside full screen, or null.
    var immersed = false, held = null;
    function isImmersive() { return !isFull() && root.innerWidth > root.innerHeight && root.innerHeight <= 500; }
    function holding() {
      var up = typing || (root.document.body.classList.contains('kb-open') && isTextField(root.document.activeElement));
      return up && !!held && held.width === root.innerWidth;
    }
    // fitLayout lays the frame out (layoutFrame): it measures the room, takes the layout and the place of the bar, and
    // hands the sizes to the style sheet as the frame's custom properties.
    function fitLayout() {
      if (!frameEl.isConnected) return;
      var rect = frameEl.getBoundingClientRect();
      var style = root.getComputedStyle(frameEl);
      var full = isFull();
      var left = full ? parseFloat(style.paddingLeft) || 0 : 0;
      var right = full ? parseFloat(style.paddingRight) || 0 : 0;
      var top = full ? parseFloat(style.paddingTop) || 0 : 0;
      var bottom = full ? parseFloat(style.paddingBottom) || 0 : 0;
      var width = Math.max(0, rect.width - left - right);
      if (width <= 0) return;
      // The room under the frame's top in the page, which scrolling does not change; immersive, the window's height less
      // 8 px and the tab bar.
      var hold = !full && holding();
      var atTop = rect.top + (root.scrollY || 0), immersive = full ? false : hold ? held.immersive : isImmersive();
      var tab = full ? 0 : reachOf(root.document.querySelector('.tabbar'));
      var measured = Math.max(0, root.innerHeight - (full ? top + bottom : immersive ? 8 + tab : Math.max(0, atTop) + 20));
      var height = layoutHeight(typing, lastLayout, width, measured);
      if (height === measured) lastLayout = { width: width, height: height };
      var coarse = !!(root.matchMedia && root.matchMedia('(pointer: coarse)').matches);
      var rem = parseFloat(root.getComputedStyle(root.document.documentElement).fontSize) || 16;
      var words = TONES.map(function (t) { return t[1]; });
      // A Below panel is as tall as the window holds it with the page scrolled to its end: under a sticky top bar and 8 px,
      // down to where the page's end leaves it (the room after the frame: the tab bar and the floating Launch), so that a
      // selected blip's card shows whole with its actions; while the owner types it keeps the room it had. Full screen keeps
      // its panel within the window as it was (no room).
      var topbar = root.document.querySelector('.topbar'), stuck = !full && topbar && root.getComputedStyle(topbar).position === 'sticky' ? topbar.offsetHeight : 0;
      var after = Math.max(0, root.document.documentElement.scrollHeight - (rect.bottom + (root.scrollY || 0)));
      var panelRoom = full ? 0 : hold ? held.panelRoom : Math.max(0, root.innerHeight - stuck - 8 - after);
      var fit = layoutFrame({ width: width, height: height, upright: root.innerHeight > root.innerWidth, coarse: coarse, rem: rem, words: words,
        controls: actions.children.length, panelShown: panelInitialized ? panelVisible : null, dock: lastDock, panelRoom: panelRoom });
      lastDock = fit.dock;
      frameEl.classList.toggle('radar-immersive', immersive);
      ['below', 'beside', 'drawer'].forEach(function (k) { frameEl.classList.toggle('radar-' + k, k === fit.layout); });
      ['over', 'top', 'side'].forEach(function (k) { frameEl.classList.toggle('radar-dock-' + k, k === fit.dock); });
      frameEl.classList.toggle('radar-rail-split', fit.columns === 2);
      frameEl.classList.toggle('radar-zoom-none', fit.zoom === 'none');
      orderBar(fit.dock);
      if (!panelInitialized) {
        panelInitialized = true;
        panelVisible = fit.panelShown;
        display.panel = panelVisible;
        syncPanel();
      }
      var side = fit.size;
      frameEl.style.setProperty('--radar-size', side + 'px');
      frameEl.style.setProperty('--radar-bar', fit.bar + 'px');
      frameEl.style.setProperty('--radar-rail', fit.rail + 'px');
      frameEl.style.setProperty('--radar-height', fit.height + 'px');
      frameEl.style.setProperty('--radar-panel-height', fit.panelHeight + 'px');
      // The panel's last rows scroll clear of a floating Launch: its body ends with the room the Launch takes above the
      // panel's bottom where the frame rests (20 px above the window's bottom, immersive 4 px above the tab bar), and 8 px.
      // A phone's keyboard hides the Launch and the tab bar; while the owner types the tail stays as it was.
      var fab = full ? 0 : reachOf(floatingAction());
      var tail = hold ? held.tail : fab ? Math.max(0, fab + 8 - (immersive ? 4 + tab : 20)) : 0;
      held = full ? null : { width: root.innerWidth, immersive: immersive, tail: tail, panelRoom: panelRoom };
      frameEl.style.setProperty('--radar-panel-tail', tail + 'px');
      frameEl.style.setProperty('--radar-head-height', (panelVisible ? Math.ceil(head.getBoundingClientRect().height) : 0) + 'px');
      var model = barModel(coarse, words, actions.children.length);
      frameEl.style.setProperty('--radar-readout', model.readout.w + 'px');
      fitToolbar();
      // A drawer starts beneath the bar; the open options fill the square over it.
      var square = box.getBoundingClientRect(), drawer = drawerSpan(side, fit.dock, fit.thickness);
      frameEl.style.setProperty('--radar-options-height', optionsSpan(side, fit.dock, fit.thickness).height + 'px');
      frameEl.style.setProperty('--radar-drawer-top', top + drawer.top + 'px');
      frameEl.style.setProperty('--radar-drawer-height', drawer.height + 'px');
      scopeAt = { x: square.left - rect.left, y: square.top - rect.top };
      cornerBounds = fit.dock !== 'over' ? [] : cornerRects(side, model).map(function (r) {
        return { x: r.x - 4, y: r.y - 4, w: r.w + 8, h: r.h + 8 };
      });
      // The zoom controls lie in the square's bottom-left corner, except for a coarse pointer, which pinches and drags.
      zoomCoarse = coarse; zoomAt = fit.zoom;
      controlBounds = cornerBounds.concat(zoomBounds(side));
      pageTop = atTop;
      watchAttention();
      // The page scrolls for an immersive frame once, after the layout has given it its height; leaving the immersive
      // size (or full screen) lets it scroll again the next time.
      if (!immersive) immersed = false;
      else if (!immersed) {
        immersed = true;
        root.requestAnimationFrame(function () { if (!stopped && frameEl.isConnected && frameEl.classList.contains('radar-immersive')) frameEl.scrollIntoView({ block: 'start', inline: 'nearest' }); });
      }
      syncMore();
    }
    // orderBar puts the bar's groups in the order they show, which is the tab order: the readout, then the controls, except
    // on a rail, which has the controls above the readout. Only the controls' group moves; it keeps the focus it had.
    function orderBar(dock) {
      var rail = dock === 'side';
      if (rail ? bar.firstChild === actions : bar.lastChild === actions) return;
      var held = root.document.activeElement, kept = held && actions.contains(held) ? held : null;
      if (rail) bar.insertBefore(actions, hud); else bar.appendChild(actions);
      if (kept && root.document.activeElement !== kept) kept.focus({ preventScroll: true });
    }
    function syncPanelLayout() {
      var rem = parseFloat(root.getComputedStyle(root.document.documentElement).fontSize) || 16;
      var wide = panel.getBoundingClientRect().width >= 48 * rem;
      if (panel.classList.contains('radar-panel-wide') === wide) return;
      panel.classList.toggle('radar-panel-wide', wide);
      itemsDisclosure.open = wide || !display.itemsClosed;
    }
    function resize() {
      fitLayout();
      syncPanelLayout();
      var rect = box.getBoundingClientRect();
      var w = Math.round(rect.width);
      // A short window can put the normal frame below the viewport during rotation.
      if (w < 64) return false;
      var bounds = JSON.stringify(controlBounds), sameSize = w === W && dpr === Math.min(2, root.devicePixelRatio || 1);
      if (sameSize && bounds === boundsKey) return false;
      boundsKey = bounds;
      if (!sameSize) {
        W = w; dpr = Math.min(2, root.devicePixelRatio || 1);
        labelMetrics = Object.create(null); glyphCache = Object.create(null);
        [canvas, bg].forEach(function (c) { c.width = Math.round(W * dpr); c.height = Math.round(W * dpr); });
        canvas.style.width = W + 'px'; canvas.style.height = W + 'px';
        // The circle is half the square less its margin for the sector names, wherever the bar is: no control bounds it.
        C = W / 2; R = Math.max(rimOf(W), 60);
        T = Math.max(10, R * 0.05);
        fitView(W);
      }
      drawStatic();
      if (!sameSize) arrange(Date.now());
      return true;
    }

    // drawStatic draws what does not move into bg: the screen, the sectors as alternating bands split by hairline spokes,
    // the three range rings (the inner ring and the outer ring dotted, the idle ring solid), the rim and its bearing
    // ticks, the runways (each machine's workers against its cap, an arc just outside the rim) and the sectors' names.
    function drawStatic() {
      var g = bg.getContext('2d');
      g.setTransform(dpr, 0, 0, dpr, 0, 0);
      g.clearRect(0, 0, W, W);
      // Under a zoom the picture is the same, drawn about the view's centre at view.z ("Zoom and pan"): the lines keep
      // their widths and the ticks their lengths, as the labels keep their size.
      staticDirty = false;
      var cx = vx(C), cy = vy(C), RR = R * view.z, TT = T * view.z;
      var grad = g.createRadialGradient(cx, cy, 0, cx, cy, RR);
      grad.addColorStop(0, '#0f1d31'); grad.addColorStop(0.7, '#0a1322'); grad.addColorStop(1, '#070b14');
      g.fillStyle = grad; g.beginPath(); g.arc(cx, cy, RR, 0, TAU); g.fill();
      if (secs.length > 1) {
        g.fillStyle = 'rgba(122,162,255,.035)';
        secs.forEach(function (s, i) {
          if (i % 2) return;
          g.beginPath(); g.moveTo(cx, cy); g.arc(cx, cy, RR, s.start, s.start + s.width); g.closePath(); g.fill();
        });
        g.strokeStyle = scopeInk(SCOPE_LINES.spoke); g.lineWidth = 1;
        secs.forEach(function (s) {
          g.beginPath(); g.moveTo(cx + Math.cos(s.start) * TT, cy + Math.sin(s.start) * TT);
          g.lineTo(cx + Math.cos(s.start) * RR, cy + Math.sin(s.start) * RR); g.stroke();
        });
      }
      g.lineWidth = 1;
      [RING.inner, RING.idle, RING.outer].forEach(function (r) {
        g.strokeStyle = scopeInk(r === RING.idle ? SCOPE_LINES.idle : SCOPE_LINES.dotted);
        g.setLineDash(r === RING.idle ? [] : [2, 4]);
        g.beginPath(); g.arc(cx, cy, px(r) * view.z, 0, TAU); g.stroke();
      });
      g.setLineDash([]);
      g.strokeStyle = scopeInk(SCOPE_LINES.rim); g.lineWidth = 1.25;
      g.beginPath(); g.arc(cx, cy, RR, 0, TAU); g.stroke();
      for (var d = 0; d < 360; d += 5) {
        var tick = SCOPE_LINES.ticks.find(function (t) { return d % t.every === 0; }), a = d * Math.PI / 180;
        g.strokeStyle = scopeInk(tick.alpha); g.lineWidth = tick.width;
        g.beginPath(); g.moveTo(cx + Math.cos(a) * RR, cy + Math.sin(a) * RR);
        g.lineTo(cx + Math.cos(a) * (RR - tick.length), cy + Math.sin(a) * (RR - tick.length)); g.stroke();
      }
      g.lineWidth = 1;
      g.lineCap = 'round'; g.lineWidth = 3;
      secs.forEach(function (sector) {
        if (!sector.runway) return;
        var runway = sector.runway, pad = Math.min(0.05, sector.width / 10);
        var start = sector.start + pad, end = sector.start + sector.width - pad, r = RR + RUNWAY_GAP;
        g.globalAlpha = 1; g.strokeStyle = scopeInk(SCOPE_LINES.track);
        g.beginPath(); g.arc(cx, cy, r, start, end); g.stroke();
        g.strokeStyle = runway.blocked ? col.bad : runway.over ? col.warn : col.ok; g.globalAlpha = 0.85;
        g.beginPath(); g.arc(cx, cy, r, start, runway.blocked ? end : start + (end - start) * runway.fill); g.stroke();
      });
      g.globalAlpha = 1; g.lineCap = 'butt'; g.lineWidth = 1;
      // Each sector's name curves along the ring outside the runway, centred on its middle, as a bearing is: each glyph
      // sits on the circle and turns to it, so that a long name follows the rim instead of leaving it in a straight line;
      // names in the lower half run anticlockwise along the inside of their arc to read left to right (arcGlyphs). A
      // name takes the longest of its forms that fits its sector's arc, keeps clear of the controls and stays inside the
      // square; the shortest form is cut with an ellipsis until it does, and a name with no clear place even then is
      // left out. A name is never pushed inwards onto the runway. The glyphs' widths are measured once per font.
      g.font = '600 ' + (W < 420 ? 9 : 10.5) + 'px "JetBrains Mono Variable", ui-monospace, monospace';
      var spaced = 'letterSpacing' in g, gap = W < 420 ? 0.5 : 1;
      if (spaced) g.letterSpacing = '0px';
      g.textBaseline = 'middle'; g.textAlign = 'center'; g.fillStyle = col.label;
      var textHeight = W < 420 ? 12 : 14, at = RR + (W < 420 ? 13 : 16), DOT = 10;
      // A name across the left or right edge lies exactly 1 px in on a square under 420 px; the 0.05 px allows the
      // rounding of its turned glyphs (up to 0.02 px measured), which would otherwise cut the name short for an edge it
      // already keeps, now that a name never steps aside from its sector's middle.
      function inside(box) { var e = 0.05; return box.x >= 1 - e && box.y >= 1 - e && box.x + box.w <= W - 1 + e && box.y + box.h <= W - 1 + e; }
      // runOf is a name's glyph widths, a colour's dot first, and its length along the circle.
      function runOf(s, name) {
        var widths = glyphWidths(g, name, glyphCache);
        if (s.color) widths.unshift(DOT);
        return { widths: widths, length: widths.reduce(function (t, w) { return t + w; }, 0) + gap * Math.max(0, widths.length - 1) };
      }
      // placeName finds where a name goes in its sector: centred on its middle bearing, with each glyph clear of the
      // controls and inside the square; null when it is not, and the name is cut until it is (owner, G50: a name is always
      // centred in its sector). Zoomed, a sector's middle can lie out of the square: its name looks along the part of its
      // arc in view, stepping to either side in fine steps.
      function placeName(s, name, run) {
        var tries = zoomed() ? 32 : 0, stride = s.width / 34;
        for (var attempt = 0; attempt <= tries; attempt++) {
          var mid = s.mid + (attempt % 2 ? 1 : -1) * Math.ceil(attempt / 2) * stride;
          var arc = arcGlyphs(run.widths, gap, mid, at, cx, cy);
          var clear = arc.glyphs.every(function (q, i) {
            var rect = glyphBox(q.x, q.y, run.widths[i], textHeight, q.turn);
            return inside(rect) && !overlapsControls(rect);
          });
          if (clear) return { name: name, arc: arc, widths: run.widths };
        }
        return null;
      }
      var drawn = [];
      (display.sectors ? secs : []).forEach(function (s) {
        var room = Math.min(s.width * at - 16, W * 0.6);
        var forms = (s.names && s.names.length ? s.names : [s.name || String(s.key)]).map(function (n) { return String(n).toUpperCase(); });
        var placed = null;
        for (var i = 0; i < forms.length && !placed; i++) {
          var run = runOf(s, forms[i]);
          if (run.length <= room) placed = placeName(s, forms[i], run);
        }
        for (var name = forms[forms.length - 1]; !placed && name.length > 3;) {
          name = name.slice(0, -2) + '…';
          var cut = runOf(s, name);
          if (cut.length <= room) placed = placeName(s, name, cut);
        }
        if (!placed) return;
        drawn.push(placed.name);
        var glyphs = Array.from(placed.name);
        placed.arc.glyphs.forEach(function (q, k) {
          g.save();
          g.translate(q.x, q.y); g.rotate(q.turn);
          if (s.color && k === 0) { g.fillStyle = s.color; g.beginPath(); g.arc(0, 0, 3, 0, TAU); g.fill(); }
          else { g.fillStyle = col.label; g.fillText(glyphs[s.color ? k - 1 : k], 0, 0); }
          g.restore();
        });
      });
      // The names as drawn, for those who cannot read the canvas glyph by glyph (the browser tests).
      var names = JSON.stringify(drawn);
      if (names !== drawnNames) { drawnNames = names; box.setAttribute('data-sector-names', names); }
    }

    // --- motion ---

    function target(b, now) {
      var r = typeof b.r === 'function' ? b.r(b.drift && !reduce.matches ? now : dataNow) : b.r;
      return Math.max(0, Math.min(1, r));
    }

    function baseAlpha(b) { return (b.paused ? 0.35 : 1) * (b.tone === 'ended' ? 0.45 : b.tone === 'faint' ? 0.55 : b.tone === 'done' ? 0.4 : 1); }

    // anchorOf is the shown blip a nested session orbits: its parent, or the parent's own anchor; null when none is shown.
    function anchorOf(b) {
      var p = b.satellite ? byId[b.parent] : null;
      for (var depth = 0; p && p.satellite && depth < 8; depth++) p = byId[p.parent];
      return p && !p.satellite && p !== b ? p : null;
    }
    // placeTier is the order in which blips take their places: coordinators, project roles, the other live blips, then
    // the done and ended ones at the centre.
    function placeTier(b) {
      var kind = blipKind(b);
      return kind === 'station' ? 0 : kind === 'hex' ? 1 : b.tone === 'done' || b.tone === 'ended' ? 3 : 2;
    }

    // sameInputs says whether the placement's inputs are those of the last arrangement.
    function sameInputs(ids, nums, orbits) {
      var last = arranged;
      if (last.R !== R || last.T !== T || last.z !== placeZ || last.orbits !== orbits || !last.ids || last.ids.length !== ids.length) return false;
      for (var i = 0; i < ids.length; i++) if (ids[i] !== last.ids[i]) return false;
      for (var j = 0; j < nums.length; j++) if (nums[j] !== last.nums[j]) return false;
      return true;
    }
    // arrange works out where each blip sits clear of the others ("A blip", No overlap), at now: when the blips, their
    // distances or the scope's size change, and when a drifting blip has drifted 2 px from the distance it was placed at
    // or would come too near another (step). The same blips at the same distances land in the same places, so a redraw
    // that changes none of them keeps them. A parent's disc reaches round its satellites' orbit, which grows with their
    // number; the blips that find no free place go to their sector's group, a parent with its satellites.
    function arrange(now) {
      placeZ = placementZoom(placeZ, view.z);
      if (!W || !blips.length) { places = Object.create(null); satellites = Object.create(null); arranged = {}; setGroups([]); return; }
      var many = blips.length > 300, sats = Object.create(null), ids = [], nums = [];
      blips.forEach(function (b) {
        var anchor = anchorOf(b);
        if (anchor) (sats[anchor.id] = sats[anchor.id] || []).push(b.id);
      });
      blips.forEach(function (b) {
        if (anchorOf(b)) return;
        var sec = secByKey[b.sector], pad = Math.min(sec.width * 0.12, 0.22), size = blipReach(b, many);
        if (sats[b.id]) size = Math.max(size, orbitOf(b, sats[b.id].length, many) + SATELLITE_REACH);
        ids.push(b.id);
        nums.push(target(b, now), b.angle, sec.start + pad, sec.start + sec.width - pad, size, placeTier(b));
      });
      var orbits = Object.keys(sats).map(function (parent) { return parent + ':' + sats[parent].sort().join(','); }).sort().join(';');
      if (sameInputs(ids, nums, orbits)) return;
      var items = ids.map(function (id, i) {
        var k = i * 6;
        return { id: id, sector: byId[id].sector, r: nums[k], a: nums[k + 1], lo: nums[k + 2], hi: nums[k + 3], size: nums[k + 4], tier: nums[k + 5] };
      });
      // The places are worked out on the screen's scale at placeZ: the rim and the tower where the zoom draws them, the
      // discs at their own size, so a zoom that gives blips room places them on their own instead of in a group.
      var out = spread(items, { R: R * placeZ, T: T * placeZ, group: blipReach({ group: 1 }, many) });
      placements++;
      arranged = { R: R, T: T, z: placeZ, ids: ids, nums: nums, orbits: orbits };
      places = Object.create(null); satellites = sats;
      items.forEach(function (it) {
        var p = out.places[it.id];
        if (p) places[it.id] = { r: p.r, a: p.a, raw: it.r, size: it.size };
      });
      setGroups(out.groups.map(function (g) {
        var members = [];
        g.ids.forEach(function (id) { members.push(id); (sats[id] || []).forEach(function (s) { members.push(s); }); });
        members.forEach(function (id) { places[id] = { group: g.id }; });
        return { id: g.id, sector: g.sector, r: g.r, a: g.a, size: g.size, ids: members };
      }));
      Object.keys(satellites).forEach(function (parent) {
        if (places[parent].group) return;
        var list = satellites[parent], base = (hash32(list[0]) / 4294967296) * TAU, orbit = orbitOf(byId[parent], list.length, many);
        list.forEach(function (id, k) { places[id] = { parent: parent, angle: base + k * TAU / list.length, orbit: orbit }; });
      });
    }

    // goals are where what takes a place of its own goes now, each {id, r, a, size, drift (how far it has drifted from
    // where it was placed, in pixels), group (a group)}: every blip that is not a satellite or in a group, and each group.
    function goals(now) {
      var list = [], span = Math.max(1, R - T) * placeZ, many = blips.length > 300;
      blips.forEach(function (b) {
        var place = places[b.id], raw = target(b, now);
        if (place && (place.parent || place.group)) return;
        if (!place) { list.push({ id: b.id, r: raw, a: b.angle, size: blipReach(b, many), drift: 0 }); return; }
        list.push({ id: b.id, r: Math.max(0, Math.min(1, place.r + raw - place.raw)), a: place.a, size: place.size, drift: Math.abs(raw - place.raw) * span });
      });
      groups.forEach(function (g) { list.push({ id: g.id, r: g.r, a: g.a, size: g.size, drift: 0, group: true }); });
      return list;
    }
    // clashes are the pairs of goals whose discs come within GAP of each other, at their places or, eased, where they
    // would be drawn now (cr, ca). Each goal gets its point (x, y) relative to the centre.
    function clashes(list, eased) {
      var cell = 2 * GAP, grid = new Map(), out = [];
      list.forEach(function (g) { cell = Math.max(cell, 2 * g.size + GAP); });
      list.forEach(function (g) {
        var d = px(eased ? g.cr : g.r) * placeZ, a = eased ? g.ca : g.a;
        g.x = d * Math.cos(a); g.y = d * Math.sin(a);
        var cx = Math.floor(g.x / cell) + 4096, cy = Math.floor(g.y / cell) + 4096;
        for (var i = cx - 1; i <= cx + 1; i++) {
          for (var j = cy - 1; j <= cy + 1; j++) {
            var near = grid.get(i * 8192 + j);
            if (!near) continue;
            for (var n = 0; n < near.length; n++) {
              var o = near[n];
              if (Math.hypot(g.x - o.x, g.y - o.y) < g.size + o.size + GAP - 0.02) out.push([g, o]);
            }
          }
        }
        var key = cx * 8192 + cy, here = grid.get(key);
        if (here) here.push(g); else grid.set(key, [g]);
      });
      return out;
    }
    function wrap(a) { return ((a + Math.PI) % TAU + TAU) % TAU - Math.PI; }

    // setGroups takes the groups of the last placement: each member's group, the marker's blip (its count and its most
    // urgent member's tone), and the text of each option whose group changed.
    function setGroups(list) {
      var before = groupOf;
      groups = list; groupById = Object.create(null); groupOf = Object.create(null);
      list.forEach(function (g) {
        groupById[g.id] = g;
        g.ids.forEach(function (id) { groupOf[id] = g; });
      });
      Object.keys(gstate).forEach(function (id) { if (!groupById[id]) delete gstate[id]; });
      order.forEach(function (b) { if ((before[b.id] || {}).ids !== (groupOf[b.id] || {}).ids) syncOption(b); });
      if (hoverGroup && !groupById[hoverGroup]) hoverGroup = '';
      if (openGroup && !groupById[openGroup]) openGroup = '';
      refreshGroups();
    }
    // refreshGroups draws each group in its most urgent member's colour, which pings while a member is lost or waiting,
    // names it with the count of each of those states ("Group of 5, 1 lost, 2 waiting"), and lists its members as they
    // are now.
    function refreshGroups() {
      var words = Object.assign({ bad: 'lost', warn: 'waiting' }, opts.groupWords || {});
      groups.forEach(function (g) {
        var tone = 'ended', count = { bad: 0, warn: 0 };
        g.ids.forEach(function (id) {
          var b = byId[id];
          if (!b) return;
          if (toneRank(b.tone) < toneRank(tone)) tone = b.tone;
          if (count[b.tone] !== undefined) count[b.tone]++;
        });
        g.blip = { id: g.id, group: g.ids.length, tone: tone };
        g.name = ['Group of ' + g.ids.length].concat(URGENT.filter(function (t) { return count[t]; }).map(function (t) { return count[t] + ' ' + words[t]; })).join(', ');
      });
      // null equals no key, not even '' (no group shown), so the list is rebuilt, or hidden when its group dissolved.
      listedKey = null;
      syncGroupList();
    }

    // gathered is the middle of where a group's members are drawn, {r, a}, or null when none is drawn yet.
    function gathered(id) {
      var g = groupById[id], x = 0, y = 0, n = 0;
      (g ? g.ids : []).forEach(function (m) { var st = state[m]; if (st && st.x !== undefined) { x += st.x - C; y += st.y - C; n++; } });
      if (!n) return null;
      x /= n; y /= n;
      return { r: Math.max(0, Math.min(1, (Math.hypot(x, y) - T) / Math.max(1, R - T))), a: Math.atan2(y, x) };
    }
    // step moves each blip towards its place: a quick ease when it changes, nothing at all with reduced motion. No frame
    // it draws has two discs within GAP of each other ("A blip", No overlap; "Motion"): a drifting blip that would come
    // too near another has the places worked out again first, and a blip whose eased place would clash with another
    // snaps to its place. A satellite keeps its orbit round its parent, and a member of a group is where its group is.
    function step(dt, now) {
      var k = reduce.matches ? 1 : 1 - Math.exp(-dt / 0.35), span = Math.max(1, R - T);
      var list = goals(now);
      var drifting = list.some(function (g) { return g.drift > 0; });
      if (drifting && (list.some(function (g) { return g.drift > 2; }) || clashes(list, false).length)) { arrange(now); list = goals(now); }
      var moving = false;
      list.forEach(function (g) {
        var store = g.group ? gstate : state, st = store[g.id];
        // A blip of the first picture is there at once; one that comes later fades in, and a group that gathers blips
        // already drawn (a zoom out, an update) comes from where they are. A blip that leaves a group starts from it.
        if (!st) {
          var from = g.group && shown && !reduce.matches ? gathered(g.id) : null;
          st = store[g.id] = { r: from ? from.r : g.r, a: from ? from.a : g.a, al: reduce.matches || !shown ? (g.group ? 1 : baseAlpha(byId[g.id])) : 0 };
        }
        var da = wrap(g.a - st.a);
        g.cr = st.r + (g.r - st.r) * k; g.ca = st.a + da * k;
        if (Math.abs(g.r - g.cr) * span < 0.05 && Math.abs(wrap(g.a - g.ca)) * px(g.r) < 0.05) { g.cr = g.r; g.ca = g.a; } else moving = true;
      });
      if (moving) {
        // Snap the blips of each clash to their places; the places themselves never clash, so it ends.
        for (var round = 0; round < 4; round++) {
          var pairs = clashes(list, true);
          if (!pairs.length) break;
          pairs.forEach(function (pair) { pair.forEach(function (g) { g.cr = g.r; g.ca = g.a; }); });
          if (round === 3) list.forEach(function (g) { g.cr = g.r; g.ca = g.a; });
        }
      }
      var fade = reduce.matches ? 1 : 1 - Math.exp(-dt / 0.9);
      list.forEach(function (g) {
        var st = (g.group ? gstate : state)[g.id], rr = px(g.cr);
        st.r = g.cr; st.a = g.ca;
        st.x = C + Math.cos(st.a) * rr; st.y = C + Math.sin(st.a) * rr;
        if (g.group) st.al += (1 - st.al) * fade;
      });
      blips.forEach(function (b) {
        var place = places[b.id], st = state[b.id], tal = baseAlpha(b);
        if (!st) st = state[b.id] = { r: 0, a: b.angle, al: reduce.matches || !shown ? tal : 0 };
        st.al += (tal - st.al) * fade;
        // A satellite circles its parent; a member of a group is drawn as the group.
        var host = place && place.group ? gstate[place.group] : place && place.parent ? state[place.parent] : null;
        if (!host || host.x === undefined) return;
        if (place.group) { st.x = host.x; st.y = host.y; st.r = host.r; st.a = host.a; return; }
        st.x = host.x + Math.cos(place.angle) * place.orbit; st.y = host.y + Math.sin(place.angle) * place.orbit;
        st.a = Math.atan2(st.y - C, st.x - C); st.r = (Math.hypot(st.x - C, st.y - C) - T) / span;
      });
      if (blips.length) shown = true;
    }

    // --- drawing ---

    // drawRank orders the drawing: done and ended first, then workers, project roles, coordinators, and satellites last.
    function drawRank(b) {
      var kind = blipKind(b);
      return kind === 'satellite' ? 5 : kind === 'station' ? 4 : kind === 'hex' ? 3 : b.tone === 'ended' || b.tone === 'done' ? 0 : 2;
    }

    // focusSet is what the blip under the pointer or pinned lights, when it is a coordinator and the light is on: its
    // project, its team and their satellites (lightSet). Null otherwise. The draw asks every frame, so the answer is kept
    // until the blips, the coordinator or the toggle change, and the index until the blips do.
    var lightCache = { blips: null, index: null, id: null, set: null };

    // setMoons gives each blip the moons the scope draws: its active subagents (b.subagents) while the Subagents
    // display option is on, none while it is off. The moons are part of a blip's disc, so the places follow.
    function setMoons() {
      var on = !!(opts.subagents && display.subagents);
      blips.forEach(function (b) { b.moons = on ? Math.max(0, b.subagents | 0) : 0; });
    }
    // cardOptions is what a blip's card is told of the display options: whether it lists the subagents.
    function cardOptions() { return { subagents: !!(opts.subagents && display.subagents) }; }
    function focusSet(id) {
      if (!display.team || !byId[id]) return null;
      if (lightCache.blips !== blips) { lightCache.blips = blips; lightCache.index = lightIndex(blips); lightCache.id = null; }
      if (lightCache.id !== id) { lightCache.id = id; lightCache.set = lightSet(blips, id, lightCache.index); }
      return lightCache.set;
    }

    function draw(now, sweep) {
      if (staticDirty) drawStatic();
      ctx.setTransform(1, 0, 0, 1, 0, 0);
      ctx.clearRect(0, 0, canvas.width, canvas.height);
      ctx.drawImage(bg, 0, 0);
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      // The view's centre and radius ("Zoom and pan"): the sweep and the tower follow the zoom, the blips and labels are
      // drawn where it puts their places at their own size.
      var cx = vx(C), cy = vy(C), RR = R * view.z;
      var moving = !reduce.matches;
      var sweeping = moving && display.sweep;
      if (sweeping && ctx.createConicGradient) {
        var trail = 1.1;
        var g = ctx.createConicGradient(sweep - trail, cx, cy);
        g.addColorStop(0, 'rgba(77,227,193,0)');
        g.addColorStop(trail / TAU, handsOff ? 'rgba(255,107,107,.16)' : 'rgba(77,227,193,.13)');
        g.addColorStop(trail / TAU + 0.0001, 'rgba(77,227,193,0)');
        ctx.fillStyle = g;
        ctx.beginPath(); ctx.moveTo(cx, cy); ctx.arc(cx, cy, RR, sweep - trail, sweep); ctx.closePath(); ctx.fill();
        ctx.strokeStyle = handsOff ? col.bad : col.sweep; ctx.globalAlpha = 0.7; ctx.lineWidth = 1.25;
        ctx.beginPath(); ctx.moveTo(cx, cy); ctx.lineTo(cx + Math.cos(sweep) * RR, cy + Math.sin(sweep) * RR); ctx.stroke();
        ctx.globalAlpha = 1;
      }
      // The tower, the console, at the centre: a Beacon light in a faint ring, red while hands-off holds the fleet.
      var tower = handsOff ? col.bad : col.tower;
      ctx.strokeStyle = tower; ctx.globalAlpha = 0.3; ctx.lineWidth = 1; ctx.beginPath(); ctx.arc(cx, cy, T * view.z, 0, TAU); ctx.stroke();
      ctx.globalAlpha = 0.18; ctx.fillStyle = tower; ctx.beginPath(); ctx.arc(cx, cy, 8, 0, TAU); ctx.fill();
      ctx.globalAlpha = 1; ctx.beginPath(); ctx.arc(cx, cy, 3.5, 0, TAU); ctx.fill();
      ctx.fillStyle = '#070b14'; ctx.beginPath(); ctx.arc(cx, cy, 1.25, 0, TAU); ctx.fill();

      var many = blips.length > 300;
      var lit = activeId();
      // Hovering or pinning a coordinator lights its project and team: the rest dims, and only those lit are named.
      var focus = focusSet(lit), lightNow = focus ? lit + ' ' + (focus.size - 1) : '';
      if (lightNow !== lightKey) { lightKey = lightNow; box.dataset.teamLit = focus ? lit : ''; box.dataset.teamLight = String(focus ? focus.size - 1 : 0); }
      drawConnections(now, lit);
      // A spotlight dims every blip in another state to 20%, and a team's light every blip outside the team; while both
      // are on, a blip stays lit only in both.
      function dimOf(b) { return spotlit(b, spot, focus) ? 1 : 0.2; }
      if (sweeping && !many) drawSweepLight(sweep, dimOf);
      drawOrder.forEach(function (b) {
        var st = state[b.id];
        if (!st || groupOf[b.id]) return;
        var dim = dimOf(b);
        var place = places[b.id], parent = place && place.parent && state[place.parent];
        if (parent) {
          // A satellite's tether to its parent.
          ctx.globalAlpha = st.al * dim * 0.5; ctx.strokeStyle = col.label; ctx.lineWidth = 0.75;
          var px0 = vx(parent.x), py0 = vy(parent.y), sx0 = vx(st.x), sy0 = vy(st.y);
          var len = Math.hypot(sx0 - px0, sy0 - py0) || 1, from = Math.min(len, blipReach(byId[place.parent], many));
          ctx.beginPath(); ctx.moveTo(px0 + (sx0 - px0) * from / len, py0 + (sy0 - py0) * from / len); ctx.lineTo(sx0, sy0); ctx.stroke();
        }
        st.reach = drawBlip(ctx, b, vx(st.x), vy(st.y), { col: col, now: now, moving: moving, many: many, alpha: st.al * dim,
          lit: b.id === lit, marked: chosen.has(b.id) || previewed.has(b.id) });
      });
      // The groups: lit while one of their members is, or the pointer is over one; chosen while one of them is.
      groups.forEach(function (g) {
        var st = gstate[g.id];
        if (!st) return;
        // A group stays lit while one of its members is.
        var dim = g.ids.some(function (id) { return byId[id] && spotlit(byId[id], spot, focus); }) ? 1 : 0.2;
        st.reach = drawBlip(ctx, g.blip, vx(st.x), vy(st.y), { col: col, now: now, moving: moving, many: many, alpha: st.al * dim,
          lit: hoverGroup === g.id || g.ids.indexOf(lit) >= 0, marked: g.ids.some(function (id) { return chosen.has(id) || previewed.has(id); }) });
        g.ids.forEach(function (id) { if (state[id]) state[id].reach = st.reach; });
      });
      ctx.globalAlpha = 1;
      drawLabels(lit, focus);
      placeGroupList();
    }

    // drawSweepLight is the sweep's light: a soft halo in each blip's colour under the blips it has just passed, under
    // the blips themselves so that it brightens them without covering them or dimming the rest. A blip that a spotlight
    // or a team's light dims (dimOf answers 0.2) dims its halo with it.
    function drawSweepLight(sweep, dimOf) {
      blips.forEach(function (b) {
        var st = state[b.id];
        if (!st || groupOf[b.id]) return;
        var light = sweepLight(sweep, Math.atan2(st.y - C, st.x - C));
        if (light <= 0) return;
        ctx.globalAlpha = st.al * 0.3 * light * dimOf(b); ctx.fillStyle = col[b.tone] || col.idle;
        ctx.beginPath(); ctx.arc(vx(st.x), vy(st.y), blipSize(b, false) + 4, 0, TAU); ctx.fill();
      });
      ctx.globalAlpha = 1;
    }

    function drawConnections(now, selected) {
      function position(id) { var st = id ? state[id] : { x: C, y: C }; return st && st.x !== undefined ? { x: vx(st.x), y: vy(st.y) } : null; }
      function line(connection, alpha, dashed, color) {
        var from = position(connection.from), to = position(connection.to);
        if (!from || !to) return null;
        ctx.globalAlpha = alpha; ctx.strokeStyle = color || col.info; ctx.lineWidth = dashed ? 1.5 : 1;
        ctx.setLineDash(dashed ? [4, 5] : []);
        ctx.beginPath(); ctx.moveTo(from.x, from.y); ctx.lineTo(to.x, to.y); ctx.stroke(); ctx.setLineDash([]);
        return { from: from, to: to };
      }
      var teams = teamLinks(blips, selected);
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

    // drawLabels names as many blips as there is room for ("A blip", Labels and Plates): the coordinators, always, on a
    // plate of their project's colour; the selected blip; those waiting and in trouble; then the most recently active,
    // up to a cap the scope's size sets. A label never covers another label, another blip's disc, a control or the band
    // of the sector names: it is tried on the other side of its blip, then left out; a coordinator's plate moves along
    // its column with a line back to its station, and is left out where no place is free. Only the selected blip's label
    // is always drawn. While a coordinator lights its team (focus), only the team is named, and while a state is spotlit
    // only the blips in that state.
    var MONO = '"JetBrains Mono Variable", ui-monospace, monospace';
    function clip(text, n) { return text.length > n ? text.slice(0, n - 1) + '\u2026' : text; }
    function drawLabels(lit, focus) {
      // Zoomed in, the blips stand further apart at their own size, and the cap grows with the zoom: more are named.
      var cap = Math.round((W < 420 ? 3 : W < 720 ? 8 : blips.length > 300 ? 12 : 18) * view.z);
      var cx = vx(C), cy = vy(C), RR = R * view.z;
      var big = W < 420 ? 10 : 11, small = W < 520;
      // A satellite, a member of a group, and a done or ended blip are named only when selected; the selected blip is
      // named with Titles on or off.
      var ranked = rankLabels(blips.filter(function (b) {
        var selected = b.id === lit;
        if (!b.label || !state[b.id]) return false;
        if ((blipKind(b) === 'satellite' || groupOf[b.id] || b.tone === 'done' || b.tone === 'ended') && !selected) return false;
        if (focus && !focus.has(b.id)) return false;
        // A spotlight names only the blips in its state, coordinators' plates too; the selected or hovered blip keeps its label.
        if (spot && b.tone !== spot && !selected) return false;
        return display.titles || stations.has(b.id) || selected;
      }), lit, stations);
      if (!ranked.length) return;
      var boxes = [], ordinary = 0, tries = 0;
      ctx.textBaseline = 'middle';
      // Every blip's disc is taken. The discs go into a grid of 32 px cells, so that a label checks only the blips near
      // it and a thousand blips stay cheap.
      var CELL = 32, grid = new Map();
      function disc(id, st) {
        if (!st) return;
        var r = Math.max(3, (st.reach || 6) - 1), o = { id: id, x: vx(st.x) - r, y: vy(st.y) - r, w: 2 * r, h: 2 * r };
        for (var cx = Math.floor(o.x / CELL); cx <= Math.floor((o.x + o.w) / CELL); cx++) {
          for (var cy = Math.floor(o.y / CELL); cy <= Math.floor((o.y + o.h) / CELL); cy++) {
            var key = (cx + 1024) * 4096 + cy + 1024, cell = grid.get(key);
            if (cell) cell.push(o); else grid.set(key, [o]);
          }
        }
      }
      blips.forEach(function (b) { if (!groupOf[b.id]) disc(b.id, state[b.id]); });
      groups.forEach(function (g) { disc(g.id, gstate[g.id]); });
      function hits(rect, o, mx, my) { return rect.x < o.x + o.w + mx && o.x < rect.x + rect.w + mx && rect.y < o.y + o.h + my && o.y < rect.y + rect.h + my; }
      function coversDisc(rect, id) {
        for (var cx = Math.floor((rect.x - 1) / CELL); cx <= Math.floor((rect.x + rect.w + 1) / CELL); cx++) {
          for (var cy = Math.floor((rect.y - 1) / CELL); cy <= Math.floor((rect.y + rect.h + 1) / CELL); cy++) {
            var cell = grid.get((cx + 1024) * 4096 + cy + 1024);
            if (cell && cell.some(function (o) { return o.id !== id && hits(rect, o, 1, 1); })) return true;
          }
        }
        return false;
      }
      // The band outside the rim holds the sectors' names: a label stays inside the circle.
      function outsideRim(rect) {
        return [[rect.x, rect.y], [rect.x + rect.w, rect.y], [rect.x, rect.y + rect.h], [rect.x + rect.w, rect.y + rect.h]].some(function (p) { return Math.hypot(p[0] - cx, p[1] - cy) > RR - 2; });
      }
      function occupied(rect, id) {
        return rect.x < 2 || rect.x + rect.w > W - 2 || rect.y < 2 || rect.y + rect.h > W - 2 || overlapsControls(rect) || outsideRim(rect) ||
          boxes.some(function (o) { return hits(rect, o, 4, 2); }) || coversDisc(rect, id);
      }
      ranked.forEach(function (b) {
        var st = state[b.id], station = blipKind(b) === 'station', selected = b.id === lit, X = vx(st.x), Y = vy(st.y);
        // A blip that the view leaves out of the square is not named, unless selected.
        if (!selected && (X < 0 || X > W || Y < 0 || Y > W)) return;
        // An ordinary label is tried a bounded number of times: on a crowded scope most find no room.
        if (!station && !selected && (ordinary >= cap || ++tries > cap * 4)) return;
        if (st.al < 0.3 && !selected && !station) return;
        // On a small scope a coordinator's plate names its project, which is what it anchors, and every label is cut.
        // The selected blip shows its whole handle, cut only where it is wider than the scope.
        var text = selected ? b.label : station && small && b.anchor ? b.anchor.toUpperCase() : clip(b.label, station ? 30 : small ? 20 : 24);
        var sub = display.details && b.sub && !(station && small && !selected) ? clip(b.sub, 32) : '';
        var metrics = labelMetrics[b.id] || (labelMetrics[b.id] = {});
        ctx.font = '600 ' + big + 'px ' + MONO;
        metrics.title = fitLabel(ctx, text, W - 24, metrics.title);
        var title = metrics.title.text, tw = metrics.title.width, sw = 0;
        if (sub) {
          ctx.font = '500 ' + (big - 1) + 'px ' + MONO;
          metrics.sub = fitLabel(ctx, sub, W - 24, metrics.sub);
          sub = metrics.sub.text; sw = metrics.sub.width;
        }
        var padX = station ? (small ? 6 : 8) : 0, padY = station ? (small ? 2 : 4) : 0;
        var w = Math.max(tw, sw) + padX * 2 + (station ? 3 : 0), hgt = (sub ? 26 : 14) + padY * 2;
        var gap = (st.reach || 8) + 5;
        var right = X + gap + w <= W - 4;
        var bx = { x: right ? X + gap : X - gap - w, y: Y - hgt / 2, w: w, h: hgt };
        var flipped = { x: right ? X - gap - w : X + gap, y: bx.y, w: w, h: hgt };
        var sides = [{ x: bx.x, right: right }, { x: flipped.x, right: !right }];
        if (occupied(bx, b.id) && !occupied(flipped, b.id)) { bx = flipped; right = !right; }
        var moved = false;
        if (occupied(bx, b.id)) {
          if (!station && !selected) return;
          // Up and down the station's column, on either side of it.
          var found = false, top = bx.y;
          for (var stepN = 1; stepN < 14 && !found; stepN++) {
            for (var sign = -1; sign <= 1 && !found; sign += 2) {
              for (var side = 0; side < 2 && !found; side++) {
                var candidate = { x: sides[side].x, y: top + sign * stepN * (hgt / 2 + 3), w: w, h: hgt };
                if (!occupied(candidate, b.id)) { bx = candidate; right = sides[side].right; found = true; }
              }
            }
          }
          moved = found;
          // A plate with no free place is left out rather than piled on the others at the edge: the station still stands
          // out by its shape, and Items names it. Only the selected blip's label is kept, inside the scope.
          if (!found && !selected) return;
          if (!found) bx = { x: Math.max(4, Math.min(W - w - 4, bx.x)), y: Math.max(4, Math.min(W - hgt - 4, bx.y)), w: w, h: hgt };
        }
        boxes.push(bx);
        if (!station && !selected) ordinary++;
        ctx.globalAlpha = Math.max(0.8, st.al);
        if (moved) {
          ctx.strokeStyle = b.ring || col.label; ctx.lineWidth = 1; ctx.globalAlpha = 0.6;
          ctx.beginPath(); ctx.moveTo(X, Y); ctx.lineTo(right ? bx.x : bx.x + bx.w, bx.y + bx.h / 2); ctx.stroke();
          ctx.globalAlpha = Math.max(0.8, st.al);
        }
        var tx = bx.x + padX + (station ? 3 : 0);
        if (station) {
          // A coordinator's plate: Night, edged and keyed in its project's colour, so that it reads as the project's anchor.
          ctx.fillStyle = 'rgba(7,11,20,.88)'; ctx.strokeStyle = b.ring || col.label; ctx.lineWidth = 1;
          ctx.beginPath(); if (ctx.roundRect) ctx.roundRect(bx.x, bx.y, bx.w, bx.h, 6); else ctx.rect(bx.x, bx.y, bx.w, bx.h);
          ctx.fill(); ctx.globalAlpha = 0.55; ctx.stroke(); ctx.globalAlpha = 1;
          ctx.fillStyle = b.ring || col.label;
          ctx.beginPath(); if (ctx.roundRect) ctx.roundRect(bx.x + 3, bx.y + 4, 3, bx.h - 8, 1.5); else ctx.rect(bx.x + 3, bx.y + 4, 3, bx.h - 8); ctx.fill();
        }
        // A label at the left of its blip is set flush right, so that its handle sits next to its own blip.
        var flush = !station && !right;
        ctx.textAlign = flush ? 'right' : 'left';
        if (flush) tx = bx.x + bx.w;
        var mid = bx.y + bx.h / 2;
        ctx.font = '600 ' + big + 'px ' + MONO;
        ctx.fillStyle = b.tone === 'warn' ? col.warn : b.tone === 'bad' ? col.bad : col.text;
        ctx.fillText(title, tx, sub ? mid - 6 : mid);
        if (sub) {
          ctx.font = '500 ' + (big - 1) + 'px ' + MONO;
          ctx.fillStyle = col.label; ctx.fillText(sub, tx, mid + 7);
        }
      });
      ctx.globalAlpha = 1;
      ctx.textAlign = 'left';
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
      // A click or a key that selects a blip outside the open group closes its list.
      if (pin && openGroup && groupOf[active] !== groupById[openGroup]) openGroup = '';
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
      if (pin && b && !focusing) reveal(b.id);
      showCard();
      syncConversation();
      syncGroupList();
      redraw();
    }

    // --- groups ---

    // shownGroup is the group whose list shows: the one a tap or click opened, the selected blip's (unless Escape closed
    // its list), or the one under the pointer.
    var dismissed = '';
    function shownGroup() {
      return groupById[openGroup] || (active !== dismissed && groupOf[active]) || groupById[hoverGroup] || null;
    }
    // syncGroupList shows the list of the group that shows, rebuilt when its members change, with the selected member
    // pressed and the chosen ones checked.
    var listSize = { w: 0, h: 0 }, listAt = '';
    function syncGroupList() {
      var g = shownGroup(), key = g ? g.id + ':' + g.name + ':' + g.ids.join(',') : '';
      if (active !== dismissed) dismissed = '';
      if (key !== listedKey) {
        var focused = groupList.contains(root.document.activeElement) ? root.document.activeElement.getAttribute('data-blip') || '' : null;
        listedKey = key; listedGroup = g ? g.id : '';
        U.clear(groupRows);
        if (g) {
          groupHead.textContent = g.name;
          groupList.setAttribute('aria-label', g.name);
          rankLabels(g.ids.map(function (id) { return byId[id]; }).filter(Boolean), '', stations).forEach(function (b) {
            var dot = h('span', { class: 'radar-group-dot', 'aria-hidden': 'true' });
            dot.style.background = col[b.tone] || col.idle;
            groupRows.appendChild(h('li', null, h('button', { type: 'button', class: 'radar-group-item', 'data-blip': b.id, 'aria-pressed': 'false' },
              dot, h('span', { class: 'radar-item-id', text: b.label }), b.sub ? h('span', { class: 'radar-group-sub', text: b.sub }) : null)));
          });
        }
        groupList.hidden = !g;
        if (g) {
          groupList.style.maxHeight = Math.max(120, Math.round(W * 0.6)) + 'px';
          listSize = { w: groupList.offsetWidth, h: groupList.offsetHeight };
        }
        listAt = '';
        // The focus stays on the member it was on, else goes back to the scope.
        var again = focused !== null && g && groupRows.querySelector('[data-blip="' + (root.CSS && root.CSS.escape ? root.CSS.escape(focused) : focused) + '"]');
        if (again) again.focus({ preventScroll: true }); else if (focused !== null) box.focus({ preventScroll: true });
      }
      if (!g) return;
      groupRows.querySelectorAll('.radar-group-item').forEach(function (row) {
        var id = row.getAttribute('data-blip');
        row.setAttribute('aria-pressed', String(id === active));
        markRow(row, id);
      });
      placeGroupList();
    }
    // placeGroupList puts the list beside its group's marker, at its right where there is room, inside the scope.
    function placeGroupList() {
      var st = !groupList.hidden && gstate[listedGroup];
      if (!st || st.x === undefined) return;
      var gx = vx(st.x), gy = vy(st.y), gap = (st.reach || 10) + 8, right = gx + gap + listSize.w <= W - 4;
      var x = right ? gx + gap : Math.max(4, gx - gap - listSize.w), y = Math.max(4, Math.min(W - listSize.h - 4, gy - 18));
      var at = Math.round(scopeAt.x + x) + ',' + Math.round(scopeAt.y + y);
      if (at === listAt) return;
      listAt = at;
      groupList.style.left = Math.round(scopeAt.x + x) + 'px'; groupList.style.top = Math.round(scopeAt.y + y) + 'px';
    }
    // openList opens a group's list from a tap or click, with the focus on its selected member or its first.
    function openList(id) {
      openGroup = id; hoverGroup = ''; dismissed = '';
      syncGroupList();
      var row = groupRows.querySelector('[aria-pressed="true"]') || groupRows.querySelector('.radar-group-item');
      if (row) row.focus({ preventScroll: true });
      redraw();
    }
    // closeList closes the list that shows and gives the focus back to the scope.
    function closeList() {
      openGroup = ''; hoverGroup = ''; dismissed = active;
      syncGroupList();
      box.focus({ preventScroll: true });
      redraw();
    }
    groupList.addEventListener('click', function (e) {
      var row = e.target.closest('.radar-group-item');
      if (!row) return;
      var id = row.getAttribute('data-blip');
      if (choosingGesture(e)) { command.onToggle(id); return; }
      select(id, true);
    });
    groupList.addEventListener('keydown', function (e) {
      if (e.key !== 'Escape') return;
      e.preventDefault(); e.stopPropagation();
      closeList();
    });
    groupList.addEventListener('pointerleave', function (e) {
      if (e.pointerType !== 'mouse' || !hoverGroup || (e.relatedTarget && canvas === e.relatedTarget)) return;
      hoverGroup = ''; syncGroupList(); redraw();
    });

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

    var shownCard = null;
    function showCard() {
      var b = byId[activeId()];
      syncItemSelection();
      prompt.hidden = !!b;
      if (!b || !b.card) { U.clear(card); shownCard = null; card.classList.add('hidden'); return; }
      var content = b.card(cardOptions());
      var openProps = { class: 'btn small radar-open', type: 'button', text: 'Open', onclick: function () { if (byId[b.id]) open(byId[b.id]); } };
      var actions = h('div', { class: 'btn-row radar-card-actions' },
        root.LabUI && root.LabUI.action ? root.LabUI.action('button', openProps) : h('button', openProps));
      if (b.actions) b.actions().forEach(function (action) { actions.appendChild(action); });
      // Compare what the card shows, excluding relative time; a canvas's pixels are not part of outerHTML.
      var copy = content.cloneNode(true);
      copy.querySelectorAll('.radar-relative-time').forEach(function (n) { n.textContent = ''; });
      var sig = JSON.stringify([b.id, b.href, b.actionKey, Array.from(content.querySelectorAll('canvas')).map(function (n) { return n.toDataURL(); }), copy.outerHTML, actions.outerHTML]);
      if (!shownCard || shownCard.sig !== sig) {
        var focused = card.contains(root.document.activeElement) ? root.document.activeElement.getAttribute('aria-label') : null;
        U.clear(card); card.appendChild(content); card.appendChild(actions);
        shownCard = { sig: sig };
        if (focused) Array.from(card.querySelectorAll('button, a')).some(function (n) {
          if (n.getAttribute('aria-label') !== focused) return false;
          n.focus({ preventScroll: true }); return true;
        });
      } else {
        var times = content.querySelectorAll('.radar-relative-time');
        card.querySelectorAll('.radar-relative-time').forEach(function (n, i) { n.textContent = times[i].textContent; });
      }
      card.classList.remove('hidden');
    }

    // Needs attention keeps its rows by identity: the owner's rows by their key, with their text, link and Answer changed in
    // place, and a blip's row by its ID and its signature (attentionSignature), which is built again only when what it shows
    // changed. A row that is pressed or focused is never replaced for a redraw that changes nothing it shows.
    var ownerItems = [], ownerKey = '';
    var attentionRows = Object.create(null), attentionSigs = Object.create(null), attentionPicks = Object.create(null);
    var ownerNodes = Object.create(null), selectedAttention = null;
    var moreNote = h('p', { class: 'note radar-attention-more' });
    var emptyNote = h('p', { class: 'note radar-attention-empty', text: 'Nothing needs attention.' });
    function pickAttention(id) { select(id, true); panel.open = true; }
    function setOwnerItems(rows) {
      var key = JSON.stringify(rows || []);
      if (key === ownerKey) return;
      ownerKey = key; ownerItems = rows || [];
      drawAttention();
    }
    // ownerPick is the part of an owner item's row that selects its blip: a button while the blip is shown, else plain.
    function ownerPick(n, id, selectable) {
      var pick = selectable
        ? h('button', { type: 'button', class: 'radar-attention-pick', 'data-blip': id, 'aria-pressed': id === activeId() ? 'true' : 'false', onclick: function () { pickAttention(id); } })
        : h('span', { class: 'radar-attention-pick' });
      pick.appendChild(n.badge); pick.appendChild(n.text);
      return pick;
    }
    function ownerRow(item) {
      var n = ownerNodes[item.key];
      if (!n) {
        n = ownerNodes[item.key] = { name: h('span', { class: 'radar-attention-name' }), sub: h('span', { class: 'sub', hidden: true }), badge: h('span', { class: 'badge badge-warn' }), request: '' };
        n.text = h('span', { class: 'radar-attention-text' }, n.name, n.sub);
        if (item.href) {
          n.row = h('a', { class: 'radar-attention-item radar-attention-owner', 'data-owner': item.key, href: item.href, onclick: leaveFull }, n.badge, n.text);
        } else {
          n.row = h('div', { class: 'radar-attention-item radar-attention-owner radar-attention-owner-item', 'data-owner': item.key });
        }
      }
      setCount(n.badge, item.badge || ''); setCount(n.name, item.text || ''); setCount(n.sub, item.sub || ''); n.sub.hidden = !item.sub;
      if (item.href) { if (n.row.getAttribute('href') !== item.href) n.row.setAttribute('href', item.href); return n.row; }
      var selectable = !!(item.blip && byId[item.blip]);
      if (!n.pick || n.selectable !== selectable || n.blip !== item.blip) {
        var pick = ownerPick(n, item.blip, selectable);
        if (n.pick) { delete attentionPicks[n.blip]; n.pick.replaceWith(pick); } else n.row.insertBefore(pick, n.row.firstChild);
        if (n.pick === selectedAttention) selectedAttention = null;
        n.pick = pick; n.selectable = selectable; n.blip = item.blip;
        if (selectable) attentionPicks[item.blip] = pick;
      }
      var request = item.answer ? item.answer.id : '';
      if (!n.action || n.request !== request) {
        n.request = request;
        if (request && n.action && n.action.tagName === 'BUTTON') {
          n.action.setAttribute('data-request', request);
        } else {
          var action = request
            ? h('button', { type: 'button', class: 'btn small work-answer', text: 'Answer', 'data-request': request, onclick: function () { if (opts.onAnswer) opts.onAnswer(n.request); } })
            : h('span', { class: 'sub work-not-asked', text: 'Not asked yet' });
          if (n.action) n.action.replaceWith(action); else n.row.appendChild(action);
          n.action = action;
        }
      }
      if (request) { if (n.action.title !== item.answer.question) n.action.title = item.answer.question || ''; }
      return n.row;
    }
    function attentionRow(b) {
      var sig = attentionSignature(b), old = attentionRows[b.id];
      if (old && attentionSigs[b.id] === sig) return old;
      var row = h('button', { type: 'button', class: 'radar-attention-item', 'data-blip': b.id, 'aria-pressed': b.id === activeId() ? 'true' : 'false',
        onclick: function () { pickAttention(b.id); } },
        root.LabRadar.glyph(attentionGlyph(b), 24),
        h('span', { class: 'radar-attention-text' }, h('strong', { class: 'radar-attention-name', text: b.label }), b.sub ? h('span', { class: 'sub', text: b.sub }) : null),
        h('span', { class: 'badge badge-' + (b.attentionTone || 'warn') + ' radar-attention-reason', text: b.attention }));
      if (old) { old.replaceWith(row); if (old === selectedAttention) selectedAttention = null; }
      attentionRows[b.id] = row; attentionSigs[b.id] = sig; attentionPicks[b.id] = row;
      return row;
    }
    function drawAttention() {
      var covered = Object.create(null);
      ownerItems.forEach(function (item) { if (item.blip) covered[item.blip] = true; });
      var list = attentionList(order, ATTENTION_CAP - ownerItems.length, covered);
      attentionTotal = ownerItems.length + list.rows.length + list.more;
      var want = ownerItems.map(ownerRow), keepOwner = Object.create(null), keepBlip = Object.create(null);
      ownerItems.forEach(function (item) { keepOwner[item.key] = true; if (item.blip) keepBlip[item.blip] = true; });
      list.rows.forEach(function (b) { want.push(attentionRow(b)); keepBlip[b.id] = true; });
      if (list.more) { setCount(moreNote, list.more + ' more need attention; Items lists every one.'); want.push(moreNote); }
      if (!want.length) want.push(emptyNote);
      placeChildren(attention, want);
      watchAttention();
      Object.keys(ownerNodes).forEach(function (key) {
        if (keepOwner[key]) return;
        var n = ownerNodes[key]; delete ownerNodes[key];
        if (n.pick && n.pick === selectedAttention) selectedAttention = null;
      });
      Object.keys(attentionRows).forEach(function (id) {
        if (list.rows.some(function (b) { return b.id === id; })) return;
        if (attentionRows[id] === selectedAttention) selectedAttention = null;
        delete attentionRows[id]; delete attentionSigs[id];
      });
      Object.keys(attentionPicks).forEach(function (id) { if (!keepBlip[id]) delete attentionPicks[id]; });
      syncItemSelection();
      syncDetails();
    }

    function syncItemSelection() {
      var id = activeId(), row = itemRows[id] || null;
      if (row !== selectedRow) {
        if (selectedRow) selectedRow.setAttribute('aria-pressed', 'false');
        if (row) row.setAttribute('aria-pressed', 'true');
        selectedRow = row;
      }
      var pick = attentionPicks[id] || null;
      if (pick !== selectedAttention) {
        if (selectedAttention) selectedAttention.setAttribute('aria-pressed', 'false');
        if (pick) pick.setAttribute('aria-pressed', 'true');
        selectedAttention = pick;
      }
    }

    var rowSignatures = Object.create(null);
    function itemRow(b) {
      var sig = itemSignature(b), old = itemRows[b.id];
      if (old && rowSignatures[b.id] === sig) return old;
      rowSignatures[b.id] = sig;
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
          dot.style.backgroundColor = color;
          if (markIsSquare(color)) dot.classList.add('radar-item-session-square');
          return dot;
        })));
      if (old) old.replaceWith(row);
      itemRows[b.id] = row;
      markRow(row, b.id);
      return row;
    }

    // --- the readout and its spotlight ---

    // syncHud counts the shown blips by state (members of groups and satellites included) into the readout, which recounts
    // on each update: a state with no blip has no count. A count is a button holding a dot drawn as the state's blips are,
    // the number and the state's word. Its nodes stay as they are between updates, so that the focus stays on a count. A
    // spotlight on a state that no shown blip is in any more ends.
    var hudParts = Object.create(null);
    function syncHud() {
      var held = root.document.activeElement, focused = held && held.parentNode === hud ? held : null;
      var counts = Object.create(null);
      blips.forEach(function (b) { counts[b.tone] = (counts[b.tone] || 0) + 1; });
      if (spot && !counts[spot]) spot = '';
      TONES.forEach(function (state) {
        var tone = state[0], word = state[1], n = counts[tone] || 0, part = hudParts[tone], on = spot === tone;
        if (!part) {
          part = hudParts[tone] = { n: -1, on: null, count: h('span', { class: 'radar-hud-n' }) };
          part.button = h('button', { type: 'button', class: 'radar-hud-item', 'data-tone': tone, 'data-focus-key': 'radar-state-' + tone, onclick: function () { setSpot(spot === tone ? '' : tone); } },
            h('span', { class: 'radar-hud-dot', 'aria-hidden': 'true' }), part.count, h('span', { class: 'radar-hud-word', 'aria-hidden': 'true', text: word }));
          hud.appendChild(part.button);
        }
        if (part.n === n && part.on === on) return;
        part.n = n; part.on = on;
        var names = readoutNames(n, word, on);
        part.button.hidden = !n;
        setCount(part.count, n);
        part.button.setAttribute('aria-pressed', String(on));
        part.button.setAttribute('aria-label', names.name);
        part.button.title = names.title;
      });
      box.dataset.spotlight = spot;
      // A count that has the focus and goes (no blip is in its state any more) hands it to the first count left, or to the
      // bar's first control when none is left, so that the focus does not fall to the page.
      if (focused && focused.hidden) {
        var next = hud.querySelector('.radar-hud-item:not([hidden])') || actions.querySelector('button');
        if (next) next.focus({ preventScroll: true });
      }
      syncMore();
    }
    // Escape on a count ends the spotlight, as it does on the scope; with no spotlight it goes on to the window-cover
    // fallback's way out of full screen.
    hud.addEventListener('keydown', function (e) {
      if (e.key === 'Escape' && spot) { e.preventDefault(); setSpot(''); }
    });
    // setSpot spotlights a state, or ends the spotlight with ''. It changes the drawing and nothing else.
    function setSpot(tone) {
      if (spot === tone) return;
      spot = tone;
      syncHud(); redraw();
    }
    // outOfView are the shown state counts that the readout's box does not hold whole, along its length: across on a row,
    // down on a rail. Over the corners every count is in view. The attention count leads the readout, so it is in view
    // unless the owner scrolled past it, and the more cue counts states.
    function outOfView() {
      if (frameEl.classList.contains('radar-dock-over')) return [];
      var down = frameEl.classList.contains('radar-dock-side'), box = hud.getBoundingClientRect();
      return Array.prototype.filter.call(hud.children, function (item) {
        if (item.hidden || !item.classList.contains('radar-hud-item')) return false;
        var r = item.getBoundingClientRect();
        return down ? r.top < box.top - 0.5 || r.bottom > box.bottom + 0.5 : r.left < box.left - 0.5 || r.right > box.right + 0.5;
      });
    }
    // syncMore shows the more cue while a count is out of view and names how many: "+3", "3 more states". The cue takes
    // room from the readout when it shows, and goes only when every count fits beside it, so it does not flap. A count
    // out of view is transparent (radar-hud-out), so a count shows whole or not at all, and the cue counts it.
    function syncMore() {
      var out = moreOut();
      Array.prototype.forEach.call(hud.children, function (item) { item.classList.toggle('radar-hud-out', out.indexOf(item) >= 0); });
    }
    function moreOut() {
      var out = outOfView();
      if (!out.length && !more.hidden) {
        var had = root.document.activeElement === more;
        more.hidden = true; out = outOfView();
        if (had && !out.length) { var first = hud.querySelector('.radar-hud-item:not([hidden])') || actions.querySelector('button'); if (first) first.focus({ preventScroll: true }); }
      }
      if (out.length && more.hidden) { more.hidden = false; out = outOfView(); }
      if (!out.length) return out;
      setCount(moreCount, '+' + out.length);
      var label = out.length + (out.length === 1 ? ' more state' : ' more states');
      if (more.getAttribute('aria-label') !== label) { more.setAttribute('aria-label', label); more.title = label + ': show them'; }
      return out;
    }
    // showMoreStates scrolls the readout so that the first count out of view after those in view leads it, or back to
    // its start when the counts out of view are all before.
    function showMoreStates() {
      var down = frameEl.classList.contains('radar-dock-side'), box = hud.getBoundingClientRect();
      var next = outOfView().find(function (item) { var r = item.getBoundingClientRect(); return down ? r.bottom > box.bottom + 0.5 : r.right > box.right + 0.5; });
      var by = next ? (down ? next.getBoundingClientRect().top - box.top : next.getBoundingClientRect().left - box.left) : 0;
      if (down) hud.scrollTop = next ? hud.scrollTop + by : 0; else hud.scrollLeft = next ? hud.scrollLeft + by : 0;
      syncMore();
    }
    hud.addEventListener('scroll', function () { syncMore(); }, { passive: true });
    // A count the focus reaches comes wholly into view with its focus outline, the readout's padding inside its scroll box: the
    // browser scrolls a count that is partly in view no further than its edge, or not at all.
    hud.addEventListener('focusin', function (e) {
      var item = e.target;
      if (item.parentNode !== hud || frameEl.classList.contains('radar-dock-over')) return;
      var down = frameEl.classList.contains('radar-dock-side'), box = hud.getBoundingClientRect(), r = item.getBoundingClientRect();
      var pad = parseFloat(root.getComputedStyle(hud).paddingTop) || 0;
      if (down) {
        if (r.top < box.top + pad) hud.scrollTop -= box.top + pad - r.top;
        else if (r.bottom > box.bottom - pad) hud.scrollTop += r.bottom - box.bottom + pad;
      } else if (r.left < box.left + pad) hud.scrollLeft -= box.left + pad - r.left;
      else if (r.right > box.right - pad) hud.scrollLeft += r.right - box.right + pad;
      syncMore();
    });

    // --- chosen sessions and the composer's recipients ---

    // rowMarks are the marks each row shows, kept with it, so that a row that shows none costs nothing to check.
    var rowMarks = new WeakMap();
    // markRow shows a chosen row (or the row of a recipient of the open composer) with a check mark before its ID, and
    // ends the name of a chosen one with ", chosen".
    function markRow(row, id) {
      var on = chosen.has(id) || previewed.has(id), said = chosen.has(id), was = rowMarks.get(row) || { on: false, said: false };
      if (was.on === on && was.said === said) return;
      rowMarks.set(row, { on: on, said: said });
      var idNode = row.querySelector('.radar-item-id');
      var check = row.querySelector('.radar-item-check'), word = row.querySelector('.radar-item-chosen');
      if (on && !check) idNode.insertBefore(h('span', { class: 'radar-item-check', 'aria-hidden': 'true', text: '\u2713 ' }), idNode.firstChild);
      else if (!on && check) check.remove();
      if (said && !word) row.appendChild(h('span', { class: 'sr-only radar-item-chosen', text: ', chosen' }));
      else if (!said && word) word.remove();
    }

    // optionText is what an option says: the blip's text, that it is in a group, and that it is chosen.
    function optionText(b) {
      var g = groupOf[b.id];
      return (b.text || b.label) + (g ? ', in a group of ' + g.ids.length : '') + (chosen.has(b.id) ? ', chosen' : '');
    }
    // syncOption puts an option's text and checked state in its node, where they changed.
    var optionChecks = Object.create(null);
    function syncOption(b) {
      var o = optionNodes[b.id];
      if (!o) return;
      var text = optionText(b), checked = checkable ? String(chosen.has(b.id)) : '';
      if (optionTexts[b.id] !== text) { o.textContent = text; optionTexts[b.id] = text; }
      if (optionChecks[b.id] !== checked) {
        if (checked) o.setAttribute('aria-checked', checked); else o.removeAttribute('aria-checked');
        optionChecks[b.id] = checked;
      }
    }

    // syncMarks puts what is chosen into the listbox (aria-checked, and ", chosen" ending the text), the Items rows, the
    // Message sessions control (its badge and name) and the canvas.
    function syncMarks() {
      order.forEach(syncOption);
      Object.keys(itemRows).forEach(function (id) { markRow(itemRows[id], id); });
      syncGroupList();
      if (messageButton) {
        setCount(messageCount, chosen.size);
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

    // itemsScroll is where the owner scrolled the Items list, kept as it scrolls: reading it while the page has changed
    // would lay out the whole page.
    var itemsScroll = 0, itemsNote = h('p', { class: 'note', text: 'No items shown.' });
    itemsList.addEventListener('scroll', function () { itemsScroll = itemsList.scrollTop; }, { passive: true });
    function drawItems() {
      var scroll = itemsScroll;
      var focused = root.document.activeElement;
      var focusedId = focused && itemsList.contains(focused) ? focused.getAttribute('data-blip') : '';
      var keep = Object.create(null), sections = [];
      var groups = groupBlips(order, opts.itemGroups);
      groups.forEach(function (group) {
        var section = Array.from(itemsList.children).find(function (n) { return n.getAttribute('data-state') === group.key; });
        if (!section) section = h('section', { class: 'radar-item-group', 'data-state': group.key }, h('h3'));
        section.firstChild.textContent = group.name + ' · ' + group.blips.length;
        var want = [section.firstChild];
        group.blips.forEach(function (b) { want.push(itemRow(b)); keep[b.id] = true; });
        placeChildren(section, want);
        sections.push(section);
      });
      Object.keys(itemRows).forEach(function (id) {
        if (!keep[id]) { itemRows[id].remove(); delete itemRows[id]; delete rowSignatures[id]; }
      });
      placeChildren(itemsList, groups.length ? sections : [itemsNote]);
      // Setting the scroll lays out every row, so only a list the owner scrolled gets it back.
      if (scroll) itemsList.scrollTop = scroll;
      // The focus goes back to a row the update rebuilt or moved; that focus selects nothing (a row chosen with Shift
      // keeps the focus its press gave it, and is not pinned by the next update).
      if (focusedId && itemRows[focusedId] && root.document.activeElement !== itemRows[focusedId]) {
        refocusing = true;
        try { itemRows[focusedId].focus({ preventScroll: true }); } finally { refocusing = false; }
      }
      syncItemSelection();
    }
    // On the Sessions radar a click on a row with Shift, Ctrl or Cmd, or any click while the composer chooses, chooses
    // the session instead of pinning it. A row that is pressed with such a click is not pinned by the focus it takes; the
    // press ends with a mouse button's release, wherever it is, or a cancel, so a press dragged off its row leaves the next
    // focus selecting. A touch or pen takes the focus after its release, with the click, which ends the press then.
    var rowPress = false, refocusing = false;
    function endRowPress(e) { if (e.type === 'pointercancel' || e.pointerType === 'mouse') rowPress = false; }
    function choosingGesture(e) { return !!command && (e.shiftKey || e.ctrlKey || e.metaKey || command.isChoosing()); }
    function selectItem(e) {
      var row = e.target.closest('.radar-item');
      if (!row || !itemsList.contains(row) || hoverSkips(e, row, pinned, !panel.classList.contains('radar-panel-wide'))) return;
      if (e.type === 'focusin' && refocusing) return;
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
    root.addEventListener('pointerup', endRowPress, true);
    root.addEventListener('pointercancel', endRowPress, true);

    // nearest is the blip or group drawn nearest a point of the square within reach: {blip} or {group}, or null. A member
    // of a group is reached through its group. The points are where the view draws them, and the reach is on the screen.
    function nearest(x, y, reach) {
      var best = null, bestD = reach * reach;
      function at(st, found) {
        if (!st) return;
        if (st.x === undefined) return;
        var dx = vx(st.x) - x, dy = vy(st.y) - y, d = dx * dx + dy * dy;
        if (d <= bestD) { bestD = d; best = found; }
      }
      blips.forEach(function (b) { if (!groupOf[b.id]) at(state[b.id], { blip: b }); });
      groups.forEach(function (g) { at(gstate[g.id], { group: g }); });
      return best;
    }

    function local(e) {
      var rect = canvas.getBoundingClientRect();
      return { x: e.clientX - rect.left, y: e.clientY - rect.top };
    }

    function open(b) { if (b && opts.onOpen) opts.onOpen(b); else if (b && b.href) root.location.hash = b.href.replace(/^#/, ''); }

    // Hovering over a group with a mouse lists its members, whether or not a blip is pinned.
    canvas.addEventListener('pointermove', function (e) {
      if (e.pointerType !== 'mouse' || (drag && drag.moved)) return;
      var p = local(e), hit = nearest(p.x, p.y, 14), gid = hit && hit.group ? hit.group.id : '';
      canvas.style.cursor = hit ? 'pointer' : zoomed() ? 'grab' : '';
      if (gid !== hoverGroup) { hoverGroup = gid; syncGroupList(); redraw(); }
      if (pinned) return;
      var id = hit && hit.blip ? hit.blip.id : '';
      if (id !== hover) { hover = id; select(id, false); }
    });
    canvas.addEventListener('pointerleave', function (e) {
      if (e.pointerType !== 'mouse') return;
      if (hoverGroup && !groupList.contains(e.relatedTarget)) { hoverGroup = ''; syncGroupList(); redraw(); }
      if (pinned) return;
      hover = ''; select('', false);
    });
    // A click pins the card on mouse and touch alike. Only Open or Enter opens the selected blip. A click or tap on a group
    // opens its list.
    canvas.addEventListener('click', function (e) {
      // The click that ends a drag or a pinch selects nothing, and takes back the blip the press's focus selected.
      if (dragged) { dragged = false; if (focusPick && active === focusPick) select('', true); return; }
      var p = local(e);
      var touch = touchMode;
      var hit = nearest(p.x, p.y, touch ? 24 : 14), b = hit && hit.blip;
      if (hit && hit.group) {
        // The press put the focus on the scope, which selected its first blip: a click on a group selects nothing.
        if (focusPick && active === focusPick) select('', true);
        openList(hit.group.id); return;
      }
      if (command && (e.shiftKey || e.ctrlKey || e.metaKey)) { if (b) command.onToggle(b.id); return; }
      if (command && command.isChoosing() && b) { command.onToggle(b.id); return; }
      openGroup = '';
      select(b ? b.id : '', true);
    });
    canvas.addEventListener('pointerdown', function (e) { touchMode = e.pointerType !== 'mouse'; focusPick = ''; });

    // Pan and pinch ("Zoom and pan"). A press that moves more than 4 px (8 px for a touch) on a zoomed scope drags it, the
    // mouse or one finger, and the click that ends it selects nothing; a press that does not move selects as ever. Two
    // fingers pinch: the zoom follows the fingers' spread about their middle, which pans with them. The view is kept when
    // the gesture ends. pointers holds the presses on the canvas, drag the one press that may drag, pinch the two-finger
    // gesture, and dragged says that the press that ends has moved the view.
    var pointers = new Map(), drag = null, pinch = null, dragged = false;
    function pinchOf() {
      var ps = Array.from(pointers.values()), a = ps[0], b = ps[1];
      return { d: Math.max(1, Math.hypot(a.x - b.x, a.y - b.y)), x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 };
    }
    canvas.addEventListener('pointerdown', function (e) {
      if (e.pointerType === 'mouse' && e.button !== 0) return;
      var p = local(e);
      pointers.set(e.pointerId, p);
      if (pointers.size === 1) { dragged = false; drag = { id: e.pointerId, x: p.x, y: p.y, view: view, moved: false }; pinch = null; }
      else if (pointers.size === 2) { drag = null; dragged = true; var q = pinchOf(); pinch = { d: q.d, x: q.x, y: q.y, view: view }; }
    });
    canvas.addEventListener('pointermove', function (e) {
      if (!pointers.has(e.pointerId)) return;
      var p = local(e);
      pointers.set(e.pointerId, p);
      if (pinch && pointers.size >= 2) {
        var q = pinchOf(), v = zoomAbout(pinch.view, W, pinch.view.z * q.d / pinch.d, pinch.x, pinch.y);
        setView({ z: v.z, x: v.x + q.x - pinch.x, y: v.y + q.y - pinch.y }, false);
        return;
      }
      if (!drag || drag.id !== e.pointerId || !zoomed()) return;
      var dx = p.x - drag.x, dy = p.y - drag.y;
      if (!drag.moved) {
        if (Math.hypot(dx, dy) < (e.pointerType === 'mouse' ? 4 : 8)) return;
        drag.moved = true; dragged = true;
        try { canvas.setPointerCapture(e.pointerId); } catch (err) { /* gone */ }
        canvas.style.cursor = 'grabbing';
        if (hover && !pinned) { hover = ''; select('', false); }
      }
      setView({ z: drag.view.z, x: drag.view.x + dx, y: drag.view.y + dy }, false);
    });
    function endPress(e) {
      if (!pointers.delete(e.pointerId)) return;
      if (drag && drag.id === e.pointerId) { if (drag.moved) { saveView(); canvas.style.cursor = zoomed() ? 'grab' : ''; } drag = null; }
      if (pinch && pointers.size < 2) { pinch = null; saveView(); }
      if (e.type === 'pointercancel') dragged = false;
    }
    canvas.addEventListener('pointerup', endPress);
    canvas.addEventListener('pointercancel', endPress);
    // The wheel zooms only with Ctrl or Cmd (a trackpad's pinch sends that), about the pointer; without them it scrolls
    // the page as ever.
    canvas.addEventListener('wheel', function (e) {
      if (!e.ctrlKey && !e.metaKey) return;
      e.preventDefault();
      if (!W) return;
      var p = local(e), dy = e.deltaMode === 1 ? e.deltaY * 16 : e.deltaMode === 2 ? e.deltaY * W : e.deltaY;
      setView(zoomAbout(view, W, view.z * Math.exp(-dy / 200), p.x, p.y));
    }, { passive: false });

    box.addEventListener('keydown', function (e) {
      if (!e.metaKey && !e.ctrlKey && !e.altKey) {
        if (e.key.toLowerCase() === 't') { e.preventDefault(); toggleToolbar(); return; }
        if (e.key.toLowerCase() === 'f') { e.preventDefault(); toggleFull(); return; }
        if (command && e.key.toLowerCase() === 'm') { e.preventDefault(); command.onMessage(); return; }
        // + (or =) and − zoom a step about the centre, 0 fits the radar.
        if (e.key === '+' || e.key === '=') { e.preventDefault(); zoomBy(1); return; }
        if (e.key === '-' || e.key === '_' || e.key === '\u2212') { e.preventDefault(); zoomBy(-1); return; }
        if (e.key === '0') { e.preventDefault(); setView({ z: 1, x: 0, y: 0 }); return; }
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
        // Escape ends a spotlight before it clears the selection.
        case 'Escape':
          if (spot) { e.preventDefault(); setSpot(''); } else if (active || openGroup) { e.preventDefault(); openGroup = ''; select('', true); }
          return;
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
    // focusPick is the blip the focus selected, when it came to the scope with nothing selected.
    var focusPick = '';
    // The blip the focus selects does not pan a zoomed view: the press that focused the scope may start a drag.
    var focusing = false;
    box.addEventListener('focus', function () { if (!active && order.length && !touchMode) { focusing = true; select(order[0].id, true); focusing = false; focusPick = active; } });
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
      setMoons();
      // The drawing's order, by rank (drawRank), and the coordinators, which the labels name first.
      var ranks = [[], [], [], [], [], []];
      stations = new Set();
      blips.forEach(function (b) { ranks[drawRank(b)].push(b); if (blipKind(b) === 'station') stations.add(b.id); });
      drawOrder = Array.prototype.concat.apply([], ranks);
      Object.keys(state).forEach(function (id) { if (!byId[id]) delete state[id]; });
      Object.keys(labelMetrics).forEach(function (id) { if (!byId[id]) delete labelMetrics[id]; });
      // The keyboard's order: sector by sector, clockwise, and outside in within a sector.
      var secIndex = {};
      secs.forEach(function (s, i) { secIndex[s.key] = i; });
      order = blips.slice().sort(function (a, b) { return secIndex[a.sector] - secIndex[b.sector] || a.angle - b.angle; });
      U.clear(options);
      optionNodes = Object.create(null); optionTexts = Object.create(null); optionChecks = Object.create(null);
      order.forEach(function (b) {
        b.optionId = optionId(b);
        optionTexts[b.id] = optionText(b); optionChecks[b.id] = '';
        optionNodes[b.id] = h('div', { id: b.optionId, role: 'option', 'aria-selected': b.id === active ? 'true' : 'false', class: 'sr-only', text: optionTexts[b.id] });
        options.appendChild(optionNodes[b.id]);
      });
      if (active && !byId[active]) { active = ''; pinned = false; }
      if (hover && !byId[hover]) hover = '';
      if (active) box.setAttribute('aria-activedescendant', byId[active].optionId); else box.removeAttribute('aria-activedescendant');
      caption.textContent = text || '';
      var hd = environment && environment.head || { title: blips.length + ' shown', sub: '' };
      setCount(headTitle, hd.title); setCount(headSub, hd.sub); headSub.hidden = !hd.sub;
      var action = environment && environment.headAction || null;
      if (action ? headAction.firstChild !== action || headAction.childNodes.length !== 1 : headAction.firstChild) {
        U.clear(headAction);
        if (action) headAction.appendChild(action);
      }
      headAction.hidden = !action || !!action.hidden;
      sectorText.setAttribute('aria-label', environment && environment.sectorLabel || 'Machine sectors');
      U.clear(sectorText);
      secs.forEach(function (sector) { if (sector.description) sectorText.appendChild(h('li', { text: sector.description })); });
      box.title = secs.map(function (sector) { return sector.description; }).filter(Boolean).join(' · ');
      empty.classList.toggle('hidden', blips.length > 0);
      box.setAttribute('aria-label', (opts.label || 'Radar') + (blips.length ? '' : ': ' + (opts.empty || 'nothing to show')));
      readColours();
      if (changedSecs || !W) { W = 0; }
      if (box.isConnected) { if (!resize()) arrange(dataNow); if (changedSecs) drawStatic(); }
      refreshGroups();
      syncHud();
      drawItems(); showCard(); drawAttention(); syncConversation(); syncMarks();
      if (!running) resume();
    }

    // While a text field of the panel has the focus the frame keeps its layout, whatever a phone's keyboard does to the
    // viewport's height, and lays out again when the field loses the focus, once the event that took the focus has run its
    // course: a tap takes the focus on its press and clicks in the same task, so the frame keeps its layout until the click
    // has landed on what the finger touched. A focused field scrolls into view on a coarse pointer.
    function isTextField(el) {
      return !!el && (el.tagName === 'TEXTAREA' || (el.tagName === 'INPUT' && !/^(checkbox|radio|button|submit|reset|file|range|color|image|hidden)$/.test(el.type)));
    }
    var release = 0;
    panel.addEventListener('focusin', function (e) {
      if (!isTextField(e.target)) return;
      typing = true;
      if (release) { root.clearTimeout(release); release = 0; }
      if (root.matchMedia && root.matchMedia('(pointer: coarse)').matches) {
        root.setTimeout(function () { if (root.document.activeElement === e.target) e.target.scrollIntoView({ block: 'nearest' }); }, 120);
      }
    });
    panel.addEventListener('focusout', function (e) {
      if (!typing || release || (panel.contains(e.relatedTarget) && isTextField(e.relatedTarget))) return;
      release = root.setTimeout(function () { release = 0; typing = false; onResize(); }, 0);
    });

    var ro = root.ResizeObserver ? new root.ResizeObserver(function () { if (resize()) redraw(); }) : null;
    if (ro) { ro.observe(frameEl); ro.observe(node); ro.observe(toolbarControls); ro.observe(head); }
    function onResize() { if (resize()) redraw(); }
    // The frame lays out again when its top moves within the page, as well as when its own size changes: content above
    // it changes height (a loading placeholder replaced by the page, a banner shown or removed, a page head that wraps).
    // Scrolling moves the frame in the window and not in the page, so it prompts nothing. A ResizeObserver watches
    // what lies above the frame, which is its own previous siblings and those of each of its ancestors, and the page's
    // body; a MutationObserver watches the ancestors' children, for what is inserted or removed above. Either only asks
    // for a check by the next animation frame, which compares the frame's top in the page with that of its last layout.
    var topRO = root.ResizeObserver ? new root.ResizeObserver(askRefit) : null;
    var topMO = root.MutationObserver ? new root.MutationObserver(function () { watchAbove(); askRefit(); }) : null;
    var refitAsked = false;
    function askRefit() {
      if (refitAsked || stopped) return;
      refitAsked = true;
      root.requestAnimationFrame(function () {
        refitAsked = false;
        if (stopped || !frameEl.isConnected) return;
        var top = frameEl.getBoundingClientRect().top + (root.scrollY || 0);
        if (pageTop === null || Math.abs(top - pageTop) >= 0.5) onResize();
      });
    }
    function watchAbove() {
      if (topRO) topRO.disconnect();
      if (topMO) topMO.disconnect();
      // Full screen lifts the frame under <body> at the window's top, where nothing above it can move it.
      if (stopped || !frameEl.isConnected || isFull()) return;
      var body = root.document.body;
      for (var el = frameEl; el && el !== body && el.parentNode; el = el.parentNode) {
        if (topMO && el.parentNode.nodeType === 1) topMO.observe(el.parentNode, { childList: true });
        if (topRO) for (var sibling = el.previousElementSibling; sibling; sibling = sibling.previousElementSibling) topRO.observe(sibling);
      }
      if (topRO && body) topRO.observe(body);
    }
    function onFonts() { labelMetrics = Object.create(null); glyphCache = Object.create(null); if (W) drawStatic(); redraw(); syncMore(); }
    var fonts = root.document.fonts;
    if (fonts && fonts.addEventListener) fonts.addEventListener('loadingdone', onFonts);
    root.addEventListener('resize', onResize);
    root.addEventListener('scroll', fitToolbar, { passive: true });
    if (root.visualViewport) root.visualViewport.addEventListener('resize', onResize);
    var io = root.IntersectionObserver ? new root.IntersectionObserver(function (es) { visible = es[es.length - 1].isIntersecting; if (visible) resume(); else pause(); }) : null;
    if (io) io.observe(box);
    function onVisibility() { if (root.document.hidden) pause(); else resume(); syncConversation(); }
    function onMotion() { pause(); state = {}; gstate = Object.create(null); resume(); }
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
      // The page scrolls for an immersive frame again, as when it comes back to the immersive size.
      attached: function () { suspended = false; immersed = false; W = 0; resize(); watchAbove(); resume(); syncConversation(); },
      // suspend ends what the panel keeps running (the conversation's reads) while the radar is not on its page.
      suspend: function () { suspended = true; syncConversation(); },
      setOwnerItems: setOwnerItems,
      setMarks: setMarks, setComposer: setComposer, announce: announce, leaveFull: leaveFull,
      // position answers where a blip is drawn: {x, y, reach} in CSS pixels of the canvas, under the view, or null.
      position: function (id) {
        var st = state[id];
        return st && W && byId[id] ? { x: vx(st.x), y: vy(st.y), reach: st.reach || blipReach(byId[id], blips.length > 300), group: groupOf[id] ? groupOf[id].id : '' } : null;
      },
      // groups answers the groups drawn: {id, x, y, reach, ids (its members), name, tone} in CSS pixels of the canvas.
      groups: function () {
        return groups.map(function (g) { var st = gstate[g.id] || {}; return { id: g.id, x: st.x === undefined ? st.x : vx(st.x), y: st.y === undefined ? st.y : vy(st.y), reach: st.reach || g.size, ids: g.ids.slice(), name: g.name, tone: g.blip.tone }; });
      },
      // view answers the view: {z, x, y} ("Zoom and pan").
      view: function () { return { z: view.z, x: view.x, y: view.y }; },
      // placements answers how many times the places have been worked out.
      placements: function () { return placements; },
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
        root.removeEventListener('pointerup', endRowPress, true);
        root.removeEventListener('pointercancel', endRowPress, true);
        if (ro) ro.disconnect();
        if (topRO) topRO.disconnect();
        if (topMO) topMO.disconnect();
        if (io) io.disconnect();
        if (attentionIO) attentionIO.disconnect();
        root.document.removeEventListener('visibilitychange', onVisibility);
        if (reduce.removeEventListener) reduce.removeEventListener('change', onMotion);
        if (scheme && scheme.removeEventListener) scheme.removeEventListener('change', onScheme);
      },
    };
  }

  function itemSignature(b) {
    return JSON.stringify([b.label, b.title || b.sub || '', b.progress, b.marks || [], b.markLabels || []]);
  }

  var Radar = {
    providerMark: providerMark, itemSignature: itemSignature, countWords: countWords, panelHead: panelHead, sessionAttention: sessionAttention, inboxRows: inboxRows, guardRows: guardRows,
    attentionLabel: attentionLabel, attentionState: attentionState, ATTENTION_CAP: ATTENTION_CAP, attentionList: attentionList, attentionGlyph: attentionGlyph, attentionSignature: attentionSignature,
    roleInfo: roleInfo, teamColor: teamColor, contextFill: contextFill, sessionActions: sessionActions, RADIO_MS: RADIO_MS, radioTransmission: radioTransmission, teamLinks: teamLinks, machineRunway: machineRunway, fairShares: fairShares, sectorNames: sectorNames, sectorDescription: sectorDescription, sessionBucket: sessionBucket, sweepLight: sweepLight, SWEEP_TAIL: SWEEP_TAIL, SCOPE_INK: SCOPE_INK, SCOPE_LINES: SCOPE_LINES, RING: RING, DRIFT_HALF_MS: DRIFT_HALF_MS, hash32: hash32, steps: steps, band: band, finished: finished,
    sessionRadius: sessionRadius, sessionDrifts: sessionDrifts, sessionTone: sessionTone, itemRadius: itemRadius, itemTone: itemTone,
    fitLabel: fitLabel, glyphWidths: glyphWidths, arcGlyphs: arcGlyphs, glyphBox: glyphBox, layoutHeight: layoutHeight, layoutFrame: layoutFrame, drawerSpan: drawerSpan, optionsSpan: optionsSpan, barModel: barModel, railHolds: railHolds, cornerRects: cornerRects, cornersHold: cornersHold, rimOf: rimOf, barThickness: barThickness, BAR_RETURN: BAR_RETURN,
    READOUT: READOUT, readoutNames: readoutNames, spotlit: spotlit, lightSet: lightSet, lightIndex: lightIndex, BAR_OVER: BAR_OVER, blipKind: blipKind, blipSize: blipSize, blipReach: blipReach, drawBlip: drawBlip, orbit: orbitOf, GAP: GAP, moonPoints: moonPoints, MOON_SIZE: MOON_SIZE, MAX_MOONS: MAX_MOONS,
    ZOOM_STEPS: ZOOM_STEPS, ZOOM_MAX: ZOOM_MAX, GROUP_HYSTERESIS: GROUP_HYSTERESIS, placementZoom: placementZoom, clampView: clampView, zoomStep: zoomStep, zoomAbout: zoomAbout, viewPoint: viewPoint, scopePoint: scopePoint, zoomModel: zoomModel, zoomRect: zoomRect, zoomPlace: zoomPlace,
    rankLabels: rankLabels, extentOf: extentOf, glyphScale: glyphScale, glyph: glyph, spread: spread, sectors: sectors, angleIn: angleIn, machineSectors: machineSectors, projectSectors: projectSectors, streamSectors: streamSectors, displayPrefs: displayPrefs, hoverSkips: hoverSkips, groupBlips: groupBlips, scope: scope,
  };
  if (typeof module !== 'undefined' && module.exports) module.exports = Radar; else root.LabRadar = Radar;
})(typeof window !== 'undefined' ? window : globalThis);
