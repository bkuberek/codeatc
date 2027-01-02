// The files of a message or of an owner request (console-api.md, "Attachments in the UI"): one tile per file, drawn by
// the artifact viewer (viewer.js, proposal 0016 slice S3), which opens the file at the window's size: an image, a PDF
// with Open in a tab, a markdown file rendered by markdown.js, a text file as numbered lines, an HTML prototype in the
// sandboxed frame of messaging.md ("HTML artifacts"). A file sent again under the same name in the same thread is one
// tile, its latest version, and the viewer switches between the versions. Text from a file goes into the page as text
// or through markdown.js, never as markup, and the UI listens to no `message` event, so a page in a frame cannot reach
// it. The pure functions run under `node --test web/app`.
(function (root) {
  'use strict';

  // kindOf says how a file is shown: image, markdown, text, html, pdf, or other (a tile with Download).
  function kindOf(a) {
    var t = String((a && a.media_type) || '').toLowerCase();
    if (/^image\//.test(t)) return 'image';
    if (t === 'text/markdown') return 'markdown';
    if (t === 'text/plain') return 'text';
    if (t === 'text/html') return 'html';
    if (t === 'application/pdf') return 'pdf';
    return 'other';
  }

  // readText reads a response's text, at most limit bytes of it, and says whether it stopped early: it stops reading,
  // and cancels the rest, once it holds limit bytes, and keeps no byte past them.
  function readText(res, limit) {
    if (!res.body || !res.body.getReader || !root.TextDecoder) {
      return res.text().then(function (t) { return { text: t.slice(0, limit), partial: t.length > limit }; });
    }
    var reader = res.body.getReader(), dec = new root.TextDecoder('utf-8'), got = 0, text = '';
    function step() {
      return reader.read().then(function (r) {
        if (r.done) return { text: text + dec.decode(), partial: false };
        var chunk = r.value.length > limit - got ? r.value.subarray(0, limit - got) : r.value;
        got += chunk.length;
        text += dec.decode(chunk, { stream: true });
        if (got >= limit) { reader.cancel(); return { text: text, partial: true }; }
        return step();
      });
    }
    return step();
  }

  // withSender gives each file who sent it and when (for the viewer's bar), unless it says so itself.
  function withSender(list, from, at) {
    return (list || []).map(function (a) {
      var f = Object.assign({}, a);
      if (!f.from && from) f.from = from;
      if (typeof f.at !== 'number' && typeof at === 'number') f.at = at;
      return f;
    });
  }

  // senderName is how the viewer names who sent a file: "you" for the owner, else the handle or the name.
  function senderName(p) {
    if (!p) return '';
    if (p.kind === 'owner') return 'you';
    return p.handle || p.name || '';
  }

  // threadFiles lists the files of a thread's messages, each with its sender and time: what the viewer reads versions
  // from (a file sent again under the same name in the same thread is a new version of it). With threadId, only the
  // messages of that thread count, for a list that holds several threads (a session's conversation).
  function threadFiles(messages, threadId) {
    var out = [];
    (messages || []).forEach(function (m) {
      if (threadId && m.thread_id !== threadId) return;
      out = out.concat(withSender(m.attachments, senderName(m.from), m.created_at));
    });
    return out;
  }

  // node draws the files of a message or a request: a div of tiles, or null when there are none. ctx {lane} is the
  // sender's session, against whose directory a markdown file's links open in the Files view; opts {files, from, at,
  // onOpen(file)}: files are the other files of the thread or request (for versions; an array or a function that
  // answers one), from and at the sender and the time, onOpen what a tile does instead of opening the lightbox.
  function node(list, ctx, opts) {
    if (!list || !list.length) return null;
    opts = opts || {};
    var V = root.LabViewer;
    var own = withSender(list, opts.from, opts.at);
    function all() {
      var more = typeof opts.files === 'function' ? opts.files() : opts.files;
      if (!more || !more.length) return own;
      // the thread's list holds this message's files too; this message's own copies carry its sender.
      var ids = {};
      own.forEach(function (f) { ids[f.id] = true; });
      return own.concat(more.filter(function (f) { return !ids[f.id]; }));
    }
    var lane = ctx && ctx.lane;
    var open = opts.onOpen || function (a) { V.open(a, { files: all(), lane: lane }); };
    var box = V.cards(own, { files: all(), onOpen: open });
    box.classList.add('attachments', 'files');
    return box;
  }

  var F = { kindOf: kindOf, readText: readText, withSender: withSender, senderName: senderName, threadFiles: threadFiles, node: node };
  if (typeof module !== 'undefined' && module.exports) module.exports = F; else root.LabFiles = F;
})(typeof window !== 'undefined' ? window : globalThis);
