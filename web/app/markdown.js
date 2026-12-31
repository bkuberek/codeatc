// Safe markdown (owner-requests.md, "Rendering the detail"): the detail of an owner request and the markdown files of
// requests and messages are text that an agent wrote, so they are never turned into markup. parse reads the text into a
// tree of plain objects, and build makes DOM nodes from the tree with document.createElement, createTextNode and
// textContent only: nothing here assigns innerHTML or outerHTML or calls insertAdjacentHTML, so no markup in the text
// becomes markup on the page. Supported: paragraphs, line breaks, headings (h3 to h6, below the page's own), *emphasis*,
// **strong**, `code`, fenced code blocks, bulleted and numbered lists, checklists (- [ ] and - [x], with a box that says
// done or not done), tables (a header row, a delimiter row, and rows; a cell's \| is a pipe), rules, block quotes and
// links. Anything else (raw HTML, images) shows as its text.
//
// Links: [text](url), <url> and a bare http:// or https:// URL in running text become links only when the URL parses
// (new URL) as an absolute http: or https: URL with a host and no credentials; anything else (javascript:, data:,
// vbscript:, file:) stays text. Path links use the file hook to resolve on click. An external link is an `a` with
// href from the parsed URL, target=_blank and
// rel="noopener noreferrer", and the link's host follows its text in muted type, so a link's text cannot hide where it
// goes. The tree has no DOM in it, so node tests it (`node --test web/app`).
//
// A tree node is {tag, text?, href?, host?, start?, cls?, label?, children?}. tag '#text' is a text node; the others are
// 'p', 'h3' to 'h6', 'strong', 'em', 'code', 'pre', 'ul', 'ol', 'li', 'blockquote', 'hr', 'div', 'table', 'thead',
// 'tbody', 'tr', 'th', 'td', 'span' and 'a'. A node with a label is an image of its label for a screen reader.
(function (root) {
  'use strict';

  var MAX_DEPTH = 6;          // nesting of quotes, lists and emphasis; deeper text is shown as it is
  var MAX_INLINE = 10000;     // a paragraph longer than this is shown as plain text, which bounds the work of parsing it
  var MAX_LINK_TEXT = 500;
  var MAX_LINK_URL = 2048;

  function text(s) { return { tag: '#text', text: s }; }
  function node(tag, children, extra) {
    var n = { tag: tag, children: children || [] };
    if (extra) Object.keys(extra).forEach(function (k) { n[k] = extra[k]; });
    return n;
  }

  // --- links ---

  // safeURL answers the parsed URL when raw is an absolute http: or https: URL with a host and no credentials, else null.
  function safeURL(raw) {
    var s = String(raw === undefined || raw === null ? '' : raw).trim();
    if (!/^https?:\/\//i.test(s)) return null;
    var u;
    try { u = new root.URL(s); } catch (e) { return null; }
    if (u.protocol !== 'http:' && u.protocol !== 'https:') return null;
    if (!u.hostname || u.username || u.password) return null;
    return u;
  }

  function linkNode(u, children) { return node('a', children, { href: u.href, host: u.host }); }

  // bareNode is a link whose text is the URL itself, so the host is not shown after it again (build leaves it out).
  function bareNode(u, shown) { return node('a', [text(shown)], { href: u.href, host: u.host, bare: true }); }

  // relativeLinks is set while parse reads with {relative: true}: the file browser's markdown, whose links to its
  // neighbours ([plan](../plan.md)) may open in the view. fileLinks enables path candidates for the file drawer.
  var relativeLinks = false;
  var fileLinks = false;
  // parseWork is parse's opts.scanStep while parse runs: a test hook that counts the parser's loop iterations, so a test
  // bounds its work by the input's size rather than by elapsed time.
  var parseWork = null;

  // step counts one iteration: of linkText's hook when one is given, else of parse's.
  function step(work) { if (work) work(); else if (parseWork) parseWork(); }

  function fileTarget(dest) {
    var path = dest.split('#')[0];
    return !!path && !/^[a-z][a-z0-9+.-]*:/i.test(dest) && !/^(\/\/|\\)/.test(dest) &&
      !/[\s\u0000-\u001f\u007f]/.test(dest) && (path.indexOf("/") >= 0 || /\.[a-z0-9]+$/i.test(path));
  }

  // relativeTarget says whether a link's destination is a relative path: no scheme, no leading / or //, no fragment
  // alone. Only build's relative option turns one into a link, and only to where it says.
  function relativeTarget(dest) {
    return !/^[a-z][a-z0-9+.-]*:/i.test(dest) && dest.charAt(0) !== '/' && dest.charAt(0) !== '#' && dest.charAt(0) !== '\\' &&
      !/[\u0000-\u001f\u007f]/.test(dest);
  }

  // --- inline ---

  var PUNCT = /[!-\/:-@\[-`{-~]/;
  function isSpace(c) { return c === '' || /\s/.test(c); }

  // findClose finds the closing run of delim (a run of * of that exact length) after from, skipping escapes and code
  // spans; a closer is not preceded by a space. -1 when there is none.
  function findClose(s, from, delim, memo) {
    var key = delim.length;
    if (memo[key] !== undefined && from >= memo[key]) return -1;
    for (var j = from; j < s.length; j++) {
      step();
      var c = s.charAt(j);
      if (c === '\\') { j++; continue; }
      if (c === '`') {
        var run = 1;
        while (s.charAt(j + run) === '`') { step(); run++; }
        var end = findBackticks(s, j + run, run);
        if (end >= 0) j = end + run - 1; else j += run - 1;
        continue;
      }
      if (c !== '*') continue;
      var n = 1;
      while (s.charAt(j + n) === '*') { step(); n++; }
      if (n === delim.length && j > from && !isSpace(s.charAt(j - 1))) return j;
      j += n - 1;
    }
    if (memo[key] === undefined || from < memo[key]) memo[key] = from;
    return -1;
  }

  // tickRuns indexes the backtick runs of s by length, each length's run starts in order, in one pass. A string is
  // indexed once per parse or linkText call (tickIndex is cleared at their start and end), so a search for a closing
  // run never rescans the text: without it, a text whose runs all differ in length rescanned the rest of the text from
  // every run, work that grows faster than the text.
  var tickIndex = null;
  function tickRuns(s, work) {
    if (!tickIndex) tickIndex = new Map();
    var runs = tickIndex.get(s);
    if (runs) return runs;
    runs = {};
    for (var j = 0; j < s.length; j++) {
      step(work);
      if (s.charAt(j) !== '`') continue;
      var run = 1;
      while (s.charAt(j + run) === '`') { step(work); run++; }
      (runs[run] || (runs[run] = [])).push(j);
      j += run - 1;
    }
    tickIndex.set(s, runs);
    return runs;
  }

  // findBackticks finds the next run of exactly n backticks at or after from, where from is just past a run, so the
  // runs from there on are whole ones. -1 when there is none.
  function findBackticks(s, from, n, work) {
    var starts = tickRuns(s, work)[n];
    if (!starts) return -1;
    var lo = 0, hi = starts.length;
    while (lo < hi) {
      step(work);
      var mid = (lo + hi) >> 1;
      if (starts[mid] < from) lo = mid + 1; else hi = mid;
    }
    return lo < starts.length ? starts[lo] : -1;
  }

  // matchLink reads [text](destination "title") at i. It answers {end, node} or null (the bracket is then text).
  function matchLink(s, i, depth, noLinks, work) {
    var j = i + 1, level = 1;
    var limit = Math.min(s.length, i + MAX_LINK_TEXT + 2);
    for (; j < limit; j++) {
      step(work);
      var c = s.charAt(j);
      if (c === '\\') { j++; continue; }
      if (c === '[') level++;
      else if (c === ']') { level--; if (!level) break; }
    }
    if (level || s.charAt(j + 1) !== '(') return null;
    var label = s.slice(i + 1, j);
    var k = j + 2, parens = 1;
    var stop = Math.min(s.length, k + MAX_LINK_URL + 64);
    for (; k < stop; k++) {
      step(work);
      var d = s.charAt(k);
      if (d === '\\') { k++; continue; }
      if (d === '(') parens++;
      else if (d === ')') { parens--; if (!parens) break; }
      else if (d === '\n') return null;
    }
    if (parens) return null;
    var dest = s.slice(j + 2, k).trim();
    var title = /\s+("[^"]*"|'[^']*')$/.exec(dest);
    if (title) dest = dest.slice(0, title.index);
    if (dest.charAt(0) === '<' && dest.charAt(dest.length - 1) === '>') dest = dest.slice(1, -1);
    if (!dest || dest.length > MAX_LINK_URL || /\s/.test(dest)) return null;
    var u = safeURL(dest);
    if (!u && !noLinks && ((relativeLinks && relativeTarget(dest)) || (fileLinks && fileTarget(dest)))) {
      var inner = parseInline(label, depth + 1, true);
      return { end: k + 1, node: node('rel', inner.length ? inner : [text(dest)], { rel: dest, raw: s.slice(i, k + 1) }) };
    }
    if (!u || noLinks) return null;
    var kids = parseInline(label, depth + 1, true);
    if (!kids.length) kids = [text(u.href)];
    return { end: k + 1, node: linkNode(u, kids) };
  }

  // bareURL reads a URL in running text at i, without the punctuation that ends a sentence. It answers {end, raw}.
  function bareURL(s, i) {
    var m = /^(?:https?:\/\/|www\.)[^\s<>]+/i.exec(s.slice(i, i + MAX_LINK_URL + 1));
    if (!m) return null;
    var raw = m[0];
    for (;;) {
      var last = raw.charAt(raw.length - 1);
      if (/[.,;:!?'"*_~\]}]/.test(last)) { raw = raw.slice(0, -1); continue; }
      if (last === ')' && count(raw, ')') > count(raw, '(')) { raw = raw.slice(0, -1); continue; }
      break;
    }
    return { end: i + raw.length, raw: raw };
  }

  // startsURL says whether a bare URL may begin at i: http://, https:// or a www. host.
  function startsURL(s, i) { return /^(?:https?:\/\/|www\.[^\s.<>])/i.test(s.slice(i, i + 9)); }

  // bareSafe is safeURL for a bare URL; one that starts with www. is read as https.
  function bareSafe(raw) { return safeURL(/^www\./i.test(raw) ? 'https://' + raw : raw); }

  function count(s, ch) { var n = 0; for (var i = 0; i < s.length; i++) if (s.charAt(i) === ch) n++; return n; }

  // parseInline reads the inline markup of one paragraph or item. noLinks is set inside a link's text.
  function parseInline(s, depth, noLinks) {
    if (depth > MAX_DEPTH || s.length > MAX_INLINE) return s ? [text(s)] : [];
    var out = [], buf = '', memo = {};
    function flush() { if (buf) { out.push(text(buf)); buf = ''; } }
    var i = 0;
    while (i < s.length) {
      step();
      var c = s.charAt(i);
      if (c === '\\' && i + 1 < s.length) {
        var nx = s.charAt(i + 1);
        if (PUNCT.test(nx)) { buf += nx; i += 2; continue; }
        buf += c; i++; continue;
      }
      if (c === '\n') { flush(); out.push(node('br')); i++; continue; }
      if (c === '`') {
        var run = 1;
        while (s.charAt(i + run) === '`') { step(); run++; }
        var end = findBackticks(s, i + run, run);
        if (end >= 0) {
          var code = s.slice(i + run, end).replace(/\n/g, ' ');
          if (code.length > 2 && code.charAt(0) === ' ' && code.charAt(code.length - 1) === ' ' && code.trim()) code = code.slice(1, -1);
          flush();
          out.push(node('code', [text(code)]));
          i = end + run;
        } else { buf += s.slice(i, i + run); i += run; }
        continue;
      }
      if (c === '*') {
        var n = 1;
        while (s.charAt(i + n) === '*') { step(); n++; }
        var used = 0;
        if (!isSpace(s.charAt(i + n))) {
          for (var k = Math.min(n, 3); k >= 1 && !used; k--) {
            var open = i + n - k; // the innermost k stars of the run open
            var close = findClose(s, open + k, new Array(k + 1).join('*'), memo);
            if (close < 0) continue;
            var inner = parseInline(s.slice(open + k, close), depth + 1, noLinks);
            var wrapped = k === 3 ? node('em', [node('strong', inner)]) : node(k === 2 ? 'strong' : 'em', inner);
            buf += s.slice(i, open);
            flush();
            out.push(wrapped);
            i = close + k;
            used = 1;
          }
        }
        if (!used) { buf += s.slice(i, i + n); i += n; }
        continue;
      }
      if (c === '!' && s.charAt(i + 1) === '[') {
        // an image is its text: the whole of ![alt](url) is shown as written, with no link in it
        var img = matchLink(s, i + 1, depth, false);
        if (img) { buf += s.slice(i, img.end); i = img.end; continue; }
        buf += c; i++; continue;
      }
      if (c === '[' && !noLinks) {
        var link = matchLink(s, i, depth, noLinks);
        if (link) { flush(); out.push(link.node); i = link.end; continue; }
        buf += c; i++; continue;
      }
      if (c === '<' && !noLinks) {
        var auto = /^<([^\s<>]+)>/.exec(s.slice(i, i + MAX_LINK_URL + 3));
        var au = auto && safeURL(auto[1]);
        if (au) { flush(); out.push(linkNode(au, [text(auto[1])])); i += auto[0].length; continue; }
        buf += c; i++; continue;
      }
      if ((c === 'h' || c === 'H' || c === 'w' || c === 'W') && !noLinks && !/[A-Za-z0-9]/.test(s.charAt(i - 1)) && startsURL(s, i)) {
        var bare = bareURL(s, i);
        if (bare) {
          var bu = bareSafe(bare.raw);
          if (bu) { flush(); out.push(linkNode(bu, [text(bare.raw)])); } else buf += bare.raw;
          i = bare.end;
          continue;
        }
      }
      buf += c; i++;
    }
    flush();
    return out;
  }

  // --- plain text ---

  // linkText reads plain text (a message's body, a note) into tree nodes, where the markdown rules for links apply and
  // nothing else does: [text](url), <url>, a bare http(s):// URL and a bare www. host become links (https for www.);
  // code spans and fenced blocks stay text, and each single-backtick code span goes to opts.code(text) first, which may
  // answer a DOM node for it (the path links of F2). Everything else, emphasis and HTML-looking text included, is text.
  function linkText(src, opts) {
    var previous = fileLinks;
    fileLinks = !!(opts && opts.file);
    var index = tickIndex;
    tickIndex = null;
    try { return parseLinkText(src, opts); } finally { fileLinks = previous; tickIndex = index; }
  }

  function parseLinkText(src, opts) {
    var s = String(src === undefined || src === null ? '' : src).replace(/\u0000/g, '');
    // Optional test hook counts scanner and lookahead iterations, independent of elapsed time.
    var work = opts && opts.scanStep;
    var out = [], buf = '', i = 0;
    function flush() { if (buf) { out.push(text(buf)); buf = ''; } }
    while (i < s.length) {
      step(work);
      var c = s.charAt(i);
      if (c === '\\' && i + 1 < s.length && PUNCT.test(s.charAt(i + 1)) && /[\[`<]/.test(s.charAt(i + 1))) { buf += s.charAt(i + 1); i += 2; continue; }
      if (c === '`') {
        var run = 1;
        while (s.charAt(i + run) === '`') { step(work); run++; }
        var end = findBackticks(s, i + run, run, work);
        if (end < 0) { buf += s.slice(i, i + run); i += run; continue; }
        var inner = s.slice(i + run, end), shown = s.slice(i, end + run);
        var made = opts && opts.code && run === 1 && inner.indexOf('\n') < 0 ? opts.code(inner) : null;
        flush();
        out.push(made ? { tag: '#dom', dom: made } : text(shown));
        i = end + run;
        continue;
      }
      if (c === '[') {
        var link = matchLink(s, i, MAX_DEPTH, false, work);
        if (link && (link.node.tag === 'a' || link.node.tag === 'rel')) { flush(); out.push(link.node); i = link.end; continue; }
        buf += c; i++; continue;
      }
      if (c === '<') {
        var auto = /^<([^\s<>]+)>/.exec(s.slice(i, i + MAX_LINK_URL + 3));
        var au = auto && safeURL(auto[1]);
        if (au) { flush(); out.push(bareNode(au, auto[1])); i += auto[0].length; continue; }
        buf += c; i++; continue;
      }
      if ((c === 'h' || c === 'H' || c === 'w' || c === 'W') && !/[A-Za-z0-9]/.test(s.charAt(i - 1)) && startsURL(s, i)) {
        var bare = bareURL(s, i);
        var bu = bare && bareSafe(bare.raw);
        if (bu) { flush(); out.push(bareNode(bu, bare.raw)); i = bare.end; continue; }
        if (bare) { buf += bare.raw; i = bare.end; continue; }
      }
      buf += c; i++;
    }
    flush();
    return out;
  }

  // --- blocks ---

  var FENCE = /^ {0,3}(`{3,}|~{3,})\s*([^`]*)$/;
  var HEADING = /^ {0,3}#{1,6}[ \t]+(.*?)(?:[ \t]+#+)?[ \t]*$/;
  var QUOTE = /^ {0,3}>/;
  var ITEM = /^( *)([-*+]|\d{1,9}[.)])([ \t]+)(.*)$/;
  var RULE = /^ {0,3}([-*_])(?:[ \t]*\1){2,}[ \t]*$/;
  var DELIMITER = /^ {0,3}\|?[ \t]*:?-+:?[ \t]*(?:\|[ \t]*:?-+:?[ \t]*)*\|?[ \t]*$/;
  var TASK = /^\[([ xX])\][ \t]+(.*)$/;
  var MAX_COLUMNS = 50;
  var MAX_ROWS = 1000;

  // cells splits a table row at its pipes; a \| is a pipe of the cell's text, and the row's outer pipes are optional.
  function cells(line) {
    var s = line.trim();
    if (s.charAt(0) === '|') s = s.slice(1);
    if (s.charAt(s.length - 1) === '|' && s.charAt(s.length - 2) !== '\\') s = s.slice(0, -1);
    var out = [], buf = '';
    for (var i = 0; i < s.length; i++) {
      var c = s.charAt(i);
      if (c === '\\' && s.charAt(i + 1) === '|') { buf += '|'; i++; continue; }
      if (c === '|') { out.push(buf.trim()); buf = ''; continue; }
      buf += c;
    }
    out.push(buf.trim());
    return out;
  }

  // tableAt says whether a table starts at lines[i]: a row with a pipe, then a delimiter row with as many columns.
  function tableAt(lines, i) {
    if (i + 1 >= lines.length || lines[i].indexOf('|') < 0 || lines[i + 1].indexOf('|') < 0 || !DELIMITER.test(lines[i + 1])) return false;
    return cells(lines[i]).length === cells(lines[i + 1]).length;
  }

  // parseTable reads the table at lines[start]: its header, its alignments and its rows, up to a blank line or a line
  // with no pipe. A row with fewer cells is filled, one with more is cut, as GitHub does.
  function parseTable(lines, start) {
    var head = cells(lines[start]).slice(0, MAX_COLUMNS);
    var align = cells(lines[start + 1]).slice(0, MAX_COLUMNS).map(function (d) {
      var l = d.charAt(0) === ':', r = d.charAt(d.length - 1) === ':';
      return l && r ? 'md-center' : r ? 'md-right' : '';
    });
    function row(tag, values) {
      return node('tr', head.map(function (_, c) {
        var extra = align[c] ? { cls: align[c] } : null;
        return node(tag, parseInline(values[c] || '', 1, false), extra);
      }));
    }
    var rows = [], i = start + 2;
    while (i < lines.length && !isBlank(lines[i]) && lines[i].indexOf('|') >= 0 && rows.length < MAX_ROWS) {
      rows.push(row('td', cells(lines[i])));
      i++;
    }
    var table = node('table', [node('thead', [row('th', head)])].concat(rows.length ? [node('tbody', rows)] : []));
    return { node: node('div', [table], { cls: 'md-table' }), next: i };
  }

  function indentOf(line) { return /^ */.exec(line.replace(/\t/g, '    '))[0].length; }
  function isBlank(line) { return !/\S/.test(line); }

  // startsBlock says whether a line begins a block that may interrupt a paragraph.
  function startsBlock(line) {
    if (FENCE.test(line) || HEADING.test(line) || QUOTE.test(line) || RULE.test(line)) return true;
    var m = ITEM.exec(line);
    if (!m || !m[4]) return false;
    return /^[-*+]/.test(m[2]) || /^1[.)]$/.test(m[2]);
  }

  // dedent removes up to n leading spaces.
  function dedent(line, n) {
    var l = line.replace(/\t/g, '    '), i = 0;
    while (i < n && l.charAt(i) === ' ') i++;
    return l.slice(i);
  }

  function parseBlocks(lines, depth) {
    var out = [], i = 0;
    while (i < lines.length) {
      step();
      var line = lines[i];
      if (isBlank(line)) { i++; continue; }
      if (depth >= MAX_DEPTH) {
        // too deep: the rest is one paragraph of text
        out.push(paragraph(lines.slice(i), depth));
        break;
      }
      var f = FENCE.exec(line);
      if (f) {
        var mark = f[1].charAt(0), len = f[1].length, body = [];
        i++;
        while (i < lines.length) {
          step();
          var close = /^ {0,3}(`{3,}|~{3,})\s*$/.exec(lines[i]);
          if (close && close[1].charAt(0) === mark && close[1].length >= len) { i++; break; }
          body.push(lines[i]);
          i++;
        }
        out.push(node('pre', [], { text: body.join('\n') }));
        continue;
      }
      var hd = HEADING.exec(line);
      if (hd) {
        // # is h3, ## h4, ### h5 and the rest h6: the page's own headings stay above the text's.
        var level = /^ {0,3}(#+)/.exec(line)[1].length;
        out.push(node('h' + Math.min(6, level + 2), parseInline(hd[1], 1, false), { cls: 'md-heading' }));
        i++;
        continue;
      }
      if (RULE.test(line)) { out.push(node('hr')); i++; continue; }
      if (tableAt(lines, i)) {
        var tb = parseTable(lines, i);
        out.push(tb.node);
        i = tb.next;
        continue;
      }
      if (QUOTE.test(line)) {
        var inner = [];
        while (i < lines.length && !isBlank(lines[i])) {
          step();
          if (QUOTE.test(lines[i])) inner.push(lines[i].replace(/^ {0,3}> ?/, ''));
          else if (startsBlock(lines[i])) break;
          else inner.push(lines[i]); // a lazy continuation of the quoted paragraph
          i++;
        }
        out.push(node('blockquote', parseBlocks(inner, depth + 1)));
        continue;
      }
      var it = ITEM.exec(line.replace(/\t/g, '    '));
      if (it && it[4]) {
        var res = parseList(lines, i, depth);
        out.push(res.node);
        i = res.next;
        continue;
      }
      var para = [];
      while (i < lines.length && !isBlank(lines[i]) && (!para.length || (!startsBlock(lines[i]) && !tableAt(lines, i)))) { step(); para.push(lines[i]); i++; }
      out.push(paragraph(para, depth));
    }
    return out;
  }

  function paragraph(lines, depth) {
    var joined = lines.map(function (l) { return l.replace(/\s+$/, '').replace(/^\s+/, ''); }).join('\n');
    return node('p', parseInline(joined, depth, false));
  }

  // parseList reads the list that starts at lines[start]: items of one kind at the same indent; a deeper or lazy line
  // belongs to the item above it, and the item's lines are read as blocks again, which makes nested lists.
  function parseList(lines, start, depth) {
    var first = ITEM.exec(lines[start].replace(/\t/g, '    '));
    var base = first[1].length, ordered = /^\d/.test(first[2]);
    var items = [], i = start, tasks = 0;
    var startNo = ordered ? parseInt(first[2], 10) : 1;
    while (i < lines.length) {
      step();
      var line = lines[i].replace(/\t/g, '    ');
      var m = ITEM.exec(line);
      if (!m || !m[4] || m[1].length !== base || /^\d/.test(m[2]) !== ordered) break;
      var contentAt = m[1].length + m[2].length + m[3].length;
      // A checklist item, - [ ] or - [x], starts with a box that says whether it is done.
      var task = TASK.exec(m[4]);
      var body = [task ? task[2] : m[4]];
      i++;
      while (i < lines.length) {
        step();
        var next = lines[i].replace(/\t/g, '    ');
        if (isBlank(next)) {
          // a blank line stays in the item when what follows is indented under it
          var j = i;
          while (j < lines.length && isBlank(lines[j])) { step(); j++; }
          if (j < lines.length && indentOf(lines[j]) > base) { for (; i < j; i++) body.push(''); continue; }
          break;
        }
        var ind = indentOf(next);
        if (ind > base) { body.push(dedent(next, contentAt)); i++; continue; }
        if (ITEM.test(next) || startsBlock(next) || isBlank(lines[i - 1])) break;
        body.push(next.replace(/^\s+/, '')); // a lazy continuation of the item's text
        i++;
      }
      var kids = parseBlocks(body, depth + 1);
      if (kids.length === 1 && kids[0].tag === 'p' && !kids[0].cls) kids = kids[0].children; // a tight item is its text
      if (task) {
        var done = task[1] !== ' ';
        tasks++;
        kids = [node('span', [text(done ? '\u2611' : '\u2610')], { cls: 'md-check', label: done ? 'done' : 'not done' }), text(' ')].concat(kids);
        items.push(node('li', kids, { cls: done ? 'md-task done' : 'md-task' }));
      } else {
        items.push(node('li', kids));
      }
    }
    var extra = ordered && startNo !== 1 && startNo < 1000000000 ? { start: startNo } : {};
    if (tasks === items.length) extra.cls = 'md-tasks';
    return { node: node(ordered ? 'ol' : 'ul', items, extra), next: i };
  }

  // parse reads markdown text into the tree: a list of block nodes. With opts.relative, a link to a relative path
  // becomes a 'rel' node ({rel, raw, children}), which build shows as a link only where its relative option says, and
  // as its text otherwise.
  function parse(src, opts) {
    var s = String(src === undefined || src === null ? '' : src).replace(/\r\n?/g, '\n').replace(/\u0000/g, '');
    relativeLinks = !!(opts && opts.relative);
    fileLinks = !!(opts && opts.file);
    parseWork = (opts && opts.scanStep) || null;
    tickIndex = null;
    try { return parseBlocks(s.split('\n'), 0); } finally { relativeLinks = false; fileLinks = false; parseWork = null; tickIndex = null; }
  }

  // --- DOM ---

  // textOf is the text of a tree node and its children.
  function textOf(n) {
    if (n.tag === '#text') return n.text;
    return (n.children || []).map(textOf).join('') + (n.tag === 'pre' ? n.text || '' : '');
  }

  // build makes DOM nodes from a tree with a document-like object (createElement, createTextNode,
  // createDocumentFragment) and answers the fragment that holds them. opts may hold relative(dest), which answers the
  // href of a relative link ('rel' node) or null to show it as text, and code(text, el), which answers the node to
  // show for an inline code span (el, or an element around it); both are the file browser's.
  function build(tree, doc, opts) {
    opts = opts || {};
    var headings = Object.create(null);
    function make(n) {
      if (n.tag === '#text') return doc.createTextNode(n.text);
      if (n.tag === '#dom') return n.dom;
      if (n.tag === 'rel') {
        if (opts.file) return opts.file(n.rel, textOf(n)) || doc.createTextNode(n.raw);
        var href = opts.relative ? opts.relative(n.rel) : null;
        if (!href) return doc.createTextNode(n.raw);
        var a = doc.createElement('a');
        a.setAttribute('href', href);
        a.setAttribute('class', 'md-rel');
        (n.children || []).forEach(function (c) { a.appendChild(make(c)); });
        return a;
      }
      var el = doc.createElement(n.tag);
      if (n.cls) el.setAttribute('class', n.cls);
      if (/^h[3-6]$/.test(n.tag)) {
        var slug = textOf(n).toLowerCase().replace(/[^\p{L}\p{N}\p{M}_\-\s]/gu, '').replace(/ /g, '-');
        var id = 'user-content-' + slug, suffix = 0;
        while (headings[id]) id = 'user-content-' + slug + '-' + (++suffix);
        headings[id] = true;
        el.setAttribute('id', id);
      }
      if (n.tag === 'pre') {
        var code = doc.createElement('code');
        code.textContent = n.text;
        el.appendChild(code);
        return el;
      }
      if (n.tag === 'a') {
        el.setAttribute('href', n.href);
        el.setAttribute('target', '_blank');
        el.setAttribute('rel', 'noopener noreferrer');
        el.setAttribute('title', n.href);
        el.setAttribute('class', 'md-link');
      }
      if (n.start !== undefined) el.setAttribute('start', String(n.start));
      if (n.label) { el.setAttribute('role', 'img'); el.setAttribute('aria-label', n.label); }
      (n.children || []).forEach(function (c) { el.appendChild(make(c)); });
      if (n.tag === 'code' && opts.code) return opts.code(textOf(n), el) || el;
      if (n.tag === 'a' && !n.bare) {
        var host = doc.createElement('span');
        host.setAttribute('class', 'md-host');
        host.textContent = ' (' + n.host + ')';
        el.appendChild(host);
      }
      return el;
    }
    var frag = doc.createDocumentFragment();
    tree.forEach(function (n) { frag.appendChild(make(n)); });
    return frag;
  }

  // render answers a div of class "md" that shows the markdown text. doc is the document to build in (the page's own
  // by default); opts are parse's and build's.
  function render(src, doc, opts) {
    doc = doc || root.document;
    var box = doc.createElement('div');
    box.setAttribute('class', 'md');
    box.appendChild(build(parse(src, opts), doc, opts));
    return box;
  }

  // linkFragment answers a fragment that shows plain text with its URLs as links (see linkText); opts.code is linkText's.
  function linkFragment(src, doc, opts) {
    doc = doc || root.document;
    var frag = doc.createDocumentFragment();
    frag.appendChild(build(linkText(src, opts), doc, opts));
    return frag;
  }

  var M = { parse: parse, build: build, render: render, safeURL: safeURL, fileTarget: fileTarget, linkText: linkText, linkFragment: linkFragment };
  if (typeof module !== 'undefined' && module.exports) module.exports = M; else root.LabMarkdown = M;
})(typeof window !== 'undefined' ? window : globalThis);
