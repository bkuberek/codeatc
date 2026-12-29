// Launch options and resuming (terminal.md, "Launch options" and "Resuming a conversation"; console-api.md, "Launch
// options in the UI" and "Resuming in the UI"): the closed "Options" section of every launch dialog, the reasons a
// coordinator's conversation can or cannot be resumed, the resume notice, the facts a session page and an approval
// card show, and the Resume here dialog. The pure functions run under `node --test web/app` too.
(function (root) {
  'use strict';

  var MAX_ADD_DIRS = 8;
  var MAX_MARKERS = 16;
  var MARKER = /^[A-Za-z0-9._+-]{1,64}$/;
  // CONTROL is any control character, which no path may hold.
  var CONTROL = /[\u0000-\u001f\u007f-\u009f]/;

  // dirProblem says what is wrong with an extra directory, as the console's shape check does, or '' when nothing is.
  function dirProblem(dir) {
    if (dir.charAt(0) !== '/') return dir + ' is not an absolute path';
    if (dir.length > 1024) return dir + ' is longer than 1024 bytes';
    if (CONTROL.test(dir)) return dir + ' holds a control character';
    if (dir !== '/' && (/\/$/.test(dir) || /\/\//.test(dir) || dir.split('/').some(function (p) { return p === '.' || p === '..'; }))) {
      return dir + ' is not a clean path: no . or .., no double or trailing slash';
    }
    return '';
  }

  // markersOf reads the comma-separated project root markers of the form.
  function markersOf(text) {
    return String(text || '').split(',').map(function (m) { return m.trim(); }).filter(Boolean);
  }

  // optionsBody turns the Options section's values into the launch options of a request: add_dirs and, for Codex,
  // codex_config.project_root_markers. It throws an Error that names what is wrong, before anything is sent; the
  // console checks the places a path may point to. replace is true where named options replace the last ones (a
  // relaunch, a coordinator's restart), so that empty lists are sent to clear them.
  function optionsBody(dirs, markersText, provider, replace) {
    var out = {};
    var list = (dirs || []).map(function (d) { return String(d).trim(); }).filter(Boolean);
    if (list.length > MAX_ADD_DIRS) throw new Error('At most ' + MAX_ADD_DIRS + ' extra directories.');
    list.forEach(function (d, i) {
      var problem = dirProblem(d);
      if (problem) throw new Error(problem + '.');
      if (list.indexOf(d) !== i) throw new Error(d + ' is named twice.');
    });
    if (list.length || replace) out.add_dirs = list;
    var markers = markersOf(markersText);
    if (provider === 'codex') {
      if (markers.length > MAX_MARKERS) throw new Error('At most ' + MAX_MARKERS + ' project root markers.');
      markers.forEach(function (m) {
        if (!MARKER.test(m) || m === '.' || m === '..') throw new Error(m + ' is not a file or directory name of A-Z a-z 0-9 . _ + -.');
      });
      if (markers.length) out.codex_config = { project_root_markers: markers };
      else if (replace) out.codex_config = {};
    }
    return out;
  }

  // optionsFacts are the rows a session page or an approval card shows of launch options.
  function optionsFacts(opts) {
    opts = opts || {};
    var config = opts.codex_config || {};
    return [
      ['Extra directories', (opts.add_dirs || []).join(', ')],
      ['Codex settings', Object.keys(config).sort().map(function (k) {
        var v = config[k];
        return k + ' = ' + (Array.isArray(v) ? v.join(', ') : String(v));
      }).join('; ')],
    ];
  }

  // resumeNotice is the console's own notice to a resumed coordinator (coordinators.md, "Opening prompts").
  function resumeNotice(generation, endReason) {
    return 'The console restarted you as generation ' + generation + ' of this session, resuming your conversation, after the previous one ended (' +
      (endReason || 'unknown') + '). Check your workers with atc_sessions and your messages, then go on where you left off.';
  }

  // coordinatorResume says whether the owner's restart may resume the ended coordinator lane, and how the dialog
  // shows it: possible, the reason it is not (the last resume failed, no provider session ID), ticked when the project's
  // coordinator_restart_resume is on and it is possible, and the last generation's context use.
  function coordinatorResume(session, generations, project) {
    var out = { possible: false, reason: '', checked: false, contextPct: null };
    if (!session || session.kind !== 'managed' || session.state !== 'ended') { out.reason = 'no ended coordinator the console launched'; return out; }
    var last = (generations || []).reduce(function (a, g) { return !a || g.generation > a.generation ? g : a; }, null);
    if (last && last.start_reason === 'resume' && session.end_reason === 'launch_failed') out.reason = 'the last resume failed';
    else if (!session.provider_session_id) out.reason = 'no provider session ID';
    out.possible = !out.reason;
    out.checked = out.possible && !!(project && project.coordinator_restart_resume);
    out.contextPct = typeof session.context_pct === 'number' ? session.context_pct : null;
    return out;
  }

  // resumeHereState says whether an ended observed session offers Resume here, and why it is off: one that ended
  // dormant may be taken up again by its Codex app-server daemon.
  function resumeHereState(s) {
    if (!s || s.kind !== 'observed' || s.state !== 'ended' || !s.provider_session_id || !s.cwd) return { shown: false, reason: '' };
    if (s.end_reason === 'dormant') return { shown: true, reason: 'It ended dormant: its Codex app-server daemon still runs and could take the thread up again.' };
    return { shown: true, reason: '' };
  }

  // relaunchApprovalTitle is how an approval of kind relaunch reads.
  function relaunchApprovalTitle(req) {
    return 'Relaunch ' + (req.handle || req.lane_id || 'the worker') + ' as generation ' + ((req.generation || 0) + 1);
  }

  function effortValues(provider, current) {
    var values = ['low', 'medium', 'high', 'xhigh', 'max'];
    if (provider === 'codex') values = values.concat(['ultra']);
    if (provider === 'codex' && current && values.indexOf(current) < 0) values.push(current);
    return values;
  }

  function coordinatorDirectory(project, machines, settings, lane, defaultPath) {
    if (lane && (lane.launch_directory || lane.cwd)) return lane.launch_directory || lane.cwd;
    machines = machines.filter(function (m) { return !m.revoked_at; }).slice().sort(function (a, b) { return a.id < b.id ? -1 : a.id > b.id ? 1 : 0; });
    var home = (project.repositories || []).filter(function (r) { return r.home || r.id === project.home_repository_id || r.slug === project.home_repository; })[0];
    if (!home) return '';
    var checkouts = home.checkouts || [];
    var machine = [project.coordinator_machine_id, (settings || {}).default_coordinator_machine].filter(function (id) {
      return id && machines.some(function (m) { return m.id === id || m.name === id; });
    })[0];
    if (!machine && machines.length === 1) machine = machines[0].id;
    var chosen = machine ? checkouts.filter(function (c) { return c.machine_id === machine || c.machine === machine; })[0] : machines.map(function (m) { return checkouts.filter(function (c) { return c.machine_id === m.id || c.machine && c.machine === m.name; })[0]; }).filter(Boolean)[0];
    if (chosen) return chosen.path;
    var target = machine && machines.filter(function (m) { return m.id === machine || m.name === machine; })[0];
    return target && defaultPath ? defaultPath(home, target) : '';
  }

  var L = {
    effortValues: effortValues, coordinatorDirectory: coordinatorDirectory, MAX_ADD_DIRS: MAX_ADD_DIRS, dirProblem: dirProblem, markersOf: markersOf, optionsBody: optionsBody, optionsFacts: optionsFacts,
    resumeNotice: resumeNotice, coordinatorResume: coordinatorResume, resumeHereState: resumeHereState, relaunchApprovalTitle: relaunchApprovalTitle,
  };

  if (typeof module !== 'undefined' && module.exports) { module.exports = L; return; }

  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI;
  var h = U.h;

  function followProvider(host, name, initial, update) {
    var menu = host.querySelector('select[name="' + (name || 'provider') + '"]');
    update(menu ? menu.value : initial);
    if (menu) menu.addEventListener('change', function () { update(menu.value); });
  }

  function permissionField(provider, value, name, providerName, label) {
    value = value || '';
    var mode = h('select', { name: name || 'permission_mode', 'aria-label': label || 'Permission mode' });
    var sandbox = h('select', { name: (name || 'permission_mode') + '_sandbox', 'aria-label': 'Codex sandbox' });
    var approval = h('select', { name: (name || 'permission_mode') + '_approval', 'aria-label': 'Codex approval' });
    var node = h('div', null, mode, sandbox, approval), current = provider;
    [['read-only', 'Read only — no writes'], ['workspace-write', 'Workspace write — write in the workspace'], ['danger-full-access', 'Full access — no sandbox']].forEach(function (o) { sandbox.appendChild(h('option', { value: o[0], text: o[1] })); });
    [['on-request', 'On request — model asks for approval'], ['never', 'Never — failures return to the model']].forEach(function (o) { approval.appendChild(h('option', { value: o[0], text: o[1] })); });
    function follow(p) {
      current = p;
      U.clear(mode);
      var choices = [['', 'The project’s default'], ['default', 'CLI default — use installed provider settings']];
      if (name && name !== 'permission_mode') choices.shift();
      choices = choices.concat(p === 'codex' ? [['full_auto', 'Full auto — workspace writes, never ask'], ['bypass', 'Bypass — no sandbox or approvals'], ['approve_for_me', 'Automatic review — reviewed approvals; cannot narrow to read only'], ['custom', 'Choose sandbox and approval']] : [['acceptEdits', 'Accept edits — approve file edits automatically'], ['auto', 'Auto — automatically review tool permissions'], ['manual', 'Manual — ask for tool permissions'], ['dontAsk', 'Don’t ask — deny tools needing approval'], ['plan', 'Plan — inspect and plan without edits'], ['bypassPermissions', 'Bypass — skip permission checks']]);
      choices.forEach(function (o) { mode.appendChild(h('option', { value: o[0], text: o[1] })); });
      var pair = value.split(':');
      mode.value = pair.length === 2 && p === 'codex' ? 'custom' : value;
      if (!mode.value) mode.value = '';
      if (pair.length === 2) { sandbox.value = pair[0]; approval.value = pair[1]; }
      visibility();
    }
    function visibility() { sandbox.hidden = approval.hidden = current !== 'codex' || mode.value !== 'custom'; }
    mode.addEventListener('change', visibility);
    follow(provider);
    return { name: name || 'permission_mode', label: label || 'Permission mode', type: 'custom', value: value, node: node,
      get: function () { return current === 'codex' && mode.value === 'custom' ? sandbox.value + ':' + approval.value : mode.value; },
      mount: function (host) { if (providerName) followProvider(host, providerName, provider, follow); },
    };
  }

  function effortField(provider, value, name, providerName, label) {
    return { name: name || 'effort', label: label || 'Effort', type: 'select', value: value || '',
      options: [['', 'the CLI’s default']].concat(effortValues(provider, value).map(function (v) { return [v, v]; })),
      mount: function (host, control) {
        followProvider(host, providerName, provider, function (p) {
          var selected = control.value;
          U.clear(control);
          [['', 'the CLI’s default']].concat(effortValues(p, selected).map(function (v) { return [v, v]; })).forEach(function (v) {
            control.appendChild(h('option', { value: v[0], text: v[1], selected: selected === v[0] }));
          });
          if (effortValues(p, selected).indexOf(selected) < 0) control.value = '';
        });
      },
    };
  }

  var MODEL_SUGGESTIONS = {
    claude: ['claude-opus-5-5', 'claude-sonnet-5-5', 'claude-haiku-5-5', 'claude-fable-5-2'],
    codex: ['gpt-6.3-astra', 'gpt-6.2-astra', 'gpt-6.2-sol', 'gpt-6.1-terra', 'gpt-6.1-sol', 'gpt-6-astra', 'gpt-6-sol', 'gpt-6-luna', 'gpt-5.6-sol', 'gpt-5.6-terra', 'gpt-5.6-luna'],
  };
  function modelField(provider, value, name, providerName, label) {
    return { name: name || 'model', label: label || 'Model', value: value || '', placeholder: 'the CLI’s default',
      mount: function (host, control) {
        var list = h('datalist', { id: control.id + '-suggestions' });
        control.setAttribute('list', list.id);
        host.appendChild(list);
        followProvider(host, providerName, provider, function (p) {
          U.clear(list);
          (MODEL_SUGGESTIONS[p] || []).forEach(function (v) { list.appendChild(h('option', { value: v })); });
        });
      },
    };
  }

  // optionsSection is the closed "Options" section of a launch dialog, as a custom field of LabUI.form: Extra
  // directories, a list with Add and Remove (at most 8), and Project root markers while the provider is Codex. provider
  // is the provider when the dialog has no provider menu; with a menu, the section follows it. initial are the
  // options shown at first (a relaunch's last ones). get() answers {dirs, markers, provider}, which optionsBody reads.
  // setProvider(p) moves the section to another provider, for a dialog whose provider comes from another field (a
  // schedule's coordinator follows its project's).
  function optionsSection(provider, initial) {
    initial = initial || {};
    var current = provider || 'claude';
    var rows = h('div', { class: 'dir-list' });
    var add = UI.action('button', { class: 'btn small', type: 'button', text: 'Add a directory' });
    function addRow(value) {
      var input = h('input', { type: 'text', class: 'mono', placeholder: '/home/user/development/other-repo', autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false', 'aria-label': 'Extra directory' });
      input.value = value || '';
      var row = h('div', { class: 'dir-row' }, input,
        UI.action('button', { class: 'btn small danger-text', type: 'button', text: 'Remove', onclick: function () { row.remove(); sync(); } }));
      rows.appendChild(row);
      sync();
      return input;
    }
    function sync() { add.disabled = rows.children.length >= MAX_ADD_DIRS; }
    add.addEventListener('click', function () { var input = addRow(''); input.focus(); });
    (initial.add_dirs || []).forEach(addRow);
    var initialMarkers = ((initial.codex_config || {}).project_root_markers || []).join(', ');
    var markers = h('input', { type: 'text', class: 'mono', placeholder: '.git', autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false', 'aria-label': 'Project root markers' });
    markers.value = initialMarkers;
    var markersField = h('div', { class: 'field' }, h('label', { text: 'Project root markers' }), markers,
      h('span', { class: 'help', text: 'Codex only: the file names that end the walk up to the project root, comma-separated. Blank: Codex’s default, .git.' }));
    function follow(p) { current = p; markersField.classList.toggle('hidden', p !== 'codex'); }
    follow(current);
    var open = (initial.add_dirs || []).length > 0 || initialMarkers !== '';
    var node = h('details', { class: 'launch-options', open: open },
      h('summary', { text: 'Options' }),
      h('div', { class: 'field' }, h('label', { text: 'Extra directories' }), rows, add,
        h('span', { class: 'help', text: 'Directories the CLI may use besides its own (Codex may write in them). Up to ' + MAX_ADD_DIRS + '. Never your home, ~/.ssh, ~/.config and the like.' })),
      markersField);
    return {
      name: 'options', label: '', type: 'custom', node: node, setProvider: follow,
      get: function () {
        return { dirs: Array.prototype.map.call(rows.querySelectorAll('input'), function (i) { return i.value; }), markers: markers.value, provider: current };
      },
      mount: function (form) {
        var menu = form.querySelector('select[name="provider"]');
        if (menu) { follow(menu.value); menu.addEventListener('change', function () { follow(menu.value); }); }
      },
    };
  }

  // resumeHereDialog continues an ended observed session as a new managed lane in its directory on its machine
  // (terminal.md, "Resume here"). It answers the console's answer, or null.
  function resumeHereDialog(s, ctx) {
    var launchID = U.ulid();
    var projects = (ctx.projects || []).filter(function (p) { return !p.archived_at; });
    var current = s.project_id ? (ctx.projectsById[s.project_id] || {}).slug : '';
    var options = optionsSection(s.provider);
    return UI.form({
      title: 'Resume ' + U.sessionName(s) + ' here',
      submit: 'Resume here',
      intro: h('div', null,
        h('p', { class: 'note', text: 'Continues this conversation as a new session the console manages, which you can attach to, stop, relaunch and message. It runs on ' +
          s.machine_name + ' in ' + s.cwd + ', and no coordinator can act on it.' }),
        h('p', { class: 'note', text: 'Make sure the conversation is not open anywhere else.' })),
      fields: [
        projects.length
          ? { name: 'project', label: 'Project', type: 'select', required: true, value: current, options: (current ? [] : [['', 'Choose a project']]).concat(projects.map(function (p) { return [p.slug, p.name || p.slug]; })) }
          : { name: 'project', label: 'Project (slug)', required: true, value: current },
        { name: 'name', label: 'Session name', value: s.title || '', help: 'Blank: its handle.' },
        { name: 'model', label: 'Model', help: 'Blank: the CLI’s default, which keeps the conversation’s model.' },
        permissionField(s.provider, '', 'permission_mode'),
        { name: 'prompt', label: 'Prompt', type: 'textarea', rows: 4, help: 'Blank: none; the conversation holds its task.' },
        options,
      ],
      onSubmit: function (v) {
        var body = Object.assign({ launch_id: launchID }, optionsBody(v.options.dirs, v.options.markers, v.options.provider, false));
        ['project', 'name', 'model', 'permission_mode', 'prompt'].forEach(function (k) { if (String(v[k]).trim() !== '') body[k] = k === 'prompt' ? v[k] : String(v[k]).trim(); });
        if (!body.project) return Promise.reject(new Error('Choose the project to resume it in.'));
        // A machine safety that blocks it is named in a dialog, with "Resume anyway" (terminal.md, "Owner override").
        return root.LabOverride.attempt(function (override) {
          return API.resumeHere(s.lane_id, override ? Object.assign({ override: true }, body) : body);
        }, function (desc) { return root.LabOverride.ask(desc, 'Resume anyway'); }, 'resume it');
      },
    }).then(function (res) {
      if (res && res.lane_id) {
        UI.toast(res.created === false ? 'That resume was already accepted.' : 'Resume requested.');
        root.location.hash = U.sessionHref({ handle: res.handle, lane_id: res.lane_id });
      }
      return res;
    });
  }

  // resumeLinks are the lines under a session's title that link Resume here both ways.
  function resumeLinks(s) {
    var out = [];
    if (s.resumed_from_lane_id) {
      out.push(h('p', { class: 'sub resumed-link' }, 'Resumed from ', UI.link(U.sessionHref({ handle: s.resumed_from_handle, lane_id: s.resumed_from_lane_id }), s.resumed_from_handle || U.shortId(s.resumed_from_lane_id))));
    }
    (s.resumed_as || []).forEach(function (r) {
      out.push(h('p', { class: 'sub resumed-link' }, 'Resumed here as ', UI.link(U.sessionHref(r), r.handle || U.shortId(r.lane_id))));
    });
    return out;
  }

  function queueSection() {
    var id = 'launch-queue-' + U.ulid();
    var checkbox = h('input', { id: id, type: 'checkbox', 'aria-label': 'Queue it if it cannot start now' });
    var ttl = h('select', { id: id + '-ttl', 'aria-label': 'Queue TTL' }, ['15m', '30m', '1h', '4h', '24h'].map(function (value) { return h('option', { value: value, text: value }); }));
    var wait = h('div', { class: 'field hidden' }, h('label', { for: ttl.id, text: 'Maximum wait' }), ttl);
    ttl.value = '30m'; ttl.disabled = true;
    checkbox.addEventListener('change', function () { wait.classList.toggle('hidden', !checkbox.checked); ttl.disabled = !checkbox.checked; });
    return { name: 'launch_queue', type: 'custom', label: '',
      node: h('div', { class: 'launch-queue-option' },
        h('div', { class: 'field check' }, checkbox, h('label', { for: id, text: 'Queue it if it cannot start now' })), wait),
      get: function () { return { queue: checkbox.checked, ttl: ttl.value }; } };
  }

  function queuePanel(entries, reload) {
    if (!entries || !entries.length) return null;
    return UI.panel('Queued launches', UI.table([
      { label: 'Launch', cls: 'main', cell: function (e) {
        var reasons = (e.last_reasons || []).map(function (r) { return r.message; }).join('; ');
        return h('div', null, h('div', { text: e.label }), reasons ? h('div', { class: 'queue-reasons sub', text: 'Last reasons: ' + reasons }) : null);
      } },
      { label: 'Machine', cell: function (e) { return e.machine; } },
      { label: 'Requested by', cell: function (e) { return e.requested_by; } },
      { label: 'Waiting since', cell: function (e) { return U.clock(e.created_at); } },
      { label: 'Expires in', cell: function (e) { return Math.max(0, Math.ceil((e.expires_at - Date.now()) / 60000)) + 'm (' + U.clock(e.expires_at) + ')'; } },
      { label: '', cell: function (e) { return h('button', { class: 'btn small danger-text', text: 'Cancel', type: 'button', 'aria-label': 'Cancel queued ' + e.label,
        onclick: function () { UI.run(API.unqueue(e.id), 'Queued launch canceled.').then(reload); } }); } },
    ], entries, { cls: 'launch-queue-rows' }));
  }

  L.queueSection = queueSection;
  L.queuePanel = queuePanel;
  L.effortField = effortField;
  L.modelField = modelField;
  L.optionsSection = optionsSection;
  L.resumeHereDialog = resumeHereDialog;
  L.resumeLinks = resumeLinks;
  L.permissionField = permissionField;
  root.LabLaunch = L;
})(typeof window !== 'undefined' ? window : globalThis);
