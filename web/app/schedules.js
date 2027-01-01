// Schedules (schedules.md, "Owner routes" and "UI"): the list, the form that creates and edits one, and a schedule's
// page with its runs. The first half is the logic that node tests (a schedule's lines, times in the console's zone,
// the body of a create and the patch of an edit, the checks the browser makes before it sends, the links of a run);
// the second half draws it. Times show in the console's time zone (`time_zone`, which the list answers), never the
// browser's. A body or a prompt shows only on a schedule's own page, never in a list row: this is the owner's browser.
// Text from the data goes into the page as text, never as markup.
(function (root) {
  'use strict';

  var U = root.LabUtil || (typeof require === 'function' ? require('./util.js') : {});
  var LL = root.LabLaunch || (typeof require === 'function' ? require('./launch.js') : {});

  var NAME = /^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$/;
  var KB = 1024;
  var MAX_BODY = 8 * KB;           // a send's body
  var MAX_PROMPT = 256 * KB;       // a launch's, coordinator's or resume's prompt
  var MAX_MESSAGE_BODY = 8 * KB;   // one message (protocol.MaxMessageBody)
  var MAX_PROMPT_PARTS = 8;        // the messages a prompt sent to a running session may take (if_running send)
  var MAX_CRON = 128;
  var PROVIDER_NAME = { claude: 'Claude Code', codex: 'Codex' };
  var KINDS = [['send', 'Send'], ['launch', 'Launch'], ['coordinator', 'Coordinator'], ['resume', 'Resume']];
  // LAUNCH_FIELDS are the launch form's options for a schedule's Launch tab: a worker only, so no role, and no stream,
  // which a schedule's launch does not take (schedules.md, "Actions").
  var LAUNCH_FIELDS = { role: false, stream: false };
  // The words of a run's reason (schedules.md, "Gates" and "Firing"); a failed run's reason is its action's error code.
  var REASONS = {
    missed: 'missed', hands_off: 'hands-off is on', paused: 'the project is paused', limit_reached: 'a limit was reached',
    coordinator_running: 'the coordinator was running', lane_running: 'the session was running',
  };
  var OUTCOME_KIND = { done: 'ok', skipped: 'warn', failed: 'bad' };
  // Keys of a launch that the form edits, in the request's own names; a stored action's other keys (the IDs' names,
  // expires_in_ms, the role) are not the form's.
  var LAUNCH_KEYS = ['machine', 'project', 'repository', 'provider', 'name', 'mode', 'directory', 'branch', 'issue_ref', 'model', 'effort', 'permission_mode', 'prompt'];
  // What an edit sends for an option the form emptied: lists and settings clear to empty, anything else to null.
  var CLEARED = { add_dirs: [], codex_config: {} };

  function shortId(id) { return id ? String(id).slice(-6) : ''; }
  function nonEmpty(v) { return v !== undefined && v !== null && v !== ''; }
  function utf8Length(text) {
    text = String(text === undefined || text === null ? '' : text);
    return typeof TextEncoder !== 'undefined' ? new TextEncoder().encode(text).length : unescape(encodeURIComponent(text)).length;
  }
  // promptPartCount is how many messages the console splits a prompt into when it sends it to a running session, as
  // promptParts in internal/console/schedules/action.go does: one when it fits in a message; else numbered parts, each
  // starting with "(part i of n)" on its own line, cut after a newline in the second half of a part when there is
  // one, and never inside a character. Lines change where the cuts fall, so no byte count alone tells the parts.
  function promptPartCount(text) {
    var b = new TextEncoder().encode(String(text === undefined || text === null ? '' : text));
    if (b.length <= MAX_MESSAGE_BODY) return 1;
    for (var n = 2; ; n++) {
      var size = MAX_MESSAGE_BODY - ('(part ' + n + ' of ' + n + ')\n').length;
      var count = 1, start = 0;
      while (b.length - start > size) {
        var cut = size;
        while (cut > 0 && (b[start + cut] & 0xc0) === 0x80) cut--;
        var nl = b.subarray(start, start + cut).lastIndexOf(10);
        if (nl >= Math.floor(size / 2)) cut = nl + 1;
        start += cut;
        count++;
      }
      if (count <= n) return count;
    }
  }
  function toMs(v) { return typeof v === 'number' ? v : Date.parse(v); }

  // --- times, in the console's zone ---

  function yearIn(ms, zone) {
    try { return new Intl.DateTimeFormat('en-US', { year: 'numeric', timeZone: zone || undefined }).format(new Date(ms)); } catch (e) { return String(new Date(ms).getFullYear()); }
  }

  // formatWhen writes an instant in a time zone: "Mon, Dec 21, 22:30", with the year when it is not this one's and the
  // seconds on request. A zone the browser does not know falls back to its own.
  function formatWhen(ms, zone, opts) {
    if (ms === null || ms === undefined) return '';
    opts = opts || {};
    var now = opts.now || Date.now();
    var fmt = { weekday: 'short', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' };
    if (opts.seconds) fmt.second = '2-digit';
    if (yearIn(ms, zone) !== yearIn(now, zone)) fmt.year = 'numeric';
    try {
      return new Intl.DateTimeFormat('en-US', Object.assign({ timeZone: zone || undefined }, fmt)).format(new Date(ms));
    } catch (e) {
      return new Intl.DateTimeFormat('en-US', fmt).format(new Date(ms));
    }
  }

  // onceValue is an instant as the local "YYYY-MM-DDTHH:MM" that a date-time input holds and the console reads in its
  // zone (schedules.md, "Timing", Once): the form shows a once-schedule's date in the zone, and an edit compares it with
  // what the field holds.
  function onceValue(ms, zone) {
    if (ms === null || ms === undefined) return '';
    var parts = {};
    new Intl.DateTimeFormat('en-US', {
      timeZone: zone || undefined, hourCycle: 'h23', year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit',
    }).formatToParts(new Date(ms)).forEach(function (p) { parts[p.type] = p.value; });
    var hour = parts.hour === '24' ? '00' : parts.hour;
    return parts.year + '-' + parts.month + '-' + parts.day + 'T' + hour + ':' + parts.minute;
  }

  // --- a schedule's lines ---

  // scheduleState is 'paused', 'finished' (a once-schedule that ran: no next run, not paused) or 'active'.
  function scheduleState(s) {
    if (s.paused) return 'paused';
    if (s.next_run_at === null || s.next_run_at === undefined) return 'finished';
    return 'active';
  }

  // timingLine is the timing in words, with the expression or the date under it.
  function timingLine(s, zone, now) {
    var detail = s.cron ? s.cron : (s.at !== null && s.at !== undefined ? formatWhen(s.at, s.time_zone || zone, { now: now || Date.now() }) : '');
    var text = s.timing_text || (s.cron ? s.cron : (detail ? 'Once, ' + detail : ''));
    return { text: text, detail: text === detail ? '' : detail };
  }

  // nextRunText is the next run in the zone and how long until it, or "paused", or "done" for a once-schedule that ran.
  function nextRunText(s, zone, now) {
    var state = scheduleState(s);
    if (state === 'paused') return 'paused';
    if (state === 'finished') return s.cron ? '—' : 'done';
    now = now || Date.now();
    var when = formatWhen(s.next_run_at, s.time_zone || zone, { now: now });
    var left = U.until ? U.until(s.next_run_at, now) : '';
    return when + (left ? ' (in ' + left + ')' : '');
  }

  function reasonText(code) { return code ? (REASONS[code] || String(code).replace(/_/g, ' ')) : ''; }
  function outcomeKind(outcome) { return OUTCOME_KIND[outcome] || 'muted'; }
  function triggerText(trigger) { return trigger === 'manual' ? 'Run now' : 'Schedule'; }

  // lastRunText is the last outcome of a schedule with its reason (last_reason, the latest slot's run reason).
  function lastRunText(s) {
    if (!s.last_outcome) return 'never ran';
    var reason = reasonText(s.last_reason);
    return s.last_outcome + (reason ? ' · ' + reason : '');
  }

  // --- an action ---

  // actionParts is an action in one line, as pieces: text, {provider} and {project: {id, slug}}, so that the list can
  // put the provider's label and the project's chip where the action names them. `send → handle:codeatc-worker-3`,
  // `launch codex on beta in codeatc`, `start the codeatc coordinator`, `resume codeatc-worker-12`.
  function actionParts(a) {
    a = a || {};
    var project = { id: a.project, slug: a.project_slug || shortId(a.project) };
    switch (a.kind) {
      case 'send': return ['send → ' + (a.to_handle ? 'handle:' + a.to_handle : (a.to || ''))];
      case 'launch': return ['launch ', a.provider ? { provider: a.provider } : '', ' on ' + (a.machine_name || shortId(a.machine)) + ' in ', { project: project }];
      case 'coordinator': return ['start the ', { project: project }, ' coordinator'];
      case 'resume': return ['resume ' + (a.handle || shortId(a.lane_id) || a.lane || '')];
      default: return [String(a.kind || '')];
    }
  }

  // actionSummary is actionParts as plain text, with the provider's name as the list's label shows it.
  function actionSummary(a) {
    return actionParts(a).map(function (p) {
      if (typeof p === 'string') return p;
      return p.provider ? PROVIDER_NAME[p.provider] || p.provider : p.project.slug;
    }).join('');
  }

  // actionFacts are the rows of a schedule's page for its action. A row has {label, value}, and block (a text of its
  // own, such as a body or a prompt), mono or href when they apply. Only that page shows a body or a prompt.
  function actionFacts(a) {
    a = a || {};
    var rows = [];
    function add(label, value, extra) { if (nonEmpty(value)) rows.push(Object.assign({ label: label, value: String(value) }, extra || {})); }
    var ifRunning = { skip: 'Skip the run', send: 'Send it the prompt' };
    function options() { LL.optionsFacts({ add_dirs: a.add_dirs, codex_config: a.codex_config }).forEach(function (f) { add(f[0], f[1], { mono: true }); }); }
    if (a.kind === 'send') {
      add('Sends to', a.to_handle ? 'handle:' + a.to_handle : a.to, { mono: true });
      add('Message kind', a.message_kind || 'instruction');
      add('Message', a.body, { block: true });
    } else if (a.kind === 'launch') {
      add('Machine', a.machine_name || shortId(a.machine));
      add('Project', a.project_slug || shortId(a.project));
      add('Provider', PROVIDER_NAME[a.provider] || a.provider);
      add('Repository', a.repository);
      add('Session name', a.name);
      add('Directory', a.directory ? a.directory : ({ worktree: 'A new worktree', checkout: 'The repository’s checkout' }[a.mode] || a.mode), { mono: !!a.directory });
      add('Branch', a.branch, { mono: true });
      add('Issue', a.issue_ref);
      add('Model', a.model);
      add('Effort', a.effort);
      add('Permission mode', a.permission_mode);
      add('Opening prompt', a.prompt, { block: true });
      options();
    } else if (a.kind === 'coordinator') {
      add('Project', a.project_slug || shortId(a.project));
      if (typeof a.prompt === 'string') { if (a.prompt === '') add('Opening prompt', 'None'); else add('Opening prompt', a.prompt, { block: true }); }
      else add('Opening prompt', 'The project’s custom opening prompt, else the console’s brief');
      add('If the coordinator is running', ifRunning[a.if_running || 'skip'] || a.if_running);
      options();
    } else if (a.kind === 'resume') {
      add('Session', a.handle || shortId(a.lane_id), { mono: true, href: a.lane_id ? '#/sessions/' + encodeURIComponent(a.lane_id) : '' });
      add('Prompt', a.prompt, { block: true });
      add('If the session is running', ifRunning[a.if_running || 'skip'] || a.if_running);
    }
    return rows;
  }

  // --- runs ---

  // runLinks are the links of a run to what it made: the session, and a thread per message. A thread opens by the ID of
  // its first message.
  function runLinks(run) {
    var out = [];
    if (run.lane_id) out.push({ kind: 'session', href: '#/sessions/' + encodeURIComponent(run.lane_id), label: 'session ' + shortId(run.lane_id) });
    (run.message_ids || []).forEach(function (id) { out.push({ kind: 'thread', href: '#/threads/' + encodeURIComponent(id), label: 'thread ' + shortId(id) }); });
    return out;
  }

  // mergeRuns puts a fresh first page of runs in front of the runs a page already holds, so that a live refresh keeps the
  // older pages the reader opened. Both are newest first.
  function mergeRuns(current, first) {
    var seen = {};
    first.forEach(function (r) { seen[r.id] = true; });
    return first.concat((current || []).filter(function (r) { return !seen[r.id]; }));
  }

  // --- the directory's choices ---

  // addressChoices are the addresses a send may use, from the directory: each project's coordinator, and each live
  // session by its handle. Not owner and not a project (a schedule's send refuses both).
  function addressChoices(dir) {
    var out = [];
    ((dir && dir.projects) || []).forEach(function (p) { if (p.coordinator) out.push([p.coordinator, 'Coordinator of ' + p.slug]); });
    ((dir && dir.sessions) || []).forEach(function (s) {
      var addrs = s.addresses || [];
      var a = addrs.filter(function (x) { return /^handle:/.test(x); })[0] || addrs.filter(function (x) { return /^lane:/.test(x); })[0];
      if (!a) return;
      out.push([a, (s.name || s.handle || shortId(s.lane_id)) + (s.machine ? ' · ' + s.machine : '') + (s.can_receive === false ? ' (cannot receive)' : '')]);
    });
    return out;
  }

  // sessionChoices are the managed sessions a resume may name, live and ended, by handle (the lane ID when it has none).
  function sessionChoices(sessions) {
    return (sessions || []).filter(function (s) { return s.kind === 'managed' || s.kind === undefined; }).map(function (s) {
      return [s.handle || s.lane_id, (s.title || s.name || shortId(s.lane_id)) + (s.machine_name ? ' · ' + s.machine_name : '') + ' · ' + String(s.state || '').replace(/_/g, ' ')];
    }).sort(function (a, b) { return a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0; });
  }

  // findLane is the session a resume field names: by handle, `handle:<handle>`, `lane:<id>` or lane ID.
  function findLane(sessions, text) {
    var t = String(text || '').trim().replace(/^(handle|lane):/, '');
    if (!t) return null;
    return (sessions || []).filter(function (s) { return s.handle === t || s.lane_id === t; })[0] || null;
  }

  // --- the checks the browser makes before it sends; the console checks again ---

  function checkName(name) {
    if (!NAME.test(name)) throw new Error('A name is 1 to 64 lowercase letters, digits and hyphens, starting and ending with a letter or digit.');
  }

  function checkTiming(t) {
    if (t.mode === 'at') {
      if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2})?$/.test(t.at || '')) throw new Error('Pick the date and the time.');
    } else {
      if (!String(t.cron || '').trim()) throw new Error('Write a cron expression, such as 30 22 * * 1-5.');
      if (utf8Length(t.cron) > MAX_CRON) throw new Error('A cron expression is at most ' + MAX_CRON + ' bytes.');
    }
  }

  // checkAction throws what is wrong with an action's request (its fields as the form builds them, without the kind).
  function checkAction(kind, r) {
    function size(label, text, max) { if (utf8Length(text) > max) throw new Error(label + ' is longer than ' + (max / KB) + ' KiB.'); }
    // A prompt that may go to a running session as messages (if_running send) must also fit in their parts.
    function prompt(label, text, asMessages) { size(label, text, MAX_PROMPT); if (asMessages) sent(label, text); }
    function sent(label, text) {
      var n = promptPartCount(text);
      if (n > MAX_PROMPT_PARTS) throw new Error(label + ' goes to a running session as at most ' + MAX_PROMPT_PARTS + ' messages of 8 KiB (about 64 KiB), and this one would take ' + n + '.');
    }
    if (kind === 'send') {
      if (!r.to) throw new Error('Say who the message is for.');
      if (r.to === 'owner' || /^project:/.test(r.to)) throw new Error('A schedule sends to a session or a coordinator, not to ' + (r.to === 'owner' ? 'the owner' : 'a project') + '.');
      if (!String(r.body || '').trim()) throw new Error('Write the message.');
      size('The message', r.body, MAX_BODY);
    } else if (kind === 'launch') {
      if (!r.machine) throw new Error('Choose the machine.');
      if (!r.project) throw new Error('Choose the project.');
      if (!r.provider) throw new Error('Choose the provider.');
      if (r.prompt) size('The opening prompt', r.prompt, MAX_PROMPT);
    } else if (kind === 'coordinator') {
      if (!r.project) throw new Error('Choose the project.');
      if (r.prompt) prompt('The prompt', r.prompt, r.if_running === 'send');
    } else if (kind === 'resume') {
      if (!r.lane) throw new Error('Name the session to resume.');
      if (r.prompt) prompt('The prompt', r.prompt, r.if_running === 'send');
      if (r.if_running === 'send' && !r.prompt) throw new Error('“Send it the prompt” needs a prompt.');
    } else {
      throw new Error('Choose what the schedule does.');
    }
  }

  // --- the body of a create and the patch of an edit ---

  // timingBody is the timing as a route takes it: cron, or at as the local "YYYY-MM-DDTHH:MM" the console reads in its zone.
  function timingBody(t) { return t.mode === 'at' ? { at: t.at } : { cron: String(t.cron).trim() }; }

  // actionBody is an action's request with its kind: what POST /v1/schedules takes, and with only the changed fields
  // what PATCH takes.
  function actionBody(kind, r) { return Object.assign({ kind: kind }, r); }

  // optionsOf copies a stored action's launch options into a request, when it has any.
  function optionsOf(a, out) {
    if (a.add_dirs && a.add_dirs.length) out.add_dirs = a.add_dirs;
    if (a.codex_config && Object.keys(a.codex_config).length) out.codex_config = a.codex_config;
  }

  // requestFromAction is a stored action in the form's own terms (the request's names, a machine and a project by
  // name, a session by its handle), so that an edit compares what the form holds with what it started from.
  function requestFromAction(a) {
    a = a || {};
    var out = {};
    if (a.kind === 'send') {
      out.to = a.to_handle ? 'handle:' + a.to_handle : a.to;
      out.body = a.body;
      out.message_kind = a.message_kind || 'instruction';
    } else if (a.kind === 'launch') {
      LAUNCH_KEYS.forEach(function (k) { if (nonEmpty(a[k])) out[k] = a[k]; });
      out.machine = a.machine_name || a.machine;
      out.project = a.project_slug || a.project;
      if (!out.mode) out.mode = a.directory ? 'directory' : 'worktree';
      optionsOf(a, out);
    } else if (a.kind === 'coordinator') {
      out.project = a.project_slug || a.project;
      if (typeof a.prompt === 'string') out.prompt = a.prompt;
      out.if_running = a.if_running || 'skip';
      optionsOf(a, out);
    } else if (a.kind === 'resume') {
      out.lane = a.handle || a.lane_id;
      if (a.prompt) out.prompt = a.prompt;
      out.if_running = a.if_running || 'skip';
    }
    return out;
  }

  function same(a, b) {
    if (a === b) return true;
    if (a === null || b === null || typeof a !== 'object' || typeof b !== 'object') return false;
    if (Array.isArray(a) !== Array.isArray(b)) return false;
    var ka = Object.keys(a), kb = Object.keys(b);
    return ka.length === kb.length && ka.every(function (k) { return same(a[k], b[k]); });
  }

  // changedFields are the fields of a request that differ from the one the form started with; a field the form left out
  // that it had before is cleared (null, or an empty list or settings for the launch options).
  function changedFields(before, after) {
    var out = {};
    Object.keys(after).forEach(function (k) { if (!same(before[k], after[k])) out[k] = after[k]; });
    Object.keys(before).forEach(function (k) {
      if (after[k] === undefined) out[k] = Object.prototype.hasOwnProperty.call(CLEARED, k) ? CLEARED[k] : null;
    });
    return out;
  }

  // validDraft throws what is wrong with a draft {name, timing: {mode, cron, at}, action: {kind, request}}.
  function validDraft(d) {
    checkName(d.name);
    checkTiming(d.timing);
    checkAction(d.action.kind, d.action.request);
  }

  // buildCreate is the body of POST /v1/schedules.
  function buildCreate(d) {
    validDraft(d);
    return Object.assign({ name: d.name }, timingBody(d.timing), { action: actionBody(d.action.kind, d.action.request), paused: !!d.paused });
  }

  // buildPatch is the body of PATCH /v1/schedules/{schedule}: only what changed, the kind of the action kept as it was
  // (it cannot change). It answers {} when nothing changed. zone is the console's, for a once-schedule's date.
  function buildPatch(s, d, zone) {
    validDraft(d);
    if (d.action.kind !== s.action.kind) throw new Error('The kind of a schedule cannot change. Make a new schedule for another kind.');
    var patch = {};
    if (d.name !== s.name) patch.name = d.name;
    var t = d.timing;
    if (t.mode === 'at') {
      if (s.cron || t.at !== onceValue(s.at, s.time_zone || zone)) patch.at = t.at;
    } else if (!s.cron || String(t.cron).trim() !== s.cron) {
      patch.cron = String(t.cron).trim();
    }
    var fields = changedFields(requestFromAction(s.action), d.action.request);
    if (Object.keys(fields).length) patch.action = actionBody(s.action.kind, fields);
    return patch;
  }

  // errorField names the field of the form that a refusal of the console belongs to, from the code and the words of its
  // message (the envelope names no field): 'name', 'timing', or '<kind>.<field>' for a field of an action's tab. null for
  // a refusal that belongs to none, which the form shows at its foot.
  function errorField(err, kind, mode) {
    if (!err) return null;
    if (err.code === 'name_taken') return 'name';
    var m = String(err.message || '').toLowerCase();
    if (/schedule name|lowercase letters/.test(m)) return 'name';
    if (/cron|expression|@every|@reboot|tz=|descriptor|spring|not after now|in the past|date and time|rfc 3339|\bat\b(?! most| least)/.test(m)) return 'timing';
    var rules = {
      send: [[/body|8 kib|too_large|too large/, 'body'], [/address|\bto\b|handle|lane|coordinator|owner|project:|ambiguous|undeliverable|not.found/, 'to']],
      launch: [[/add_dirs|extra director|root marker|codex_config|codex setting/, 'options'], [/machine/, 'machine'], [/repository/, 'repository'], [/project/, 'project'],
        [/provider/, 'provider'], [/permission/, 'permission_mode'], [/director/, 'directory'], [/branch/, 'branch'], [/issue/, 'issue_ref'], [/model/, 'model'],
        [/prompt/, 'prompt'], [/\bmode\b/, 'mode']],
      coordinator: [[/add_dirs|extra director|root marker|codex_config|codex setting/, 'options'], [/if_running/, 'if_running'], [/prompt|too_large|too large/, 'prompt'], [/project/, 'project']],
      resume: [[/if_running/, 'if_running'], [/prompt|too_large|too large/, 'prompt'], [/lane|session|handle|observed|coordinator|not.found/, 'lane']],
    };
    var found = null;
    (rules[kind] || []).some(function (r) { if (r[0].test(m)) { found = kind + '.' + r[1]; return true; } return false; });
    return found;
  }

  var X = {
    KINDS: KINDS, LAUNCH_FIELDS: LAUNCH_FIELDS, PROVIDER_NAME: PROVIDER_NAME, MAX_BODY: MAX_BODY, MAX_PROMPT: MAX_PROMPT, MAX_PROMPT_PARTS: MAX_PROMPT_PARTS, promptPartCount: promptPartCount,
    formatWhen: formatWhen, onceValue: onceValue, scheduleState: scheduleState, timingLine: timingLine, nextRunText: nextRunText,
    reasonText: reasonText, outcomeKind: outcomeKind, triggerText: triggerText, lastRunText: lastRunText,
    actionParts: actionParts, actionSummary: actionSummary, actionFacts: actionFacts, runLinks: runLinks, mergeRuns: mergeRuns,
    addressChoices: addressChoices, sessionChoices: sessionChoices, findLane: findLane, checkName: checkName, checkTiming: checkTiming,
    checkAction: checkAction, timingBody: timingBody, actionBody: actionBody, requestFromAction: requestFromAction,
    changedFields: changedFields, buildCreate: buildCreate, buildPatch: buildPatch, errorField: errorField,
  };

  if (typeof module !== 'undefined' && module.exports) { module.exports = X; return; }

  // ----- the pages -----

  var UI = root.LabUI, API = root.LabAPI, Live = root.LabLive, S = root.LabSessions;
  var h = U.h;
  var counter = 0;

  function pageHref(name) { return '#/schedules/' + encodeURIComponent(name); }
  function closeDialog(e) { var d = e.target.closest('dialog'); if (d) d.close(); }
  function fail(e) { UI.toast(UI.messageOf(e), 'error'); }

  // when is an instant as a time element's text in the zone, with the exact time as its tooltip.
  function when(ms, zone, opts) {
    if (ms === null || ms === undefined) return '';
    return h('time', { datetime: new Date(ms).toISOString(), title: new Date(ms).toISOString(), text: formatWhen(ms, zone, opts) });
  }

  function outcomeBadge(outcome) { return outcome ? UI.badge(outcome, outcomeKind(outcome)) : null; }

  // actionNode is an action's line with the provider's label and the project's chip where it names them.
  function actionNode(a, projects) {
    return h('span', { class: 'sched-action', title: actionSummary(a) }, actionParts(a).map(function (p) {
      if (typeof p === 'string') return p;
      if (p.provider) return UI.providerBadge(p.provider, PROVIDER_NAME[p.provider]);
      var pr = (projects && projects[p.project.id]) || p.project;
      return UI.projectChip(pr, { href: pr.id ? '#/projects/' + encodeURIComponent(pr.id) : null });
    }));
  }

  // runLinkNodes are the links of a run.
  function runLinkNodes(run) {
    return h('span', { class: 'run-links' }, runLinks(run).map(function (l, i) { return h('a', { class: 'mono', href: l.href, text: l.label }); }));
  }

  // formContext reads what the form offers: the machines and projects, the directory's addresses, and the managed
  // sessions, live and ended. The directory and the sessions are optional: a form without them takes typed values.
  function formContext() {
    return Promise.all([
      S.context(),
      API.directory().then(function (r) { return r; }, function () { return {}; }),
      API.sessions({ live: '0', kind: 'managed', limit: 1000 }).then(function (r) { return r.sessions || []; }, function () { return []; }),
    ]).then(function (r) { return { ctx: r[0], directory: r[1], sessions: r[2] }; });
  }

  // --- the form ---

  // timingControl is the "When" part of the form: Repeats (a cron expression) or Once (a date and time), the words and
  // the next times from the console's preview as it is typed (debounced), and the zone with a link to Settings.
  function timingControl(initial, zone) {
    counter += 1;
    var group = 'timing-mode-' + counter;
    var mode = initial.mode;
    var cron = h('input', { type: 'text', class: 'mono', placeholder: '30 22 * * 1-5', autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false', 'aria-label': 'Cron expression' });
    cron.value = initial.cron || '';
    var once = h('input', { type: 'datetime-local', step: '60', 'aria-label': 'Date and time' });
    once.value = initial.at || '';
    var out = h('div', { class: 'preview', 'aria-live': 'polite' });
    var cronBox = h('div', { class: 'timing-box' }, cron,
      h('span', { class: 'help', text: 'Minute, hour, day of month, month, day of week: * , - / and names such as mon or jan. @hourly, @daily, @weekly, @monthly and @yearly work too. No seconds.' }));
    var onceBox = h('div', { class: 'timing-box' }, once,
      h('span', { class: 'help', text: 'The date and time in the console’s zone, once. It must be in the future.' }));

    function radio(value, label) {
      var input = h('input', { type: 'radio', name: group, value: value, checked: mode === value });
      input.addEventListener('change', function () { if (input.checked) { mode = value; show(); ask(); } });
      return h('label', { class: 'seg-option' }, input, h('span', { text: label }));
    }
    function show() {
      cronBox.classList.toggle('hidden', mode !== 'cron');
      onceBox.classList.toggle('hidden', mode !== 'at');
    }

    var seq = 0, timer = null;
    function ask() {
      root.clearTimeout(timer);
      var body = mode === 'cron' ? { cron: cron.value.trim() } : { at: once.value };
      var mine = ++seq;
      if (!(body.cron || body.at)) { U.clear(out); return; }
      API.previewSchedule(body).then(function (r) {
        if (mine !== seq) return;
        var z = r.time_zone || zone;
        U.clear(out);
        out.appendChild(h('p', { class: 'preview-text' }, h('strong', { text: r.timing_text || '' })));
        var times = (r.next || []).map(toMs);
        if (times.length) {
          out.appendChild(h('p', { class: 'help', text: mode === 'cron' ? 'Next ' + times.length + ' in ' + z + ':' : 'Runs once, in ' + z + ':' }));
          out.appendChild(h('ol', { class: 'preview-times' }, times.map(function (t) { return h('li', null, formatWhen(t, z), ' ', h('span', { class: 'sub', text: '(in ' + (U.until(t) || 'now') + ')' })); })));
        }
      }, function (e) {
        if (mine !== seq) return;
        U.clear(out);
        out.appendChild(h('p', { class: 'form-error', role: 'alert', text: UI.messageOf(e) }));
      });
    }
    function soon() { root.clearTimeout(timer); timer = root.setTimeout(ask, 350); }
    cron.addEventListener('input', soon);
    once.addEventListener('input', soon);
    show();
    if (cron.value || once.value) root.setTimeout(ask, 0);

    var node = h('div', { class: 'timing' },
      h('div', { class: 'seg', role: 'radiogroup', 'aria-label': 'Timing' }, radio('cron', 'Repeats'), radio('at', 'Once')),
      cronBox, onceBox, out,
      h('p', { class: 'help' }, 'Times are in the console’s time zone, ', h('strong', { text: zone || 'not set' }), '. ',
        h('a', { href: '#/settings', text: 'Change it in Settings', onclick: closeDialog }), '.'));
    return { node: node, get: function () { return { mode: mode, cron: cron.value.trim(), at: once.value }; } };
  }

  // actionControl is the "What" part of the form: four tabs, each with its own fields. An edit shows the schedule's
  // kind only (the others are off): the kind cannot change. get() answers {kind, request()}; request() builds the
  // action's request and throws what the browser refuses, so that the form shows it instead of failing silently.
  function actionControl(o) {
    var existing = o.schedule ? o.schedule.action : null;
    var kind = existing ? existing.kind : 'send';
    var initial = existing ? requestFromAction(existing) : {};
    var ctx = o.ctx;
    counter += 1;
    var n = counter;
    var groups = {};
    var extra = {};

    // Send
    var addrList = h('datalist', { id: 'sched-addr-' + n }, addressChoices(o.directory).map(function (c) { return h('option', { value: c[0], label: c[1] }); }));
    groups.send = UI.fieldGroup([
      { name: 'to', label: 'Send to', mono: true, value: initial.to || '', placeholder: 'handle:codeatc-worker-3', list: 'sched-addr-' + n,
        help: 'A session’s handle, or coordinator:<project>. A handle is resolved when you save, so a later rename still reaches the same session.' },
      { name: 'message_kind', label: 'Kind', type: 'select', value: initial.message_kind || 'instruction', options: [['instruction', 'Instruction'], ['notice', 'Notice']] },
      { name: 'body', label: 'Message', type: 'textarea', rows: 6, value: initial.body || '', help: 'Plain text, at most 8 KiB, sent as your instruction. Do not put secrets in it.' },
    ]);
    groups.send.node.appendChild(addrList);

    // Launch: the launch form's own fields, a worker only (no role) and no stream, shape-checked when sent.
    var launchFields = S.launchFields(ctx, existing && existing.kind === 'launch' ? initial : {}, LAUNCH_FIELDS).map(function (f) { return Object.assign({}, f, { required: false }); });
    groups.launch = UI.fieldGroup(launchFields);

    // Coordinator
    var projects = ctx.projects.filter(function (p) { return !p.archived_at; });
    var cinit = existing && existing.kind === 'coordinator' ? initial : {};
    var promptMode = typeof cinit.prompt === 'string' ? (cinit.prompt === '' ? 'none' : 'custom') : 'default';
    var providerOf = function (slug) { return ((ctx.projects.filter(function (p) { return p.slug === slug; })[0]) || {}).coordinator_provider || ''; };
    var options = root.LabLaunch.optionsSection(providerOf(cinit.project || (projects[0] && projects[0].slug)), cinit);
    groups.coordinator = UI.fieldGroup([
      projects.length
        ? { name: 'project', label: 'Project', type: 'select', value: cinit.project, options: S.withOption(projects.map(function (p) { return [p.slug, p.name || p.slug]; }), cinit.project, cinit.project + ' (archived)') }
        : { name: 'project', label: 'Project (slug)', value: cinit.project || '', help: 'The project list is not available, so type the project’s slug.' },
      { name: 'prompt_mode', label: 'Opening prompt', type: 'select', value: promptMode, options: [
        ['default', 'The project’s custom opening prompt (else the console’s brief)'], ['none', 'None: start it without a prompt'], ['custom', 'My own prompt']] },
      { name: 'prompt', label: 'Prompt', type: 'textarea', rows: 5, value: cinit.prompt || '' },
      { name: 'if_running', label: 'If the coordinator is running', type: 'select', value: cinit.if_running || 'skip', options: [['skip', 'Skip the run'], ['send', 'Send it the prompt']],
        help: 'Sending puts the prompt to the running coordinator as your message (at most 64 KiB).' },
      options,
    ]);
    var promptBox = groups.coordinator.inputs.prompt.wrap;
    function showPrompt() { promptBox.classList.toggle('hidden', groups.coordinator.inputs.prompt_mode.node.value !== 'custom'); }
    groups.coordinator.inputs.prompt_mode.node.addEventListener('change', showPrompt);
    showPrompt();
    if (projects.length) groups.coordinator.inputs.project.node.addEventListener('change', function (e) { options.setProvider(providerOf(e.target.value)); });

    // Resume
    var rinit = existing && existing.kind === 'resume' ? initial : {};
    var lanes = sessionChoices(o.sessions);
    groups.resume = UI.fieldGroup([
      { name: 'lane', label: 'Session', mono: true, value: rinit.lane || '', placeholder: 'codeatc-worker-12', list: 'sched-lane-' + n,
        help: 'A managed session by its handle, live or ended. Its conversation is resumed with its own launch options.' },
      { name: 'prompt', label: 'Prompt', type: 'textarea', rows: 5, value: rinit.prompt || '', help: 'Blank: none; the conversation holds its task.' },
      { name: 'if_running', label: 'If the session is running', type: 'select', value: rinit.if_running || 'skip', options: [['skip', 'Skip the run'], ['send', 'Send it the prompt']],
        help: 'Sending puts the prompt to the running session as your message (at most 64 KiB).' },
    ]);
    groups.resume.node.appendChild(h('datalist', { id: 'sched-lane-' + n }, lanes.map(function (c) { return h('option', { value: c[0], label: c[1] }); })));
    var laneInfo = h('div', { class: 'lane-info', 'aria-live': 'polite' });
    groups.resume.inputs.lane.wrap.appendChild(laneInfo);
    var laneInput = groups.resume.inputs.lane.node;
    var storedLane = rinit.lane || '';
    function showLane() {
      U.clear(laneInfo);
      var text = laneInput.value.trim();
      if (!text) return;
      var s = findLane(o.sessions, text) || (text === storedLane && existing ? findLane(o.sessions, existing.lane_id) : null);
      if (!s) {
        laneInfo.appendChild(h('p', { class: 'help', text: text === storedLane && existing ? 'No managed session holds this handle now; the schedule keeps the session it was saved with.' : 'No managed session has this handle.' }));
        return;
      }
      var rows = LL.optionsFacts(s.launch_options).filter(function (r) { return r[1]; });
      laneInfo.appendChild(h('p', { class: 'help' }, (s.title || s.handle || shortId(s.lane_id)) + ' · ' + (s.machine_name || '') + ' · ' + String(s.state || '').replace(/_/g, ' ') + (s.provider ? ' · ' : ''),
        s.provider ? UI.providerBadge(s.provider, PROVIDER_NAME[s.provider]) : null));
      laneInfo.appendChild(h('div', { class: 'lane-options' }, h('strong', { class: 'help', text: 'Launch options, as the session last launched with them (relaunch it to change them)' }),
        rows.length ? UI.facts(rows) : h('p', { class: 'help', text: 'None.' })));
    }
    laneInput.addEventListener('input', showLane);
    showLane();

    var intros = {
      send: null,
      launch: 'Launches a worker, as the Launch form does. The console gives it its handle from the name; a name another session holds gets a suffix.',
      coordinator: 'Starts the project’s coordinator fresh; the console restarts it if it ends, at most 3 times an hour. The Resume tab resumes a conversation instead.',
      resume: 'Resumes an ended managed session’s conversation, or sends it the prompt while it runs.',
    };

    // The tabs.
    var tabs = {}, panels = {};
    var list = h('div', { class: 'sched-tabs', role: 'tablist', 'aria-label': 'What the schedule does' });
    var node = h('div', { class: 'action-tabs' }, list);
    function choose(k, focus) {
      kind = k;
      KINDS.forEach(function (kk) {
        var on = kk[0] === k;
        tabs[kk[0]].setAttribute('aria-selected', String(on));
        tabs[kk[0]].tabIndex = on ? 0 : -1;
        panels[kk[0]].classList.toggle('hidden', !on);
      });
      if (focus) tabs[k].focus();
    }
    KINDS.forEach(function (k) {
      tabs[k[0]] = h('button', { type: 'button', class: 'sched-tab', role: 'tab', id: 'sched-tab-' + n + '-' + k[0], 'aria-controls': 'sched-panel-' + n + '-' + k[0],
        disabled: !!existing && existing.kind !== k[0], text: k[1], onclick: function () { choose(k[0]); } });
      list.appendChild(tabs[k[0]]);
      panels[k[0]] = h('div', { class: 'sched-panel', role: 'tabpanel', id: 'sched-panel-' + n + '-' + k[0], 'aria-labelledby': 'sched-tab-' + n + '-' + k[0] },
        intros[k[0]] ? h('p', { class: 'help', text: intros[k[0]] }) : null, groups[k[0]].node);
      node.appendChild(panels[k[0]]);
    });
    list.addEventListener('keydown', function (e) {
      if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft') return;
      var open = KINDS.map(function (k) { return k[0]; }).filter(function (k) { return !tabs[k].disabled; });
      var at = open.indexOf(kind);
      if (at < 0) return;
      e.preventDefault();
      choose(open[(at + (e.key === 'ArrowRight' ? 1 : open.length - 1)) % open.length], true);
    });
    if (existing) node.insertBefore(h('p', { class: 'help', text: 'The kind of a schedule cannot change. Make a new schedule for another kind.' }), list.nextSibling);
    choose(kind);

    // request builds the chosen tab's action request; the checks of the whole draft run when it is sent.
    function request() {
      var v = groups[kind].values();
      if (kind === 'send') return { to: v.to.trim(), body: v.body, message_kind: v.message_kind };
      if (kind === 'launch') return S.launchRequest(v);
      if (kind === 'coordinator') {
        var r = { project: v.project.trim(), if_running: v.if_running };
        if (v.prompt_mode === 'custom') {
          if (!v.prompt.trim()) throw new Error('Write the prompt, or choose another opening prompt.');
          r.prompt = v.prompt;
        } else if (v.prompt_mode === 'none') {
          r.prompt = '';
        }
        return Object.assign(r, LL.optionsBody(v.options.dirs, v.options.markers, v.options.provider, false));
      }
      var res = { lane: v.lane.trim(), if_running: v.if_running };
      if (v.prompt.trim() !== '') res.prompt = v.prompt;
      return res;
    }
    return {
      node: node,
      get: function () { return { kind: kind, request: request }; },
      find: function (name) {
        var dot = name.indexOf('.');
        var g = groups[name.slice(0, dot)];
        return g ? g.find(name.slice(dot + 1)) : null;
      },
    };
  }

  // scheduleForm opens the form that creates a schedule, or edits the one in o.schedule (a bottom sheet on a phone). It
  // answers the saved schedule, or null when it was cancelled. o: {schedule, zone, ctx, directory, sessions}.
  function scheduleForm(o) {
    var s = o.schedule, edit = !!s, zone = o.zone;
    var timing = timingControl(s ? (s.cron ? { mode: 'cron', cron: s.cron, at: '' } : { mode: 'at', cron: '', at: onceValue(s.at, s.time_zone || zone) }) : { mode: 'cron', cron: '', at: '' }, s && s.time_zone || zone);
    var action = actionControl(o);
    return UI.form({
      title: edit ? 'Edit ' + s.name : 'New schedule',
      submit: edit ? 'Save' : 'Create',
      cls: 'schedule-form',
      fields: [
        { name: 'name', label: 'Name', mono: true, value: s ? s.name : '', placeholder: 'nightly-review', help: 'Lowercase letters, digits and hyphens, up to 64 characters.' },
        { name: 'timing', label: 'When', type: 'custom', node: timing.node, get: timing.get },
        { name: 'action', label: 'What', type: 'custom', node: action.node, get: action.get, find: action.find },
        edit ? null : { name: 'paused', label: 'Start paused', type: 'checkbox' },
      ].filter(Boolean),
      errorField: function (err, v) { return errorField(err, v.action.kind, v.timing.mode); },
      onSubmit: function (v) {
        var draft = { name: v.name.trim(), paused: !!v.paused, timing: v.timing, action: { kind: v.action.kind, request: v.action.request() } };
        if (!edit) return API.createSchedule(buildCreate(draft)).then(function (r) { return r.schedule; });
        var patch = buildPatch(s, draft, zone);
        if (!Object.keys(patch).length) return Promise.reject(new Error('Change something first.'));
        return API.updateSchedule(s.id, patch).then(function (r) { return r.schedule; });
      },
    }).then(function (saved) {
      if (saved && saved.id) UI.toast(edit ? 'Saved ' + saved.name + '.' : 'Created ' + saved.name + '.');
      return saved && saved.id ? saved : null;
    });
  }

  // openForm reads what the form offers, then opens it; a failed read is a toast.
  function openForm(schedule, zone) {
    return formContext().then(function (fc) { return scheduleForm({ schedule: schedule, zone: zone, ctx: fc.ctx, directory: fc.directory, sessions: fc.sessions }); }, function (e) { fail(e); return null; });
  }

  // --- the list ---

  // pauseSwitch is the switch of a row: on while the schedule runs, off while it is paused (a finished once-schedule has
  // nothing to pause).
  function pauseSwitch(s, onDone) {
    var state = scheduleState(s);
    var input = h('input', { type: 'checkbox', role: 'switch', checked: state === 'active', disabled: state === 'finished', 'aria-label': 'Active: ' + s.name, 'data-focus-key': 'sw-' + s.id });
    var label = h('label', { class: 'switch', title: state === 'paused' ? 'Resume ' + s.name : state === 'finished' ? 'Ran once' : 'Pause ' + s.name },
      input, h('span', { class: 'switch-track', 'aria-hidden': 'true' }), h('span', { class: 'switch-text', text: state === 'paused' ? 'Paused' : state === 'finished' ? 'Done' : 'Active' }));
    label.addEventListener('click', function (e) { e.stopPropagation(); });
    input.addEventListener('change', function () {
      var want = input.checked;
      input.disabled = true;
      (want ? API.resumeSchedule(s.id) : API.pauseSchedule(s.id)).then(function () { onDone(); }, function (e) {
        input.checked = !want;
        input.disabled = false;
        fail(e);
      });
    });
    return label;
  }

  function schedulesView(host) {
    var body = h('div', null, UI.loading());
    var note = h('p', { class: 'note' });
    var st = { schedules: [], zone: '', projects: {} };
    host.appendChild(h('div', { class: 'page-head' }, h('h1', { text: 'Schedules' }),
      h('button', { class: 'btn primary', type: 'button', text: 'New schedule', onclick: function () {
        openForm(null, st.zone).then(function (saved) { if (saved) { load(); } });
      } })));
    host.appendChild(note);
    host.appendChild(body);

    function lastCell(s) {
      if (!s.last_outcome) return h('span', { class: 'sub', text: 'never ran' });
      var reason = reasonText(s.last_reason);
      return h('span', { class: 'sched-last' }, outcomeBadge(s.last_outcome), reason ? ' ' + reason : '', ' ',
        h('span', { class: 'sub', text: U.ago(s.last_run_at) + ' ago' }));
    }

    function draw() {
      var restore = UI.captureState(host);
      U.clear(note);
      note.appendChild(document.createTextNode('Schedules run in the console’s time zone, '));
      note.appendChild(h('strong', { text: st.zone || 'not set' }));
      note.appendChild(document.createTextNode('. '));
      note.appendChild(UI.link('#/settings', 'Change it in Settings'));
      note.appendChild(document.createTextNode('.'));
      U.clear(body);
      body.appendChild(UI.table([
        { label: 'Schedule', cls: 'main', cell: function (s) {
          var t = timingLine(s, st.zone);
          return h('div', null, UI.link(pageHref(s.name), s.name, 'title-link'), h('div', { class: 'sub', text: t.text }), t.detail ? h('div', { class: 'sub mono', text: t.detail }) : null);
        } },
        { label: 'Switch', cls: 'switch-cell', cell: function (s) { return pauseSwitch(s, load); } },
        { label: 'Action', cls: 'action-cell', cell: function (s) { return actionNode(s.action, st.projects); } },
        { label: 'Next run', cls: 'meta labeled', cell: function (s) { return nextRunText(s, st.zone); } },
        { label: 'Last run', cls: 'meta labeled', cell: lastCell },
      ], st.schedules, { cls: 'schedule-rows', scrollKey: 'schedules', empty: 'No schedule yet. A schedule sends a prompt, launches a worker, starts a coordinator or resumes a session at set times.',
        onRow: function (s) { root.location.hash = pageHref(s.name); } }));
      restore();
    }

    function load() {
      return Promise.all([
        API.schedules(),
        API.projects().then(function (r) { return r.projects || []; }, function () { return []; }),
      ]).then(function (r) {
        st.schedules = r[0].schedules || [];
        st.zone = r[0].time_zone || '';
        st.projects = {};
        r[1].forEach(function (p) { st.projects[p.id] = p; });
        draw();
      }, function (e) { U.clear(body); body.appendChild(UI.errorBox(e)); });
    }
    load();
    return Live.watch({ types: ['schedule.'], every: 30000 }, load);
  }

  // --- a schedule's page ---

  function scheduleView(host, params) {
    var name = params.name;
    var head = h('div', { class: 'page-head' });
    var body = h('div', null, UI.loading());
    host.appendChild(head);
    host.appendChild(body);
    var st = { schedule: null, runs: [], next: '', older: false, projects: {} };

    function actions(s) {
      var state = scheduleState(s);
      return h('div', { class: 'btn-row wrap' },
        UI.action('button', { class: 'btn', type: 'button', text: 'Edit', onclick: function () {
          openForm(s, s.time_zone).then(function (saved) {
            if (!saved) return;
            if (saved.name !== name) root.location.hash = pageHref(saved.name); else load();
          });
        } }),
        state === 'finished' ? null : UI.action('button', { class: 'btn', type: 'button', text: s.paused ? 'Resume' : 'Pause', onclick: function () {
          UI.run(s.paused ? API.resumeSchedule(s.id) : API.pauseSchedule(s.id), s.paused ? 'Resumed.' : 'Paused.').then(function () { load(); });
        } }),
        UI.action('button', { class: 'btn', type: 'button', text: 'Run now', onclick: function () { runNow(s); } }),
        UI.action('button', { class: 'btn danger-text', type: 'button', text: 'Delete', onclick: function () { remove(s); } }));
    }

    // runNow asks, runs the schedule once outside its timing, and shows the run it made.
    function runNow(s) {
      UI.form({
        title: 'Run ' + s.name + ' now',
        submit: 'Run now',
        intro: 'Runs the schedule once, now, under the same checks as a firing (hands-off, a paused project, the limits). Its timing and its next run do not change.' + (s.paused ? ' It is paused; a run now works anyway.' : ''),
        onSubmit: function () { return API.runSchedule(s.id); },
      }).then(function (res) {
        if (!res || !res.run) return;
        var run = res.run;
        UI.notice('Run of ' + s.name, h('div', null,
          UI.facts([
            ['Outcome', outcomeBadge(run.outcome)], ['Reason', reasonText(run.reason)], ['Detail', run.detail],
            ['Ran', when(run.fired_at, s.time_zone, { seconds: true })],
            ['Made', runLinks(run).length ? runLinkNodes(run) : ''],
          ]))).then(load);
        load();
      });
    }

    function remove(s) {
      UI.form({
        title: 'Delete ' + s.name,
        danger: true,
        submit: 'Delete',
        intro: 'Deletes the schedule and its runs. A session or a message it made stays. This cannot be undone.',
        onSubmit: function () { return API.deleteSchedule(s.id); },
      }).then(function (res) { if (res) { UI.toast('Deleted ' + s.name + '.'); root.location.hash = '#/schedules'; } });
    }

    function runsTable(s) {
      var zone = s.time_zone;
      var table = UI.table([
        { label: 'Slot', cls: 'main', cell: function (r) { return when(r.due_at, zone); } },
        { label: 'Trigger', cell: function (r) { return triggerText(r.trigger); } },
        { label: 'Ran', cell: function (r) { return when(r.fired_at, zone, { seconds: true }); } },
        { label: 'Outcome', cell: function (r) { return outcomeBadge(r.outcome); } },
        { label: 'Reason', cell: function (r) {
          return r.reason || r.detail ? h('div', null, r.reason ? reasonText(r.reason) : null, r.detail ? h('div', { class: 'sub run-detail', text: r.detail }) : null) : '';
        } },
        { label: 'Made', cell: function (r) { return runLinks(r).length ? runLinkNodes(r) : ''; } },
      ], st.runs, { cls: 'run-rows', scrollKey: 'runs', empty: 'It has not run yet.' });
      var older = st.next ? h('button', { class: 'btn run-older', type: 'button', text: 'Older runs', onclick: function (e) {
        e.target.disabled = true;
        API.scheduleRuns(s.id, { limit: 20, cursor: st.next }).then(function (r) {
          st.runs = st.runs.concat(r.runs || []);
          st.next = r.next || '';
          st.older = true;
          draw();
        }, function (err) { e.target.disabled = false; fail(err); });
      } }) : null;
      return h('div', null, table, older);
    }

    function draw() {
      var s = st.schedule;
      var restore = UI.captureState(host);
      U.clear(head);
      U.clear(body);
      var state = scheduleState(s);
      head.appendChild(h('h1', null, s.name, ' ', state === 'paused' ? UI.badge('paused', 'warn') : state === 'finished' ? UI.badge('done', 'muted') : null));
      head.appendChild(actions(s));
      var t = timingLine(s, s.time_zone);
      body.appendChild(UI.panel('Schedule', UI.facts([
        ['Timing', t.text], [s.cron ? 'Expression' : 'Date', t.detail ? h('span', { class: 'mono', text: t.detail }) : ''], ['Time zone', s.time_zone],
        ['Next run', nextRunText(s, s.time_zone)], ['Last run', s.last_run_at ? h('span', null, when(s.last_run_at, s.time_zone), ' ', outcomeBadge(s.last_outcome)) : 'never ran'],
        ['Created', when(s.created_at, s.time_zone)], ['Changed', s.updated_at !== s.created_at ? when(s.updated_at, s.time_zone) : ''],
      ])));
      var dl = h('dl', { class: 'facts' });
      actionFacts(s.action).forEach(function (f) {
        dl.appendChild(h('dt', { text: f.label }));
        var value = f.block ? h('pre', { class: 'sched-text', text: f.value }) : f.href ? h('a', { href: f.href, class: f.mono ? 'mono' : null, text: f.value }) : h('span', { class: f.mono ? 'mono' : null, text: f.value });
        dl.appendChild(h('dd', null, value));
      });
      body.appendChild(UI.panel('Action: ' + actionSummary(s.action), dl));
      body.appendChild(UI.panel('Runs', runsTable(s)));
      restore();
    }

    function load() {
      return Promise.all([
        API.schedule(name),
        API.scheduleRuns(name, { limit: 20 }),
      ]).then(function (r) {
        st.schedule = r[0].schedule;
        // A fresh first page goes in front of the older pages the reader opened.
        var first = r[1].runs || [];
        st.runs = st.older ? mergeRuns(st.runs, first) : first;
        if (!st.older) st.next = r[1].next || '';
        draw();
      }, function (e) {
        U.clear(head);
        U.clear(body);
        head.appendChild(h('h1', { text: name }));
        body.appendChild(UI.errorBox(e));
        body.appendChild(h('p', null, UI.link('#/schedules', 'Back to the schedules')));
      });
    }
    load();
    return Live.watch({ types: ['schedule.'], every: 30000 }, load);
  }

  X.schedulesView = schedulesView;
  X.scheduleView = scheduleView;
  root.LabSchedules = X;
})(typeof window !== 'undefined' ? window : globalThis);
