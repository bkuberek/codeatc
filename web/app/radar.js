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
  // a screen reader hears), card() (the node the card shows), href}. It answers {node, update, stop}.
  function scope(opts) {
    var U = root.LabUtil;
    var h = U.h;
    opts = opts || {};
    var reduce = root.matchMedia ? root.matchMedia('(prefers-reduced-motion: reduce)') : { matches: true, addEventListener: function () {} };
    var canvas = h('canvas', { 'aria-hidden': 'true' });
    var card = h('div', { class: 'radar-card hidden', 'aria-hidden': 'true' });
    var options = h('div', { class: 'radar-options' });
    var box = h('div', {
      class: 'radar-scope', tabindex: '0', role: 'listbox', 'aria-label': opts.label || 'Radar',
      'aria-roledescription': 'radar', 'aria-describedby': null,
    }, canvas, options, card);
    var empty = h('p', { class: 'radar-empty hidden', text: opts.empty || 'Nothing to show.' });
    var caption = h('figcaption', { class: 'radar-caption' });
    // Full screen: the frame takes the whole screen through the Fullscreen API, or, where a browser offers it only to
    // video (iOS Safari), covers the window. The button, F on the scope, and Escape (or the browser's own exit) leave it.
    var fullButton = h('button', { class: 'radar-full', type: 'button' });
    var frameEl = h('div', { class: 'radar-frame' }, box, empty, fullButton);
    var node = h('figure', { class: 'radar' }, frameEl, caption);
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
    var active = '', hover = '', touchMode = false;
    var running = false, raf = 0, last = 0, stopped = false, visible = true, dataNow = Date.now(), shown = false;
    var col = {};

    function readColours() {
      Object.keys(TONE_VAR).forEach(function (k) { col[k] = cssVar(TONE_VAR[k], '#8d9bb8'); });
      col.ring = '#1d2a44'; col.ring2 = '#26344f'; col.label = cssVar('--ink-300', '#8d9bb8'); col.text = '#e8edf7';
      col.tower = cssVar('--beacon-400', '#ffb547'); col.sweep = cssVar('--radar-400', '#4de3c1');
    }

    // --- geometry ---

    function px(r) { return T + r * (R - T); }
    function resize() {
      var rect = box.getBoundingClientRect();
      var w = Math.round(rect.width);
      if (!w || (w === W && dpr === Math.min(2, root.devicePixelRatio || 1))) return false;
      W = w; dpr = Math.min(2, root.devicePixelRatio || 1);
      [canvas, bg].forEach(function (c) { c.width = Math.round(W * dpr); c.height = Math.round(W * dpr); });
      canvas.style.width = W + 'px'; canvas.style.height = W + 'px';
      C = W / 2; R = C - (W < 420 ? 20 : 26); T = Math.max(10, R * 0.05);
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
      // Each sector's name sits outside the ring at its middle, along the ring as a bearing is, so that a long name
      // takes no more room at the sides than at the top; names in the lower half turn to read left to right.
      g.font = '500 ' + (W < 420 ? 9.5 : 11) + 'px "JetBrains Mono Variable", ui-monospace, monospace';
      g.textBaseline = 'middle'; g.textAlign = 'center'; g.fillStyle = col.label;
      secs.forEach(function (s) {
        var at = R + (W < 420 ? 10 : 13);
        var name = s.name || String(s.key);
        var room = Math.min(s.width * at - 16, W * 0.6);
        while (name.length > 3 && g.measureText(name).width > room) name = name.slice(0, -2) + '…';
        var turn = s.mid + Math.PI / 2;
        if (Math.sin(s.mid) > 0.01) turn -= Math.PI;
        g.save();
        g.translate(C + Math.cos(s.mid) * at, C + Math.sin(s.mid) * at);
        g.rotate(turn);
        g.fillText(name, 0, 0);
        g.restore();
      });
    }

    // --- motion ---

    function target(b, now) {
      var r = typeof b.r === 'function' ? b.r(b.drift && !reduce.matches ? now : dataNow) : b.r;
      return Math.max(0, Math.min(1, r));
    }

    function baseAlpha(b) { return b.tone === 'ended' ? 0.45 : b.tone === 'faint' ? 0.55 : b.tone === 'done' ? 0.4 : 1; }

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
      if (moving && ctx.createConicGradient) {
        var trail = 1.1;
        var g = ctx.createConicGradient(sweep - trail, C, C);
        g.addColorStop(0, 'rgba(77,227,193,0)');
        g.addColorStop(trail / TAU, 'rgba(77,227,193,.2)');
        g.addColorStop(trail / TAU + 0.0001, 'rgba(77,227,193,0)');
        ctx.fillStyle = g;
        ctx.beginPath(); ctx.moveTo(C, C); ctx.arc(C, C, R, sweep - trail, sweep); ctx.closePath(); ctx.fill();
        ctx.strokeStyle = col.sweep; ctx.globalAlpha = 0.8; ctx.lineWidth = 1.5;
        ctx.beginPath(); ctx.moveTo(C, C); ctx.lineTo(C + Math.cos(sweep) * R, C + Math.sin(sweep) * R); ctx.stroke();
        ctx.globalAlpha = 1;
      }
      // the tower
      ctx.fillStyle = col.tower; ctx.beginPath(); ctx.arc(C, C, 4, 0, TAU); ctx.fill();
      ctx.strokeStyle = col.tower; ctx.globalAlpha = 0.35; ctx.lineWidth = 1; ctx.beginPath(); ctx.arc(C, C, T, 0, TAU); ctx.stroke();
      ctx.globalAlpha = 1;

      var many = blips.length > 300;
      var lit = activeId();
      blips.forEach(function (b) {
        var st = state[b.id];
        if (!st) return;
        var a = Math.atan2(st.y - C, st.x - C);
        var behind = ((sweep - a) % TAU + TAU) % TAU;
        var glow = moving ? 0.72 + 0.28 * Math.max(0, 1 - behind / 2.4) : 1;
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
          ctx.beginPath(); ctx.arc(st.x, st.y, size + (b.shape === 'diamond' ? 4 : 3), 0, TAU); ctx.stroke();
        }
        ctx.fillStyle = c; shape(b, st.x, st.y, size); ctx.fill();
        (b.marks || []).slice(0, 3).forEach(function (m, i) {
          ctx.fillStyle = m; ctx.globalAlpha = st.al;
          ctx.beginPath(); ctx.arc(st.x + size + 3 + i * 5, st.y - size - 2, 2.2, 0, TAU); ctx.fill();
        });
        if (b.id === lit) {
          ctx.globalAlpha = 1; ctx.strokeStyle = '#ffffff'; ctx.lineWidth = 1.5;
          ctx.beginPath(); ctx.arc(st.x, st.y, size + 8, 0, TAU); ctx.stroke();
        }
      });
      ctx.globalAlpha = 1;
      drawLabels(lit);
    }

    // drawLabels writes the label and sub-line of as many blips as there is room for, the selected one first, then
    // those that need a person, then the busiest; a label that would cover another is left out.
    function drawLabels(lit) {
      var max = W < 420 ? 5 : W < 720 ? 10 : blips.length > 300 ? 14 : 22;
      var ranked = blips.filter(function (b) { return b.label && state[b.id]; }).sort(function (a, b) {
        if (a.id === lit) return -1;
        if (b.id === lit) return 1;
        return (LABEL_ORDER[a.tone] || 9) - (LABEL_ORDER[b.tone] || 9) || (a.rank || 0) - (b.rank || 0);
      });
      var boxes = [];
      var big = W < 420 ? 10 : 11;
      ctx.textBaseline = 'middle';
      for (var i = 0; i < ranked.length && boxes.length < max; i++) {
        var b = ranked[i], st = state[b.id];
        if (st.al < 0.3 && b.id !== lit) continue;
        ctx.font = '600 ' + big + 'px "JetBrains Mono Variable", ui-monospace, monospace';
        var tw = ctx.measureText(b.label).width;
        ctx.font = '500 ' + (big - 1) + 'px "JetBrains Mono Variable", ui-monospace, monospace';
        var sw = b.sub ? ctx.measureText(b.sub).width : 0;
        var w = Math.max(tw, sw), hgt = b.sub ? 26 : 14;
        var left = st.x + 12 + w > W - 4;
        var bx = { x: left ? st.x - 12 - w : st.x + 12, y: st.y - hgt / 2, w: w, h: hgt };
        var hits = boxes.some(function (o) { return bx.x < o.x + o.w + 6 && o.x < bx.x + bx.w + 6 && bx.y < o.y + o.h + 2 && o.y < bx.y + bx.h + 2; });
        if (hits && b.id !== lit) continue;
        boxes.push(bx);
        ctx.globalAlpha = Math.max(0.75, st.al);
        ctx.textAlign = 'left';
        ctx.font = '600 ' + big + 'px "JetBrains Mono Variable", ui-monospace, monospace';
        ctx.fillStyle = col.text; ctx.fillText(b.label, bx.x, b.sub ? st.y - 6 : st.y);
        if (b.sub) {
          ctx.font = '500 ' + (big - 1) + 'px "JetBrains Mono Variable", ui-monospace, monospace';
          ctx.fillStyle = col.label; ctx.fillText(b.sub, bx.x, st.y + 7);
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
      placeCard();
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
        placeCard();
      }
    }
    function redraw() { if (running) return; still(); }

    // --- selection, the card and the keyboard ---

    function activeId() { return hover || active; }
    function optionId(b) { return 'radar-opt-' + hash32(b.id).toString(36) + '-' + order.indexOf(b); }

    function select(id, fromKeyboard) {
      active = id || '';
      var b = byId[active];
      if (b) {
        box.setAttribute('aria-activedescendant', b.optionId);
        options.querySelectorAll('[aria-selected="true"]').forEach(function (o) { o.setAttribute('aria-selected', 'false'); });
        var o = root.document.getElementById(b.optionId);
        if (o) o.setAttribute('aria-selected', 'true');
      } else {
        box.removeAttribute('aria-activedescendant');
      }
      if (fromKeyboard) hover = '';
      showCard();
      redraw();
    }

    function showCard() {
      var b = byId[activeId()];
      U.clear(card);
      if (!b || !b.card) { card.classList.add('hidden'); return; }
      card.appendChild(b.card());
      if (b.href) card.appendChild(h('a', { class: 'btn small radar-open', href: b.href, tabindex: '-1', text: 'Open' }));
      card.classList.remove('hidden');
      placeCard();
    }

    // placeCard keeps the card beside its blip and inside the scope; on a narrow scope it sits along the bottom.
    function placeCard() {
      if (card.classList.contains('hidden')) return;
      var b = byId[activeId()], st = b && state[b.id];
      if (!st) return;
      // A narrow scope docks the card along its top or its bottom, whichever is away from the blip.
      var docked = W < 520;
      card.classList.toggle('docked', docked);
      card.classList.toggle('dock-top', docked && st.y > C);
      if (docked) { card.style.left = ''; card.style.top = ''; return; }
      var cw = card.offsetWidth, ch = card.offsetHeight;
      var x = st.x + 16, y = st.y - ch / 2;
      if (x + cw > W - 8) x = st.x - 16 - cw;
      y = Math.max(8, Math.min(W - ch - 8, y));
      x = Math.max(8, x);
      card.style.left = Math.round(x) + 'px'; card.style.top = Math.round(y) + 'px';
    }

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
      if (e.pointerType !== 'mouse') return;
      var p = local(e), b = nearest(p.x, p.y, 14);
      var id = b ? b.id : '';
      canvas.style.cursor = b ? 'pointer' : '';
      if (id !== hover) { hover = id; showCard(); redraw(); }
    });
    canvas.addEventListener('pointerleave', function (e) {
      if (e.pointerType !== 'mouse' || !hover) return;
      hover = ''; showCard(); redraw();
    });
    // A mouse opens the session it clicks; a touch selects first, and the card's Open opens it.
    canvas.addEventListener('click', function (e) {
      var p = local(e);
      var touch = touchMode;
      var b = nearest(p.x, p.y, touch ? 24 : 14);
      if (!touch && b) { open(b); return; }
      if (touch && b && b.id === active) { open(b); return; }
      select(b ? b.id : '', false);
    });
    canvas.addEventListener('pointerdown', function (e) { touchMode = e.pointerType !== 'mouse'; });

    box.addEventListener('keydown', function (e) {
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
        case 'Enter': case ' ': if (byId[active]) { e.preventDefault(); pressed = active; } return;
        case 'Escape': if (active) { e.preventDefault(); select('', true); } return;
        case 'f': case 'F': if (!e.metaKey && !e.ctrlKey && !e.altKey) { e.preventDefault(); toggleFull(); } return;
        default: return;
      }
      e.preventDefault();
      select(next.id, true);
    });
    var pressed = '';
    box.addEventListener('keyup', function (e) {
      if ((e.key === 'Enter' || e.key === ' ') && pressed && pressed === active && byId[pressed]) { e.preventDefault(); var b = byId[pressed]; pressed = ''; open(b); }
      else pressed = '';
    });
    box.addEventListener('focus', function () { if (!active && order.length && !touchMode) select(order[0].id, true); });
    box.addEventListener('blur', function () { if (!hover && active && !touchMode) { active = ''; box.removeAttribute('aria-activedescendant'); showCard(); redraw(); } });

    // --- updates ---

    function update(list, sectorList, text) {
      dataNow = Date.now();
      var keyed = {};
      var newSecs = sectors(sectorList.map(function (s) { return s.key; }));
      newSecs.forEach(function (s, i) { s.name = sectorList[i].name; s.count = sectorList[i].count; keyed[s.key] = s; });
      var changedSecs = JSON.stringify(newSecs.map(function (s) { return [s.key, s.name]; })) !== JSON.stringify(secs.map(function (s) { return [s.key, s.name]; }));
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
      if (active && !byId[active]) active = '';
      if (hover && !byId[hover]) hover = '';
      if (active) box.setAttribute('aria-activedescendant', byId[active].optionId); else box.removeAttribute('aria-activedescendant');
      caption.textContent = text || '';
      empty.classList.toggle('hidden', blips.length > 0);
      box.setAttribute('aria-label', (opts.label || 'Radar') + (blips.length ? '' : ': ' + (opts.empty || 'nothing to show')));
      readColours();
      if (changedSecs || !W) { W = 0; }
      if (box.isConnected) { resize(); if (changedSecs) drawStatic(); }
      if (activeId()) showCard();
      if (!running) resume();
    }

    var ro = root.ResizeObserver ? new root.ResizeObserver(function () { if (resize()) redraw(); }) : null;
    if (ro) ro.observe(box);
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
      // attached tells the radar that its node is in the page again, after a view put it back.
      attached: function () { W = 0; resize(); resume(); },
      stop: function () {
        stopped = true; pause();
        if (isFull()) { if (root.document.fullscreenElement === frameEl && root.document.exitFullscreen) root.document.exitFullscreen().catch(function () {}); setFull(false); }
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
    RING: RING, DRIFT_HALF_MS: DRIFT_HALF_MS, hash32: hash32, steps: steps, band: band, finished: finished,
    sessionRadius: sessionRadius, sessionDrifts: sessionDrifts, sessionTone: sessionTone, itemRadius: itemRadius, itemTone: itemTone,
    sectors: sectors, angleIn: angleIn, machineSectors: machineSectors, scope: scope,
  };
  if (typeof module !== 'undefined' && module.exports) module.exports = Radar; else root.LabRadar = Radar;
})(typeof window !== 'undefined' ? window : globalThis);
