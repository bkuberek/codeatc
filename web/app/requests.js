// Owner requests on the Approvals page (owner-requests.md, "The Approvals page"): the logic that node tests (the filters,
// the groups, the badge's sum, the cut of the detail, the expiry text, the buttons a request gets, the comment's size,
// the lines about an escalation and an outcome) and the request card. A card shows the kind and the question, the
// detail as safe markdown (cut after 12 lines), the files, who asked and its project, an escalation, the times, and one
// button per option, all of one weight so no option looks like the default, with an optional comment. Pressing an option
// answers at once, with no confirmation: each option is the asker's own and the answer is a message, not an action of
// the console. Text from a request goes into the page as text, or through markdown.js, never as markup.
(function (root) {
  'use strict';

  var MAX_COMMENT_BYTES = 2000;
  var DETAIL_LINES = 12;
  var DECIDED_DAYS = 7;
  var KIND_LABEL = { decision: 'Decision', approval: 'Approval', check: 'Check' };
  var FILTERS = [['all', 'All'], ['decision', 'Decisions'], ['approval', 'Approvals'], ['check', 'Checks']];
  // Every option button has this class and no other: there is no primary one.
  var OPTION_CLASS = 'btn req-option';
  var COORDINATOR_LINE = 'Answer in the coordinator\'s place';

  function kindLabel(kind) { return KIND_LABEL[kind] || String(kind || 'Request'); }

  function isOpen(r) { return !!r && (r.state === 'at_owner' || r.state === 'at_coordinator'); }

  // matchesFilter says whether something of this kind shows under a filter. The kind of a launch approval is 'launch',
  // which only All and Approvals show.
  function matchesFilter(filter, kind) {
    if (!filter || filter === 'all') return true;
    if (filter === 'approval') return kind === 'approval' || kind === 'launch';
    return kind === filter;
  }

  function filterRequests(list, filter) {
    return (list || []).filter(function (r) { return matchesFilter(filter, r.kind); });
  }

  function filterLaunchApprovals(list, filter) {
    return matchesFilter(filter, 'launch') ? (list || []) : [];
  }

  function oldestFirst(a, b) { return (a.created_at - b.created_at) || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0); }
  function newestClosedFirst(a, b) { return ((b.closed_at || b.updated_at || 0) - (a.closed_at || a.updated_at || 0)) || (a.id < b.id ? 1 : -1); }

  // groups sorts the requests of a filter into what waits on the owner (oldest first), what waits on a coordinator
  // (oldest first) and what is decided (the latest first).
  function groups(list, filter) {
    var kept = filterRequests(list, filter);
    return {
      atOwner: kept.filter(function (r) { return r.state === 'at_owner'; }).sort(oldestFirst),
      atCoordinator: kept.filter(function (r) { return r.state === 'at_coordinator'; }).sort(oldestFirst),
      decided: kept.filter(function (r) { return !isOpen(r); }).sort(newestClosedFirst),
    };
  }

  // sectionOf names the part of the page a request is in: owner, coordinator or decided.
  function sectionOf(r) { return r.state === 'at_owner' ? 'owner' : r.state === 'at_coordinator' ? 'coordinator' : 'decided'; }

  // badgeCount is the badge of Approvals: the launch approvals pending plus the requests at_owner.
  function badgeCount(pendingApprovals, atOwner) {
    function n(v) { v = Number(v); return isFinite(v) && v > 0 ? Math.floor(v) : 0; }
    return n(pendingApprovals) + n(atOwner);
  }

  // closedSince is the `closed_since` of "Show decided": the last 7 days.
  function closedSince(now) { return now - DECIDED_DAYS * 86400000; }

  // truncateDetail cuts a detail after n lines: {text, cut, total}.
  function truncateDetail(text, n) {
    var s = String(text === undefined || text === null ? '' : text).replace(/\r\n?/g, '\n').replace(/\s+$/, '');
    var lines = s.split('\n');
    var max = n || DETAIL_LINES;
    if (lines.length <= max) return { text: s, cut: false, total: lines.length };
    return { text: lines.slice(0, max).join('\n'), cut: true, total: lines.length };
  }

  // inText writes a time ahead: "in 25 min", "in 3 h", "in 2 d", rounded down.
  function inText(ms) {
    var m = Math.floor(ms / 60000);
    if (m < 1) return 'in under 1 min';
    if (m < 60) return 'in ' + m + ' min';
    var hours = Math.floor(m / 60);
    if (hours < 24) return 'in ' + hours + ' h';
    return 'in ' + Math.floor(hours / 24) + ' d';
  }

  // expiryText says when an open request expires ("in 3 h"); '' for one that is closed.
  function expiryText(r, now) {
    if (!isOpen(r) || typeof r.expires_at !== 'number') return '';
    var left = r.expires_at - now;
    return left <= 0 ? 'now' : inText(left);
  }

  // answerModel says what a card offers: one button per option in the asker's order, and the line above them for a
  // request that waits on a coordinator. A closed request offers none.
  function answerModel(r) {
    var open = isOpen(r);
    return {
      open: open,
      options: open ? (r.options || []).map(function (label, index) { return { label: label, index: index }; }) : [],
      heading: r.state === 'at_coordinator' ? COORDINATOR_LINE : '',
    };
  }

  // utf8Length is the size of a string in bytes as UTF-8.
  function utf8Length(s) {
    var n = 0;
    s = String(s || '');
    for (var i = 0; i < s.length; i++) {
      var c = s.charCodeAt(i);
      if (c < 0x80) n += 1;
      else if (c < 0x800) n += 2;
      else if (c >= 0xd800 && c <= 0xdbff && i + 1 < s.length && (s.charCodeAt(i + 1) & 0xfc00) === 0xdc00) { n += 4; i++; }
      else n += 3;
    }
    return n;
  }

  // checkComment answers why a comment is too long, or '' when it is fine.
  function checkComment(text) {
    var n = utf8Length(text);
    return n > MAX_COMMENT_BYTES ? 'The comment is ' + n + ' bytes; at most ' + MAX_COMMENT_BYTES + '.' : '';
  }

  // escalationLine says who escalated a request: {title, text}, or null when nobody did. A coordinator's escalation
  // names it by address with its note; the console's gives its reason.
  function escalationLine(r) {
    var e = r && r.escalation;
    if (!e) return null;
    if (!e.by || e.by === 'system') return { title: 'Escalated by the console', text: e.reason_text || '' };
    var by = e.by.address && /^coordinator:/.test(e.by.address) ? e.by.address : r.project ? 'coordinator:' + r.project : e.by.address || e.by.handle || 'a coordinator';
    return { title: 'Escalated by ' + by, text: e.note || '' };
  }

  // outcomeOf says how a closed request ended: {text, comment}. 'Answered: <option>' names the one chosen; an answer
  // by a coordinator names it.
  function outcomeOf(r) {
    if (r.state === 'answered' && r.answer) {
      var by = r.answer.by && r.answer.by !== 'owner' ? ' (by ' + (r.answer.by.handle || r.answer.by.address || 'a coordinator') + ')' : '';
      return { text: 'Answered: ' + r.answer.option + by, comment: r.answer.comment || '' };
    }
    if (r.state === 'expired') return { text: 'Expired without an answer', comment: '' };
    if (r.state === 'canceled') {
      var why = r.cancel_reason === 'asker' ? ' by the asker' : r.cancel_reason === 'asker_ended' ? ': the asker\'s session ended' : '';
      return { text: 'Canceled' + why, comment: '' };
    }
    return { text: '', comment: '' };
  }

  // refusalOf says what a refused answer means for the card: the message to show, and whether the request is closed
  // for good (the buttons then stay off).
  function refusalOf(err) {
    var code = err && err.code;
    return { message: (err && err.message) || 'The answer was not taken.', final: code === 'request_closed' || code === 'not_found' };
  }

  // --- DOM ---

  // card draws one request. ctx is the sessions' context (projects by ID); state is what the page keeps between its
  // refreshes: {drafts, expanded, answered, refused}; opts: {now, expand, onAnswered, onFile(r, file), noFiles}: onFile opens a
  // file where the page wants it (beside the question), noFiles leaves the files out (the Answer sheet of the review page).
  function card(r, ctx, state, opts) {
    var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, S = root.LabSessions, h = U.h;
    opts = opts || {};
    var now = opts.now || Date.now();
    var model = answerModel(r);
    if (opts.expand) state.expanded[r.id] = true;

    // the title
    var head = h('header', null,
      UI.badge(kindLabel(r.kind), 'accent'),
      h('strong', { class: 'req-title', text: r.question }));

    // the detail, as safe markdown, cut after 12 lines
    var detail = null;
    if (r.detail) {
      var cut = truncateDetail(r.detail, DETAIL_LINES);
      detail = h('div', { class: 'req-detail' });
      var drawDetail = function () {
        U.clear(detail);
        var full = !cut.cut || !!state.expanded[r.id];
        // A code span that names a file opens it in the Files view, read against the asker's directory (files.md, "Links").
        var opts = root.LabBrowse && r.asker && r.asker.lane_id ? { code: root.LabBrowse.codeLink({ lane: r.asker.lane_id }), file: root.LabBrowse.fileLink({ lane: r.asker.lane_id }) } : null;
        detail.appendChild(root.LabMarkdown.render(full ? r.detail : cut.text, null, opts));
        if (cut.cut) {
          detail.appendChild(h('button', { class: 'btn small', type: 'button', text: full ? 'Show less' : 'Show more',
            onclick: function () { state.expanded[r.id] = !full; drawDetail(); } }));
        }
      };
      drawDetail();
    }

    // who asked, and its project
    var a = r.asker || {};
    var known = ctx && ctx.projectsById ? ctx.projectsById : {};
    var projects = Object.create(known);
    if (r.project_id && !known[r.project_id]) projects[r.project_id] = { id: r.project_id, slug: r.project || U.shortId(r.project_id) };
    var asker = h('div', { class: 'req-asker' },
      h('span', { class: 'sub', text: 'Asked by ' }),
      a.handle || a.lane_id ? h('a', { class: 'mono', href: U.sessionHref(a), text: a.handle || U.shortId(a.lane_id) }) : '(unknown)',
      a.role ? h('span', { class: 'sub', text: ' · ' + a.role }) : null,
      a.provider ? h('span', null, ' ', UI.providerBadge(a.provider)) : null,
      a.machine ? h('span', { class: 'sub', text: ' on ' + a.machine }) : null,
      a.ended ? UI.badge('ended', 'dim') : null,
      ' ', S.projectChip({ projectsById: projects }, r.project_id || ''));

    var esc = escalationLine(r);
    var coordinator = r.state === 'at_coordinator' && r.coordinator
      ? h('p', { class: 'note', 'data-role': 'with-coordinator' }, 'With ', h('a', { class: 'mono', href: U.sessionHref(r.coordinator), text: r.coordinator.handle || r.coordinator.address || U.shortId(r.coordinator.lane_id) }), ', its coordinator.')
      : null;

    var expires = expiryText(r, now);
    var times = h('p', { class: 'sub req-times' }, 'Asked ' + U.ago(r.created_at, now) + ' ago' + (expires ? ' · expires ' + expires : ''));

    var foot = h('footer', { class: 'req-answer' });
    var node = h('article', { class: 'message request-card' + (r.state === 'at_owner' ? ' needs-answer' : ''), id: 'request-' + r.id, 'data-request': r.id },
      head, detail, root.LabFiles && !opts.noFiles ? root.LabFiles.node(r.attachments, r.asker ? { lane: r.asker.lane_id } : null,
        { from: a.handle || '', at: r.created_at, onOpen: opts.onFile ? function (f) { opts.onFile(r, f); } : null }) : null, asker, esc ? h('p', { class: 'req-escalation' }, h('strong', { text: esc.title }), esc.text ? [' · ', linked(esc.text)] : null) : null,
      coordinator, times, foot);
    if (opts.expand) node.classList.add('focus');
    if (root.LabNotifications && r.state === 'at_owner') root.LabNotifications.observeAttention(node, 'request', r.id);

    // linked shows text with its URLs as links that open in a new tab (markdown.js, linkText).
    function linked(t) { return root.LabMarkdown.linkFragment(t, null, null); }

    function result(text, comment) {
      U.clear(foot);
      foot.appendChild(h('p', { class: 'req-result', role: 'status', text: text }));
      if (comment) foot.appendChild(h('blockquote', { class: 'quote' }, linked(comment)));
    }

    if (state.answered[r.id]) { result('Answered: ' + state.answered[r.id].option, state.answered[r.id].comment); return node; }
    if (!model.open) { var out = outcomeOf(r); result(out.text, out.comment); return node; }

    // the comment and the buttons
    if (model.heading) foot.appendChild(h('p', { class: 'req-heading', text: model.heading }));
    var problem = h('p', { class: 'error hidden', role: 'alert' });
    var note = h('p', { class: 'error hidden', role: 'alert' });
    var buttons = [];
    var box = h('textarea', { class: 'req-comment', rows: '2', 'aria-label': 'Comment (optional)', placeholder: 'Comment (optional)', 'data-focus-key': 'req-comment-' + r.id });
    box.value = state.drafts[r.id] || '';

    function setNote(text) { note.textContent = text || ''; note.classList.toggle('hidden', !text); }
    function check() {
      var bad = checkComment(box.value);
      problem.textContent = bad;
      problem.classList.toggle('hidden', !bad);
      return bad;
    }
    function lock(on) { buttons.forEach(function (b) { b.disabled = on; }); }
    box.addEventListener('input', function () { state.drafts[r.id] = box.value; check(); });

    // A card drawn while an answer is on its way (a refresh redraws the page) is drawn locked, and answers with the
    // sender when the call settles (state.sending, newState).
    var sending = state.sending[r.id];
    if (sending) sending.cards.push({ done: function (o, c) { result('Answered: ' + o, c); }, fail: function (refusal) { setNote(refusal.message); if (!refusal.final) lock(false); } });

    function answer(option) {
      if (state.sending[r.id] || check()) return;
      var comment = box.value.trim();
      var flight = state.sending[r.id] = { cards: [] };
      flight.cards.push({ done: function (o, c) { result('Answered: ' + o, c); }, fail: function (refusal) { setNote(refusal.message); if (!refusal.final) lock(false); } });
      setNote('');
      lock(true);
      API.answerRequest(r.id, option.label, comment).then(function (res) {
        delete state.sending[r.id];
        state.answered[r.id] = { option: option.label, comment: comment };
        delete state.drafts[r.id];
        delete state.refused[r.id];
        flight.cards.forEach(function (c) { c.done(option.label, comment); });
        UI.toast('Answered: ' + option.label);
        if (opts.onAnswered) opts.onAnswered(res && res.request);
      }, function (err) {
        delete state.sending[r.id];
        var refusal = refusalOf(err);
        state.refused[r.id] = refusal;
        flight.cards.forEach(function (c) { c.fail(refusal); });
      });
    }

    buttons = model.options.map(function (o) {
      return h('button', { class: OPTION_CLASS, type: 'button', text: o.label, 'data-option': String(o.index), onclick: function () { answer(o); } });
    });
    foot.appendChild(box);
    foot.appendChild(problem);
    foot.appendChild(h('div', { class: 'req-options' }, buttons));
    foot.appendChild(note);
    if (state.refused[r.id]) { setNote(state.refused[r.id].message); if (state.refused[r.id].final) lock(true); }
    if (sending) lock(true);
    check();
    return node;
  }

  // newState is what a page keeps between its refreshes, so that a refresh keeps a typed comment, an opened detail, the
  // card that says "Answered", the card that says why an answer was refused and the answers that are on their way.
  function newState() { return { drafts: {}, expanded: {}, answered: {}, refused: {}, sending: {} }; }

  var R = {
    MAX_COMMENT_BYTES: MAX_COMMENT_BYTES, DETAIL_LINES: DETAIL_LINES, KIND_LABEL: KIND_LABEL, FILTERS: FILTERS, OPTION_CLASS: OPTION_CLASS,
    COORDINATOR_LINE: COORDINATOR_LINE, kindLabel: kindLabel, isOpen: isOpen, matchesFilter: matchesFilter, filterRequests: filterRequests,
    filterLaunchApprovals: filterLaunchApprovals, groups: groups, sectionOf: sectionOf, badgeCount: badgeCount, closedSince: closedSince,
    truncateDetail: truncateDetail, expiryText: expiryText, answerModel: answerModel, utf8Length: utf8Length, checkComment: checkComment,
    escalationLine: escalationLine, outcomeOf: outcomeOf, refusalOf: refusalOf, card: card, newState: newState,
  };
  if (typeof module !== 'undefined' && module.exports) module.exports = R; else root.LabRequests = R;
})(typeof window !== 'undefined' ? window : globalThis);
