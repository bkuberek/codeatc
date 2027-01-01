// The Machines list (console-api.md, "The Machines list"): one row per machine with a single status, resource meters,
// workers against the cap, provider chips, the system, atcd and when it was heard, under a one-line fleet summary. The
// first half is the logic that node tests: the status of a machine, its notes, its meters, its workers, the label of
// an account, its provider chips, its system, its heard time and the fleet's summary. The second half draws the list.
// Text from the data goes into the page as text, never as markup.
(function (root) {
  'use strict';

  var U = root.LabUtil || (typeof require === 'function' ? require('./util.js') : {});
  var HL = (root.LabHealth && root.LabHealth.logic) || (typeof require === 'function' ? require('./health.js') : {});
  // A machine heard from longer ago than this is stale: twice the heartbeat's 30 seconds of grace.
  var STALE_MS = 60000;
  var PROVIDERS = { claude: 'Claude Code', codex: 'Codex' };
  var OS_NAMES = { linux: 'Linux', darwin: 'macOS', windows: 'Windows', freebsd: 'FreeBSD' };
  var LABEL_MAX = 18;

  function present(v) { return v !== null && v !== undefined; }
  function healthOf(m) { return (m && m.health) || { state: 'unknown', reasons: [], readings: {} }; }
  function plural(n, one, many) { return n + ' ' + (n === 1 ? one : (many || one + 's')); }

  // statusOf is a machine's one status, from its reachability and its health: {key, text, kind}. The key is healthy,
  // warning, critical, unknown, unreachable or revoked; the kind is a badge kind.
  function statusOf(m) {
    if (m.status === 'revoked') return { key: 'revoked', text: 'revoked', kind: 'dim' };
    if (m.status === 'unreachable') return { key: 'unreachable', text: 'unreachable', kind: 'bad' };
    switch (healthOf(m).state) {
      case 'ok': return { key: 'healthy', text: 'healthy', kind: 'ok' };
      case 'warning': return { key: 'warning', text: 'warning', kind: 'warn' };
      case 'critical': return { key: 'critical', text: 'critical', kind: 'bad' };
      default: return { key: 'unknown', text: 'unknown', kind: 'muted' };
    }
  }

  // notesOf are what the status's popover lists: the health's reasons, each {state, text}, and the warnings of the last
  // report; count is how many there are.
  function notesOf(m) {
    var reasons = (healthOf(m).reasons || []).map(function (r) { return { state: r.state, text: r.text }; });
    var warnings = (m.warnings || []).slice();
    return { reasons: reasons, warnings: warnings, count: reasons.length + warnings.length };
  }

  function pctText(v) { return present(v) ? Math.round(v) + '%' : '—'; }
  function clampPct(v) { return present(v) ? Math.max(0, Math.min(100, v)) : null; }

  // The levels of a machine's load per thread (console-api.md, "The Machines list"), on the larger of the 1- and the
  // 5-minute load: below 0.7 ok, below 1 busy, up to 1.5 full, above it overloaded. mark is the colour: muted for ok,
  // the text's for busy, Beacon for full and Ground stop for overloaded.
  var LOAD_LEVELS = [
    { max: 0.7, level: 'ok', mark: 'ok' },
    { max: 1, level: 'busy', mark: 'busy' },
    { max: 1.5, level: 'full', mark: 'warning', inclusive: true },
    { max: Infinity, level: 'overloaded', mark: 'critical' },
  ];

  function loadLevel(ratio) {
    for (var i = 0; i < LOAD_LEVELS.length; i++) {
      var l = LOAD_LEVELS[i];
      if (ratio < l.max || (l.inclusive && ratio === l.max)) return l;
    }
    return LOAD_LEVELS[LOAD_LEVELS.length - 1];
  }

  function fixed1(v) { return (Math.round(v * 10) / 10).toFixed(1); }
  function fixed2(v) { return (Math.round(v * 100) / 100).toFixed(2); }
  function trio(a, b, c, f) { return [a, b, c].map(function (v) { return present(v) ? f(v) : '—'; }).join(' · '); }

  // loadReading is the load's one plain sentence, from its level and, on Linux, how long work waited for the CPU or the
  // disk over the last minute (PSI).
  function loadReading(level, ratio, cpuWait, ioWait) {
    if (present(ioWait) && ioWait >= 10 && (!present(cpuWait) || ioWait > cpuWait)) {
      return 'Disk-bound: work waits on the disk ' + Math.round(ioWait) + '% of the time; the load counts that waiting, so the CPU may have room.';
    }
    var waits = present(cpuWait) && cpuWait >= 1 ? 'work waits for the CPU ' + Math.round(cpuWait) + '% of the time' : '';
    switch (level) {
      case 'overloaded':
        return 'CPU-bound: ' + (waits || 'about ' + fixed1(ratio) + ' tasks want each thread') + '; fewer workers would run faster.';
      case 'full':
        return 'Every thread is busy' + (waits ? '; ' + waits : '') + '. More work will wait.';
      case 'busy':
        return 'Busy, with some room left.';
    }
    return 'Plenty of room.';
  }

  // loadOf is a machine's CPU load from its last report: {ratio, level, mark, text, label, details}, or null without a
  // report that has cores. ratio is the larger of the 1- and 5-minute load per thread (per core on macOS); text is what
  // shows under CPU ("1.6× overloaded"); label is its accessible name; details are the lines of its tooltip.
  function loadOf(m) {
    var r = m && m.report && m.report.machine;
    if (!r || !(r.cores > 0) || !present(r.load_1)) return null;
    var cores = r.cores, mac = m.os === 'darwin';
    var unit = mac ? (cores === 1 ? 'core' : 'cores') : (cores === 1 ? 'thread' : 'threads');
    var per = mac ? 'per core' : 'per thread';
    var load = Math.max(r.load_1 || 0, r.load_5 || 0);
    var ratio = load / cores, l = loadLevel(ratio);
    var counts = cores + ' ' + unit;
    if (mac && present(r.performance_cores)) {
      counts += ' (' + r.performance_cores + ' performance, ' + (r.efficiency_cores || 0) + ' efficiency)';
    }
    var details = [
      'CPU load: ' + l.level + ', ' + fixed1(ratio) + '× (' + fixed1(load) + ' / ' + counts + ')',
      loadReading(l.level, ratio, r.cpu_pressure_some_avg60, r.io_pressure_some_avg60),
      'The level reads the larger of the 1 and 5 min load; the status word reads the 5 min load',
      'Load ' + trio(r.load_1, r.load_5, r.load_15, fixed2) + ' (1, 5, 15 min)',
      'Load ' + per + ' ' + trio(r.load_1 / cores, r.load_5 / cores, r.load_15 / cores, fixed2),
      counts + (r.cpu_model ? ' · ' + r.cpu_model : ''),
    ];
    if (present(r.cpu_pressure_some_avg10)) {
      details.push('CPU pressure ' + trio(r.cpu_pressure_some_avg10, r.cpu_pressure_some_avg60, r.cpu_pressure_some_avg300, pctText) + ' (10 s, 1 min, 5 min)');
    }
    if (present(r.io_pressure_some_avg10)) {
      details.push('IO pressure ' + trio(r.io_pressure_some_avg10, r.io_pressure_some_avg60, r.io_pressure_some_avg300, pctText) + ' (10 s, 1 min, 5 min)');
    }
    if (r.top_processes && r.top_processes.length) {
      details.push('Busiest: ' + r.top_processes.map(function (p) { return p.name + ' ' + Math.round(p.cpu_pct) + '%'; }).join(' · '));
    }
    if (present(r.cpu_throttled)) details.push(r.cpu_throttled ? 'Thermal throttling since the last reading' : 'No thermal throttling');
    return {
      ratio: ratio, level: l.level, mark: l.mark, text: fixed1(ratio) + '× ' + l.level,
      label: 'CPU load ' + fixed1(ratio) + ' ' + per + ', ' + l.level, details: details,
    };
  }

  // WARNINGS says in a sentence what each machine warning of a report means (metrics.md, session-discovery.md).
  var WARNINGS = {
    otlp_unavailable: 'Telemetry does not reach atcd: its receiver could not listen.',
    telemetry_content_enabled: 'A provider is set to send prompt or response text in its telemetry.',
    watch_degraded: 'File watching failed, so session discovery polls and notices changes later.',
    untested_version: 'A provider CLI is a version CodeATC was not tested with.',
    env_refused: 'atcd refuses its env file (others can read it), so sign-in checks are unknown.',
  };
  function warningText(code) { return WARNINGS[code] || ''; }

  // sentences joins lines into one text for a screen reader, each ending in a full stop.
  function sentences(lines) { return lines.map(function (l) { return /[.!?]$/.test(l) ? l : l + '.'; }).join(' '); }

  function gib(n) { var v = n / 1073741824; return (v === Math.round(v) ? String(v) : v.toFixed(1)) + ' GiB'; }

  // fairShare is each machine's fair share of the pool's workers, in proportion to its cap, as the console's placement
  // counts it (coordinators.md, "Automatic placement"): the pool is the reachable machines that take workers. It answers
  // a map of machine ID to {share, over}; over is at least one worker above the share.
  function fairShare(machines) {
    var inPool = function (m) { return m.status === 'reachable' && m.allow_workers; };
    var sessions = 0, caps = 0, out = {};
    machines.forEach(function (m) { if (inPool(m)) { sessions += m.live_workers || 0; caps += m.effective_worker_cap || 0; } });
    machines.forEach(function (m) {
      if (!inPool(m) || !caps) return;
      var share = sessions * (m.effective_worker_cap || 0) / caps;
      out[m.id] = { share: share, over: (m.live_workers || 0) - share >= 1 };
    });
    return out;
  }

  // placementOf are the sentences of the Status popover's Placement section: why new workers would not go to the
  // machine now. They never change its status. shares is fairShare's answer; floor the memory_floor_bytes setting or
  // null.
  function placementOf(m, shares, floor) {
    if (m.status !== 'reachable') return [];
    var out = [], live = m.live_workers || 0, cap = m.effective_worker_cap || 0;
    var r = (m.report && m.report.machine) || null;
    var reasons = (m.report && m.report.capacity && m.report.capacity.reasons) || [];
    if (!m.allow_workers) out.push('Not taking workers: the owner has not marked it for workers.');
    else if (cap > 0 && live >= cap) out.push('At its worker cap: ' + live + ' of ' + cap + ' workers; no new workers.');
    var s = shares && shares[m.id];
    if (s && s.over) out.push('Over its fair share of workers: ' + live + ' running, fair share ' + fixed1(s.share) + '; new workers go to other machines first.');
    var belowFloor = r && present(floor) && floor > 0 && r.memory_available_bytes < floor;
    if (belowFloor) out.push('Below the memory floor: ' + gib(r.memory_available_bytes) + ' available, floor ' + gib(floor) + '; no new workers.');
    reasons.forEach(function (reason) {
      if (reason === 'memory_low' && !belowFloor) out.push('Less than 4 GiB of memory available: atcd takes no workers.');
      if (reason === 'memory_pressure') out.push('Memory pressure ' + ((r && r.memory_pressure) || 'high') + ': atcd takes no workers.');
      if (reason === 'disk_low') out.push('Less than 10 GiB free on the home disk: atcd takes no workers.');
      if (reason === 'tmux_missing') out.push('tmux is not installed: no session can start.');
    });
    return out;
  }

  // meters are the CPU, memory and disk meters of a machine, from health.readings: {key, label, pct, text, mark,
  // title}, pct null when the reading is. Disk is the fullest volume's use. load is loadOf's, under CPU.
  function meters(m) {
    var health = healthOf(m), r = health.readings || {};
    var reasons = health.reasons || [];
    var cpu = r.cpu_used_pct, mem = r.memory_used_pct, free = r.disk_free_pct_min;
    var disk = present(free) ? Math.round(10 * (100 - free)) / 10 : null;
    var load = loadOf(m), loadText = load ? load.label : '';
    return {
      muted: health.state === 'unknown',
      load: load,
      list: [
        { key: 'cpu', label: 'CPU', pct: clampPct(cpu), text: pctText(cpu), mark: HL.markOf(reasons, 'cpu'),
          title: present(cpu) ? 'CPU ' + Math.round(cpu) + '% used' + (loadText ? ' · ' + loadText : '') : (loadText || 'CPU not reported') },
        { key: 'memory', label: 'Memory', pct: clampPct(mem), text: pctText(mem), mark: HL.markOf(reasons, 'memory'),
          title: present(mem) ? 'Memory ' + Math.round(mem) + '% used' : 'Memory not reported' },
        { key: 'disk', label: 'Disk', pct: clampPct(disk), text: pctText(disk), mark: HL.markOf(reasons, 'disk'),
          title: present(free) ? 'Disk ' + Math.round(disk) + '% used, ' + Math.round(free) + '% free on the fullest volume' : 'Disk not reported' },
      ],
    };
  }

  // workersOf is a machine's live workers against its cap, {text, pct, full, sessions, takes}: "2 / 6", the share of
  // the cap in use, whether it is full, "5 sessions" (every live session) and whether it takes workers.
  function workersOf(m) {
    var live = m.live_workers || 0, cap = m.effective_worker_cap || 0;
    var pct = cap > 0 ? Math.min(100, 100 * live / cap) : (live > 0 ? 100 : 0);
    return { text: live + ' / ' + cap, pct: pct, full: live >= cap && cap > 0 || (cap === 0 && live > 0), sessions: plural(m.live_sessions || 0, 'session'), takes: !!m.allow_workers };
  }

  // accountLabel is an account's short label for a chip: an email's domain, a name cut to 18 characters, or
  // "Unattributed".
  function accountLabel(name) {
    var s = String(name || '').trim();
    if (!s) return 'Unattributed';
    var at = s.lastIndexOf('@');
    if (at > 0 && at < s.length - 1 && s.indexOf(' ') < 0) return s.slice(at + 1);
    return s.length > LABEL_MAX ? s.slice(0, LABEL_MAX - 1) + '…' : s;
  }

  // weeklyOf is the weekly window's use of a provider's subscription, from GET /v1/usage/windows, or null.
  function weeklyOf(windows, provider, subscriptionID) {
    if (!subscriptionID) return null;
    var w = (windows || []).filter(function (x) {
      return x.provider === provider && x.subscription_id === subscriptionID && x.window_name === 'weekly' && present(x.used_pct);
    })[0];
    return w ? { pct: clampPct(w.used_pct), atLeast: !!w.at_least } : null;
  }

  // meterKind is the colour of a weekly use: ok, warn from 80% and bad from 95%, as the Subscriptions panel's bars.
  function useKind(pct) { return pct >= 95 ? 'bad' : pct >= 80 ? 'warn' : 'ok'; }

  // cliVersionOf is the version of a provider's CLI as the machine's last report gives it, '' when unknown.
  function cliVersionOf(m, provider) {
    var p = (m.providers || []).filter(function (x) { return x.provider === provider; })[0];
    return (p && p.present && p.version) || '';
  }

  // windowLabel names a usage window for a chip's details: "Weekly limit", "5-hour session", else its name in words.
  function windowLabel(name) {
    if (name === 'weekly') return 'Weekly limit';
    if (name === 'five_hour') return '5-hour session';
    var s = String(name || '').replace(/_/g, ' ');
    return s.charAt(0).toUpperCase() + s.slice(1);
  }

  // resetClock is when a window resets, as a short date and time: "Sat, Jan 3 14:00".
  function resetClock(ms) {
    var d = new Date(ms);
    return d.toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric' }) + ' ' +
      d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
  }

  // windowLine is one window of a chip's details: its name, its use and when it resets.
  function windowLine(w) {
    var use = present(w.used_pct) ? (w.at_least ? 'at least ' : '') + Math.round(w.used_pct) + '%' : 'unknown';
    return windowLabel(w.window_name) + ' ' + use + (w.resets_at ? ' · resets ' + resetClock(w.resets_at) : '');
  }

  // chipDetails are the lines of a chip's tooltip, for its subscription s on machine m: the provider, the account, the
  // CLI's version, the weekly limit with its reset, the subscription's other windows, and when its windows were last
  // read. now is the time the "ago" is counted from.
  function chipDetails(m, s, windows, now) {
    var own = (windows || []).filter(function (x) { return s.subscription_id && x.provider === s.provider && x.subscription_id === s.subscription_id; });
    var weekly = own.filter(function (x) { return x.window_name === 'weekly'; })[0];
    var others = own.filter(function (x) { return x.window_name !== 'weekly'; }).sort(function (a, b) { return a.window_name < b.window_name ? -1 : 1; });
    var version = cliVersionOf(m, s.provider);
    var lines = [PROVIDERS[s.provider] || s.provider, 'Account: ' + (s.name || 'Unattributed') + (s.manual ? ' (manual)' : ''),
      version ? 'CLI ' + version : 'CLI version unknown', weekly ? windowLine(weekly) : 'Weekly limit unknown'];
    others.forEach(function (w) { lines.push(windowLine(w)); });
    var read = own.reduce(function (t, w) { return Math.max(t, w.observed_at || 0); }, 0);
    if (read) {
      var ago = U.ago(read, now);
      lines.push('Read ' + (ago === 'now' ? 'just now' : ago + ' ago'));
    }
    return lines;
  }

  // providerChips are a machine's subscriptions as chips: {provider, label, use, full, weekly, kind, version, details}.
  // use is the weekly limit's share ("61%", '' when unknown), shown in the chip after the label; full is the chip's
  // accessible name; version is the provider CLI's, '' when unknown, shown under the chip; details are the lines of its
  // tooltip (chipDetails).
  function providerChips(m, windows, now) {
    return (m.subscriptions || []).map(function (s) {
      var weekly = weeklyOf(windows, s.provider, s.subscription_id);
      var version = cliVersionOf(m, s.provider);
      var full = (PROVIDERS[s.provider] || s.provider) + ': ' + (s.name || 'Unattributed') + (s.manual ? ' (manual)' : '');
      if (weekly) full += ' · weekly ' + (weekly.atLeast ? 'at least ' : '') + Math.round(weekly.pct) + '%';
      return { provider: s.provider, label: accountLabel(s.name), use: weekly ? Math.round(weekly.pct) + '%' : '', full: full, weekly: weekly,
        kind: weekly ? useKind(weekly.pct) : '', version: version, details: chipDetails(m, s, windows, now) };
    });
  }

  // systemOf is a machine's OS and architecture: {os, name, arch, text}.
  function systemOf(m) {
    var os = m.os || '', arch = m.arch || '';
    var name = OS_NAMES[os] || os;
    return { os: os, name: name, arch: arch, text: [name, arch].filter(Boolean).join(' · '), raw: [os, arch].filter(Boolean).join('/') };
  }

  // heardOf is when the machine was last heard: {text, stale}. It is stale while unreachable or older than a minute.
  function heardOf(m, now) {
    if (!present(m.last_beat_at)) return { text: 'never', stale: m.status !== 'revoked', title: 'Never heard from' };
    var age = now - m.last_beat_at;
    var text = U.ago(m.last_beat_at, now);
    return { text: text === 'now' ? 'now' : text + ' ago', stale: m.status === 'unreachable' || age > STALE_MS, title: 'Last heartbeat ' + U.clock(m.last_beat_at) };
  }

  // atcdOf is a machine's atcd against the console's version: {version, flag}; flag is LabUtil.atcdFlag's.
  function atcdOf(m, consoleVersion) {
    return { version: m.labd_version || '', flag: U.atcdFlag(consoleVersion, m.labd_version) };
  }

  // summary is the fleet's line: the machines, the sessions, the workers against the caps of the machines that take
  // them, and how many machines are not healthy: critical, at a warning, unknown (reachable with no report or a stale one),
  // unreachable or revoked. It says "all healthy" only when every machine is. parts are {text, kind} in order.
  function summary(machines) {
    var n = machines.length, sessions = 0, workers = 0, cap = 0, count = { critical: 0, warning: 0, unknown: 0, unreachable: 0, revoked: 0 }, healthy = 0;
    machines.forEach(function (m) {
      sessions += m.live_sessions || 0;
      workers += m.live_workers || 0;
      if (m.allow_workers && m.status === 'reachable') cap += m.effective_worker_cap || 0;
      var s = statusOf(m).key;
      if (s === 'healthy') healthy++; else if (count[s] !== undefined) count[s]++;
    });
    var parts = [{ text: plural(n, 'machine'), kind: '' }, { text: plural(sessions, 'session'), kind: '' },
      { text: workers + ' / ' + cap + ' workers', kind: '' }];
    if (count.critical) parts.push({ text: count.critical + ' critical', kind: 'bad' });
    if (count.warning) parts.push({ text: plural(count.warning, 'warning'), kind: 'warn' });
    if (count.unknown) parts.push({ text: count.unknown + ' unknown', kind: 'muted' });
    if (count.unreachable) parts.push({ text: count.unreachable + ' unreachable', kind: 'bad' });
    if (count.revoked) parts.push({ text: count.revoked + ' revoked', kind: 'dim' });
    if (n && healthy === n) parts.push({ text: 'all healthy', kind: 'ok' });
    return parts;
  }

  var X = {
    STALE_MS: STALE_MS, statusOf: statusOf, notesOf: notesOf, meters: meters, workersOf: workersOf, accountLabel: accountLabel,
    weeklyOf: weeklyOf, providerChips: providerChips, loadOf: loadOf, loadReading: loadReading, fairShare: fairShare, placementOf: placementOf, warningText: warningText, sentences: sentences, chipDetails: chipDetails, windowLabel: windowLabel, systemOf: systemOf, heardOf: heardOf, atcdOf: atcdOf, summary: summary,
  };
  if (typeof module !== 'undefined' && module.exports) { module.exports = X; return; }

  // ----- DOM -----

  var UI = root.LabUI;
  var h = U.h;
  var SVG = 'http://www.w3.org/2000/svg';
  // The OS glyphs, drawn to the line icons' rules (a 24 px grid, the current colour's stroke).
  // The OS glyphs: filled silhouettes on the line icons' 24 px grid, in the current colour; a hole is even-odd.
  var GLYPHS = {
    linux: 'M12 2.5c-2.3 0-3.8 1.9-3.8 4.3 0 1.2.2 2-.6 3.2C6.4 11.8 5 13.9 5 16.6c0 1.2.4 2.2 1.1 2.9L5 21.5h4.2l.6-1c.7.2 1.4.3 2.2.3s1.5-.1 2.2-.3l.6 1H19l-1.1-2c.7-.7 1.1-1.7 1.1-2.9 0-2.7-1.4-4.8-2.6-6.6-.8-1.2-.6-2-.6-3.2 0-2.4-1.5-4.3-3.8-4.3zM12 11.2c-1.9 0-3.3 2.1-3.3 4.6 0 2 1.4 3.2 3.3 3.2s3.3-1.2 3.3-3.2c0-2.5-1.4-4.6-3.3-4.6zM10.5 5.6a.9.9 0 1 0 0 1.8.9.9 0 0 0 0-1.8zM13.5 5.6a.9.9 0 1 0 0 1.8.9.9 0 0 0 0-1.8z',
    darwin: 'M16.4 2.2c.1 1.2-.4 2.4-1.1 3.2-.8.9-1.9 1.5-3 1.4-.1-1.2.5-2.4 1.2-3.1.8-.9 2-1.5 2.9-1.5zM20 17c-.5 1.1-.7 1.6-1.4 2.6-.9 1.4-2.2 3.1-3.8 3.1-1.4 0-1.8-.9-3.7-.9s-2.4.9-3.8.9c-1.6 0-2.8-1.5-3.7-2.9-2.6-3.9-2.8-8.5-1.3-11 1.1-1.7 2.9-2.8 4.6-2.8 1.7 0 2.8 1 4.2 1s2.3-1 4.3-1c1.5 0 3.1.8 4.3 2.3-3.8 2.1-3.2 7.5.3 8.7z',
    windows: 'M4 5.2l6.5-.9v7.2H4zM12 4.1l8.5-1.2v8.6H12zM4 13h6.5v7.2L4 19.3zM12 13h8.5v8.6L12 20.4z',
  };

  function glyph(os) {
    var paths = GLYPHS[os];
    if (!paths) return UI.icon('machines');
    var svg = document.createElementNS(SVG, 'svg');
    svg.setAttribute('viewBox', '0 0 24 24');
    svg.setAttribute('class', 'os-glyph os-' + os);
    svg.setAttribute('aria-hidden', 'true');
    svg.setAttribute('focusable', 'false');
    var p = document.createElementNS(SVG, 'path');
    p.setAttribute('d', paths);
    p.setAttribute('fill-rule', 'evenodd');
    svg.appendChild(p);
    return svg;
  }

  // bar is a thin meter: a track and its fill at pct, in the kind's colour.
  function bar(pct, kind, label, cls) {
    var fill = h('span', { class: 'mbar-fill' });
    var node = h('span', { class: 'mbar' + (kind ? ' mbar-' + kind : '') + (cls ? ' ' + cls : ''), role: 'meter',
      'aria-valuemin': '0', 'aria-valuemax': '100', 'aria-valuenow': String(Math.round(pct || 0)), 'aria-label': label }, fill);
    node.style.setProperty('--pct', (pct || 0) + '%');
    return node;
  }

  function nameCell(m) {
    var sys = systemOf(m);
    return h('div', { class: 'machine-name' },
      UI.link('#/machines/' + m.id, m.name, 'title-link'),
      h('span', { class: 'machine-sys', title: sys.raw }, glyph(sys.os), h('span', { text: sys.text })));
  }

  // statusCell is the status's dot and word, a button that opens the popover of its notes; tip is the list's one
  // popover, which it fills.
  function statusCell(m, tip, placement) {
    var s = statusOf(m), notes = notesOf(m);
    var label = m.name + ': ' + s.text + (notes.count ? ', ' + plural(notes.count, 'note') : '');
    var button = h('button', { type: 'button', class: 'machine-status status-' + s.kind, 'aria-label': label, 'aria-haspopup': 'dialog',
      'aria-expanded': 'false', 'data-focus-key': 'status-' + m.id, 'data-machine': m.id },
    h('span', { class: 'status-dot', 'aria-hidden': 'true' }), h('span', { class: 'status-word', text: s.text }),
    notes.count ? h('span', { class: 'status-count', 'aria-hidden': 'true', text: String(notes.count) }) : null);
    tip.bind(button, m, placement);
    return button;
  }

  function meterCell(t, muted) {
    var kind = t.mark === 'critical' ? 'bad' : t.mark === 'warning' ? 'warn' : '';
    return h('div', { class: 'meter-cell' + (muted ? ' muted' : '') + (t.pct === null ? ' none' : ''), 'data-metric': t.key, title: t.title },
      h('span', { class: 'meter-num' + (kind ? ' mark-' + t.mark : ''), text: t.text }),
      t.pct === null ? null : bar(t.pct, kind, t.title));
  }

  // cpuCell is the CPU meter with the load under it: a button whose tooltip (detailTip) and description give the load's
  // details.
  function cpuCell(m, detailTip) {
    var set = meters(m);
    var cell = meterCell(set.list[0], set.muted);
    var load = set.load;
    if (load) {
      var key = 'load-' + m.id, descID = 'load-details-' + m.id;
      var tag = h('button', { type: 'button', class: 'load-tag mark-' + load.mark, 'data-metric': 'load', 'data-focus-key': key,
        'aria-describedby': descID }, h('span', { class: 'sr-only', text: load.label }), h('span', { 'aria-hidden': 'true', text: load.text }));
      detailTip.bind(tag, key, load.details);
      cell.appendChild(tag);
      cell.appendChild(h('span', { class: 'sr-only', id: descID, text: sentences(load.details) }));
    }
    return cell;
  }

  function workersCell(m) {
    var w = workersOf(m);
    var title = w.text + ' workers' + (w.takes ? '' : ', not taking workers') + ' · ' + w.sessions;
    return h('div', { class: 'meter-cell workers-cell' + (w.takes ? '' : ' muted'), title: title },
      h('span', { class: 'meter-num', text: w.text }),
      bar(w.pct, w.full ? 'warn' : 'info', title),
      h('span', { class: 'meter-sub', text: w.takes ? w.sessions : w.sessions + ' · no workers' }));
  }

  // providersCell is a machine's chips: each a button with the account's label and the weekly limit's share, the CLI's
  // version under it, and its details in a tooltip (detailTip) and, for screen readers, as its description.
  function providersCell(m, windows, now, detailTip) {
    var chips = providerChips(m, windows, now);
    if (!chips.length) return h('span', { class: 'note', text: 'Unattributed' });
    return h('div', { class: 'prov-chips' }, chips.map(function (c, i) {
      var key = m.id + '-' + i, descID = 'prov-details-' + key;
      var chip = h('button', { type: 'button', class: 'prov-chip prov-' + c.provider, 'aria-describedby': descID, 'data-chip': key, 'data-focus-key': 'chip-' + key },
        h('span', { class: 'sr-only', text: c.full }),
        h('span', { class: 'prov-chip-label', 'aria-hidden': 'true', text: c.label }),
        c.use ? h('span', { class: 'prov-chip-pct use-' + c.kind, 'aria-hidden': 'true' }, h('span', { class: 'prov-chip-sep', text: '·' }), h('span', { text: c.use })) : null,
        c.weekly ? h('span', { class: 'prov-chip-use mbar-' + c.kind, 'aria-hidden': 'true' }) : null);
      if (c.weekly) chip.lastChild.style.setProperty('--pct', c.weekly.pct + '%');
      detailTip.bind(chip, key, c.details);
      return h('span', { class: 'prov-item' }, chip,
        c.version ? h('span', { class: 'prov-version', 'aria-hidden': 'true', text: c.version }) : null,
        h('span', { class: 'sr-only', id: descID, text: sentences(c.details) }));
    }));
  }

  function atcdCell(m, consoleVersion) {
    var a = atcdOf(m, consoleVersion);
    if (!a.version) return null;
    var cell = h('span', { class: 'atcd-cell' + (a.flag ? '' : ' same'), title: a.flag ? a.flag.title : 'Same as the console' },
      h('span', { class: 'atcd-version', text: a.version }));
    if (a.flag) cell.appendChild(UI.badge(a.flag.text, a.flag.kind));
    return cell;
  }

  function heardCell(m, now) {
    var x = heardOf(m, now);
    return h('span', { class: 'heard' + (x.stale ? ' stale' : ''), title: x.title, text: x.text });
  }

  // tipper is the list's one popover of a status's notes. It opens on a press of the status (and keeps open until a
  // press elsewhere or Escape) or while the pointer rests on it, and survives a refresh of the list: reopen() opens it
  // again on the rebuilt button of the machine it showed. A press moves the focus into the popover, a labelled dialog
  // whose notes are its description, so a screen reader reads them; Escape or Tab gives the focus back to the button.
  function tipper() {
    var pop = h('div', { class: 'status-pop', role: 'dialog', popover: 'manual', id: 'machine-status-pop', tabindex: '-1',
      'aria-describedby': 'machine-status-pop-notes' });
    var openId = null, pinned = false, anchor = null, buttons = {}, placements = {};
    var MIN_POP = 120;

    function fill(m) {
      var s = statusOf(m), notes = notesOf(m);
      U.clear(pop);
      pop.setAttribute('aria-label', m.name + ' status: ' + s.text);
      pop.appendChild(h('div', { class: 'status-pop-head' }, h('strong', { text: m.name }), UI.badge(s.text, s.kind)));
      var body = h('div', { class: 'status-pop-notes', id: 'machine-status-pop-notes' });
      pop.appendChild(body);
      if (!notes.count) body.appendChild(h('p', { class: 'note', text: s.key === 'healthy' ? 'Every reading is within its limits.' : 'No reason reported.' }));
      if (notes.reasons.length) {
        body.appendChild(h('ul', { class: 'status-pop-list' }, notes.reasons.map(function (r) {
          return h('li', { class: 'status-pop-reason reason-' + r.state }, h('span', { class: 'status-dot', 'aria-hidden': 'true' }), h('span', { text: r.text }));
        })));
      }
      if (notes.warnings.length) {
        body.appendChild(h('p', { class: 'status-pop-sub', text: 'Report warnings' }));
        body.appendChild(h('ul', { class: 'status-pop-list' }, notes.warnings.map(function (w) {
          var text = warningText(w);
          return h('li', { class: 'status-pop-warning' }, text ? h('span', { text: text + ' ' }) : null, h('code', { text: w }));
        })));
      }
      var placement = placements[m.id] || [];
      if (placement.length) {
        body.appendChild(h('p', { class: 'status-pop-sub', text: 'Placement' }));
        body.appendChild(h('ul', { class: 'status-pop-list' }, placement.map(function (p) { return h('li', { class: 'status-pop-placement', text: p }); })));
      }
    }

    function place() {
      if (!anchor || !pop.isConnected) return;
      var r = anchor.getBoundingClientRect();
      // The popover takes its natural height if it fits under the button or over it; otherwise it takes the roomier
      // side, at no less than a few lines, and its notes scroll.
      pop.style.maxHeight = '';
      var width = pop.offsetWidth, height = pop.offsetHeight, vh = root.innerHeight;
      var below = vh - r.bottom - 14, above = r.top - 14;
      var top = r.bottom + 6;
      if (height > below) {
        if (height <= above) top = r.top - height - 6;
        else {
          var room = Math.max(below, above);
          if (room < MIN_POP) { room = vh - 16; top = 8; } else if (above > below) top = r.top - room - 6;
          pop.style.maxHeight = room + 'px';
        }
      }
      pop.style.left = Math.max(8, Math.min(r.left, root.innerWidth - width - 8)) + 'px';
      pop.style.top = top + 'px';
    }

    function show(button, m, pin, focusIn) {
      if (!pop.isConnected) document.body.appendChild(pop);
      if (anchor && anchor !== button) anchor.setAttribute('aria-expanded', 'false');
      anchor = button;
      openId = m.id;
      pinned = pin;
      fill(m);
      if (!pop.matches(':popover-open')) pop.showPopover();
      button.setAttribute('aria-expanded', 'true');
      button.setAttribute('aria-controls', pop.id);
      place();
      if (focusIn) pop.focus({ preventScroll: true });
    }

    // hide closes the popover; the focus, if it was inside, goes back to the button.
    function hide() {
      var a = anchor, held = pop.isConnected && pop.contains(document.activeElement);
      if (pop.isConnected && pop.matches(':popover-open')) pop.hidePopover();
      if (a) a.setAttribute('aria-expanded', 'false');
      anchor = null; openId = null; pinned = false;
      if (held && a && a.isConnected) a.focus();
    }

    function onDocDown(e) {
      if (!openId) return;
      if (pop.contains(e.target) || (anchor && anchor.contains(e.target))) return;
      hide();
    }
    function onKey(e) {
      if (!openId) return;
      if (e.key === 'Escape') { var a = anchor; hide(); if (a && a.isConnected) a.focus(); }
      else if (e.key === 'Tab' && pop.contains(document.activeElement)) { e.preventDefault(); hide(); }
    }
    function onMove() { if (openId) place(); }
    document.addEventListener('pointerdown', onDocDown, true);
    document.addEventListener('keydown', onKey);
    root.addEventListener('scroll', onMove, true);
    root.addEventListener('resize', onMove);

    return {
      node: pop,
      bind: function (button, m, placement) {
        buttons[m.id] = { button: button, m: m };
        placements[m.id] = placement || [];
        button.addEventListener('click', function () {
          if (openId === m.id && pinned) hide(); else show(button, m, true, true);
        });
        button.addEventListener('pointerenter', function (e) {
          if (e.pointerType !== 'mouse' || (openId && pinned)) return;
          show(button, m, false);
        });
        button.addEventListener('pointerleave', function (e) { if (e.pointerType !== 'mouse') return; if (openId === m.id && !pinned) hide(); });
      },
      // reset forgets the buttons of the last build; reopen opens the popover on the new button of the machine it showed.
      reset: function () { buttons = {}; },
      reopen: function () {
        if (!openId) return;
        var b = buttons[openId];
        if (!b) { hide(); return; }
        show(b.button, b.m, pinned);
      },
      openId: function () { return openId; },
      stop: function () {
        hide();
        if (pop.isConnected) pop.remove();
        document.removeEventListener('pointerdown', onDocDown, true);
        document.removeEventListener('keydown', onKey);
        root.removeEventListener('scroll', onMove, true);
        root.removeEventListener('resize', onMove);
      },
    };
  }

  // detailTipper is the list's one tooltip of the details of a provider chip or of a CPU load. It shows while the pointer
  // rests on its button, while the button has the focus (a tap on a touch screen focuses it) and after a press, and hides
  // when the pointer leaves an unfocused button, on blur, on Escape or on a press elsewhere. It survives a refresh of the
  // list: reopen() shows it again on the rebuilt button of the same key. It is for the eye only: each button's
  // description carries the same text.
  function detailTipper() {
    var tip = h('div', { class: 'detail-tip', popover: 'manual', id: 'machine-detail-tip', 'aria-hidden': 'true' });
    var openKey = null, anchor = null, chips = {};

    function place() {
      if (!anchor || !tip.isConnected) return;
      // Under the chip's version line, so the tip never hides it.
      var r = (anchor.closest('.prov-item') || anchor).getBoundingClientRect(), width = tip.offsetWidth, height = tip.offsetHeight;
      var top = r.bottom + 6;
      if (top + height > root.innerHeight - 8 && r.top - height - 6 >= 8) top = r.top - height - 6;
      tip.style.left = Math.max(8, Math.min(r.left, root.innerWidth - width - 8)) + 'px';
      tip.style.top = Math.max(8, top) + 'px';
    }
    function show(key) {
      var c = chips[key];
      if (!c) return;
      if (!tip.isConnected) document.body.appendChild(tip);
      anchor = c.button;
      openKey = key;
      U.clear(tip);
      c.details.forEach(function (line, i) { tip.appendChild(h(i ? 'div' : 'strong', { class: i ? 'detail-tip-line' : 'detail-tip-head', text: line })); });
      if (!tip.matches(':popover-open')) tip.showPopover();
      place();
    }
    function hide() {
      if (tip.isConnected && tip.matches(':popover-open')) tip.hidePopover();
      anchor = null; openKey = null;
    }
    function onDocDown(e) { if (openKey && !(anchor && anchor.contains(e.target))) hide(); }
    function onKey(e) { if (openKey && e.key === 'Escape') hide(); }
    function onMove() { if (openKey) place(); }
    document.addEventListener('pointerdown', onDocDown, true);
    document.addEventListener('keydown', onKey);
    root.addEventListener('scroll', onMove, true);
    root.addEventListener('resize', onMove);

    return {
      node: tip,
      bind: function (button, key, details) {
        chips[key] = { button: button, details: details };
        button.addEventListener('pointerenter', function (e) { if (e.pointerType === 'mouse') show(key); });
        button.addEventListener('pointerleave', function (e) { if (e.pointerType === 'mouse' && openKey === key && document.activeElement !== button) hide(); });
        button.addEventListener('focus', function () { show(key); });
        // A refresh replaces a focused chip: the hide waits a turn, so the rebuilt chip with the same key keeps the tip.
        button.addEventListener('blur', function () { setTimeout(function () { if (openKey === key && anchor === button && document.activeElement !== button) hide(); }, 0); });
        button.addEventListener('click', function () { show(key); });
      },
      reset: function () { chips = {}; },
      reopen: function () {
        if (!openKey) return;
        if (chips[openKey]) show(openKey); else hide();
      },
      openKey: function () { return openKey; },
      stop: function () {
        hide();
        if (tip.isConnected) tip.remove();
        document.removeEventListener('pointerdown', onDocDown, true);
        document.removeEventListener('keydown', onKey);
        root.removeEventListener('scroll', onMove, true);
        root.removeEventListener('resize', onMove);
      },
    };
  }

  // listTable is the Machines list's table. data is {machines, windows, consoleVersion, now, memoryFloor}; tip is a
  // tipper() and detailTip a detailTipper().
  function listTable(data, tip, detailTip) {
    tip.reset();
    detailTip.reset();
    var shares = fairShare(data.machines);
    return UI.table([
      { label: 'Machine', cls: 'main', cell: nameCell },
      { label: 'Status', cls: 'status-col', cell: function (m) { return statusCell(m, tip, placementOf(m, shares, data.memoryFloor)); } },
      { label: 'CPU', cls: 'meter-col', cell: function (m) { return cpuCell(m, detailTip); } },
      { label: 'Memory', cls: 'meter-col', cell: function (m) { var set = meters(m); return meterCell(set.list[1], set.muted); } },
      { label: 'Disk', cls: 'meter-col', cell: function (m) { var set = meters(m); return meterCell(set.list[2], set.muted); } },
      { label: 'Workers', cls: 'meter-col', cell: workersCell },
      { label: 'Providers', cls: 'prov-col', cell: function (m) { return providersCell(m, data.windows, data.now, detailTip); } },
      { label: 'atcd', cls: 'atcd-col', cell: function (m) { return atcdCell(m, data.consoleVersion); } },
      { label: 'Heard', cls: 'heard-col', cell: function (m) { return heardCell(m, data.now); } },
    ], data.machines, { empty: 'No machine has joined yet.', cls: 'machine-rows', rowClass: function (m) { return 'machine-row state-' + statusOf(m).key; } });
  }

  // summaryLine is the fleet's one line under the page's title.
  function summaryLine(machines) {
    var line = h('p', { class: 'fleet-summary' });
    summary(machines).forEach(function (p, i) {
      if (i) line.appendChild(h('span', { class: 'fleet-sep', 'aria-hidden': 'true', text: '·' }));
      line.appendChild(h('span', { class: p.kind ? 'fleet-' + p.kind : null, text: p.text }));
    });
    return line;
  }

  root.LabFleet = { listTable: listTable, summaryLine: summaryLine, tipper: tipper, detailTipper: detailTipper, logic: X };
})(typeof window !== 'undefined' ? window : globalThis);
