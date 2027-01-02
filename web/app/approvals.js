// The Approvals page (owner-requests.md, "The Approvals page"; proposal 0016, slice S2): the queue beside the decision.
// On a desk (1024 px and wider) one frame holds the queue at the left and the open decision at the right, whose answer
// sits in a footer that never scrolls away; on a narrower screen the queue is the page and a row opens the decision as
// its own page (#/approvals/<id>). The queue has three tabs (Waiting on you, On coordinators, Decided: the last 7 days)
// and the kind chips (All, Decisions, Approvals, Checks), and is sorted by expiry, soonest first. A launch approval is a
// decision like a request: the launch is its question, the prompt its detail, Approve and Deny its options.
//
// The first half is the logic that node tests (the entries, the tabs, the order, the expiry, the lines of the head and
// the footer, the answer the asker receives, the keys); the second draws the page. Text from a request goes into the
// page as text, or through markdown.js, never as markup.
(function (root) {
  'use strict';

  var HOUR = 3600000;
  var SOON = 6 * HOUR;
  var DECIDED_DAYS = 7;
  var MAX_KEYS = 6;
  var MINUTE = 60000;
  var NOT_FOUND = 'Not found. It may already have been answered, or the console does not know it.';
  var PAGE = 500;   // requests per read; the page follows the cursor to the end
  var KIND_LABEL = { decision: 'Decision', approval: 'Approval', check: 'Check', launch: 'Launch' };
  // TABS: [key, the desk's label, the phone's label].
  var TABS = [['owner', 'Waiting on you', 'For you'], ['coordinator', 'On coordinators', 'Coordinators'], ['decided', 'Decided', 'Decided']];
  var KINDS = [['all', 'All'], ['decision', 'Decisions'], ['approval', 'Approvals'], ['check', 'Checks']];
  var PROVIDER_NAME = { claude: 'Claude Code', codex: 'Codex' };
  var LAUNCH_OPTIONS = ['Approve', 'Deny'];

  function tabOf(state) { return state === 'at_owner' ? 'owner' : state === 'at_coordinator' ? 'coordinator' : 'decided'; }
  function isOpen(e) { return !!e && (e.state === 'at_owner' || e.state === 'at_coordinator'); }
  function providerName(p) { return PROVIDER_NAME[p] || p || ''; }

  // fromRequest is an owner request as an entry of the queue.
  function fromRequest(r) {
    return {
      id: r.id, source: 'request', kind: r.kind, state: r.state, tab: tabOf(r.state), project_id: r.project_id || '', project: r.project || '',
      item: r.item || '', question: r.question || '', detail: r.detail || '', asker: r.asker || {}, coordinator: r.coordinator || null,
      escalation: r.escalation || null, options: r.options || [], attachments: r.attachments || [], created_at: r.created_at,
      expires_at: r.expires_at, closed_at: r.closed_at || null, answer: r.answer || null, cancel_reason: r.cancel_reason || '', request: r,
    };
  }

  // launchQuestion is how a launch approval reads as a question: "Launch a Claude Code worker on beta for LUM-022", or
  // for a relaunch "Relaunch worker-1 as generation 3".
  function launchQuestion(a) {
    var req = (a && a.request) || {};
    if (a && a.kind === 'relaunch') return 'Relaunch ' + (req.handle || req.lane_id || 'the worker') + ' as generation ' + ((req.generation || 0) + 1);
    var who = req.provider ? providerName(req.provider) + ' ' + (req.role || 'worker') : (req.role || 'session');
    var machine = req.machine || req.machine_name || '';
    var issue = req.issue_ref || req.beads_issue || '';
    return 'Launch a ' + who + (machine ? ' on ' + machine : '') + (issue ? ' for ' + issue : '');
  }

  // fromApproval is a launch approval as an entry: its asker is the coordinator that asked (lanes holds the sessions by
  // lane ID when they were read), its state at_owner while pending.
  function fromApproval(a, lanes) {
    var req = a.request || {};
    var lane = a.requested_by_lane_id || req.coordinator_lane_id || '';
    var s = lanes && lane ? lanes[lane] : null;
    var asker = s ? { lane_id: lane, handle: s.handle || '', role: s.role || 'coordinator', provider: s.provider || '', machine: s.machine_name || '', ended: s.state === 'ended' }
      : { lane_id: lane, handle: '', address: a.project ? 'coordinator:' + a.project : '', role: 'coordinator' };
    var decided = a.state !== 'pending';
    return {
      id: a.id, source: 'launch', kind: 'launch', state: decided ? a.state : 'at_owner', tab: decided ? 'decided' : 'owner', project_id: a.project_id || '',
      project: a.project || '', item: req.issue_ref || req.beads_issue || '', question: launchQuestion(a), detail: req.prompt || '', asker: asker,
      coordinator: null, escalation: null, options: LAUNCH_OPTIONS.slice(), attachments: [], created_at: a.created_at, expires_at: a.expires_at,
      closed_at: decided ? (a.decided_at || a.expires_at || a.created_at) : null, answer: null, approval: a,
    };
  }

  // entries builds the queue's entries from the requests and the launch approvals; a decided launch approval counts
  // only when it was decided in the last 7 days, as the decided requests are read, except the one the address names
  // (keep), which was read on its own.
  function entries(requests, approvals, lanes, now, keep) {
    var since = now - DECIDED_DAYS * 86400000;
    var seen = {};
    var out = (requests || []).map(fromRequest);
    (approvals || []).forEach(function (a) {
      if (seen[a.id]) return;
      seen[a.id] = true;
      var e = fromApproval(a, lanes);
      if (e.tab === 'decided' && !(e.closed_at >= since) && a.id !== keep) return;
      out.push(e);
    });
    return out;
  }

  function counts(list) {
    var c = { owner: 0, coordinator: 0, decided: 0 };
    (list || []).forEach(function (e) { c[e.tab] += 1; });
    return c;
  }

  // soonCount is how many of what waits on the owner expire within the hour.
  function soonCount(list, now) {
    return (list || []).filter(function (e) { return e.tab === 'owner' && typeof e.expires_at === 'number' && e.expires_at - now < HOUR; }).length;
  }

  // matchesKind: the kind chips; Approvals holds the requests of kind approval and the launch approvals.
  function matchesKind(filter, kind) {
    if (!filter || filter === 'all') return true;
    if (filter === 'approval') return kind === 'approval' || kind === 'launch';
    return kind === filter;
  }

  function matchesSearch(e, q) {
    if (!q) return true;
    q = q.toLowerCase();
    return [e.question, e.asker.handle, e.project, e.item].some(function (v) { return v && String(v).toLowerCase().indexOf(q) >= 0; });
  }

  function bySoonest(a, b) {
    var ea = typeof a.expires_at === 'number' ? a.expires_at : Infinity, eb = typeof b.expires_at === 'number' ? b.expires_at : Infinity;
    return (ea - eb) || (a.created_at - b.created_at) || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0);
  }
  function byLatestClosed(a, b) { return ((b.closed_at || 0) - (a.closed_at || 0)) || (a.id < b.id ? 1 : -1); }

  // queue is what a tab shows under a kind chip and a search: what waits sorted by expiry, soonest first; the decided
  // the latest first.
  function queue(list, opts) {
    opts = opts || {};
    var tab = opts.tab || 'owner';
    var kept = (list || []).filter(function (e) { return e.tab === tab && matchesKind(opts.kind, e.kind) && matchesSearch(e, (opts.search || '').trim()); });
    return kept.sort(tab === 'decided' ? byLatestClosed : bySoonest);
  }

  // expiry says when an open entry expires: {text: "in 38m", tone: urgent under an hour, soon under six, calm}; null
  // for one that is closed.
  function expiry(e, now) {
    if (!isOpen(e) || typeof e.expires_at !== 'number') return null;
    var left = e.expires_at - now;
    var text = left <= 0 ? 'now' : 'in ' + untilText(left);
    return { text: text, tone: left < HOUR ? 'urgent' : left < SOON ? 'soon' : 'calm' };
  }
  function untilText(millis) {
    var s = Math.round(millis / 1000);
    if (s < 60) return s + 's';
    if (s < 3600) return Math.floor(s / 60) + 'm';
    if (s < 86400) return Math.floor(s / 3600) + 'h ' + Math.floor((s % 3600) / 60) + 'm';
    return Math.floor(s / 86400) + 'd';
  }

  // headline is the line under the page's title: "5 wait for you", and in red "1 expires within the hour".
  function headline(c, soon) {
    var wait = c.owner ? c.owner + ' wait' + (c.owner === 1 ? 's' : '') + ' for you' : 'Nothing waits for you';
    var urgent = soon ? soon + (soon === 1 ? ' expires' : ' expire') + ' within the hour' : '';
    return { wait: wait, urgent: urgent };
  }

  // who names a party for the page: its handle, else its address.
  function who(p, project) {
    p = p || {};
    return p.handle || p.address || (project ? 'coordinator:' + project : 'the asker');
  }

  // partyMeta is a party's second line: "worker · Claude Code · on beta".
  function partyMeta(p) {
    p = p || {};
    return [p.role, providerName(p.provider), p.machine ? 'on ' + p.machine : ''].filter(Boolean).join(' · ');
  }

  // escalation says who handed a request to the owner: {by, note}, or null.
  function escalation(e) {
    var x = e && e.escalation;
    if (!x) return null;
    if (!x.by || x.by === 'system') return { by: 'the console', note: x.reason_text || '' };
    return { by: x.by.handle || x.by.address || (e.project ? 'coordinator:' + e.project : 'a coordinator'), note: x.note || '' };
  }

  // answerLine is the line under the options: what goes to whom.
  function answerLine(e) {
    var to = who(e.asker, e.project);
    if (e.source === 'launch') return 'Approve starts the launch and Deny cancels it; your comment goes to ' + to + ' as the note.';
    return 'Your choice and comment go to ' + to + ' in the request’s thread.';
  }

  // coordinatorLine is the footer's line over a request that waits on a coordinator.
  function coordinatorLine(e) {
    return 'Waiting on ' + who(e.coordinator, e.project) + '. You can answer in its place.';
  }

  // answerBody is the answer message as its asker receives it (owner-requests.md, "Messages of a request").
  function answerBody(e) {
    var a = e.answer;
    if (!a) return '';
    var by = !a.by || a.by === 'owner' ? 'Answered by the owner.' : 'Answered by ' + (a.by.address && /^coordinator:/.test(a.by.address) ? a.by.address : e.project ? 'coordinator:' + e.project : who(a.by)) + '.';
    var lines = ['[answer ' + e.id + '] ' + a.option, by];
    if (a.comment) lines.push('Comment: ' + a.comment);
    return lines.join('\n');
  }

  // outcome says how a closed entry ended: {title, comment, at, tone}.
  function outcome(e) {
    if (e.source === 'launch') {
      var a = e.approval || {};
      var titles = { approved: 'Approved', denied: 'Denied', expired: 'Expired without a decision', canceled: 'Canceled' };
      return { title: (titles[e.state] || e.state) + (a.decided_by && e.state !== 'expired' ? ' by ' + a.decided_by : ''), comment: a.note || '', at: e.closed_at, tone: e.state === 'approved' ? 'ok' : 'dim' };
    }
    if (e.state === 'answered' && e.answer) {
      var by = e.answer.by && e.answer.by !== 'owner' ? ' (by ' + who(e.answer.by) + ')' : '';
      return { title: 'Answered: ' + e.answer.option + by, comment: e.answer.comment || '', at: e.answer.at || e.closed_at, tone: 'ok' };
    }
    if (e.state === 'expired') return { title: 'Expired without an answer', comment: '', at: e.closed_at, tone: 'dim' };
    if (e.state === 'canceled') {
      var why = e.cancel_reason === 'asker' ? ' by the asker' : e.cancel_reason === 'asker_ended' ? ': the asker’s session ended' : '';
      return { title: 'Canceled' + why, comment: '', at: e.closed_at, tone: 'dim' };
    }
    return { title: '', comment: '', at: null, tone: 'dim' };
  }

  // decidedText is a decided row's short outcome: "✓ 90 days", "Approved", "Expired".
  function decidedText(e) {
    if (e.source === 'launch') return { approved: 'Approved', denied: 'Denied', expired: 'Expired', canceled: 'Canceled' }[e.state] || e.state;
    if (e.state === 'answered' && e.answer) return e.answer.option;
    return e.state === 'expired' ? 'Expired' : 'Canceled';
  }

  // keyOption answers the option a key moves focus to (open question 7): 1 to 6, while focus is in the decision but not
  // in a field, so a digit typed in the comment stays a digit; -1 for any other key. No key answers: Enter presses the
  // focused option, as any button.
  function keyOption(key, count, tag, editable) {
    if (editable || /^(TEXTAREA|INPUT|SELECT)$/.test(String(tag || '').toUpperCase())) return -1;
    if (!/^[1-9]$/.test(String(key))) return -1;
    var i = Number(key) - 1;
    return i < Math.min(count, MAX_KEYS) ? i : -1;
  }

  // markRole is the shape a party's mark takes: a coordinator's station, a worker's dot, a reviewer's or a planner's
  // hexagon, a driven session's square.
  function markRole(p) {
    var role = String((p && p.role) || '');
    if (role === 'coordinator' || role === 'driven' || role === 'worker') return role;
    if (/review/.test(role)) return 'reviewer';
    if (/plan/.test(role)) return 'planner';
    return 'worker';
  }

  // address is the page's address for a selection: the tab, and the request or launch approval it shows.
  function address(sel) {
    var q = [];
    if (sel.tab && sel.tab !== 'owner') q.push('show=' + encodeURIComponent(sel.tab));
    if (sel.kind && sel.kind !== 'all') q.push('kind=' + encodeURIComponent(sel.kind));
    if (sel.id) q.push((sel.source === 'launch' ? 'approval=' : 'request=') + encodeURIComponent(sel.id));
    return '#/approvals' + (q.length ? '?' + q.join('&') : '');
  }

  function fileKind(f) {
    var t = String((f && f.media_type) || '');
    if (/^image\//.test(t)) return 'image';
    if (t === 'application/pdf') return 'pdf';
    if (t === 'text/markdown') return 'md';
    if (t === 'text/html') return 'html';
    return 'txt';
  }

  var A = {
    HOUR: HOUR, DECIDED_DAYS: DECIDED_DAYS, KIND_LABEL: KIND_LABEL, TABS: TABS, KINDS: KINDS, LAUNCH_OPTIONS: LAUNCH_OPTIONS,
    tabOf: tabOf, isOpen: isOpen, fromRequest: fromRequest, fromApproval: fromApproval, launchQuestion: launchQuestion, entries: entries,
    counts: counts, soonCount: soonCount, matchesKind: matchesKind, queue: queue, expiry: expiry, headline: headline, who: who,
    partyMeta: partyMeta, escalation: escalation, answerLine: answerLine, coordinatorLine: coordinatorLine, answerBody: answerBody,
    outcome: outcome, decidedText: decidedText, keyOption: keyOption, markRole: markRole, address: address, fileKind: fileKind,
  };
  if (typeof module !== 'undefined' && module.exports) { module.exports = A; return; }

  // --- DOM ---

  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, Live = root.LabLive, S = root.LabSessions;
  var h = U.h;
  var SVG = 'http://www.w3.org/2000/svg';

  function desk() { return root.matchMedia ? root.matchMedia('(min-width: 1024px)').matches : true; }
  function phone() { return root.matchMedia ? root.matchMedia('(max-width: 720px)').matches : false; }

  // The marks' shapes, drawn to the icons' rules (ui.js): "c" a circle, "C" a filled one, "p" a path, "P" a filled path,
  // "R" a filled rounded square.
  var MARKS = {
    coordinator: 'c12 12 8.5|C12 12 4.2|pM12 1.8v3M12 19.2v3M1.8 12h3M19.2 12h3',
    worker: 'C12 12 6.5',
    reviewer: 'PM12 3.5 19.4 7.8v8.4L12 20.5 4.6 16.2V7.8z',
    planner: 'pM12 3.5 19.4 7.8v8.4L12 20.5 4.6 16.2V7.8z',
    driven: 'R6 6 12 12 3',
  };

  // mark is a party's mark: its role's shape in its project's colour.
  function mark(party, project, size) {
    var role = markRole(party);
    var node = h('span', { class: 'apv-mark' + (size ? ' apv-mark-' + size : ''), 'data-role': role, 'aria-hidden': 'true' });
    var svg = document.createElementNS(SVG, 'svg');
    svg.setAttribute('viewBox', '0 0 24 24');
    MARKS[role].split('|').forEach(function (part) {
      var k = part.charAt(0), v = part.slice(1), el;
      if (k === 'c' || k === 'C') {
        var c = v.split(' ');
        el = document.createElementNS(SVG, 'circle');
        el.setAttribute('cx', c[0]); el.setAttribute('cy', c[1]); el.setAttribute('r', c[2]);
      } else if (k === 'R') {
        var r = v.split(' ');
        el = document.createElementNS(SVG, 'rect');
        el.setAttribute('x', r[0]); el.setAttribute('y', r[1]); el.setAttribute('width', r[2]); el.setAttribute('height', r[2]); el.setAttribute('rx', r[3]);
      } else {
        el = document.createElementNS(SVG, 'path');
        el.setAttribute('d', v);
      }
      var filled = k === 'C' || k === 'P' || k === 'R';
      el.setAttribute('fill', filled ? 'currentColor' : 'none');
      if (!filled) { el.setAttribute('stroke', 'currentColor'); el.setAttribute('stroke-width', '1.7'); el.setAttribute('stroke-linecap', 'round'); }
      svg.appendChild(el);
    });
    node.appendChild(svg);
    if (project) {
      var dot = UI.projectDot(project);
      ['--proj-h', '--proj-color', '--proj-c'].forEach(function (k) { var val = dot.style.getPropertyValue(k); if (val) node.style.setProperty(k, val); });
      if (dot.style.getPropertyValue('--proj-color')) node.classList.add('custom');
    }
    return node;
  }

  function projectOf(ctx, e) {
    if (!e.project_id) return null;
    return (ctx && ctx.projectsById && ctx.projectsById[e.project_id]) || { id: e.project_id, slug: e.project || U.shortId(e.project_id) };
  }

  function kindTag(kind) { return h('span', { class: 'apv-kind apv-kind-' + kind, text: KIND_LABEL[kind] || kind }); }

  // itemChip is the work item an entry is about: its ID, a link to the item on the project's Work page.
  function itemChip(e, ctx) {
    if (!e.item) return null;
    var T = root.LabTaskConversation;
    if (T && T.chip) {
      var chip = T.chip(projectOf(ctx, e) || e.project, e.item);
      if (chip) {
        U.clear(chip);
        chip.appendChild(h('span', { class: 'apv-item-id', text: e.item }));
        chip.addEventListener('click', function (ev) { ev.stopPropagation(); });
        return chip;
      }
    }
    var attrs = { class: 'apv-item', title: e.item };
    if (e.project_id) attrs.href = '#/projects/' + encodeURIComponent(e.project_id) + '/work?item=' + encodeURIComponent(e.item);
    return h(e.project_id ? 'a' : 'span', attrs, h('span', { class: 'apv-item-id', text: e.item }));
  }

  function expiryTag(e, now) {
    var x = expiry(e, now);
    if (!x) return null;
    return h('span', { class: 'apv-expiry apv-expiry-' + x.tone, title: 'Expires ' + U.clock(e.expires_at), 'data-expires': String(e.expires_at) }, UI.icon('schedules'), h('span', { text: x.text }));
  }

  function projectChip(ctx, e, none) {
    var p = projectOf(ctx, e);
    if (!p) return none ? UI.projectChip(null) : null;
    return UI.projectChip(p, { href: '#/projects/' + encodeURIComponent(p.id) });
  }

  function thumbs(e) {
    var files = e.attachments || [];
    if (!files.length) return null;
    return h('span', { class: 'apv-thumbs' }, files.slice(0, 3).map(function (f) {
      var k = fileKind(f);
      return k === 'image' && f.url ? h('img', { class: 'apv-thumb', src: f.url, alt: '', loading: 'lazy' }) : h('span', { class: 'apv-thumb apv-thumb-' + k, text: k.toUpperCase() });
    }), files.length > 3 ? h('span', { class: 'sub', text: '+' + (files.length - 3) }) : null);
  }

  // row is an entry in the queue: a link to its decision, which a desk opens in the pane instead.
  function row(e, ctx, active, now, onPick) {
    var esc = escalation(e);
    return h('a', { class: 'apv-row' + (active ? ' active' : '') + (isOpen(e) ? '' : ' closed'), href: '#/approvals/' + encodeURIComponent(e.id),
      'data-request': e.id, 'aria-current': active ? 'true' : null,
      onclick: function (ev) { if (onPick && desk() && !ev.metaKey && !ev.ctrlKey && !ev.shiftKey) { ev.preventDefault(); onPick(e); } } },
      h('span', { class: 'apv-row-top' }, kindTag(e.kind), projectChip(ctx, e), itemChip(e, ctx), h('span', { class: 'grow' }), expiryTag(e, now)),
      h('span', { class: 'apv-row-q', text: e.question }),
      h('span', { class: 'apv-row-foot' }, mark(e.asker, projectOf(ctx, e), 'sm'), h('span', { class: 'apv-row-who', text: who(e.asker, e.project) }),
        esc ? h('span', { class: 'apv-via', text: 'via ' + esc.by }) : null,
        h('span', { class: 'grow' }), thumbs(e),
        isOpen(e) ? null : h('span', { class: 'apv-decided apv-decided-' + (e.state === 'answered' || e.state === 'approved' ? 'ok' : 'dim'), text: decidedText(e) })));
  }

  function segmented(value, c, onPick) {
    var small = phone();
    return h('div', { class: 'apv-seg', role: 'tablist', 'aria-label': 'Show' }, TABS.map(function (t) {
      var on = t[0] === value;
      return h('button', { type: 'button', role: 'tab', class: 'apv-seg-btn' + (on ? ' on' : ''), 'aria-selected': String(on), 'data-tab': t[0], onclick: function () { onPick(t[0]); } },
        h('span', { text: small ? t[2] : t[1] }), h('span', { class: 'apv-count' + (t[0] === 'owner' && c.owner ? ' hot' : ''), text: String(c[t[0]]) }));
    }));
  }

  function kindChips(value, onPick) {
    return h('div', { class: 'apv-kinds', role: 'group', 'aria-label': 'Kind' }, KINDS.map(function (k) {
      var on = k[0] === value;
      return h('button', { type: 'button', class: 'apv-chip' + (on ? ' on' : ''), 'aria-pressed': String(on), text: k[1], onclick: function () { onPick(k[0]); } });
    }));
  }

  // hooks: S3's viewer sets openFile to show a file beside the decision (#/approvals?request=<id>&review=<file>) or as
  // the review page on a phone; until then a file opens in the viewer's lightbox when it is there, else the file's own
  // view (files.js) shows it in the pane.
  var hooks = { openFile: null };

  // files draws an entry's files: the viewer's cards (viewer.js) once it is there, else today's inline files.
  function files(e, ctx) {
    var list = e.attachments || [];
    if (!list.length) return null;
    var V = root.LabViewer;
    if (V && V.card) {
      return h('div', { class: 'apv-cards' }, list.map(function (f) {
        return V.card(f, { files: list, onOpen: function (file) {
          if (hooks.openFile) hooks.openFile(e, file, list, ctx);
          else if (V.open) V.open(file, { files: list });
        } });
      }));
    }
    return root.LabFiles ? root.LabFiles.node(list, e.asker && e.asker.lane_id ? { lane: e.asker.lane_id } : null) : null;
  }

  // launchFacts are a launch approval's facts under its question, as today's card had them.
  function launchFacts(e) {
    var a = e.approval || {}, req = a.request || {}, LL = root.LabLaunch;
    // The stream a role launch inherits from the lane it serves is the display name the console puts in the approval's
    // request (X172, console-api.md), which the launch's own arguments do not carry.
    var inherited = req.inherited_stream || '';
    var rows = a.kind === 'relaunch' ? [
      ['Conversation', req.resume ? 'resumed' : 'started fresh'],
      ['Opening prompt', req.prompt === undefined || req.prompt === null ? (req.resume ? 'none' : 'the last task again') : (req.prompt ? U.bytes(req.prompt.length) : 'none')],
    ] : [
      // What the owner approves: where it runs, as whom, on what, with which permissions (coordinators.md, "Autonomy levels").
      ['Machine', req.machine_name || req.machine], ['Provider', providerName(req.provider)], ['Model', [req.model, req.effort ? req.effort + ' effort' : ''].filter(Boolean).join(', ')],
      ['Role', req.role ? req.role + (req.for_lane ? ', to serve ' + req.for_lane : '') : ''],
      ['Repository', req.directory ? 'the directory ' + req.directory : req.role ? '' : (req.repository || 'the home repository')],
      ['Branch', req.branch], ['Permission mode', req.permission_mode],
      ['Stream', req.lead && req.stream ? req.stream + ' (a lead of the stream)' : req.stream || (inherited ? inherited + ' (inherited from the session it serves)' : '')],
      ['Folders', (req.folders || (req.folder ? [req.folder] : [])).join(', ')], ['Mode', req.mode], ['Name', req.name],
      ['Queue if blocked', req.queue ? 'Yes, for up to ' + (req.ttl || '30m') + ' after approval' : ''],
    ];
    rows = rows.concat(LL ? LL.optionsFacts(a.kind === 'relaunch' ? req.launch_options : { add_dirs: req.add_dirs, codex_config: req.codex_config }) : []);
    if (a.resulting_lane_id) rows.push(['Session', UI.link('#/sessions/' + encodeURIComponent(a.resulting_lane_id), U.shortId(a.resulting_lane_id))]);
    rows = rows.filter(function (r) { return r[1] !== undefined && r[1] !== null && r[1] !== ''; });
    return rows.length ? h('div', { class: 'apv-facts' }, UI.facts(rows)) : null;
  }

  function sectionHead(title, sub) {
    return h('div', { class: 'apv-section-head' }, h('h3', { text: title }), sub ? h('span', { class: 'sub', text: sub }) : null);
  }

  // decisionPane draws one entry: the tags and the expiry, the question, who asks, an escalation, the detail, the
  // files, and the answer in a footer, or the outcome once it is decided. st is what the page keeps between its draws
  // (drafts, sending, refused); opts: {now, page (the phone's page), onAnswered(entry)}.
  function decisionPane(e, ctx, st, opts) {
    opts = opts || {};
    var now = opts.now || Date.now();
    var project = projectOf(ctx, e);
    var outer = h('section', { class: 'apv-decision' + (opts.page ? ' page' : ''), 'aria-label': e.question, 'data-entry': e.id, 'data-state': e.state, tabindex: '-1' });
    var scroll = h('div', { class: 'apv-decision-scroll', 'data-scroll-key': 'apv-decision-' + e.id });
    outer.appendChild(scroll);

    scroll.appendChild(h('div', { class: 'apv-decision-tags' }, kindTag(e.kind), projectChip(ctx, e, true), itemChip(e, ctx), h('span', { class: 'grow' }), expiryTag(e, now)));
    scroll.appendChild(h('h2', { class: 'apv-question', text: e.question }));
    var a = e.asker || {};
    var handle = a.handle ? h('a', { class: 'apv-party', href: U.sessionHref(a), text: a.handle }) : h('span', { class: 'apv-party', text: who(a, e.project) });
    scroll.appendChild(h('div', { class: 'apv-asker' }, mark(a, project),
      h('div', { class: 'apv-asker-text' },
        h('div', null, 'Asked by ', handle, ' ', h('span', { class: 'sub', text: U.ago(e.created_at, now) === 'now' ? 'now' : U.ago(e.created_at, now) + ' ago' }), a.ended ? [' ', UI.badge('ended', 'dim')] : null),
        partyMeta(a) ? h('div', { class: 'sub', text: partyMeta(a) }) : null)));
    var esc = escalation(e);
    if (esc) {
      scroll.appendChild(h('blockquote', { class: 'apv-escalation' },
        h('div', { class: 'apv-esc-by' }, UI.icon('reply'), 'Escalated by ', h('strong', { text: esc.by })),
        esc.note ? h('p', null, root.LabMarkdown.linkFragment(esc.note, null, null)) : null));
    }
    if (e.source === 'launch') {
      scroll.appendChild(launchFacts(e));
      if (e.detail) scroll.appendChild(h('div', { class: 'apv-detail' }, h('p', { class: 'apv-prompt' }, root.LabMarkdown.linkFragment(e.detail, null, null))));
    } else if (e.detail) {
      // A code span that names a file opens it in the Files view, read against the asker's directory (files.md, "Links").
      var links = root.LabBrowse && a.lane_id ? { code: root.LabBrowse.codeLink({ lane: a.lane_id }), file: root.LabBrowse.fileLink({ lane: a.lane_id }) } : null;
      scroll.appendChild(h('div', { class: 'apv-detail req-detail' }, root.LabMarkdown.render(e.detail, null, links)));
    }
    var list = e.attachments || [];
    if (list.length) {
      scroll.appendChild(sectionHead('Attached', list.length + (list.length === 1 ? ' file' : ' files')));
      scroll.appendChild(files(e, ctx));
    }

    if (isOpen(e)) {
      var box = answerBox(e, st, opts);
      outer.appendChild(box);
      // 1 to 6 move focus to an option while focus is in the decision (open question 7); Enter then presses it.
      outer.addEventListener('keydown', function (ev) { keys(ev, box.atcButtons); });
    }
    else scroll.appendChild(outcomeBox(e, now));

    if (root.LabNotifications && e.state === 'at_owner') root.LabNotifications.observeAttention(outer, e.source === 'launch' ? 'approval' : 'request', e.id);
    return outer;
  }

  // answerBox is the footer: the comment, one button per option in the asker's order, each with its key and all of
  // one weight, and what goes to whom. Pressing an option answers at once, with no confirmation.
  function answerBox(e, st, opts) {
    var R = root.LabRequests;
    var box = h('div', { class: 'apv-answer' + (e.state === 'at_coordinator' ? ' coordinator' : '') });
    if (e.state === 'at_coordinator') box.appendChild(h('p', { class: 'apv-answer-line', text: coordinatorLine(e) }));
    box.appendChild(sectionHead('Your answer'));
    var comment = h('textarea', { class: 'apv-comment', rows: '2', placeholder: 'Comment (optional)', 'aria-label': 'Comment (optional)', 'data-focus-key': 'apv-comment-' + e.id });
    comment.value = st.drafts[e.id] || '';
    var problem = h('p', { class: 'error hidden', role: 'alert' });
    var refusal = h('p', { class: 'error hidden', role: 'alert' });
    var buttons = e.options.map(function (label, i) {
      return h('button', { type: 'button', class: 'apv-option', 'data-option': String(i), 'data-focus-key': 'apv-option-' + e.id + '-' + i, onclick: function () { send(label, i); } },
        i < MAX_KEYS ? h('span', { class: 'apv-option-key', 'aria-hidden': 'true', text: String(i + 1) }) : null, h('span', { class: 'apv-option-label', text: label }));
    });
    box.appendChild(comment);
    box.appendChild(problem);
    box.appendChild(h('div', { class: 'apv-options' + (buttons.length > 3 ? ' many' : ''), role: 'group', 'aria-label': 'Options' }, buttons));
    box.appendChild(refusal);
    box.appendChild(h('p', { class: 'apv-answer-note', text: answerLine(e) }));

    function setRefusal(text) { refusal.textContent = text || ''; refusal.classList.toggle('hidden', !text); }
    function lock(on) { buttons.forEach(function (b) { b.disabled = on; }); }
    function check() {
      var bad = R.checkComment(comment.value);
      problem.textContent = bad;
      problem.classList.toggle('hidden', !bad);
      return bad;
    }
    comment.addEventListener('input', function () { st.drafts[e.id] = comment.value; check(); });

    function send(label, index) {
      if (st.sending[e.id] || check()) return;
      var text = comment.value.trim();
      st.sending[e.id] = true;
      setRefusal('');
      lock(true);
      var call = e.source === 'launch' ? API.decideApproval(e.id, index === 0, text) : API.answerRequest(e.id, label, text);
      call.then(function (res) {
        delete st.sending[e.id];
        delete st.drafts[e.id];
        delete st.refused[e.id];
        var done;
        if (e.source === 'launch') {
          var approval = Object.assign({}, e.approval, (res && res.approval) || {}, { state: index === 0 ? 'approved' : 'denied', decided_at: Date.now(), note: text || null });
          done = fromApproval(approval, null);
          done.asker = e.asker;
          UI.toast(index === 0 ? (res && res.queued ? 'Approved. The launch is queued for room.' : 'Approved. The launch is on its way.') : 'Denied.');
        } else {
          var r = res && res.request && res.request.id ? res.request : Object.assign({}, e.request, { state: 'answered', closed_at: Date.now(), answer: { option: label, index: index, comment: text, by: 'owner', at: Date.now() } });
          done = fromRequest(r);
          UI.toast('Answered: ' + label);
        }
        st.answered[e.id] = done;
        if (opts.onAnswered) opts.onAnswered(done);
      }, function (err) {
        delete st.sending[e.id];
        var why = R.refusalOf(err);
        st.refused[e.id] = why;
        setRefusal(why.message);
        if (!why.final) lock(false);
      });
    }

    if (st.refused[e.id]) { setRefusal(st.refused[e.id].message); if (st.refused[e.id].final) lock(true); }
    if (st.sending[e.id]) lock(true);
    check();
    box.atcButtons = buttons;
    return box;
  }

  function keys(ev, buttons) {
    if (ev.defaultPrevented || ev.metaKey || ev.ctrlKey || ev.altKey) return;
    var t = ev.target || {};
    var i = keyOption(ev.key, buttons.length, t.tagName, t.isContentEditable);
    if (i < 0 || buttons[i].disabled) return;
    ev.preventDefault();
    buttons[i].focus();
  }

  // outcomeBox is a decided entry: how it ended, and for an answered request the message its asker received.
  function outcomeBox(e, now) {
    var o = outcome(e);
    var node = h('div', { class: 'apv-outcome apv-outcome-' + o.tone, role: 'status' },
      h('div', { class: 'apv-outcome-head' }, h('span', { class: 'apv-check' }, UI.icon(o.tone === 'ok' ? 'approvals' : 'close')),
        h('div', null, h('strong', { class: 'apv-outcome-title', text: o.title }), o.at ? h('div', { class: 'sub', text: U.ago(o.at, now) === 'now' ? 'now' : U.ago(o.at, now) + ' ago' }) : null)));
    var body = e.source === 'request' ? answerBody(e) : '';
    if (body) {
      node.appendChild(h('div', { class: 'apv-sent' },
        h('div', { class: 'apv-sent-head' }, UI.icon('send'), h('span', null, 'What ', h('strong', { text: who(e.asker, e.project) }), ' received')),
        h('pre', { class: 'apv-sent-body', text: body })));
    } else if (o.comment) {
      node.appendChild(h('blockquote', { class: 'quote' }, root.LabMarkdown.linkFragment(o.comment, null, null)));
    }
    return node;
  }

  // pages reads a list whole: it follows the cursor until the server has no more, so no page cap hides what comes
  // last. A read that fails keeps what the pages before it held, and says why.
  function pages(params) {
    var all = [];
    function next(cursor) {
      return API.requests(Object.assign({ limit: PAGE, cursor: cursor || '' }, params)).then(function (r) {
        all = all.concat(r.requests || []);
        return r.next ? next(r.next) : { requests: all };
      }, function (err) { return { requests: all, error: err }; });
    }
    return next('');
  }

  // notFound says a read failed because the console has no such entry, not because the read broke.
  function notFound(err) {
    if (err && (err.status === 404 || err.code === 'not_found')) return null;
    throw err;
  }

  // fetchOne reads the entry an address names when the lists do not hold it (one decided more than 7 days ago): a
  // request from its route, a launch approval from its own (first when the address says approval). {request},
  // {approval}, or null when neither route knows it.
  function fetchOne(id, approvalFirst) {
    var asRequest = function () { return API.request(id).then(function (r) { return r && r.request ? { request: r.request } : null; }).catch(notFound); };
    var asApproval = function () { return API.approval(id).then(function (r) { return r && r.approval ? { approval: r.approval } : null; }).catch(notFound); };
    var order = approvalFirst ? [asApproval, asRequest] : [asRequest, asApproval];
    return order[0]().then(function (got) { return got || order[1](); });
  }

  // load reads what the page shows. Every open request (no page cap, so none is hidden and the waiting count is the
  // badge's), every pending launch approval, and, apart from them, the history of the last 7 days: the requests closed
  // since then and the launch approvals settled since then, newest first. Then the sessions of the coordinators that
  // asked for a launch, and the projects. A read that fails is answered as an error beside what the others read.
  // keep holds what the address names, read once on its own: {request, approval, missing, approvalFirst}.
  function load(pick, keep) {
    keep = keep || {};
    var since = Date.now() - DECIDED_DAYS * 86400000;
    var open = pages({ state: 'open' });
    var closed = pages({ state: 'closed', closed_since: since });
    var pending = API.approvals({ state: 'pending', limit: 1000 }).catch(function (err) { return { approvals: [], error: err }; });
    var settled = API.approvals({ closed_since: since, order: 'desc', limit: 1000 }).catch(function (err) { return { approvals: [], error: err }; });
    return Promise.all([open, closed, pending, settled, S.context()]).then(function (r) {
      var byId = {};
      r[0].requests.concat(r[1].requests).forEach(function (q) { byId[q.id] = q; });   // one closed since the open read shows as closed
      var requests = Object.keys(byId).map(function (id) { return byId[id]; });
      var approvals = (r[2].approvals || []).concat(r[3].approvals || []);
      var error = r[0].error || r[1].error || r[2].error || r[3].error;
      var has = function (id) { return byId[id] || approvals.some(function (a) { return a.id === id; }); };
      var read = Promise.resolve();
      if (pick && !has(pick)) {
        if (keep.request) requests.push(keep.request);
        else if (keep.approval) approvals.push(keep.approval);
        else if (!keep.missing) {
          read = fetchOne(pick, keep.approvalFirst).then(function (got) {
            if (!got) keep.missing = true;
            else if (got.request) { keep.request = got.request; requests.push(got.request); }
            else { keep.approval = got.approval; approvals.push(got.approval); }
          }, function (err) { error = error || err; });
        }
      }
      return read.then(function () {
        var lanesWanted = approvals.some(function (a) { return a.requested_by_lane_id && (a.state === 'pending' || a.id === pick || (a.decided_at || a.expires_at) >= since); });
        var lanes = lanesWanted ? API.sessions({ limit: 1000 }).then(function (x) {
          var by = {};
          (x.sessions || []).forEach(function (s) { by[s.lane_id] = s; });
          return by;
        }, function () { return {}; }) : Promise.resolve({});
        return lanes.then(function (byLane) {
          return { requests: requests, approvals: approvals, lanes: byLane, ctx: r[4], error: error, missing: !!keep.missing && !has(pick) };
        });
      });
    });
  }

  // moveExpiry moves the expiry labels of an open decision in place, so a draw that leaves the decision alone keeps
  // the comment being typed and still tells the time left.
  function moveExpiry(scope, now) {
    scope.querySelectorAll('[data-expires]').forEach(function (n) {
      var x = expiry({ state: 'at_owner', expires_at: Number(n.getAttribute('data-expires')) }, now);
      if (x) { n.className = 'apv-expiry apv-expiry-' + x.tone; U.setText(n.lastChild, x.text); }
    });
  }

  // every runs fn every millis milliseconds and answers the function that stops it (none where the page has no timers).
  function every(millis, fn) {
    if (typeof root.setInterval !== 'function') return null;
    var timer = root.setInterval(fn, millis);
    return function () { root.clearInterval(timer); };
  }

  function findEntry(list, id) { return (list || []).filter(function (e) { return e.id === id; })[0] || null; }

  // signature says when a decision must be drawn again: its state, its answer, its files or its text changed.
  function signature(e) {
    return e ? [e.id, e.state, e.closed_at || '', e.answer ? e.answer.option : '', (e.attachments || []).length, e.question, e.detail, e.escalation ? 1 : 0, e.asker.handle || ''].join('|') : '';
  }

  // page is the Approvals page. query: show (owner, coordinator, decided), kind, request or approval (the entry it
  // opens). On a narrower screen an address that names an entry opens its own page.
  function page(host, query) {
    query = query || {};
    var pick = query.request || query.approval || '';
    if (pick && !desk()) { root.location.replace('#/approvals/' + encodeURIComponent(pick)); return function () {}; }
    var tab = TABS.some(function (t) { return t[0] === query.show; }) ? query.show : 'owner';
    var kind = KINDS.some(function (k) { return k[0] === query.kind; }) ? query.kind : 'all';
    var search = '';
    var selected = pick;
    var followPick = !!pick;   // once: the tab and the chip follow the entry the address names
    var keep = { approvalFirst: !!query.approval && !query.request };   // what the address names, when the lists do not hold it
    var st = { drafts: {}, sending: {}, refused: {}, answered: {} };
    // drawnSig null says nothing was drawn yet, so the first draw always runs, though its decision is empty or unknown.
    var data = null, gone = false, drawnSig = null, drawnDesk = null;

    var lede = h('p', { class: 'apv-lede' });
    var input = h('input', { type: 'search', placeholder: 'Search questions', 'aria-label': 'Search questions', 'data-focus-key': 'apv-search',
      oninput: function () { search = input.value; draw(); } });
    host.appendChild(h('div', { class: 'page-head apv-head' },
      h('div', null, h('h1', { text: 'Approvals' }), lede),
      h('div', { class: 'apv-head-tools' }, h('label', { class: 'apv-search' }, UI.icon('filter'), input))));
    var bar = h('div', { class: 'apv-filterbar' });
    var queueNode = h('div', { class: 'apv-queue', role: 'region', 'aria-label': 'Queue', 'data-scroll-key': 'apv-queue' });
    var listCol = h('div', { class: 'apv-split-list' }, bar, queueNode);
    var pane = h('div', { class: 'apv-split-pane' });
    var frame = h('div', { class: 'apv-split' }, listCol, pane);
    var errorNode = h('div');
    host.appendChild(errorNode);
    host.appendChild(frame);
    queueNode.appendChild(UI.loading());

    function entryList() {
      var now = Date.now();
      var list = entries(data.requests, data.approvals, data.lanes, now, pick);
      // An answer just given shows until the read catches up with it.
      return list.map(function (e) { var done = st.answered[e.id]; return done && isOpen(e) ? done : e; });
    }

    function setAddress(e) {
      var href = address({ tab: tab, kind: kind, id: e ? e.id : '', source: e ? e.source : '' });
      try { root.history.replaceState(root.history.state, '', href); } catch (err) { /* the address stays; the page still works */ }
    }

    function draw() {
      if (!data || gone) return;
      var now = Date.now();
      var all = entryList();
      var target = selected ? findEntry(all, selected) : null;
      if (followPick && target) {
        followPick = false;
        tab = target.tab;
        if (!matchesKind(kind, target.kind)) kind = 'all';
      }
      var c = counts(all);
      var hl = headline(c, soonCount(all, now));
      U.clear(lede);
      lede.appendChild(document.createTextNode(hl.wait));
      if (hl.urgent) lede.appendChild(h('span', { class: 'apv-lede-urgent', text: ' · ' + hl.urgent }));

      U.clear(errorNode);
      if (data.error) errorNode.appendChild(UI.errorBox(data.error));

      U.clear(bar);
      bar.appendChild(segmented(tab, c, function (t) { tab = t; selected = ''; drawnSig = null; setAddress(null); draw(); }));
      bar.appendChild(kindChips(kind, function (k) { kind = k; draw(); }));

      var shown = queue(all, { tab: tab, kind: kind, search: search });
      var isDesk = desk();
      // The entry the pane shows: the one chosen (kept after it is answered, though its tab no longer lists it), else the
      // queue's first.
      var unknown = !!pick && selected === pick && data.missing && !target;
      var current = target && (shown.indexOf(target) >= 0 || st.answered[target.id] || selected === pick) ? target : unknown ? null : shown[0] || null;
      if (!isDesk) current = null;
      var restore = UI.captureState(frame);
      U.clear(queueNode);
      shown.forEach(function (e) {
        queueNode.appendChild(row(e, data.ctx, !!current && current.id === e.id, now, function (x) { selected = x.id; setAddress(x); draw(); }));
      });
      if (!shown.length) {
        var empty = { owner: 'Nothing waits for your decision.', coordinator: 'Nothing waits on a coordinator.', decided: 'Nothing was decided in the last 7 days.' }[tab];
        // A list that could not be read whole never stands for an empty queue.
        queueNode.appendChild(h('div', { class: 'apv-clear' }, h('span', { class: 'apv-check big' }, UI.icon('approvals')),
          h('strong', { text: data.error ? 'The queue could not be read in full.' : search ? 'Nothing matches the search.' : empty }),
          tab === 'owner' && !search && !data.error ? h('span', { class: 'sub', text: 'New questions arrive here and on your phone.' }) : null));
      }
      frame.classList.toggle('single', !isDesk);
      var sig = isDesk ? signature(current) + (!current && unknown ? 'unknown' : '') : '';
      if (sig !== drawnSig || isDesk !== drawnDesk) {
        drawnSig = sig;
        drawnDesk = isDesk;
        U.clear(pane);
        if (current) {
          pane.appendChild(decisionPane(current, data.ctx, st, { now: now, onAnswered: function (done) { selected = done.id; drawnSig = null; draw(); refresh(); } }));
        } else if (isDesk) {
          pane.appendChild(h('div', { class: 'apv-empty-pane' }, h('span', { class: 'sub', text: unknown ? NOT_FOUND : 'Nothing to decide here.' })));
        }
      } else {
        // The same decision: only its expiry moves.
        moveExpiry(pane, now);
      }
      restore();
    }

    function refresh() {
      return load(pick, keep).then(function (d) {
        data = d;
        draw();
      }, function (err) { U.clear(queueNode); queueNode.appendChild(UI.errorBox(err)); });
    }

    var media = root.matchMedia ? [root.matchMedia('(min-width: 1024px)'), root.matchMedia('(max-width: 720px)')] : [];
    function onMedia() { drawnSig = null; draw(); }
    media.forEach(function (m) { if (m.addEventListener) m.addEventListener('change', onMedia); });
    refresh();
    var stop = Live.watch({ types: ['request.', 'approval.', 'project.', 'launch.'], every: 20000 }, refresh);
    // The expiry labels move every minute though nothing else did.
    var clock = every(MINUTE, draw);
    return function () {
      gone = true;
      if (clock) clock();
      media.forEach(function (m) { if (m.removeEventListener) m.removeEventListener('change', onMedia); });
      if (stop) stop();
    };
  }

  // decisionView is an entry's own page (#/approvals/<id>) on a phone or a tablet, with the top bar's back button. A
  // desk opens the same entry in the page's pane.
  function decisionView(host, params) {
    var id = params.id;
    if (desk()) { root.location.replace('#/approvals?request=' + encodeURIComponent(id)); return function () {}; }
    var st = { drafts: {}, sending: {}, refused: {}, answered: {} };
    var node = h('div', { class: 'apv-page' }, UI.loading());
    host.appendChild(node);
    var keep = {};
    var gone = false, drawnSig = null, last = null;   // null: nothing drawn yet, so the first draw always runs
    function draw(d) {
      if (gone) return;
      last = d;
      var now = Date.now();
      var list = entries(d.requests, d.approvals, d.lanes, now, id);
      var e = st.answered[id] || findEntry(list, id);
      var fresh = findEntry(list, id);
      if (fresh && st.answered[id] && !isOpen(fresh)) { e = fresh; delete st.answered[id]; }
      var sig = signature(e) + '|' + (e ? '' : d.missing ? 'missing' : '') + '|' + (d.error ? UI.messageOf(d.error) : '');
      if (sig === drawnSig) { moveExpiry(node, now); return; }
      drawnSig = sig;
      var restore = UI.captureState(node);
      U.clear(node);
      if (d.error) node.appendChild(UI.errorBox(d.error));
      if (!e) {
        // Not found, or the read failed (its error shows above): never Loading for good.
        if (d.missing) node.appendChild(h('p', { class: 'note empty', role: 'status', text: NOT_FOUND }));
        return;
      }
      node.appendChild(decisionPane(e, d.ctx, st, { now: now, page: true, onAnswered: function () { drawnSig = null; draw(d); refresh(); } }));
      restore();
    }
    function refresh() {
      return load(id, keep).then(draw, function (err) { U.clear(node); drawnSig = null; node.appendChild(UI.errorBox(err)); });
    }
    refresh();
    var stop = Live.watch({ types: ['request.', 'approval.', 'project.', 'launch.'], every: 20000 }, refresh);
    var clock = every(MINUTE, function () { if (last) draw(last); });
    return function () { gone = true; if (clock) clock(); if (stop) stop(); };
  }

  A.page = page;
  A.decisionView = decisionView;
  A.decisionPane = decisionPane;
  A.mark = mark;
  A.hooks = hooks;
  root.LabApprovals = A;
})(typeof window !== 'undefined' ? window : globalThis);
