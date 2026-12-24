// The files of a message or of an owner request, shown inline by one component (console-api.md, "Attachments in the UI
// (release A2)"): an image as a picture that opens in full (one the browser cannot draw, HEIC outside Safari, becomes a
// link), a text/markdown file fetched (at most 1 MiB; a larger one is a row with Open) and rendered by markdown.js, a
// text/plain file as its first 200 lines in a monospace block, a text/html file in the sandboxed frame of messaging.md
// ("HTML artifacts") with "Open in a tab", and a PDF as a row with its name, size and Open. Every file also has
// Download. Text from a file goes into the page as text or through markdown.js, never as markup, and the UI listens to
// no `message` event, so a page in a frame cannot reach it. The pure functions run under `node --test web/app`.
(function (root) {
  'use strict';

  var MAX_MARKDOWN_BYTES = 1048576;   // a larger markdown file is a row with Open
  var MAX_TEXT_BYTES = 1048576;       // how much of a plain text file is read: its first 200 lines are within it
  var MAX_TEXT_LINES = 200;

  // kindOf says how a file is shown: image, markdown, text, html, pdf, or other (a row with Download).
  function kindOf(a) {
    var t = String((a && a.media_type) || '').toLowerCase();
    if (/^image\//.test(t)) return 'image';
    if (t === 'text/markdown') return 'markdown';
    if (t === 'text/plain') return 'text';
    if (t === 'text/html') return 'html';
    if (t === 'application/pdf') return 'pdf';
    return 'other';
  }

  // inlineMarkdown says whether a markdown file is small enough to fetch and render.
  function inlineMarkdown(a) {
    return typeof a.size_bytes !== 'number' || a.size_bytes <= MAX_MARKDOWN_BYTES;
  }

  // firstLines cuts text after n lines: {text, cut, total}, total being the lines of the text (when it was read whole).
  function firstLines(text, n) {
    var s = String(text === undefined || text === null ? '' : text).replace(/\r\n?/g, '\n');
    if (s.charAt(s.length - 1) === '\n') s = s.slice(0, -1);
    var lines = s.split('\n');
    if (lines.length <= n) return { text: lines.join('\n'), cut: false, total: lines.length };
    return { text: lines.slice(0, n).join('\n'), cut: true, total: lines.length };
  }

  // artifactURL is where a text/html file runs: its artifact_url, else its own route with /artifact.
  function artifactURL(a, url) { return a.artifact_url || url + '/artifact'; }

  // readText reads a response's text, at most limit bytes of it, and says whether it stopped early.
  function readText(res, limit) {
    if (!res.body || !res.body.getReader || !root.TextDecoder) return res.text().then(function (t) { return { text: t, partial: false }; });
    var reader = res.body.getReader(), dec = new root.TextDecoder('utf-8'), got = 0, text = '';
    function step() {
      return reader.read().then(function (r) {
        if (r.done) return { text: text + dec.decode(), partial: false };
        got += r.value.length;
        text += dec.decode(r.value, { stream: true });
        if (got >= limit) { reader.cancel(); return { text: text, partial: true }; }
        return step();
      });
    }
    return step();
  }

  // whenShown calls fn once the node is near the screen (at once without IntersectionObserver), so a long list of
  // messages does not fetch every file of every card.
  function whenShown(node, fn) {
    if (!root.IntersectionObserver) { fn(); return; }
    var io = new root.IntersectionObserver(function (entries) {
      if (!entries.some(function (e) { return e.isIntersecting; })) return;
      io.disconnect();
      fn();
    }, { rootMargin: '300px' });
    io.observe(node);
  }

  // --- DOM ---

  function link(h, href, label, extra) {
    return root.LabUI.action('a', Object.assign({ class: 'btn small', href: href, text: label }, extra || {}));
  }

  // fileNode draws one file: its name, size and links, and under them what the file's type shows.
  function fileNode(a, ctx) {
    var U = root.LabUtil, h = U.h;
    var url = a.url || root.LabAPI.attachmentURL(a.id);
    var kind = kindOf(a);
    var label = a.filename + ' (' + U.bytes(a.size_bytes) + ')';
    var body = null;
    var actions = [];

    if (kind === 'image') {
      var img = h('img', { class: 'thumb', src: url, alt: a.filename, loading: 'lazy' });
      var thumb = h('a', { class: 'thumb-link', href: url, target: '_blank', rel: 'noopener', title: label }, img);
      img.addEventListener('error', function () { U.clear(thumb); thumb.className = 'file-link'; thumb.textContent = label; });
      body = thumb;
    } else if (kind === 'markdown' && !inlineMarkdown(a)) {
      actions.push(link(h, url, 'Open', { target: '_blank', rel: 'noopener' }));
    } else if (kind === 'markdown' || kind === 'text') {
      body = h('div', { class: 'file-body' }, h('p', { class: 'note', text: 'Loading…' }));
      whenShown(body, function () { loadText(a, url, kind, body, ctx); });
    } else if (kind === 'html') {
      var src = artifactURL(a, url);
      // sandbox comes first: the frame never loads without it, and without allow-same-origin its page has no origin
      // of the console's (messaging.md, "HTML artifacts").
      body = h('iframe', { class: 'artifact-frame', sandbox: 'allow-scripts', src: src, referrerpolicy: 'no-referrer', loading: 'lazy', title: a.filename });
      actions.push(link(h, src, 'Open in a tab', { target: '_blank', rel: 'noopener noreferrer' }));
    } else if (kind === 'pdf') {
      actions.push(link(h, url, 'Open', { target: '_blank', rel: 'noopener' }));
    }
    actions.push(link(h, url, 'Download', { download: a.filename }));

    return h('div', { class: 'file file-' + kind },
      h('div', { class: 'file-head' },
        h('span', { class: 'file-name', text: a.filename }), h('span', { class: 'sub', text: ' ' + U.bytes(a.size_bytes) }),
        h('span', { class: 'btn-row wrap file-actions' }, actions)),
      body);
  }

  // loadText fetches a markdown or plain text file and puts it in box.
  function loadText(a, url, kind, box, ctx) {
    var U = root.LabUtil, h = U.h;
    function failed() {
      U.clear(box);
      box.appendChild(h('p', { class: 'note', text: 'The file could not be shown here. Download it to read it.' }));
    }
    root.fetch(url, { credentials: 'same-origin', headers: { Accept: kind === 'markdown' ? 'text/markdown, text/plain' : 'text/plain' } }).then(function (res) {
      if (!res.ok) throw new Error('HTTP ' + res.status);
      return readText(res, kind === 'markdown' ? MAX_MARKDOWN_BYTES + 1 : MAX_TEXT_BYTES);
    }).then(function (r) {
      U.clear(box);
      if (kind === 'markdown') {
        if (r.partial) { failed(); return; } // it grew past the limit since it was listed: only Download is left
        box.appendChild(root.LabMarkdown.render(r.text, null, { file: root.LabBrowse && ctx ? root.LabBrowse.fileLink(Object.assign({}, ctx, { attachment: a.id })) : null }));
        return;
      }
      var cut = firstLines(r.text, MAX_TEXT_LINES);
      box.appendChild(h('pre', { class: 'file-text', text: cut.text }));
      if (cut.cut) box.appendChild(h('p', { class: 'note', text: 'The first ' + MAX_TEXT_LINES + ' lines' + (r.partial ? '' : ' of ' + cut.total) + '. Download the file for the rest.' }));
      else if (r.partial) box.appendChild(h('p', { class: 'note', text: 'The start of the file. Download it for the rest.' }));
    }).catch(failed);
  }

  // node draws the files of a message or a request (their attachments): a div, or null when there are none.
  function node(list, ctx) {
    if (!list || !list.length) return null;
    return root.LabUtil.h('div', { class: 'attachments files' }, list.map(function (a) { return fileNode(a, ctx); }));
  }

  var F = {
    kindOf: kindOf, inlineMarkdown: inlineMarkdown, firstLines: firstLines, artifactURL: artifactURL, node: node, readText: readText,
    MAX_MARKDOWN_BYTES: MAX_MARKDOWN_BYTES, MAX_TEXT_LINES: MAX_TEXT_LINES,
  };
  if (typeof module !== 'undefined' && module.exports) module.exports = F; else root.LabFiles = F;
})(typeof window !== 'undefined' ? window : globalThis);
