// The Files view (files.md, "UI"): a project's checkouts, worktrees and folders on one machine, read by that machine's
// atcd while the tab is shown, as a listing beside the file it shows: markdown rendered, text with line numbers, an
// image, an HTML file running in the artifact sandbox; and the links that open a file in it from an owner request, a
// message, a Work item, a folder or a session. The first half is the logic node tests (paths, links, the viewer's
// choice); the second draws the panel. A file's content and names go into the page as text, or through markdown.js,
// never as markup, and HTML runs only in the sandboxed frame.
(function (root) {
  'use strict';

  var MAX_TEXT = 1048576;               // the most of a text file shown; the rest is a download
  var MAX_FILE = 10485760;              // the largest file the view reads
  var REFRESH_AFTER = 30000;            // a page hidden longer than this reads again when it is shown
  var IMAGE = /\.(png|jpe?g|gif|webp)$/i;
  var OPEN_ONLY = /\.(pdf|heic|heif)$/i;
  var BINARY = /\.(zip|gz|tgz|bz2|xz|zst|7z|rar|tar|jar|war|exe|dll|so|dylib|o|a|class|pyc|wasm|woff2?|ttf|otf|eot|ico|icns|mp3|mp4|m4a|mov|avi|mkv|webm|wav|flac|ogg|db|sqlite3?|psd|ai|sketch|bin|dmg|iso|pkg|deb|rpm)$/i;

  // looksLikePath says whether the text of a code span names a file (files.md, "Links"): a / or a name with an
  // extension, no space, no control character, no URL, at most 1,024 bytes.
  function looksLikePath(s) {
    s = String(s || '');
    if (!s || s.length > 1024 || /[\s\u0000-\u001f\u007f`'"<>|]/.test(s) || /^[a-z][a-z0-9+.-]*:/i.test(s)) return false;
    if (s.indexOf('/') >= 0) return /[A-Za-z0-9_]/.test(s) && !/^\/+$/.test(s);
    return /^[^/]*[A-Za-z0-9_-]\.(?=[A-Za-z0-9]{0,9}[A-Za-z])[A-Za-z0-9]{1,10}$/.test(s);
  }

  // clean normalizes a path relative to a root: no empty, . or .. element. It answers null when the path leaves the
  // root or names .git.
  function clean(path) {
    var out = [];
    var parts = String(path || '').split('/');
    for (var i = 0; i < parts.length; i++) {
      var p = parts[i];
      if (p === '' || p === '.') continue;
      if (p === '..') { if (!out.length) return null; out.pop(); continue; }
      if (p === '.git') return null;
      out.push(p);
    }
    return out.join('/');
  }

  // parentOf is the directory a path is in, '' for the root.
  function parentOf(path) {
    var i = String(path || '').lastIndexOf('/');
    return i < 0 ? '' : path.slice(0, i);
  }

  // baseOf is a path's last element.
  function baseOf(path) {
    var i = String(path || '').lastIndexOf('/');
    return i < 0 ? String(path || '') : path.slice(i + 1);
  }

  // relativeTo resolves a link of a file in dir against the root: the path it names without its fragment or query,
  // or null when it leaves the root.
  function relativeTo(dir, dest) {
    var d = String(dest || '').replace(/[#?].*$/, '');
    if (!d) return null;
    try { d = decodeURIComponent(d); } catch (e) { return null; }
    return clean((dir ? dir + '/' : '') + d);
  }

  // href is the location of a place in a project's Files view.
  function href(project, loc) {
    var q = [['tab', 'files'], ['machine', loc.machine], ['root', loc.root], ['worktree', loc.worktree], ['path', loc.path]]
      .filter(function (kv) { return kv[1]; })
      .map(function (kv) { return kv[0] + '=' + encodeURIComponent(kv[1]).replace(/%2F/g, '/'); });
    return '#/projects/' + encodeURIComponent(project) + '?' + q.join('&');
  }

  // viewOf says how a file is shown, from its name and size before it is read: image, open (a PDF or HEIC, a row
  // with Open), binary (Download only), large (past what the view reads), or fetch (read it and decide by its type).
  function viewOf(name, size) {
    if (typeof size === 'number' && size > MAX_FILE) return 'large';
    if (IMAGE.test(name)) return 'image';
    if (OPEN_ONLY.test(name)) return 'open';
    if (BINARY.test(name)) return 'binary';
    return 'fetch';
  }

  // shownAs says how a fetched file is shown, from the type the console sniffed.
  function shownAs(contentType) {
    var t = String(contentType || '').split(';')[0].trim().toLowerCase();
    if (t === 'text/html') return 'html';
    if (t === 'text/markdown') return 'markdown';
    if (t === 'text/plain') return 'text';
    if (/^image\//.test(t)) return 'image';
    return 'binary';
  }

  // loadsNeighbours says whether an HTML page names a script, stylesheet or image by a relative path, which the
  // sandbox cannot load (files.md, "HTML artifacts").
  function loadsNeighbours(html) {
    var re = /<(script|img|link|source|video|audio|iframe)\b[^>]*?\b(src|href)\s*=\s*["']?([^"'\s>]+)/gi;
    var m;
    while ((m = re.exec(String(html || '')))) {
      var tag = m[1].toLowerCase(), url = m[3];
      if (tag === 'link' && !/\brel\s*=\s*["']?stylesheet/i.test(m[0]) && !/\.css(\?|#|$)/i.test(url)) continue;
      if (!/^(data:|blob:|https?:|\/\/|#|javascript:)/i.test(url)) return true;
    }
    return false;
  }

  // codeSpans splits plain text into its parts: {code: true, text} for each `span`, {code: false, text} for the rest.
  function codeSpans(text) {
    var out = [], re = /`([^`\n]+)`/g, last = 0, m;
    text = String(text || '');
    while ((m = re.exec(text))) {
      if (m.index > last) out.push({ code: false, text: text.slice(last, m.index) });
      out.push({ code: true, text: m[1] });
      last = m.index + m[0].length;
    }
    if (last < text.length) out.push({ code: false, text: text.slice(last) });
    return out;
  }

  // numbered cuts text into its lines for the numbered view, without the newline that ends the last.
  function numbered(text) {
    var s = String(text || '').replace(/\r\n?/g, '\n');
    if (s.charAt(s.length - 1) === '\n') s = s.slice(0, -1);
    return s.split('\n');
  }

  // --- links from other pages ---

  // openPath resolves a path (params: {lane, path} or {machine, path}, with project) and opens it in the Files view.
  function openPath(params) {
    return root.LabAPI.resolveFile(params).then(function (r) {
      root.location.hash = href(r.project, { machine: r.machine, root: r.root, worktree: r.worktree, path: r.path });
    }, function (err) {
      root.LabUI.toast(root.LabUI.messageOf(err), 'error');
    });
  }

  // codeLink is markdown.js's code hook for text a session wrote (an owner request's detail): a code span that names
  // a file becomes a link that opens it, resolved when clicked against ctx ({lane} or {machine}).
  function codeLink(ctx) {
    return function (text, el) {
      if (!looksLikePath(text) || (!ctx.lane && !ctx.machine)) return el;
      var params = { path: text, lane: ctx.lane, machine: ctx.lane ? '' : ctx.machine, project: ctx.project };
      return root.LabUtil.h('a', { class: 'path-link', href: '#', title: 'Open in Files', onclick: function (e) { e.preventDefault(); openPath(params); } }, el);
    };
  }

  // File candidates resolve on click. The owner's file route checks existence and confinement before a drawer opens.
  function fileLink(ctx) {
    return function (dest, label) {
      if (!ctx || (!ctx.lane && !ctx.machine)) return null;
      var a = root.LabUtil.h('a', { class: 'path-link md-file', href: '#', text: label, title: 'Open file' });
      var pending = false;
      a.addEventListener('click', function (e) {
        e.preventDefault(); e.stopPropagation();
        if (pending) return;
        pending = true;
        var parts = dest.split('#'), path;
        try { path = decodeURIComponent(parts[0]); } catch (_) { missing(); return; }
        var anchor = parts.slice(1).join('#');
        var params = Object.assign({}, ctx, { path: path });
        return root.LabAPI.resolveFile(params).then(function (r) {
          return readPreview(r).then(function (preview) {
            fileDrawer(r, preview, anchor);
          });
        }).catch(missing).finally(function () { pending = false; });
        function missing(err) {
          if (retryAuthentication(err)) return;
          var text = root.LabUtil.h('span', { class: 'file-not-found', text: label, title: 'File not found: ' + dest });
          a.replaceWith(text);
        }
      });
      return a;
    };
  }

  function retryAuthentication(err) {
    if (!err || err.status !== 401) return false;
    root.LabUI.toast('Sign in to open this file, then try the link again.', 'error');
    return true;
  }

  function readPreview(loc) {
    var API = root.LabAPI;
    return root.fetch(API.fileURL(loc.project, loc), { credentials: 'same-origin' }).then(function (res) {
      if (!res.ok) { var err = new Error('File not found'); err.status = res.status; throw err; }
      var kind = shownAs(res.headers.get('Content-Type'));
      if (kind === 'markdown' || kind === 'text') {
        return root.LabFiles.readText(res, MAX_TEXT).then(function (r) { return { kind: kind, text: r.text, partial: r.partial }; });
      }
      if (res.body) res.body.cancel();
      return { kind: kind };
    });
  }

  function fileDrawer(loc, preview, anchor) {
    var U = root.LabUtil, h = U.h, UI = root.LabUI, API = root.LabAPI;
    var stack = [], current, dlg, navigation = 0;
    var box = h('div', { class: 'file-drawer-content' });
    var initialScroll = root.scrollY;
    function show(at, data, fragment, back) {
      if (current && !back) stack.push({ loc: current.loc, preview: current.preview, scroll: box.querySelector('.file-drawer-body').scrollTop });
      current = { loc: at, preview: data };
      U.clear(box);
      var body = h('div', { class: 'file-drawer-body' });
      var url = API.fileURL(at.project, at);
      var actions = h('div', { class: 'btn-row wrap' },
        stack.length ? UI.action('button', { class: 'btn small drawer-back', text: 'Back', onclick: function () {
          navigation++; var prev = stack.pop(); show(prev.loc, prev.preview, '', true); box.querySelector('.file-drawer-body').scrollTop = prev.scroll;
        } }) : null,
        UI.action('a', { class: 'btn small', href: href(at.project, at), text: 'Open in Files' }),
        UI.action('button', { class: 'btn small drawer-close', text: 'Close', onclick: function () { dlg.close(); } }));
      box.appendChild(h('header', null, h('h2', { text: baseOf(at.path) }), h('p', { class: 'mono sub', text: at.project + '/' + at.path }), actions));
      box.appendChild(body);
      var directory = parentOf(at.path);
      // The location is already relative to a known root. Resolve the next path through that root's Files URL,
      // then read it with the same checks; no guessed absolute checkout path is sent to the resolver.
      var next = function (dest, label) {
        var a = h('a', { href: '#', class: 'path-link md-file', text: label });
        a.addEventListener('click', function (e) {
          e.preventDefault(); e.stopPropagation();
          var bits = dest.split('#'), path;
          function missing(err) { if (!retryAuthentication(err)) a.replaceWith(h('span', { text: label, title: 'File not found: ' + dest })); }
          try { path = decodeURIComponent(bits[0]); } catch (_) { missing(); return; }
          var request = ++navigation;
          if (path.charAt(0) === '/') {
            API.resolveFile({ machine: at.machine, path: path }).then(function (target) {
              return readPreview(target).then(function (r) { if (request === navigation && dlg.open) show(target, r, bits.slice(1).join('#')); });
            }).catch(missing);
            return;
          }
          var to = path ? clean((directory ? directory + '/' : '') + path) : at.path;
          if (to === null) { missing(); return; }
          var target = Object.assign({}, at, { path: to });
          readPreview(target).then(function (r) { if (request === navigation && dlg.open) show(target, r, bits.slice(1).join('#')); }).catch(missing);
        });
        return a;
      };
      if (data.kind === 'markdown' && !data.partial) body.appendChild(root.LabMarkdown.render(data.text, null, { file: next }));
      else if (data.kind === 'text' || data.kind === 'markdown') body.appendChild(h('pre', { class: 'file-text', text: data.text }));
      else if (data.kind === 'image') body.appendChild(h('img', { class: 'browse-image', src: url, alt: baseOf(at.path) }));
      else if (data.kind === 'html') body.appendChild(h('iframe', { class: 'artifact-frame', sandbox: 'allow-scripts', referrerpolicy: 'no-referrer', src: API.fileURL(at.project, at, 'artifact'), title: baseOf(at.path) }));
      else body.appendChild(UI.action('a', { class: 'btn', href: url, download: baseOf(at.path), text: 'Download' }));
      if (data.partial) body.appendChild(h('a', { href: url, text: 'Download the complete file' }));
      if (fragment) root.requestAnimationFrame(function () {
        var id; try { id = decodeURIComponent(fragment); } catch (_) { return; }
        var heading = Array.prototype.find.call(body.querySelectorAll('[id]'), function (el) { return el.id === id || el.id === 'user-content-' + id; });
        if (heading) body.scrollTop = heading.offsetTop;
      });
    }
    show(loc, preview, anchor);
    dlg = UI.sheet('Project file', box);
    dlg.classList.add('file-drawer');
    dlg.addEventListener('close', function () { root.scrollTo(0, initialScroll); });
  }

  // pathText shows plain text (a message's body) with its code spans that name a file as links, its URLs as links that
  // open in a new tab (markdown.js, linkText), and the rest as text. Without ctx a code span stays text.
  function pathText(text, ctx) {
    var link = ctx ? codeLink(ctx) : null;
    return root.LabMarkdown.linkFragment(text, root.document, { file: ctx ? fileLink(ctx) : null, code: function (span) {
      if (!link) return null;
      var el = root.LabUtil.h('code', { text: span });
      var out = link(span, el);
      return out === el ? null : out;
    } });
  }

  // --- the panel ---

  // panel is the Files tab of a project: show() reads, hide() stops reading, open(q) goes to a place.
  function panel(project) {
    var U = root.LabUtil, h = U.h, UI = root.LabUI, API = root.LabAPI;
    var p = project;
    var shown = false, hiddenAt = 0, loaded = false, seq = 0, fileSeq = 0, prefixSeq = 0;
    var machines = [], roots = [];
    var loc = { machine: '', root: '', worktree: '', path: '' };
    var file = '';               // the open file, relative to the root
    var want = null;             // a place asked for before the machines were read
    var entries = [], more = 0, filter = '';   // the whole listing of the directory, and what it left out
    var found = null;            // the answer to the name filter, asked of atcd when the listing had more

    var machineSel = h('select', { 'aria-label': 'Machine', onchange: function () { go({ machine: machineSel.value, root: '', worktree: '', path: '' }); } });
    var rootSel = h('select', { 'aria-label': 'Root', onchange: function () {
      var v = rootSel.value.split('\u0000');
      go({ machine: loc.machine, root: v[0], worktree: v[1] || '', path: '' });
    } });
    var refresh = UI.action('button', { class: 'btn small', type: 'button', text: 'Refresh', onclick: function () { reload(); } });
    var copy = UI.copyButton(function () { return absolute(file || loc.path); }, 'Copy path');
    var crumbs = h('nav', { class: 'browse-crumbs', 'aria-label': 'Path' });
    var filterBox = h('input', { type: 'search', class: 'browse-filter', placeholder: 'Filter by name', 'aria-label': 'Filter by name', oninput: function () {
      filter = filterBox.value.trim();
      found = null;
      if (more && filter) list(filter); else drawList();
    } });
    var listBox = h('div', { class: 'browse-list', role: 'list' });
    var fileBox = h('div', { class: 'browse-file' });
    var status = h('div', { class: 'browse-status' });
    var node = h('div', { class: 'browse' },
      h('div', { class: 'browse-head' },
        h('label', { class: 'browse-pick' }, h('span', { class: 'sub', text: 'Machine' }), machineSel),
        h('label', { class: 'browse-pick' }, h('span', { class: 'sub', text: 'Root' }), rootSel),
        h('div', { class: 'btn-row' }, refresh, copy)),
      status,
      crumbs,
      h('div', { class: 'browse-cols' }, h('div', { class: 'browse-left' }, filterBox, listBox), fileBox));

    function onVisible() {
      if (root.document.hidden) { hiddenAt = Date.now(); return; }
      if (shown && hiddenAt && Date.now() - hiddenAt > REFRESH_AFTER) reload();
      hiddenAt = 0;
    }
    root.document.addEventListener('visibilitychange', onVisible);

    function rootOf(slug) { return roots.filter(function (r) { return r.slug === slug; })[0]; }
    function dirOf(r) {
      if (!r) return '';
      if (!loc.worktree) return r.path;
      var w = (r.worktrees || []).filter(function (x) { return x.name === loc.worktree || baseOf(x.path) === loc.worktree; })[0];
      return w ? w.path : '';
    }
    function absolute(rel) {
      var dir = dirOf(rootOf(loc.root));
      return dir ? (rel ? dir + '/' + rel : dir) : '';
    }

    // keep puts the place in the location, without a new history entry or a new draw of the page.
    function keep() {
      var to = href(p.slug, { machine: machineName(loc.machine), root: loc.root, worktree: loc.worktree, path: file || loc.path });
      if (root.location.hash !== to && root.history && root.history.replaceState) root.history.replaceState(root.history.state, '', to);
    }
    function machineName(id) { var m = machines.filter(function (x) { return x.id === id || x.name === id; })[0]; return m ? m.name : id; }
    function machineOf(ref) { return machines.filter(function (x) { return x.id === ref || x.name === ref; })[0]; }

    function say(text, kind) {
      U.clear(status);
      if (text) status.appendChild(h('p', { class: 'note' + (kind === 'error' ? ' error-text' : ''), text: text }));
    }

    // go moves to a place: a machine, a root, a directory or a file.
    function go(next) {
      var machineChanged = next.machine !== loc.machine;
      loc = { machine: next.machine, root: next.root || '', worktree: next.worktree || '', path: next.path || '' };
      file = '';
      if (machineChanged || !roots.length) { loadRoots(); return; }
      if (!loc.root) { pickRoot(); return; }
      drawRootSel();
      list('');
    }

    function loadMachines() {
      var my = ++seq;
      say('Reading the machines…');
      return API.filesMachines(p.id).then(function (r) {
        if (my !== seq) return;
        machines = r.machines || [];
        loaded = true;
        U.clear(machineSel);
        machines.forEach(function (m) {
          machineSel.appendChild(h('option', { value: m.id, text: m.name + (m.status !== 'online' ? ' (' + m.status + ')' : '') + (m.files ? '' : ' · upgrade atcd') }));
        });
        if (!machines.length) {
          say('No machine has a checkout or a folder of this project. Add a checkout path in Repositories or a folder path in Folders.');
          return;
        }
        var start = want || {};
        var m = machineOf(start.machine) || machines.filter(function (x) { return x.default; })[0] || machines[0];
        want = null;
        loc = { machine: m.id, root: start.root || '', worktree: start.worktree || '', path: start.path || '' };
        file = '';
        loadRoots(start.path || '');
      }, function (err) { if (my === seq) say(UI.messageOf(err), 'error'); });
    }

    function loadRoots(target) {
      var my = ++seq;
      machineSel.value = loc.machine;
      U.clear(listBox); U.clear(fileBox); U.clear(crumbs);
      var m = machineOf(loc.machine);
      if (m && !m.files) { say('atcd on ' + m.name + ' browses no files: upgrade it to release F2 or later.', 'error'); return; }
      if (m && m.status !== 'online') say(m.name + ' is ' + m.status + ': its files can be read once it is back.', 'error');
      else say('Reading the roots on ' + (m ? m.name : 'the machine') + '…');
      API.filesRoots(p.id, loc.machine).then(function (r) {
        if (my !== seq) return;
        roots = r.roots || [];
        say('');
        if (!roots.length) { say('The project has no checkout or folder on this machine.'); return; }
        if (!loc.root || !rootOf(loc.root)) pickRoot(target);
        else { drawRootSel(); openTarget(target || loc.path); }
      }, function (err) { if (my === seq) { roots = []; U.clear(rootSel); say(UI.messageOf(err), 'error'); } });
    }

    function pickRoot(target) {
      var first = roots.filter(function (r) { return r.exists; })[0] || roots[0];
      loc.root = first.slug; loc.worktree = '';
      drawRootSel();
      openTarget(target || '');
    }

    function drawRootSel() {
      U.clear(rootSel);
      var repos = roots.filter(function (r) { return r.kind === 'repository'; });
      var folders = roots.filter(function (r) { return r.kind === 'folder'; });
      function opt(r, w) {
        var label = w ? '  ↳ ' + w.name + (w.branch ? ' · ' + w.branch : '') + (w.exists ? '' : ' (missing)')
          : r.slug + (r.branch ? ' · ' + r.branch : '') + (r.exists ? '' : ' (missing)');
        var o = h('option', { value: r.slug + '\u0000' + (w ? w.name : ''), text: label });
        if ((w && !w.exists) || (!w && !r.exists)) o.disabled = true;
        return o;
      }
      if (repos.length) rootSel.appendChild(h('optgroup', { label: 'Repositories' }, repos.map(function (r) {
        return [opt(r)].concat((r.worktrees || []).map(function (w) { return opt(r, w); }));
      }).reduce(function (a, b) { return a.concat(b); }, [])));
      if (folders.length) rootSel.appendChild(h('optgroup', { label: 'Folders' }, folders.map(function (r) { return opt(r); })));
      var wt = loc.worktree;
      var r = rootOf(loc.root);
      if (wt && r) {
        var w = (r.worktrees || []).filter(function (x) { return x.name === wt || baseOf(x.path) === wt; })[0];
        if (w) wt = w.name;
      }
      rootSel.value = loc.root + '\u0000' + wt;
    }

    // openTarget opens a path that may be a directory or a file: it lists it, and when it is no directory, lists its
    // directory and opens it.
    function openTarget(path) {
      loc.path = path || '';
      list('', function (err) {
        if (!path || !err || err.code !== 'invalid') return false;
        loc.path = parentOf(path);
        list('', null, function () { openFile(path); });
        return true;
      });
    }

    function list(prefix, onError, then) {
      // A prefix read has its own counter and never drops a directory listing; a directory listing drops prefix reads.
      var my = prefix ? ++prefixSeq : ++seq, dir = seq;
      if (!prefix) { prefixSeq++; filter = ''; filterBox.value = ''; found = null; fileSeq++; }
      drawCrumbs();
      if (!prefix) { U.clear(listBox); listBox.appendChild(UI.loading()); }
      API.filesList(p.id, { machine: loc.machine, root: loc.root, worktree: loc.worktree, path: loc.path }, prefix).then(function (r) {
        if (prefix ? (my !== prefixSeq || dir !== seq) : my !== seq) return;
        if (prefix) { if (prefix !== filter) return; found = r.entries || []; } else { entries = r.entries || []; more = r.more || 0; }
        drawList();
        if (!file && !then) { showDirectory(); keep(); }
        if (then) then();
      }, function (err) {
        if (prefix ? (my !== prefixSeq || dir !== seq) : my !== seq) return;
        if (onError && onError(err)) return;
        U.clear(listBox);
        listBox.appendChild(UI.errorBox(err));
      });
    }

    function drawCrumbs() {
      U.clear(crumbs);
      var parts = loc.path ? loc.path.split('/') : [];
      var label = loc.root + (loc.worktree ? ' @ ' + loc.worktree : '');
      crumbs.appendChild(h('button', { type: 'button', class: 'crumb', text: label, onclick: function () { go({ machine: loc.machine, root: loc.root, worktree: loc.worktree, path: '' }); } }));
      parts.forEach(function (part, i) {
        crumbs.appendChild(h('span', { class: 'crumb-sep', text: '/' }));
        var to = parts.slice(0, i + 1).join('/');
        crumbs.appendChild(h('button', { type: 'button', class: 'crumb', text: part, onclick: function () { go({ machine: loc.machine, root: loc.root, worktree: loc.worktree, path: to }); } }));
      });
      if (file) {
        crumbs.appendChild(h('span', { class: 'crumb-sep', text: '/' }));
        crumbs.appendChild(h('span', { class: 'crumb current', text: baseOf(file) }));
      }
    }

    function drawList() {
      U.clear(listBox);
      if (loc.path) listBox.appendChild(row({ name: '..', kind: 'dir' }, parentOf(loc.path)));
      var lower = filter.toLowerCase();
      var source = found || entries;
      var shownEntries = source.filter(function (e) { return !lower || e.name.toLowerCase().indexOf(lower) === 0; });
      shownEntries.forEach(function (e) { listBox.appendChild(row(e, (loc.path ? loc.path + '/' : '') + e.name)); });
      if (!shownEntries.length) listBox.appendChild(h('p', { class: 'note', text: filter ? 'No name starts with “' + filter + '”.' : 'This directory is empty.' }));
      if (more && !filter) listBox.appendChild(h('p', { class: 'note', text: more + ' more entries: filter by name to find one.' }));
    }

    function row(e, path) {
      var isDir = e.kind === 'dir';
      var meta = e.refused ? e.refused : isDir ? '' : [typeof e.size === 'number' ? U.bytes(e.size || 0) : '', e.mtime_ms ? U.ago(e.mtime_ms) : ''].filter(Boolean).join(' · ');
      var b = h('button', { type: 'button', class: 'browse-row' + (isDir ? ' dir' : '') + (e.refused ? ' refused' : '') + (file === path ? ' selected' : ''), role: 'listitem',
        title: e.refused || (e.link ? 'A link' : ''), onclick: function () {
          if (e.refused || e.kind === 'other') return;
          if (isDir) go({ machine: loc.machine, root: loc.root, worktree: loc.worktree, path: path });
          else openFile(path, e);
        } },
        h('span', { class: 'browse-icon', 'aria-hidden': 'true', text: isDir ? '▸' : e.kind === 'other' ? '·' : '' }),
        h('span', { class: 'browse-name', text: e.name + (isDir && e.name !== '..' ? '/' : '') + (e.link ? ' ↪' : '') }),
        h('span', { class: 'browse-meta sub', text: meta }));
      if (e.refused || e.kind === 'other') b.setAttribute('aria-disabled', 'true');
      return b;
    }

    function showDirectory() {
      U.clear(fileBox);
      node.classList.remove('file-open');
      var dirs = entries.filter(function (e) { return e.kind === 'dir'; }).length;
      fileBox.appendChild(h('div', { class: 'browse-empty' },
        h('p', { class: 'note', text: (loc.path || loc.root) + ': ' + dirs + ' director' + (dirs === 1 ? 'y' : 'ies') + ', ' + (entries.length - dirs) + ' file' + (entries.length - dirs === 1 ? '' : 's') + (more ? ' and ' + more + ' more' : '') + '.' }),
        h('p', { class: 'note', text: 'Choose a file to read it. Nothing here can be changed: ask the session that owns it.' })));
    }

    // openFile shows a file of the listing.
    function openFile(path, entry) {
      file = path;
      entry = entry || entries.filter(function (e) { return e.name === baseOf(path); })[0] || { name: baseOf(path) };
      keep();
      drawCrumbs();
      listBox.querySelectorAll('.browse-row.selected').forEach(function (r) { r.classList.remove('selected'); });
      node.classList.add('file-open');
      var at = { machine: loc.machine, root: loc.root, worktree: loc.worktree, path: path };
      var rawURL = API.fileURL(p.id, at, 'raw'), downloadURL = API.fileURL(p.id, at, 'raw', true);
      var name = baseOf(path);
      var back = UI.action('button', { class: 'btn small browse-back', type: 'button', text: '← Files', onclick: function () { file = ''; keep(); drawCrumbs(); showDirectory(); } });
      var actions = h('span', { class: 'btn-row wrap file-actions' });
      var head = h('div', { class: 'file-head' }, back, h('span', { class: 'file-name', text: name }),
        h('span', { class: 'sub', text: [typeof entry.size === 'number' ? U.bytes(entry.size) : '', entry.mtime_ms ? 'changed ' + U.ago(entry.mtime_ms) : ''].filter(Boolean).join(' · ') }), actions);
      var body = h('div', { class: 'browse-view' });
      U.clear(fileBox);
      fileBox.appendChild(head);
      fileBox.appendChild(body);
      function download() { actions.appendChild(UI.action('a', { class: 'btn small', href: downloadURL, download: name, text: 'Download' })); }
      var view = viewOf(name, entry.size);
      if (view === 'large') { body.appendChild(h('p', { class: 'note', text: 'This file is larger than 10 MiB, which the view does not read.' })); return; }
      if (view === 'image') {
        var img = h('img', { class: 'browse-image', src: rawURL, alt: name });
        img.addEventListener('error', function () { U.clear(body); body.appendChild(h('p', { class: 'note', text: 'The image could not be shown. Download it to look at it.' })); });
        body.appendChild(h('a', { href: rawURL, target: '_blank', rel: 'noopener' }, img));
        download();
        return;
      }
      if (view === 'open' || view === 'binary') {
        if (view === 'open') actions.appendChild(h('a', { class: 'btn small', href: rawURL, target: '_blank', rel: 'noopener', text: 'Open' }));
        download();
        body.appendChild(h('p', { class: 'note', text: view === 'open' ? 'Open it in a tab, or download it.' : 'A binary file: download it to look at it.' }));
        return;
      }
      download();
      body.appendChild(UI.loading());
      var my = ++fileSeq;
      root.fetch(rawURL, { credentials: 'same-origin' }).then(function (res) {
        if (!res.ok) return res.json().then(function (j) { throw new API.ApiError(res.status, (j.error || {}).code, (j.error || {}).message || 'HTTP ' + res.status); }, function () { throw new Error('HTTP ' + res.status); });
        var kind = shownAs(res.headers.get('Content-Type'));
        if (kind === 'binary' || kind === 'image') { res.body && res.body.cancel && res.body.cancel(); return { kind: kind }; }
        return root.LabFiles.readText(res, MAX_TEXT + 1).then(function (r) { r.kind = kind; return r; });
      }).then(function (r) {
        if (my !== fileSeq) return;
        U.clear(body);
        if (r.kind === 'binary' || r.kind === 'image') { body.appendChild(h('p', { class: 'note', text: 'This file is not text: download it to look at it.' })); return; }
        var cut = r.partial || r.text.length > MAX_TEXT;
        var text = cut ? r.text.slice(0, MAX_TEXT) : r.text;
        if (cut) body.appendChild(h('p', { class: 'note', text: 'The first MiB of the file. Download it for the rest.' }));
        if (r.kind === 'html' && !cut) { htmlView(body, actions, at, text); return; }
        if (r.kind === 'markdown' && !cut) { markdownView(body, actions, text, parentOf(path)); return; }
        body.appendChild(linesNode(text));
      }, function (err) {
        if (my !== fileSeq) return;
        U.clear(body);
        body.appendChild(UI.errorBox(err));
      });
    }

    function toggle(actions, labels, draw) {
      var buttons = labels.map(function (label, i) {
        return h('button', { type: 'button', class: 'btn small' + (i === 0 ? ' on' : ''), 'aria-pressed': String(i === 0), text: label, onclick: function () {
          buttons.forEach(function (b, j) { b.classList.toggle('on', j === i); b.setAttribute('aria-pressed', String(j === i)); });
          draw(i);
        } });
      });
      actions.insertBefore(h('span', { class: 'seg' }, buttons), actions.firstChild);
      draw(0);
    }

    function htmlView(body, actions, at, text) {
      var src = API.fileURL(p.id, at, 'artifact');
      actions.insertBefore(h('a', { class: 'btn small', href: src, target: '_blank', rel: 'noopener noreferrer', text: 'Open in a tab' }), actions.firstChild);
      var notice = loadsNeighbours(text)
        ? h('p', { class: 'note warn-text', text: 'This page loads files beside it, which a sandboxed preview cannot. Ask for a self-contained file.' }) : null;
      toggle(actions, ['Preview', 'Source'], function (i) {
        U.clear(body);
        if (i === 1) { body.appendChild(linesNode(text)); return; }
        if (notice) body.appendChild(notice);
        // sandbox comes first: without allow-same-origin the page has no origin of the console's (files.md, "HTML artifacts").
        body.appendChild(h('iframe', { class: 'artifact-frame browse-frame', sandbox: 'allow-scripts', src: src, referrerpolicy: 'no-referrer', title: baseOf(at.path) }));
      });
    }

    function markdownView(body, actions, text, dir) {
      var opts = {
        relative: function (dest) {
          var to = relativeTo(dir, dest);
          return to === null ? null : href(p.slug, { machine: machineName(loc.machine), root: loc.root, worktree: loc.worktree, path: to });
        },
      };
      toggle(actions, ['Rendered', 'Source'], function (i) {
        U.clear(body);
        body.appendChild(i === 1 ? linesNode(text) : root.LabMarkdown.render(text, null, opts));
      });
    }

    function linesNode(text) {
      var pre = h('pre', { class: 'file-lines' });
      numbered(text).forEach(function (line) { pre.appendChild(h('span', { class: 'ln', text: line + '\n' })); });
      return pre;
    }

    function reload() {
      if (!loaded) { loadMachines(); return; }
      var keepFile = file;
      if (!roots.length) { loadRoots(keepFile || loc.path); return; }
      list('', null, keepFile ? function () { openFile(keepFile); } : null);
    }

    return {
      node: node,
      show: function () {
        shown = true;
        if (!loaded) loadMachines();
        else if (want) { var w = want; want = null; openAt(w); }
      },
      hide: function () { shown = false; },
      stop: function () { shown = false; seq++; fileSeq++; root.document.removeEventListener('visibilitychange', onVisible); },
      update: function (next) { p = next; },
      // open goes to a place from the location's query ({machine, root, worktree, path}).
      open: function (q) {
        var w = { machine: q.machine || '', root: q.root || '', worktree: q.worktree || '', path: clean(q.path || '') || '' };
        if (!loaded || !shown) { want = w; return; }
        openAt(w);
      },
    };

    function openAt(w) {
      var m = machineOf(w.machine) || machineOf(loc.machine);
      if (!m) return;
      var changed = m.id !== loc.machine;
      loc = { machine: m.id, root: w.root || loc.root, worktree: w.root ? w.worktree : loc.worktree, path: '' };
      file = '';
      if (changed || !roots.length) loadRoots(w.path);
      else { if (!rootOf(loc.root)) { pickRoot(w.path); return; } drawRootSel(); openTarget(w.path); }
    }
  }

  var B = {
    looksLikePath: looksLikePath, clean: clean, parentOf: parentOf, baseOf: baseOf, relativeTo: relativeTo, viewOf: viewOf, shownAs: shownAs,
    loadsNeighbours: loadsNeighbours, codeSpans: codeSpans, numbered: numbered, href: href,
    fileLink: fileLink, fileDrawer: fileDrawer, panel: panel, openPath: openPath, codeLink: codeLink, pathText: pathText,
  };
  if (typeof module !== 'undefined' && module.exports) module.exports = B; else root.LabBrowse = B;
})(typeof window !== 'undefined' ? window : globalThis);
