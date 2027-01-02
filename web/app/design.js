// Prototype of proposal 0016 (messaging and approvals), behind the design flag: #/...?design=0016 turns it on and
// ?design=off turns it off (kept in localStorage). It redraws the Inbox, a thread, the Approvals page, a decision with
// its documents open beside it and notes on them, a project's Inbox, Approvals and Artifacts tabs, and a work item's
// conversation, from the demo console's data and the prototype's own (design-fixture.js). Notes and answers to the
// prototype's own requests stay in this browser. Design branch only; never merged.
(function (root) {
  'use strict';
  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI;
  var h = U.h;
  var FLAG = 'codeatc-design', NOTES = 'codeatc-d16-notes', ANSWERS = 'codeatc-d16-answers', READ = 'codeatc-d16-read';
  var KIND = { decision: 'Decision', approval: 'Approval', check: 'Check', launch: 'Launch' };
  var TYPE_LABEL = { image: 'Image', markdown: 'Markdown', text: 'Text', html: 'HTML prototype', pdf: 'PDF' };

  function store(key, fallback) { try { return JSON.parse(root.localStorage.getItem(key)) || fallback; } catch (e) { return fallback; } }
  function keep(key, value) { try { root.localStorage.setItem(key, JSON.stringify(value)); } catch (e) { /* private mode */ } }

  // on says whether the prototype is on; the address turns it on or off.
  function on() {
    var m = /[?&]design=([^&]+)/.exec(root.location.hash || '');
    if (m) { try { if (m[1] === 'off') root.localStorage.removeItem(FLAG); else root.localStorage.setItem(FLAG, m[1]); } catch (e) { /* private mode */ } }
    // Proposal 0017 (projects) builds on 0016: its flag turns both on.
    try { return /^(0016|0017)$/.test(root.localStorage.getItem(FLAG) || ''); } catch (e) { return false; }
  }
  function desk() { return root.matchMedia ? root.matchMedia('(min-width: 1024px)').matches : true; }
  function phone() { return root.matchMedia ? root.matchMedia('(max-width: 720px)').matches : false; }

  // --- the model: the demo console's data and the prototype's ---

  var cache = null;
  function load(force) {
    if (cache && !force) return cache;
    var now = Date.now();
    cache = Promise.all([
      API.projects().then(function (r) { return r.projects || []; }, function () { return []; }),
      API.sessions({ live: '1', limit: 1000 }).then(function (r) { return r.sessions || []; }, function () { return []; }),
      API.requests({ state: 'all', closed_since: now - 7 * 86400000 }).then(function (r) { return r.requests || []; }, function () { return []; }),
      API.approvals('pending').then(function (r) { return r.approvals || []; }, function () { return []; }),
      API.inbox({ limit: 100 }).then(function (r) { return r.messages || []; }, function () { return []; }),
    ]).then(function (r) { return model(now, r[0], r[1], r[2], r[3], r[4]); });
    return cache;
  }

  function model(now, projects, sessions, realRequests, launches, inbox) {
    var bySlug = {}, byId = {}, byHandle = {};
    projects.forEach(function (p) { bySlug[p.slug] = p; byId[p.id] = p; });
    sessions.forEach(function (s) { if (s.handle) byHandle[s.handle] = s; });
    var d = root.LabDesignData.build(now, { sessions: byHandle });
    var arts = d.artifacts;
    // The demo's request about raw event retention is about tw-31; the prototype links it, as `item` would.
    var ITEM_OF = { 'retention-policy-for-raw-events': 'tw-31' };
    var requests = d.requests.slice();
    realRequests.forEach(function (r) {
      var asker = r.asker || {};
      var files = (r.attachments || []).map(function (a) {
        var type = /^image\//.test(a.media_type) ? 'image' : a.media_type === 'text/html' ? 'html' : a.media_type === 'text/markdown' ? 'markdown' : a.media_type === 'application/pdf' ? 'pdf' : 'text';
        var art = { id: 'real-' + a.id, name: a.filename, type: type, size: a.size_bytes, project: r.project, item: r.item || ITEM_OF[asker.handle] || null, at: r.created_at,
          from: { kind: 'session', handle: asker.handle, role: asker.role || 'worker', provider: asker.provider, machine: asker.machine, project: r.project, lane_id: asker.id },
          url: API.attachmentURL(a.id), artifactURL: a.artifact_url || (API.attachmentURL(a.id) + '/artifact'), versions: [], real: true };
        if (type === 'image') art.src = art.url;
        arts[art.id] = art;
        return art.id;
      });
      requests.push({ id: r.id, real: true, kind: r.kind, state: r.state, project: r.project, item: r.item || ITEM_OF[asker.handle] || null,
        asker: { kind: 'session', handle: asker.handle, role: asker.role || 'worker', provider: asker.provider, machine: asker.machine, project: r.project, lane_id: asker.id },
        coordinator: r.coordinator ? { kind: 'session', handle: r.coordinator.handle, role: 'coordinator', provider: r.coordinator.provider, machine: r.coordinator.machine, project: r.project } : null,
        question: r.question, detail: r.detail || '', options: r.options || [], files: files, created_at: r.created_at, expires_at: r.expires_at, closed_at: r.closed_at,
        escalation: r.escalation ? { by: r.escalation.by === 'system' ? null : { handle: (r.escalation.by || {}).handle, role: 'coordinator', project: r.project }, note: r.escalation.note || r.escalation.reason_text || '', at: r.escalation.at } : null,
        answer: r.answer ? { option: r.answer.option, comment: r.answer.comment, at: r.answer.at } : null });
    });
    launches.forEach(function (a) {
      var q = a.request || {};
      var coord = sessions.filter(function (s) { return s.lane_id === a.requested_by_lane_id; })[0] || {};
      requests.push({ id: a.id, real: true, launch: a, kind: 'launch', state: 'at_owner', project: a.project, item: q.issue_ref || null,
        asker: { kind: 'session', handle: coord.handle || 'coordinator', role: 'coordinator', provider: coord.provider, machine: coord.machine_name, project: a.project, lane_id: coord.lane_id },
        question: 'Launch a ' + (q.provider === 'codex' ? 'Codex' : 'Claude Code') + ' worker on ' + (q.machine_name || q.machine || 'a machine') + (q.issue_ref ? ' for ' + q.issue_ref : ''),
        detail: q.prompt || '', options: ['Approve', 'Deny'], files: [], created_at: a.created_at, expires_at: a.expires_at });
    });
    var answers = store(ANSWERS, {});
    requests.forEach(function (r) {
      var a = answers[r.id];
      if (a && !r.real && (r.state === 'at_owner' || r.state === 'at_coordinator')) { r.state = 'answered'; r.answer = a; r.closed_at = a.at; }
    });
    // The demo's own messages to the owner: the console's notices fold into one digest; a session's message is a thread.
    var threads = d.threads.slice();
    var notices = [];
    var real = {};
    inbox.forEach(function (m) {
      if (m.request_id || m.approval_pending !== undefined) return; // a request's or an approval's message: Approvals answers it (X172)
      if (m.from && m.from.kind === 'system') { notices.push(m); return; }
      var t = real[m.thread_id];
      if (!t) {
        var f = m.from || {};
        var s = f.id ? sessions.filter(function (x) { return x.lane_id === f.id; })[0] : null;
        var slug = s && s.project_id && byId[s.project_id] ? byId[s.project_id].slug : null;
        t = real[m.thread_id] = { id: m.thread_id, real: true, project: slug, item: (s && s.issue_ref) || null, subject: firstLine(m.body), waiting: false, unread: false, messages: [],
          with: { kind: 'session', handle: (s && s.handle) || f.name, role: (s && s.role) || 'worker', provider: f.provider, machine: f.machine, project: slug, lane_id: f.id } };
        threads.push(t);
      }
      t.messages.unshift({ id: m.id, from: t.with, at: m.created_at, body: m.body, files: [] });
      if (m.unread) t.unread = true;
      if (m.needs_answer) t.waiting = true;
    });
    var read = store(READ, {});
    threads.forEach(function (t) {
      if (read[t.id]) t.unread = false;
      t.last = t.messages.length ? t.messages[t.messages.length - 1].at : 0;
    });
    threads.sort(function (a, b) { return (b.waiting - a.waiting) || (b.last - a.last); });
    return { now: now, projects: projects, bySlug: bySlug, byId: byId, threads: threads, notices: notices, requests: requests, artifacts: arts, items: d.items, sessions: byHandle };
  }

  function hhmm(ms) { return new Date(ms).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' }); }
  function firstLine(s) { return String(s || '').split('\n')[0].slice(0, 120); }
  function threadById(m, id) { return m.threads.filter(function (t) { return t.id === id; })[0]; }
  function requestById(m, id) { return m.requests.filter(function (r) { return r.id === id; })[0]; }
  function isOpen(r) { return r.state === 'at_owner' || r.state === 'at_coordinator'; }
  function inProject(slug) { return function (x) { return !slug || x.project === slug; }; }

  // --- notes ---

  function notesOf(artId) { return (store(NOTES, {})[artId] || []); }
  function saveNotes(artId, list) { var all = store(NOTES, {}); all[artId] = list; keep(NOTES, all); }
  function notesFor(m, r) { var n = 0; (r.files || []).forEach(function (id) { n += notesOf(id).length; }); return n; }
  function seedNotes() {
    if (store('codeatc-d16-seeded', false)) return;
    var all = store(NOTES, {});
    all['a-combo-a'] = [
      { id: 'n1', anchor: { kind: 'point', x: 0.24, y: 0.44 }, body: 'Say “station” not “match”: No station has “zzq” in its name or code.', at: Date.now() - 20 * 60000 },
      { id: 'n2', anchor: { kind: 'point', x: 0.2, y: 0.66 }, body: 'Recent stations: show at most 3, and the code in mono like the rows.', at: Date.now() - 18 * 60000 },
    ];
    all['a-spec'] = [{ id: 'n3', anchor: { kind: 'quote', text: 'Works in the 240 px popover of the map view.' }, body: 'This is the deciding point for me.', at: Date.now() - 15 * 60000 }];
    all['a-loadtest'] = [{ id: 'n4', anchor: { kind: 'point', page: 1, x: 0.72, y: 0.82 }, body: 'Run 3,000/s too before the holiday traffic.', at: Date.now() - 8 * 60000 }];
    keep(NOTES, all);
    keep('codeatc-d16-seeded', true);
  }
  function anchorText(a, art) {
    if (!a || a.kind === 'general') return 'On the whole file';
    if (a.kind === 'quote') return '“' + (a.text.length > 60 ? a.text.slice(0, 60) + '…' : a.text) + '”';
    if (a.kind === 'line') return 'Line ' + a.line;
    if (a.page) return 'Pinned on page ' + a.page;
    return art && art.type === 'html' ? 'Pinned on the prototype' : 'Pinned on the image';
  }

  // --- small parts ---

  function projectOf(m, slug) { return slug ? (m.bySlug[slug] || { slug: slug, id: slug }) : null; }
  function projectChip(m, slug) {
    var p = projectOf(m, slug);
    return p ? UI.projectChip(p, { href: '#/projects/' + encodeURIComponent(p.id) }) : null;
  }
  function itemHref(m, slug, item) { var p = projectOf(m, slug); return p ? '#/projects/' + encodeURIComponent(p.id) + '/work?item=' + encodeURIComponent(item) : '#/'; }
  function itemChip(m, slug, item, full) {
    if (!item) return null;
    var title = m.items[item] || '';
    return h('a', { class: 'd16-item', href: itemHref(m, slug, item), title: title ? item + ' · ' + title : item },
      h('span', { class: 'd16-item-id', text: item }), full && title ? h('span', { class: 'd16-item-title', text: title }) : null);
  }
  // avatar is a party's mark: the role's shape in the project's colour (a coordinator's station, a worker's dot, a
  // reviewer's or planner's hexagon), the console's gear, or the owner's initial.
  function avatar(m, party, size) {
    var node = h('span', { class: 'd16-avatar' + (size ? ' d16-avatar-' + size : ''), 'aria-hidden': 'true' });
    var svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    svg.setAttribute('viewBox', '0 0 24 24');
    var role = party ? (party.kind === 'owner' ? 'owner' : party.kind === 'system' ? 'console' : party.role) : 'console';
    var shapes = {
      coordinator: '<circle cx="12" cy="12" r="8.5" fill="none" stroke="currentColor" stroke-width="1.6"/><circle cx="12" cy="12" r="4.2" fill="currentColor"/><path d="M12 1.8v3M12 19.2v3M1.8 12h3M19.2 12h3" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/>',
      worker: '<circle cx="12" cy="12" r="6.5" fill="currentColor"/>',
      reviewer: '<path d="M12 3.5 19.4 7.8v8.4L12 20.5 4.6 16.2V7.8z" fill="currentColor"/>',
      planner: '<path d="M12 3.5 19.4 7.8v8.4L12 20.5 4.6 16.2V7.8z" fill="none" stroke="currentColor" stroke-width="2"/>',
      driven: '<rect x="6" y="6" width="12" height="12" rx="3" fill="currentColor"/>',
      console: '<circle cx="12" cy="12" r="3" fill="none" stroke="currentColor" stroke-width="1.8"/><path d="M12 3v3M12 18v3M3 12h3M18 12h3M5.6 5.6l2.1 2.1M16.3 16.3l2.1 2.1M5.6 18.4l2.1-2.1M16.3 7.7l2.1-2.1" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"/>',
      owner: '<text x="12" y="16.5" text-anchor="middle" font-size="13" font-weight="700" fill="currentColor" font-family="Inter, sans-serif">Y</text>',
    };
    svg.innerHTML = shapes[role] || shapes.worker; // the prototype's own constant shapes, never text from a message
    node.appendChild(svg);
    var p = party && party.project ? projectOf(m, party.project) : null;
    if (p) paint(node, p);
    node.setAttribute('data-role', role);
    return node;
  }
  function paint(node, p) { var dot = UI.projectDot(p); ['--proj-h', '--proj-color'].forEach(function (k) { var v = dot.style.getPropertyValue(k); if (v) node.style.setProperty(k, v); }); if (dot.style.getPropertyValue('--proj-color')) node.classList.add('custom'); }
  function partyName(p) { return !p ? '' : p.kind === 'owner' ? 'You' : p.kind === 'system' ? 'The console' : p.handle || p.name || 'a session'; }
  function partyLink(p) {
    if (p && p.kind === 'session' && p.lane_id) return h('a', { class: 'd16-party', href: U.sessionHref({ handle: p.handle, lane_id: p.lane_id }), text: p.handle });
    return h('span', { class: 'd16-party', text: partyName(p) });
  }
  function partyMeta(p) { return [p.role, p.provider === 'codex' ? 'Codex' : p.provider === 'claude' ? 'Claude Code' : p.provider, p.machine ? 'on ' + p.machine : ''].filter(Boolean).join(' · '); }
  function ago(ms, now) { var a = U.ago(ms, now); return a === 'now' ? 'now' : a + ' ago'; }
  function kindTag(kind) { return h('span', { class: 'd16-kind d16-kind-' + kind, text: KIND[kind] || kind }); }
  function expiry(r, now) {
    if (!isOpen(r) || !r.expires_at) return null;
    var left = r.expires_at - now;
    var tone = left < 3600000 ? 'urgent' : left < 6 * 3600000 ? 'soon' : 'calm';
    return h('span', { class: 'd16-expiry d16-expiry-' + tone, title: 'Expires ' + U.clock(r.expires_at) }, UI.icon('schedules'), 'in ' + U.until(r.expires_at, now));
  }
  function seg(options, value, onPick, label) {
    return h('div', { class: 'd16-seg', role: 'tablist', 'aria-label': label || '' }, options.map(function (o) {
      return h('button', { type: 'button', role: 'tab', class: 'd16-seg-btn' + (o[0] === value ? ' on' : ''), 'aria-selected': String(o[0] === value), onclick: function () { onPick(o[0]); } },
        h('span', { text: o[1] }), o[2] !== undefined && o[2] !== null ? h('span', { class: 'd16-count', text: String(o[2]) }) : null);
    }));
  }
  function iconBtn(icon, label, onclick, extra) { return h('button', { type: 'button', class: 'd16-icon-btn' + (extra ? ' ' + extra : ''), 'aria-label': label, title: label, onclick: onclick }, UI.icon(icon)); }
  function body(text) {
    // A message body: paragraphs of text, with `code` spans; never markup.
    var wrap = h('div', { class: 'd16-body' });
    String(text || '').split(/\n{2,}/).forEach(function (para) {
      var p = h('p');
      para.split(/(`[^`]+`)/).forEach(function (part) { p.appendChild(/^`[^`]+`$/.test(part) ? h('code', { text: part.slice(1, -1) }) : document.createTextNode(part)); });
      wrap.appendChild(p);
    });
    return wrap;
  }
  function md(text) { return root.LabMarkdown.render(text || ''); }

  // --- artifacts ---

  // thumb is an artifact's preview: the image, a PDF's first page, the first lines of a document, or the HTML's frame.
  function thumb(art) {
    var t = h('span', { class: 'd16-thumb d16-thumb-' + art.type });
    if (art.type === 'image' && art.src) t.appendChild(h('img', { src: art.src, alt: '', loading: 'lazy' }));
    else if (art.type === 'pdf' && art.pages) t.appendChild(h('img', { src: art.pages[0], alt: '' }));
    else if (art.type === 'html' && art.artifactURL) t.appendChild(h('iframe', { class: 'd16-thumb-frame', src: art.artifactURL, sandbox: 'allow-scripts', referrerpolicy: 'no-referrer', loading: 'lazy', tabindex: '-1', title: '', 'aria-hidden': 'true' }));
    else if (art.text) t.appendChild(h('span', { class: 'd16-thumb-text', text: art.text.split('\n').slice(0, 9).join('\n') }));
    else t.appendChild(h('span', { class: 'd16-thumb-glyph' }, UI.icon(art.type === 'html' ? 'open' : 'files'), h('span', { text: art.type === 'html' ? 'Runs in a sandbox' : TYPE_LABEL[art.type] })));
    return t;
  }
  function typeBadge(art) { return h('span', { class: 'd16-type d16-type-' + art.type, text: art.type === 'markdown' ? 'MD' : art.type === 'text' ? 'TXT' : art.type === 'image' ? (art.name.split('.').pop() || 'IMG').toUpperCase() : art.type.toUpperCase() }); }
  // card is an artifact as a tile: preview, name, type and size, version and notes; open opens the viewer.
  function card(m, art, open, opts) {
    opts = opts || {};
    var n = notesOf(art.id).length;
    var versions = (art.versions || []).length;
    return h('button', { type: 'button', class: 'd16-card' + (opts.small ? ' small' : '') + (opts.active ? ' active' : ''), 'data-artifact': art.id, onclick: function () { open(art); } },
      thumb(art),
      h('span', { class: 'd16-card-meta' },
        h('span', { class: 'd16-card-name' }, typeBadge(art), h('span', { class: 'd16-card-file', text: art.name })),
        h('span', { class: 'd16-card-sub' },
          h('span', { text: U.bytes(art.size) }),
          versions > 1 ? h('span', { class: 'd16-ver', text: 'v' + (art.version || versions) + ' of ' + versions }) : null,
          n ? h('span', { class: 'd16-notes-pill' }, UI.icon('edit'), String(n)) : null)));
  }

  // viewer shows an artifact at size with its notes. opts: {notes: true to annotate, onChange(n), fit: 'width'}.
  function viewer(m, art, opts) {
    opts = opts || {};
    var annotating = !!opts.annotate;
    var zoom = 'fit';
    var device = 'desk';
    var current = art;
    var compare = false;
    var stage = h('div', { class: 'd16-stage' });
    var notesList = h('ol', { class: 'd16-notes-list' });
    var toolbar = h('div', { class: 'd16-vbar' });
    var node = h('section', { class: 'd16-viewer' + (opts.notes ? ' with-notes' : ''), 'aria-label': art.name }, toolbar, h('div', { class: 'd16-vbody' }, stage, opts.notes ? notesPane() : null));
    var addBox = null;

    function notesPane() {
      var input = h('textarea', { class: 'd16-note-input', rows: '2', placeholder: annotating ? 'Click the file to pin a note, or write one about the whole file' : 'A note about the whole file' });
      addBox = input;
      input.addEventListener('keydown', function (e) { if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) { e.preventDefault(); add({ kind: input.dataset.anchor ? JSON.parse(input.dataset.anchor).kind : 'general' }); } });
      return h('aside', { class: 'd16-notes', 'aria-label': 'Notes' },
        h('div', { class: 'd16-notes-head' }, h('h3', { text: 'Notes' }), h('span', { class: 'd16-notes-count' })),
        notesList,
        h('div', { class: 'd16-note-add' }, h('div', { class: 'd16-note-anchor' }), input,
          h('div', { class: 'd16-note-actions' }, h('span', { class: 'sub', text: 'Notes go with your answer.' }),
            h('button', { type: 'button', class: 'btn small primary', text: 'Add note', onclick: function () { add(); } }))));
    }
    function add() {
      var text = (addBox.value || '').trim();
      if (!text) { addBox.focus(); return; }
      var anchor = addBox.dataset.anchor ? JSON.parse(addBox.dataset.anchor) : { kind: 'general' };
      var list = notesOf(current.id);
      list.push({ id: 'n' + Date.now(), anchor: anchor, body: text, at: Date.now() });
      saveNotes(current.id, list);
      addBox.value = '';
      delete addBox.dataset.anchor;
      node.querySelector('.d16-note-anchor').textContent = '';
      draw();
      if (opts.onChange) opts.onChange();
    }
    function pin(anchor) {
      if (!addBox) return;
      addBox.dataset.anchor = JSON.stringify(anchor);
      node.querySelector('.d16-note-anchor').textContent = 'Pinned: ' + anchorText(anchor, current);
      addBox.focus();
      drawPins();
    }
    function drawBar() {
      U.clear(toolbar);
      var versions = current.versions || [];
      toolbar.appendChild(h('div', { class: 'd16-vbar-name' }, typeBadge(current), h('strong', { text: current.name }),
        h('span', { class: 'sub', text: U.bytes(current.size) + ' · from ' + partyName(current.from) + ' · ' + ago(current.at, Date.now()) })));
      var tools = h('div', { class: 'd16-vbar-tools' });
      if (versions.length > 1) {
        tools.appendChild(seg(versions.map(function (id, i) { return [id, 'v' + (i + 1)]; }), current.id, function (id) { current = m.artifacts[id]; compare = false; drawAll(); }, 'Versions'));
        if (current.type === 'image') tools.appendChild(h('button', { type: 'button', class: 'd16-chip' + (compare ? ' on' : ''), text: 'Compare', onclick: function () { compare = !compare; drawAll(); } }));
      }
      if (current.type === 'html') tools.appendChild(seg([['desk', 'Desk'], ['tablet', 'Tablet'], ['phone', 'Phone']], device, function (d) { device = d; drawAll(); }, 'Frame width'));
      if (current.type === 'image' || current.type === 'pdf') tools.appendChild(seg([['fit', 'Fit'], ['100', '100%']], zoom, function (z) { zoom = z; drawAll(); }, 'Zoom'));
      if (opts.notes) tools.appendChild(h('button', { type: 'button', class: 'd16-chip' + (annotating ? ' on' : ''), 'aria-pressed': String(annotating), onclick: function () { annotating = !annotating; drawAll(); } }, UI.icon('edit'), 'Annotate'));
      if (opts.onFull) tools.appendChild(iconBtn(opts.full ? 'shrink' : 'expand', opts.full ? 'Leave full screen' : 'Full screen', opts.onFull));
      if (current.url) tools.appendChild(h('a', { class: 'd16-icon-btn', href: current.type === 'html' ? current.artifactURL : current.url, target: '_blank', rel: 'noopener', 'aria-label': 'Open in a tab', title: 'Open in a tab' }, UI.icon('open')));
      tools.appendChild(iconBtn('download', 'Download', function () { if (current.url) root.open(current.url); else UI.toast('The prototype’s own files download in the real page.'); }));
      if (opts.onClose) tools.appendChild(iconBtn('close', 'Close', opts.onClose));
      toolbar.appendChild(tools);
    }
    function surface(inner, page) {
      // surface wraps what shows the file, with the pins on top; a click while annotating pins a note there.
      var s = h('div', { class: 'd16-surface' + (annotating ? ' annotating' : '') + (page ? ' page' : ''), 'data-page': page || '' }, inner);
      s.addEventListener('click', function (e) {
        if (!annotating || e.target.closest('.d16-pin')) return;
        var r = s.getBoundingClientRect();
        pin({ kind: 'point', page: page || undefined, x: Math.round(((e.clientX - r.left) / r.width) * 1000) / 1000, y: Math.round(((e.clientY - r.top) / r.height) * 1000) / 1000 });
      });
      return s;
    }
    function drawStage() {
      U.clear(stage);
      stage.className = 'd16-stage d16-stage-' + current.type + ' zoom-' + zoom + (compare ? ' compare' : '');
      if (current.type === 'image') {
        if (compare && current.prev) {
          var prev = m.artifacts[current.prev];
          stage.appendChild(h('div', { class: 'd16-compare' },
            h('figure', null, h('figcaption', { text: 'v1 · ' + ago(prev.at, Date.now()) }), h('img', { src: prev.src, alt: prev.name })),
            h('figure', null, h('figcaption', { text: 'v2 · ' + ago(current.at, Date.now()) }), h('img', { src: current.src, alt: current.name }))));
          return;
        }
        var img = h('img', { src: current.src, alt: current.name, draggable: 'false' });
        stage.appendChild(surface(img));
      } else if (current.type === 'pdf') {
        (current.pages || []).forEach(function (src, i) { stage.appendChild(surface(h('img', { src: src, alt: 'Page ' + (i + 1) }), i + 1)); });
        if (!current.pages) stage.appendChild(h('p', { class: 'note', text: 'The PDF opens in the browser’s viewer.' }));
      } else if (current.type === 'html') {
        var frame = h('iframe', { class: 'd16-frame d16-frame-' + device, sandbox: 'allow-scripts', referrerpolicy: 'no-referrer', title: current.name });
        if (current.artifactURL) frame.src = current.artifactURL;
        var shield = h('div', { class: 'd16-frame-shield' });
        var wrap = surface(h('div', { class: 'd16-frame-wrap' }, frame, shield));
        wrap.classList.add('d16-frame-host', 'device-' + device);
        stage.appendChild(wrap);
      } else if (current.type === 'markdown') {
        var doc = h('div', { class: 'd16-doc' }, md(current.text));
        stage.appendChild(doc);
        markQuotes(doc);
        doc.addEventListener('mouseup', function () {
          if (!opts.notes) return;
          var sel = root.getSelection && root.getSelection();
          var text = sel ? String(sel).trim() : '';
          if (text.length > 2 && doc.contains(sel.anchorNode)) pin({ kind: 'quote', text: text.slice(0, 280) });
        });
        if (!current.text && current.url) fetchText(current, doc);
      } else {
        var pre = h('div', { class: 'd16-lines' });
        (current.text || '').replace(/\n$/, '').split('\n').forEach(function (line, i) {
          var noted = notesOf(current.id).some(function (n) { return n.anchor && n.anchor.kind === 'line' && n.anchor.line === i + 1; });
          pre.appendChild(h('div', { class: 'd16-line' + (noted ? ' noted' : '') },
            h('button', { type: 'button', class: 'd16-ln', text: String(i + 1), 'aria-label': 'Note on line ' + (i + 1), onclick: function () { if (opts.notes) pin({ kind: 'line', line: i + 1 }); } }),
            h('code', { text: line })));
        });
        stage.appendChild(pre);
      }
      drawPins();
    }
    function fetchText(a, into) {
      fetch(a.url, { credentials: 'same-origin' }).then(function (r) { return r.text(); }).then(function (t) { a.text = t; U.clear(into); into.appendChild(md(t)); }, function () { /* stays empty */ });
    }
    function markQuotes(doc) {
      notesOf(current.id).forEach(function (n, i) {
        if (!n.anchor || n.anchor.kind !== 'quote') return;
        var walker = document.createTreeWalker(doc, NodeFilter.SHOW_TEXT);
        var t;
        while ((t = walker.nextNode())) {
          var at = t.nodeValue.indexOf(n.anchor.text);
          if (at < 0) continue;
          var range = document.createRange();
          range.setStart(t, at); range.setEnd(t, at + n.anchor.text.length);
          var mark = h('mark', { class: 'd16-quote', 'data-n': String(i + 1) });
          range.surroundContents(mark);
          mark.appendChild(h('sup', { class: 'd16-quote-n', text: String(i + 1) }));
          break;
        }
      });
    }
    function drawPins() {
      stage.querySelectorAll('.d16-pin').forEach(function (p) { p.remove(); });
      var list = notesOf(current.id);
      var pending = addBox && addBox.dataset.anchor ? JSON.parse(addBox.dataset.anchor) : null;
      function place(a, label, cls) {
        if (!a || a.kind !== 'point') return;
        var host = a.page ? stage.querySelector('.d16-surface[data-page="' + a.page + '"]') : stage.querySelector('.d16-surface');
        if (!host) return;
        var pinNode = h('span', { class: 'd16-pin' + (cls ? ' ' + cls : ''), text: label });
        pinNode.style.left = (a.x * 100) + '%'; pinNode.style.top = (a.y * 100) + '%'; // the page's policy allows no style attribute
        host.appendChild(pinNode);
      }
      list.forEach(function (n, i) { place(n.anchor, String(i + 1)); });
      if (pending) place(pending, '+', 'pending');
    }
    function drawNotes() {
      if (!opts.notes) return;
      var list = notesOf(current.id);
      U.clear(notesList);
      node.querySelector('.d16-notes-count').textContent = list.length ? String(list.length) : '';
      if (!list.length) notesList.appendChild(h('li', { class: 'd16-notes-empty' }, annotating ? 'Click the file to pin a note. Select text in a document to quote it.' : 'No notes yet. Turn on Annotate to pin notes to the file.'));
      list.forEach(function (n, i) {
        notesList.appendChild(h('li', { class: 'd16-note' },
          h('span', { class: 'd16-note-n', text: String(i + 1) }),
          h('div', { class: 'grow' }, h('div', { class: 'd16-note-where', text: anchorText(n.anchor, current) }), h('div', { class: 'd16-note-body', text: n.body })),
          iconBtn('trash', 'Delete note ' + (i + 1), function () { var l = notesOf(current.id); l.splice(i, 1); saveNotes(current.id, l); drawAll(); if (opts.onChange) opts.onChange(); }, 'quiet')));
      });
    }
    function drawAll() { drawBar(); drawStage(); drawNotes(); if (addBox) addBox.placeholder = annotating ? 'Click the file to pin a note, or write one about the whole file' : 'A note about the whole file'; }
    drawAll();
    return { node: node, redraw: drawAll };
  }

  // lightbox opens an artifact over the page, at the window's size, with its notes.
  function lightbox(m, art, onChange) {
    var dlg = h('dialog', { class: 'd16-lightbox', 'aria-label': art.name });
    var v = viewer(m, art, { notes: true, onClose: function () { dlg.close(); }, onChange: onChange });
    dlg.appendChild(v.node);
    dlg.addEventListener('close', function () { dlg.remove(); if (onChange) onChange(); });
    document.body.appendChild(dlg);
    dlg.showModal();
  }

  // --- the Inbox ---

  function threadRow(m, t, active, onOpen) {
    var last = t.messages[t.messages.length - 1] || {};
    var files = [];
    t.messages.forEach(function (x) { (x.files || []).forEach(function (id) { if (m.artifacts[id]) files.push(m.artifacts[id]); }); });
    var images = files.filter(function (a) { return a.type === 'image' || a.type === 'pdf'; }).slice(-2);
    return h('a', { class: 'd16-row' + (active ? ' active' : '') + (t.unread ? ' unread' : '') + (t.waiting ? ' waiting' : ''), href: '#/inbox/' + encodeURIComponent(t.id), 'data-thread': t.id,
      onclick: function (e) { if (onOpen && desk()) { e.preventDefault(); onOpen(t); } } },
      avatar(m, t.with),
      h('span', { class: 'd16-row-main' },
        h('span', { class: 'd16-row-top' }, h('span', { class: 'd16-row-who', text: partyName(t.with) }), h('span', { class: 'd16-row-time', text: U.ago(t.last, m.now) })),
        h('span', { class: 'd16-row-subject', text: t.subject }),
        h('span', { class: 'd16-row-snippet', text: (last.from && last.from.kind === 'owner' ? 'You: ' : '') + String(last.body || '').replace(/`/g, '') }),
        h('span', { class: 'd16-row-tags' }, t.project ? projectChip(m, t.project) : null, itemChip(m, t.project, t.item),
          t.waiting ? h('span', { class: 'd16-waits', text: 'Waits for you' }) : null,
          files.length ? h('span', { class: 'd16-files-pill' }, UI.icon('attach'), String(files.length)) : null)),
      images.length ? h('span', { class: 'd16-row-thumbs' }, images.map(function (a) { return h('img', { src: a.type === 'pdf' ? a.pages[0] : a.src, alt: '' }); })) : null,
      t.unread ? h('span', { class: 'd16-unread-dot', 'aria-label': 'Unread' }) : null);
  }

  function digestRow(m, notices, open, onToggle) {
    var node = h('div', { class: 'd16-digest' + (open ? ' open' : '') },
      h('button', { type: 'button', class: 'd16-digest-head', 'aria-expanded': String(open), onclick: onToggle },
        avatar(m, { kind: 'system' }),
        h('span', { class: 'd16-row-main' }, h('span', { class: 'd16-row-who', text: 'Console notices' }),
          h('span', { class: 'd16-row-snippet', text: notices.length + ' notices: sessions that ended, launches that failed, loops stopped. None needs an answer.' })),
        h('span', { class: 'd16-count', text: String(notices.length) })));
    if (open) {
      node.appendChild(h('ul', { class: 'd16-digest-list' }, notices.slice(0, 12).map(function (n) {
        return h('li', null, h('span', { class: 'd16-row-time', text: U.ago(n.created_at, m.now) }), h('span', { class: 'd16-digest-text', text: n.body }));
      })));
    }
    return node;
  }

  function threadPane(m, t, opts) {
    opts = opts || {};
    var pane = h('section', { class: 'd16-thread', 'aria-label': t.subject });
    var read = store(READ, {}); read[t.id] = true; keep(READ, read);
    t.unread = false;
    var p = projectOf(m, t.project);
    pane.appendChild(h('header', { class: 'd16-thread-head' },
      avatar(m, t.with, 'lg'),
      h('div', { class: 'grow' },
        h('h2', { class: 'd16-thread-title', text: t.subject }),
        h('div', { class: 'd16-thread-meta' }, partyLink(t.with), h('span', { class: 'sub', text: partyMeta(t.with) }))),
      h('div', { class: 'd16-thread-actions' },
        t.with.lane_id ? h('a', { class: 'btn small', href: U.sessionHref({ handle: t.with.handle, lane_id: t.with.lane_id }), text: 'Session' }) : null,
        t.waiting ? h('button', { type: 'button', class: 'btn small', text: 'Mark answered', onclick: function () { UI.toast('Marked answered (prototype).'); } }) : null,
        iconBtn('more', 'More', function () { UI.toast('Dismiss, Mute thread, Copy link (prototype).'); }))));
    if (t.project || t.item) {
      pane.appendChild(h('div', { class: 'd16-thread-context' }, p ? projectChip(m, t.project) : null, t.item ? itemChip(m, t.project, t.item, true) : null,
        t.item ? h('span', { class: 'sub', text: 'Messages, decisions and files about this task show on it.' }) : null));
    }
    var log = h('div', { class: 'd16-log' });
    var lastDay = '';
    t.messages.forEach(function (msg) {
      var day = new Date(msg.at).toDateString();
      if (day !== lastDay) { log.appendChild(h('div', { class: 'd16-day', text: day === new Date(m.now).toDateString() ? 'Today' : day })); lastDay = day; }
      var mine = msg.from && msg.from.kind === 'owner';
      var files = (msg.files || []).map(function (id) { return m.artifacts[id]; }).filter(Boolean);
      log.appendChild(h('article', { class: 'd16-msg' + (mine ? ' mine' : '') },
        mine ? null : avatar(m, msg.from, 'sm'),
        h('div', { class: 'd16-bubble' },
          h('div', { class: 'd16-msg-head' }, h('strong', { text: partyName(msg.from) }), h('span', { class: 'd16-row-time', text: hhmm(msg.at) })),
          body(msg.body),
          files.length ? h('div', { class: 'd16-msg-files' }, files.map(function (a) { return card(m, a, function (x) { lightbox(m, x, function () { if (opts.onChange) opts.onChange(); }); }); })) : null)));
    });
    var related = m.requests.filter(function (r) { return r.item && r.item === t.item && r.project === t.project; });
    related.forEach(function (r) {
      log.appendChild(h('a', { class: 'd16-linked-req', href: '#/approvals?request=' + encodeURIComponent(r.id) },
        kindTag(r.kind), h('span', { class: 'grow', text: r.question }), isOpen(r) ? h('span', { class: 'd16-waits', text: 'Open in Approvals' }) : h('span', { class: 'sub', text: 'Answered: ' + (r.answer ? r.answer.option : '') })));
    });
    pane.appendChild(log);
    pane.appendChild(composer(m, t));
    root.requestAnimationFrame(function () { log.scrollTop = log.scrollHeight; }); // the latest message in view
    return pane;
  }

  function composer(m, t) {
    var noteCount = 0;
    t.messages.forEach(function (x) { (x.files || []).forEach(function (id) { noteCount += notesOf(id).length; }); });
    var ta = h('textarea', { rows: '2', placeholder: 'Reply to ' + partyName(t.with) + '…', 'aria-label': 'Reply' });
    return h('form', { class: 'd16-composer', onsubmit: function (e) { e.preventDefault(); UI.toast('Sent to ' + partyName(t.with) + (noteCount ? ' with ' + noteCount + ' notes' : '') + ' (prototype).'); ta.value = ''; } },
      iconBtn('attach', 'Attach files', function () { UI.toast('Photo, file or paste, as today.'); }),
      ta,
      noteCount ? h('span', { class: 'd16-notes-pill', title: noteCount + ' notes on the files of this thread go with the reply' }, UI.icon('edit'), String(noteCount)) : null,
      h('button', { type: 'submit', class: 'btn primary d16-send' }, UI.icon('send'), h('span', { text: 'Send' })));
  }

  function inboxView(host, query, scope) {
    query = query || {};
    scope = scope || {};
    var gone = false;
    var filter = query.show || 'all';
    var selected = query.thread || '';
    var digestOpen = false;
    var root_ = h('div', { class: 'd16 d16-inbox' + (scope.project ? ' in-project' : '') }, UI.loading());
    host.appendChild(root_);
    function draw(m) {
      if (gone) return;
      U.clear(root_);
      var list = m.threads.filter(inProject(scope.project));
      var waiting = list.filter(function (t) { return t.waiting; }).length;
      var unread = list.filter(function (t) { return t.unread; }).length;
      var shown = list.filter(function (t) { return filter === 'waiting' ? t.waiting : filter === 'unread' ? t.unread : true; });
      if (!scope.project) {
        root_.appendChild(h('div', { class: 'page-head d16-head' },
          h('div', null, h('h1', { text: 'Inbox' }), h('p', { class: 'd16-lede', text: waiting + ' wait for you · ' + unread + ' unread' })),
          h('div', { class: 'd16-head-tools' },
            h('label', { class: 'd16-search' }, UI.icon('filter'), h('input', { type: 'search', placeholder: 'Search messages', 'aria-label': 'Search messages' })),
            projectFilter(m, query.project),
            h('a', { class: 'btn', href: '#/broadcasts', text: 'Broadcasts' }),
            h('button', { type: 'button', class: 'btn primary', text: 'New message', onclick: function () { UI.toast('The Message dialog, as today.'); } }))));
      }
      var bar = h('div', { class: 'd16-filterbar' },
        seg([['all', 'All', list.length], ['waiting', phone() ? 'For you' : 'Waiting on you', waiting], ['unread', 'Unread', unread]], filter, function (f) { filter = f; draw(m); }, 'Show'));
      var listCol = h('div', { class: 'd16-list', role: 'list' });
      shown.forEach(function (t) { listCol.appendChild(threadRow(m, t, desk() && t.id === selected, function (x) { selected = x.id; replaceQuery({ thread: x.id }); draw(m); })); });
      if (!shown.length) listCol.appendChild(h('p', { class: 'note empty', text: filter === 'waiting' ? 'Nothing waits for you.' : 'No message here.' }));
      var notices = scope.project ? [] : m.notices;
      if (notices.length && filter === 'all') listCol.appendChild(digestRow(m, notices, digestOpen, function () { digestOpen = !digestOpen; draw(m); }));
      var layout = h('div', { class: 'd16-split' }, h('div', { class: 'd16-split-list' }, bar, listCol));
      if (desk()) {
        var t = threadById(m, selected) || shown[0];
        if (t) { selected = t.id; layout.appendChild(h('div', { class: 'd16-split-pane' }, threadPane(m, t, { onChange: function () { draw(m); } }))); }
        else layout.appendChild(h('div', { class: 'd16-split-pane d16-empty-pane' }, h('p', { class: 'note', text: 'Pick a conversation.' })));
        root_.querySelectorAll && listCol.querySelectorAll('.d16-row').forEach(function (r) { r.classList.toggle('active', r.getAttribute('data-thread') === selected); });
      }
      root_.appendChild(layout);
    }
    load().then(draw);
    var onResize = function () { load().then(draw); };
    root.addEventListener('resize', onResize);
    return function () { gone = true; root.removeEventListener('resize', onResize); };
  }

  function projectFilter(m, current) {
    var sel = h('select', { class: 'd16-select', 'aria-label': 'Project' }, h('option', { value: '', text: 'All projects' }),
      m.projects.map(function (p) { return h('option', { value: p.slug, text: p.name || p.slug, selected: p.slug === current }); }));
    return sel;
  }

  function replaceQuery(patch) {
    var raw = root.location.hash.replace(/^#\/?/, '');
    var at = raw.indexOf('?');
    var path = at >= 0 ? raw.slice(0, at) : raw;
    var q = new URLSearchParams(at >= 0 ? raw.slice(at + 1) : '');
    Object.keys(patch).forEach(function (k) { if (patch[k]) q.set(k, patch[k]); else q.delete(k); });
    var s = q.toString();
    root.history.replaceState(null, '', '#/' + path + (s ? '?' + s : ''));
  }

  function threadView(host, params) {
    var gone = false;
    var node = h('div', { class: 'd16 d16-thread-page' }, UI.loading());
    host.appendChild(node);
    load().then(function (m) {
      if (gone) return;
      var t = threadById(m, params.id);
      U.clear(node);
      if (!t) { node.appendChild(UI.errorBox('This conversation is not known to the console.')); return; }
      if (desk()) { U.clear(host); inboxView(host, { thread: t.id }); return; }
      node.appendChild(threadPane(m, t, { back: '#/inbox' }));
    });
    return function () { gone = true; };
  }

  // --- Approvals ---

  function queueRow(m, r, active, onOpen) {
    var files = (r.files || []).map(function (id) { return m.artifacts[id]; }).filter(Boolean);
    var n = notesFor(m, r);
    return h('a', { class: 'd16-qrow' + (active ? ' active' : '') + (isOpen(r) ? '' : ' closed'), href: '#/approvals/' + encodeURIComponent(r.id), 'data-request': r.id,
      onclick: function (e) { if (onOpen && desk()) { e.preventDefault(); onOpen(r); } } },
      h('span', { class: 'd16-qrow-top' }, kindTag(r.kind), r.project ? projectChip(m, r.project) : null, itemChip(m, r.project, r.item), h('span', { class: 'grow' }), expiry(r, m.now)),
      h('span', { class: 'd16-qrow-q', text: r.question }),
      h('span', { class: 'd16-qrow-foot' }, avatar(m, r.asker, 'sm'), h('span', { class: 'd16-qrow-who', text: r.asker.handle }),
        r.escalation ? h('span', { class: 'd16-esc-mini', text: 'via ' + ((r.escalation.by && r.escalation.by.handle) || 'the console') }) : null,
        h('span', { class: 'grow' }),
        files.length ? h('span', { class: 'd16-qrow-files' }, files.slice(0, 3).map(function (a) { return h('span', { class: 'd16-mini-thumb' }, thumb(a)); }), files.length > 3 ? h('span', { class: 'sub', text: '+' + (files.length - 3) }) : null) : null,
        n ? h('span', { class: 'd16-notes-pill' }, UI.icon('edit'), String(n)) : null,
        !isOpen(r) && r.answer ? h('span', { class: 'd16-answered', text: r.answer.option }) : null));
  }

  // decisionPane is a request's desk: who asks and why, the question, the detail, the files, and the answer with its
  // comment and notes. opts: {review: artifact id open beside, onReview(artId|null), rail: true when it is the rail}.
  function decisionPane(m, r, opts) {
    opts = opts || {};
    var outer = h('section', { class: 'd16-decision' + (opts.rail ? ' rail' : ''), 'aria-label': r.question });
    var pane = h('div', { class: 'd16-decision-scroll' });
    outer.appendChild(pane);
    var files = (r.files || []).map(function (id) { return m.artifacts[id]; }).filter(Boolean);
    var noteTotal = notesFor(m, r);
    pane.appendChild(h('div', { class: 'd16-decision-tags' }, kindTag(r.kind), r.project ? projectChip(m, r.project) : null, r.item ? itemChip(m, r.project, r.item, true) : null, h('span', { class: 'grow' }), expiry(r, m.now)));
    pane.appendChild(h('h2', { class: 'd16-question', text: r.question }));
    pane.appendChild(h('div', { class: 'd16-asker' }, avatar(m, r.asker), h('div', null, h('div', null, 'Asked by ', partyLink(r.asker), ' ', h('span', { class: 'sub', text: ago(r.created_at, m.now) })), h('div', { class: 'sub', text: partyMeta(r.asker) }))));
    if (r.escalation) {
      pane.appendChild(h('blockquote', { class: 'd16-escalation' }, h('div', { class: 'd16-esc-by' }, UI.icon('reply'), 'Escalated by ', h('strong', { text: (r.escalation.by && r.escalation.by.handle) || 'the console' })),
        r.escalation.note ? h('p', { text: r.escalation.note }) : null));
    }
    if (r.detail) pane.appendChild(h('div', { class: 'd16-detail' }, r.kind === 'launch' ? h('p', { class: 'd16-prompt', text: r.detail }) : md(r.detail)));
    if (files.length) {
      pane.appendChild(h('div', { class: 'd16-section-head' }, h('h3', { text: 'Attached' }), h('span', { class: 'sub', text: files.length + (files.length === 1 ? ' file' : ' files') + (noteTotal ? ' · ' + noteTotal + ' notes' : '') })));
      pane.appendChild(h('div', { class: 'd16-cards' + (opts.rail ? ' rail' : '') }, files.map(function (a) {
        return card(m, a, function (x) { if (opts.onReview) opts.onReview(x.id); else lightbox(m, x, opts.onChange); }, { active: opts.review === a.id, small: opts.rail });
      })));
    }
    if (isOpen(r)) outer.appendChild(answerBox(m, r, noteTotal, opts));
    else pane.appendChild(outcome(m, r));
    return outer;
  }

  function answerBox(m, r, noteTotal, opts) {
    var comment = h('textarea', { rows: '2', class: 'd16-comment', placeholder: 'Comment (optional)', 'aria-label': 'Comment' });
    var box = h('div', { class: 'd16-answer' + (r.state === 'at_coordinator' ? ' coordinator' : '') });
    if (r.state === 'at_coordinator') box.appendChild(h('p', { class: 'd16-answer-line', text: 'Waiting on ' + ((r.coordinator && r.coordinator.handle) || 'the coordinator') + '. You can answer in its place.' }));
    var buttons = h('div', { class: 'd16-options' + (r.options.length > 3 ? ' many' : '') }, r.options.map(function (o, i) {
      return h('button', { type: 'button', class: 'd16-option', 'data-option': String(i), onclick: function () { send(o); } },
        h('span', { class: 'd16-option-key', text: String(i + 1) }), h('span', { class: 'd16-option-label', text: o }));
    }));
    box.appendChild(h('div', { class: 'd16-section-head' }, h('h3', { text: 'Your answer' })));
    box.appendChild(comment);
    box.appendChild(buttons);
    box.appendChild(h('p', { class: 'd16-answer-note' },
      noteTotal ? h('span', { class: 'd16-notes-pill' }, UI.icon('edit'), String(noteTotal)) : null,
      noteTotal ? noteTotal + ' notes go with your answer to ' + r.asker.handle + ', as notes.md and the annotated images.' : 'Your choice and comment go to ' + r.asker.handle + ' in the request’s thread.'));
    function send(option) {
      buttons.querySelectorAll('button').forEach(function (b) { b.disabled = true; });
      var done = function () {
        var answers = store(ANSWERS, {});
        answers[r.id] = { option: option, comment: comment.value.trim(), notes: noteTotal, at: Date.now() };
        keep(ANSWERS, answers);
        if (!r.real) { r.state = 'answered'; r.answer = answers[r.id]; r.closed_at = Date.now(); }
        if (opts.onAnswered) opts.onAnswered(r);
      };
      if (r.real && r.kind === 'launch') UI.run(API.decideApproval(r.id, option === 'Approve', comment.value.trim()), 'Decided.').then(function () { cache = null; done(); });
      else if (r.real) UI.run(API.answerRequest(r.id, option, comment.value.trim()), 'Answered.').then(function () { cache = null; done(); }, function () { buttons.querySelectorAll('button').forEach(function (b) { b.disabled = false; }); });
      else done();
    }
    return box;
  }

  // outcome shows a decided request, and the message its asker got: the answer, the comment and the notes.
  function outcome(m, r) {
    var a = r.answer || {};
    var node = h('div', { class: 'd16-outcome' });
    node.appendChild(h('div', { class: 'd16-outcome-head' }, h('span', { class: 'd16-check' }, UI.icon('approvals')), h('div', null,
      h('strong', { text: r.state === 'answered' ? 'Answered: ' + (a.option || '') : r.state === 'expired' ? 'Expired' : 'Canceled' }),
      h('div', { class: 'sub', text: a.at ? ago(a.at, Date.now()) : '' }))));
    if (r.state !== 'answered') return node;
    var lines = ['[answer ' + r.id.slice(0, 10) + '] ' + a.option];
    if (a.comment) lines.push('', a.comment);
    var notes = [];
    (r.files || []).forEach(function (id) { var art = m.artifacts[id]; notesOf(id).forEach(function (n) { notes.push({ art: art, n: n }); }); });
    if (notes.length || a.notes) {
      lines.push('', 'Notes (' + (notes.length || a.notes) + '), also in notes.md:');
      notes.forEach(function (x, i) { lines.push((i + 1) + '. ' + x.art.name + ', ' + anchorText(x.n.anchor, x.art).toLowerCase() + ': ' + x.n.body); });
    }
    var attached = ['notes.md'].concat(notes.filter(function (x) { return x.n.anchor && x.n.anchor.kind === 'point'; }).map(function (x) { return x.art.name.replace(/\.(\w+)$/, '') + '-annotated.png'; }).filter(function (v, i, all) { return all.indexOf(v) === i; }));
    node.appendChild(h('div', { class: 'd16-sent' }, h('div', { class: 'd16-sent-head' }, UI.icon('send'), 'What ', h('strong', { text: r.asker.handle }), ' received'),
      h('pre', { class: 'd16-sent-body', text: lines.join('\n') }),
      notes.length || a.notes ? h('div', { class: 'd16-sent-files' }, attached.map(function (f) { return h('span', { class: 'd16-file-chip' }, UI.icon('attach'), f); })) : null));
    return node;
  }

  function approvalsView(host, query, scope) {
    query = query || {};
    scope = scope || {};
    var gone = false;
    var show = query.show || 'owner';
    var kind = query.kind || 'all';
    var selected = query.request || '';
    var review = query.review || '';
    var full = false;
    var rootNode = h('div', { class: 'd16 d16-approvals' + (scope.project ? ' in-project' : '') }, UI.loading());
    host.appendChild(rootNode);
    function draw(m) {
      if (gone) return;
      U.clear(rootNode);
      var all = m.requests.filter(inProject(scope.project));
      var atOwner = all.filter(function (r) { return r.state === 'at_owner'; });
      var atCoord = all.filter(function (r) { return r.state === 'at_coordinator'; });
      var decided = all.filter(function (r) { return !isOpen(r); });
      var soon = atOwner.filter(function (r) { return r.expires_at && r.expires_at - m.now < 3600000; }).length;
      var pool = show === 'owner' ? atOwner : show === 'coordinator' ? atCoord : decided;
      var list = pool.filter(function (r) { return kind === 'all' || r.kind === kind || (kind === 'approval' && r.kind === 'launch'); });
      list.sort(function (a, b) { return show === 'decided' ? (b.closed_at || 0) - (a.closed_at || 0) : (a.expires_at || 0) - (b.expires_at || 0); });
      var r = requestById(m, selected);
      if (r && list.indexOf(r) < 0 && !isOpen(r) && show !== 'decided') { /* keep the answered one open */ } else if (!r || list.indexOf(r) < 0) r = list[0];
      if (r) selected = r.id;
      var reviewArt = review && r && (r.files || []).indexOf(review) >= 0 ? m.artifacts[review] : null;
      if (!scope.project && !(reviewArt && full)) {
        rootNode.appendChild(h('div', { class: 'page-head d16-head' },
          h('div', null, h('h1', { text: 'Approvals' }), h('p', { class: 'd16-lede' }, atOwner.length + ' wait for you', soon ? h('span', { class: 'd16-lede-urgent', text: ' · ' + soon + ' expires within the hour' }) : null)),
          h('div', { class: 'd16-head-tools' }, h('label', { class: 'd16-search' }, UI.icon('filter'), h('input', { type: 'search', placeholder: 'Search questions', 'aria-label': 'Search questions' })))));
      }
      var bar = h('div', { class: 'd16-filterbar' },
        seg([['owner', phone() ? 'For you' : 'Waiting on you', atOwner.length], ['coordinator', phone() ? 'Coordinators' : 'On coordinators', atCoord.length], ['decided', 'Decided', decided.length]], show, function (s) { show = s; selected = ''; review = ''; replaceQuery({ show: s === 'owner' ? '' : s, request: '', review: '' }); draw(m); }, 'Show'),
        h('div', { class: 'd16-kinds' }, [['all', 'All'], ['decision', 'Decisions'], ['approval', 'Approvals'], ['check', 'Checks']].map(function (k) {
          return h('button', { type: 'button', class: 'd16-chip' + (kind === k[0] ? ' on' : ''), 'aria-pressed': String(kind === k[0]), text: k[1], onclick: function () { kind = k[0]; draw(m); } });
        })));
      var queue = h('div', { class: 'd16-queue', role: 'list' });
      list.forEach(function (x) { queue.appendChild(queueRow(m, x, desk() && r && x.id === r.id, function (y) { selected = y.id; review = ''; replaceQuery({ request: y.id, review: '' }); draw(m); })); });
      if (!list.length) queue.appendChild(h('div', { class: 'd16-clear' }, h('span', { class: 'd16-check big' }, UI.icon('approvals')), h('strong', { text: show === 'owner' ? 'Nothing waits for your decision.' : 'Nothing here.' }), h('span', { class: 'sub', text: 'New questions arrive here and on your phone.' })));
      var onReview = function (id) {
        if (!desk()) { root.location.hash = '#/approvals/' + encodeURIComponent(r.id) + '/review/' + encodeURIComponent(id); return; }
        review = review === id ? '' : id; replaceQuery({ review: review }); draw(m);
      };
      var common = { review: review, onReview: onReview, onChange: function () { draw(m); }, onAnswered: function () { load(true).then(draw); } };
      if (desk() && reviewArt) {
        var v = viewer(m, reviewArt, { notes: true, annotate: true, full: full, onFull: function () { full = !full; draw(m); }, onClose: function () { review = ''; full = false; replaceQuery({ review: '' }); draw(m); }, onChange: function () { draw(m); } });
        rootNode.appendChild(h('div', { class: 'd16-review' + (full ? ' full' : '') },
          h('div', { class: 'd16-review-doc' }, v.node),
          h('div', { class: 'd16-review-rail' }, decisionPane(m, r, Object.assign({ rail: true }, common)))));
        return;
      }
      var layout = h('div', { class: 'd16-split approvals' }, h('div', { class: 'd16-split-list' }, bar, queue));
      if (desk()) {
        layout.appendChild(h('div', { class: 'd16-split-pane' }, r ? decisionPane(m, r, common) : h('div', { class: 'd16-empty-pane' })));
      }
      rootNode.appendChild(layout);
    }
    seedNotes();
    load().then(draw);
    var onResize = function () { load().then(draw); };
    root.addEventListener('resize', onResize);
    return function () { gone = true; root.removeEventListener('resize', onResize); };
  }

  // decisionView is a request's own page on a phone (and a link's target on a desk, which opens it in the page).
  function decisionView(host, params) {
    var gone = false;
    var node = h('div', { class: 'd16 d16-decision-page' }, UI.loading());
    host.appendChild(node);
    seedNotes();
    function draw(m) {
      if (gone) return;
      var r = requestById(m, params.id);
      U.clear(node);
      if (!r) { node.appendChild(UI.errorBox('This request is not known to the console.')); return; }
      if (desk() && !params.review) { U.clear(host); approvalsView(host, { request: r.id }); return; }
      if (desk() && params.review) { U.clear(host); approvalsView(host, { request: r.id, review: params.review }); return; }
      if (params.review) {
        var art = m.artifacts[params.review];
        var answerBar = h('div', { class: 'd16-answer-bar' },
          h('button', { type: 'button', class: 'btn primary', text: isOpen(r) ? 'Answer…' : 'Answered', disabled: !isOpen(r), onclick: function () { sheet(); } }));
        var v = viewer(m, art, { notes: true, annotate: true, onClose: function () { root.location.hash = '#/approvals/' + encodeURIComponent(r.id); }, onChange: function () {} });
        node.appendChild(h('div', { class: 'd16-phone-review' }, v.node, answerBar));
        var sheet = function () {
          var d = UI.sheet('Answer', h('div', { class: 'd16-sheet-answer' }, h('p', { class: 'd16-sheet-q', text: r.question }), answerBox(m, r, notesFor(m, r), { onAnswered: function () { d.close(); root.location.hash = '#/approvals/' + encodeURIComponent(r.id); } })));
        };
        return;
      }
      node.appendChild(decisionPane(m, r, { back: '#/approvals', onReview: function (id) { root.location.hash = '#/approvals/' + encodeURIComponent(r.id) + '/review/' + encodeURIComponent(id); }, onAnswered: function () { load(true).then(draw); } }));
    }
    load().then(draw);
    return function () { gone = true; };
  }

  // --- a project's tabs ---

  function artifactsView(host, scope) {
    var node = h('div', { class: 'd16 d16-artifacts' }, UI.loading());
    host.appendChild(node);
    load().then(function (m) {
      U.clear(node);
      var arts = Object.keys(m.artifacts).map(function (k) { return m.artifacts[k]; }).filter(function (a) { return (!scope.project || a.project === scope.project) && !(a.versions.length > 1 && a.id !== a.versions[a.versions.length - 1]); });
      arts.sort(function (a, b) { return b.at - a.at; });
      var groups = {};
      arts.forEach(function (a) { var k = a.item || ''; (groups[k] = groups[k] || []).push(a); });
      node.appendChild(h('div', { class: 'd16-filterbar' }, seg([['all', 'All', arts.length], ['image', 'Images'], ['doc', 'Documents'], ['html', 'Prototypes']], 'all', function () {}, 'Type'),
        h('span', { class: 'sub', text: 'Files the sessions shared, kept 30 days; pin one to keep it.' })));
      Object.keys(groups).sort(function (a, b) { return a ? (b ? a.localeCompare(b) : -1) : 1; }).forEach(function (k) {
        node.appendChild(h('div', { class: 'd16-section-head' }, k ? itemChip(m, scope.project || groups[k][0].project, k, true) : h('h3', { text: 'Not about a task' }), h('span', { class: 'sub', text: groups[k].length + (groups[k].length === 1 ? ' file' : ' files') })));
        node.appendChild(h('div', { class: 'd16-gallery' }, groups[k].map(function (a) { return card(m, a, function (x) { lightbox(m, x); }); })));
      });
      if (!arts.length) node.appendChild(h('p', { class: 'note empty', text: 'No file shared in this project yet.' }));
    });
    return function () {};
  }

  // projectTabs answers the extra tabs of a project's page: [key, label, count promise, mount(host)].
  function projectTabs(p) {
    var counts = load().then(function (m) {
      return {
        inbox: m.threads.filter(function (t) { return t.project === p.slug && t.waiting; }).length,
        approvals: m.requests.filter(function (r) { return r.project === p.slug && r.state === 'at_owner'; }).length,
        artifacts: Object.keys(m.artifacts).filter(function (k) { return m.artifacts[k].project === p.slug; }).length,
      };
    });
    return [
      ['inbox', 'Inbox', counts.then(function (c) { return c.inbox; }), function (host) { return inboxView(host, {}, { project: p.slug }); }],
      ['approvals', 'Approvals', counts.then(function (c) { return c.approvals; }), function (host) { return approvalsView(host, {}, { project: p.slug }); }],
      ['artifacts', 'Artifacts', counts.then(function (c) { return c.artifacts; }), function (host) { return artifactsView(host, { project: p.slug }); }],
    ];
  }

  // --- a work item's conversation ---

  function itemConversation(p, item) {
    var node = h('section', { class: 'd16 d16-item-conv' }, h('h3', { text: 'Conversation' }), UI.loading());
    seedNotes();
    load().then(function (m) {
      U.clear(node);
      var reqs = m.requests.filter(function (r) { return r.project === p.slug && r.item === item.id; });
      var threads = m.threads.filter(function (t) { return t.project === p.slug && t.item === item.id; });
      var arts = Object.keys(m.artifacts).map(function (k) { return m.artifacts[k]; }).filter(function (a) { return a.project === p.slug && a.item === item.id && !(a.versions.length > 1 && a.id !== a.versions[a.versions.length - 1]); });
      node.appendChild(h('div', { class: 'd16-section-head' }, h('h3', { text: 'Conversation' }), h('span', { class: 'sub', text: [reqs.length ? reqs.length + (reqs.length === 1 ? ' decision' : ' decisions') : '', threads.length ? threads.length + (threads.length === 1 ? ' thread' : ' threads') : '', arts.length ? arts.length + (arts.length === 1 ? ' file' : ' files') : ''].filter(Boolean).join(' · ') })));
      if (!reqs.length && !threads.length && !arts.length) { node.appendChild(h('p', { class: 'note', text: 'No message, decision or file names this item yet.' })); return; }
      reqs.forEach(function (r) { node.appendChild(queueRow(m, r, false)); });
      threads.forEach(function (t) { node.appendChild(threadRow(m, t, false)); });
      if (arts.length) node.appendChild(h('div', { class: 'd16-cards' }, arts.map(function (a) { return card(m, a, function (x) { lightbox(m, x); }, { small: true }); })));
    });
    return node;
  }

  // routes answers the prototype's routes, tried before the app's own.
  function routes() {
    return [
      { re: /^inbox$/, nav: 'inbox', wide: true, view: function (el, mm, q) { return inboxView(el, q); } },
      { re: /^inbox\/([^/]+)$/, nav: 'inbox', wide: true, title: 'Conversation', up: '#/inbox', view: function (el, mm) { return threadView(el, { id: mm[1] }); } },
      { re: /^approvals$/, nav: 'approvals', wide: true, view: function (el, mm, q) { return approvalsView(el, q); } },
      { re: /^approvals\/([^/]+)$/, nav: 'approvals', wide: true, title: 'Decision', up: '#/approvals', view: function (el, mm) { return decisionView(el, { id: mm[1] }); } },
      { re: /^approvals\/([^/]+)\/review\/([^/]+)$/, nav: 'approvals', wide: true, title: 'Review', immersive: true, up: function (mm) { return '#/approvals/' + encodeURIComponent(mm[1]); }, view: function (el, mm) { return decisionView(el, { id: mm[1], review: mm[2] }); } },
    ];
  }

  // parts are the pieces proposal 0017's prototype (design-projects.js) draws a project's Overview with.
  var parts = { load: load, avatar: avatar, seg: seg, queueRow: queueRow, threadRow: threadRow, itemChip: itemChip, isOpen: isOpen, seedNotes: seedNotes };
  root.LabDesign = { on: on, routes: routes, projectTabs: projectTabs, itemConversation: itemConversation, parts: parts };
})(window);
