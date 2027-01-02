// The owner's inbox and the threads (messaging.md, "Owner inbox"; console-api.md, "Messages"). Message bodies are text
// that an agent wrote: they go into the page as text, with their line breaks kept by the style, never as markup. The
// files of a message are shown by files.js, the component that request cards use too. A message that waits for the
// owner can be marked answered (the owner answered elsewhere) or dismissed, and the inbox selects several to mark them
// or to answer one session's messages with one message. The message of an open owner request is none of that: its
// card on the Approvals page answers it, and the message links there ("Answer in Approvals").
(function (root) {
  'use strict';
  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, Live = root.LabLive, Sel = root.LabSelection;
  var h = U.h;

  var STATE_KIND = { queued: 'muted', at_worker: 'muted', handed_off: 'accent', admitted: 'ok', replied: 'ok', refused: 'bad', expired: 'dim' };
  var MAX_FILES = 5, MAX_BYTES = 10 * 1048576, PREVIEW_BYTES = 4 * 1048576;
  var noticeRender = 0;
  var FILTER_KEYS = ['project', 'lane', 'unread'];

  function party(p) {
    if (!p) return '';
    if (p.kind === 'session') return p.name + (p.machine ? ' @' + p.machine : '') + (p.ended ? ' (ended)' : '');
    return p.name || p.kind;
  }

  function partyNode(p) {
    if (p && p.kind === 'session' && !p.ended) return UI.link(U.sessionHref({ handle: p.handle, lane_id: p.id }), party(p));
    return document.createTextNode(party(p));
  }

  // stateBadge shows a message's state, or how the owner closed it without a reply.
  function stateBadge(m) {
    var closed = Sel.resolutionLabel(m);
    return h('span', null, closed ? UI.badge(closed, m.resolution === 'dismissed' ? 'dim' : 'ok') : UI.badge(m.state, STATE_KIND[m.state] || 'muted'),
      m.stale ? UI.badge('stale', 'warn') : null);
  }

  function cut(text, n) { return text.length > n ? text.slice(0, n) + '…' : text; }

  // --- attachments ---

  // attachPicker is the attachments control of a message form: a button for the camera or the photo library, one
  // for any file, and a paste of an image anywhere in the form. It keeps the files until the form is sent.
  function attachPicker() {
    var files = [];
    var list = h('div', { class: 'attach-list' });

    function add(picked) {
      Array.prototype.forEach.call(picked || [], function (f) {
        if (files.length >= MAX_FILES) { UI.toast('A message carries at most ' + MAX_FILES + ' files.', 'error'); return; }
        if (!f.size) { UI.toast((f.name || 'The file') + ' is empty.', 'error'); return; }
        if (f.size > MAX_BYTES) { UI.toast((f.name || 'The file') + ' is larger than 10 MiB.', 'error'); return; }
        files.push(f);
      });
      draw();
    }

    function draw() {
      U.clear(list);
      files.forEach(function (f, i) {
        var chip = h('span', { class: 'attach-chip' });
        if (/^image\//.test(f.type) && f.size <= PREVIEW_BYTES && root.FileReader) {
          var img = h('img', { class: 'thumb small', alt: '' });
          var reader = new root.FileReader();
          reader.onload = function () { img.src = reader.result; };
          reader.readAsDataURL(f);
          chip.appendChild(img);
        }
        chip.appendChild(h('span', { text: (f.name || 'pasted image') + ' (' + U.bytes(f.size) + ')' }));
        chip.appendChild(UI.action('button', { type: 'button', class: 'btn small', 'aria-label': 'Remove ' + (f.name || 'file'), text: '×',
          onclick: function () { files.splice(i, 1); draw(); } }));
        list.appendChild(chip);
      });
    }

    function picker(accept) {
      var input = h('input', { type: 'file', accept: accept, multiple: true, class: 'hidden', onchange: function () { add(input.files); input.value = ''; } });
      return input;
    }
    var photo = picker('image/*');
    var any = picker('image/*,text/plain,text/markdown,text/html,application/pdf,.txt,.md,.markdown,.html,.htm,.log,.pdf,.heic');
    var node = h('div', { class: 'attach' },
      h('div', { class: 'btn-row wrap' },
        UI.action('button', { type: 'button', class: 'btn small', text: 'Add photo', onclick: function () { photo.click(); } }),
        UI.action('button', { type: 'button', class: 'btn small', text: 'Add file', onclick: function () { any.click(); } }), photo, any),
      list,
      h('span', { class: 'help', text: 'Up to 5 files of 10 MiB each: images, plain text, markdown, HTML or PDF. You can also paste an image.' }));

    return {
      node: node,
      files: function () { return files.slice(); },
      clear: function () { files = []; draw(); },
      mount: function (form) {
        form.addEventListener('paste', function (e) {
          var cd = e.clipboardData;
          if (!cd || !cd.files || !cd.files.length) return;
          e.preventDefault();
          add(cd.files);
        });
      },
    };
  }

  // attachField is the picker as a field of UI.form.
  function attachField(picker) {
    return { name: 'files', label: 'Attachments', type: 'custom', node: picker.node, get: picker.files, mount: picker.mount };
  }

  // uploadAll uploads the picked files one by one, and answers their IDs.
  function uploadAll(files) {
    var ids = [];
    return (files || []).reduce(function (p, f) {
      return p.then(function () { return API.uploadAttachment(f).then(function (r) { ids.push(r.attachments[0].id); }); });
    }, Promise.resolve()).then(function () { return ids; });
  }

  // sendWith uploads the picked files and then sends the message that names them.
  function sendWith(files, to, body, replyTo, kind) {
    return uploadAll(files).then(function (ids) { return API.send(to, body, replyTo, kind, ids); });
  }

  // --- dialogs ---

  // address menu: what the directory offers, as options of a select.
  function addressOptions() {
    return API.directory().then(function (d) {
      var options = [];
      (d.projects || []).forEach(function (p) {
        if (p.coordinator) options.push([p.coordinator, 'Coordinator of ' + p.slug]);
        if (p.broadcast) options.push([p.broadcast, 'Everyone in ' + p.slug + ' (' + p.live + ' live)']);
      });
      (d.sessions || []).forEach(function (s) {
        if (!s.addresses || !s.addresses.length) return;
        options.push([s.addresses[0], (s.name || s.provider + ' ' + U.shortId(s.lane_id)) + ' · ' + s.machine + (s.can_receive ? '' : ' (cannot receive)')]);
      });
      return options;
    }, function () { return []; });
  }

  function composeDialog() {
    return addressOptions().then(function (options) {
      var files = attachPicker();
      return UI.form({
        title: 'New message',
        submit: 'Send',
        intro: 'Plain text, at most 8 KiB, and up to 5 files. Do not put secrets in it.',
        fields: [
          { name: 'to', label: 'To', type: 'select', options: [['', 'Choose…']].concat(options) },
          { name: 'other', label: 'Or an address', placeholder: 'lane:…, name:…, coordinator:…, project:…', help: 'Overrides the choice above.' },
          { name: 'kind', label: 'Kind', type: 'select', value: 'instruction', options: [['instruction', 'Instruction'], ['notice', 'Notice']] },
          { name: 'body', label: 'Message', type: 'textarea', rows: 6, required: true },
          attachField(files),
        ],
        onSubmit: function (v) {
          var to = v.other.trim() || v.to;
          if (!to) throw new Error('Choose who the message is for.');
          return sendWith(v.files, to, v.body, null, v.kind);
        },
      });
    }).then(function (res) { if (res) UI.toast('Message sent.'); return res; });
  }

  // bodyNodes is a message's body: its URLs as links, and for a session's, its code spans that name a file as links.
  function bodyNodes(m) {
    if (m.from && m.from.kind === 'session' && m.from.id && root.LabBrowse) return root.LabBrowse.pathText(m.body, { lane: m.from.id });
    return root.LabMarkdown.linkFragment(m.body, null, null);
  }

  // quoted is a message's body cut to n characters, with its URLs as links.
  function quoted(body, n) { return root.LabMarkdown.linkFragment(cut(body, n), null, null); }

  function replyDialog(m) {
    var files = attachPicker();
    // A reply to a pending approval's request is a message to the coordinator; only the decision answers the request.
    // A reply to an open owner request's message is a message to the session; only one of its options answers it.
    var note = m.approval_pending ? 'This goes to the coordinator as a message. It does not approve or deny the launch: decide it in Approvals.'
      : Sel.openRequest(m) ? 'This goes to the session as a message. It does not answer the request: choose an answer in Approvals.' : '';
    var intro = note
      ? h('div', null, h('blockquote', { class: 'quote' }, quoted(m.body, 400)), h('p', { class: 'note', text: note }))
      : h('blockquote', { class: 'quote' }, quoted(m.body, 400));
    return UI.form({
      title: 'Reply to ' + party(m.from),
      submit: 'Send',
      intro: intro,
      fields: [{ name: 'body', label: 'Your answer', type: 'textarea', rows: 5, required: true }, attachField(files)],
      onSubmit: function (v) { return sendWith(v.files, null, v.body, m.id, 'answer'); },
    }).then(function (res) { if (res) UI.toast('Reply sent.'); return res; });
  }

  // noticeReplyDialog writes the owner's reply to a notice of the console. The console sends it to the session it names
  // for the notice (to), with the notice quoted above the owner's text, since that session never saw the notice.
  function noticeReplyDialog(m, to) {
    var files = attachPicker();
    var intro = h('div', null, h('blockquote', { class: 'quote' }, quoted(m.body, 400)),
      h('p', { class: 'note', text: (m.notice_reply.note ? m.notice_reply.note + ' ' : '') + 'This goes to ' + party(to) + ' as a message from you, with the notice quoted above your text.' }));
    return UI.form({
      title: 'Reply to ' + party(to),
      submit: 'Send',
      intro: intro,
      fields: [{ name: 'body', label: 'Your message', type: 'textarea', rows: 5, required: true }, attachField(files)],
      onSubmit: function (v) { return sendWith(v.files, null, v.body, m.id, 'answer'); },
    }).then(function (res) { if (res) UI.toast('Reply sent to ' + party(to) + '.'); return res; });
  }

  // noticeReplyNodes is the Reply of a notice of the console: a button when the console names a session for the reply,
  // else a button that is off with the reason beside it, which a phone shows too.
  function noticeReplyNodes(m, nr, settled) {
    if (nr.to) {
      return [UI.action('button', { class: 'btn small', type: 'button', text: 'Reply', title: 'Reply to ' + party(nr.to) + (m.notice_reply.note ? '. ' + m.notice_reply.note : ''),
        onclick: function () { noticeReplyDialog(m, nr.to).then(function (r) { if (r) settled(); }); } })];
    }
    var reasonId = 'no-reply-' + m.id + '-' + (++noticeRender);
    return [UI.action('button', { class: 'btn small', type: 'button', text: 'Reply', title: nr.why, disabled: true, 'aria-describedby': reasonId }),
      h('span', { class: 'help no-reply', id: reasonId, text: nr.why })];
  }

  // answerDialog writes one answer to several messages of one session. The console sends it as a reply to the newest,
  // with a first line that names them all, and every one of them stops waiting.
  function answerDialog(list) {
    var files = attachPicker();
    var id = U.ulid(); // the same for every try of this answer, so a retry after a lost answer sends once
    var ordered = list.slice().sort(function (a, b) { return a.created_at - b.created_at || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0); });
    var intro = h('div', null,
      h('p', { class: 'note', text: 'One message goes to ' + party(ordered[0].from) + ', as a reply to the newest of these. Its first line names each message it answers, and none of them waits for you after it.' }),
      h('div', { class: 'quotes' }, ordered.map(function (m) { return h('blockquote', { class: 'quote' }, quoted(m.body, 300)); })));
    return UI.form({
      title: 'Answer ' + ordered.length + (ordered.length === 1 ? ' message' : ' messages'),
      submit: 'Send',
      intro: intro,
      fields: [{ name: 'body', label: 'Your answer', type: 'textarea', rows: 5, required: true }, attachField(files)],
      onSubmit: function (v) {
        return uploadAll(v.files).then(function (ids) { return API.inboxReply(ordered.map(function (m) { return m.id; }), v.body, ids, id); });
      },
    }).then(function (res) { if (res) UI.toast('Answer sent.'); return res; });
  }

  // mark closes messages without a reply, as 'answered' or 'dismissed', says what it did, and answers whether the
  // console took the call.
  function mark(ids, as) {
    return UI.run(API.inboxMark(ids, as)).then(function (r) {
      if (r) UI.toast(Sel.markOutcome(r, as));
      return !!r;
    });
  }

  // --- messages ---

  // messageCard draws a message. opts: {fresh, noReply, noThread, selection: {has(id), set(id, on)}}; with a
  // selection, a message that waits for the owner has a box that selects it.
  function messageCard(m, onChange, opts) {
    opts = opts || {};
    var mine = m.from && m.from.kind === 'owner';
    var forOwner = m.to && m.to.kind === 'owner';
    var fresh = m.unread || (opts.fresh && opts.fresh[m.id]);
    var waits = Sel.awaiting(m);
    var notice = opts.noReply ? null : Sel.noticeReply(m);
    var sel = waits ? opts.selection : null;
    var picked = !!(sel && sel.has(m.id));
    // settled drops a message the owner just answered or closed from the view's new ones, so its card loses the new
    // ring at once instead of after a reload.
    function settled() { if (opts.fresh) delete opts.fresh[m.id]; onChange(); }
    function closeAs(as) { return function () { mark([m.id], as).then(function (ok) { if (ok) settled(); }); }; }
    var card = h('article', { class: 'message' + (m.needs_answer ? ' needs-answer' : '') + (mine ? ' mine' : '') + (fresh ? ' unread' : '') + (picked ? ' selected' : '') },
      h('header', null,
        sel ? h('input', { type: 'checkbox', class: 'pick', checked: picked, 'aria-label': 'Select this message from ' + party(m.from),
          onchange: function (e) { card.classList.toggle('selected', e.target.checked); sel.set(m.id, e.target.checked); } }) : null,
        h('strong', null, partyNode(m.from)),
        mine || !forOwner ? h('span', { class: 'sub' }, ' → ', partyNode(m.to)) : null,
        h('span', { class: 'sub msg-age', text: ' · ' + U.ago(m.created_at) + ' ago' }),
        fresh ? UI.badge('new', 'accent') : null,
        UI.badge(m.kind, m.kind === 'instruction' ? 'accent' : 'muted'), stateBadge(m),
        mine && m.broadcast_id ? h('a', { class: 'badge badge-accent', href: '#/broadcasts/' + encodeURIComponent(m.broadcast_id), text: 'Broadcast' }) : null,
        m.needs_answer ? UI.badge('needs your answer', 'warn') : null),
      m.reply_to_broadcast_id ? h('p', { class: 'note' }, UI.link('#/broadcasts/' + encodeURIComponent(m.reply_to_broadcast_id), 'Reply to your broadcast')) : null,
      // A code span that names a file opens it in the Files view, read against the sending session (files.md, "Links").
      // A URL opens in a new tab, from whoever sent it (markdown.js, linkText).
      h('div', { class: 'body' }, bodyNodes(m)),
      root.LabFiles.node(m.attachments, m.from && m.from.kind === 'session' ? { lane: m.from.id } : null,
        { from: root.LabFiles.senderName(m.from), at: m.created_at, files: opts && opts.files }),
      m.reason ? h('p', { class: 'note', text: 'Not delivered: ' + m.reason.replace(/_/g, ' ') }) : null,
      m.reply ? h('p', { class: 'note', text: 'Reply: ' + Sel.replyText(m.reply) }) : null,
      h('footer', { class: 'btn-row wrap' },
        Sel.canReply(m) && !opts.noReply ? UI.action('button', { class: 'btn small', type: 'button', text: 'Reply', onclick: function () { replyDialog(m).then(function (r) { if (r) settled(); }); } }) : null,
        notice ? noticeReplyNodes(m, notice, settled) : null,
        waits ? h('button', { class: 'btn small', type: 'button', text: 'Mark answered', title: 'You answered it elsewhere, such as in the session\'s terminal', onclick: closeAs('answered') }) : null,
        waits ? h('button', { class: 'btn small', type: 'button', text: 'Dismiss', title: 'It needs no answer', onclick: closeAs('dismissed') }) : null,
        m.approval_pending ? UI.link('#/approvals', 'Decide in Approvals', 'btn small') : null,
        Sel.openRequest(m) ? UI.link('#/approvals?request=' + encodeURIComponent(m.request_id), 'Answer in Approvals', 'btn small') : null,
        opts.noThread ? null : UI.link('#/threads/' + m.thread_id, 'Thread', 'btn small')));
    return card;
  }

  // --- filters: project, session and unread, in the hash and remembered in localStorage ---

  function storedFilter(key) {
    try { return JSON.parse(root.localStorage.getItem(key) || '{}') || {}; } catch (e) { return {}; }
  }

  // filterOf is the filter of a view: the query of the hash when it names one, else the one remembered.
  function filterOf(query, key) {
    var named = query && FILTER_KEYS.some(function (k) { return query[k]; });
    var src = named ? query : storedFilter(key);
    var f = {};
    FILTER_KEYS.forEach(function (k) { if (src[k]) f[k] = String(src[k]); });
    return f;
  }

  // keepFilter remembers a filter and puts it in the hash, so the view can be linked, without drawing the page again.
  function keepFilter(key, route, f) {
    try { root.localStorage.setItem(key, JSON.stringify(f)); } catch (e) { /* private mode: the hash still holds it */ }
    var hash = '#/' + route + U.query(f);
    if (root.location.hash !== hash && root.history && root.history.replaceState) root.history.replaceState(root.history.state, '', hash);
  }

  function filterBar(f, onChange) {
    var project = h('select', { 'aria-label': 'Project', onchange: function () { set('project', project.value); } }, h('option', { value: '', text: 'All projects' }));
    var lane = h('select', { 'aria-label': 'Session', onchange: function () { set('lane', lane.value); } }, h('option', { value: '', text: 'All sessions' }));
    var unread = h('input', { type: 'checkbox', checked: !!f.unread, onchange: function () { set('unread', unread.checked ? '1' : ''); } });
    function set(k, v) { if (v) f[k] = v; else delete f[k]; onChange(); }
    Promise.all([
      API.projects().catch(function () { return { projects: [] }; }),
      API.sessions({ limit: 1000 }).catch(function () { return { sessions: [] }; }),
    ]).then(function (r) {
      (r[0].projects || []).filter(function (p) { return !p.archived_at; }).forEach(function (p) {
        project.appendChild(h('option', { value: p.slug, text: p.name || p.slug, selected: f.project === p.slug || f.project === p.id }));
      });
      if (f.project && !project.value) project.appendChild(h('option', { value: f.project, text: f.project, selected: true }));
      (r[1].sessions || []).forEach(function (s) {
        lane.appendChild(h('option', { value: s.lane_id, text: U.sessionName(s) + ' · ' + s.machine_name, selected: f.lane === s.lane_id }));
      });
      if (f.lane && lane.value !== f.lane) lane.appendChild(h('option', { value: f.lane, text: 'lane ' + U.shortId(f.lane), selected: true }));
    });
    return h('div', { class: 'toolbar' }, project, lane, h('label', { class: 'toggle' }, unread, ' Unread only'));
  }

  // --- the inbox ---

  // inboxView is the owner's inbox. Its messages that wait for the owner have a box that selects them; a bar at the
  // foot of the screen (above the tab bar on a phone) then marks them answered, dismisses them, or answers them with
  // one message when one session sent them all. A refresh keeps the selection of what is still shown and waits.
  function inboxView(host, query) {
    var KEY = 'lab.inbox.filter';
    var filter = filterOf(query, KEY);
    var waiting = false;
    var list = h('div'), more = h('div', { class: 'btn-row' });
    var bar = h('div', { class: 'select-bar hidden', role: 'region', 'aria-label': 'Selected messages' });
    var title = h('h1', { text: 'Inbox' });
    var loaded = [], next = '', reads = Sel.reads();
    var fresh = {}; // what was unread when this view first showed it
    var selected = {}; // the IDs of the selected messages
    // cards keeps each drawn message's card by its ID, with what it was drawn from, so a redraw keeps the cards that
    // did not change: a dismiss replaces one card, and the rest of the page stays where it is.
    var cards = {};
    var selection = {
      has: function (id) { return !!selected[id]; },
      // A box changes its card in place, so the card drawn before no longer matches what it was drawn from: forget it,
      // and the next redraw (Clear, a refresh) draws it again from the selection.
      set: function (id, on) { if (on) selected[id] = true; else delete selected[id]; if (cards[id]) cards[id].sig = ''; drawBar(); },
    };
    host.appendChild(h('div', { class: 'page-head' }, title,
      h('div', { class: 'btn-row wrap' },
        h('label', { class: 'toggle' }, h('input', { type: 'checkbox', onchange: function (e) { waiting = e.target.checked; draw(); markShown(); } }), ' Only what waits for me'),
        UI.link('#/broadcasts', 'Broadcasts', 'btn'),
        h('button', { class: 'btn', type: 'button', text: 'Mark all read', onclick: function () { UI.run(API.markRead(null, true)).then(read).then(load); } }),
        h('button', { class: 'btn primary', type: 'button', text: 'New message', onclick: function () { composeDialog().then(function (r) { if (r) load(); }); } }))));
    // A new filter starts again at the first page; a refresh keeps every page loaded.
    host.appendChild(filterBar(filter, function () { keepFilter(KEY, 'inbox', filter); reads.reset(); loaded = []; load(); }));
    host.appendChild(list);
    host.appendChild(more);
    host.appendChild(bar);
    keepFilter(KEY, 'inbox', filter);

    var PAGE = 50, MOST = 1000; // a page, and the most the route answers at once (console-api.md, GET /v1/inbox)
    function params(cursor, limit) { return Object.assign({ limit: limit || PAGE, cursor: cursor || '' }, filter); }
    function read() { root.dispatchEvent(new root.Event('atc:inbox-read')); }

    // markShown marks what the view shows read, and only that: under "Only what waits for me" a message the view hides
    // stays unread until the owner turns the filter off and sees it. Under "Unread only" it marks nothing, or the list
    // would empty itself on the next refresh: the button "Mark all read" is the way there.
    function markShown() {
      var ids = shown().filter(function (m) { return m.unread; }).map(function (m) { fresh[m.id] = true; return m.id; });
      if (!ids.length || filter.unread) return;
      API.markRead(ids).then(read, function () { /* stays unread, and is tried again on the next refresh */ });
    }

    function shown() { return loaded.filter(function (m) { return !waiting || m.needs_answer; }); }

    function cardFor(m) {
      var rendered = Object.assign({}, m, { unread: !!(m.unread || fresh[m.id]) });
      var sig = JSON.stringify(rendered) + '|' + !!selected[m.id];
      var had = cards[m.id];
      if (had && had.sig === sig) {
        // A kept card's age still moves on: only its text changes, so focus and open details stay.
        var age = had.node.querySelector('.msg-age');
        if (age) age.textContent = ' · ' + U.ago(m.created_at) + ' ago';
        return had.node;
      }
      var node = messageCard(m, load, { fresh: fresh, selection: selection });
      cards[m.id] = { sig: sig, node: node };
      return node;
    }

    // draw redraws the list in place, keeping the cards that did not change; the page's scroll, open details and
    // focus come back once it is refilled, so a dismiss, a mark or a live refresh does not throw the owner back to
    // the top.
    function draw(r) {
      var restore = UI.captureState(host);
      if (r) title.textContent = 'Inbox' + (r.unread ? ' (' + r.unread + ' new)' : '') + (r.awaiting ? ' · ' + r.awaiting + ' waiting' : '');
      U.clear(more);
      var messages = shown();
      selected = Sel.prune(selected, messages);
      var keep = {};
      var nodes = messages.map(function (m) { keep[m.id] = true; return cardFor(m); });
      Object.keys(cards).forEach(function (id) { if (!keep[id]) delete cards[id]; });
      if (!messages.length) nodes = [h('p', { class: 'note empty', text: waiting ? 'Nothing waits for you.' : 'No message.' })];
      root.LabPlace.placeChildren(list, nodes);
      if (next) more.appendChild(h('button', { class: 'btn', type: 'button', text: 'Older messages', onclick: loadMore }));
      drawBar();
      restore();
    }

    // drawBar shows what the selection can do. The answer needs one session that can still be answered; marking and
    // dismissing take any selection.
    function drawBar() {
      var s = Sel.summary(selected, shown());
      U.clear(bar);
      bar.classList.toggle('hidden', !s.count);
      if (!s.count) return;
      bar.appendChild(h('span', { class: 'select-count', text: s.count + ' selected' + (s.sender ? ' from ' + party(s.sender) : '') }));
      bar.appendChild(h('button', { class: 'btn small select-clear', type: 'button', text: 'Clear', onclick: function () { selected = {}; draw(); } }));
      bar.appendChild(h('div', { class: 'btn-row wrap' },
        h('button', { class: 'btn small primary', type: 'button', text: 'Answer together', disabled: !s.canAnswer, title: s.why || null,
          onclick: function () { answerDialog(s.messages).then(function (res) { if (res) { s.ids.forEach(function (id) { delete fresh[id]; }); selected = {}; load(); } }); } }),
        h('button', { class: 'btn small', type: 'button', text: 'Mark answered', disabled: !s.canMark, onclick: function () { closeSelected(s.ids, 'answered'); } }),
        h('button', { class: 'btn small', type: 'button', text: 'Dismiss', disabled: !s.canMark, onclick: function () { closeSelected(s.ids, 'dismissed'); } })));
      if (s.why) bar.appendChild(h('p', { class: 'help', text: s.why }));
    }

    function closeSelected(ids, as) {
      mark(ids, as).then(function (ok) { if (ok) { ids.forEach(function (id) { delete fresh[id]; }); selected = {}; load(); } });
    }

    // load reads the inbox again, as many messages as the view has loaded (the older pages too), so a live refresh
    // neither shrinks the list to its first page nor drops what is selected on the pages after it.
    // Reads run one at a time (LabSelection.reads), so a live refresh and "Older messages" never drop each other.
    function load() {
      return reads.refresh(function () {
        return API.inbox(params('', Sel.refreshLimit(loaded.length, PAGE, MOST))).then(function (r) {
          loaded = r.messages || [];
          next = r.next || '';
          draw(r);
          markShown();
        }, function (e) { U.clear(list); list.appendChild(UI.errorBox(e)); });
      });
    }
    function loadMore() {
      return reads.more(function (current) {
        if (!next) return;
        return API.inbox(params(next)).then(function (r) {
          if (!current()) return;
          loaded = loaded.concat(r.messages || []);
          next = r.next || '';
          draw(r);
          markShown();
        }, function (e) { UI.toast(UI.messageOf(e), 'error'); });
      });
    }
    load();
    return Live.watch({ types: ['message.'], every: 30000 }, load);
  }

  // --- threads ---

  // threadList is a table of threads that a filter keeps ({project, lane, unread}), newest change first, with a
  // button for older ones. The threads page, a session's page and a project's page show it.
  function threadList(filter, opts) {
    opts = opts || {};
    var node = h('div', null, UI.loading());
    var threads = [], next = '', reads = Sel.reads();
    var PAGE = opts.limit || 50, MOST = 1000; // a page, and the most the route answers at once (console-api.md, GET /v1/threads)
    function params(cursor, limit) { return Object.assign({ limit: limit || PAGE, cursor: cursor || '' }, filter()); }
    function draw() {
      U.clear(node);
      var now = Date.now();
      node.appendChild(UI.table([
        { label: 'Thread', cls: 'main', cell: function (t) {
          var root0 = t.root || {};
          var files = (root0.attachments || []).length;
          return h('div', null, UI.link('#/threads/' + t.thread_id, (root0.body || '(no text)').slice(0, 120)),
            h('div', { class: 'sub', text: party(root0.from) + ' → ' + party(root0.to) + (files ? ' · ' + files + (files === 1 ? ' file' : ' files') : '') }));
        } },
        { label: 'State', cell: function (t) { return t.root ? stateBadge(t.root) : ''; } },
        { label: 'Messages', cell: function (t) { return t.messages; } },
        { label: 'Open', title: 'Not yet delivered, or an instruction the recipient has not taken up', cell: function (t) { return t.open ? UI.badge(String(t.open), 'accent') : ''; } },
        { label: 'Waiting', cell: function (t) { return t.awaiting ? UI.badge(String(t.awaiting), 'warn') : ''; } },
        { label: 'New', cell: function (t) { return t.unread ? UI.badge(String(t.unread), 'accent') : ''; } },
        { label: 'Last', cell: function (t) { return U.ago(t.last_at, now) + ' ago'; } },
      ], threads, { empty: opts.empty || 'No messages yet.', onRow: function (t) { root.location.hash = '#/threads/' + t.thread_id; } }));
      if (next) node.appendChild(h('div', { class: 'btn-row' }, h('button', { class: 'btn', type: 'button', text: 'Older threads', onclick: more })));
    }
    // load reads the threads again, as many as the list has loaded (the older pages too), so a live refresh does not
    // shrink it to its first page. Reads run one at a time (LabSelection.reads), as the inbox's do.
    function load() {
      return reads.refresh(function () {
        return API.threads(params('', Sel.refreshLimit(threads.length, PAGE, MOST))).then(function (r) { threads = r.threads || []; next = r.next || ''; draw(); },
          function (e) { U.clear(node); node.appendChild(UI.errorBox(e)); });
      });
    }
    function more() {
      return reads.more(function (current) {
        if (!next) return;
        return API.threads(params(next)).then(function (r) {
          if (!current()) return;
          threads = threads.concat(r.threads || []); next = r.next || ''; draw();
        }, function (e) { UI.toast(UI.messageOf(e), 'error'); });
      });
    }
    // reset starts again at the first page: a page of the old filter asked before it is dropped, and what the list
    // has loaded is no longer counted for the next read.
    function reset() { reads.reset(); threads = []; next = ''; }
    return { node: node, load: load, reset: reset };
  }

  // threadsPanel is a panel "Messages" of the threads that a fixed filter keeps, which reads again when a message
  // changes. actions is a node for the panel's head. It answers {node, stop}.
  function threadsPanel(filter, opts) {
    opts = opts || {};
    var list = threadList(function () { return filter; }, { empty: opts.empty, limit: 20 });
    var node = UI.panel('Messages', list.node, opts.actions || null);
    list.load();
    var stop = Live.watch({ types: ['message.'], every: 60000 }, list.load);
    return { node: node, stop: stop };
  }

  function threadsView(host, query) {
    var KEY = 'lab.threads.filter';
    var filter = filterOf(query, KEY);
    var list = threadList(function () { return filter; });
    host.appendChild(h('div', { class: 'page-head' }, h('h1', { text: 'Threads' }),
      h('button', { class: 'btn primary', type: 'button', text: 'New message', onclick: function () { composeDialog().then(function (r) { if (r) list.load(); }); } })));
    host.appendChild(filterBar(filter, function () { keepFilter(KEY, 'threads', filter); list.reset(); list.load(); }));
    host.appendChild(list.node);
    keepFilter(KEY, 'threads', filter);
    list.load();
    return Live.watch({ types: ['message.'], every: 30000 }, list.load);
  }

  function threadView(host, params) {
    var id = params.id;
    var list = h('div', null, UI.loading());
    host.appendChild(h('div', { class: 'page-head' }, h('div', null, h('p', { class: 'crumbs' }, UI.link('#/threads', 'Threads'), ' / ', U.shortId(id)), h('h1', { text: 'Thread' }))));
    host.appendChild(list);

    function load() {
      return API.thread(id).then(function (r) {
        U.clear(list);
        var files = root.LabFiles.threadFiles(r.messages); // a file sent again in the thread is a version of it
        (r.messages || []).forEach(function (m) { list.appendChild(messageCard(m, load, { noThread: true, files: files })); });
        if (!(r.messages || []).length) list.appendChild(h('p', { class: 'note empty', text: 'This thread is empty.' }));
      }, function (e) { U.clear(list); list.appendChild(UI.errorBox(e.status === 404 ? 'This thread is not known to the console.' : e)); });
    }
    load();
    return Live.watch({ types: ['message.'], every: 30000 }, load);
  }

  root.LabMessages = {
    inboxView: inboxView, threadsView: threadsView, threadView: threadView, threadsPanel: threadsPanel,
    attachPicker: attachPicker, attachField: attachField, sendWith: sendWith, uploadAll: uploadAll, replyDialog: replyDialog,
    stateBadge: stateBadge, party: party,
  };
})(window);
