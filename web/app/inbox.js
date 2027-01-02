// The owner's Inbox (messaging.md, "Owner inbox"; console-api.md, "Web UI"): a list of conversations beside the open
// conversation on a desk, and the conversation as a page of its own on a phone. A conversation is a thread that holds
// messages to the owner; the console's notices fold into one digest row at the end of All. Message bodies are text an
// agent wrote: they go into the page as text, never as markup. The pure parts (conversations, counts, the filter, the
// reply target) are apart from the DOM so that node can test them.
(function (root) {
  'use strict';
  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, Live = root.LabLive, Sel = root.LabSelection;
  var h = U.h;

  var SHOWS = ['all', 'waiting', 'unread'];
  var KEY = 'lab.inbox.filter';
  var DESK = '(min-width: 1024px)';
  var PAGE = 200, MOST = 1000; // a page of messages, and the most the route answers at once (console-api.md, GET /v1/inbox)
  var PROVIDERS = { claude: 'Claude Code', codex: 'Codex' };

  // --- the model ---

  function firstLine(text) {
    var line = String(text || '').split('\n').filter(function (l) { return l.trim(); })[0] || '';
    return line.length > 140 ? line.slice(0, 140) + '…' : line;
  }

  // waits says whether a message waits for the owner: one that a Mark answered or Reply ends (LabSelection.awaiting),
  // or one whose answer is elsewhere, an open request's or a pending approval's (needs_answer).
  function waits(m) { return Sel.awaiting(m) || !!(m && m.needs_answer); }

  function isNotice(m) { return !!(m && m.from && m.from.kind === 'system'); }

  // requestQuestion is what a request's message asks: its body without the first line that names the request.
  function requestQuestion(m) {
    var lines = String(m.body || '').split('\n');
    if (/^\[request /.test(lines[0] || '')) lines.shift();
    return firstLine(lines.join('\n'));
  }

  // conversations groups the inbox's messages (newest first, as GET /v1/inbox answers) into conversations, one per
  // thread, and sets the console's notices apart. ctx: {sessions: {lane id: session}, projects: {id: project}}, to
  // name each conversation's session, role, project and work item. A conversation: {id, party, session, project, item,
  // subject, latest, messages (newest first), files, images, waiting, unread, last}. Conversations come newest first;
  // notices newest first.
  function conversations(messages, ctx) {
    ctx = ctx || {};
    var sessions = ctx.sessions || {}, projects = ctx.projects || {};
    var byId = {}, list = [], notices = [];
    (messages || []).forEach(function (m) {
      if (isNotice(m)) { notices.push(m); return; }
      var c = byId[m.thread_id];
      if (!c) {
        var party = m.from || {};
        var s = party.kind === 'session' && party.id ? sessions[party.id] || null : null;
        // A session's party names it by its title; the Inbox names it by its handle, as the prototype does.
        if (s && s.handle) party = Object.assign({}, party, { handle: s.handle });
        c = byId[m.thread_id] = { id: m.thread_id, party: party, session: s, project: s && s.project_id ? projects[s.project_id] || null : null,
          item: (s && s.issue_ref) || '', subject: '', latest: m, messages: [], files: [], images: [], waiting: false, unread: false, last: m.created_at };
        list.push(c);
      }
      c.messages.push(m);
      if (waits(m)) c.waiting = true;
      if (m.unread) c.unread = true;
      (m.attachments || []).forEach(function (a) {
        c.files.push(a);
        if (/^image\//.test(a.media_type || '') && c.images.length < 2) c.images.push(a);
      });
    });
    list.forEach(function (c) {
      var first = c.messages[c.messages.length - 1];
      c.subject = first.request_id ? requestQuestion(first) : firstLine(first.body) || '(no text)';
    });
    return { list: list, notices: notices };
  }

  // withThread folds a thread read in full (GET /v1/threads/{id}, oldest first) into its conversation: the subject
  // is the thread's first message, and the latest message may be the owner's, which the inbox never holds.
  function withThread(c, thread) {
    var all = (thread && thread.messages) || [];
    if (!c || !all.length) return c;
    var out = Object.assign({}, c);
    var first = all[0], last = all[all.length - 1];
    out.subject = first.request_id ? requestQuestion(first) : firstLine(first.body) || c.subject;
    if (last.created_at >= c.last) { out.latest = last; out.last = last.created_at; }
    return out;
  }

  // counts is the head's line: how many conversations wait for the owner and how many hold an unread message.
  function counts(list) {
    var n = { all: list.length, waiting: 0, unread: 0 };
    list.forEach(function (c) { if (c.waiting) n.waiting++; if (c.unread) n.unread++; });
    return n;
  }

  // matches says whether a conversation has the search's words (in any case) in its subject, its session's handle or
  // name, its project, its item, or the text of a message the view holds.
  function matches(c, q) {
    var words = String(q || '').toLowerCase().split(/\s+/).filter(Boolean);
    if (!words.length) return true;
    var hay = [c.subject, c.party && (c.party.handle || c.party.name), c.session && c.session.handle, c.project && c.project.slug, c.item]
      .concat(c.messages.map(function (m) { return m.body; })).join('\n').toLowerCase();
    return words.every(function (w) { return hay.indexOf(w) >= 0; });
  }

  // shown is the list the filter keeps: All, Waiting on you or Unread, and the search. Waiting conversations come
  // first in no filter: the list keeps the console's order, the one that changed last first. keep is the open
  // conversation: it stays in Waiting on you and Unread once opening it read it or a reply ended its wait, so that
  // opening one never opens the next by itself; the search still leaves it out when it does not match.
  function shown(list, show, q, keep) {
    return list.filter(function (c) {
      var kept = !!keep && c.id === keep;
      if (show === 'waiting' && !c.waiting && !kept) return false;
      if (show === 'unread' && !c.unread && !kept) return false;
      return matches(c, q);
    });
  }

  // digestShown says whether the notices' digest is in the list: only in All, with no search, while the owner's
  // setting keeps it (notices_in_inbox), and when there is a notice.
  function digestShown(notices, show, q, setting) {
    return show === 'all' && !String(q || '').trim() && setting !== false && notices.length > 0;
  }

  // opening is the conversation the desk opens: the one the address names when the list holds it, else the first
  // that waits, else the first.
  function opening(list, id) {
    var named = id ? list.filter(function (c) { return c.id === id; })[0] : null;
    return named || list.filter(function (c) { return c.waiting; })[0] || list[0] || null;
  }

  // replyTarget is the message a reply in a conversation answers: the newest message of the session to the owner,
  // preferring one that waits, so the reply ends its wait. null when no message takes a reply (Reply is then off).
  function replyTarget(messages) {
    var newest = (messages || []).slice().sort(function (a, b) { return b.created_at - a.created_at || (a.id < b.id ? 1 : -1); });
    return newest.filter(function (m) { return Sel.canReply(m) && Sel.awaiting(m); })[0] || newest.filter(Sel.canReply)[0] || null;
  }

  // unreadIds are the IDs of a conversation's unread messages, which opening it marks read.
  function unreadIds(messages) { return (messages || []).filter(function (m) { return m.unread; }).map(function (m) { return m.id; }); }

  function byTime(a, b) { return a.created_at - b.created_at || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0); }

  // paneMessages are the messages a conversation's pane draws, oldest first: the thread read in full, which may be
  // older than the inbox's last read, with the inbox's fresher copy of each message it holds (unread, state) and the
  // inbox's messages the thread does not hold yet. So a thread read before a new message came never hides it, and
  // the pane draws every message that opening it marks read.
  function paneMessages(c, thread) {
    var fresh = {};
    (c.messages || []).forEach(function (m) { fresh[m.id] = m; });
    var seen = {}, out = [];
    ((thread && thread.messages) || []).forEach(function (m) {
      seen[m.id] = true;
      out.push(fresh[m.id] ? Object.assign({}, m, fresh[m.id]) : m);
    });
    (c.messages || []).forEach(function (m) { if (!seen[m.id]) out.push(m); });
    return out.sort(byTime);
  }

  // drawnUnread are the unread messages of the conversation among those the pane drew: the only ones its opening
  // marks read.
  function drawnUnread(c, drawn) {
    var on = {};
    (drawn || []).forEach(function (m) { on[m.id] = true; });
    return unreadIds((c.messages || []).filter(function (m) { return on[m.id]; }));
  }

  // queryOf is the view's filter from the address, else the one remembered: project, lane, show, q; the old
  // unread=1 reads as Unread.
  function queryOf(query, stored) {
    var src = query && ['project', 'lane', 'show', 'unread', 'q'].some(function (k) { return query[k]; }) ? query : (stored || {});
    var f = {};
    if (src.project) f.project = String(src.project);
    if (src.lane) f.lane = String(src.lane);
    var show = src.show || (src.unread ? 'unread' : '');
    if (SHOWS.indexOf(show) > 0) f.show = show;
    if (src.q) f.q = String(src.q);
    return f;
  }

  function roleLabel(s, party) {
    var role = (s && s.role) || '';
    return role || (party && party.kind === 'session' ? 'session' : '');
  }

  // partyMeta is the line under a conversation's title: role, provider and machine.
  function partyMeta(c) {
    var s = c.session || {}, p = c.party || {};
    var provider = PROVIDERS[p.provider || s.provider] || p.provider || s.provider || '';
    var machine = p.machine || s.machine_name || '';
    return [roleLabel(c.session, p), provider, machine ? 'on ' + machine : ''].filter(Boolean).join(' · ');
  }

  function sameParty(a, b) { return !!(a && b && a.kind === 'session' && b.kind === 'session' && a.id && a.id === b.id); }

  function partyName(p) {
    if (!p) return '';
    if (p.kind === 'owner') return 'You';
    if (p.kind === 'system') return 'The console';
    return p.handle || p.name || 'a session';
  }

  // --- small parts ---

  var SHAPES = {
    coordinator: [['circle', { cx: 12, cy: 12, r: 8.5, fill: 'none', stroke: 'currentColor', 'stroke-width': 1.6 }], ['circle', { cx: 12, cy: 12, r: 4.2, fill: 'currentColor' }],
      ['path', { d: 'M12 1.8v3M12 19.2v3M1.8 12h3M19.2 12h3', stroke: 'currentColor', 'stroke-width': 1.6, 'stroke-linecap': 'round' }]],
    worker: [['circle', { cx: 12, cy: 12, r: 6.5, fill: 'currentColor' }]],
    reviewer: [['path', { d: 'M12 3.5 19.4 7.8v8.4L12 20.5 4.6 16.2V7.8z', fill: 'currentColor' }]],
    planner: [['path', { d: 'M12 3.5 19.4 7.8v8.4L12 20.5 4.6 16.2V7.8z', fill: 'none', stroke: 'currentColor', 'stroke-width': 2 }]],
    console: [['circle', { cx: 12, cy: 12, r: 3, fill: 'none', stroke: 'currentColor', 'stroke-width': 1.8 }],
      ['path', { d: 'M12 3v3M12 18v3M3 12h3M18 12h3M5.6 5.6l2.1 2.1M16.3 16.3l2.1 2.1M5.6 18.4l2.1-2.1M16.3 7.7l2.1-2.1', stroke: 'currentColor', 'stroke-width': 1.8, 'stroke-linecap': 'round' }]],
  };

  // markRole is the shape a party's mark takes: a coordinator's station, a reviewer's or planner's hexagon, the
  // console's gear, else a worker's dot.
  function markRole(party, session) {
    if (!party || party.kind === 'system') return 'console';
    if (party.kind === 'owner') return 'owner';
    var role = (session && session.role) || '';
    if (role === 'coordinator' || /^coordinator/.test(String(party.address || ''))) return 'coordinator';
    if (role === 'reviewer' || role === 'planner') return role;
    return 'worker';
  }

  // mark is a party's mark: the role's shape in the project's colour.
  function mark(party, session, project, size) {
    var role = markRole(party, session);
    var node = h('span', { class: 'ib-mark' + (size ? ' ib-mark-' + size : ''), 'aria-hidden': 'true', 'data-role': role });
    var NS = 'http://www.w3.org/2000/svg';
    var svg = document.createElementNS(NS, 'svg');
    svg.setAttribute('viewBox', '0 0 24 24');
    if (role === 'owner') {
      var t = document.createElementNS(NS, 'text');
      [['x', 12], ['y', 16.5], ['text-anchor', 'middle'], ['font-size', 13], ['font-weight', 700], ['fill', 'currentColor']].forEach(function (a) { t.setAttribute(a[0], String(a[1])); });
      t.textContent = 'Y';
      svg.appendChild(t);
    } else {
      SHAPES[role].forEach(function (s) {
        var el = document.createElementNS(NS, s[0]);
        Object.keys(s[1]).forEach(function (k) { el.setAttribute(k, String(s[1][k])); });
        svg.appendChild(el);
      });
    }
    node.appendChild(svg);
    if (project) {
      var dot = UI.projectDot(project);
      ['--proj-h', '--proj-color'].forEach(function (k) { var v = dot.style && dot.style.getPropertyValue ? dot.style.getPropertyValue(k) : ''; if (v) node.style.setProperty(k, v); });
      if (dot.style && dot.style.getPropertyValue && dot.style.getPropertyValue('--proj-color')) node.classList.add('custom');
    }
    return node;
  }

  function projectHref(p) { return '#/projects/' + encodeURIComponent(p.id); }

  function projectChip(p) { return p ? UI.projectChip(p, { href: projectHref(p) }) : null; }

  // itemChip is a conversation's work item: its ID, and its title where there is room, linking to the item on the
  // project's Work page.
  function itemChip(c, full) {
    if (!c.item) return null;
    if (root.LabTaskConversation && c.project) return root.LabTaskConversation.chip(c.project, c.item);
    var title = (c.session && c.session.issue_title) || '';
    var href = c.project ? projectHref(c.project) + '/work?item=' + encodeURIComponent(c.item) : null;
    return h(href ? 'a' : 'span', { class: 'ib-item', href: href, title: title ? c.item + ' · ' + title : c.item },
      h('span', { class: 'ib-item-id', text: c.item }), full && title ? h('span', { class: 'ib-item-title', text: title }) : null);
  }

  function waitsTag(text) { return h('span', { class: 'ib-waits', text: text || 'Waits for you' }); }

  function sessionLink(c) {
    var p = c.party || {};
    if (p.kind === 'session' && p.id && !p.ended) return h('a', { class: 'ib-party', href: U.sessionHref({ handle: p.handle || (c.session && c.session.handle), lane_id: p.id }), text: partyName(p) });
    return h('span', { class: 'ib-party', text: partyName(p) + (p.ended ? ' (ended)' : '') });
  }

  function timeOf(ms) {
    try { return new Date(ms).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' }); } catch (e) { return U.clock(ms); }
  }

  function dayOf(ms, now) {
    var d = new Date(ms), today = new Date(now);
    if (d.toDateString() === today.toDateString()) return 'Today';
    var y = new Date(now - 86400000);
    if (d.toDateString() === y.toDateString()) return 'Yesterday';
    return d.toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric' });
  }

  // seg is the list's segmented control: All, Waiting on you, Unread, each with its count.
  function seg(options, value, onPick) {
    return h('div', { class: 'ib-seg', role: 'tablist', 'aria-label': 'Show' }, options.map(function (o) {
      var on = o[0] === value;
      return h('button', { type: 'button', role: 'tab', class: 'ib-seg-btn' + (on ? ' on' : ''), 'aria-selected': String(on), 'data-show': o[0], onclick: function () { onPick(o[0]); } },
        h('span', { class: 'ib-seg-long', text: o[1] }), o[3] ? h('span', { class: 'ib-seg-short', text: o[3] }) : null,
        h('span', { class: 'ib-count', text: String(o[2]) }));
    }));
  }

  function iconButton(icon, label, onclick, cls) {
    return h('button', { type: 'button', class: 'ib-icon-btn' + (cls ? ' ' + cls : ''), 'aria-label': label, title: label, onclick: onclick }, UI.icon(icon));
  }

  // menu is a small menu of actions behind a "More" button: [label, fn] items, a null item left out.
  function menu(label, items, key) {
    var pop = h('div', { class: 'ib-menu-pop', role: 'menu' });
    var node = h('details', { class: 'ib-menu', 'data-key': key }, h('summary', { class: 'ib-icon-btn', 'aria-label': label, title: label }, UI.icon('more')), pop);
    items.filter(Boolean).forEach(function (it) {
      pop.appendChild(h('button', { type: 'button', role: 'menuitem', class: 'ib-menu-item', text: it[0], onclick: function () { node.open = false; it[1](); } }));
    });
    return node;
  }

  // --- a conversation's row ---

  // snippetOf is a row's latest message as one line of text, without a request's header and without its first line
  // when that line is the subject.
  function snippetOf(m, subject) {
    var lines = String(m.body || '').split('\n');
    if (/^\[request /.test(lines[0] || '')) lines.shift(); // a request's header names it for the agent, not the owner
    while (lines.length && !lines[0].trim()) lines.shift();
    if (lines.length > 1 && firstLine(lines[0]) === subject) lines.shift();
    return lines.join(' ').replace(/`/g, '').replace(/\s+/g, ' ').trim();
  }

  function row(c, opts) {
    var latest = c.latest || {};
    var mine = latest.from && latest.from.kind === 'owner';
    var snippet = (mine ? 'You: ' : '') + snippetOf(latest, c.subject);
    var picked = opts.selecting && c.waiting ? opts.picked(c) : false;
    var node = h('a', { class: 'ib-row' + (opts.active ? ' active' : '') + (c.unread ? ' unread' : '') + (c.waiting ? ' waiting' : '') + (picked ? ' picked' : ''),
      href: '#/inbox/' + encodeURIComponent(c.id), 'data-thread': c.id, role: 'listitem', 'aria-current': opts.active ? 'true' : null,
      onclick: function (e) {
        // A link inside the row (its project or work item) goes where it points, not to the conversation.
        var inner = e.target && e.target.closest ? e.target.closest('a') : null;
        if (inner && inner !== e.currentTarget) return;
        if (opts.selecting) { e.preventDefault(); if (c.waiting) opts.pick(c, !picked); return; }
        if (opts.onOpen && opts.desk()) { e.preventDefault(); opts.onOpen(c); }
      } },
      opts.selecting ? h('input', { type: 'checkbox', class: 'pick ib-pick', checked: picked, disabled: !c.waiting, tabindex: '-1', 'aria-label': 'Select the conversation with ' + partyName(c.party) }) : null,
      mark(c.party, c.session, c.project),
      h('span', { class: 'ib-row-main' },
        h('span', { class: 'ib-row-top' }, h('span', { class: 'ib-row-who', text: partyName(c.party) }), h('span', { class: 'ib-row-time', text: U.ago(c.last, opts.now) })),
        h('span', { class: 'ib-row-subject', text: c.subject }),
        h('span', { class: 'ib-row-snippet', text: snippet }),
        h('span', { class: 'ib-row-tags' }, projectChip(c.project), itemChip(c, false), c.waiting ? waitsTag() : null,
          c.files.length ? h('span', { class: 'ib-files', title: c.files.length + (c.files.length === 1 ? ' file' : ' files') }, UI.icon('attach'), String(c.files.length)) : null)),
      c.images.length ? h('span', { class: 'ib-row-thumbs' }, c.images.map(function (a) { return h('img', { src: API.attachmentURL(a.id), alt: '', loading: 'lazy' }); })) : null,
      c.unread || c.waiting ? h('span', { class: 'ib-dot', title: c.unread ? 'Unread' : 'Waits for you' }) : null);
    return node;
  }

  // --- the notices' digest ---

  // digest is one row for every notice of the console, at the end of All, that opens in place to their one-line
  // texts. A notice that takes a reply keeps its Reply there.
  function digest(notices, open, onToggle, now, onChange) {
    var unread = notices.filter(function (m) { return m.unread; }).length;
    var node = h('div', { class: 'ib-digest' + (open ? ' open' : '') },
      h('button', { type: 'button', class: 'ib-digest-head', 'aria-expanded': String(open), onclick: onToggle },
        mark({ kind: 'system' }),
        h('span', { class: 'ib-row-main' },
          h('span', { class: 'ib-row-top' }, h('span', { class: 'ib-row-who', text: 'Console notices' }), h('span', { class: 'ib-row-time', text: U.ago(notices[0].created_at, now) })),
          h('span', { class: 'ib-row-snippet', text: 'Sessions that ended, launches that failed, loops stopped. None needs an answer.' })),
        h('span', { class: 'ib-count' + (unread ? ' hot' : ''), text: String(notices.length), title: unread ? unread + ' unread' : null }),
        h('span', { class: 'ib-chevron', 'aria-hidden': 'true' }, UI.icon('down'))));
    if (open) {
      node.appendChild(h('ul', { class: 'ib-digest-list' }, notices.map(function (m) {
        var nr = Sel.noticeReply(m);
        return h('li', { class: 'ib-notice' + (m.unread ? ' unread' : ''), 'data-message': m.id },
          h('span', { class: 'ib-row-time', text: U.ago(m.created_at, now) }),
          h('span', { class: 'ib-notice-main' },
            h('span', { class: 'ib-notice-text', text: firstLine(m.body), title: String(m.body || '') }),
            nr ? h('span', { class: 'ib-notice-actions' }, root.LabMessages.noticeReplyNodes(m, nr, onChange)) : null,
            m.reply ? h('span', { class: 'help', text: 'Reply: ' + Sel.replyText(m.reply) }) : null));
      })));
    }
    return node;
  }

  // --- the conversation ---

  function requestRow(m) {
    var open = Sel.openRequest(m);
    return h('a', { class: 'ib-linked', href: '#/approvals?request=' + encodeURIComponent(m.request_id) },
      h('span', { class: 'ib-kind', text: 'Request' }), h('span', { class: 'ib-linked-q', text: requestQuestion(m) }),
      open ? waitsTag('Open in Approvals') : h('span', { class: 'sub', text: m.request_state ? 'Closed' : 'Open in Approvals' }));
  }

  // part is a piece of a bubble that the owner may start something in (a file link's answer, a file read in place). It
  // keeps the node it drew before while its sig is the same, so that a bubble drawn again for its head (a session's
  // name or colour that arrived, a state that changed) moves the piece into the new bubble rather than drawing it again.
  function part(had, name, sig, make) {
    var old = had && had[name];
    return old && old.sig === sig ? old : { sig: sig, node: make() };
  }

  // bubble draws a message's bubble: {node, body, files}, where body and files are the parts to keep (part); had is
  // the same message's entry from the last draw.
  function bubble(m, c, had) {
    var from = sameParty(m.from, c.party) ? c.party : m.from;
    var mine = from && from.kind === 'owner';
    var lane = m.from && m.from.kind === 'session' ? m.from.id : null;
    var closed = Sel.resolutionLabel(m);
    var body = part(had, 'body', JSON.stringify([m.body, lane]), function () {
      return h('div', { class: 'ib-body' }, lane && root.LabBrowse ? root.LabBrowse.pathText(m.body, { lane: lane }) : root.LabMarkdown.linkFragment(m.body, null, null));
    });
    var files = (m.attachments || []).length ? part(had, 'files', JSON.stringify([m.attachments, lane]), function () {
      return h('div', { class: 'ib-msg-files' }, root.LabFiles.node(m.attachments, lane ? { lane: lane } : null));
    }) : null;
    var node = h('article', { class: 'ib-msg' + (mine ? ' mine' : '') + (m.unread ? ' unread' : ''), 'data-message': m.id },
      mine ? null : mark(from, sameParty(from, c.party) ? c.session : null, c.project, 'sm'),
      h('div', { class: 'ib-bubble' },
        h('div', { class: 'ib-msg-head' }, h('strong', { text: partyName(from) }),
          m.broadcast_id && mine ? h('a', { class: 'badge badge-accent', href: '#/broadcasts/' + encodeURIComponent(m.broadcast_id), text: 'Broadcast' }) : null,
          h('span', { class: 'ib-msg-time', text: timeOf(m.created_at), title: U.clock(m.created_at) })),
        m.reply_to_broadcast_id ? h('p', { class: 'note' }, UI.link('#/broadcasts/' + encodeURIComponent(m.reply_to_broadcast_id), 'Reply to your broadcast')) : null,
        body.node,
        files ? files.node : null,
        m.reason ? h('p', { class: 'note', text: 'Not delivered: ' + m.reason.replace(/_/g, ' ') }) : null,
        closed ? h('p', { class: 'ib-closed', text: closed[0].toUpperCase() + closed.slice(1) }) : null,
        m.approval_pending ? h('p', { class: 'ib-msg-foot' }, UI.link('#/approvals', 'Decide in Approvals', 'btn small')) : null));
    return { node: node, body: body, files: files };
  }

  // bubbleSig is what a message's bubble shows but its unread ring, which a redraw changes in place.
  function bubbleSig(m, c) {
    return JSON.stringify([Object.assign({}, m, { unread: null }), c.party, c.session && c.session.role, c.project && c.project.id]);
  }

  // pane draws a conversation: its head, its project and item, the messages oldest first (scrolled to the newest)
  // and the composer. opts: {messages (paneMessages), onChange, now, composer (the conversation's own, kept across
  // redraws), bubbles ({message ID: {sig, node, body, files}}, the bubbles drawn before)}. A message whose bubble did not
  // change keeps its node, and one drawn again for something else (its head) keeps its body and files as they were, and
  // with them what the owner started in them, such as a file link's answer.
  function pane(c, opts) {
    var all = opts.messages;
    var bubbles = opts.bubbles || {}, keptBubbles = {};
    var waiting = all.filter(Sel.awaiting);
    var sessionId = c.party && c.party.kind === 'session' && !c.party.ended ? c.party.id : null;
    function closeAs(as) {
      return function () {
        if (!waiting.length) { UI.toast('Nothing in this conversation waits for you.'); return; }
        UI.run(API.inboxMark(waiting.map(function (m) { return m.id; }), as)).then(function (r) { if (r) { UI.toast(Sel.markOutcome(r, as)); opts.onChange(); } });
      };
    }
    function copyLink() {
      var url = root.location.origin + root.location.pathname + '#/inbox/' + encodeURIComponent(c.id);
      var done = function () { UI.toast('Link copied.'); };
      if (root.navigator && root.navigator.clipboard) root.navigator.clipboard.writeText(url).then(done, function () { UI.toast(url); });
      else UI.toast(url);
    }
    var node = h('section', { class: 'ib-thread', 'aria-label': c.subject, 'data-thread': c.id },
      h('header', { class: 'ib-thread-head' },
        mark(c.party, c.session, c.project, 'lg'),
        h('div', { class: 'ib-thread-titles' },
          h('h2', { class: 'ib-thread-title', text: c.subject }),
          h('div', { class: 'ib-thread-meta' }, sessionLink(c), h('span', { class: 'sub', text: partyMeta(c) }))),
        h('div', { class: 'ib-thread-actions' },
          sessionId ? h('a', { class: 'btn small ib-wide-only', href: U.sessionHref({ handle: c.session && c.session.handle, lane_id: sessionId }), text: 'Session' }) : null,
          waiting.length ? h('button', { type: 'button', class: 'btn small ib-wide-only', text: 'Mark answered', title: 'You answered it elsewhere, such as in the session\'s terminal', onclick: closeAs('answered') }) : null,
          menu('More', [
            sessionId ? ['Open the session', function () { root.location.hash = U.sessionHref({ handle: c.session && c.session.handle, lane_id: sessionId }); }] : null,
            waiting.length ? ['Mark answered', closeAs('answered')] : null,
            waiting.length ? ['Dismiss', closeAs('dismissed')] : null,
            ['Open as a thread', function () { root.location.hash = '#/threads/' + encodeURIComponent(c.id); }],
            ['Copy link', copyLink],
          ], 'ib-thread-menu'))));
    if (c.project || c.item) {
      node.appendChild(h('div', { class: 'ib-context' }, projectChip(c.project), itemChip(c, true),
        c.item ? h('span', { class: 'sub ib-context-note', text: 'Messages, decisions and files about this task show on it.' }) : null));
    }
    var log = h('div', { class: 'ib-log', 'data-scroll-key': 'ib-log' });
    var lastDay = '';
    all.forEach(function (m) {
      var day = dayOf(m.created_at, opts.now);
      if (day !== lastDay) { log.appendChild(h('div', { class: 'ib-day', text: day })); lastDay = day; }
      if (m.request_id && m.from && m.from.kind === 'session') { log.appendChild(requestRow(m)); return; }
      var sig = bubbleSig(m, c), had = bubbles[m.id];
      var b = had && had.sig === sig ? had : Object.assign(bubble(m, c, had), { sig: sig });
      b.node.classList.toggle('unread', !!m.unread);
      keptBubbles[m.id] = b;
      log.appendChild(b.node);
    });
    if (!all.length) log.appendChild(h('p', { class: 'note empty', text: 'This conversation is empty.' }));
    node.appendChild(log);
    var comp = opts.composer || composer();
    comp.update(c, all, opts.onChange);
    node.appendChild(comp.node);
    return { node: node, log: log, bubbles: keptBubbles };
  }

  // composer is the reply box at the foot of a conversation: attach, the text, and Send. The reply answers the
  // newest message of the session (replyTarget), in the thread; with none, it is off with the reason. A conversation
  // keeps one composer across its redraws: update sets the reply target from the messages drawn now, while the
  // text, the chosen files and a send in flight stay. A send in flight takes no other; the text and the files it
  // carried go once the console took it, and stay when it refused it.
  function composer() {
    var st = { c: null, target: null, to: null, onChange: null, busy: false };
    var picker = root.LabMessages.attachPicker();
    var ta = h('textarea', { rows: '1', class: 'ib-input', 'aria-label': 'Reply' });
    var send = h('button', { type: 'submit', class: 'btn primary ib-send' }, UI.icon('send'), h('span', { text: 'Send' }));
    var attach = iconButton('attach', 'Attach files', function () { if (!st.busy) picker.pick(); });
    function grow() { ta.style.height = 'auto'; ta.style.height = Math.min(ta.scrollHeight, 180) + 'px'; }
    function sync() {
      var on = !!st.target;
      ta.placeholder = on ? 'Reply to ' + partyName(st.to) + '…' : 'This conversation takes no reply';
      ta.disabled = !on;
      ta.readOnly = st.busy;
      send.disabled = !on || st.busy;
      attach.disabled = st.busy;
      attach.classList.toggle('hidden', !on);
      form.classList.toggle('busy', st.busy);
    }
    ta.addEventListener('input', grow);
    ta.addEventListener('keydown', function (e) { if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) { e.preventDefault(); submit(); } });
    function submit() {
      var text = ta.value.trim();
      if (!st.target || st.busy || !text) return;
      var target = st.target, to = st.to, files = picker.files(), onChange = st.onChange;
      st.busy = true; sync();
      var note = target.approval_pending ? 'It does not approve or deny the launch: decide it in Approvals.' : Sel.openRequest(target) ? 'It does not answer the request: choose an answer in Approvals.' : '';
      UI.run(root.LabMessages.sendWith(files, null, text, target.id, 'answer')).then(function (r) {
        st.busy = false;
        if (r) { ta.value = ''; grow(); picker.clear(files); }
        sync();
        if (!r) return;
        UI.toast('Reply sent to ' + partyName(to) + '.' + (note ? ' ' + note : ''));
        if (onChange) onChange();
      });
    }
    var form = h('form', { class: 'ib-composer', onsubmit: function (e) { e.preventDefault(); submit(); } },
      h('div', { class: 'ib-composer-files' }, picker.list),
      h('div', { class: 'ib-composer-row' }, attach, picker.inputs(), ta, send));
    picker.mount(form);
    return {
      node: form,
      busy: function () { return st.busy; },
      update: function (c, all, onChange) {
        st.c = c; st.onChange = onChange;
        st.target = replyTarget(all);
        st.to = st.target && sameParty(st.target.from, c.party) ? c.party : st.target && st.target.from;
        sync();
      },
    };
  }

  // --- the view ---

  function storedFilter() {
    try { return JSON.parse(root.localStorage.getItem(KEY) || '{}') || {}; } catch (e) { return {}; }
  }

  function isDesk() { return !root.matchMedia || root.matchMedia(DESK).matches; }

  // inboxView is the Inbox. query: the address's filter and the open conversation (thread). opts.thread opens a
  // conversation as a page of its own (the phone's #/inbox/<thread>).
  function inboxView(host, query) {
    query = query || {};
    var filter = queryOf(query, storedFilter());
    var openId = query.thread || '';
    var chosen = !!openId; // the owner named or chose the open conversation, so the address keeps it
    var paneId = ''; // the conversation the pane draws: the open one while the list shows it
    var gone = false, loaded = [], next = '', reads = Sel.reads();
    var ctx = { sessions: {}, projects: {}, projectList: [] };
    var model = { list: [], notices: [] };
    var threads = {}; // the threads read in full, by ID
    var stale = {}, fetching = {}, gen = 0; // threads the inbox read since, threads being read, and the inbox's reads
    var reading = {}, readDone = {}; // messages being marked read, and those the console marked read
    var composers = {}, bubbles = {}; // each conversation's composer, and the open conversation's bubbles
    var digestOpen = false, selecting = false, selected = {};
    var noticesSetting = true;
    var lede = h('p', { class: 'ib-lede' });
    var search = h('input', { type: 'search', placeholder: 'Search messages', 'aria-label': 'Search messages', value: filter.q || '',
      oninput: function () { if (search.value.trim()) filter.q = search.value; else delete filter.q; drawList(); drawPane(); } });
    var projectSel = h('select', { class: 'ib-select', 'aria-label': 'Project', onchange: function () { setFilter('project', projectSel.value); } }, h('option', { value: '', text: 'All projects' }));
    var laneChip = h('span');
    var barHost = h('div', { class: 'ib-filterbar' });
    var listCol = h('div', { class: 'ib-list', role: 'list', 'data-scroll-key': 'ib-list' });
    var more = h('div', { class: 'ib-more' });
    var paneHost = h('div', { class: 'ib-split-pane' });
    var selectBar = h('div', { class: 'select-bar hidden', role: 'region', 'aria-label': 'Selected conversations' });
    var root_ = h('div', { class: 'ib' },
      h('div', { class: 'page-head ib-head' },
        h('div', { class: 'ib-head-title' }, h('h1', { text: 'Inbox' }), lede),
        h('div', { class: 'ib-head-tools' },
          h('label', { class: 'ib-search' }, UI.icon('filter'), search),
          projectSel,
          UI.link('#/broadcasts', 'Broadcasts', 'btn ib-wide-only'),
          h('button', { class: 'btn primary', type: 'button', text: 'New message', onclick: function () { root.LabMessages.composeDialog().then(function (r) { if (r) load(); }); } }))),
      laneChip,
      h('div', { class: 'ib-split' }, h('div', { class: 'ib-split-list' }, barHost, listCol, more), paneHost),
      selectBar);
    host.appendChild(root_);
    var mq = root.matchMedia ? root.matchMedia(DESK) : null;
    var onMedia = function () { drawList(); drawPane(); };
    if (mq && mq.addEventListener) mq.addEventListener('change', onMedia);

    function keep() {
      var f = Object.assign({}, filter);
      try { root.localStorage.setItem(KEY, JSON.stringify({ project: f.project, lane: f.lane, show: f.show })); } catch (e) { /* private mode: the hash still holds it */ }
      // Before the inbox is read the address keeps the conversation it named; after, the one the pane draws.
      var thread = model.list.length ? paneId : openId;
      if (chosen && thread && isDesk()) f.thread = thread;
      // A late draw after the owner left the Inbox must not pull the address back to it.
      if (gone || !/^#\/inbox(\/|\?|$)/.test(root.location.hash)) return;
      var hash = '#/inbox' + U.query(f);
      if (root.location.hash !== hash && root.history && root.history.replaceState) root.history.replaceState(root.history.state, '', hash);
    }
    function setFilter(k, v) { if (v) filter[k] = v; else delete filter[k]; keep(); reads.reset(); loaded = []; load(); }
    function show() { return filter.show || 'all'; }
    function read() { root.dispatchEvent(new root.Event('atc:inbox-read')); }
    // markRead marks read the messages the owner saw. Once the console took it, they are read here at once (the
    // rows, the head's counts and the filter), and stay read through an inbox read that started before; refused,
    // they stay unread and are tried again when they show again.
    function markRead(ids) {
      ids = ids.filter(function (id) { return !reading[id] && !readDone[id]; });
      if (!ids.length) return;
      ids.forEach(function (id) { reading[id] = true; });
      API.markRead(ids).then(function () {
        ids.forEach(function (id) { delete reading[id]; readDone[id] = true; });
        if (gone) return;
        rebuild(loaded);
        drawList(); drawPane();
        read();
      }, function () { ids.forEach(function (id) { delete reading[id]; }); });
    }
    function applyRead(messages) {
      (messages || []).forEach(function (m) { if (m.unread && readDone[m.id]) m.unread = false; });
    }

    function drawLane() {
      U.clear(laneChip);
      if (!filter.lane) return;
      var s = ctx.sessions[filter.lane];
      laneChip.appendChild(h('div', { class: 'ib-lane' }, h('span', { text: 'Only the session ' }), h('strong', { text: (s && s.handle) || U.shortId(filter.lane) }),
        h('button', { type: 'button', class: 'btn small', text: 'Show every session', onclick: function () { setFilter('lane', ''); } })));
    }

    function drawHead() {
      var n = counts(model.list);
      lede.textContent = n.waiting + ' wait for you · ' + n.unread + ' unread';
    }

    function drawBar() {
      var n = counts(model.list);
      U.clear(barHost);
      barHost.appendChild(seg([['all', 'All', n.all], ['waiting', 'Waiting on you', n.waiting, 'For you'], ['unread', 'Unread', n.unread]], show(), function (s) {
        if (s === 'all') delete filter.show; else filter.show = s;
        keep(); drawList(); drawPane();
      }));
      barHost.appendChild(menu('Inbox actions', [
        [selecting ? 'Stop selecting' : 'Select to answer together', function () { selecting = !selecting; selected = {}; drawList(); }],
        ['Mark all read', function () { UI.run(API.markRead(null, true)).then(function (r) { if (r) { read(); load(); } }); }],
        ['All threads', function () { root.location.hash = '#/threads'; }],
      ], 'ib-list-menu'));
    }

    // rowFor keeps a conversation's row while what it shows is the same, so a refresh moves only the rows whose place
    // changed and draws again only the ones that changed: the keyboard's focus and a press in progress stay, and a
    // kept row's age moves on in place.
    var rows = {};
    function rowFor(c, opts) {
      var sig = JSON.stringify([c.id, c.subject, c.latest && c.latest.id, c.latest && c.latest.body, c.waiting, c.unread, c.files.length,
        c.images.map(function (a) { return a.id; }), c.project && c.project.id, c.item, c.party, opts.active, opts.selecting, opts.selecting && opts.picked(c), c.last]);
      var had = rows[c.id];
      if (had && had.sig === sig) {
        var age = had.node.querySelector && had.node.querySelector('.ib-row-time');
        if (age) age.textContent = U.ago(c.last, opts.now);
        return had.node;
      }
      var node = row(c, opts);
      rows[c.id] = { sig: sig, node: node };
      return node;
    }

    // picked says whether a row's waiting messages are all selected; pick selects or drops them.
    function waitingOf(c) { return c.messages.filter(Sel.awaiting); }
    function picked(c) { var w = waitingOf(c); return w.length > 0 && w.every(function (m) { return selected[m.id]; }); }
    function pick(c, on) { waitingOf(c).forEach(function (m) { if (on) selected[m.id] = true; else delete selected[m.id]; }); drawList(); }

    function drawList() {
      if (gone) return;
      var restore = UI.captureState(root_);
      drawHead(); drawBar();
      var list = shown(model.list, show(), filter.q, openId);
      var desk = isDesk();
      if (desk && model.list.length) {
        // The pane draws the conversation the highlighted row names: the open one while the list shows it, else the
        // one the list opens (as a search that leaves the open one out does), and none while the list is empty. The
        // conversation the page opens by itself stays out of the address; choosing one puts it there.
        var o = opening(list, openId);
        if (o) openId = o.id;
        paneId = o ? o.id : '';
      } else {
        paneId = '';
      }
      keep();
      var now = Date.now(), keepRows = {};
      var nodes = list.map(function (c) {
        keepRows[c.id] = true;
        return rowFor(c, { active: desk && c.id === paneId, now: now, desk: isDesk, selecting: selecting, picked: picked, pick: pick,
          onOpen: function (x) { openId = x.id; chosen = true; drawList(); drawPane(); } });
      });
      Object.keys(rows).forEach(function (id) { if (!keepRows[id]) delete rows[id]; });
      if (!list.length) {
        nodes.push(h('div', { class: 'ib-empty' }, h('span', { class: 'ib-empty-mark' }, UI.icon('check')),
          h('p', { text: filter.q ? 'No conversation matches “' + filter.q.trim() + '”.' : show() === 'waiting' ? 'Nothing waits for you.' : show() === 'unread' ? 'Nothing unread.' : 'No message yet.' })));
      }
      if (digestShown(model.notices, show(), filter.q, noticesSetting)) {
        nodes.push(digest(model.notices, digestOpen, function () {
          digestOpen = !digestOpen;
          if (digestOpen) markRead(unreadIds(model.notices));
          drawList();
        }, Date.now(), load));
      }
      root.LabPlace.placeChildren(listCol, nodes);
      U.clear(more);
      if (next) more.appendChild(h('button', { class: 'btn small', type: 'button', text: 'Older conversations', onclick: loadMore }));
      drawSelect();
      restore();
    }

    function drawSelect() {
      var msgs = [];
      model.list.forEach(function (c) { c.messages.forEach(function (m) { msgs.push(m); }); });
      selected = Sel.prune(selected, msgs);
      var s = Sel.summary(selected, msgs);
      U.clear(selectBar);
      selectBar.classList.toggle('hidden', !selecting);
      if (!selecting) return;
      selectBar.appendChild(h('span', { class: 'select-count', text: s.count ? s.count + ' selected' + (s.sender ? ' from ' + partyName(s.sender) : '') : 'Select the conversations that wait for you' }));
      selectBar.appendChild(h('button', { class: 'btn small select-clear', type: 'button', text: 'Done', onclick: function () { selecting = false; selected = {}; drawList(); } }));
      selectBar.appendChild(h('div', { class: 'btn-row wrap' },
        h('button', { class: 'btn small primary', type: 'button', text: 'Answer together', disabled: !s.canAnswer, title: s.why || null,
          onclick: function () { root.LabMessages.answerDialog(s.messages).then(function (res) { if (res) { selected = {}; selecting = false; load(); } }); } }),
        h('button', { class: 'btn small', type: 'button', text: 'Mark answered', disabled: !s.canMark, onclick: function () { closeSelected(s.ids, 'answered'); } }),
        h('button', { class: 'btn small', type: 'button', text: 'Dismiss', disabled: !s.canMark, onclick: function () { closeSelected(s.ids, 'dismissed'); } })));
      if (s.count && s.why) selectBar.appendChild(h('p', { class: 'help', text: s.why }));
    }

    function closeSelected(ids, as) {
      UI.run(API.inboxMark(ids, as)).then(function (r) { if (r) { UI.toast(Sel.markOutcome(r, as)); selected = {}; selecting = false; load(); } });
    }

    var paneFor = '', paneSig = '';
    // drawPane draws the open conversation on a desk (paneId): the thread read in full merged with the inbox's
    // fresher messages (paneMessages), so the reply target and what it marks read come from what it draws now. A
    // redraw that changes nothing keeps the pane; one that does keeps the conversation's composer, the bubbles that
    // did not change, and the log at the newest message when it was there. A thread the inbox read since is read again.
    function drawPane() {
      if (gone) return;
      if (!isDesk()) { U.clear(paneHost); paneFor = ''; paneSig = ''; return; }
      var c = model.list.filter(function (x) { return x.id === paneId; })[0];
      if (!c) {
        if (paneFor !== '-') { U.clear(paneHost); paneHost.appendChild(h('div', { class: 'ib-pane-empty' }, h('span', { class: 'ib-empty-mark' }, UI.icon('inbox')), h('p', { text: 'Pick a conversation.' }))); }
        paneFor = '-'; paneSig = '';
        return;
      }
      var t = threads[c.id];
      if (!t || stale[c.id]) readThread(c.id);
      var all = paneMessages(c, t);
      var shownC = withThread(c, t);
      var sig = JSON.stringify([c.id, all, shownC.subject, c.party, c.session, c.project && c.project.id]);
      if (sig !== paneSig) {
        var old = paneHost.querySelector && paneHost.querySelector('.ib-log');
        var atEnd = !old || paneFor !== c.id || old.scrollHeight - old.scrollTop - old.clientHeight < 40;
        var keptScroll = old ? old.scrollTop : 0;
        var comp = composers[c.id] || (composers[c.id] = composer());
        var focused = paneFor === c.id && document.activeElement && comp.node.contains && comp.node.contains(document.activeElement) ? document.activeElement : null;
        var p = pane(shownC, { messages: all, onChange: refreshOpen, now: Date.now(), composer: comp, bubbles: paneFor === c.id ? bubbles : {} });
        U.clear(paneHost);
        paneHost.appendChild(p.node);
        if (focused && focused.focus) focused.focus();
        bubbles = p.bubbles;
        paneFor = c.id; paneSig = sig;
        var toEnd = function () { p.log.scrollTop = atEnd ? p.log.scrollHeight : keptScroll; };
        toEnd();
        if (root.requestAnimationFrame) root.requestAnimationFrame(toEnd);
      }
      markRead(drawnUnread(c, all));
    }

    // readThread reads a conversation's thread in full. An answer to a read that an inbox read overtook is kept but
    // stays stale, so the pane reads it again; what the pane draws meanwhile still holds the inbox's messages.
    function readThread(id) {
      if (fetching[id]) return;
      fetching[id] = true;
      var at = gen;
      API.thread(id).then(function (r) {
        delete fetching[id];
        if (gone) return;
        applyRead(r.messages);
        threads[id] = r;
        if (at === gen) delete stale[id];
        var c = model.list.filter(function (x) { return x.id === id; })[0];
        if (c) Object.assign(c, withThread(c, r));
        drawList();
        if (id === paneId) drawPane();
      }, function () { delete fetching[id]; /* the inbox's own messages still show */ });
    }

    function refreshOpen() { load(); }

    function rebuild(messages) {
      applyRead(messages);
      model = conversations(messages, ctx);
      model.list.forEach(function (c) { if (threads[c.id]) Object.assign(c, withThread(c, threads[c.id])); });
      // The owner reads what the open conversation shows: its messages are read once drawn.
    }

    function params(cursor, limit) {
      var p = { limit: limit || PAGE, cursor: cursor || '' };
      if (filter.project) p.project = filter.project;
      if (filter.lane) p.lane = filter.lane;
      return p;
    }

    function load() {
      return reads.refresh(function () {
        return API.inbox(params('', Sel.refreshLimit(loaded.length, PAGE, MOST))).then(function (r) {
          if (gone) return;
          loaded = r.messages || [];
          next = r.next || '';
          // Every thread read before is older than this read: the pane reads the open one again, and another when
          // it opens; until then each draws merged with the inbox's messages.
          gen++;
          Object.keys(threads).forEach(function (id) { stale[id] = true; });
          rebuild(loaded);
          drawList(); drawPane();
        }, function (e) { if (gone) return; U.clear(listCol); listCol.appendChild(UI.errorBox(e)); });
      });
    }
    function loadMore() {
      return reads.more(function (current) {
        if (!next) return;
        return API.inbox(params(next)).then(function (r) {
          if (!current() || gone) return;
          loaded = loaded.concat(r.messages || []);
          next = r.next || '';
          rebuild(loaded);
          drawList();
        }, function (e) { UI.toast(UI.messageOf(e), 'error'); });
      });
    }

    // The sessions and projects name each conversation's role, project and item; the setting says whether the
    // notices' digest shows. The list draws first and again once they are read.
    Promise.all([
      API.projects().catch(function () { return { projects: [] }; }),
      API.sessions({ limit: 1000 }).catch(function () { return { sessions: [] }; }),
      API.settings ? API.settings().catch(function () { return {}; }) : Promise.resolve({}),
    ]).then(function (r) {
      if (gone) return;
      (r[0].projects || []).forEach(function (p) { ctx.projects[p.id] = p; });
      (r[1].sessions || []).forEach(function (s) { ctx.sessions[s.lane_id] = s; });
      noticesSetting = !(r[2] && r[2].settings && r[2].settings.notices_in_inbox === false);
      (r[0].projects || []).filter(function (p) { return !p.archived_at; }).forEach(function (p) {
        projectSel.appendChild(h('option', { value: p.slug, text: p.name || p.slug, selected: filter.project === p.slug || filter.project === p.id }));
      });
      if (filter.project && !projectSel.value) projectSel.appendChild(h('option', { value: filter.project, text: filter.project, selected: true }));
      drawLane();
      rebuild(loaded);
      drawList(); drawPane();
    });
    keep();
    drawLane();
    load();
    var stop = Live.watch({ types: ['message.'], every: 30000 }, load);
    return function () { gone = true; stop(); if (mq && mq.removeEventListener) mq.removeEventListener('change', onMedia); };
  }

  // conversationView is a conversation as a page of its own (#/inbox/<thread>), which a phone opens from the list.
  // On a desk it is the Inbox with that conversation open.
  function conversationView(host, params) {
    var id = params.id;
    if (isDesk()) {
      if (root.history && root.history.replaceState) root.history.replaceState(root.history.state, '', '#/inbox?thread=' + encodeURIComponent(id));
      return inboxView(host, { thread: id });
    }
    var gone = false, ctx = { sessions: {}, projects: {} }, thread = null, inboxMsgs = [];
    var node = h('div', { class: 'ib ib-page' }, UI.loading());
    host.appendChild(node);
    var sig = '', comp = composer(), bubbles = {}, reading = {}, readDone = {};
    // markRead marks read what the page drew; once the console took it, the page draws it read at once.
    function markRead(ids) {
      ids = ids.filter(function (x) { return !reading[x] && !readDone[x]; });
      if (!ids.length) return;
      ids.forEach(function (x) { reading[x] = true; });
      API.markRead(ids).then(function () {
        ids.forEach(function (x) { delete reading[x]; readDone[x] = true; });
        root.dispatchEvent(new root.Event('atc:inbox-read'));
        draw();
      }, function () { ids.forEach(function (x) { delete reading[x]; }); });
    }
    function draw() {
      if (gone || !thread) return;
      var own = (thread.messages || []).filter(function (m) { return m.to && m.to.kind === 'owner'; });
      var byId = {};
      inboxMsgs.forEach(function (m) { byId[m.id] = m; if (readDone[m.id]) m.unread = false; });
      // The thread's messages to the owner carry the inbox's fields (unread) when the inbox holds them.
      var merged = own.map(function (m) { return Object.assign({}, m, byId[m.id] || {}); }).reverse();
      var model = conversations(merged.length ? merged : (thread.messages || []).slice().reverse(), ctx);
      var c = model.list[0];
      if (!c) { U.clear(node); node.appendChild(UI.errorBox('This conversation is not known to the console.')); return; }
      var all = paneMessages(c, thread);
      c = withThread(c, thread);
      var s = JSON.stringify([all, c.subject, c.party, c.session, c.project && c.project.id]);
      if (s !== sig) {
        var old = node.querySelector && node.querySelector('.ib-log');
        var atEnd = !old || old.scrollHeight - old.scrollTop - old.clientHeight < 40;
        var focused = document.activeElement && comp.node.contains && comp.node.contains(document.activeElement) ? document.activeElement : null;
        var p = pane(c, { messages: all, onChange: load, now: Date.now(), composer: comp, bubbles: bubbles });
        U.clear(node);
        node.appendChild(p.node);
        if (focused && focused.focus) focused.focus();
        bubbles = p.bubbles;
        sig = s;
        var toEnd = function () { if (atEnd) p.log.scrollTop = p.log.scrollHeight; };
        toEnd();
        if (root.requestAnimationFrame) root.requestAnimationFrame(toEnd);
      }
      markRead(drawnUnread(c, all));
    }
    function load() {
      return Promise.all([API.thread(id), API.inbox({ limit: 200 }).catch(function () { return { messages: [] }; })]).then(function (r) {
        if (gone) return;
        thread = r[0];
        inboxMsgs = (r[1].messages || []).filter(function (m) { return m.thread_id === id; });
        draw();
      }, function (e) { if (gone) return; U.clear(node); node.appendChild(UI.errorBox(e.status === 404 ? 'This conversation is not known to the console.' : e)); });
    }
    Promise.all([
      API.projects().catch(function () { return { projects: [] }; }),
      API.sessions({ limit: 1000 }).catch(function () { return { sessions: [] }; }),
    ]).then(function (r) {
      (r[0].projects || []).forEach(function (p) { ctx.projects[p.id] = p; });
      (r[1].sessions || []).forEach(function (s) { ctx.sessions[s.lane_id] = s; });
      sig = '';
      draw();
    });
    load();
    var stop = Live.watch({ types: ['message.'], every: 30000 }, load);
    return function () { gone = true; stop(); };
  }

  root.LabInbox = {
    inboxView: inboxView, conversationView: conversationView,
    conversations: conversations, withThread: withThread, counts: counts, matches: matches, shown: shown, digestShown: digestShown,
    opening: opening, replyTarget: replyTarget, snippetOf: snippetOf, unreadIds: unreadIds, paneMessages: paneMessages, drawnUnread: drawnUnread, queryOf: queryOf, partyMeta: partyMeta, markRole: markRole, waits: waits,
  };
})(window);
