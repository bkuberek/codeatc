// Small helpers of the web UI: DOM building, time and size formatting, ULIDs, the terminal screen's colours, and the
// order of the session table. Text from the data goes into the page with textContent, never as markup: a session
// title holds words a person typed. The pure functions run under `node --test web/app`.
(function (root) {
  'use strict';

  var CROCKFORD = '0123456789ABCDEFGHJKMNPQRSTVWXYZ';

  // h builds an element: h('div', {class: 'x', onclick: fn, 'data-a': 'b'}, child, 'text', [more children]).
  // A string child becomes a text node. An on* property adds an event listener.
  function h(tag, props) {
    var node = document.createElement(tag);
    if (props) {
      Object.keys(props).forEach(function (key) {
        var value = props[key];
        if (value === undefined || value === null || value === false) return;
        if (key === 'class') node.className = value;
        else if (key === 'text') node.textContent = value;
        else if (key.slice(0, 2) === 'on') node.addEventListener(key.slice(2), value);
        else if (key === 'value') node.value = value;
        else if (value === true) node.setAttribute(key, '');
        else node.setAttribute(key, value);
      });
    }
    for (var i = 2; i < arguments.length; i++) append(node, arguments[i]);
    return node;
  }

  function append(node, child) {
    if (child === undefined || child === null || child === false) return;
    if (Array.isArray(child)) child.forEach(function (c) { append(node, c); });
    else if (typeof child === 'string' || typeof child === 'number') node.appendChild(document.createTextNode(String(child)));
    else node.appendChild(child);
  }

  function clear(node) { while (node.firstChild) node.removeChild(node.firstChild); return node; }

  // --- time and size ---

  function ago(ms, now) {
    if (ms === null || ms === undefined) return 'never';
    var s = Math.max(0, Math.round(((now || Date.now()) - ms) / 1000));
    if (s < 5) return 'now';
    if (s < 60) return s + 's';
    if (s < 3600) return Math.floor(s / 60) + 'm';
    if (s < 86400) return Math.floor(s / 3600) + 'h';
    return Math.floor(s / 86400) + 'd';
  }

  function until(ms, now) {
    if (ms === null || ms === undefined) return '';
    var s = Math.round((ms - (now || Date.now())) / 1000);
    if (s <= 0) return 'now';
    if (s < 60) return s + 's';
    if (s < 3600) return Math.floor(s / 60) + 'm';
    if (s < 86400) return Math.floor(s / 3600) + 'h ' + Math.floor((s % 3600) / 60) + 'm';
    return Math.floor(s / 86400) + 'd';
  }

  function clock(ms) {
    if (ms === null || ms === undefined) return '';
    var d = new Date(ms);
    return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' }) + ' ' + d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit' });
  }

  function bytes(n) {
    if (n === null || n === undefined) return '';
    if (n < 1024) return n + ' B';
    if (n < 1048576) return (n / 1024).toFixed(1) + ' KiB';
    return (n / 1048576).toFixed(1) + ' MiB';
  }

  // tokens writes a token count short: 536000 is 536k, 1000000 is 1M, 19885 is 19.9k.
  function tokens(n) {
    function trim(v) { return String(Math.round(v * 10) / 10); }
    if (n >= 1000000) return trim(n / 1000000) + 'M';
    if (n >= 100000) return Math.round(n / 1000) + 'k';
    if (n >= 1000) return trim(n / 1000) + 'k';
    return String(n);
  }

  // contextInfo describes how full a session's context window is, for the label "ctx 54%", its tooltip and the
  // bar: null while the window is unknown. level is "hot" from 80%, "warn" from 60%, else "ok".
  function contextInfo(s) {
    if (!s || s.context_pct === null || s.context_pct === undefined || !s.context_window_tokens) return null;
    var pct = Math.min(100, Math.max(0, Math.round(s.context_pct)));
    var used = s.context_used_tokens === null || s.context_used_tokens === undefined ? 0 : s.context_used_tokens;
    return {
      pct: pct, level: pct >= 80 ? 'hot' : pct >= 60 ? 'warn' : 'ok',
      label: 'ctx ' + pct + '%', tip: tokens(used) + ' of ' + tokens(s.context_window_tokens) + ' tokens',
    };
  }

  function shortId(id) { return id ? String(id).slice(-6) : ''; }

  // projectHue is the hue that a project's chip is drawn in: a hash (FNV-1a) of its slug, which never changes, so a
  // project keeps its colour on every page and every device. It stays within 35 to 324 degrees, clear of the reds
  // that mean trouble (a full context, a stopped session).
  function projectHue(slug) {
    var text = String(slug || '');
    var hash = 2166136261;
    for (var i = 0; i < text.length; i++) {
      hash ^= text.charCodeAt(i);
      hash = Math.imul(hash, 16777619) >>> 0;
    }
    return 35 + (hash % 290);
  }

  // PROJECT_COLORS are the colours the Settings dialog offers for a project. Each one is at least 3:1 against the
  // panels and the page of both the light and the dark theme, as a dot or a stripe needs (WCAG 2.1, 1.4.11).
  var PROJECT_COLORS = [
    { name: 'Red', color: '#dc2626' }, { name: 'Orange', color: '#ea580c' }, { name: 'Ochre', color: '#a16207' },
    { name: 'Green', color: '#15803d' }, { name: 'Teal', color: '#0d9488' }, { name: 'Sky', color: '#0284c7' },
    { name: 'Blue', color: '#2563eb' }, { name: 'Purple', color: '#9333ea' }, { name: 'Pink', color: '#db2777' },
    { name: 'Slate', color: '#64748b' },
  ];

  // normalizeColor reads a colour as the owner types it, '#rrggbb' in either case with blanks around it, into the
  // form the console stores: lowercase. Blank is '' (no colour), and anything else null.
  function normalizeColor(text) {
    var c = String(text === null || text === undefined ? '' : text).trim().toLowerCase();
    if (c === '') return '';
    return /^#[0-9a-f]{6}$/.test(c) ? c : null;
  }

  // oklch is a '#rrggbb' colour in OKLCH (Björn Ottosson's OKLab, in polar form): lightness from 0 to 1, chroma, and
  // hue in degrees. A project's chip draws its text at the theme's own lightness in the hue of the project's colour.
  function oklch(hex) {
    var lin = [1, 3, 5].map(function (i) {
      var v = parseInt(hex.slice(i, i + 2), 16) / 255;
      return v <= 0.04045 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4);
    });
    var l = Math.cbrt(0.4122214708 * lin[0] + 0.5363325363 * lin[1] + 0.0514459929 * lin[2]);
    var m = Math.cbrt(0.2119034982 * lin[0] + 0.6806995451 * lin[1] + 0.1073969566 * lin[2]);
    var s = Math.cbrt(0.0883024619 * lin[0] + 0.2817188376 * lin[1] + 0.6299787005 * lin[2]);
    var a = 1.9779984951 * l - 2.4285922050 * m + 0.4505937099 * s;
    var b = 0.0259040371 * l + 0.7827717662 * m - 0.8086757660 * s;
    var h = Math.atan2(b, a) * 180 / Math.PI;
    return { l: 0.2104542553 * l + 0.7936177850 * m - 0.0040720468 * s, c: Math.sqrt(a * a + b * b), h: h < 0 ? h + 360 : h };
  }

  // hueHex is '#rrggbb' for a hue at the lightness and chroma of a project's dot in the light theme (0.6 and 0.17,
  // `--proj-dot-l` and the dot's chroma in app.css), clipped to sRGB by lowering the chroma: what Settings' colour
  // picker shows for a project that has no colour of its own, so the picker opens on the dot the pages draw.
  function hueHex(hue) {
    var rad = hue * Math.PI / 180;
    function at(c) {
      var a = c * Math.cos(rad), b = c * Math.sin(rad);
      var l = Math.pow(0.6 + 0.3963377774 * a + 0.2158037573 * b, 3);
      var m = Math.pow(0.6 - 0.1055613458 * a - 0.0638541728 * b, 3);
      var s = Math.pow(0.6 - 0.0894841775 * a - 1.2914855480 * b, 3);
      return [4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s, -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s,
        -0.0041960863 * l - 0.7034186147 * m + 1.7076147010 * s];
    }
    var lo = 0, hi = 0.17, rgb = at(hi);
    function inGamut(v) { return v.every(function (x) { return x >= 0 && x <= 1; }); }
    if (!inGamut(rgb)) {
      for (var i = 0; i < 20; i++) { var mid = (lo + hi) / 2; if (inGamut(at(mid))) lo = mid; else hi = mid; }
      rgb = at(lo);
    }
    return '#' + rgb.map(function (x) {
      var v = Math.min(1, Math.max(0, x));
      v = v <= 0.0031308 ? 12.92 * v : 1.055 * Math.pow(v, 1 / 2.4) - 0.055;
      return ('0' + Math.round(v * 255).toString(16)).slice(-2);
    }).join('');
  }

  function tail(path, parts) {
    if (!path) return '';
    var items = String(path).split('/').filter(Boolean);
    return items.slice(-(parts || 2)).join('/');
  }

  function query(params) {
    var out = [];
    Object.keys(params || {}).forEach(function (key) {
      var v = params[key];
      if (v === '' || v === null || v === undefined) return;
      (Array.isArray(v) ? v : [v]).forEach(function (one) { out.push(encodeURIComponent(key) + '=' + encodeURIComponent(one)); });
    });
    return out.length ? '?' + out.join('&') : '';
  }

  // --- ULID (a launch's idempotency key) ---

  function ulid(nowMs, random) {
    var t = nowMs === undefined ? Date.now() : nowMs;
    var time = '';
    for (var i = 0; i < 10; i++) { time = CROCKFORD[t % 32] + time; t = Math.floor(t / 32); }
    var bytesOut = new Uint8Array(16);
    if (random) random(bytesOut); else root.crypto.getRandomValues(bytesOut);
    var rand = '';
    for (var j = 0; j < 16; j++) rand += CROCKFORD[bytesOut[j] % 32];
    return time + rand;
  }

  // --- sessions ---

  var STATE_ORDER = { waiting_for_input: 0, working: 1, starting: 2, pending: 3, idle: 4, ended: 5 };

  // sortSessions puts what needs a person first, then what runs, then what is quiet; the newest activity first within.
  function sortSessions(list) {
    return list.slice().sort(function (a, b) {
      var ra = STATE_ORDER[a.state] === undefined ? 9 : STATE_ORDER[a.state];
      var rb = STATE_ORDER[b.state] === undefined ? 9 : STATE_ORDER[b.state];
      if (ra !== rb) return ra - rb;
      var ta = a.last_activity_at || a.state_at || 0;
      var tb = b.last_activity_at || b.state_at || 0;
      return tb - ta;
    });
  }

  // The orders the session list can take besides the default. Each has the direction it opens in and a key that reads
  // one session: a number or string, or null when the session has no value, and a session with none is always last.
  // A tie keeps the default order, because the sort is stable and runs over the default order.
  var nameCollator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
  function processStart(s) {
    var at = s.process_started_at || s.started_at;
    return at ? at : null;
  }
  var SORT_ORDERS = {
    default: { label: 'Default' },
    context: {
      label: 'Context use', dir: 'desc',
      key: function (s) { return contextInfo(s) ? s.context_pct : null; },
      compare: function (a, b) { return a - b; },
    },
    project: {
      label: 'Project', dir: 'asc',
      key: function (s, projectName) { var n = s.project_id ? projectName(s) : ''; return n ? n : null; },
      compare: function (a, b) { return nameCollator.compare(a, b); },
    },
    name: {
      label: 'Name', dir: 'asc',
      key: function (s) { return sessionName(s); },
      compare: function (a, b) { return nameCollator.compare(a, b); },
    },
    running: {
      label: 'Running time', dir: 'desc',
      // Longer running is a larger value, so the key is minus the start; an ended session has no running time.
      key: function (s) { var at = processStart(s); return s.state === 'ended' || s.ended_at || at === null ? null : -at; },
      compare: function (a, b) { return a - b; },
    },
  };
  var SORT_KEYS = Object.keys(SORT_ORDERS);

  // sortChoice reads a stored sort choice, {order, dirs: {order: 'asc'|'desc'}}, into a valid one: an unknown order
  // is the default, and a missing or wrong direction is the order's own.
  function sortChoice(raw) {
    var order = raw && SORT_KEYS.indexOf(raw.order) >= 0 ? raw.order : 'default';
    var dirs = {};
    SORT_KEYS.forEach(function (k) {
      var d = raw && raw.dirs && raw.dirs[k];
      if (SORT_ORDERS[k].dir) dirs[k] = d === 'asc' || d === 'desc' ? d : SORT_ORDERS[k].dir;
    });
    return { order: order, dirs: dirs };
  }

  // orderSessions sorts a list by one of SORT_ORDERS in a direction ('asc' or 'desc' of the order's value), over the
  // default order. projectName(session) gives the name a project shows under.
  function orderSessions(list, order, dir, projectName) {
    var base = sortSessions(list);
    var spec = SORT_ORDERS[order];
    if (!spec || !spec.key) return base;
    var sign = dir === 'asc' ? 1 : dir === 'desc' ? -1 : (spec.dir === 'asc' ? 1 : -1);
    var rows = base.map(function (s) { return { s: s, k: spec.key(s, projectName || function () { return ''; }) }; });
    rows.sort(function (a, b) {
      if (a.k === null || b.k === null) return a.k === b.k ? 0 : a.k === null ? 1 : -1;
      return sign * spec.compare(a.k, b.k);
    });
    return rows.map(function (r) { return r.s; });
  }

  // nestSessions places children immediately below a visible parent, preserving sibling order.
  function nestSessions(list) {
    var byID = new Map(list.map(function (s) { return [s.lane_id, s]; }));
    var children = new Map(), seen = new Set(), out = [];
    list.forEach(function (s) {
      if (!s.parent_lane_id || !byID.has(s.parent_lane_id)) return;
      if (!children.has(s.parent_lane_id)) children.set(s.parent_lane_id, []);
      children.get(s.parent_lane_id).push(s);
    });
    function visit(s) {
      if (seen.has(s.lane_id)) return;
      seen.add(s.lane_id); out.push(s);
      (children.get(s.lane_id) || []).forEach(visit);
    }
    list.filter(function (s) { return !s.parent_lane_id || !byID.has(s.parent_lane_id); }).forEach(visit);
    list.forEach(visit);
    return out;
  }

  // runningFor is how long a live session's process has run, as "3h", or '' when its start is unknown.
  function runningFor(s, now) {
    var at = processStart(s);
    return at === null ? '' : ago(at, now);
  }

  function sessionName(s) {
    return s.title || (s.provider + ' session ' + shortId(s.lane_id));
  }

  // --- session handles (terminal.md, "Session handles") ---

  // sessionRef is what the UI writes where it names a session in a link: its handle, or its lane ID for a session that
  // has none (an older console). The console takes either, so a link with a lane ID still opens the session.
  function sessionRef(s) {
    return (s && (s.handle || s.lane_id)) || '';
  }

  // sessionHref is the hash route of a session's page, sessionPaneHref its pane view and sessionTerminalHref the
  // terminal page, each written with the session's handle.
  function sessionHref(s) { return '#/sessions/' + encodeURIComponent(sessionRef(s)); }
  function sessionPaneHref(s) { return sessionHref(s) + '/pane'; }
  function sessionTerminalHref(s) { return '/terminal?lane=' + encodeURIComponent(sessionRef(s)); }

  // sessionMatches says whether a session answers the table's search: q (already lowercased and trimmed) is part of
  // its title, branch, directory, issue, machine, handle or one of the extra texts (its project's name).
  function sessionMatches(s, q, extra) {
    if (!q) return true;
    return [s.title, s.branch, s.cwd, s.issue_ref, s.machine_name, s.handle].concat(extra || []).some(function (v) {
      return v && String(v).toLowerCase().indexOf(q) >= 0;
    });
  }

  // renameBody is the body of a rename request: the name and the handle of the dialog's two fields, each only when it
  // differs from what the session has now (the console takes either or both). It answers {} when nothing changed.
  function renameBody(s, form) {
    var body = {};
    var name = String(form.name === undefined || form.name === null ? '' : form.name).trim();
    var handle = String(form.handle === undefined || form.handle === null ? '' : form.handle).trim();
    if (form.name !== undefined && name !== String(s.title || '').trim()) body.name = name;
    if (form.handle !== undefined && handle !== String(s.handle || '')) body.handle = handle;
    return body;
  }

  // renameErrorField names the field of the Rename dialog that a refusal belongs to, so the dialog shows the console's
  // message under it: 'handle' for handle_taken and for any refusal of a request that changed the handle alone or
  // whose message names the handle; null for the rest, which the dialog shows at its foot.
  function renameErrorField(err, body) {
    if (!err || !body || body.handle === undefined) return null;
    if (err.code === 'handle_taken') return 'handle';
    if (body.name === undefined) return err.status === 400 || err.status === 409 ? 'handle' : null;
    return /handle/i.test(String(err.message || '')) ? 'handle' : null;
  }

  // renameNotice says what a rename changed, from the console's answer {lane_id, name, handle} and the body sent.
  function renameNotice(res, body) {
    var parts = [];
    if (body.name !== undefined) parts.push('Renamed ' + (res && res.name ? res.name : body.name));
    if (body.handle !== undefined) parts.push('Handle is now ' + (res && res.handle ? res.handle : body.handle));
    return parts.join('. ') + '.';
  }

  // sessionFlags lists what the table shows beside a state.
  function sessionFlags(s) {
    var flags = [];
    if (s.unreachable) flags.push('unreachable');
    if (s.stalled) flags.push('stalled');
    if (s.kind === 'observed') flags.push('observed');
    if (s.resumed_from_lane_id) flags.push('resumed');
    return flags;
  }

  // --- the terminal screen's colours ---

  // ansiSegments reads the SGR sequences of a captured screen (capture-pane -e) into runs of text with the classes
  // that style them. Other escape sequences are dropped. The 256-colour and true-colour forms keep no colour.
  function ansiSegments(text) {
    var out = [];
    var cls = { bold: false, dim: false, ul: false, rev: false, fg: null, bg: null };
    var pattern = /\x1b\[([0-9;:]*)([A-Za-z])|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[()][A-Za-z0-9]|\x1b[=>]/g;
    var last = 0;
    var m;
    function push(str) {
      if (!str) return;
      var names = [];
      if (cls.bold) names.push('a-bold');
      if (cls.dim) names.push('a-dim');
      if (cls.ul) names.push('a-ul');
      if (cls.rev) names.push('a-rev');
      if (cls.fg !== null) names.push('a-fg' + cls.fg);
      if (cls.bg !== null) names.push('a-bg' + cls.bg);
      var joined = names.join(' ');
      var prev = out[out.length - 1];
      if (prev && prev.cls === joined) prev.text += str; else out.push({ text: str, cls: joined });
    }
    while ((m = pattern.exec(text)) !== null) {
      push(text.slice(last, m.index));
      last = pattern.lastIndex;
      if (m[2] !== 'm') continue;
      var codes = m[1] === '' ? [0] : m[1].split(/[;:]/).map(function (c) { return parseInt(c, 10) || 0; });
      for (var i = 0; i < codes.length; i++) {
        var c = codes[i];
        if (c === 0) cls = { bold: false, dim: false, ul: false, rev: false, fg: null, bg: null };
        else if (c === 1) cls.bold = true;
        else if (c === 2) cls.dim = true;
        else if (c === 4) cls.ul = true;
        else if (c === 7) cls.rev = true;
        else if (c === 22) { cls.bold = false; cls.dim = false; }
        else if (c === 24) cls.ul = false;
        else if (c === 27) cls.rev = false;
        else if (c >= 30 && c <= 37) cls.fg = c - 30;
        else if (c >= 90 && c <= 97) cls.fg = c - 90 + 8;
        else if (c === 39) cls.fg = null;
        else if (c >= 40 && c <= 47) cls.bg = c - 40;
        else if (c >= 100 && c <= 107) cls.bg = c - 100 + 8;
        else if (c === 49) cls.bg = null;
        else if (c === 38 || c === 48) {
          var mode = codes[i + 1];
          var color = null;
          if (mode === 5) { color = codes[i + 2]; i += 2; } else if (mode === 2) { i += 4; } else { i = codes.length; }
          if (color !== null && color < 16) { if (c === 38) cls.fg = color; else cls.bg = color; }
        }
      }
    }
    push(text.slice(last));
    return out;
  }

  // reportText is a machine's heartbeat report as the pretty-printed JSON the page shows and copies, or '' when
  // there is none.
  function reportText(report) {
    if (!report || typeof report !== 'object' || !Object.keys(report).length) return '';
    return JSON.stringify(report, null, 2);
  }

  // setText gives a node new text only when it differs, so a refresh that changed nothing leaves the node as it was
  // (replacing a text node resets the reader's scroll position in it). It answers whether it wrote.
  function setText(node, text) {
    if (node.textContent === text) return false;
    node.textContent = text;
    return true;
  }

  // copyTo writes text with the async clipboard API and answers whether it worked, never rejecting.
  function copyTo(clipboard, text) {
    if (!clipboard || typeof clipboard.writeText !== 'function') return Promise.resolve(false);
    return Promise.resolve().then(function () { return clipboard.writeText(text); }).then(function () { return true; }, function () { return false; });
  }

  // --- versions (console-api.md, "Web UI: versions") ---

  var RELEASES = 'https://github.com/bkuberek/codeatc/releases/tag/';

  // parseVersion reads "1.2.3", "v1.2.3" or "1.2.3-rc.1" into numbers and a pre-release flag, or null for anything else.
  function parseVersion(v) {
    var m = /^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$/.exec(String(v || '').trim());
    return m ? { n: [Number(m[1]), Number(m[2]), Number(m[3])], pre: m[4] || '' } : null;
  }

  // isReleaseVersion is true for a tagged release; "dev", an empty string and 0.0.0-SNAPSHOT builds are not.
  function isReleaseVersion(v) {
    var p = parseVersion(v);
    return !!p && !/snapshot/i.test(p.pre) && (p.n[0] + p.n[1] + p.n[2] > 0);
  }

  // releaseURL is the GitHub release page of a version's tag, or '' for a build that has no release.
  function releaseURL(v) {
    return isReleaseVersion(v) ? RELEASES + 'v' + String(v).trim().replace(/^v/, '') : '';
  }

  // compareVersions is -1, 0 or 1, or null when either side is not a release version. A pre-release sorts before its release.
  function compareVersions(a, b) {
    if (!isReleaseVersion(a) || !isReleaseVersion(b)) return null;
    var x = parseVersion(a), y = parseVersion(b);
    for (var i = 0; i < 3; i++) if (x.n[i] !== y.n[i]) return x.n[i] < y.n[i] ? -1 : 1;
    if (x.pre === y.pre) return 0;
    if (!x.pre) return 1;
    if (!y.pre) return -1;
    return x.pre < y.pre ? -1 : 1;
  }

  // atcdFlag compares a machine's atcd with the console: {text, kind} for the badge, or null when they match or either
  // is not a release. An atcd behind the console has an update available; one ahead of it is newer.
  function atcdFlag(consoleVersion, atcdVersion) {
    var c = compareVersions(atcdVersion, consoleVersion);
    if (c === null || c === 0) return null;
    return c < 0 ? { text: 'update available', kind: 'warn', title: 'atcd is older than the console (' + consoleVersion + ')' }
      : { text: 'newer than console', kind: 'muted', title: 'atcd is newer than the console (' + consoleVersion + ')' };
  }

  // buildLine is the commit and build date of a build, or '' when it has neither.
  function buildLine(commit, built) {
    var c = commit && commit !== 'none' ? String(commit).slice(0, 7) : '';
    var d = built && built !== 'unknown' ? String(built) : '';
    return [c && 'commit ' + c, d && 'built ' + d].filter(Boolean).join(', ');
  }

  var U = {
    parseVersion: parseVersion, isReleaseVersion: isReleaseVersion, releaseURL: releaseURL, compareVersions: compareVersions, atcdFlag: atcdFlag, buildLine: buildLine,
    h: h, clear: clear, reportText: reportText, setText: setText, copyTo: copyTo, ago: ago, until: until, clock: clock, bytes: bytes, tokens: tokens, contextInfo: contextInfo,
    shortId: shortId, projectHue: projectHue, PROJECT_COLORS: PROJECT_COLORS, normalizeColor: normalizeColor, oklch: oklch, hueHex: hueHex, tail: tail, query: query,
    ulid: ulid, sortSessions: sortSessions, SORT_ORDERS: SORT_ORDERS, sortChoice: sortChoice, orderSessions: orderSessions, nestSessions: nestSessions, runningFor: runningFor, sessionName: sessionName, sessionFlags: sessionFlags,
    sessionRef: sessionRef, sessionHref: sessionHref, sessionPaneHref: sessionPaneHref, sessionTerminalHref: sessionTerminalHref, sessionMatches: sessionMatches,
    renameBody: renameBody, renameErrorField: renameErrorField, renameNotice: renameNotice, ansiSegments: ansiSegments,
  };
  if (typeof module !== 'undefined' && module.exports) module.exports = U; else root.LabUtil = U;
})(typeof window !== 'undefined' ? window : globalThis);
