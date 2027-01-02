// The artifact viewer (proposal 0016, slice S3; messaging.md, "The artifact viewer"): one component shows every file a
// session attaches to a message or a request, at the window's size. An image on a dotted stage at Fit or 100%, with
// its earlier versions side by side under Compare; a PDF as its glyph and Open in a tab, which shows it in the
// browser's own viewer from GET /v1/attachments/{id}/view in a tab of its own, never in a frame of the console's page,
// because a link in an embedded PDF navigates the page around it; a markdown file fetched from the attachment's route
// and rendered by markdown.js; a text file or a log as numbered lines; an HTML prototype running in the sandboxed frame
// of messaging.md ("HTML artifacts") at Desk, Tablet or Phone width. Four ways to open a file: over the page (open, a
// lightbox), beside a question (viewer, a bare node the Approvals page frames), as a page on a phone (the same node),
// or as the file's own page (#/attachments/<id>, where Open in a tab takes a markdown or text file). The notes pane is
// slice S6's: the viewer leaves its column as an empty hook (notesHost). Text from a file goes into the page as text or
// through markdown.js, never as markup, and the UI listens to no `message` event. The pure functions run under
// `node --test web/app`.
//
// API (kept stable for the Inbox, Approvals and Tasks slices):
//   card(file, opts)   a file's tile: preview, type, name, size, "v2 of 2"; opts {files, onOpen(file), active, small}
//   open(file, opts)   the lightbox over the page; opts {files, onClose}
//   viewer(file, opts) {node, notesHost, destroy}: opts {files, onClose, onFull, full, onVersion(file), inTab}
//   page(host, {id})   the file's own page, a view of the router
// A file is an attachment as the API lists it ({id, filename, media_type, size_bytes, url, artifact_url, view_url}),
// and may carry `from` (who sent it, a handle) and `at` (when, epoch ms), which the caller adds. files are the other
// files of the same thread or request: a file of the same name among them is another version of it.
(function (root) {
  'use strict';

  var MAX_TEXT_BYTES = 1048576;     // how much of a text, log or markdown file the viewer reads
  var MAX_LINES = 5000;             // the lines of a text file the viewer draws
  var THUMB_LINES = 9;              // the lines of a document's thumbnail
  var THUMB_BYTES = 16384;          // how much of a document its thumbnail reads: its first lines are within it
  var DEVICES = [['desk', 'Desk'], ['tablet', 'Tablet'], ['phone', 'Phone']];
  var TYPE_NAME = { image: 'Image', pdf: 'PDF', markdown: 'Document', text: 'Text', html: 'Prototype', other: 'File' };

  // kindOf says how a file is shown: image, pdf, markdown, text, html or other.
  function kindOf(a) {
    var t = String((a && a.media_type) || '').toLowerCase();
    if (/^image\//.test(t)) return 'image';
    if (t === 'application/pdf') return 'pdf';
    if (t === 'text/markdown') return 'markdown';
    if (t === 'text/plain') return 'text';
    if (t === 'text/html') return 'html';
    return 'other';
  }

  // typeLabel is the short tag of a file's type: PNG, JPG, PDF, MD, TXT, LOG, HTML.
  function typeLabel(a) {
    var kind = kindOf(a);
    var ext = String((a && a.filename) || '').split('.').pop().toUpperCase();
    if (kind === 'image') return ext === 'JPEG' ? 'JPG' : (/^[A-Z0-9]{2,4}$/.test(ext) ? ext : 'IMG');
    if (kind === 'markdown') return 'MD';
    if (kind === 'text') return ext === 'LOG' ? 'LOG' : 'TXT';
    if (kind === 'html') return 'HTML';
    if (kind === 'pdf') return 'PDF';
    return ext && ext.length <= 4 ? ext : 'FILE';
  }

  // urls are a file's routes: raw (its bytes, for reading text and Download), view (a PDF or an image inline, in a tab
  // of its own), run (an HTML file in its sandbox), page (the file's own page in the UI), and tab (what Open in a tab
  // opens: the prototype running, the PDF or the image inline, a markdown or text file drawn on its page).
  function urls(a) {
    var raw = a.url || '/v1/attachments/' + encodeURIComponent(a.id);
    var kind = kindOf(a);
    var view = a.view_url || ((kind === 'pdf' || kind === 'image') ? raw + '/view' : '');
    var run = kind === 'html' ? (a.artifact_url || raw + '/artifact') : '';
    var page = (kind === 'markdown' || kind === 'text') ? '/#/attachments/' + encodeURIComponent(a.id) : '';
    return { raw: raw, view: view, run: run, page: page, tab: run || view || page || raw };
  }

  // versionsOf lists the versions of a file: the files of the same name among files (and the file itself), oldest
  // first by `at`, then by their order. It answers {list, index}, index being the file's place in the list.
  function versionsOf(a, files) {
    var seen = {};
    var list = [];
    (files || []).concat([a]).forEach(function (f, i) {
      if (!f || f.filename !== a.filename || seen[f.id]) return;
      seen[f.id] = true;
      list.push({ f: f, i: i });
    });
    list.sort(function (x, y) {
      var ax = typeof x.f.at === 'number' ? x.f.at : null, ay = typeof y.f.at === 'number' ? y.f.at : null;
      if (ax !== null && ay !== null && ax !== ay) return ax - ay;
      return x.i - y.i;
    });
    var out = list.map(function (x) { return x.f; });
    var index = 0;
    out.forEach(function (f, i) { if (f.id === a.id) index = i; });
    return { list: out, index: index };
  }

  // latest keeps one file per name, its latest version, in the order of their first appearance: what a list of cards
  // shows when the same file was sent again.
  function latest(files) {
    var last = {}, order = [];
    (files || []).forEach(function (f) {
      if (!(f.filename in last)) order.push(f.filename);
      var v = versionsOf(f, files);
      last[f.filename] = v.list[v.list.length - 1];
    });
    return order.map(function (n) { return last[n]; });
  }

  // meta is the line under a file's name: its size, who sent it and how long ago.
  function meta(a, now) {
    var U = root.LabUtil;
    var parts = [U ? U.bytes(a.size_bytes) : String(a.size_bytes) + ' B'];
    if (a.from) parts.push('from ' + a.from);
    if (typeof a.at === 'number' && U) { var ago = U.ago(a.at, now); parts.push(ago === 'now' ? 'just now' : ago + ' ago'); }
    return parts.join(' · ');
  }

  // numberLines splits text into its lines for the numbered view: {lines, cut, total}.
  function numberLines(text, max) {
    var s = String(text === undefined || text === null ? '' : text).replace(/\r\n?/g, '\n');
    if (s.charAt(s.length - 1) === '\n') s = s.slice(0, -1);
    var lines = s.split('\n');
    var n = max || MAX_LINES;
    return { lines: lines.length > n ? lines.slice(0, n) : lines, cut: lines.length > n, total: lines.length };
  }

  // preview is the first lines of a document as plain words for its thumbnail: markdown's marks left out.
  function preview(text, kind, n) {
    var lines = numberLines(text, n || THUMB_LINES).lines;
    if (kind !== 'markdown') return lines.join('\n');
    return lines.filter(function (l) { return !/^\s*\|?\s*:?-{3,}/.test(l); }).map(function (l) {
      return l.replace(/^\s{0,3}#{1,6}\s+/, '').replace(/^\s*[-*+]\s+/, '• ').replace(/(\*\*|__|`)/g, '').replace(/\|/g, ' ').replace(/\s{2,}/g, ' ').trim();
    }).join('\n');
  }

  // readText fetches a text file, at most limit bytes of it (MAX_TEXT_BYTES by default; a thumbnail reads
  // THUMB_BYTES): {text, partial}.
  function readText(a, limit) {
    var F = root.LabFiles;
    var max = limit || MAX_TEXT_BYTES;
    return root.fetch(urls(a).raw, { credentials: 'same-origin', headers: { Accept: 'text/markdown, text/plain' } }).then(function (res) {
      if (!res.ok) throw new Error('HTTP ' + res.status);
      return F && F.readText ? F.readText(res, max) : res.text().then(function (t) { return { text: t.slice(0, max), partial: t.length > max }; });
    });
  }

  // filenameOf reads the file name of a Content-Disposition header: filename*=utf-8''… first, then filename="…" or
  // filename=…; '' when it names none.
  function filenameOf(disposition) {
    var d = String(disposition || '');
    var m = /filename\*\s*=\s*utf-8''([^;]+)/i.exec(d);
    if (m) { try { return decodeURIComponent(m[1].trim()); } catch (e) { /* a broken name falls through */ } }
    m = /filename\s*=\s*"((?:[^"\\]|\\.)*)"/i.exec(d);
    if (m) return m[1].replace(/\\(.)/g, '$1');
    m = /filename\s*=\s*([^;\s]+)/i.exec(d);
    return m ? m[1] : '';
  }

  // fileOfHeaders is a file as the viewer takes it, from the answer of its own route: the type of Content-Type, the
  // name of Content-Disposition, the size of Content-Length. get(name) reads a header.
  function fileOfHeaders(id, get) {
    var raw = '/v1/attachments/' + encodeURIComponent(id);
    var size = parseInt(get('Content-Length') || '', 10);
    return { id: id, url: raw, filename: filenameOf(get('Content-Disposition')) || id, media_type: String(get('Content-Type') || '').split(';')[0].trim().toLowerCase(),
      size_bytes: isFinite(size) ? size : 0 };
  }

  // --- DOM ---

  function h() { return root.LabUtil.h.apply(null, arguments); }
  function icon(name) { return root.LabUI.icon(name); }
  function iconBtn(name, label, onclick) {
    return h('button', { type: 'button', class: 'vw-icon-btn', 'aria-label': label, title: label, onclick: onclick }, icon(name));
  }
  function seg(options, value, onPick, label) {
    return h('div', { class: 'vw-seg', role: 'group', 'aria-label': label }, options.map(function (o) {
      return h('button', { type: 'button', class: 'vw-seg-btn' + (o[0] === value ? ' on' : ''), 'aria-pressed': String(o[0] === value), text: o[1],
        onclick: function () { if (o[0] !== value) onPick(o[0]); } });
    }));
  }
  function typeBadge(a) { return h('span', { class: 'vw-type vw-type-' + kindOf(a), text: typeLabel(a) }); }

  // whenShown calls fn once the node is near the screen, so a long list does not fetch every file's preview.
  function whenShown(node, fn) {
    if (!root.IntersectionObserver) { fn(); return; }
    var io = new root.IntersectionObserver(function (entries) {
      if (!entries.some(function (e) { return e.isIntersecting; })) return;
      io.disconnect();
      fn();
    }, { rootMargin: '300px' });
    io.observe(node);
  }

  // thumb is a file's preview: the image, the first lines of a document, the prototype running small, or a glyph.
  function thumb(a) {
    var kind = kindOf(a);
    var u = urls(a);
    var t = h('span', { class: 'vw-thumb vw-thumb-' + kind });
    if (kind === 'image') {
      var img = h('img', { src: u.raw, alt: '', loading: 'lazy', draggable: 'false' });
      img.addEventListener('error', function () { root.LabUtil.clear(t); t.appendChild(glyph(a)); });
      t.appendChild(img);
    } else if (kind === 'html') {
      // A preview runs nothing: an empty sandbox, under the route's own sandbox header, draws the page's markup and
      // styles only. The prototype runs, with its scripts, in the viewer (messaging.md, "HTML artifacts").
      t.appendChild(h('iframe', { class: 'vw-thumb-frame', sandbox: '', src: u.run + '#preview', referrerpolicy: 'no-referrer', loading: 'lazy', tabindex: '-1', title: a.filename, 'aria-hidden': 'true' }));
    } else if (kind === 'markdown' || kind === 'text') {
      var lines = h('span', { class: 'vw-thumb-text' });
      t.appendChild(lines);
      whenShown(t, function () {
        readText(a, THUMB_BYTES).then(function (r) { lines.textContent = preview(r.text, kind); }, function () { root.LabUtil.clear(t); t.appendChild(glyph(a)); });
      });
    } else {
      t.appendChild(glyph(a));
    }
    return t;
  }
  function glyph(a) {
    var kind = kindOf(a);
    return h('span', { class: 'vw-thumb-glyph' }, icon('files'), h('span', { text: kind === 'pdf' ? 'PDF document' : TYPE_NAME[kind] }));
  }

  // card draws a file as a tile that opens the viewer: opts.onOpen(file) when given, else the lightbox.
  function card(a, opts) {
    opts = opts || {};
    var v = versionsOf(a, opts.files);
    return h('button', { type: 'button', class: 'vw-card' + (opts.small ? ' small' : '') + (opts.active ? ' active' : ''), 'data-file': a.id, 'data-kind': kindOf(a),
      'aria-label': 'Open ' + a.filename, title: a.filename,
      onclick: function () { if (opts.onOpen) opts.onOpen(a); else open(a, { files: opts.files }); } },
      thumb(a),
      h('span', { class: 'vw-card-meta' },
        h('span', { class: 'vw-card-name' }, typeBadge(a), h('span', { class: 'vw-card-file', text: a.filename })),
        h('span', { class: 'vw-card-sub' },
          h('span', { text: root.LabUtil.bytes(a.size_bytes) }),
          v.list.length > 1 ? h('span', { class: 'vw-ver', text: 'v' + (v.index + 1) + ' of ' + v.list.length }) : null)));
  }

  // cards draws the tiles of a list of files, one per name (its latest version).
  function cards(files, opts) {
    opts = opts || {};
    var all = opts.files || files;
    return h('div', { class: 'vw-cards' }, latest(files).map(function (a) { return card(a, Object.assign({}, opts, { files: all })); }));
  }

  // viewer draws a file at size: the bar (type, name, size, sender, age, and the tools) over the stage, and the notes
  // column as an empty hook. It answers {node, notesHost, destroy}.
  function viewer(a, opts) {
    opts = opts || {};
    var U = root.LabUtil;
    var current = a;
    var zoom = 'fit';
    var device = 'desk';
    var compare = false;
    var bar = h('div', { class: 'vw-bar' });
    var stage = h('div', { class: 'vw-stage', tabindex: '0' });
    var notesHost = h('aside', { class: 'vw-notes', 'data-hook': 'notes', hidden: true, 'aria-label': 'Notes' });
    var node = h('section', { class: 'vw-viewer', 'aria-label': a.filename, 'data-file': a.id }, bar, h('div', { class: 'vw-body' }, stage, notesHost));
    var gone = false;

    function drawBar() {
      U.clear(bar);
      var kind = kindOf(current);
      var u = urls(current);
      var v = versionsOf(current, opts.files);
      bar.appendChild(h('div', { class: 'vw-bar-name' }, typeBadge(current), h('strong', { class: 'vw-name', text: current.filename, title: current.filename }),
        h('span', { class: 'vw-meta', text: meta(current, Date.now()) })));
      var tools = h('div', { class: 'vw-bar-tools' });
      if (v.list.length > 1) {
        tools.appendChild(seg(v.list.map(function (f, i) { return [f.id, 'v' + (i + 1)]; }), current.id, function (id) {
          current = v.list.filter(function (f) { return f.id === id; })[0] || current;
          compare = false;
          node.setAttribute('data-file', current.id);
          if (opts.onVersion) opts.onVersion(current);
          draw();
        }, 'Versions'));
        if (kind === 'image') {
          tools.appendChild(h('button', { type: 'button', class: 'vw-chip' + (compare ? ' on' : ''), 'aria-pressed': String(compare), text: 'Compare',
            onclick: function () { compare = !compare; draw(); } }));
        }
      }
      if (kind === 'html') tools.appendChild(seg(DEVICES, device, function (d) { device = d; draw(); }, 'Frame width'));
      if (kind === 'image' && !compare) tools.appendChild(seg([['fit', 'Fit'], ['100', '100%']], zoom, function (z) { zoom = z; draw(); }, 'Zoom'));
      if (opts.onFull) tools.appendChild(iconBtn(opts.full ? 'shrink' : 'expand', opts.full ? 'Leave full screen' : 'Full screen', opts.onFull));
      if (!opts.inTab) tools.appendChild(h('a', { class: 'vw-icon-btn vw-open-tab', href: u.tab, target: '_blank', rel: 'noopener noreferrer', 'aria-label': 'Open in a tab', title: 'Open in a tab' }, icon('open')));
      tools.appendChild(h('a', { class: 'vw-icon-btn vw-download', href: u.raw, download: current.filename, 'aria-label': 'Download', title: 'Download' }, icon('download')));
      if (opts.onClose) tools.appendChild(iconBtn('close', 'Close', opts.onClose));
      bar.appendChild(tools);
    }

    function failed(into) {
      U.clear(into);
      into.appendChild(h('p', { class: 'vw-failed', text: 'The file could not be shown here. Download it to read it.' }));
    }

    function drawStage() {
      U.clear(stage);
      var kind = kindOf(current);
      var u = urls(current);
      stage.className = 'vw-stage vw-stage-' + kind + ' zoom-' + zoom + (compare ? ' compare' : '');
      if (kind === 'image') {
        if (compare) {
          var v = versionsOf(current, opts.files);
          var prev = v.list[v.index > 0 ? v.index - 1 : 1];
          var pair = v.index > 0 ? [prev, current] : [current, prev];
          stage.appendChild(h('div', { class: 'vw-compare' }, pair.map(function (f) {
            var n = versionsOf(f, opts.files).index + 1;
            var cap = 'v' + n + (typeof f.at === 'number' ? ' · ' + meta({ size_bytes: f.size_bytes, at: f.at }, Date.now()).split(' · ').pop() : '');
            return h('figure', { class: 'vw-figure' + (f.id === current.id ? ' current' : '') }, h('figcaption', { text: cap }),
              h('img', { src: urls(f).raw, alt: f.filename + ', version ' + n, draggable: 'false' }));
          })));
          return;
        }
        var img = h('img', { src: u.raw, alt: current.filename, draggable: 'false' });
        img.addEventListener('error', function () { failed(stage); });
        stage.appendChild(h('div', { class: 'vw-surface' }, img));
      } else if (kind === 'pdf') {
        // A PDF is never framed in the console's page: a link in an embedded PDF navigates the page around it. It opens
        // in a tab of its own, in the browser's viewer, and the view route refuses every frame (ViewPolicy).
        stage.appendChild(h('div', { class: 'vw-other vw-pdf-tab' }, glyph(current),
          h('p', { text: 'A PDF opens in a tab of its own, in the browser’s viewer.' }),
          h('span', { class: 'btn-row' },
            h('a', { class: 'btn primary vw-pdf-open', href: u.view, target: '_blank', rel: 'noopener noreferrer', text: 'Open in a tab' }),
            h('a', { class: 'btn', href: u.raw, download: current.filename, text: 'Download' }))));
      } else if (kind === 'html') {
        // sandbox comes first, as in every frame of an artifact (messaging.md, "HTML artifacts").
        stage.appendChild(h('div', { class: 'vw-device vw-device-' + device },
          h('iframe', { class: 'vw-html', sandbox: 'allow-scripts', src: u.run, referrerpolicy: 'no-referrer', title: current.filename })));
      } else if (kind === 'markdown' || kind === 'text') {
        var box = h('div', { class: kind === 'markdown' ? 'vw-doc' : 'vw-lines' }, h('p', { class: 'note', text: 'Loading…' }));
        stage.appendChild(box);
        var shown = current;
        readText(current).then(function (r) {
          if (gone || shown !== current) return;
          U.clear(box);
          if (kind === 'markdown') {
            var ctx = opts.lane && root.LabBrowse ? { file: root.LabBrowse.fileLink({ lane: opts.lane, attachment: current.id }) } : null;
            box.appendChild(root.LabMarkdown.render(r.text, null, ctx));
            if (r.partial) box.appendChild(h('p', { class: 'note', text: 'The first MiB of the file. Download it for the rest.' }));
            return;
          }
          var n = numberLines(r.text);
          n.lines.forEach(function (line, i) {
            box.appendChild(h('div', { class: 'vw-line' }, h('span', { class: 'vw-ln', 'aria-hidden': 'true', text: String(i + 1) }), h('code', { text: line })));
          });
          if (n.cut || r.partial) box.appendChild(h('p', { class: 'note vw-cut', text: 'The first ' + n.lines.length + ' lines. Download the file for the rest.' }));
        }, function () { if (!gone && shown === current) failed(box); });
      } else {
        stage.appendChild(h('div', { class: 'vw-other' }, h('span', { class: 'vw-thumb-glyph' }, icon('files')),
          h('p', { text: 'This file is not shown here.' }), h('a', { class: 'btn', href: u.raw, download: current.filename, text: 'Download' })));
      }
    }

    function draw() { if (gone) return; drawBar(); drawStage(); }
    draw();
    return {
      node: node,
      notesHost: notesHost,
      current: function () { return current; },
      redraw: draw,
      destroy: function () { gone = true; },
    };
  }

  // open shows a file over the page, at the window's size: a modal dialog that Escape, Close or a press on the
  // backdrop closes, and that gives the whole window to the file with Full screen.
  function open(a, opts) {
    opts = opts || {};
    var full = false;
    var dlg = h('dialog', { class: 'vw-lightbox', 'aria-label': a.filename });
    var v = null;
    function draw(file) {
      if (v) { v.destroy(); dlg.removeChild(v.node); }
      v = viewer(file, { files: opts.files, lane: opts.lane, full: full, onClose: function () { dlg.close(); },
        onFull: function () { full = !full; dlg.classList.toggle('full', full); draw(v.current()); } });
      dlg.appendChild(v.node);
    }
    draw(a);
    dlg.addEventListener('click', function (e) { if (e.target === dlg) dlg.close(); });
    dlg.addEventListener('close', function () { v.destroy(); dlg.remove(); if (opts.onClose) opts.onClose(); });
    document.body.appendChild(dlg);
    dlg.showModal();
    var close = dlg.querySelector('.vw-bar [aria-label="Close"]');
    if (close) close.focus();
    return dlg;
  }

  // page is a file's own page (#/attachments/<id>), where Open in a tab takes a markdown or text file: the viewer at
  // the page's size, the file's type, name and size read from its own route's headers, so the page needs nothing but
  // the ID and draws the file as the viewer does, as text or through markdown.js.
  function page(host, params) {
    var U = root.LabUtil, UI = root.LabUI;
    var gone = false, v = null;
    var box = h('div', { class: 'vw-page' }, UI.loading());
    host.appendChild(box);
    root.fetch('/v1/attachments/' + encodeURIComponent(params.id), { method: 'HEAD', credentials: 'same-origin' }).then(function (res) {
      if (gone) return;
      U.clear(box);
      if (!res.ok) { box.appendChild(UI.errorBox(res.status === 404 ? 'This file is not known to the console, or its time is up.' : 'The file could not be read (HTTP ' + res.status + ').')); return; }
      v = viewer(fileOfHeaders(params.id, function (k) { return res.headers.get(k); }), { inTab: true });
      box.appendChild(v.node);
    }, function (e) { if (gone) return; U.clear(box); box.appendChild(UI.errorBox(e)); });
    return function () { gone = true; if (v) v.destroy(); };
  }

  var V = {
    MAX_TEXT_BYTES: MAX_TEXT_BYTES, MAX_LINES: MAX_LINES, THUMB_BYTES: THUMB_BYTES, DEVICES: DEVICES,
    kindOf: kindOf, typeLabel: typeLabel, preview: preview, urls: urls, versionsOf: versionsOf, latest: latest, meta: meta, numberLines: numberLines,
    readText: readText, filenameOf: filenameOf, fileOfHeaders: fileOfHeaders,
    card: card, cards: cards, viewer: viewer, open: open, page: page,
  };
  if (typeof module !== 'undefined' && module.exports) module.exports = V; else root.LabViewer = V;
})(typeof window !== 'undefined' ? window : globalThis);
