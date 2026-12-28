// The owner's conversation with one session, in the Sessions radar's panel (messaging.md, "Conversation with a session";
// console-api.md, "The radar", "Conversation"): both ways, with an optional newest-first radar order, older pages on
// demand, a live refresh that replaces only what changed and keeps the owner's place, and a composer that sends to the
// session and replies to what waits for the owner. The first half is pure and tested by conversation.test.js; the
// second is the DOM.
(function (root) {
  'use strict';
  var Sel = root.LabSelection || (typeof require === 'function' ? require('./selection.js') : {});

  var PAGE = 20;            // messages in a page, and in the first read
  var MOST = 100;           // the most one read of the route answers
  var BOTTOM_SLACK = 24;    // a list this close to its end is at its end
  var SETTLE_MS = 250;      // how long a pin stays before the conversation is read
  var FALLBACK_MS = 30000;  // the live refresh's fallback poll
  var LINES = 12;           // lines of a body before "Show more"
  var QUOTE_CHARS = 60;     // characters of the message a reply names
  var MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

  // --- order, merge and scroll ---

  function older(a, b) { return a.created_at < b.created_at || (a.created_at === b.created_at && a.id < b.id); }
  function byAge(a, b) { return older(a, b) ? -1 : older(b, a) ? 1 : 0; }

  // oldestFirst puts a page, which the route answers newest first, in reading order.
  function oldestFirst(page) { return (page || []).slice().sort(byAge); }

  // merge applies a refresh to the loaded messages (oldest first). fresh is the newest page the refresh read; more says
  // that older messages exist beyond it. What the refresh read replaces what the list held of that range, so a message
  // that is gone leaves; what is older than the range stays. The answer has the new list, and the IDs of the messages
  // that are new and of those whose updated_at moved.
  function merge(current, fresh, more) {
    var incoming = oldestFirst(fresh);
    var had = {};
    (current || []).forEach(function (m) { had[m.id] = m; });
    var added = [], changed = [];
    incoming.forEach(function (m) {
      if (!had[m.id]) added.push(m.id);
      else if (had[m.id].updated_at !== m.updated_at) changed.push(m.id);
    });
    var kept = [];
    if (more && incoming.length) kept = (current || []).filter(function (m) { return older(m, incoming[0]); });
    return { messages: kept.concat(incoming), added: added, changed: changed };
  }

  // prepend puts an older page above the loaded messages, once each.
  function prepend(current, page) {
    var have = {};
    (current || []).forEach(function (m) { have[m.id] = true; });
    return oldestFirst((page || []).filter(function (m) { return !have[m.id]; })).concat(current || []);
  }

  // limitFor is how many messages a refresh reads: as many as are loaded, a page at least and at most the route's.
  function limitFor(loaded) { return Sel.refreshLimit(loaded, PAGE, MOST); }

  // atBottom says whether a scroll position {scrollTop, scrollHeight, clientHeight} is at the foot of the list.
  function atBottom(m) { return m.scrollHeight - m.scrollTop - m.clientHeight <= BOTTOM_SLACK; }

  // refreshPlan says what a refresh does to the scroll: a list at its foot stays there, so a new reply shows at once;
  // any other keeps its place, and a new message offers the "New messages" button.
  function refreshPlan(wasAtBottom, result) {
    return { scroll: wasAtBottom ? 'bottom' : 'keep', notice: !wasAtBottom && result.added.length > 0 };
  }

  // tickets numbers the reads of one kind so that only the newest answer is applied: take starts one, live says whether a
  // ticket is still the newest, and drop makes every ticket taken so far stale.
  function tickets() {
    var n = 0;
    return { take: function () { return ++n; }, live: function (t) { return t === n; }, drop: function () { n++; } };
  }

  // anchoredTop is the scroll position that keeps what the owner was looking at in place when older messages take
  // room above it: the list was `before` tall and is `after` tall now.
  function anchoredTop(top, before, after) { return top + (after - before); }

  // --- messages ---

  function isOwner(m) { return !!m && !!m.from && m.from.kind === 'owner'; }

  function pad(n) { return n < 10 ? '0' + n : String(n); }

  // timeLabel is a message's time as HH:MM, with the date when it is not today.
  function timeLabel(ms, now) {
    var d = new Date(ms), n = new Date(now === undefined ? Date.now() : now);
    var clock = pad(d.getHours()) + ':' + pad(d.getMinutes());
    if (d.getFullYear() === n.getFullYear() && d.getMonth() === n.getMonth() && d.getDate() === n.getDate()) return clock;
    return MONTHS[d.getMonth()] + ' ' + d.getDate() + ', ' + clock;
  }

  // The words of an owner's message's delivery, in the colours the state badges use elsewhere.
  var STATE_WORDS = {
    queued: ['Queued', 'muted'], at_worker: ['At machine', 'muted'], handed_off: ['Handed off', 'accent'], admitted: ['Delivered', 'ok'],
    replied: ['Replied', 'ok'], refused: ['Refused', 'bad'], expired: ['Expired', 'dim'],
  };

  // statusOf is what a message's head says of it besides its sender and time: for the owner's, its delivery (a refused
  // one with its reason); for the session's, Needs answer while it waits for an answer, and Notice for a notice.
  function statusOf(m) {
    var out = [];
    if (isOwner(m)) {
      var w = STATE_WORDS[m.state];
      if (w) out.push({ text: w[0], kind: w[1], reason: m.state === 'refused' && m.reason ? String(m.reason).replace(/_/g, ' ') : '' });
    } else {
      if (m.needs_answer) out.push({ text: 'Needs answer', kind: 'warn' });
      if (m.kind === 'notice') out.push({ text: 'Notice', kind: 'muted' });
    }
    return out;
  }

  // tagsOf are the links of a message's head to the broadcast it belongs to or answers.
  function tagsOf(m) {
    var tags = [];
    if (isOwner(m) && m.broadcast_id) tags.push({ text: 'Broadcast', href: '#/broadcasts/' + encodeURIComponent(m.broadcast_id) });
    if (m.reply_to_broadcast_id) tags.push({ text: 'Reply to your broadcast', href: '#/broadcasts/' + encodeURIComponent(m.reply_to_broadcast_id) });
    return tags;
  }

  // approvalLink is the page that answers a message the conversation cannot: an open owner request, or a launch approval.
  function approvalLink(m) {
    if (Sel.openRequest(m)) return { text: 'Answer in Approvals', href: '#/approvals?request=' + encodeURIComponent(m.request_id) };
    if (m.approval_pending) return { text: 'Decide in Approvals', href: '#/approvals' };
    return null;
  }

  // needsMore says whether a body is long enough to be cut to its first lines.
  function needsMore(body) {
    var text = String(body || '');
    return text.split('\n').length > LINES || text.length > LINES * 80;
  }

  // announcement is what a screen reader hears of the messages a refresh added: those of the session, never the owner's
  // own, one line for one message and a count for several, or '' when there are none.
  function announcement(handle, added) {
    var theirs = (added || []).filter(function (m) { return !isOwner(m); });
    if (!theirs.length) return '';
    if (theirs.length > 1) return theirs.length + ' new messages from ' + handle;
    var chars = Array.from(oneLine(theirs[0].body));
    return handle + ': ' + (chars.length > QUOTE_CHARS ? chars.slice(0, QUOTE_CHARS).join('') + '…' : chars.join(''));
  }

  // sameDraft says whether the composer still holds what a send took: the same text and the same files. A send that
  // finds the draft changed leaves it, since the owner went on typing while it was in flight.
  function sameDraft(sent, now) {
    var a = sent.files || [], b = now.files || [];
    return sent.body === now.body && a.length === b.length && a.every(function (f, i) { return f === b[i]; });
  }

  function unreadIds(messages) { return (messages || []).filter(function (m) { return m.unread; }).map(function (m) { return m.id; }); }

  // matches says whether a live event concerns the conversation with a lane: a message to the lane, or from it to the owner.
  function matches(ev, lane) {
    var d = ev && ev.data;
    if (!ev || ev.type !== 'message.changed' || !d || !lane) return false;
    return d.to_lane_id === lane || (d.from_kind === 'session' && d.from_id === lane);
  }

  // --- the reply ---

  // replyTarget is the message a send replies to: the newest of the session's that waits for the owner, never a
  // pending approval's request or an open owner request's message (Selection.awaiting), or null.
  function replyTarget(messages) {
    var best = null;
    (messages || []).forEach(function (m) {
      if (Sel.awaiting(m) && (!best || older(best, m))) best = m;
    });
    return best;
  }

  function oneLine(text) { return String(text || '').replace(/\s+/g, ' ').trim(); }

  // replyLine is the line above the composer that says which message a send answers.
  function replyLine(m, now) {
    var text = oneLine(m.body), chars = Array.from(text);
    return 'Replying to ' + timeLabel(m.created_at, now) + ' · ' + (chars.length > QUOTE_CHARS ? chars.slice(0, QUOTE_CHARS).join('') + '…' : text);
  }

  // composerState says what the composer offers: off with the reason while the session cannot receive, and Send only
  // for text and when nothing is sending.
  function composerState(info, ended, sending, body) {
    var can = !info || info.can_receive !== false;
    var note = '';
    if (!can) note = (info && info.receive_reason) || (ended ? 'This session has ended.' : 'This session cannot receive messages now.');
    return { enabled: can, note: note, canSend: can && !sending && String(body || '').trim() !== '' };
  }

  // sendArgs are the arguments of the owner's send: to the lane, and as a reply when it is on and something waits.
  function sendArgs(lane, body, target, replyOn) {
    return { to: 'lane:' + lane, body: body, replyTo: replyOn && target ? target.id : null };
  }

  // drafts keeps the text of an unsent message per lane, in memory, so that pinning another session and coming back
  // finds it again.
  function drafts() {
    var kept = Object.create(null);
    return {
      get: function (lane) { return kept[lane] || ''; },
      set: function (lane, text) { if (text) kept[lane] = text; else delete kept[lane]; },
    };
  }
  var DRAFTS = drafts();

  // --- the DOM ---

  // panel builds the conversation of a session ({lane_id, handle, state, ...}). opts: {onNavigate() (called before the
  // "Open in Inbox" link is followed, to leave full screen), newestFirst, disclosureKey}. It answers {node, start(), stop(), destroy()}: start reads
  // the conversation (after the pin settles) and follows it live, stop ends that and keeps what was read.
  function panel(session, opts) {
    opts = opts || {};
    var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, Live = root.LabLive, M = root.LabMessages, h = U.h;
    var lane = session.lane_id;
    var collapsed = false, visible = false;
    try { collapsed = !!opts.disclosureKey && root.localStorage.getItem(opts.disclosureKey) === 'true'; } catch (e) { /* defaults */ }
    var handle = session.handle || U.sessionName(session);
    var messages = [], next = '', info = null, loaded = false, failed = null;
    var replyOn = true, sending = false, started = false, reads = tickets(), olders = tickets(), loadingOlder = false, marked = Object.create(null);
    var settle = null, stopWatch = null, nodes = Object.create(null);

    var heading = h('div', { class: 'conv-head' }, h('h2', { text: 'Conversation' }),
      h('a', { class: 'conv-inbox', href: '#/inbox?lane=' + encodeURIComponent(lane), text: 'Open in Inbox', onclick: function () { if (opts.onNavigate) opts.onNavigate(); } }));
    // The list is a log that announces nothing of its own: a page of messages added at once, the first read or an older
    // page, would be read out whole. The live region beside it says what a refresh added of the session's.
    var list = h('div', { class: 'conv-list', role: 'log', 'aria-live': 'off', 'aria-label': 'Messages with ' + handle, tabindex: '0' });
    var announced = h('div', { class: 'sr-only conv-announce', role: 'status', 'aria-live': 'polite' });
    var olderButton = h('button', { type: 'button', class: 'btn small conv-older hidden', text: 'Older messages', onclick: loadOlder });
    var fresh = h('button', { type: 'button', class: 'btn small primary conv-new hidden', text: 'New messages', onclick: function () { toBottom(); fresh.classList.add('hidden'); } });
    var status = h('div', { class: 'conv-status' });
    var wrap = h('div', { class: 'conv-list-wrap' }, olderButton, list, fresh, announced);
    list.addEventListener('scroll', function () { if (atLatest()) fresh.classList.add('hidden'); });

    // --- the composer ---
    var files = M.attachPicker();
    var textarea = h('textarea', { class: 'conv-text', id: 'conv-text-' + lane, rows: '2', 'aria-label': 'Message ' + handle, spellcheck: 'false' });
    textarea.value = DRAFTS.get(lane);
    var replyNode = h('div', { class: 'conv-reply hidden' });
    var errorLine = h('p', { class: 'form-error conv-error', role: 'alert' });
    var noteLine = h('p', { class: 'note conv-note hidden' });
    var send = h('button', { type: 'button', class: 'btn primary', text: 'Send', onclick: submit });
    var composer = h('form', { class: 'conv-composer', onsubmit: function (e) { e.preventDefault(); submit(); } },
      replyNode, h('label', { class: 'sr-only', for: textarea.id, text: 'Message ' + handle }), textarea, files.node, h('div', { class: 'btn-row conv-send' }, send), errorLine, noteLine);
    files.mount(composer);
    textarea.addEventListener('input', function () { DRAFTS.set(lane, textarea.value); grow(); syncComposer(); });
    textarea.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); submit(); }
    });
    function grow() {
      textarea.rows = 2;
      while (textarea.rows < 8 && textarea.scrollHeight > textarea.clientHeight + 1) textarea.rows++;
    }

    var content = h('div', { id: 'conv-content-' + lane, class: 'conv-content' }, status, wrap, composer);
    var disclosure;
    if (opts.newestFirst) wrap.appendChild(olderButton);
    if (opts.disclosureKey) {
      disclosure = h('button', { type: 'button', class: 'btn small conv-toggle', 'aria-controls': content.id, onclick: function () {
        collapsed = !collapsed;
        try { root.localStorage.setItem(opts.disclosureKey, String(collapsed)); } catch (e) { /* private mode */ }
        syncDisclosure();
        if (collapsed) stop(); else if (visible) start();
      } });
      heading.firstChild.textContent = '';
      heading.firstChild.appendChild(disclosure);
    }
    function syncDisclosure() {
      if (!disclosure) return;
      disclosure.textContent = 'Conversation (' + messages.length + (next ? '+' : '') + ') ' + (collapsed ? '▸' : '▾');
      disclosure.setAttribute('aria-label', (collapsed ? 'Expand' : 'Collapse') + ' conversation, ' + messages.length + (next ? ' or more' : '') + ' messages');
      disclosure.setAttribute('aria-expanded', String(!collapsed));
      content.hidden = collapsed;
    }
    var node = h('section', { class: 'conv', 'aria-labelledby': 'conv-h-' + lane }, heading, content);
    heading.firstChild.id = 'conv-h-' + lane;

    function target() { return replyTarget(messages); }

    function syncComposer() {
      var state = composerState(info, session.state === 'ended', sending, textarea.value);
      textarea.disabled = !state.enabled;
      composer.querySelectorAll('.attach button').forEach(function (b) { b.disabled = !state.enabled; });
      send.disabled = !state.canSend;
      noteLine.textContent = state.note;
      noteLine.classList.toggle('hidden', !state.note);
      var t = state.enabled ? target() : null;
      U.clear(replyNode);
      replyNode.classList.toggle('hidden', !t || !replyOn);
      if (t && replyOn) {
        replyNode.appendChild(h('span', { class: 'conv-reply-text', text: replyLine(t, Date.now()) }));
        replyNode.appendChild(UI.action('button', { type: 'button', class: 'btn small', text: 'Close', 'aria-label': 'Send as a new message', onclick: function () { replyOn = false; syncComposer(); } }));
      }
    }

    function submit() {
      var state = composerState(info, session.state === 'ended', sending, textarea.value);
      if (!state.canSend) return;
      var args = sendArgs(lane, textarea.value, target(), replyOn);
      var picked = files.files();
      sending = true; errorLine.textContent = ''; syncComposer();
      M.uploadAll(picked).then(function (ids) { return API.send(args.to, args.body, args.replyTo, null, ids); }).then(function () {
        sending = false; replyOn = true;
        // What the owner typed while the send was in flight stays.
        if (sameDraft({ body: args.body, files: picked }, { body: textarea.value, files: files.files() })) {
          textarea.value = ''; DRAFTS.set(lane, ''); files.clear(); grow();
        }
        return read({ bottom: true });
      }, function (err) {
        sending = false; errorLine.textContent = UI.messageOf(err); syncComposer();
      }).then(syncComposer);
    }

    // --- the list ---

    function head(m) {
      var own = isOwner(m);
      var line = h('div', { class: 'conv-msg-head' },
        h('strong', { text: own ? 'You' : handle }),
        h('span', { class: 'sub', text: timeLabel(m.created_at, Date.now()) }));
      tagsOf(m).forEach(function (t) { line.appendChild(h('a', { class: 'badge badge-accent conv-tag', href: t.href, text: t.text })); });
      statusOf(m).forEach(function (s) {
        line.appendChild(UI.badge(s.text, s.kind));
        if (s.reason) line.appendChild(h('span', { class: 'sub', text: s.reason }));
      });
      return line;
    }

    function messageNode(m) {
      var own = isOwner(m);
      var body = h('div', { class: 'conv-body' }, root.LabMarkdown.linkFragment(m.body, null, null));
      var more = h('button', { type: 'button', class: 'btn small conv-more hidden', text: 'Show more', 'aria-expanded': 'false' });
      more.addEventListener('click', function () {
        var open = body.classList.toggle('open');
        more.textContent = open ? 'Show less' : 'Show more';
        more.setAttribute('aria-expanded', String(open));
      });
      if (needsMore(m.body)) more.classList.remove('hidden');
      var link = approvalLink(m);
      var el = h('article', { class: 'conv-msg ' + (own ? 'mine' : 'theirs') + (m.unread ? ' unread' : ''), 'data-id': m.id },
        head(m), body, more,
        root.LabFiles ? root.LabFiles.node(m.attachments, own ? null : { lane: lane }) : null,
        link ? h('a', { class: 'btn small', href: link.href, text: link.text }) : null);
      // A body that wraps past its lines is cut by the style; the button shows once it is measured.
      root.requestAnimationFrame(function () { if (body.scrollHeight > body.clientHeight + 1) more.classList.remove('hidden'); });
      return el;
    }

    function nodeFor(m) {
      var sig = m.id + '|' + m.updated_at + '|' + !!m.unread;
      var had = nodes[m.id];
      if (had && had.sig === sig) return had.node;
      var built = messageNode(m);
      nodes[m.id] = { sig: sig, node: built };
      return built;
    }

    // reconcile makes the list hold the nodes in order, moving and replacing only what differs, so that the rest keeps
    // its place under the owner's scroll.
    function reconcile(want) {
      var keep = new Set(want);
      Array.prototype.slice.call(list.children).forEach(function (c) { if (!keep.has(c)) list.removeChild(c); });
      want.forEach(function (n, i) { if (list.children[i] !== n) list.insertBefore(n, list.children[i] || null); });
    }

    function draw() {
      var live = {};
      messages.forEach(function (m) { live[m.id] = true; });
      Object.keys(nodes).forEach(function (id) { if (!live[id]) delete nodes[id]; });
      reconcile((opts.newestFirst ? messages.slice().reverse() : messages).map(nodeFor));
      syncDisclosure();
      olderButton.classList.toggle('hidden', !next);
      U.clear(status);
      if (failed && !loaded) {
        status.appendChild(UI.errorBox(failed));
        status.appendChild(h('button', { type: 'button', class: 'btn small', text: 'Try again', onclick: function () { read({ bottom: true }); } }));
      } else if (!loaded) status.appendChild(UI.loading());
      else if (!messages.length) status.appendChild(h('p', { class: 'note', text: 'No messages with this session yet.' }));
      syncComposer();
    }

    function toBottom() { list.scrollTop = opts.newestFirst ? 0 : list.scrollHeight; }
    function atLatest() { return opts.newestFirst ? list.scrollTop <= BOTTOM_SLACK : atBottom(list); }

    function markRead() {
      if (!started || root.document.hidden) return;
      var ids = unreadIds(messages).filter(function (id) { return !marked[id]; });
      if (!ids.length) return;
      ids.forEach(function (id) { marked[id] = true; });
      API.markRead(ids).then(function () { root.dispatchEvent(new root.Event('atc:inbox-read')); }, function () { ids.forEach(function (id) { delete marked[id]; }); });
    }

    // read reads the newest messages, as many as are loaded, and applies them. opts.bottom puts the list at its foot.
    function read(o) {
      if (collapsed) return Promise.resolve();
      o = o || {};
      var mine = reads.take();
      return API.conversation(lane, { limit: limitFor(messages.length) }).then(function (r) {
        if (!reads.live(mine)) return;
        var previousHeight = list.scrollHeight, previousTop = list.scrollTop;
        var wasLoaded = loaded, stay = !loaded || o.bottom || atLatest();
        var incoming = r.messages || [];
        var overlaps = incoming.some(function (m) { return messages.some(function (cached) { return cached.id === m.id; }); });
        if (messages.length && incoming.length && r.next && !overlaps) {
          messages = [];
          next = '';
          loaded = false;
          stay = true;
          olders.take();
        }
        var result = merge(messages, incoming, !!r.next);
        messages = result.messages;
        // The cursor of the newest read pages past what it read; when the list holds older pages as well, theirs stays.
        if (!r.next) next = '';
        else if (!loaded || result.messages.length <= (r.messages || []).length) next = r.next;
        info = { can_receive: r.can_receive, receive_reason: r.receive_reason };
        loaded = true; failed = null;
        var plan = refreshPlan(stay, result);
        draw();
        if (plan.scroll === 'bottom') toBottom();
        else if (opts.newestFirst) list.scrollTop = anchoredTop(previousTop, previousHeight, list.scrollHeight);
        if (plan.notice) fresh.classList.remove('hidden');
        if (wasLoaded) announced.textContent = announcement(handle, result.messages.filter(function (m) { return result.added.indexOf(m.id) >= 0; }));
        markRead();
      }, function (err) {
        if (!reads.live(mine)) return;
        failed = err;
        if (!loaded) draw();
      });
    }

    // loadOlder reads the page before the oldest message loaded. It has its own tickets: a refresh that starts meanwhile
    // does not cancel it, and its page is applied only while the cursor it read from is still the list's.
    function loadOlder() {
      if (!next || loadingOlder) return;
      var cursor = next, mine = olders.take();
      loadingOlder = true; olderButton.disabled = true;
      API.conversation(lane, { limit: PAGE, cursor: cursor }).then(function (r) {
        loadingOlder = false; olderButton.disabled = false;
        if (!olders.live(mine) || next !== cursor) return;
        var before = list.scrollHeight, top = list.scrollTop;
        messages = prepend(messages, r.messages);
        next = r.next || '';
        draw();
        list.scrollTop = opts.newestFirst ? top : anchoredTop(top, before, list.scrollHeight);
        markRead();
      }, function (err) { loadingOlder = false; olderButton.disabled = false; if (olders.live(mine)) UI.toast(UI.messageOf(err), 'error'); });
    }

    function begin() {
      if (stopWatch) return;
      stopWatch = Live.watch({ types: ['message.'], every: FALLBACK_MS, match: function (ev) { return matches(ev, lane); } }, function () { read(); });
    }

    draw();

    function start() {
      if (started || collapsed) return;
      started = true;
      root.clearTimeout(settle);
      settle = root.setTimeout(function () { settle = null; if (!started) return; read({ bottom: !loaded }); begin(); }, loaded ? 0 : SETTLE_MS);
    }
    function stop() {
      started = false; reads.drop(); olders.drop();
      root.clearTimeout(settle); settle = null;
      if (stopWatch) { stopWatch(); stopWatch = null; }
    }
    return {
      node: node,
      lane: lane,
      // start reads the conversation 250 ms after it is asked for the first time (a pin that is still moving reads
      // nothing), at once when it has been read, and follows the live feed until stop.
      start: function () { visible = true; start(); },
      stop: function () { visible = false; stop(); },
    };
  }

  var C = {
    PAGE: PAGE, MOST: MOST, BOTTOM_SLACK: BOTTOM_SLACK, SETTLE_MS: SETTLE_MS, LINES: LINES, QUOTE_CHARS: QUOTE_CHARS,
    oldestFirst: oldestFirst, merge: merge, prepend: prepend, limitFor: limitFor, atBottom: atBottom, refreshPlan: refreshPlan, anchoredTop: anchoredTop,
    tickets: tickets, announcement: announcement, sameDraft: sameDraft,
    isOwner: isOwner, timeLabel: timeLabel, statusOf: statusOf, tagsOf: tagsOf, approvalLink: approvalLink, needsMore: needsMore, unreadIds: unreadIds,
    matches: matches, replyTarget: replyTarget, replyLine: replyLine, composerState: composerState, sendArgs: sendArgs, drafts: drafts, panel: panel,
  };
  if (typeof module !== 'undefined' && module.exports) module.exports = C; else root.LabConversation = C;
})(typeof window !== 'undefined' ? window : globalThis);
