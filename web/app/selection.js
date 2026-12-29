// The inbox's selection (messaging.md, "Owner inbox"), apart from the DOM so that node can test it: which messages
// wait for the owner and can be selected, what a selection can do (mark answered, dismiss, or one answer to them all,
// which needs one sender), and the words the inbox shows for a closed message and for what a mark did.
(function (root) {
  'use strict';

  // The most messages one mark, and one answer, may name (console-api.md, POST /v1/inbox/mark and /v1/inbox/reply).
  var MAX_MARK = 100;
  var MAX_ANSWER = 50;

  // awaiting says whether a message waits for the owner: a session sent it to the owner, nothing has answered it,
  // and it is neither the request of a pending approval, which only the approval's decision answers, nor the message of an
  // open owner request, which only an option chosen on the Approvals page answers. Only such a message
  // is selected, marked, dismissed or answered with others.
  function awaiting(m) {
    return !!m && !!m.to && m.to.kind === 'owner' && !!m.from && m.from.kind === 'session' && m.state === 'admitted' && !m.approval_pending && !openRequest(m);
  }

  // openRequest says whether a message carries an owner request that is still open (owner-requests.md): only an option
  // chosen on the Approvals page answers it, so the message is not marked, dismissed or selected, and links to its card.
  function openRequest(m) {
    return !!m && !!m.request_id && (m.request_state === 'at_owner' || m.request_state === 'at_coordinator');
  }

  // canReply says whether the owner can reply to a message of the inbox as to its sender: a session sent it to the
  // owner. A notice of the console has a reply of its own (noticeReply).
  function canReply(m) {
    return !!m && !!m.to && m.to.kind === 'owner' && !!m.from && m.from.kind === 'session';
  }

  // noticeReply says where the owner's reply to a notice of the console goes (messaging.md, "Replies to notices of the
  // console"), as the console's notice_reply names it: {to, why}, with to the session that gets the reply, or null and
  // why in words when the notice takes no reply. It is null for any other message.
  function noticeReply(m) {
    if (!m || !m.to || m.to.kind !== 'owner' || !m.from || m.from.kind !== 'system') return null;
    var r = m.notice_reply || {};
    if (r.to) return { to: r.to, why: '' };
    return { to: null, why: r.unavailable || 'No session is linked to this notice, so a reply has nowhere to go.' };
  }

  // refreshLimit is how many messages a live refresh of the inbox asks for: every message the view has loaded,
  // the older pages too, so a refresh keeps them and their selection, at least one page and at most the route's limit.
  function refreshLimit(loaded, page, most) {
    return Math.min(Math.max(loaded || 0, page), most);
  }

  // prune keeps the selected IDs ({id: true}) that name a message of the list that still waits for the owner, so a
  // selection survives a refresh of the list but not the message's answer.
  function prune(selected, messages) {
    var out = {};
    (messages || []).forEach(function (m) { if (selected[m.id] && awaiting(m)) out[m.id] = true; });
    return out;
  }

  function newerFirst(a, b) {
    if (a.created_at !== b.created_at) return b.created_at - a.created_at;
    return a.id < b.id ? 1 : a.id > b.id ? -1 : 0;
  }

  // summary says what a selection can do: the selected messages that wait (in the list's order), how many, their
  // sender when one session sent them all (else null), the newest of them, and whether they can be marked and
  // answered together, with why not in words when they cannot.
  function summary(selected, messages) {
    var picked = (messages || []).filter(function (m) { return selected[m.id] && awaiting(m); });
    var senders = {};
    picked.forEach(function (m) { senders[m.from.id] = m.from; });
    var ids = Object.keys(senders);
    var sender = ids.length === 1 ? senders[ids[0]] : null;
    var out = {
      messages: picked, ids: picked.map(function (m) { return m.id; }), count: picked.length, sender: sender,
      newest: picked.length ? picked.slice().sort(newerFirst)[0].id : '',
      canMark: picked.length > 0 && picked.length <= MAX_MARK, canAnswer: false, why: '',
    };
    if (!picked.length) return out;
    if (picked.length > MAX_MARK) out.why = 'Select at most ' + MAX_MARK + ' messages at a time.';
    else if (!sender) out.why = 'These messages come from more than one session: select one session\'s messages to answer them together.';
    else if (sender.ended) out.why = 'This session has ended, so it cannot get an answer.';
    else if (picked.length > MAX_ANSWER) out.why = 'One answer answers at most ' + MAX_ANSWER + ' messages.';
    else out.canAnswer = true;
    return out;
  }

  // resolutionLabel names how the owner closed a message without a reply, '' for any other.
  function resolutionLabel(m) {
    if (!m) return '';
    if (m.resolution === 'answered') return 'answered elsewhere';
    if (m.resolution === 'dismissed') return 'dismissed';
    return '';
  }

  // ANSWERS_LINE is the first line of the owner's one answer to several messages, which names them by ID.
  var ANSWERS_LINE = /^Answers [0-9A-HJKMNP-TV-Z]{26}(, [0-9A-HJKMNP-TV-Z]{26})*\n\n/;
  // NOTICE_QUOTE is the head of the owner's reply to a notice of the console: the line that names the notice and the
  // notice's text quoted, then a blank line (messaging.md, "Replies to notices of the console").
  var NOTICE_QUOTE = /^Re: the console's notice [0-9A-HJKMNP-TV-Z]{26} to the owner\n(?:> .*\n)*\n/;

  // replyText is a message's reply as the inbox shows it: an answer to several messages without its first line, and
  // a reply to a notice of the console without the notice's quote, since the message it shows is the one they name.
  function replyText(reply) { return String(reply || '').replace(ANSWERS_LINE, '').replace(NOTICE_QUOTE, ''); }

  function plural(n, one, many) { return n + ' ' + (n === 1 ? one : many); }

  // markOutcome says in a sentence what a mark did, from the route's answer ({results, marked}) and its `as`.
  function markOutcome(answer, as) {
    var n = { marked: 0, unchanged: 0, skipped: 0, not_found: 0 };
    ((answer && answer.results) || []).forEach(function (r) { if (n[r.result] !== undefined) n[r.result]++; });
    var parts = [];
    if (n.marked) parts.push(plural(n.marked, 'message', 'messages') + (as === 'dismissed' ? ' dismissed' : ' marked answered'));
    if (n.unchanged) parts.push(plural(n.unchanged, 'was', 'were') + ' closed already');
    if (n.skipped) parts.push(plural(n.skipped, 'does', 'do') + ' not wait for you');
    if (n.not_found) parts.push(plural(n.not_found, 'is', 'are') + ' gone');
    if (!parts.length) return 'Nothing changed.';
    var text = parts.join('; ');
    return text.charAt(0).toUpperCase() + text.slice(1) + '.';
  }

  // reads runs the inbox view's reads one at a time, in the order they were asked (console-api.md, the inbox's refresh):
  // a live refresh asked while "Older messages" reads waits for it and then reads as many messages as the view has,
  // and a page asked while a refresh reads waits for the refresh, so neither drops the other. A refresh asked while
  // another waits to start joins it. reset (a change of the filter) skips the page reads asked before it: more passes
  // its read a current() that says whether the filter is still the one the page was asked for.
  function reads() {
    var chain = Promise.resolve(), waiting = null, scope = 0;
    function run(fn) {
      var p = chain.then(function () { return fn(); });
      chain = p.catch(function () {});
      return p;
    }
    return {
      refresh: function (fn) {
        if (waiting) return waiting;
        waiting = run(function () { waiting = null; return fn(); });
        return waiting;
      },
      more: function (fn) {
        var at = scope;
        function current() { return at === scope; }
        return run(function () { if (current()) return fn(current); });
      },
      reset: function () { scope++; },
    };
  }

  var S = {
    MAX_MARK: MAX_MARK, MAX_ANSWER: MAX_ANSWER, awaiting: awaiting, openRequest: openRequest, prune: prune, summary: summary, resolutionLabel: resolutionLabel,
    replyText: replyText, markOutcome: markOutcome, canReply: canReply, noticeReply: noticeReply, refreshLimit: refreshLimit, reads: reads,
  };
  if (typeof module !== 'undefined' && module.exports) module.exports = S; else root.LabSelection = S;
})(typeof window !== 'undefined' ? window : globalThis);
