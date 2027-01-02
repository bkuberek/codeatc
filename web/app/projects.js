// The projects (coordinators.md; data-model.md, "Projects"): the list, and one project's page with its coordinator,
// workers, repositories and their checkout paths, settings, pending approvals and switches. The calls are those of
// api.js (console-api.md, "Projects, approvals and switches").
(function (root) {
  'use strict';

  // --- the checkout dialog's logic, which node tests ---

  // machineHome is a machine's home directory, from the volumes of its last report: the absolute path of the one with
  // the home role (store.Machine.Home). Empty when the report names none.
  function machineHome(m) {
    var report = m && m.report;
    if (typeof report === 'string') { try { report = JSON.parse(report); } catch (e) { report = null; } }
    var volumes = (report && report.machine && report.machine.volumes) || [];
    for (var i = 0; i < volumes.length; i++) {
      var v = volumes[i];
      if ((v.roles || []).indexOf('home') >= 0 && typeof v.path === 'string' && v.path.charAt(0) === '/') return v.path.replace(/\/+$/, '') || '/';
    }
    return '';
  }

  // defaultCheckoutPath is where a repository is checked out on a machine with no path of its own:
  // ~/development/<owner>/<repo> from its URL (store.DefaultCheckoutPath), below the machine's home. Empty when the URL
  // names no owner and repository, or the machine's home is not known.
  function defaultCheckoutPath(repoURL, home) {
    var p = String(repoURL || '').trim();
    var scheme = p.indexOf('://');
    if (scheme >= 0) {
      var rest = p.slice(scheme + 3), slash = rest.indexOf('/');
      p = slash >= 0 ? rest.slice(slash) : '';
      p = p.split(/[?#]/)[0];
    } else if (p.lastIndexOf(':') >= 0) {
      p = p.slice(p.lastIndexOf(':') + 1);
    }
    p = p.replace(/^\/+|\/+$/g, '').replace(/\.git$/, '').replace(/\/+$/, '');
    var parts = p.split('/');
    if (parts.length < 2 || !parts[parts.length - 1] || !parts[parts.length - 2] || !home) return '';
    return home + '/development/' + parts[parts.length - 2] + '/' + parts[parts.length - 1];
  }

  // checkoutPrefill is what the checkout dialog shows for a machine: the path set for it, else blank with the path the
  // machine takes without one as the placeholder: the repository's resolved path there (r.machines), else the URL's
  // default below its home.
  function checkoutPrefill(r, machines, machineId) {
    var set = (r.checkouts || []).filter(function (c) { return c.machine_id === machineId; })[0];
    var m = (machines || []).filter(function (x) { return x.id === machineId; })[0];
    var resolved = (r.machines || []).filter(function (x) { return x.machine_id === machineId && !x.own; })[0];
    var def = (resolved && resolved.path) || defaultCheckoutPath(r.repo_url, machineHome(m));
    return { path: set ? set.path : '', placeholder: def || '/home/user/development/owner/repo' };
  }

  // checkoutMachine is the machine the dialog opens on: the first that has a path set, else the first.
  function checkoutMachine(r, machines) {
    var withPath = (machines || []).filter(function (m) { return (r.checkouts || []).some(function (c) { return c.machine_id === m.id; }); })[0];
    return (withPath || (machines || [])[0] || {}).id || '';
  }

  // DIGEST_CLASSES are the Digest classes of messaging.md, "Digest", with the words Settings shows for each.
  var DIGEST_CLASSES = [
    ['peer_notice', 'Notices from sessions'], ['launch_started', 'A queued launch started'],
    ['approval_granted', 'An approval granted'], ['cancellation', 'A queued launch cancelled'],
    ['confirmation', 'Confirmations of the console'], ['console_notice', 'Other notices of the console'],
  ];

  // economyPatch is the merge patch of the economy settings that the Economy group's values make: only the keys that
  // differ from the settings in effect, or null when none does. A blank number field is its default, sent as null,
  // which resets the key (Number('') would be 0, and 0 turns the hold off).
  function economyPatch(current, values, defaults) {
    var patch = {}, any = false;
    ['digest_hold_minutes', 'digest_max_items', 'coordinator_compact_above_tokens', 'reuse_below_tokens'].forEach(function (k) {
      if (values[k] === undefined) return;
      if (String(values[k] == null ? '' : values[k]).trim() === '') {
        if (defaults && Number(current[k]) !== Number(defaults[k])) { patch[k] = null; any = true; }
        return;
      }
      if (Number(values[k]) !== Number(current[k])) { patch[k] = Number(values[k]); any = true; }
    });
    var picked = DIGEST_CLASSES.map(function (c) { return c[0]; }).filter(function (c) { return values.digest_classes.indexOf(c) >= 0; });
    var was = DIGEST_CLASSES.map(function (c) { return c[0]; }).filter(function (c) { return (current.digest_classes || []).indexOf(c) >= 0; });
    if (picked.join(',') !== was.join(',')) { patch.digest_classes = picked; any = true; }
    return any ? patch : null;
  }

  // TIERS are the tiers of coordinators.md, "Tiers", with the words Settings shows for each; TIER_PROVIDERS the
  // providers each tier has an entry for.
  var TIERS = [
    ['light', 'Light', 'specified, local, checkable work'], ['standard', 'Standard', 'specified features and fixes'],
    ['deep', 'Deep', 'design, cross-cutting and risky work'], ['coordinator', 'Coordinator', 'the coordinator itself'],
  ];
  var TIER_PROVIDERS = [['claude', 'Claude'], ['codex', 'Codex']];

  // labelList reads a comma-separated list of labels: trimmed, without blanks or repeats.
  function labelList(text) {
    var out = [];
    String(text || '').split(',').forEach(function (l) { l = l.trim(); if (l && out.indexOf(l) < 0) out.push(l); });
    return out;
  }

  // riskLabels is the risk_labels map the two label lists make: deep for the first, standard (never light) for the
  // second; a label in both is deep.
  function riskLabels(deep, standard) {
    var out = {};
    labelList(standard).forEach(function (l) { out[l] = 'standard'; });
    labelList(deep).forEach(function (l) { out[l] = 'deep'; });
    return out;
  }

  function sameJSON(a, b) {
    function sorted(v) {
      if (Array.isArray(v)) return v.map(sorted);
      if (v && typeof v === 'object') { var o = {}; Object.keys(v).sort().forEach(function (k) { o[k] = sorted(v[k]); }); return o; }
      return v;
    }
    return JSON.stringify(sorted(a)) === JSON.stringify(sorted(b));
  }

  // tierCells is the tiers object a patch stores: only the cells (a tier's entry for a provider) that differ from the
  // defaults, so a later change of a default reaches every cell the owner left alone; null when none differs, which
  // resets the stored tiers to the defaults.
  function tierCells(tiers, defaults) {
    var out = {}, any = false;
    Object.keys(tiers || {}).forEach(function (t) {
      Object.keys(tiers[t] || {}).forEach(function (pr) {
        var e = tiers[t][pr] || {}, d = ((defaults || {})[t] || {})[pr] || {};
        if ((e.model || '') !== (d.model || '') || (e.effort || '') !== (d.effort || '')) {
          (out[t] = out[t] || {})[pr] = { model: e.model || '', effort: e.effort || '' };
          any = true;
        }
      });
    });
    return any ? out : null;
  }

  // tiersPatch is the merge patch of the tier settings that the Tiers group's values make: only the keys that differ
  // from the settings in effect, or null when none does. When a cell changed, tiers names every cell that differs from
  // the defaults (the merge patch replaces the key), never the cells the owner left at their default.
  function tiersPatch(current, values, defaults) {
    var patch = {}, any = false;
    function set(k, v) { patch[k] = v; any = true; }
    if (!sameJSON(values.tiers, current.tiers)) set('tiers', tierCells(values.tiers, defaults));
    ['tier_choice', 'default_tier'].forEach(function (k) { if (values[k] !== current[k]) set(k, values[k]); });
    if (!sameJSON(values.risk_labels, current.risk_labels || {})) set('risk_labels', values.risk_labels);
    if (!!values.bugs_first !== !!current.bugs_first) set('bugs_first', !!values.bugs_first);
    if ((values.bug_labels || []).join(',') !== (current.bug_labels || []).join(',')) set('bug_labels', values.bug_labels);
    return any ? patch : null;
  }

  // escalationPatch is the merge patch of the escalation settings (coordinators.md, "Escalation"): only the keys that
  // differ from the settings in effect, or null when none does; a blank rounds field takes the default back.
  function escalationPatch(current, values, defaults) {
    var patch = {}, any = false, k = 'escalate_after_review_rounds';
    if (values.escalation !== current.escalation) { patch.escalation = values.escalation; any = true; }
    if (String(values[k] == null ? '' : values[k]).trim() === '') {
      // A blank field saves its default, never 0.
      if (defaults && Number(current[k]) !== Number(defaults[k])) { patch[k] = null; any = true; }
    } else if (Number(values[k]) !== Number(current[k])) {
      patch.escalate_after_review_rounds = Number(values.escalate_after_review_rounds); any = true;
    }
    return any ? patch : null;
  }

  // reviewsPatch is the merge patch of the Reviews group (coordinators.md, "Review sizing"): review_sizing when it
  // differs from the setting in effect, or null.
  function reviewsPatch(current, values) {
    return !!values.review_sizing === !!current.review_sizing ? null : { review_sizing: !!values.review_sizing };
  }

  // GUARD_DEFAULTS are the budget guard's defaults (coordinators.md, "Budget guard"), for a console that sends none.
  var GUARD_DEFAULTS = { budget_guard: false, pace: true, pace_margin_pct: 10, soft_pct: 70, hard_pct: 90, provider_by_headroom: true, daily_spend_cap_usd: null };

  // guardPatch is the merge patch of the budget guard's settings that the Budget guard group's values make: only the
  // keys that differ from the settings in effect, or null when none does. An empty daily cap is no cap (null).
  function guardPatch(current, values) {
    var patch = {}, any = false;
    ['budget_guard', 'pace', 'provider_by_headroom'].forEach(function (k) {
      if (!!values[k] !== !!current[k]) { patch[k] = !!values[k]; any = true; }
    });
    ['pace_margin_pct', 'soft_pct', 'hard_pct'].forEach(function (k) {
      if (Number(values[k]) !== Number(current[k])) { patch[k] = Number(values[k]); any = true; }
    });
    var cap = String(values.daily_spend_cap_usd === null || values.daily_spend_cap_usd === undefined ? '' : values.daily_spend_cap_usd).trim();
    var was = current.daily_spend_cap_usd === null || current.daily_spend_cap_usd === undefined ? null : Number(current.daily_spend_cap_usd);
    var now = cap === '' ? null : Number(cap);
    if (now !== was) { patch.daily_spend_cap_usd = now; any = true; }
    return any ? patch : null;
  }

  // presetValues is every economy setting a preset fills (console-api.md, "Economy presets"): the defaults, with the
  // preset's values over them; a null value is the setting's default.
  function presetValues(preset, defaults) {
    var x = JSON.parse(JSON.stringify(defaults || {}));
    var e = (preset && preset.economy) || {};
    Object.keys(e).forEach(function (k) {
      if (e[k] !== null) x[k] = JSON.parse(JSON.stringify(e[k]));
      else if (!(k in x)) x[k] = null;
    });
    return x;
  }

  // presetDiffers says whether the Models and tiers panel's values (every group's, merged) differ from a preset's
  // settings, full as presetValues makes them, and idle, the idle stop field's value, from the preset's. The budget
  // guard's switch is not a preset's, so it never makes a difference.
  function presetDiffers(preset, full, v, idle) {
    var project = (preset && preset.project) || {};
    if (idle !== undefined && project.stop_idle_workers_after_minutes !== undefined && Number(idle) !== Number(project.stop_idle_workers_after_minutes)) return true;
    return !!(economyPatch(full, v, full) || tiersPatch(full, v) || escalationPatch(full, v, full) || reviewsPatch(full, v) ||
      guardPatch(Object.assign({}, full, { budget_guard: !!v.budget_guard }), v));
  }

  // presetStatus is the Presets group's status: the label of the preset the fields match, else the preset applied
  // last followed by ", edited", else Custom.
  function presetStatus(matched, applied, presets) {
    function label(name) {
      var p = (presets || []).filter(function (x) { return x.name === name; })[0];
      return p ? p.label : name;
    }
    if (matched) return label(matched);
    if (applied) return label(applied) + ', edited';
    return 'Custom';
  }

  // WORKER_CAP_CEILING is the project_worker_cap_max setting's default, for an answer that names no ceiling.
  var WORKER_CAP_CEILING = 20;

  function capCeiling(ceiling) { return typeof ceiling === 'number' && ceiling >= 1 ? ceiling : WORKER_CAP_CEILING; }

  // workerCapProblem says why Concurrent workers cannot be saved, or '' when it can (data-model.md, "Projects"): a
  // whole number from 0 to the ceiling, the project_worker_cap_max setting. The cap the project has already always
  // can: lowering the ceiling changes no project, so only a new value must fit.
  function workerCapProblem(value, stored, ceiling) {
    var c = capCeiling(ceiling), n = Number(value);
    if (String(value === null || value === undefined ? '' : value).trim() === '' || !Number.isInteger(n) || n < 0) return 'max_workers is a whole number from 0 to ' + c + '.';
    if (n === stored || n <= c) return '';
    return 'max_workers is at most ' + c + ', the project_worker_cap_max setting (Most workers a project may allow, in Settings).';
  }

  // workerCapHelp is the help of Concurrent workers: the ceiling, and that a cap above it stays until it is changed.
  function workerCapHelp(stored, ceiling) {
    var c = capCeiling(ceiling);
    var text = 'Workers of the project at a time, at most ' + c + ' (Settings: Most workers a project may allow).';
    if (typeof stored === 'number' && stored > c) text += ' ' + stored + ' is above that ceiling: it stays until you change it, and a new value must be at most ' + c + '.';
    return text;
  }

  function reviewPolicyText(policy) {
    return policy === 'reviewer_role' ? 'the project’s reviewer role (coordinator chooses when none is marked)'
      : policy === 'coordinator_chooses' ? 'a reviewer whose provider and model the coordinator chooses'
      : 'the other provider';
  }

  // settingsSignature is what the project Settings form shows, read from the project and the machines: a refresh whose
  // signature is unchanged leaves the form alone. It leaves out what changes without the form's showing it: the
  // coordinator's live state, and each machine's report (load, memory, last seen) apart from its home.
  function settingsSignature(project, machines) {
    var p = {};
    Object.keys(project || {}).sort().forEach(function (k) { if (k !== 'coordinator_state') p[k] = project[k]; });
    var rows = (machines || []).map(function (m) {
      return [m.id, m.name, m.status, m.allow_workers, machineHome(m)];
    });
    return JSON.stringify([p, rows]);
  }

  // projectResolver answers a function that reads a project until it resolves: found(project, reply) on the read's
  // answer, failed(error) on a 404 (final: it reads no more) or on any other failure (each call reads again). One read
  // at a time.
  function projectResolver(read, on) {
    var done = false, busy = false;
    return function () {
      if (done || busy) return Promise.resolve();
      busy = true;
      return read().then(function (r) {
        busy = false;
        if (done) return;
        done = true;
        on.found(r.project || r, r);
      }, function (e) {
        busy = false;
        if (done) return;
        if (e && e.status === 404) done = true;
        on.failed(e);
      });
    };
  }

  var X = { projectResolver: projectResolver, settingsSignature: settingsSignature, settingsPatch: settingsPatch, economyPatch: economyPatch, tiersPatch: tiersPatch, escalationPatch: escalationPatch, reviewsPatch: reviewsPatch, guardPatch: guardPatch, presetValues: presetValues, presetDiffers: presetDiffers, presetStatus: presetStatus, riskLabels: riskLabels, labelList: labelList, reviewPolicyText: reviewPolicyText, workerCapProblem: workerCapProblem, workerCapHelp: workerCapHelp, machineHome: machineHome, defaultCheckoutPath: defaultCheckoutPath, checkoutPrefill: checkoutPrefill, checkoutMachine: checkoutMachine };
  if (typeof module !== 'undefined' && module.exports) { module.exports = X; return; }

  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, Live = root.LabLive, S = root.LabSessions, LL = root.LabLaunch;
  var h = U.h;

  var AUTONOMY = [['manual', 'Manual: no coordinator, you launch'], ['supervised', 'Supervised: you approve each launch'], ['autonomous', 'Autonomous: launches within limits']];
  var AUTONOMY_KIND = { manual: 'muted', supervised: 'warn', autonomous: 'accent' };
  var MERGE = [['owner', 'You merge'], ['coordinator_after_review', 'The coordinator merges after an approving review']];
  var PROVIDER_NAME = { claude: 'Claude Code', codex: 'Codex' };

  function machineName(machines, id) { return (machines.filter(function (m) { return m.id === id; })[0] || {}).name || U.shortId(id); }

  // newCoordinatorText says what "Start a new coordinator" starts, from the project's settings for a new one.
  function newCoordinatorText(p, machines) {
    return (PROVIDER_NAME[p.coordinator_provider] || p.coordinator_provider) + newCoordinatorRest(p, machines);
  }
  function newCoordinatorRest(p, machines) {
    return (p.coordinator_model ? ' (' + p.coordinator_model + ')' : '') + ' on ' + (p.coordinator_machine_id ? machineName(machines, p.coordinator_machine_id) : 'the default machine');
  }

  // sessionChoice names a session the owner may make the coordinator: machine · title or name · provider · state, with
  // the provider as its label. href makes the machine and the title a link.
  function sessionChoice(s, href) {
    var name = s.machine_name + ' · ' + U.sessionName(s);
    return h('span', null, href ? UI.link(href, name) : name, ' · ', UI.providerBadge(s.provider, PROVIDER_NAME[s.provider]),
      ' · ' + String(s.state || '').replace(/_/g, ' '));
  }

  // confirmAdopt makes a session the coordinator. Sending it the coordinator brief is the owner's choice: off by
  // default, and the brief, rendered for where the session runs, can be edited before it goes.
  function confirmAdopt(p, s) {
    return API.projectBrief(p.id, s.lane_id).then(function (r) { return r.prompt || r.brief || ''; }, function () { return ''; }).then(function (brief) {
      var send = h('input', { type: 'checkbox', id: 'adopt-send-brief' });
      var text = h('textarea', { rows: 14, spellcheck: 'false', class: 'brief-text hidden', 'aria-label': 'Coordinator brief' });
      text.value = brief;
      send.addEventListener('change', function () { text.classList.toggle('hidden', !send.checked); if (send.checked) text.focus(); });
      var briefField = h('div', { class: 'adopt-brief' },
        h('div', { class: 'field check' }, send, h('label', { for: 'adopt-send-brief', text: 'Send it a brief as your message' })),
        h('span', { class: 'help', text: 'The project’s custom opening prompt from Settings, or the console’s brief when none is saved. Edit it before it is sent.' }),
        text);
      return UI.form({
        title: 'Make this session the coordinator',
        submit: 'Make coordinator',
        intro: h('div', null,
          h('p', { class: 'note' }, sessionChoice(s)),
          h('p', { class: 'note', text: 'It becomes the coordinator of ' + p.name + ' where it runs: coordinator:' + p.slug + ' reaches it, and its launches follow the project’s autonomy and limits. ' +
            'Nothing new is started, nothing is sent unless you choose to, and the console does not restart this session if it ends.' })),
        fields: [{ name: 'brief', label: '', type: 'custom', node: briefField, get: function () { return send.checked ? text.value.trim() : ''; } }],
        onSubmit: function (v) { return API.adoptCoordinator(p.id, s.lane_id, v.brief); },
      }).then(function (res) { if (res) UI.toast(U.sessionName(s) + ' is the coordinator of ' + p.slug + '.'); return res; });
    });
  }

  function confirmRelease(p, s) {
    return UI.form({
      title: 'Release the coordinator of ' + p.name,
      submit: 'Release',
      intro: U.sessionName(s) + ' stops being the coordinator and keeps running, ' + (s.kind === 'managed' ? 'as a worker' : 'as a session you drive') +
        '. The project has no coordinator until you choose or start one.',
      onSubmit: function () { return API.releaseCoordinator(p.id); },
    }).then(function (res) { if (res) UI.toast('Coordinator released.'); return res; });
  }

  // confirmStart starts or restarts the coordinator the console launches. Its opening prompt is the owner's choice:
  // the project's custom opening prompt (or the console's brief when none is saved), edited here, or nothing at all.
  function confirmStart(p, machines, restart) {
    var brief = API.projectBrief(p.id).then(function (r) { return r; }, function () { return { prompt: '' }; });
    // A restart reads the ended lane, to offer to resume its conversation (coordinators.md, "Opening prompts").
    var last = restart && p.coordinator_lane_id
      ? API.sessionDetail(p.coordinator_lane_id).then(function (d) { return d; }, function () { return null; })
      : Promise.resolve(null);
    return Promise.all([brief, last, API.settings()]).then(function (both) {
      var r = both[0], detail = both[1];
      var lane = detail ? detail.session : null;
      var provider = lane ? lane.provider : (p.coordinator_provider || 'claude');
      var model = lane ? (typeof lane.launch_model === 'string' ? lane.launch_model : (lane.model || '')) : p.coordinator_model;
      var effort = lane ? (lane.launch_effort || '') : p.coordinator_effort;
      var saveSettings = h('input', { type: 'checkbox', id: 'start-save-settings' });
      var providerControl;
      var providerField = { name: 'provider', label: 'Provider', type: 'select', value: provider, options: [['claude', 'Claude Code'], ['codex', 'Codex']],
        mount: function (form, control) { providerControl = control; } };
      function fixProvider() {
        if (!providerControl) return;
        providerControl.disabled = !!(resume && resume.checked);
        if (providerControl.disabled && lane) { providerControl.value = lane.provider; providerControl.dispatchEvent(new Event('change', { bubbles: true })); }
      }
      var send = h('input', { type: 'checkbox', id: 'start-send-prompt', checked: true });
      var text = h('textarea', { rows: 14, spellcheck: 'false', class: 'brief-text', 'aria-label': 'Opening prompt' });
      text.value = r.prompt || '';
      send.addEventListener('change', function () { text.classList.toggle('hidden', !send.checked); if (send.checked) text.focus(); });
      var resumeField = null, resume = null;
      if (restart) {
        var choice = LL.coordinatorResume(lane, detail ? detail.generations : [], p);
        resume = h('input', { type: 'checkbox', id: 'start-resume', checked: choice.checked, disabled: !choice.possible });
        var brought = text.value;
        var notice = LL.resumeNotice(((lane && lane.generation) || 0) + 1, lane ? lane.end_reason : '');
        var useResume = function () {
          text.value = resume.checked ? notice : brought;
          send.checked = true;
          text.classList.remove('hidden');
        };
        resume.addEventListener('change', useResume);
        resume.addEventListener('change', fixProvider);
        if (choice.checked) useResume();
        resumeField = h('div', { class: 'field check' }, resume, h('label', { for: 'start-resume', text: 'Resume the last conversation' }),
          h('span', { class: 'help', text: choice.possible
            ? 'Continues the coordinator’s conversation on its machine, with its provider.' + (choice.contextPct !== null ? ' The last generation used ' + Math.round(choice.contextPct) + '% of its context.' : '')
            : 'Not possible: ' + choice.reason + '.' }));
      }
      var promptField = h('div', { class: 'adopt-brief' },
        h('div', { class: 'field check' }, send, h('label', { for: 'start-send-prompt', text: 'Send it an opening prompt' })),
        h('span', { class: 'help', text: (r.custom ? 'The project’s custom opening prompt, replacing the brief. The goal and rules are not sent.' : 'The console’s coordinator brief, rendered from the project’s settings.') +
          ' Edits here apply to this start only; restarts after a crash send the same prompt.' }),
        text);
      return UI.form({
        title: (restart ? 'Restart the coordinator of ' : 'Start a new coordinator for ') + p.name,
        submit: restart ? 'Restart' : 'Start',
        intro: restart
          ? 'Starts the next generation with the launch settings below, or a new session when the provider or machine changes.'
          : 'Starts a coordinator with the launch settings below in the home repository. The console restarts it if it ends, up to 3 times an hour.',
        fields: [
          providerField, LL.modelField(provider, model), LL.effortField(provider, effort),
          { name: 'save_settings', label: '', type: 'custom', node: h('div', { class: 'field check' }, saveSettings, h('label', { for: 'start-save-settings', text: 'Save as the project’s settings for a new coordinator' })), get: function () { return saveSettings.checked; }, mount: fixProvider },
          { name: 'name', label: 'Session name', placeholder: p.slug + '-coordinator',
            help: 'Claude Code shows it, and Remote Control uses it. Blank: ' + (restart ? 'the name it had.' : p.slug + '-coordinator-<lane>.') },
          { name: 'directory', label: 'Working directory', placeholder: LL.coordinatorDirectory(p, machines, both[2].settings, lane, function (repo, machine) { return defaultCheckoutPath(repo.repo_url, machineHome(machine)); }),
            help: restart ? 'An absolute path on the coordinator’s machine, used as it is. Blank: where it ran last.' : 'An absolute path on the coordinator’s machine, used as it is. Blank: the home repository’s checkout.' },
          resumeField ? { name: 'resume', label: '', type: 'custom', node: resumeField, get: function () { return resume.checked && !resume.disabled; } } : null,
          { name: 'prompt', label: '', type: 'custom', node: promptField, get: function () { return send.checked ? text.value.trim() : ''; } },
          LL.optionsSection(provider, lane ? lane.launch_options : null),
        ].filter(Boolean),
        onSubmit: function (v) {
          var provider = v.resume && lane ? lane.provider : v.provider;
          var extra = LL.optionsBody(v.options.dirs, v.options.markers, provider, !!restart);
          if (v.resume) extra.resume = true;
          extra.provider = provider; extra.model = v.model.trim(); extra.effort = v.effort;
          // A machine safety that blocks it is named in a dialog, with "Start anyway" (terminal.md, "Owner override").
          return root.LabOverride.attempt(function (override) {
            return API.restartCoordinator(p.id, v.prompt, v.directory.trim(), v.name.trim(), extra, override).then(function (result) {
              if (!v.save_settings) return result;
              return API.updateProject(p.id, { coordinator_provider: provider, coordinator_model: extra.model, coordinator_effort: extra.effort }).then(function () { return result; });
            });
          }, function (desc) { return root.LabOverride.ask(desc, restart ? 'Restart anyway' : 'Start anyway'); }, restart ? 'restart it' : 'start it');
        },
      }).then(function (res) { if (res) UI.toast('Coordinator requested.'); return res; });
    });
  }

  // LAUNCH_FAILURE_CAUSE says, per code of coordinator_launch_failure, why the coordinator could not start on its
  // machine. A code it lacks gets the generic sentence with the code.
  var LAUNCH_FAILURE_CAUSE = {
    checkout_missing: 'its directory does not exist on ',
    cli_missing: 'the provider’s CLI is not installed on ',
    not_logged_in: 'the provider is not signed in on ',
    tmux_missing: 'tmux is not installed on ',
    spawn_failed: 'the session could not be started on ',
    worktree_failed: 'its worktree could not be created on ',
    launch_expired: 'no machine took the launch in time; ',
  };
  // PERMANENT_LAUNCH_FAILURE are the codes the console does not retry: the owner fixes the cause and restarts.
  var PERMANENT_LAUNCH_FAILURE = { checkout_missing: true, cli_missing: true, not_logged_in: true, tmux_missing: true, spawn_failed: true, worktree_failed: true };

  // coordinatorMachine names the machine the coordinator's launch failed on: the failure's, else the one Settings
  // name, else the lane's.
  function coordinatorMachine(p, f, sessions, machines) {
    if (f.machine) return f.machine;
    var fm = f.machine_id ? machines.filter(function (x) { return x.id === f.machine_id; })[0] : null;
    if (fm) return fm.name;
    if (p.coordinator_machine) return p.coordinator_machine;
    var lane = sessions.filter(function (s) { return s.lane_id === p.coordinator_lane_id; })[0];
    if (lane && lane.machine_name) return lane.machine_name;
    var m = machines.filter(function (x) { return x.id === p.coordinator_machine_id; })[0];
    return m ? m.name : 'its machine';
  }

  // launchFailure says why the coordinator the console launched could not start, with the detail atcd gave as
  // text and when it happened.
  function launchFailure(p, f, sessions, machines) {
    var cause = Object.prototype.hasOwnProperty.call(LAUNCH_FAILURE_CAUSE, f.code) ? LAUNCH_FAILURE_CAUSE[f.code] : '';
    var machine = coordinatorMachine(p, f, sessions, machines);
    var sentence = !cause ? 'The coordinator could not start (' + (f.code || 'unknown') + ').'
      : 'The coordinator could not start: ' + cause + machine + (f.code === 'launch_expired' ? ' may be offline.' : '.');
    return h('div', { class: 'launch-failure' },
      h('p', { text: sentence }),
      f.detail ? h('pre', { class: 'failure-detail', text: f.detail }) : null,
      f.at ? h('p', { class: 'sub', text: U.clock(f.at) }) : null);
  }

  // coordinatorPanel is the coordinator's card in the Roles panel (roles.js): the project's coordinator with what the
  // owner can do with it. With none, it lists the project's live sessions to make one the coordinator, and offers to
  // start a new one; nothing starts by itself.
  function coordinatorPanel(p, sessions, machines, reload) {
    function after(promise) { return promise.then(function (res) { if (res) reload(); }); }
    var current = sessions.filter(function (s) { return s.lane_id === p.coordinator_lane_id; })[0];
    if (current) {
      return h('div', null,
        UI.facts([
          ['Session', UI.link(U.sessionHref(current), U.sessionName(current))],
          ['Machine', current.machine_name], ['Provider', UI.providerBadge(current.provider, PROVIDER_NAME[current.provider])],
          ['State', UI.stateBadge(current.state)], ['Address', 'coordinator:' + p.slug],
        ]),
        h('p', { class: 'note', text: p.coordinator_adopted
          ? 'You made this session the coordinator. The console does not restart it if it ends.'
          : 'The console launched it, and restarts it if it ends, up to 3 times an hour.' }),
        h('div', { class: 'btn-row wrap' },
          UI.action('button', { class: 'btn', type: 'button', text: 'Message', onclick: function () { S.messageDialog('coordinator:' + p.slug, 'the coordinator of ' + p.slug); } }),
          h('button', { class: 'btn', type: 'button', text: 'Release', onclick: function () { after(confirmRelease(p, current)); } }),
          p.coordinator_adopted ? null : UI.action('button', { class: 'btn danger-text', type: 'button', text: 'Stop', onclick: function () { after(S.stopDialog(current)); } })));
    }
    var content = h('div');
    var ended = p.coordinator_lane_id && !p.coordinator_adopted && p.coordinator_state === 'ended';
    var failure = ended ? p.coordinator_launch_failure : null;
    if (ended) {
      content.appendChild(h('p', { class: 'note' }, 'The coordinator the console launched (', UI.link('#/sessions/' + p.coordinator_lane_id, U.shortId(p.coordinator_lane_id)), ') ended.'));
    }
    if (failure) content.appendChild(launchFailure(p, failure, sessions, machines));
    if (p.autonomy === 'manual') {
      content.appendChild(h('p', { class: 'note', text: 'At the manual level the project has no coordinator. Set its autonomy to supervised or autonomous in Settings to give it one.' }));
      return content;
    }
    var candidates = sessions.filter(function (s) { return s.state !== 'pending' && s.state !== 'ended'; });
    if (candidates.length) {
      content.appendChild(h('p', { class: 'note', text: 'No coordinator. Make one of the project’s live sessions the coordinator, or start a new one.' }));
      content.appendChild(UI.table([
        { label: 'Session', cls: 'main', cell: function (s) { return h('div', null, sessionChoice(s, U.sessionHref(s)), s.role !== 'driven' ? h('div', { class: 'sub', text: s.role }) : null); } },
        { label: '', cls: 'row-actions', cell: function (s) {
          return h('div', { class: 'btn-row' }, h('button', { class: 'btn small', type: 'button', text: 'Make coordinator', onclick: function () { after(confirmAdopt(p, s)); } }));
        } },
      ], U.sortSessions(candidates), { cls: 'adopt-list' }));
    } else {
      content.appendChild(h('p', { class: 'note', text: 'No coordinator, and no live session in the project to make one. Start a new one, or open a session in the project first.' }));
    }
    content.appendChild(h('div', { class: 'btn-row wrap' },
      h('button', {
        class: candidates.length ? 'btn' : 'btn primary', type: 'button', text: ended ? 'Restart the coordinator' : 'Start a new coordinator',
        onclick: function () { after(confirmStart(p, machines, ended)); },
      }),
      failure && PERMANENT_LAUNCH_FAILURE[failure.code] === true ? h('span', { class: 'note', text: 'The console will not retry it. Fix the cause, then restart it.' }) : null));
    content.appendChild(h('p', { class: 'note', text: p.coordinator_provider
      ? 'A new coordinator is ' + newCoordinatorText(p, machines) + ', as Settings say.'
      : 'Choose the provider of a new coordinator in Settings to start one.' }));
    return content;
  }

  function createDialog() {
    return UI.form({
      title: 'New project',
      submit: 'Create',
      fields: [
        { name: 'slug', label: 'Slug', required: true, placeholder: 'ropeshift', help: 'Lowercase letters, digits and hyphens. Addresses use it: coordinator:<slug>.' },
        { name: 'name', label: 'Name', required: true },
        { name: 'repo_url', label: 'First repository URL', placeholder: 'git@github.com:owner/repo.git', help: 'Optional. It becomes the home repository, where the coordinator runs; add more in project Settings.' },
        { name: 'default_branch', label: 'Its default branch', value: 'main' },
      ],
      onSubmit: function (v) {
        var req = { slug: v.slug.trim(), name: v.name.trim() };
        if (v.repo_url.trim()) req.repositories = [{ repo_url: v.repo_url.trim(), default_branch: v.default_branch.trim() || 'main' }];
        return API.createProject(req);
      },
    });
  }

  // repositoryDialog adds a repository to a project, or edits one (r). A slug never changes once made.
  function repositoryDialog(p, r) {
    var fields = (r ? [] : [{ name: 'slug', label: 'Slug', placeholder: 'from the URL', help: 'Lowercase letters, digits and hyphens. Launches name the repository by it.' }]).concat([
      { name: 'repo_url', label: 'Repository URL', required: true, value: r ? r.repo_url : '', placeholder: 'git@github.com:owner/repo.git' },
      { name: 'name', label: 'Name', value: r ? r.name : '', placeholder: 'the slug' },
      { name: 'default_branch', label: 'Default branch', value: r ? r.default_branch : 'main' },
    ]);
    return UI.form({
      title: r ? 'Edit ' + r.slug : 'Add a repository to ' + p.name,
      submit: r ? 'Save' : 'Add',
      fields: fields,
      onSubmit: function (v) {
        var body = {};
        fields.forEach(function (f) {
          var now = v[f.name].trim();
          if (now !== '' && (!r || now !== String(f.value))) body[f.name] = now;
        });
        if (!r) return API.addRepository(p.id, body);
        if (!Object.keys(body).length) return true;
        return API.updateRepository(p.id, r.id, body);
      },
    });
  }

  // checkoutDialog sets where a repository is checked out on a machine; a blank path brings back the default.
  // It opens on the first machine with a path set, shows that path, and fills the path again when the machine changes;
  // the placeholder is the default path on the chosen machine.
  function checkoutDialog(p, r, machines) {
    var machine = checkoutMachine(r, machines);
    var first = checkoutPrefill(r, machines, machine);
    var path = h('input', { type: 'text', 'aria-label': 'Path', placeholder: first.placeholder, autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false' });
    path.value = first.path;
    return UI.form({
      title: 'Checkout of ' + r.slug,
      submit: 'Save',
      fields: [
        { name: 'machine', label: 'Machine', type: 'select', required: true, value: machine, options: machines.map(function (m) { return [m.id, m.name]; }) },
        {
          name: 'path', label: 'Path', type: 'custom', node: path, get: function () { return path.value; },
          help: 'An absolute path, for this machine only. Blank: the path for every machine.',
          mount: function (form) {
            form.addEventListener('change', function (e) {
              if (!e.target || e.target.name !== 'machine') return;
              var next = checkoutPrefill(r, machines, e.target.value);
              path.value = next.path;
              path.placeholder = next.placeholder;
            });
          },
        },
      ],
      onSubmit: function (v) {
        var path = v.path.trim();
        return path ? API.setCheckout(p.id, r.id, v.machine, path) : API.removeCheckout(p.id, r.id, v.machine);
      },
    });
  }

  function confirmRemoveRepository(p, r) {
    return UI.form({
      title: 'Remove ' + r.slug + ' from ' + p.name,
      danger: true,
      submit: 'Remove',
      intro: 'New launches can no longer name it; sessions running in it go on.' + (r.home ? ' Another repository becomes the home.' : ''),
      onSubmit: function () { return API.removeRepository(p.id, r.id); },
    });
  }

  function repositoriesPanel(p, machines, reload, openFiles) {
    var add = UI.action('button', { class: 'btn small', type: 'button', text: 'Add repository', onclick: function () { repositoryDialog(p).then(function (res) { if (res) reload(); }); } });
    return UI.panel('Repositories', h('div', null, UI.table([
      { label: 'Repository', cls: 'main', cell: function (r) {
        return h('div', null, h('span', { text: r.name + ' ' }), r.home ? UI.badge('home', 'accent') : null, h('div', { class: 'sub', text: r.slug + ' · ' + r.repo_url }));
      } },
      { label: 'Default branch', cell: function (r) { return r.default_branch; } },
      { label: '', cell: function (r) {
        return h('div', { class: 'btn-row wrap' },
          UI.action('button', { class: 'btn small', type: 'button', text: 'Edit', onclick: function () { repositoryDialog(p, r).then(function (res) { if (res) reload(); }); } }),
          h('button', { class: 'btn small', type: 'button', text: 'Path for every machine', onclick: function () { root.LabCheckouts.pathDialog(p, r).then(function (res) { if (res) reload(); }); } }),
          h('button', { class: 'btn small', type: 'button', text: 'Path on one machine', onclick: function () { checkoutDialog(p, r, machines).then(function (res) { if (res) reload(); }); } }),
          r.home ? null : h('button', { class: 'btn small', type: 'button', text: 'Make home', onclick: function () { UI.run(API.updateRepository(p.id, r.id, { home: true }), r.slug + ' is the home repository.').then(reload); } }),
          UI.action('button', { class: 'btn small danger-text', type: 'button', text: 'Remove', onclick: function () { confirmRemoveRepository(p, r).then(function (res) { if (res) reload(); }); } }));
      } },
    ], p.repositories || [], { empty: 'No repository yet. Add one to launch work into the project.' }), checkoutGroups(p, reload, openFiles)), add);
  }

  // checkoutGroups is where each repository is on each machine, below the repositories (console-api.md, "Checkouts in
  // the UI"): full width, so long paths wrap instead of crowding a table's column.
  function checkoutGroups(p, reload, openFiles) {
    var repos = p.repositories || [];
    if (!repos.length) return null;
    return h('div', { class: 'checkout-groups' }, repos.map(function (r) {
      var browse = openFiles ? UI.action('button', { class: 'link-btn', type: 'button', text: 'Browse', 'aria-label': 'Browse ' + r.slug,
        onclick: function () { openFiles({ machine: '', root: r.slug, path: '' }); } }) : null;
      return h('section', { class: 'checkout-group', 'data-repository': r.slug },
        h('div', { class: 'checkout-group-head' }, h('h3', { text: 'Checkouts of ' + r.slug }), browse),
        root.LabCheckouts.repositoryMachines(p, r, reload));
    }));
  }

  // A custom opening prompt replaces the rendered brief in full.
  function coordinatorPromptField(p) {
    var text = h('textarea', { rows: 12, spellcheck: 'false', class: 'brief-text', 'aria-label': 'Custom opening prompt (replaces the brief)', 'aria-describedby': 'custom-opening-prompt-warning', placeholder: 'Blank: the console’s coordinator brief' });
    text.value = p.coordinator_prompt || '';
    var load = h('button', { class: 'btn small', type: 'button', text: 'Start from the console’s brief', onclick: function () {
      if (text.value.trim() && !root.confirm('Replace the text with the console’s brief?')) return;
      API.projectBrief(p.id).then(function (r) { text.value = r.brief || ''; text.dispatchEvent(new Event('input', { bubbles: true })); text.focus(); }, function () { UI.toast('The brief could not be loaded.'); });
    } });
    return {
      name: 'coordinator_prompt', label: 'Custom opening prompt (replaces the brief)', type: 'custom', value: p.coordinator_prompt || '',
      node: h('div', { class: 'adopt-brief' }, text,
        h('span', { id: 'custom-opening-prompt-warning', class: 'help', text: 'Warning: setting this sends your text instead of the brief. The goal and rules are not sent. Leave blank to send the brief from the project’s settings.' }),
        h('div', { class: 'btn-row' }, load)),
      get: function () { return text.value; },
    };
  }

  // allowedMachinesField is the machines the project's coordinator may launch workers on. Each one must also take
  // workers (its machine page), and the limits apply on it.
  function allowedMachinesField(p, machines) {
    var allowed = p.allowed_machine_ids || [];
    var boxes = machines.filter(function (m) { return m.status !== 'revoked'; }).map(function (m) {
      var box = h('input', { type: 'checkbox', id: 'allow-' + m.id, value: m.id, checked: allowed.indexOf(m.id) >= 0 });
      return { box: box, node: h('div', { class: 'field check' }, box, h('label', { for: 'allow-' + m.id, text: m.name + (m.allow_workers ? '' : ' (does not take workers yet: turn it on on the machine’s page)') })) };
    });
    return {
      name: 'allowed_machine_ids', label: 'Machines for workers', type: 'custom', list: true, value: allowed,
      node: h('div', { class: 'adopt-brief' }, boxes.map(function (b) { return b.node; }),
        h('span', { class: 'help', text: 'The machines the coordinator may launch workers on. None ticked: it launches none.' })),
      get: function () { return boxes.filter(function (b) { return b.box.checked; }).map(function (b) { return b.box.value; }); },
    };
  }

  function toolField(p, name, label, tool, refLabel) {
    var kind = name + '_kind', ref = name + '_ref';
    var select = h('select', { name: kind, 'aria-label': label },
      h('option', { value: 'none', text: 'None' }),
      h('option', { value: tool.toLowerCase(), text: tool }));
    select.value = p[kind] || 'none';
    var input = h('input', { name: ref, 'aria-label': refLabel, placeholder: name === 'memory' ? p.slug : '' });
    input.value = p[ref] || '';
    var reference = h('label', null, refLabel, input);
    function showReference() { reference.classList.toggle('hidden', select.value === 'none'); }
    select.addEventListener('change', showReference);
    showReference();
    return {
      name: kind, label: label, type: 'custom', node: h('div', null, select, reference),
      get: function () { return select.value; },
      update: function (patch) {
        if (select.value !== p[kind]) patch[kind] = select.value;
        if (select.value !== 'none' && (patch[kind] || input.value.trim() !== p[ref])) patch[ref] = input.value.trim();
      },
    };
  }

  // trackerField is the Tracker section of Settings (work.md, "Settings"): the kind, its reference and settings, the
  // tracker machine, the owner's state mappings, and Test connection, which reads the dialog's values once on that
  // machine without saving them.
  // Each API tracker supplies {node, ref(), config()} in its own field group.
  function githubTrackerFields(p) {
    var config = p.tracker_kind === 'github' ? (p.tracker_config || {}) : {};
    var repository = h('input', { 'aria-label': 'GitHub repository or project', placeholder: 'example/repo', value: p.tracker_kind === 'github' ? (p.tracker_ref || '') : '' });
    var project = h('input', { 'aria-label': 'GitHub project', placeholder: 'orgs/example/projects/1', value: config.project || '' });
    var tokenFile = h('input', { 'aria-label': 'GitHub token file', placeholder: '/home/user/.config/atcd/trackers/github.toml', value: config.token_file || '' });
    return {
      node: h('div', { class: 'tracker-github' },
        h('label', null, 'Repository or project', repository), h('label', null, 'Optional Projects v2 reference', project),
        h('label', null, 'Credential file on the tracker machine', tokenFile),
        h('p', { class: 'help', text: 'Reads GitHub from the tracker machine while you look, once a minute. Uses its logged-in gh first, otherwise a private read-only credential file. The console holds no token. API base: https://api.github.com.' })),
      ref: function () { return repository.value.trim(); },
      config: function () {
        var out = {};
        if (project.value.trim()) out.project = project.value.trim();
        if (tokenFile.value.trim()) out.token_file = tokenFile.value.trim();
        if (config.url) out.url = config.url;
        return out;
      },
    };
  }

  function gitlabTrackerFields(p) {
    var active = p.tracker_kind === 'gitlab';
    var config = active ? (p.tracker_config || {}) : {};
    var project = h('input', { 'aria-label': 'GitLab project', placeholder: 'example/repo', value: active ? (p.tracker_ref || '') : '' });
    var url = h('input', { 'aria-label': 'GitLab API base', placeholder: 'https://gitlab.com/api/v4', value: config.url || '' });
    var board = h('input', { 'aria-label': 'GitLab board', placeholder: '1', value: config.board || '' });
    var tokenFile = h('input', { 'aria-label': 'GitLab token file', placeholder: '/home/user/.config/atcd/trackers/gitlab.toml', value: config.token_file || '' });
    return {
      node: h('div', { class: 'tracker-gitlab' },
        h('label', null, 'Project path (subgroups allowed)', project), h('label', null, 'HTTPS API base', url),
        h('label', null, 'Optional board ID for label states', board), h('label', null, 'Credential file on the tracker machine', tokenFile),
        h('p', { class: 'help', text: 'Reads GitLab from the tracker machine while you look, once a minute. Use a private credential file with kind gitlab, the exact API base, and a read_api token. The console holds no token. Board label lists supply states for all project issues; board filters do not narrow the list.' })),
      ref: function () { return project.value.trim(); },
      config: function () {
        var out = {};
        if (url.value.trim()) out.url = url.value.trim();
        if (board.value.trim()) out.board = board.value.trim();
        if (tokenFile.value.trim()) out.token_file = tokenFile.value.trim();
        return out;
      },
    };
  }

  function apiTrackerFields(p) {
    return { github: githubTrackerFields(p), linear: linearTrackerFields(p), youtrack: youtrackTrackerFields(p), jira: jiraTrackerFields(p), gitlab: gitlabTrackerFields(p) };
  }

  function linearTrackerFields(p) {
    var config = p.tracker_kind === 'linear' ? (p.tracker_config || {}) : {};
    var team = h('input', { 'aria-label': 'Linear team key', placeholder: 'ENG' });
    team.value = p.tracker_kind === 'linear' ? (p.tracker_ref || '') : '';
    var scope = h('select', { 'aria-label': 'Linear scope' }, h('option', {value:'',text:'Team'}), h('option', {value:'mine',text:'My projects (lead or member, across teams)'}));
    scope.value = config.scope || '';
    var projects = h('input', { 'aria-label': 'Linear project UUIDs', placeholder:'Comma-separated UUIDs (optional)' }); projects.value = (config.projects || []).join(', ');
    var assigned = h('input', {type:'checkbox', id:'linear-assigned-to-me', 'aria-label':'Linear issues assigned to me'}); assigned.checked = !!config.assigned_to_me;
    var project = h('input', { 'aria-label': 'Linear project UUID (optional)', placeholder: 'Optional single UUID (legacy filter)' });
    project.value = config.project || '';
    var tokenFile = h('input', { 'aria-label': 'Linear key file on tracker machine', placeholder: '/home/user/.config/atcd/trackers/linear.toml', class: 'mono' });
    tokenFile.value = config.token_file || '';
    return {
      node: h('div', { class: 'tracker-linear' }, h('label', null, 'Scope', scope), h('label', null, 'Team key (optional for My projects or project UUIDs)', team), h('label', null, 'Project UUIDs', projects), h('div', {class:'field check'}, assigned, h('label', {for:'linear-assigned-to-me', text:'Only issues assigned to me'})), h('label', null, 'Project UUID (optional)', project),
        h('label', null, 'Read-only key file on the tracker machine', tokenFile),
        h('p', { class: 'help', text: 'While you view Work, the tracker machine connects to api.linear.app. Create a Linear personal API key with only Read permission. Store it in a mode 0600 TOML file with kind, url, and token; credentials stay on that machine. Incoming blockers prevent readiness.' })),
      ref: function () { return team.value.trim(); },
      config: function () { var out = { token_file: tokenFile.value.trim() }; if (scope.value) out.scope = scope.value; if (projects.value.trim()) out.projects = projects.value.split(',').map(function(id){return id.trim();}).filter(Boolean); if (assigned.checked) out.assigned_to_me = true; if (project.value.trim()) out.project = project.value.trim(); if (config.url) out.url = config.url; return out; },
    };
  }

  function youtrackTrackerFields(p) {
    var config = p.tracker_kind === 'youtrack' ? (p.tracker_config || {}) : {};
    var project = h('input', { 'aria-label': 'YouTrack project', placeholder: 'PRJ', value: p.tracker_kind === 'youtrack' ? (p.tracker_ref || '') : '' });
    var url = h('input', { 'aria-label': 'YouTrack instance URL', type: 'url', placeholder: 'https://tracker.example.com', value: config.url || '' });
    var tokenFile = h('input', { 'aria-label': 'YouTrack token file', class: 'mono', placeholder: '/home/user/.config/atcd/trackers/youtrack.toml', value: config.token_file || '' });
    return {
      node: h('div', { class: 'tracker-youtrack' }, h('label', null, 'Project short name', project), h('label', null, 'Instance URL', url), h('label', null, 'Token file on the tracker machine', tokenFile),
        h('p', { class: 'help', text: 'Connects to YouTrack over HTTPS while you view work. Use a permanent token of a read-only account in a host-bound 0600 credential file. The console never receives the token.' })),
      ref: function () { return project.value.trim(); },
      config: function () { return { url: url.value.trim(), token_file: tokenFile.value.trim() }; },
    };
  }

  function jiraTrackerFields(p) {
    var config = p.tracker_kind === 'jira' ? (p.tracker_config || {}) : {};
    var project = h('input', { 'aria-label': 'Jira project key', placeholder: 'PRJ', value: p.tracker_kind === 'jira' ? p.tracker_ref : '' });
    var url = h('input', { 'aria-label': 'Jira API base URL', type: 'url', placeholder: 'https://api.atlassian.com/ex/jira/<cloud-id>', value: config.url || '' });
    var tokenFile = h('input', { 'aria-label': 'Jira token file', placeholder: '/home/user/.config/atcd/trackers/jira.toml', value: config.token_file || '' });
    var deployment = h('select', { 'aria-label': 'Jira deployment' }, h('option', { value: 'cloud', text: 'Jira Cloud' }), h('option', { value: 'data_center', text: 'Jira Data Center' }));
    deployment.value = config.deployment || 'cloud';
    return {
      node: h('div', { class: 'tracker-jira' }, h('label', null, 'Project key', project), h('label', null, 'Deployment', deployment),
        h('label', null, 'API base URL', url), h('label', null, 'Token file on the tracker machine', tokenFile),
        h('p', { class: 'help', text: 'Jira connects out while you view Work. Create a private TOML file on the tracker machine with kind, url, token, and username (Cloud email). The token stays on that machine. Scoped Cloud tokens use the Atlassian API gateway; Data Center uses its instance URL and a personal access token for a read-only account.' })),
      ref: function () { return project.value.trim(); },
      config: function () { return { url: url.value.trim(), token_file: tokenFile.value.trim(), deployment: deployment.value }; }
    };
  }

  function trackerField(p, machines) {
    var W = root.LabWork.logic;
    var config = p.tracker_config || {};
    var apiGroups = apiTrackerFields(p);
    var kind = h('select', { 'aria-label': 'Tracker' },
      h('option', { value: 'none', text: 'None' }), h('option', { value: 'beads', text: 'Beads' }), h('option', { value: 'files', text: 'Task files' }),
      h('option', { value: 'github', text: 'GitHub' }), h('option', { value: 'gitlab', text: 'GitLab' }),
      h('option', { value: 'linear', text: 'Linear' }),
      h('option', { value: 'youtrack', text: 'YouTrack' }),
      h('option', { value: 'jira', text: 'Jira' }));
    kind.value = p.tracker_kind || 'none';
    var own = p.tracker_kind !== 'beads' || !p.tracker_ref || p.tracker_ref === '.beads';
    var beadsOwn = h('input', { type: 'radio', name: 'beads-db', id: 'beads-own', checked: own });
    var beadsNamed = h('input', { type: 'radio', name: 'beads-db', id: 'beads-named', checked: !own });
    var beadsName = h('input', { 'aria-label': 'Beads database name', placeholder: 'database name' });
    beadsName.value = own ? '' : (p.tracker_ref || '');
    var beads = h('div', { class: 'tracker-beads' },
      h('div', { class: 'field check' }, beadsOwn, h('label', { for: 'beads-own', text: 'This checkout’s .beads' })),
      h('div', { class: 'field check' }, beadsNamed, h('label', { for: 'beads-named', text: 'A database on the server the checkout’s .beads names' }), beadsName));
    var layout = h('select', { 'aria-label': 'Layout' }, h('option', { value: 'files', text: 'One file per task' }), h('option', { value: 'table', text: 'One table (a ledger)' }));
    layout.value = config.layout === 'table' ? 'table' : 'files';
    var ref = h('input', { 'aria-label': 'Task files', class: 'mono', placeholder: 'odd/tasks/*.md' });
    ref.value = p.tracker_kind === 'files' ? (p.tracker_ref || '') : '';
    var columns = {};
    var colRow = h('div', { class: 'tracker-columns' }, [['id', 'ID column'], ['state', 'State column'], ['depends_on', 'Depends-on column'], ['owner', 'Owner column'], ['owner_heading', 'Owner items heading']].map(function (c) {
      var input = h('input', { 'aria-label': c[1], placeholder: c[1] + ' (default)' });
      input.value = (config.columns || {})[c[0]] || '';
      columns[c[0]] = input;
      return input;
    }));
    var files = h('div', { class: 'tracker-files' }, h('label', null, 'Layout', layout), h('label', null, 'Glob or table file, in the home repository', ref), colRow);
    var machine = h('select', { 'aria-label': 'Tracker machine' }, h('option', { value: '', text: 'Default (the coordinator’s machine)' }),
      machines.map(function (m) { return h('option', { value: m.id, text: m.name }); }));
    machine.value = p.tracker_machine_id || '';
    // The owner's state mappings: a word the tracker uses, and its category.
    var mapRows = h('div', { class: 'tracker-map' });
    function addMapping(word, state) {
      var w = h('input', { 'aria-label': 'Tracker state', placeholder: 'fix round', value: word || '' });
      var c = h('select', { 'aria-label': 'Category' }, W.STATES.filter(function (x) { return x[0] !== 'unknown'; }).map(function (x) { return h('option', { value: x[0], text: x[1] }); }));
      c.value = state || 'todo';
      var row = h('div', { class: 'tracker-map-row' }, w, c, UI.action('button', { class: 'btn small', type: 'button', text: 'Remove', onclick: function () { row.remove(); } }));
      mapRows.appendChild(row);
    }
    Object.keys(config.state_map || {}).forEach(function (k) { addMapping(k, config.state_map[k]); });
    function stateMap() {
      var out = {};
      mapRows.querySelectorAll('.tracker-map-row').forEach(function (row) {
        var word = row.querySelector('input').value.trim().toLowerCase().replace(/[_-]/g, ' ').replace(/\s+/g, ' ');
        if (word) out[word] = row.querySelector('select').value;
      });
      return out;
    }
    var states = h('div', { class: 'tracker-states' }, h('span', { class: 'help', text: 'States: how a word your tracker uses maps to a column. Only your additions are kept.' }), mapRows,
      UI.action('button', { class: 'btn small', type: 'button', text: 'Add a state', onclick: function () { addMapping('', 'todo'); } }));
    var result = h('div', { class: 'tracker-test', 'aria-live': 'polite' });
    function form() {
      return { kind: kind.value, ref: apiGroups[kind.value] ? apiGroups[kind.value].ref() : kind.value === 'beads' ? beadsName.value : ref.value, beadsOwn: beadsOwn.checked, layout: layout.value,
        columns: { id: columns.id.value.trim(), state: columns.state.value.trim(), depends_on: columns.depends_on.value.trim(), owner: columns.owner.value.trim(),
          owner_heading: columns.owner_heading.value.trim() },
        stateMap: stateMap(), machine: machine.value, apiConfig: apiGroups[kind.value] ? apiGroups[kind.value].config() : {} };
    }
    // Only the latest test's answer is shown: an earlier, slower one would report settings the form no longer holds.
    var testSeq = 0;
    function test() {
      var mine = ++testSeq;
      var f = form();
      var whole = W.trackerPatch({ tracker_kind: 'none' }, f);
      U.clear(result).appendChild(h('p', { class: 'note', text: 'Reading the tracker on its machine…' }));
      API.workTest(p.id, { tracker_kind: f.kind, tracker_ref: whole.tracker_ref || '', tracker_config: whole.tracker_config || {}, tracker_machine_id: f.machine }).then(function (r) {
        if (mine !== testSeq) return;
        U.clear(result);
        if (!r.ok) {
          var e = r.error || {};
          result.appendChild(h('p', { class: 'error', text: (e.message || 'The read failed.') + ' ' + root.LabWork.errorHelp(e.code, r.machine, f.kind) }));
          return;
        }
        var counts = W.STATES.filter(function (x) { return r.counts[x[0]]; }).map(function (x) { return r.counts[x[0]] + ' ' + x[1].toLowerCase(); });
        result.appendChild(h('p', { class: 'note', text: r.total + ' items on ' + r.machine + ': ' + counts.join(' · ') + (r.dropped ? ' (' + r.dropped + ' not shown)' : '') }));
        if ((r.samples || []).length) result.appendChild(h('ul', { class: 'tracker-samples' }, r.samples.map(function (it) { return h('li', null, h('code', { text: it.id }), ' ' + (it.title || '') + ' · ' + it.state.replace(/_/g, ' ')); })));
        if ((r.states || []).length) {
          result.appendChild(h('ul', { class: 'tracker-seen' }, r.states.map(function (st) {
            return h('li', null, st.label + ' → ' + st.state.replace(/_/g, ' ') + ' (' + st.count + ') ',
              h('button', { class: 'btn small', type: 'button', text: 'Map', onclick: function () { addMapping(st.label.toLowerCase(), st.state === 'unknown' ? 'todo' : st.state); } }));
          })));
        }
      }, function (e) { if (mine === testSeq) U.clear(result).appendChild(UI.errorBox(e)); });
    }
    var testBtn = h('button', { class: 'btn small', type: 'button', text: 'Test connection', onclick: test });
    var details = h('div', { class: 'tracker-details' }, beads, files, Object.keys(apiGroups).map(function (k) { return apiGroups[k].node; }), h('label', null, 'Tracker machine', machine), states, h('div', { class: 'btn-row' }, testBtn), result);
    function sync() {
      details.classList.toggle('hidden', kind.value === 'none');
      Object.keys(apiGroups).forEach(function (k) { apiGroups[k].node.classList.toggle('hidden', kind.value !== k); });
      beads.classList.toggle('hidden', kind.value !== 'beads');
      files.classList.toggle('hidden', kind.value !== 'files');
      colRow.classList.toggle('hidden', layout.value !== 'table');
      ref.placeholder = layout.value === 'table' ? 'docs/development/ledger.md' : 'odd/tasks/*.md';
    }
    [kind, layout].forEach(function (x) { x.addEventListener('change', sync); });
    sync();
    return {
      name: 'tracker_kind', label: 'Tracker', type: 'custom',
      node: h('div', { class: 'tracker-field' }, kind, details,
        h('span', { class: 'help', text: 'The Work page reads it on the tracker machine while you look; the console stores no item. Beads reads the checkout’s database with bd, read-only; task files are markdown in the home repository.' })),
      get: function () { return kind.value; },
      update: function (patch) { Object.assign(patch, W.trackerPatch(p, form())); },
    };
  }

  function templateField(p) {
    var text = h('textarea', { rows: 12, spellcheck: 'false', class: 'brief-text', 'aria-label': 'Brief template' });
    text.value = p.brief_template || '';
    var load = h('button', { class: 'btn small', type: 'button', text: "Load the console's template", onclick: function () {
      if (text.value.trim() && !root.confirm("Replace this template with the console's template?")) return;
      API.briefTemplate(p.id).then(function (r) { text.value = r.template; text.dispatchEvent(new Event('input', { bubbles: true })); text.focus(); }, function () { UI.toast('The template could not be loaded.'); });
    } });
    return {
      name: 'brief_template', label: 'Brief template', type: 'custom', value: text.value,
      node: h('div', { class: 'adopt-brief' }, text,
        h('span', { class: 'help', text: 'Optional: replace the brief’s layout using the same project data. Leave blank for the console’s template. A custom opening prompt replaces the rendered brief.' }),
        h('div', { class: 'btn-row' }, load, h('button', { class: 'btn small', type: 'button', text: 'Preview brief', onclick: function () {
          API.projectBrief(p.id).then(function (r) {
            UI.notice('Brief preview', h('div', null,
              h('p', { class: 'help', tabindex: '-1', autofocus: true, text: 'From saved settings: the goal, repositories, limits, tracker, memory, review policy, and rules. Save changes first to include them in the preview. A custom opening prompt replaces this brief.' }),
              root.LabMarkdown.render(r.brief || '')));
          }, function () { UI.toast('The brief could not be loaded.'); });
        } }))),
      get: function () { return text.value; },
    };
  }

  // colorField is the project's colour in Settings: one of LabUtil.PROJECT_COLORS, a '#rrggbb' of the owner's own, or
  // none, which draws the project in the hue of its slug. The preview is the project's dot as the pages draw it.
  function colorField(p) {
    var current = U.normalizeColor(p.color) || '';
    var hex = h('input', { type: 'text', placeholder: '#rrggbb', maxlength: '7', autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false', 'aria-label': 'Colour as #rrggbb' });
    hex.value = current;
    // The native picker shows the colour in the hex box, or the slug's hue as a hex under "None"; that hue is never
    // saved: only the hex box is read by get().
    var picker = h('input', { type: 'color', class: 'color-picker', 'aria-label': 'Pick a colour', title: 'Pick a colour' });
    var slugHue = U.hueHex(U.projectHue(p.slug || U.shortId(p.id)));
    var preview = h('span', { class: 'color-preview' });
    var note = h('span', { class: 'help', 'aria-live': 'polite' });
    var swatches = [{ name: 'None', color: '' }].concat(U.PROJECT_COLORS).map(function (c) {
      var button = h('button', {
        type: 'button', class: 'swatch' + (c.color ? '' : ' none'), title: c.color ? c.name + ' ' + c.color : 'None: the hue of the slug',
        'aria-label': c.color ? c.name : 'None', onclick: function () { hex.value = c.color; sync(); },
      });
      if (c.color) button.style.setProperty('--swatch', c.color);
      return { color: c.color, node: button };
    });
    function sync() {
      var c = U.normalizeColor(hex.value);
      swatches.forEach(function (s) { s.node.setAttribute('aria-pressed', String(s.color === c)); });
      hex.setAttribute('aria-invalid', String(c === null));
      if (c !== null) picker.value = c || slugHue;
      U.clear(preview).appendChild(UI.projectDot({ id: p.id, slug: p.slug, color: c || '' }));
      note.textContent = c === null ? 'A colour is # and six hex digits, such as #2563eb.' : c === '' ? 'None: the project is drawn in the hue of its slug.' : '';
    }
    hex.addEventListener('input', sync);
    function picked() { hex.value = picker.value.toLowerCase(); sync(); }
    picker.addEventListener('input', picked);
    picker.addEventListener('change', function () { picked(); hex.dispatchEvent(new Event('input', { bubbles: true })); });
    sync();
    return {
      name: 'color', label: 'Colour', type: 'custom', value: current,
      node: h('div', { class: 'color-field' },
        h('div', { class: 'swatches', role: 'group', 'aria-label': 'Colours' }, swatches.map(function (s) { return s.node; })),
        h('div', { class: 'color-custom' }, preview, picker, hex), note,
        h('span', { class: 'help', text: 'The project’s dot, and a stripe along its sessions. Pick one, choose any colour with the picker, or type a #rrggbb.' })),
      get: function () { var c = U.normalizeColor(hex.value); return c === null ? hex.value : c; },
    };
  }

  // restartResumeField is the Settings checkbox of coordinator_restart_resume.
  function restartResumeField(p) {
    var box = h('input', { type: 'checkbox', id: 'restart-resume', checked: !!p.coordinator_restart_resume });
    return {
      name: 'coordinator_restart_resume', label: '', type: 'custom',
      node: h('div', { class: 'field check' }, box, h('label', { for: 'restart-resume', text: 'Resume the coordinator’s conversation when the console restarts it' }),
        h('span', { class: 'help', text: 'It starts fresh instead when the last conversation used 80% or more of its context, has no provider session ID, or the last resume failed.' })),
      get: function () { return box.checked; },
      update: function (patch) { if (box.checked !== !!p.coordinator_restart_resume) patch.coordinator_restart_resume = box.checked; },
    };
  }

  // setSelect selects a value in a select, adding the option when the select lacks it (a preset may name an effort a
  // provider's list leaves out).
  function setSelect(sel, v) {
    v = v === null || v === undefined ? '' : String(v);
    if (![].some.call(sel.options, function (o) { return o.value === v; })) sel.appendChild(h('option', { value: v, text: v }));
    sel.value = v;
  }

  // economyField is the Models and tiers panel of Settings (proposal 0011, "Settings and UI"; messaging.md, "Digest"): every
  // automatic economy behaviour with its default beside it. The defaults keep the behaviour from before economy mode.
  function economyField(p) {
    var e = p.economy || {}, d = p.economy_defaults || { digest_hold_minutes: 0, digest_max_items: 10, digest_classes: DIGEST_CLASSES.map(function (c) { return c[0]; }), coordinator_compact_above_tokens: 0, reuse_below_tokens: 0 };
    function setting(k) { return e[k] === undefined ? (d[k] || 0) : e[k]; }
    function number(id, value, min, max) { return h('input', { type: 'number', id: id, min: String(min), max: String(max), value: String(value) }); }
    function defaultText(v) { return h('span', { class: 'economy-default', text: 'Default: ' + v }); }
    var hold = number('economy-digest-hold', e.digest_hold_minutes === undefined ? d.digest_hold_minutes : e.digest_hold_minutes, 0, 1440);
    var max = number('economy-digest-max', e.digest_max_items === undefined ? d.digest_max_items : e.digest_max_items, 1, 100);
    var compact = number('economy-compact-above', setting('coordinator_compact_above_tokens'), 0, 10000000);
    var reuse = number('economy-reuse-below', setting('reuse_below_tokens'), 0, 10000000);
    var held = e.digest_classes || d.digest_classes;
    var boxes = DIGEST_CLASSES.map(function (c) {
      var box = h('input', { type: 'checkbox', id: 'economy-class-' + c[0], value: c[0], checked: held.indexOf(c[0]) >= 0 });
      return { box: box, node: h('div', { class: 'field check' }, box, h('label', { for: 'economy-class-' + c[0], text: c[1] })) };
    });
    function values() {
      return { digest_hold_minutes: hold.value, digest_max_items: max.value,
        digest_classes: boxes.filter(function (b) { return b.box.checked; }).map(function (b) { return b.box.value; }),
        coordinator_compact_above_tokens: compact.value, reuse_below_tokens: reuse.value };
    }
    var current = { digest_hold_minutes: Number(hold.value), digest_max_items: Number(max.value), digest_classes: held,
      coordinator_compact_above_tokens: Number(compact.value), reuse_below_tokens: Number(reuse.value) };
    return {
      name: 'economy', label: '', type: 'custom',
      node: h('div', { class: 'economy-field', 'data-economy': '' },
        h('h4', { text: 'Quiet coordinator' }),
        h('div', { class: 'field' }, h('label', { for: 'economy-digest-hold', text: 'Hold notices for a digest (minutes)' }), hold, defaultText(d.digest_hold_minutes + ' (off)'),
          h('span', { class: 'help', text: 'Messages to the coordinator that need no decision wait up to this long, then arrive together with the next message that does, or as one digest. 0: every message is delivered at once.' })),
        h('div', { class: 'field' }, h('label', { for: 'economy-digest-max', text: 'Deliver the digest at this many held messages' }), max, defaultText(d.digest_max_items),
          h('span', { class: 'help', text: 'The digest goes at once when this many are held, whatever the hold.' })),
        h('fieldset', { class: 'field economy-classes' }, h('legend', { text: 'Messages the digest holds' }),
          boxes.map(function (b) { return b.node; }), defaultText('all of them'),
          h('span', { class: 'help', text: 'Unchecked kinds wake the coordinator at once. Your messages, workers’ reports and questions, failures and anything with a deadline within the hold always wake it.' })),
        h('h4', { text: 'Short contexts' }),
        h('div', { class: 'field' }, h('label', { for: 'economy-compact-above', text: 'Compact the coordinator above (tokens)' }), compact, defaultText(d.coordinator_compact_above_tokens + ' (off)'),
          h('span', { class: 'help', text: 'Once a worker or role the coordinator launched ends or reports done or in review, the console types /compact at the coordinator’s prompt when it is idle, nothing waits for it and its context is at least this. 0: never.' })),
        h('div', { class: 'field' }, h('label', { for: 'economy-reuse-below', text: 'Give a finished worker its next task below (tokens)' }), reuse, defaultText(d.reuse_below_tokens + ' (no limit)'),
          h('span', { class: 'help', text: 'The coordinator reuses a finished worker only for a task in the same area while its context is under this, and otherwise stops it and launches a fresh one. 0: it gives the next task at once or stops the worker. Idle workers are stopped under Limits and machines.' }))),
      get: values,
      update: function (patch) { var x = economyPatch(current, values(), d); if (x) patch.economy = Object.assign(patch.economy || {}, x); },
      fill: function (x) {
        hold.value = String(x.digest_hold_minutes); max.value = String(x.digest_max_items);
        compact.value = String(x.coordinator_compact_above_tokens); reuse.value = String(x.reuse_below_tokens);
        boxes.forEach(function (b) { b.box.checked = (x.digest_classes || []).indexOf(b.box.value) >= 0; });
      },
    };
  }

  // tiersField is the Tiers group of the Models and tiers panel (coordinators.md, "Tiers" and "The order of work"): the
  // tiers as a table, how a launch's tier is chosen, the risk labels and the order of work, each with its default.
  function tiersField(p) {
    var e = p.economy || {}, d = p.economy_defaults || {};
    function pick(k) { return e[k] === undefined ? d[k] : e[k]; }
    function defaultText(v) { return h('span', { class: 'economy-default', text: 'Default: ' + v }); }
    var tiers = pick('tiers') || {}, dt = d.tiers || {};
    var cells = {};
    var rows = TIERS.map(function (t) {
      cells[t[0]] = {};
      var tds = TIER_PROVIDERS.map(function (pr) {
        var entry = (tiers[t[0]] || {})[pr[0]] || {}, def = (dt[t[0]] || {})[pr[0]] || {};
        var id = 'tier-' + t[0] + '-' + pr[0];
        var model = h('input', { type: 'text', id: id + '-model', list: 'tier-models-' + pr[0], value: entry.model || '', placeholder: 'the CLI’s default',
          'aria-label': t[1] + ' tier, ' + pr[1] + ' model', spellcheck: 'false', autocomplete: 'off' });
        var effort = h('select', { id: id + '-effort', 'aria-label': t[1] + ' tier, ' + pr[1] + ' effort' },
          [['', 'the CLI’s default']].concat(LL.effortValues(pr[0], entry.effort).map(function (v) { return [v, v]; })).map(function (o) {
            return h('option', { value: o[0], text: o[1], selected: o[0] === (entry.effort || '') });
          }));
        cells[t[0]][pr[0]] = { model: model, effort: effort };
        return h('td', null, h('div', { class: 'tier-cell' }, model, effort),
          h('span', { class: 'economy-default', text: 'Default: ' + (def.model || 'CLI default') + ', ' + (def.effort || 'CLI default') }));
      });
      return h('tr', null, [h('th', { scope: 'row' }, h('span', { text: t[1] }), h('span', { class: 'help', text: t[2] }))].concat(tds));
    });
    var table = h('table', { class: 'tier-table' },
      h('thead', null, h('tr', null, [h('th', { scope: 'col', text: 'Tier' })].concat(TIER_PROVIDERS.map(function (pr) { return h('th', { scope: 'col', text: pr[1] }); })))),
      h('tbody', null, rows));
    var lists = [h('datalist', { id: 'tier-models-claude' }, ['sonnet', 'opus', 'haiku'].map(function (m) { return h('option', { value: m }); })),
      h('datalist', { id: 'tier-models-codex' })];
    var choice = h('select', { id: 'economy-tier-choice' },
      [['coordinator', 'The coordinator picks each launch’s tier by its risk'], ['fixed', 'Every launch runs at the default tier']].map(function (o) {
        return h('option', { value: o[0], text: o[1], selected: o[0] === pick('tier_choice') });
      }));
    var deflt = h('select', { id: 'economy-default-tier' }, TIERS.slice(0, 3).map(function (t) {
      return h('option', { value: t[0], text: t[1], selected: t[0] === pick('default_tier') });
    }));
    function labelsOf(map, floor) { return Object.keys(map || {}).sort().filter(function (l) { return map[l] === floor; }).join(', '); }
    var risk = pick('risk_labels') || {};
    var deepLabels = h('input', { type: 'text', id: 'economy-risk-deep', value: labelsOf(risk, 'deep'), spellcheck: 'false' });
    var standardLabels = h('input', { type: 'text', id: 'economy-risk-standard', value: labelsOf(risk, 'standard'), spellcheck: 'false' });
    var bugsFirst = h('input', { type: 'checkbox', id: 'economy-bugs-first', checked: !!pick('bugs_first') });
    var bugLabels = h('input', { type: 'text', id: 'economy-bug-labels', value: (pick('bug_labels') || []).join(', '), spellcheck: 'false' });
    function values() {
      var t = {};
      TIERS.forEach(function (tier) {
        t[tier[0]] = {};
        TIER_PROVIDERS.forEach(function (pr) {
          var c = cells[tier[0]][pr[0]];
          t[tier[0]][pr[0]] = { model: c.model.value.trim(), effort: c.effort.value };
        });
      });
      return { tiers: t, tier_choice: choice.value, default_tier: deflt.value, risk_labels: riskLabels(deepLabels.value, standardLabels.value),
        bugs_first: bugsFirst.checked, bug_labels: labelList(bugLabels.value) };
    }
    var current = values();
    var dr = d.risk_labels || {};
    return {
      name: 'economy_tiers', label: '', type: 'custom',
      node: h('div', { class: 'economy-field', 'data-economy-tiers': '' },
        h('h4', { text: 'Tiers' }),
        h('span', { class: 'help', text: 'Each tier is a model and an effort per provider. A launch names a tier; a model or effort it also names wins, and is recorded as an override. Empty: the CLI’s default.' }),
        h('div', { class: 'tier-table-wrap' }, table), lists,
        h('span', { class: 'help', text: 'Codex has no model aliases: the Economy preset keeps the Codex CLI’s default model and sets the effort only.' }),
        h('div', { class: 'field' }, h('label', { for: 'economy-tier-choice', text: 'Who chooses a launch’s tier' }), choice, defaultText('the coordinator picks'),
          h('span', { class: 'help', text: 'Fixed: the brief carries no rubric and the coordinator may name no other tier, model or effort. You may always name any yourself.' })),
        h('div', { class: 'field' }, h('label', { for: 'economy-default-tier', text: 'Default tier' }), deflt, defaultText(d.default_tier || 'standard'),
          h('span', { class: 'help', text: 'The tier of a worker launch that names none.' })),
        h('div', { class: 'field' }, h('label', { for: 'economy-risk-deep', text: 'Labels that make an item deep' }), deepLabels, defaultText(labelsOf(dr, 'deep') || 'none'),
          h('span', { class: 'help', text: 'Comma-separated tracker labels. The coordinator’s rubric runs these items at the deep tier.' })),
        h('div', { class: 'field' }, h('label', { for: 'economy-risk-standard', text: 'Labels that keep an item off light' }), standardLabels, defaultText(labelsOf(dr, 'standard') || 'none'),
          h('span', { class: 'help', text: 'Comma-separated tracker labels. These items run at standard or above.' })),
        h('h4', { text: 'Order of work' }),
        h('div', { class: 'field' }, h('div', { class: 'field check' }, bugsFirst, h('label', { for: 'economy-bugs-first', text: 'Bugs before features' })), defaultText('on'),
          h('span', { class: 'help', text: 'The coordinator picks bugs first, then the highest priority, then the oldest. Off: priority, then age.' })),
        h('div', { class: 'field' }, h('label', { for: 'economy-bug-labels', text: 'Labels that make an item a bug' }), bugLabels, defaultText((d.bug_labels || []).join(', ') || 'none'),
          h('span', { class: 'help', text: 'Comma-separated, beside the tracker’s own bug type.' }))),
      get: values,
      // Every group's keys join the same economy patch.
      update: function (patch) { var t = tiersPatch(current, values(), d.tiers); if (t) patch.economy = Object.assign(patch.economy || {}, t); },
      fill: function (x) {
        TIERS.forEach(function (tier) {
          TIER_PROVIDERS.forEach(function (pr) {
            var entry = ((x.tiers || {})[tier[0]] || {})[pr[0]] || {}, c = cells[tier[0]][pr[0]];
            c.model.value = entry.model || '';
            setSelect(c.effort, entry.effort || '');
          });
        });
        setSelect(choice, x.tier_choice); setSelect(deflt, x.default_tier);
        deepLabels.value = labelsOf(x.risk_labels, 'deep'); standardLabels.value = labelsOf(x.risk_labels, 'standard');
        bugsFirst.checked = !!x.bugs_first; bugLabels.value = (x.bug_labels || []).join(', ');
      },
    };
  }

  // escalationField is the Escalation group of the Models and tiers panel (coordinators.md, "Escalation"): who picks the
  // higher tier of a failed attempt, and the review rounds that fail one, each with its default.
  function escalationField(p) {
    var e = p.economy || {}, d = p.economy_defaults || { escalation: 'coordinator', escalate_after_review_rounds: 2 };
    function pick(k) { return e[k] === undefined ? d[k] : e[k]; }
    function defaultText(v) { return h('span', { class: 'economy-default', text: 'Default: ' + v }); }
    var rule = h('select', { id: 'economy-escalation' },
      [['coordinator', 'The coordinator picks a higher tier'], ['owner', 'Ask me which higher tier'], ['off', 'Off: no escalation rule in the brief']].map(function (o) {
        return h('option', { value: o[0], text: o[1], selected: o[0] === pick('escalation') });
      }));
    var rounds = h('input', { type: 'number', id: 'economy-escalate-rounds', min: '1', max: '10', value: String(pick('escalate_after_review_rounds')) });
    function values() { return { escalation: rule.value, escalate_after_review_rounds: rounds.value }; }
    var current = values();
    return {
      name: 'economy_escalation', label: '', type: 'custom',
      node: h('div', { class: 'economy-field', 'data-economy-escalation': '' },
        h('h4', { text: 'Escalation' }),
        h('span', { class: 'help', text: 'A failed attempt (blocked, failed acceptance checks, or too many review rounds on one point) runs again at a higher tier, never the same one. A crash, a limit or an expired login is relaunched at the same tier.' }),
        h('div', { class: 'field' }, h('label', { for: 'economy-escalation', text: 'Who picks the higher tier' }), rule, defaultText('the coordinator picks'),
          h('span', { class: 'help', text: 'A failed deep attempt always comes to you. Off: the brief carries neither this rule nor the task card\u2019s shape.' })),
        h('div', { class: 'field' }, h('label', { for: 'economy-escalate-rounds', text: 'Review rounds on the same point before an attempt has failed' }), rounds, defaultText(d.escalate_after_review_rounds))),
      get: values,
      // After the Tiers group: these keys join the same economy patch.
      update: function (patch) { var x = escalationPatch(current, values(), d); if (x) patch.economy = Object.assign(patch.economy || {}, x); },
      fill: function (x) { setSelect(rule, x.escalation); rounds.value = String(x.escalate_after_review_rounds); },
    };
  }

  // reviewsField is the Reviews group of the Models and tiers panel (coordinators.md, "Review sizing"): review_sizing with its
  // default, off.
  function reviewsField(p) {
    var e = p.economy || {};
    var box = h('input', { type: 'checkbox', id: 'economy-review-sizing', checked: !!e.review_sizing });
    var current = { review_sizing: !!e.review_sizing };
    function values() { return { review_sizing: box.checked }; }
    return {
      name: 'economy_reviews', label: '', type: 'custom',
      node: h('div', { class: 'economy-field', 'data-economy-reviews': '' },
        h('h4', { text: 'Reviews' }),
        h('div', { class: 'field' }, h('div', { class: 'field check' }, box, h('label', { for: 'economy-review-sizing', text: 'Size reviews to the task' })),
          h('span', { class: 'economy-default', text: 'Default: off' }),
          h('span', { class: 'help', text: 'The reviewer runs at the tier of the work it reviews (a role that binds its own model keeps it), the coordinator asks for a review only once CI is green, and a fix round reviews only the fix’s range. Off: every review runs at the reviewer’s own model and effort, on the whole branch.' }))),
      get: values,
      // After the Escalation group: its key joins the same economy patch.
      update: function (patch) { var r = reviewsPatch(current, values()); if (r) patch.economy = Object.assign(patch.economy || {}, r); },
      fill: function (x) { box.checked = !!x.review_sizing; },
    };
  }

  // budgetGuardField is the Budget guard group of the Models and tiers panel (coordinators.md, "Budget guard"): its switch, off
  // by default, and behind it the thresholds, pace, the provider choice and the daily cap, each with its default. Its
  // keys go into the same economy patch as the Quiet coordinator group's.
  function budgetGuardField(p) {
    var e = p.economy || {}, d = Object.assign({}, GUARD_DEFAULTS, p.economy_defaults || {});
    function value(k) { return e[k] === undefined ? d[k] : e[k]; }
    function check(id, k) { return h('input', { type: 'checkbox', id: id, checked: !!value(k) }); }
    function number(id, k, min, max) { return h('input', { type: 'number', id: id, min: String(min), max: String(max), value: String(value(k)) }); }
    function defaultText(v) { return h('span', { class: 'economy-default', text: 'Default: ' + v }); }
    var on = check('economy-budget-guard', 'budget_guard');
    var pace = check('economy-pace', 'pace');
    var margin = number('economy-pace-margin', 'pace_margin_pct', 0, 100);
    var soft = number('economy-soft', 'soft_pct', 1, 100);
    var hard = number('economy-hard', 'hard_pct', 1, 100);
    var headroom = check('economy-headroom', 'provider_by_headroom');
    var capValue = value('daily_spend_cap_usd');
    var cap = h('input', { type: 'number', id: 'economy-spend-cap', min: '0.01', step: '0.01', placeholder: 'No cap',
      value: capValue === null || capValue === undefined ? '' : String(capValue) });
    var current = { budget_guard: on.checked, pace: pace.checked, pace_margin_pct: Number(margin.value), soft_pct: Number(soft.value),
      hard_pct: Number(hard.value), provider_by_headroom: headroom.checked, daily_spend_cap_usd: capValue === undefined ? null : capValue };
    function values() {
      return { budget_guard: on.checked, pace: pace.checked, pace_margin_pct: margin.value, soft_pct: soft.value, hard_pct: hard.value,
        provider_by_headroom: headroom.checked, daily_spend_cap_usd: cap.value };
    }
    function field(input, label, def, help) {
      // A checkbox and its label share a line; the default and the help go below them, as under a number field.
      var control = input.type === 'checkbox' ? h('div', { class: 'field check' }, input, h('label', { for: input.id, text: label }))
        : [h('label', { for: input.id, text: label }), input];
      return h('div', { class: 'field' }, control, defaultText(def), h('span', { class: 'help', text: help }));
    }
    var behind = h('div', { class: 'economy-guard-settings', 'data-guard-settings': '' },
      field(soft, 'Soft threshold (%)', d.soft_pct, 'Past it, launches of items of priority 2 to 4 wait; the rest go ahead.'),
      field(hard, 'Hard threshold (%)', d.hard_pct, 'Past it, with what the launch is expected to take, every coordinator launch waits for the window’s reset.'),
      field(pace, 'Count a window ahead of pace as past soft', 'on', 'Ahead of pace: used more than even use through the window allows, plus the margin. Such a hold ends when even use catches up.'),
      field(margin, 'Ahead of pace by more than (points)', d.pace_margin_pct, 'Points above even use before a window counts as ahead of pace.'),
      field(headroom, 'Pick the provider furthest behind pace', 'on', 'For a role whose provider is random, instead of a coin flip. A provider the coordinator names is kept.'),
      field(cap, 'Daily spend cap (US dollars)', 'no cap', 'Past this API-equivalent estimate for the day, coordinator launches wait until midnight. An estimate, not a bill. Empty: no cap.'));
    function shown() { behind.hidden = !on.checked; }
    on.addEventListener('change', shown);
    shown();
    return {
      name: 'economy_guard', label: '', type: 'custom',
      node: h('div', { class: 'economy-field', 'data-budget-guard': '' },
        h('h4', { text: 'Budget guard' }),
        field(on, 'Turn on the budget guard', 'off', 'Paces the coordinator’s launches against the subscription windows: held launches queue until they can run, instead of being refused at the subscription ceiling. Off: the ceiling applies as before.'),
        behind),
      get: values,
      update: function (patch) {
        var g = guardPatch(current, values());
        if (g) patch.economy = Object.assign(patch.economy || {}, g);
      },
      // A preset fills every value but the switch: no preset turns the guard on or off.
      fill: function (x) {
        pace.checked = !!x.pace; headroom.checked = !!x.provider_by_headroom;
        margin.value = String(x.pace_margin_pct); soft.value = String(x.soft_pct); hard.value = String(x.hard_pct);
        cap.value = x.daily_spend_cap_usd === null || x.daily_spend_cap_usd === undefined ? '' : String(x.daily_spend_cap_usd);
      },
    };
  }

  // presetsField is the Presets group of the Models and tiers panel (console-api.md, "Project settings page"): Defaults
  // and Economy fill every field of the panel, and the idle stop, once, and save nothing; the status names the preset
  // the fields match, or the one applied last with ", edited". members are the panel's other groups, and idleOf finds
  // the idle stop's field in the form.
  function presetsField(p, presets, members, idleOf) {
    var list = (presets && presets.presets) || [];
    var d = p.economy_defaults || {};
    var stored = (p.economy || {}).preset || '', applied = stored;
    var status = h('span', { class: 'preset-status', role: 'status', 'data-preset-status': '' });
    var node;
    function values() { var v = {}; members().forEach(function (m) { Object.assign(v, m.get()); }); return v; }
    function idle() { var f = idleOf(node); return f ? f.value : undefined; }
    function refresh() {
      var v = values(), i = idle();
      var match = list.filter(function (preset) { return !presetDiffers(preset, presetValues(preset, d), v, i); })[0];
      status.textContent = presetStatus(match && match.name, applied, list);
    }
    function apply(preset) {
      var x = presetValues(preset, d);
      members().forEach(function (m) { m.fill(x); });
      var f = idleOf(node), project = preset.project || {};
      if (f && project.stop_idle_workers_after_minutes !== undefined) f.value = String(project.stop_idle_workers_after_minutes);
      applied = preset.name;
      node.dispatchEvent(new Event('input', { bubbles: true }));
      refresh();
    }
    var economy = list.filter(function (x) { return x.name === 'economy'; })[0];
    var idleNote = economy && economy.project && economy.project.stop_idle_workers_after_minutes !== undefined
      ? ' Economy also sets “Stop idle workers after” to ' + economy.project.stop_idle_workers_after_minutes + ' minutes.' : '';
    node = h('div', { class: 'economy-field economy-presets', 'data-economy-presets': '' },
      h('h4', { text: 'Presets' }),
      list.length ? h('div', { class: 'btn-row preset-buttons' }, list.map(function (preset) {
        return h('button', { class: 'btn', type: 'button', 'data-preset': preset.name, text: preset.label, onclick: function () { apply(preset); } });
      }), status) : h('p', { class: 'help', text: 'The presets did not load.' }),
      h('span', { class: 'help', text: 'A preset fills every field below once; edit any of them, then save. Neither turns the budget guard on, and neither changes the coordinator’s model and effort overrides.' + idleNote }));
    return {
      name: 'economy_presets', label: '', type: 'custom', node: node,
      get: function () { return applied; },
      update: function (patch) { if (applied && applied !== stored) patch.economy = Object.assign(patch.economy || {}, { preset: applied }); },
      refresh: refresh,
    };
  }

  // coordinatorTierField shows the Coordinator panel's provider, model and effort as the coordinator tier: the Tiers
  // table's Coordinator row as the owner edits it. The model and effort fields after it override the tier.
  function coordinatorTierField(p) {
    var tiers = ((p.economy || {}).tiers || (p.economy_defaults || {}).tiers || {}).coordinator || {};
    var line = h('span', { class: 'coordinator-tier', 'data-coordinator-tier': '' });
    function entry(provider) {
      var model = document.getElementById('tier-coordinator-' + provider + '-model'), effort = document.getElementById('tier-coordinator-' + provider + '-effort');
      var saved = tiers[provider] || {};
      return { model: model ? model.value.trim() : (saved.model || ''), effort: effort ? effort.value : (saved.effort || '') };
    }
    function text(name, e) { return name + ' ' + (e.model || 'the CLI’s default model') + ', ' + (e.effort || 'the CLI’s default effort'); }
    function refresh() { line.textContent = text('Claude', entry('claude')) + ' · ' + text('Codex', entry('codex')); }
    refresh();
    return {
      name: 'coordinator_tier', label: '', type: 'custom',
      node: h('div', { class: 'coordinator-tier-field' }, h('strong', { text: 'Tier: coordinator' }), ' ', line,
        h('span', { class: 'help', text: 'Edit the tier in Models and tiers. A model or effort set below overrides the tier’s, field by field; empty takes the tier.' })),
      get: function () { return null; },
      update: function () {},
      refresh: refresh,
    };
  }

  // economyFields are the Models and tiers panel's groups, in order: Presets, Tiers and Order of work, Quiet
  // coordinator and Short contexts, Escalation, Reviews and Budget guard. The project page and the console's Defaults
  // for new projects share them; idleOf finds the idle stop's field.
  function economyFields(p, presets, idleOf) {
    var members = [tiersField(p), economyField(p), escalationField(p), reviewsField(p), budgetGuardField(p)];
    return [presetsField(p, presets, function () { return members; }, idleOf)].concat(members);
  }

  // leadsAllowedField is whether the project's coordinator may start on-demand leads (coordinators.md, "Leads").
  function leadsAllowedField(p) {
    var allowed = p.leads_allowed !== false;
    var box = h('input', { type: 'checkbox', id: 'leads-allowed', checked: allowed });
    return {
      name: 'leads_allowed', label: '', type: 'custom',
      node: h('div', { class: 'field check' }, box, h('label', { for: 'leads-allowed', text: 'Allow on-demand leads' }),
        h('span', { class: 'help', text: 'The project’s coordinator may start a lead for a stream whose lead is On demand: a session with its rights over that stream alone, which launches the stream’s workers. Off: it handles every stream itself.' })),
      get: function () { return box.checked; },
      update: function (patch) { if (box.checked !== allowed) patch.leads_allowed = box.checked; },
    };
  }

  // trustOwnField is the Settings checkbox of trust_own_worktrees (terminal.md, "First-run dialogs").
  function trustOwnField(p) {
    var box = h('input', { type: 'checkbox', id: 'trust-own-worktrees', checked: !!p.trust_own_worktrees });
    return {
      name: 'trust_own_worktrees', label: '', type: 'custom',
      node: h('div', { class: 'field check' }, box, h('label', { for: 'trust-own-worktrees', text: 'Trust the project’s own worktrees automatically' }),
        h('span', { class: 'help', text: 'Claude Code asks whether to trust a folder it has not opened. atcd answers yes only for the worktree or checkout it made or registered for the launch. Off: the session waits on the dialog until you answer it, and the coordinator is told to leave it to you.' })),
      get: function () { return box.checked; },
      update: function (patch) { if (box.checked !== !!p.trust_own_worktrees) patch.trust_own_worktrees = box.checked; },
    };
  }

  function reviewPolicyField(p) {
    return { name: 'review_policy', label: 'Review before merging', type: 'select', value: p.review_policy || 'other_provider',
      options: [['reviewer_role', "The project's reviewer role"], ['coordinator_chooses', 'Coordinator chooses'], ['other_provider', 'The other provider']],
      help: 'The reviewer role uses its configured provider and model; without a marked reviewer, the coordinator chooses. The author never reviews its own work.',
      mount: function (host, control) {
        function sync() {
          var merge = host.querySelector('[name="merge_policy"]'), wrap = control.closest('.field');
          if (!merge || !wrap) return;
          wrap.classList.add('settings-review-policy');
          wrap.classList.toggle('hidden', merge.value !== 'coordinator_after_review');
          var help = wrap.querySelector('.help');
          if (help) help.textContent = control.value === 'reviewer_role'
            ? 'Use the marked reviewer role’s provider and model; without one, the coordinator chooses. The author never reviews its own work.'
            : control.value === 'coordinator_chooses'
              ? 'The coordinator chooses a provider and model per review, in a separate session from the author; the same provider is allowed.'
              : 'Require the other provider, using the marked reviewer role when present. The author never reviews its own work.';
        }
        host.addEventListener('change', sync);
        root.queueMicrotask(sync);
      },
    };
  }

  function settingsFields(p, machines, presets, ceiling) {
    var repos = p.repositories || [];
    var fields = [{ name: 'name', label: 'Name', value: p.name, required: true }].concat(repos.length ? [
      { name: 'home_repository', label: 'Home repository', type: 'select', value: p.home_repository || '', options: repos.map(function (r) { return [r.slug, r.name + ' (' + r.slug + ')']; }), help: 'The coordinator runs in it, and launches that name no repository use it.' },
    ] : []).concat([
      { name: 'autonomy', label: 'Autonomy', type: 'select', value: p.autonomy, options: AUTONOMY, help: 'Manual has no coordinator: it cancels the pending approvals, stops a coordinator the console launched and releases one you chose.' },
      { name: 'merge_policy', label: 'Merging', type: 'select', value: p.merge_policy, options: MERGE },
      reviewPolicyField(p),
      allowedMachinesField(p, machines),
      // No max attribute: the browser would refuse a cap the project keeps above a lowered ceiling, in its own words;
      // Save checks the ceiling with workerCapProblem instead.
      { name: 'max_workers', label: 'Concurrent workers', type: 'number', min: 0, value: p.max_workers, help: workerCapHelp(p.max_workers, ceiling) },
      { name: 'stop_idle_workers_after_minutes', label: 'Stop idle workers after', type: 'number', min: 0, max: 10080, value: p.stop_idle_workers_after_minutes, help: 'Minutes idle before warning the coordinator, then stopping the worker after a five-minute grace period. 0: off. Standing roles are excluded.' },
      { name: 'launches_per_hour', label: 'Launches per hour', type: 'number', min: 0, max: 1000, value: p.launches_per_hour, help: 'How many workers the coordinator may launch in an hour. 0: no limit.' },
      { name: 'subscription_ceiling_pct', label: 'Subscription ceiling (%)', type: 'number', min: 1, max: 100, value: p.subscription_ceiling_pct, help: 'No new launches when a provider’s window is above this.' },
      { name: 'coordinator_provider', label: 'New coordinator: provider', type: 'select', value: p.coordinator_provider || '', options: [['', 'Not set'], ['claude', 'Claude Code'], ['codex', 'Codex']],
        help: 'What “Start a new coordinator” on the project’s page starts. Saving these settings starts and stops nothing.' },
      LL.modelField(p.coordinator_provider, p.coordinator_model, 'coordinator_model', 'coordinator_provider', 'New coordinator: model override'),
      LL.effortField(p.coordinator_provider, p.coordinator_effort, 'coordinator_effort', 'coordinator_provider', 'New coordinator: effort override'),
      { name: 'coordinator_machine_id', label: 'New coordinator: machine', type: 'select', value: p.coordinator_machine_id || '', options: [['', 'The default machine']].concat(machines.map(function (m) { return [m.id, m.name]; })) },
      LL.permissionField('claude', p.claude_permission_mode, 'claude_permission_mode', null, 'Claude permission mode (workers and coordinator)'),
      LL.permissionField('codex', p.codex_permission_mode, 'codex_permission_mode', null, 'Codex permission mode (workers and coordinator)'),
      trackerField(p, machines),
      toolField(p, 'memory', 'Memory', 'Engram', 'Engram project'),
      { name: 'coordinator_brief', label: 'Goal', type: 'textarea', rows: 4, value: p.coordinator_brief || '',
        help: 'What the project is for and what matters now. Included in every brief; without a tracker, the coordinator finds work from this goal.' },
      templateField(p),
      coordinatorPromptField(p),
      { name: 'worker_prompt', label: 'Worker prompt', type: 'textarea', rows: 6, value: p.worker_prompt || '',
        help: 'Put before the opening prompt of every worker launched in this project, by you or the coordinator. Blank: nothing is added.' },
      restartResumeField(p),
    ]).concat(economyFields(p, presets, function (node) {
      var form = node.closest('form');
      return form && form.querySelector('[name="stop_idle_workers_after_minutes"]');
    })).concat([
      coordinatorTierField(p),
      trustOwnField(p),
      // The Work page's archive of done items (work.md, "The Work page", Archived done items).
      { name: 'done_keep_days', label: 'Keep done items on the board for (days)', type: 'number', min: 0, max: 3650, value: p.done_keep_days === undefined ? 7 : p.done_keep_days,
        help: 'Days from when an item was closed (or last changed). Older done items are archived: left out of Columns, List and Radar until you show them. 0: archive every done item. Nothing changes in the tracker or the task files.' },
      { name: 'done_max_items', label: 'Show at most this many done items', type: 'number', min: 0, max: 1000, value: p.done_max_items === undefined ? 20 : p.done_max_items,
        help: 'The newest first, in each lane of Columns and List, and in total on the radar. The rest are archived as well.' },
      { name: 'streams_from_tracker', label: 'Linear projects without a stream', type: 'select', value: p.streams_from_tracker || 'propose',
        options: [['propose', 'Propose them: the Work page shows Make a stream'], ['create', 'Make a stream for each automatically']],
        help: 'What happens to a Linear project among the Work page’s items that no stream claims. The tracker is never changed.' },
      leadsAllowedField(p),
      { name: 'lead_depth', label: 'Lead depth', type: 'number', min: 2, max: 3, value: p.lead_depth === undefined ? 2 : p.lead_depth,
        help: 'Levels of sessions below the project’s coordinator. 2: a lead launches workers. 3: a lead may also launch one sub-lead into its stream.' },
      { name: 'max_leads', label: 'Leads at once', type: 'number', min: 1, max: 12, value: p.max_leads === undefined ? 3 : p.max_leads,
        help: 'Live leads in the project, sub-leads included. A lead counts on its machine’s cap and in the launches per hour, not against the workers.' },
      { name: 'max_leads_per_stream', label: 'Leads in one stream', type: 'number', min: 1, max: 4, value: p.max_leads_per_stream === undefined ? 1 : p.max_leads_per_stream,
        help: 'Live leads in one stream at once, sub-leads included.' },
      colorField(p),
    ]);
    return fields;
  }

  function settingsPatch(fields, v) {
    var patch = {};
    fields.forEach(function (f) {
      if (f.update) { f.update(patch); return; }
      if (f.list) {
        var picked = v[f.name].slice().sort();
        if (picked.join(',') !== f.value.slice().sort().join(',')) patch[f.name] = picked;
        return;
      }
      var now = f.type === 'number' ? Number(v[f.name]) : v[f.name].trim();
      var was = f.type === 'number' ? Number(f.value) : String(f.value === null || f.value === undefined ? '' : f.value);
      if (now !== was) patch[f.name] = f.type !== 'number' && now === '' && f.name !== 'coordinator_brief' && /^coordinator_/.test(f.name) ? null : now;
    });
    return patch;
  }

  function settingsView(host, params) {
    var gone = false, dirty = false, saving = false, groups = [], observer, saveObserver, currentHash = root.location.hash;
    var base = '#/projects/' + encodeURIComponent(params.id) + '/settings';
    var sections = [
      ['general', 'General', 'Choose how the project appears and where work starts.', ['name', 'home_repository', 'color', 'coordinator_brief']],
      ['repositories', 'Repositories', 'Manage repositories, checkout paths, and the home for new work.', []],
      ['folders', 'Folders', 'Manage the directories and access rules shared with project sessions.', []],
      ['autonomy', 'Autonomy and merging', 'Set how independently the coordinator works and who merges.', ['autonomy', 'merge_policy', 'review_policy']],
      ['limits', 'Limits and machines', 'Control worker capacity and the machines available to the coordinator.', ['allowed_machine_ids', 'max_workers', 'launches_per_hour', 'stop_idle_workers_after_minutes', 'subscription_ceiling_pct']],
      ['coordinator', 'Coordinator', 'New coordinators receive the brief: the goal, repositories, limits, tracker, memory, review policy, and rules, unless a custom opening prompt replaces it.', ['coordinator_provider', 'coordinator_tier', 'coordinator_model', 'coordinator_effort', 'coordinator_machine_id', 'coordinator_restart_resume', 'coordinator_prompt', 'brief_template']],
      ['economy', 'Models and tiers', 'Choose each tier’s model and effort, and how CodeATC spends credits. Each setting shows its default; the defaults keep how CodeATC worked before, except the coordinator’s mid tier and bugs first.', ['economy_presets', 'economy_tiers', 'economy', 'economy_escalation', 'economy_reviews', 'economy_guard']],
      ['workers', 'Workers', 'Set shared worker instructions, provider permission modes, and folder trust.', ['worker_prompt', 'claude_permission_mode', 'codex_permission_mode', 'trust_own_worktrees']],
      ['tracker', 'Tracker', 'Connect the project’s work tracker and map its states.', ['tracker_kind']],
      ['work', 'Work', 'Choose which done items the Work page keeps in view; the rest are archived, filtered out but never removed.', ['done_keep_days', 'done_max_items']],
      ['streams', 'Streams', 'Split the project’s work into streams by Linear project, label or paths. A project with no stream works as one.', ['streams_from_tracker', 'leads_allowed', 'lead_depth', 'max_leads', 'max_leads_per_stream']],
      ['memory', 'Memory', 'Choose the project memory available to sessions.', ['memory_kind']],
      ['notifications', 'Notifications', 'Choose which project alerts override global notification defaults.', []],
    ];
    var fields, form, count, save, discard, error, panels, links, saveBar, sectionScrollVersion = 0, activeSection = 'general';
    var positioning = true, positionFrame = null, shown = null;
    // pendingSection is the section the owner asked for, by opening a deep link or a section link, until the page is
    // positioned there. A rebuild before that positions it; a later one (a live event, the fallback poll, Save, Discard)
    // keeps the owner's scroll and highlighted section.
    var pendingSection = new URLSearchParams(root.location.hash.split('?')[1] || '').get('section');
    function patch() {
      var values = {};
      groups.forEach(function (g) { Object.assign(values, g.values()); });
      return settingsPatch(fields, values);
    }
    function changed() {
      fields.forEach(function (f) { if (f.refresh) f.refresh(); });
      var n = Object.keys(patch()).length;
      dirty = n > 0;
      saveBar.classList.toggle('hidden', !dirty);
      count.textContent = n + ' unsaved change' + (n === 1 ? '' : 's');
      save.disabled = saving || !dirty;
      discard.disabled = saving || !dirty;
    }
    function selectSection(id, scroll) {
      if (scroll) { positionSection(id); return; }
      var panel = panels && panels[id];
      if (!panel) return;
      links.forEach(function (link) {
        if (link.dataset.section === id) {
          link.setAttribute('aria-current', 'location');
          if (root.innerWidth <= 720) {
            var rail = link.parentElement, item = link.getBoundingClientRect(), bounds = rail.getBoundingClientRect();
            if (item.left < bounds.left || item.right > bounds.right) rail.scrollLeft += item.left + item.width / 2 - bounds.left - bounds.width / 2;
          }
        }
        else link.removeAttribute('aria-current');
      });
      activeSection = id;
      currentHash = base + '?section=' + id;
      root.history.replaceState(root.history.state, '', currentHash);
    }
    // Keep navigation intent separate from scroll-spy updates until fonts and layout are ready.
    function positionSection(id) {
      if (!sections.some(function (section) { return section[0] === id; })) id = 'general';
      positioning = true;
      pendingSection = id;
      var version = ++sectionScrollVersion;
      root.cancelAnimationFrame(positionFrame);
      currentHash = base + '?section=' + id;
      root.history.replaceState(root.history.state, '', currentHash);
      var panel = panels && panels[id];
      if (!panel) return;
      function current() { return !gone && version === sectionScrollVersion && panel.isConnected && root.location.hash === currentHash; }
      Promise.resolve(document.fonts ? document.fonts.ready : null).then(function () {
        var previous = '', stable = 0;
        function settle() {
          if (!current()) return;
          var rect = panel.getBoundingClientRect();
          var layout = [rect.top + root.scrollY, rect.height, document.documentElement.scrollHeight, root.innerWidth, root.innerHeight].join(',');
          stable = layout === previous ? stable + 1 : 0;
          previous = layout;
          if (stable < 2) { positionFrame = root.requestAnimationFrame(settle); return; }
          panel.scrollIntoView({ block: 'start', behavior: 'instant' });
          positionFrame = root.requestAnimationFrame(function () {
            if (!current()) return;
            var margin = parseFloat(root.getComputedStyle(panel).scrollMarginTop) || 0;
            var target = panel.getBoundingClientRect().top + root.scrollY - margin;
            var maximum = Math.max(0, document.documentElement.scrollHeight - root.innerHeight);
            if (Math.abs(root.scrollY - Math.max(0, Math.min(target, maximum))) > 1) {
              stable = 0; previous = ''; positionFrame = root.requestAnimationFrame(settle); return;
            }
            selectSection(id, false);
            positioning = false;
            pendingSection = null;
          });
        }
        if (current()) positionFrame = root.requestAnimationFrame(settle);
      });
    }
    function showError(e) {
      if (gone) return;
      error.textContent = '';
      form.querySelectorAll('.field-error').forEach(function (n) { n.remove(); });
      var message = UI.messageOf(e), named = e.detail && e.detail.field;
      if (!named) named = Object.keys(patch()).find(function (key) { return message.indexOf(key) >= 0; });
      var target;
      groups.some(function (g) {
        target = g.find(named) || g.find(named && named.indexOf('tracker_') === 0 ? 'tracker_kind' : named && named.indexOf('memory_') === 0 ? 'memory_kind' : named);
        return !!target;
      });
      if (target) {
        target.wrap.appendChild(h('span', { class: 'form-error field-error', role: 'alert', text: message }));
        target.wrap.scrollIntoView({ block: 'center' });
      } else error.textContent = message;
    }
    function resourcePanel(section, project, machines) {
      function browse(place) { root.location.hash = root.LabBrowse.href(project.id, place); }
      var node = section[0] === 'repositories'
        ? repositoriesPanel(project, machines, refreshResources, browse)
        : root.LabFolders.panel(project, machines, refreshResources, browse);
      node.insertBefore(h('p', { class: 'help', text: section[2] }), node.children[1]);
      return node;
    }
    function refreshResources() {
      if (!dirty) return load();
      return API.project(params.id).then(function (result) {
        if (gone) return;
        var project = result.project || result;
        return S.context().then(function (ctx) {
          if (gone) return;
          sections.slice(1, 3).forEach(function (section) {
            var next = resourcePanel(section, project, ctx.machines.filter(function (m) { return m.status !== 'revoked'; }));
            var panel = panels[section[0]];
            U.clear(panel);
            while (next.firstChild) panel.appendChild(next.firstChild);
          });
        });
      }).catch(showError);
    }
    function load(force) {
      if (dirty && !force || saving && !force) return Promise.resolve();
      return Promise.all([API.project(params.id), S.context()]).then(function (r) {
        if (gone || dirty && !force) return;
        var p = r[0].project || r[0];
        // A refresh that reads what is already on the page (a reconnect, the poll, an event for another field) leaves
        // the form alone, so a Test connection result, focus and scroll survive; Discard and Save always rebuild.
        // The ceiling of a worker cap rides along with the project (console-api.md, "Economy presets"); a change of it
        // redraws the form, whose help and check name it.
        var ceiling = r[0].project_worker_cap_max;
        var signature = settingsSignature(p, r[1].machines) + '|' + ceiling;
        if (!force && signature === shown && form && form.isConnected) return;
        shown = signature;
        positioning = true;
        var keptScroll = root.scrollY;
        sectionScrollVersion += 1;
        root.cancelAnimationFrame(positionFrame);
        if (observer) observer.disconnect();
        if (saveObserver) saveObserver.disconnect();
        fields = settingsFields(p, r[1].machines.filter(function (m) { return m.status !== 'revoked'; }), r[0].economy_presets, ceiling);
        groups = []; panels = {}; links = [];
        U.clear(host);
        host.appendChild(h('div', { class: 'page-head' }, h('div', null,
          h('p', { class: 'crumbs' }, UI.link('#/projects', 'Projects'), ' / ', UI.link('#/projects/' + encodeURIComponent(p.id), p.slug), ' / Settings'),
          h('p', { class: 'settings-phone-crumb help', text: 'Settings' }),
          h('h1', null, h('span', { class: 'settings-title-prefix', text: 'Settings · ' }), p.name || p.slug))));
        var nav = h('nav', { class: 'settings-nav', 'aria-label': 'Settings sections' });
        form = h('form', { class: 'project-settings-form' });
        var ready = [];
        sections.forEach(function (section) {
          var specs = section[3].map(function (name) { return fields.find(function (f) { return f.name === name; }); }).filter(Boolean);
          var group = UI.fieldGroup(specs);
          groups.push(group);
          specs.forEach(function (f) {
            if (f.type === 'custom' || f.type === 'textarea') group.find(f.name).wrap.classList.add('settings-full');
          });
          var panel;
          if (section[0] === 'notifications' && root.LabNotifications) {
            panel = root.LabNotifications.render(form, p.id, { help: section[2] });
            ready.push(panel.atcReady);
          } else if (section[0] === 'streams' && root.LabStreams) {
            panel = UI.panel(section[1], h('div', null, h('p', { class: 'help', text: section[2] }), group.node, root.LabStreams.panel(p, ceiling)));
          } else panel = section[0] === 'repositories' || section[0] === 'folders'
            ? resourcePanel(section, p, r[1].machines.filter(function (m) { return m.status !== 'revoked'; }))
            : UI.panel(section[1], h('div', null, h('p', { class: 'help', text: section[2] }), group.node));
          panel.id = 'settings-' + section[0];
          panels[section[0]] = panel;
          form.appendChild(panel);
          var link = h('a', { href: base + '?section=' + section[0], 'data-section': section[0], text: section[1], onclick: function (e) { e.preventDefault(); selectSection(section[0], true); } });
          links.push(link); nav.appendChild(link);
        });
        count = h('span', { class: 'grow', role: 'status' });
        error = h('span', { class: 'form-error', role: 'alert' });
        discard = h('button', { class: 'btn', type: 'button', text: 'Discard', onclick: function () { load(true).catch(showError); } });
        save = h('button', { class: 'btn primary', type: 'submit', text: 'Save' });
        saveBar = h('div', { class: 'settings-save hidden', role: 'region', 'aria-label': 'Unsaved project settings' },
          h('div', { class: 'settings-save-actions' }, error, count, discard, save));
        form.appendChild(saveBar);
        host.appendChild(h('div', { class: 'settings-layout' }, nav, form));
        saveObserver = new root.ResizeObserver(function () {
          host.style.setProperty('--settings-save-height', saveBar.getBoundingClientRect().height + 'px');
        });
        saveObserver.observe(saveBar);
        function grow(text) {
          var bytes = new TextEncoder().encode(text.value).length;
          text.nextElementSibling.textContent = bytes.toLocaleString() + ' / 65,536 bytes';
          text.setCustomValidity(bytes > 65536 ? 'Use at most 65,536 bytes.' : '');
          text.style.height = 'auto'; text.style.height = text.scrollHeight + 'px';
        }
        form.querySelectorAll('textarea').forEach(function (text) {
          text.after(h('span', { class: 'help prompt-count', 'aria-live': 'polite' }));
          text.addEventListener('input', function () { grow(text); }); grow(text);
        });
        form.addEventListener('input', changed);
        form.addEventListener('change', changed);
        form.addEventListener('click', function () { root.queueMicrotask(changed); });
        form.addEventListener('submit', function (e) {
          e.preventDefault();
          if (saving || !dirty) return;
          var changes = patch();
          if (changes.color !== undefined && U.normalizeColor(changes.color) === null) { showError(new Error('color: A colour is # and six hex digits, such as #2563eb.')); return; }
          var capProblem = changes.max_workers === undefined ? '' : workerCapProblem(changes.max_workers, p.max_workers, ceiling);
          if (capProblem) { showError(new Error(capProblem)); return; }
          saving = true; changed(); error.textContent = '';
          API.updateProject(p.id, changes).then(function () { return load(true); }).catch(showError).finally(function () { saving = false; if (!gone) changed(); });
        });
        dirty = false; changed();
        var renderedForm = form;
        Promise.all(ready).then(function () {
          if (gone || form !== renderedForm || root.location.hash.split('?')[0] !== base) return;
          if (pendingSection !== null) { positionSection(pendingSection); return; }
          var version = sectionScrollVersion;
          function current() { return !gone && form === renderedForm && version === sectionScrollVersion && root.location.hash === currentHash; }
          // Restoring before layout settles lets font loading and scroll anchoring move the viewport afterward.
          // Keep the navigation unselected until the same readiness conditions as a section link have been met.
          Promise.resolve(document.fonts ? document.fonts.ready : null).then(function () {
            var previous = '', stable = 0;
            function restoreScroll() {
              if (!current()) return;
              var rect = renderedForm.getBoundingClientRect();
              var layout = [rect.top + root.scrollY, rect.height, document.documentElement.scrollHeight, root.innerWidth, root.innerHeight].join(',');
              stable = layout === previous ? stable + 1 : 0;
              previous = layout;
              if (stable < 2) { positionFrame = root.requestAnimationFrame(restoreScroll); return; }
              root.scrollTo(0, keptScroll);
              selectSection(activeSection, false);
              positioning = false;
            }
            if (current()) positionFrame = root.requestAnimationFrame(restoreScroll);
          });
        });
        observer = new root.IntersectionObserver(function () {
          if (gone || form !== renderedForm || positioning || root.location.hash !== currentHash) return;
          var line = root.innerHeight * 0.15;
          var current = panels[activeSection] && panels[activeSection].getBoundingClientRect();
          if (current && current.top >= line && current.bottom <= root.innerHeight) return;
          var visible = sections.find(function (section) {
            var rect = panels[section[0]].getBoundingClientRect();
            return rect.bottom > line && rect.top < root.innerHeight;
          });
          if (visible) selectSection(visible[0], false);
        }, { rootMargin: '-15% 0px -65% 0px' });
        Object.keys(panels).forEach(function (key) { observer.observe(panels[key]); });
      });
    }
    function beforeUnload(e) { if (dirty) { e.preventDefault(); e.returnValue = ''; } }
    host.atcSettingsSection = function (section) { selectSection(section, true); };
    host.atcBeforeLeave = function () {
      if (!dirty || root.confirm('Discard unsaved project settings?')) return true;
      root.history.replaceState(root.history.state, '', currentHash);
      return false; };
    root.addEventListener('beforeunload', beforeUnload);
    load().catch(function (e) { if (!gone) host.appendChild(UI.errorBox(e)); });
    var stop = Live.watch({ types: ['project.'], every: 30000 }, function () { load().catch(function () {}); });
    return function () { gone = true; sectionScrollVersion += 1; root.cancelAnimationFrame(positionFrame); stop(); if (observer) observer.disconnect(); if (saveObserver) saveObserver.disconnect(); host.style.removeProperty('--settings-save-height'); root.removeEventListener('beforeunload', beforeUnload); delete host.atcBeforeLeave; delete host.atcSettingsSection; };
  }

  function projectsView(host) {
    var body = h('div', null, UI.loading());
    host.appendChild(h('div', { class: 'page-head' }, h('h1', { text: 'Projects' }),
      h('div', { class: 'btn-row' },
        UI.action('button', { class: 'btn', type: 'button', text: 'Refresh work', title: 'Read every project’s tracker once', onclick: function () {
          UI.run(API.refreshWorkSummaries()).then(function (res) {
            if (!res) return;
            UI.toast(res.projects ? 'Reading ' + res.projects + ' trackers…' : 'No project has a tracker to read.');
            [3000, 10000].forEach(function (ms) { root.setTimeout(load, ms); });
          });
        } }),
        h('button', { class: 'btn primary', type: 'button', text: 'New project', onclick: function () { createDialog().then(function (r) { if (r) load(); }); } }))));
    host.appendChild(body);

    function load() {
      return Promise.all([
        API.projects(),
        API.sessions({ live: '1', limit: 1000 }).then(function (r) { return r.sessions || []; }, function () { return []; }),
        API.approvals('pending').then(function (r) { return r.approvals || []; }, function () { return []; }),
        API.workSummaries().then(function (r) { return r.summaries || []; }, function () { return []; }),
      ]).then(function (r) {
        var summaries = {};
        r[3].forEach(function (w) { summaries[w.project_id] = w; });
        var restore = UI.captureState(host);
        U.clear(body);
        var live = {}, workers = {}, pending = {};
        r[1].forEach(function (s) {
          if (!s.project_id) return;
          live[s.lane_id] = s;
          if (s.role === 'worker') workers[s.project_id] = (workers[s.project_id] || 0) + 1;
        });
        r[2].forEach(function (a) { pending[a.project_id] = (pending[a.project_id] || 0) + 1; });
        body.appendChild(UI.table([
          { label: 'Project', cls: 'main', cell: function (p) { return h('div', { class: 'proj-title' }, UI.projectDot(p), h('div', null, UI.link('#/projects/' + p.id, p.name || p.slug), h('div', { class: 'sub', text: p.slug }))); } },
          { label: 'Autonomy', cell: function (p) { return h('span', null, UI.badge(p.autonomy, AUTONOMY_KIND[p.autonomy]), p.paused ? UI.badge('paused', 'bad') : null); } },
          { label: 'Coordinator', cell: function (p) {
            var s = p.coordinator_lane_id ? live[p.coordinator_lane_id] : null;
            if (s) return h('span', null, UI.providerBadge(s.provider), ' ', UI.link(U.sessionHref(s), 'on ' + s.machine_name), ' ', UI.stateBadge(s.state));
            return p.coordinator_lane_id ? 'ended' : 'none';
          } },
          { label: 'Workers', cell: function (p) { return (workers[p.id] || 0) + ' / ' + p.max_workers; } },
          { label: 'Approvals', cell: function (p) { return pending[p.id] ? UI.badge(String(pending[p.id]), 'warn') : ''; } },
          // The Work column links to the project's Work page, with the summary as its text.
          { label: 'Work', cell: function (p) {
            var href = '#/projects/' + encodeURIComponent(p.id) + '/work';
            if (p.tracker_kind === 'none') return UI.link(href, 'Work', 'work-summary-link');
            var w = summaries[p.id];
            if (!w) return h('a', { class: 'work-summary-link sub', href: href, text: 'not read yet' });
            return h('a', { class: 'work-summary work-summary-link', href: href }, w.error_code ? UI.badge(w.error_code.replace(/_/g, ' '), 'warn') : null, root.LabWork.summaryText(w, Date.now()));
          } },
        ], (r[0].projects || []).filter(function (p) { return !p.archived_at; }), { empty: 'No project yet. Create one to launch work into it.' }));
        restore();
      }, function (e) { U.clear(body); body.appendChild(UI.errorBox(e)); });
    }
    load();
    return Live.watch({ types: ['project.', 'approval.', 'session.', 'launch.'], every: 30000 }, load);
  }

  // projectView is a project's page. Its address names the project by ID or by slug (the Files tab, a Work item's file
  // link and Open in Files write the slug), but the sessions, approvals, events, messages and launch queue it reads
  // are filtered by the project's ID: it reads the project first, and builds the page on its ID.
  function projectView(host, params) {
    var page = null, gone = false, stopWatch = null;
    var wait = h('div', null, UI.loading());
    host.appendChild(wait);
    function show(e) {
      U.clear(wait);
      wait.appendChild(h('div', { class: 'page-head' }, h('h1', { text: 'Project' })));
      wait.appendChild(UI.errorBox(e && e.status === 404 ? 'This project is not known to the console.' : e));
    }
    // A failed read other than a 404 (a 502 while atc-tower restarts, a network not yet up) is tried again with the
    // page's other reads: on the feed's events, when it reconnects, and every 30 seconds. A 404 is final.
    var attempt = projectResolver(function () { return API.project(params.id); }, {
      found: function (p, r) {
        if (stopWatch) stopWatch();
        stopWatch = null;
        if (gone) return;
        host.removeChild(wait);
        page = projectPage(host, { id: p.id, query: params.query, project: r });
      },
      failed: function (e) { if (!gone) show(e); },
    });
    stopWatch = Live.watch({ types: ['project.'], every: 30000 }, attempt);
    attempt();
    return function () { gone = true; if (stopWatch) stopWatch(); if (page) page(); };
  }

  // projectPage draws the page of the project whose ID is params.id (console-api.md, "Projects in the UI"): the
  // header, the sticky tab bar, and the chosen tab. Sessions, Inbox, Files and Activity's stats are built once and kept
  // between visits and refreshes; Overview, Approvals, Activity's history and Setup are drawn again on each refresh.
  function projectPage(host, params) {
    var id = params.id;
    var PP = root.LabProjectPage;
    var query = params.query || {};
    var tab = PP.logic.tabOf(query, PP.keptTab(id));
    var head = h('div', { class: 'phead-host' }, UI.loading());
    var panel = h('div', { class: 'project-tab-panel', id: 'project-tab-panel', role: 'tabpanel' });
    var bar = PP.tabBar({ id: id }, function (key) { pick(key, true); });
    host.appendChild(head);
    host.appendChild(bar.node);
    host.appendChild(panel);
    // The threads of the project's sessions and of its project: and coordinator: addresses: the Inbox tab.
    var messages = root.LabMessages.threadsPanel({ project: id }, { empty: 'No message in this project yet.', active: function () { return !gone && tab === 'inbox'; } });
    // The project's sessions, with the Sessions page's filters, order and cards; made once, so a refresh keeps its
    // choices, scroll and focus.
    var coordinatorLane = '';
    var sessionsList = S.sessionList({ key: 'lab-ui-project-sessions', project: id, views: true, active: function () { return !gone && tab === 'sessions'; }, empty: 'No live session in this project.', coordinator: function () { return coordinatorLane; } });
    // The Stats panel is built once, when Activity is first shown; each refresh updates its live tiles in place.
    var stats = null;
    // The Files tab (files.md, "UI") reads the project's files only while it is shown; a link opens it at a place.
    var browse = null;
    var data = null, drawn = '';
    // The week's stats (the header's estimate, the Overview's Spend) are read when the page opens and at most every 5
    // minutes, as the Stats panel reads; the console's time zone, which says what "today" is, once.
    var week = { at: 0, cost: null, stats: null };
    var zone = null;

    function confirmStop(p) {
      return UI.form({
        title: 'Stop the workers of ' + p.name,
        danger: true,
        submit: 'Stop workers',
        intro: 'Every worker of the project is stopped now. Worktrees stay for inspection. The coordinator keeps running.',
        onSubmit: function () { return API.stopProjectWorkers(p.id); },
      }).then(function (res) { if (res) UI.toast('Workers are being stopped.'); return res; });
    }

    // openFiles shows the Files tab at a place (a checkout's or a folder's Browse on Setup).
    function openFiles(place) {
      if (!browse) return;
      pick('files', true);
      browse.open(place);
      bar.node.scrollIntoView({ block: 'nearest' });
    }

    // pick shows a tab. byOwner is a click or a key: the tab is kept for this project and put in the address.
    function pick(key, byOwner) {
      if (!PP.logic.isTab(key)) key = PP.logic.DEFAULT_TAB;
      var changed = key !== drawn;
      tab = key;
      bar.select(key, byOwner);
      if (byOwner) {
        PP.keepTab(id, key);
        var to = PP.logic.tabHash(id, key);
        if (root.location.hash !== to && root.history && root.history.replaceState) root.history.replaceState(root.history.state, '', to);
      }
      if (!data) return;
      if (changed || REDRAWN[key]) draw();
      if (changed) {
        if (key === 'sessions') sessionsList.show();
        if (key === 'inbox') messages.reload();
        if (key === 'activity' && stats) stats.refresh();
        if (key === 'overview' || key === 'inbox') load();
      }
    }
    var REDRAWN = { overview: true, approvals: true, activity: true, setup: true };

    // setupRoles opens Setup at its Roles panel (Crew's Roles link).
    function setupRoles() {
      pick('setup', true);
      var at = panel.querySelector('.psetup-roles');
      if (at && at.scrollIntoView) at.scrollIntoView({ block: 'start', behavior: 'smooth' });
    }

    // draw puts the chosen tab's content in the panel.
    function draw() {
      var d = data, p = d.project;
      var restore = drawn === tab ? UI.captureState(panel) : null;
      if (drawn === 'files' && tab !== 'files' && browse) browse.hide();
      if (drawn === 'sessions' && tab !== 'sessions') sessionsList.hide();
      U.clear(panel);
      panel.setAttribute('aria-labelledby', 'project-tab-' + tab);
      if (tab === 'overview') overview(d).forEach(function (n) { panel.appendChild(n); });
      else if (tab === 'sessions') panel.appendChild(h('section', { class: 'panel ptab-panel' }, sessionsList.node));
      else if (tab === 'inbox') panel.appendChild(messages.node);
      else if (tab === 'approvals') approvalsTab(d).forEach(function (n) { panel.appendChild(n); });
      else if (tab === 'files') {
        panel.appendChild(h('section', { class: 'panel ptab-panel' }, browse.node));
        if (drawn !== 'files') browse.show();
      } else if (tab === 'activity') {
        if (!stats) stats = root.LabStats.projectPanel(p, { active: function () { return !gone && tab === 'activity'; } });
        stats.update({ project: p, sessions: d.sessions, approvals: d.approvals, ctx: d.ctx });
        panel.appendChild(h('div', { class: 'pactivity' }, stats.node, PP.activityHistory(d.events)));
      } else if (tab === 'setup') panel.appendChild(setupTab(d));
      drawn = tab;
      if (restore) restore();
    }

    function queuePanel(d) { return root.LabLaunch.queuePanel(d.queue, load); }
    function approvalsPanel(d) { return d.approvals.length ? UI.panel('Waiting for your approval', root.LabControl.approvalList(d.approvals, d.ctx, load)) : null; }
    // overview is the project at a glance (project-overview.js): what needs the owner, the work, the crew, and the side
    // column.
    function overview(d) {
      var p = d.project;
      var machines = d.ctx.machines.filter(function (m) { return m.status !== 'revoked'; });
      return [root.LabProjectOverview.overview(Object.assign({ stats: week.stats, zone: zone, now: Date.now() }, d), {
        pick: function (key) { pick(key, true); bar.node.scrollIntoView({ block: 'nearest' }); },
        setupRoles: setupRoles,
        startCoordinator: function (restart) { confirmStart(p, machines, restart).then(function (res) { if (res) load(); }); },
        message: function () { S.messageDialog('coordinator:' + p.slug, 'the coordinator of ' + p.slug); },
        resume: function () { UI.run(API.resumeProject(p.id), 'Project resumed.').then(load); },
      })];
    }
    // setupTab is the Roles panel with the coordinator's card (roles.md, "UI"), then the settings read-only.
    function setupTab(d) {
      var machines = d.ctx.machines.filter(function (m) { return m.status !== 'revoked'; });
      var roles = root.LabRoles.panel(d.project, coordinatorPanel(d.project, d.sessions, machines, load), d.sessions, d.ctx.machines, load);
      roles.classList.add('psetup-roles');
      return h('div', { class: 'psetup-tab' }, roles, PP.setup(d.project, d.ctx.machines, openFiles));
    }
    function approvalsTab(d) {
      var nodes = [queuePanel(d), approvalsPanel(d)].filter(Boolean);
      return nodes.length ? nodes : [h('p', { class: 'note empty', text: 'Nothing in this project waits for your approval.' })];
    }

    function drawHead(d) {
      var p = d.project;
      var work = p.tracker_kind && p.tracker_kind !== 'none' && d.summary ? root.LabWork.summaryText(d.summary, Date.now()) : '';
      var restore = UI.captureState(head);
      U.clear(head);
      head.appendChild(PP.header(p, {
        line: PP.logic.stateLine(p, d.sessions, work, week.cost),
        onLaunch: function () { S.launchDialog(d.ctx, { project: p.slug }); },
        onPause: function () { UI.run(API.pauseProject(p.id), 'Project paused.').then(load); },
        onResume: function () { UI.run(API.resumeProject(p.id), 'Project resumed.').then(load); },
        onStop: function () { confirmStop(p).then(load); },
      }));
      restore();
    }

    function weekRead() {
      if (week.at && Date.now() - week.at < 300000) return Promise.resolve();
      week.at = Date.now();
      return API.projectStats(id, '7d').then(function (r) { week.cost = PP.logic.weekCost(r); week.stats = r; }, function () { /* the line leaves it out */ });
    }
    function zoneRead() {
      if (zone !== null) return Promise.resolve();
      return API.settings().then(function (r) { zone = (r.settings && r.settings.time_zone) || ''; }, function () { zone = ''; });
    }

    // The first read is the one projectView made to resolve the address; later refreshes read the project again.
    var first = params.project || null;
    function load() {
      var fresh = first ? Promise.resolve(first) : API.project(id);
      first = null;
      return Promise.all([
        fresh, S.context(),
        API.sessions({ project: id, live: '1', limit: 1000 }).then(function (r) { return r.sessions || []; }),
        API.approvals('pending').then(function (r) { return (r.approvals || []).filter(function (a) { return a.project_id === id; }); }),
        API.eventsFor('project', id).catch(function () { return []; }),
        API.launchQueue({ project: id }),
        API.workSummaries().then(function (r) { return (r.summaries || []).filter(function (w) { return w.project_id === id; })[0] || null; }, function () { return null; }),
        weekRead(),
        // What waits for the owner (the Overview's Needs you, the Inbox tab's count): the project's requests at the
        // owner and the threads of its inbox messages that need the owner's answer.
        (tab === 'overview' || tab === 'inbox') ? root.LabProjectOverview.logic.attentionPages(API.requests, 'requests', { state: 'at_owner', project: id, limit: 100 }) : Promise.resolve(data ? data.requests : []),
        (tab === 'overview' || tab === 'inbox') ? root.LabProjectOverview.logic.attentionPages(API.inbox, 'messages', { project: id, limit: 100 }).then(root.LabProjectOverview.logic.waitingThreads) : Promise.resolve(data ? data.threads : []),
        zoneRead(),
      ]).then(function (r) {
        // A read that answers after the page was left draws nothing and builds no panel (console-api.md, "Leaving a page").
        if (gone) return;
        var p = r[0].project || r[0];
        data = { project: p, ctx: r[1], sessions: r[2], approvals: r[3], events: r[4], queue: r[5].entries || [], summary: r[6], requests: r[8], threads: r[9] };
        drawHead(data);
        bar.counts({ sessions: { n: data.sessions.length }, inbox: { n: data.threads.length, hot: true }, approvals: { n: data.approvals.length + data.queue.length, hot: true } });
        sessionsList.setContext(data.ctx);
        coordinatorLane = p.coordinator_lane_id || '';
        if (!browse) {
          browse = root.LabBrowse.panel(p);
          if (query.tab === 'files') browse.open(query);
        }
        browse.update(p);
        if (stats) stats.update({ project: p, sessions: data.sessions, approvals: data.approvals, ctx: data.ctx });
        if (drawn !== tab || REDRAWN[tab]) draw();
      }, function (e) {
        if (gone) return;
        // The panel is cleared, so no tab is drawn: the next read that succeeds draws the chosen tab again, with its kept panel.
        if (drawn === 'files' && browse) browse.hide();
        if (drawn === 'sessions') sessionsList.hide();
        drawn = '';
        data = null;
        U.clear(panel); U.clear(head);
        head.appendChild(h('h1', { text: 'Project' }));
        panel.appendChild(UI.errorBox(e.status === 404 ? 'This project is not known to the console.' : e));
      });
    }
    var gone = false;
    bar.select(tab, false);
    load();
    var stop = Live.watch({ types: ['project.', 'approval.', 'session.', 'launch.'], every: 30000 }, load);
    return function () { gone = true; stop(); messages.stop(); sessionsList.stop(); if (stats) stats.stop(); if (browse) browse.stop(); };
  }

  // workView is a project's Work page (work.md, "The Work view"): its tracker as a list, columns or a radar, at the
  // page's full width. The panel reads the tracker while the page is open.
  function workView(host, params) {
    var id = params.id;
    var head = h('div', { class: 'page-head page-head-views' }, h('h1', { text: 'Work' }));
    var body = h('div', null, UI.loading());
    host.appendChild(head);
    host.appendChild(body);
    var work = null, gone = false, stopWatch = null;
    Promise.all([API.project(id), S.context()]).then(function (r) {
      if (gone) return;
      var p = r[0].project || r[0];
      U.clear(head);
      head.appendChild(h('div', { class: 'head-main' },
        h('p', { class: 'crumbs' }, UI.link('#/projects', 'Projects'), ' / ', UI.link('#/projects/' + encodeURIComponent(p.id), p.slug), ' / Work'),
        h('h1', null, UI.projectDot(p), 'Work · ' + (p.name || p.slug))));
      U.clear(body);
      work = root.LabWork.panel(p, params.query);
      head.appendChild(work.headerControls);
      work.setContext(r[1]);
      body.appendChild(h('section', { class: 'panel work-page' }, work.node));
      work.show();
      // The page reads the project again when it changes elsewhere: its archive limits and its autonomy reach the panel.
      stopWatch = Live.watch({ types: ['project.'], every: 30000 }, function () {
        API.project(id).then(function (again) { if (!gone && work) work.update(again.project || again); }, function () { /* the next change reads again */ });
      });
    }, function (e) {
      U.clear(body);
      body.appendChild(UI.errorBox(e.status === 404 ? 'This project is not known to the console.' : e));
    });
    return function () { gone = true; if (stopWatch) stopWatch(); if (work) work.stop(); };
  }

  root.LabProjects = { projectsView: projectsView, projectView: projectView, workView: workView, settingsView: settingsView,
    economyFields: economyFields };
})(typeof window !== 'undefined' ? window : globalThis);
