// The session table, the page of one session, and the dialogs that launch, stop and message sessions
// (terminal.md, "Launch", "Stop"; console-api.md, "Sessions"). The table follows the console's event feed.
(function (root) {
  'use strict';
  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, Live = root.LabLive, LL = root.LabLaunch;
  var h = U.h;

  var STATES = ['waiting_for_input', 'working', 'starting', 'pending', 'idle', 'ended'];

  function stored(key, fallback) {
    try { return Object.assign({}, fallback, JSON.parse(root.localStorage.getItem(key) || '{}')); } catch (e) { return fallback; }
  }
  function store(key, value) { try { root.localStorage.setItem(key, JSON.stringify(value)); } catch (e) { /* no storage */ } }

  // context reads the machines and projects that names and menus come from. Projects belong to the coordinators
  // feature; when its routes are not there the lists are empty and the dialogs take a typed name.
  function context(withRadar) {
    return Promise.all([
      API.machines().then(function (r) { return r.machines || []; }),
      API.projects().then(function (r) { return r.projects || []; }, function () { return []; }),
      withRadar ? API.handsOff().then(function (r) { return !!r.on; }, function () { return false; }) : false,
      withRadar ? API.settings().then(function (r) { return r.settings.memory_floor_bytes; }, function () { return null; }) : null,
    ]).then(function (r) {
      var byId = {};
      r[1].forEach(function (p) { byId[p.id] = p; });
      return { machines: r[0], projects: r[1], projectsById: byId, handsOff: r[2], memoryFloor: r[3] };
    });
  }

  function projectName(ctx, id) {
    if (!id) return '';
    var p = ctx.projectsById[id];
    return p ? p.slug : U.shortId(id);
  }

  // projectChip is the chip of a session's project, which links to the project's page, or "No project".
  function projectChip(ctx, id, large) {
    if (!id) return UI.projectChip(null, { large: large });
    var p = ctx.projectsById[id] || { id: id, slug: U.shortId(id) };
    return UI.projectChip(p, { href: '#/projects/' + id, large: large });
  }

  function canAttach(s) { return s.state !== 'ended' && !!s.tmux_target; }

  // --- dialogs ---

  // withOption adds [value, label] to a menu's options when the menu lacks the value, so that a value the form starts with
  // (a schedule's stored machine, project or repository) is not replaced by the first option.
  function withOption(options, value, label) {
    if (value && !options.some(function (o) { return String(o[0]) === String(value); })) return options.concat([[value, label || value]]);
    return options;
  }

  // launchFields are the fields of the launch form, which the Launch dialog and a schedule's Launch tab share:
  // machine, project, repository, provider, role, name, directory, branch, issue, model, permission mode, opening
  // prompt, and the Options section. prefill holds the values to start from. opts.role false leaves the role out,
  // since a schedule launches workers only, and opts.stream false the stream, which a schedule's launch does not take
  // (schedules.md, "Actions").
  function launchFields(ctx, prefill, opts) {
    prefill = prefill || {};
    opts = opts || {};
    var machines = ctx.machines.filter(function (m) { return m.status !== 'revoked'; });
    var machineOptions = withOption(machines.map(function (m) { return [m.name, m.name + (m.reachable ? '' : ' (unreachable)')]; }), prefill.machine, prefill.machine + ' (not available)');
    var projectOptions = withOption(ctx.projects.filter(function (p) { return !p.archived_at; }).map(function (p) { return [p.slug, p.name || p.slug]; }), prefill.project, prefill.project + ' (archived)');
    var projectField = ctx.projects.length
      ? { name: 'project', label: 'Project', type: 'select', required: true, value: prefill.project, options: projectOptions }
      : { name: 'project', label: 'Project (slug)', required: true, value: prefill.project, help: 'The project list is not available, so type the project’s slug.' };
    // The repository menu lists the repositories of the prefilled project, or of every project as project / repo; the
    // console refuses one that is not the chosen project's.
    var repoOptions = [['', 'The home repository']];
    ctx.projects.filter(function (p) { return !p.archived_at && (!prefill.project || p.slug === prefill.project); }).forEach(function (p) {
      (p.repositories || []).forEach(function (r) { repoOptions.push([r.id, (prefill.project ? '' : p.slug + ' / ') + r.slug + (r.home ? ' (home)' : '')]); });
    });
    repoOptions = withOption(repoOptions, prefill.repository, prefill.repository);
    // The stream menu lists the streams of the prefilled project, or of every project as project / stream, by ID; it
    // is left out when no project has one (data-model.md, "Workstreams").
    var streamOptions = [['', 'No stream']];
    ctx.projects.filter(function (p) { return !p.archived_at && (!prefill.project || p.slug === prefill.project); }).forEach(function (p) {
      (p.streams || []).forEach(function (s) { streamOptions.push([s.id, (prefill.project ? '' : p.slug + ' / ') + s.name + ' (' + s.slug + ')']); });
    });
    streamOptions = withOption(streamOptions, prefill.stream, prefill.stream);
    return [
      { name: 'machine', label: 'Machine', type: 'select', required: true, value: prefill.machine, options: machineOptions },
      projectField,
      { name: 'repository', label: 'Repository', type: 'select', value: prefill.repository || '', options: repoOptions },
      opts.stream !== false && streamOptions.length > 1 ? { name: 'stream', label: 'Stream', type: 'select', value: prefill.stream || '', options: streamOptions, help: 'The session works for the stream: its opening prompt names the stream, its paths and notes, and the address to report to.' } : null,
      { name: 'provider', label: 'Provider', type: 'select', value: prefill.provider || 'claude', options: [['claude', 'Claude Code'], ['codex', 'Codex']] },
      opts.role === false ? null : { name: 'role', label: 'Role', type: 'select', value: prefill.role || 'worker', options: [['worker', 'Worker'], ['coordinator', 'Coordinator']] },
      { name: 'name', label: 'Session name', value: prefill.name || '', help: 'Claude Code shows it, and Remote Control uses it. Blank: the session’s handle, such as <project>-<role>-<n>.' },
      { name: 'mode', label: 'Directory', type: 'select', value: prefill.directory ? 'directory' : (prefill.mode || 'worktree'), options: [['worktree', 'A new worktree'], ['checkout', 'The repository’s checkout'], ['directory', 'A directory I name']] },
      { name: 'directory', label: 'Working directory', value: prefill.directory || '', placeholder: '/home/user/development/workspace/feature-x',
        help: 'An absolute path on the machine, used as it is: no clone and no new worktree, and the session runs on that directory’s own branch. Filling it in picks “A directory I name”.' },
      { name: 'branch', label: 'Branch', value: prefill.branch || '', help: 'Blank: lab/<issue>, else lab/<lane>.' },
      { name: 'issue_ref', label: 'Issue', value: prefill.issue_ref || '' },
      LL.modelField(prefill.provider || 'claude', prefill.model),
      LL.effortField(prefill.provider || 'claude', prefill.effort),
      LL.permissionField(prefill.provider || 'claude', prefill.permission_mode || '', 'permission_mode', 'provider'),
      { name: 'prompt', label: 'Opening prompt', type: 'textarea', rows: 5, value: prefill.prompt || '' },
      LL.optionsSection(prefill.provider, prefill),
      opts.role === false ? null : LL.queueSection(),
    ].concat(prefill.project && root.LabFolders ? root.LabFolders.launchFields(ctx.projects.filter(function (p) { return p.slug === prefill.project; })[0]) : []).filter(Boolean);
  }

  // launchRequest turns the values of launchFields into the launch's body (without a launch ID): the machine, the project,
  // the provider, the role when the form has one, a directory that implies its mode, the options, and the optional
  // texts that are not blank. It throws an Error that names a launch option the browser refuses.
  function launchRequest(v) {
    var directory = v.directory.trim();
    var req = Object.assign({ machine: v.machine, project: v.project.trim(), provider: v.provider, mode: directory ? 'directory' : v.mode },
      LL.optionsBody(v.options.dirs, v.options.markers, v.provider, false));
    if (v.role) req.role = v.role;
    if (v.launch_queue && v.launch_queue.queue) { req.queue = true; req.ttl = v.launch_queue.ttl; }
    ['repository', 'stream', 'name', 'branch', 'issue_ref', 'model', 'effort', 'permission_mode', 'prompt'].forEach(function (k) { if (typeof v[k] === 'string' && v[k].trim() !== '') req[k] = v[k]; });
    if (req.mode === 'directory') { req.directory = directory; delete req.branch; }
    if (v.folder || (v.folders && v.folders.length)) root.LabFolders.folderLaunch(req, v.folder, v.folders);
    return req;
  }

  function launchDialog(ctx, prefill) {
    prefill = prefill || {};
    var launchID = U.ulid();
    return UI.form({
      title: 'Launch a session',
      submit: 'Launch',
      fields: launchFields(ctx, prefill),
      onSubmit: function (v) {
        var req = Object.assign({ launch_id: launchID }, launchRequest(v));
        // A machine safety that blocks it is named in a dialog, with "Launch anyway" (terminal.md, "Owner override").
        return root.LabOverride.attempt(function (override) {
          if (override === 'queue') return API.launch(Object.assign({}, req, { queue: true, ttl: req.ttl || '30m' }));
          return API.launch(override ? Object.assign({}, req, { override: true, queue: false, ttl: undefined }) : req);
        }, function (desc) { return root.LabOverride.ask(desc, 'Launch anyway', !req.queue && (!req.role || req.role === 'worker')); });
      },
    }).then(function (res) {
      if (res && res.queued) UI.toast('Launch queued, position ' + res.position + '. The console will notify you when it starts or expires.');
      if (res && res.lane_id) {
        UI.toast(res.created === false ? 'That launch was already accepted.' : 'Launch requested.');
        root.location.hash = U.sessionHref({ handle: res.handle, lane_id: res.lane_id });
      }
      return res;
    });
  }

  // repositoryOf is the repository a session works in: the one it was launched in, or the last part of its directory.
  function repositoryOf(s) {
    if (s.repository) return s.repository;
    var dir = (s.worktree_path || s.cwd || '').replace(/\/+$/, '');
    return dir ? dir.slice(dir.lastIndexOf('/') + 1) : '';
  }

  // renameDialog renames a session: its name and its handle, two fields that are sent only when changed (the console
  // takes either or both). A Claude Code session gets /rename typed into it when its name changes, which renames it in
  // Claude Code and Remote Control too; a Codex session is renamed in the console only. A refused handle shows the
  // console's message under the Handle field. It answers {lane_id, name, handle} of the console, or null.
  function renameDialog(s) {
    var sent = {};
    var ended = s.state === 'ended';
    var fields = [
      { name: 'name', label: 'Name', value: s.title || '', help: 'Up to 64 characters.' },
      { name: 'handle', label: 'Handle', value: s.handle || '', mono: true,
        help: 'Lowercase letters, digits and hyphens, up to 64 characters. It names the session in links, in atc and in message addresses.' },
    ];
    var intro = s.provider === 'claude'
      ? 'The console types /rename into the session when its name changes, which renames it in Claude Code and Remote Control as well. A session that shows a dialog takes it once the dialog is answered.'
      : 'Codex sessions are renamed in the console only.';
    if (ended) {
      // An ended session keeps its name; a new handle frees the one it had for another session.
      fields = fields.slice(1);
      intro = 'The session has ended, so only its handle changes. Its old handle is free again for another session.';
    }
    return UI.form({
      title: 'Rename ' + U.sessionName(s),
      submit: 'Rename',
      intro: intro,
      fields: fields,
      errorField: function (err) { return U.renameErrorField(err, sent); },
      onSubmit: function (v) {
        sent = U.renameBody(s, v);
        if (Object.keys(sent).length === 0) return Promise.reject(new Error('Change the name or the handle first.'));
        return API.renameSession(s.lane_id, sent);
      },
    }).then(function (res) {
      if (!res) return res;
      UI.toast(U.renameNotice(res, sent));
      return res;
    });
  }

  // afterRename redraws what a rename changed: a session page whose address was the old handle moves to the new one.
  function afterRename(res, current, reload) {
    if (res && res.handle && res.handle !== current.handle && root.location.hash === U.sessionHref(current)) {
      root.location.hash = U.sessionHref({ handle: res.handle, lane_id: res.lane_id });
      return;
    }
    reload();
  }

  function stopDialog(s) {
    var observed = s.kind === 'observed';
    return UI.form({
      title: 'Stop ' + U.sessionName(s),
      danger: true,
      submit: 'Stop',
      intro: observed
        ? 'This session was not launched by the console. Stopping it ends its Claude Code or Codex process on ' + s.machine_name + '.'
        : 'Graceful asks the CLI to end; kill ends it at once.',
      confirmText: observed ? { label: 'Type the machine name (' + s.machine_name + ') to confirm', expect: s.machine_name } : null,
      fields: [{ name: 'mode', label: 'How', type: 'select', value: 'graceful', options: [['graceful', 'Graceful'], ['kill', 'Kill']] }],
      onSubmit: function (v) { return API.stop(s.lane_id, { mode: v.mode, observed_confirmed: observed }); },
    }).then(function (res) { if (res) UI.toast('Stop requested.'); return res; });
  }

  // messageDialog sends the owner's message to an address, such as lane:<id> or coordinator:<project>.
  // It takes up to 5 files too: photos from the phone's camera or library, other files, or a pasted image.
  function messageDialog(to, label, replyTo) {
    var M = root.LabMessages;
    var files = M.attachPicker();
    return UI.form({
      title: 'Message ' + label,
      submit: 'Send',
      intro: 'Messages are plain text of at most 8 KiB, with up to 5 files. Do not put secrets in them.',
      fields: [
        { name: 'kind', label: 'Kind', type: 'select', value: 'instruction', options: [['instruction', 'Instruction'], ['notice', 'Notice'], ['answer', 'Answer']] },
        { name: 'body', label: 'Message', type: 'textarea', rows: 6, required: true },
        M.attachField(files),
      ],
      onSubmit: function (v) { return M.sendWith(v.files, to, v.body, replyTo, v.kind); },
    }).then(function (res) { if (res) UI.toast('Message sent.'); return res; });
  }

  function worktreeDialog(s) {
    return UI.form({
      title: 'Remove the worktree',
      danger: true,
      submit: 'Remove',
      intro: 'Asks ' + s.machine_name + ' to remove ' + (s.worktree_path || 'the worktree') + '. The machine keeps it when it holds uncommitted or unpushed work, unless you force it.',
      fields: [{ name: 'force', label: 'Remove it even with uncommitted or unpushed work', type: 'checkbox' }],
      onSubmit: function (v) { return API.removeWorktree(s.lane_id, v.force); },
    }).then(function (res) { if (res !== null) UI.toast('Worktree removal requested.'); return res; });
  }

  // relaunchDialog starts the next generation of an ended managed session (console-api.md, "Projects, approvals and
  // switches"): on the same machine, in the same project, directory and branch.
  function relaunchDialog(s) {
    var fields = [];
    // Resume the conversation: off, with the reason, while the last generation has no provider session ID.
    fields.push(s.provider_session_id
      ? { name: 'resume', label: 'Resume the conversation', type: 'checkbox', value: true }
      : { name: 'resume', label: '', type: 'custom', node: h('p', { class: 'note', text: 'Resume the conversation: not possible, the last generation has no provider session ID.' }), get: function () { return false; } });
    fields.push({ name: 'prompt', label: 'Opening prompt', type: 'textarea', rows: 5, help: 'Blank: none when it resumes, which holds its task; the last task when it starts fresh.' });
    var options = LL.optionsSection(s.provider, s.launch_options);
    fields.push(options);
    return UI.form({
      title: 'Relaunch ' + U.sessionName(s),
      submit: 'Relaunch',
      intro: 'Starts generation ' + ((s.generation || 0) + 1) + ' on ' + s.machine_name + ' with the provider, directory, branch and options of the last launch.',
      fields: fields,
      onSubmit: function (v) {
        var opts = LL.optionsBody(v.options.dirs, v.options.markers, s.provider, true);
        return root.LabOverride.attempt(function (override) {
          return API.relaunch(s.lane_id, !!v.resume, v.resume ? v.prompt : v.prompt.trim(), opts, override);
        }, function (desc) { return root.LabOverride.ask(desc, 'Relaunch anyway'); }, 'relaunch');
      },
    }).then(function (res) { if (res) UI.toast('Relaunch requested.'); return res; });
  }

  function canRelaunch(s) { return s.state === 'ended' && s.kind === 'managed' && !!s.project_id; }

  // --- the radar ---

  var WORK_WORDS = { in_progress: 'In progress', in_review: 'In review', blocked: 'Blocked', done: 'Done' };

  // radarRing is a project's colour as the radar draws it on its Night screen: the chosen colour, else the hue of the
  // slug at the dark theme's lightness for dots.
  function radarRing(ctx, id) {
    if (!id) return '';
    var p = ctx.projectsById[id];
    if (p && UI.projectColor(p)) return UI.projectColor(p);
    return 'oklch(0.72 0.15 ' + U.projectHue(p ? p.slug : U.shortId(id)) + ')';
  }

  // radarBlip is how the radar draws a session: its tone, its role, its project's ring filled with its context, and its
  // provider's dot. The scope, the card and the legend draw it with the same function.
  function radarBlip(s, ctx) {
    var R = root.LabRadar, context = R.contextFill(s);
    return { id: s.lane_id, tone: R.sessionTone(s), roleInfo: R.roleInfo(s.role), context: context, compacting: compacting(s),
      ring: radarRing(ctx, s.project_id) || (context ? '#8d9bb8' : ''), marks: [root.LabRadar.providerMark(s.provider)] };
  }

  // compacting says a working session compacts its context (session-discovery.md, "Visible prompt fallback").
  function compacting(s) { return s.state === 'working' && s.state_reason === 'compacting'; }

  // radarCard is what the radar's card says of a session: its state, its progress and note, machine, project,
  // provider, context tokens and running time.
  // tierLine is what a session's card says of its tier (coordinators.md, "Tiers"): the tier, then the model and
  // effort it ran with, or '' for a session launched at no tier.
  function tierLine(s) {
    if (!s.tier) return '';
    return [s.tier, s.model || s.launch_model, s.effort || s.launch_effort].filter(Boolean).join(' · ');
  }

  // activeSubagents are the subagents of a live session that are at work now (session-discovery.md, "Subagents"): the
  // radar's moons.
  function activeSubagents(s) {
    if (s.state === 'ended' || !Array.isArray(s.subagent_list)) return [];
    return s.subagent_list.filter(function (a) { return a && a.active; });
  }

  // subagentList is the card's list of a session's subagents, active ones first, read only: each its type, its task and
  // how long it has run, or done once it finished.
  function subagentList(s, now) {
    var list = Array.isArray(s.subagent_list) ? s.subagent_list.filter(Boolean) : [];
    if (!list.length) return null;
    var live = s.state !== 'ended', active = live ? list.filter(function (a) { return a.active; }).length : 0;
    return h('section', { class: 'rc-subagents', 'aria-label': 'Subagents' },
      h('h3', null, 'Subagents', h('span', { class: 'rc-subagents-count', text: active + ' active' })),
      h('ul', null, list.map(function (a) {
        var running = live && a.active;
        var since = running && a.started_at ? U.ago(a.started_at, now) : '';
        return h('li', { class: running ? 'active' : 'done', 'data-subagent': a.id },
          h('span', { class: 'rc-subagent-type', text: a.type || 'subagent' }),
          a.task ? h('span', { class: 'rc-subagent-task', text: a.task }) : null,
          h('span', { class: running ? 'rc-subagent-time radar-relative-time' : 'rc-subagent-time', text: running ? (since ? 'running ' + since : 'running') : 'done' }));
      })));
  }

  function radarCard(s, ctx, showSubagents) {
    var R = root.LabRadar;
    var st = R.steps(s);
    var now = Date.now();
    var work = null;
    if (st || s.work_state || s.issue_ref) {
      var words = [s.issue_ref, WORK_WORDS[s.work_state], st ? st.done + ' of ' + st.total + ' steps' : ''].filter(Boolean).join(' · ');
      var bar = null;
      if (st) {
        bar = h('div', { class: 'rc-bar', 'aria-hidden': 'true' }, h('span'));
        bar.firstChild.style.setProperty('--rc-pct', Math.round(100 * st.done / st.total) + '%');
      }
      work = h('div', { class: 'rc-work' }, h('div', { text: words }), bar);
    }
    var c = U.contextInfo(s);
    var blip = radarBlip(s, ctx);
    return h('div', { class: 'rc' },
      h('div', { class: 'rc-head' }, R.glyph(blip, 36), UI.stateBadge(s.state), compacting(s) ? UI.badge('Compacting', 'info') : null, h('span', { class: 'rc-role', text: R.roleInfo(s.role).label }), ctx.projectsById[s.project_id] && ctx.projectsById[s.project_id].paused ? UI.badge('Paused', 'warn') : null, U.sessionFlags(s).filter(function (f) { return f === 'unreachable' || f === 'stalled'; }).map(function (f) { return UI.badge(f, 'bad'); })),
      h('div', { class: 'rc-name', text: s.handle || U.sessionName(s) }),
      s.handle && s.title && s.title !== s.handle ? h('div', { class: 'rc-title', text: s.title }) : null,
      work,
      s.work_note ? h('div', { class: 'rc-note', text: s.work_note }) : null,
      tierLine(s) ? h('div', { class: 'rc-tier', text: tierLine(s), title: s.tier_reason || '' }) : null,
      s.escalated_from_lane_id ? h('div', { class: 'rc-tier rc-escalated', text: 'escalated from ' + (s.escalated_from || U.shortId(s.escalated_from_lane_id)) }) : null,
      heldLine(s),
      s.parent_lane_id ? h('div', { class: 'sub', text: 'started by ' + (s.parent_handle || U.shortId(s.parent_lane_id)) }) : null,
      s.state_reason === 'no_transcript' ? UI.badge('No transcript', 'warn') : null,
      showSubagents ? subagentList(s, now) : null,
      h('dl', { class: 'rc-facts' },
        h('dt', { text: 'Machine' }), h('dd', { text: s.machine_name }),
        h('dt', { text: 'Project' }), h('dd', null, s.project_id ? UI.projectChip(ctx.projectsById[s.project_id] || { id: s.project_id, slug: U.shortId(s.project_id) }) : 'None'),
        h('dt', { text: 'Provider' }), h('dd', null, UI.providerBadge(s.provider, s.provider === 'claude' ? 'Claude Code' : s.provider === 'codex' ? 'Codex' : s.provider)),
        c ? h('dt', { text: 'Tokens' }) : null, c ? h('dd', { text: c.tip + ' (' + c.pct + '%)' }) : null,
        s.state !== 'ended' && U.runningFor(s, now) ? h('dt', { text: 'Running' }) : null,
        s.state !== 'ended' && U.runningFor(s, now) ? h('dd', { class: 'radar-relative-time', text: U.runningFor(s, now) }) : null));
  }

  // heldLine is a coordinator's held digest on its card (messaging.md, "Digest"): "3 held" with Deliver now, which sends
  // them at once as one digest. Nothing when none is held.
  function heldLine(s) {
    if (!(s.held > 0)) return null;
    var button = UI.action('button', { class: 'btn small', type: 'button', text: 'Deliver now', 'aria-label': 'Deliver the ' + s.held + ' held messages now',
      onclick: function (e) {
        e.stopPropagation();
        button.disabled = true;
        API.deliverDigest(s.lane_id).then(function () { UI.toast('Delivered the held messages.'); }, function (err) { button.disabled = false; UI.toast(UI.messageOf(err), 'error'); });
      } });
    return h('div', { class: 'rc-held' }, h('span', { text: s.held + ' held' }), button);
  }

  function radarActions(session) {
    var allowed = root.LabRadar.sessionActions(session, session.clear_input === true && typeof API.clearInput === 'function'), actions = [];
    if (allowed.message) actions.push(UI.action('button', { class: 'btn small', type: 'button', text: 'Message',
      onclick: function () { messageDialog('lane:' + session.lane_id, U.sessionName(session)); } }));
    if (allowed.terminal) actions.push(UI.action('a', { class: 'btn small', text: 'Terminal', href: U.sessionTerminalHref(session) }));
    if (allowed.clear) actions.push(UI.action('button', { class: 'btn small', type: 'button', text: 'Clear input',
      onclick: function () {
        UI.clearInputDialog(session);
      } }));
    return actions;
  }

  // radarText is what a screen reader hears of a session on the radar: its state with the flags that draw it lost.
  function radarText(s, ctx) {
    var st = root.LabRadar.steps(s);
    return [s.handle || U.sessionName(s), root.LabRadar.roleInfo(s.role).label, String(s.state).replace(/_/g, ' '), compacting(s) ? 'compacting' : '',
      U.sessionFlags(s).filter(function (f) { return f === 'unreachable' || f === 'stalled'; }).join(', '),
      ctx.projectsById[s.project_id] && ctx.projectsById[s.project_id].paused ? 'paused' : '',
      st ? st.done + ' of ' + st.total + ' steps' : WORK_WORDS[s.work_state] ? 'work ' + WORK_WORDS[s.work_state].toLowerCase() : '',
      s.project_id ? 'project ' + projectName(ctx, s.project_id) : 'No project', s.stream ? 'stream ' + s.stream.name : '', 'on ' + s.machine_name,
      root.LabRadar.contextFill(s) ? 'context ' + root.LabRadar.contextFill(s).pct + '%' : '',
      s.provider === 'claude' ? 'Claude Code' : s.provider === 'codex' ? 'Codex' : s.provider, s.work_note || ''].filter(Boolean).join(', ');
  }

  // radarBlips turns the sessions the list shows into the radar's blips, sectors and caption.
  // total is the number of sessions loaded, which the panel's head weighs the shown ones against.
  function radarBlips(list, ctx, sectorMode, total) {
    // Streams sectors are offered only while a shown session has a stream; without one they are the projects'.
    var streams = sectorMode === 'streams' && list.some(function (s) { return s.stream; });
    var projects = sectorMode === 'projects' || sectorMode === 'streams';
    var R = root.LabRadar;
    var tones = {};
    // A nested session whose parent is shown is the parent's satellite; a coordinator counts the workers it launched.
    var shown = new Set(list.map(function (s) { return s.lane_id; }));
    var team = {};
    list.forEach(function (s) { if (s.role === 'worker' && s.coordinator_lane_id) team[s.coordinator_lane_id] = (team[s.coordinator_lane_id] || 0) + 1; });
    var blips = list.map(function (s) {
      var tone = R.sessionTone(s);
      var need = R.sessionAttention(s);
      tones[tone] = (tones[tone] || 0) + 1;
      var st = R.steps(s);
      var role = R.roleInfo(s.role);
      var workers = role.coordinator && team[s.lane_id] ? team[s.lane_id] + (team[s.lane_id] === 1 ? ' worker' : ' workers') : '';
      return Object.assign(radarBlip(s, ctx), {
        satellite: !!(s.parent_lane_id && shown.has(s.parent_lane_id)), parent: s.parent_lane_id || '', project: s.project_id || '',
        state: s.state, title: s.title || '', progress: st, markLabels: [(s.provider === 'codex' ? 'Codex' : 'Claude Code') + ' · ' + s.state + (compacting(s) ? ' · compacting' : '')], attention: need ? need.reason : '', attentionRank: need ? need.rank : 9, attentionTone: need ? need.tone : '', sector: streams ? streamSector(s) : projects ? (s.project_id || 'no-project') : s.machine_id, drift: R.sessionDrifts(s),
        r: function (now) { return R.sessionRadius(s, now); },
        paused: !!(ctx.projectsById[s.project_id] && ctx.projectsById[s.project_id].paused),
        team: (s.role === 'worker' ? [s.coordinator_lane_id] : [s.for_lane]).filter(Boolean),
        label: s.handle || U.sessionName(s), anchor: role.coordinator && s.project_id ? projectName(ctx, s.project_id) : '',
        sub: [role.coordinator || role.role === 'worker' ? '' : role.label.toLowerCase(), projectName(ctx, s.project_id), s.stream ? s.stream.slug : '', workers, st ? st.done + '/' + st.total : '', compacting(s) ? 'compacting' : ''].filter(Boolean).join(' · '),
        rank: -(s.last_activity_at || s.state_at || 0),
        text: radarText(s, ctx), href: U.sessionHref(s),
        actionKey: JSON.stringify([s.lane_id, s.generation, s.pane_id]),
        subagents: activeSubagents(s).length,
        card: function (shown) { return radarCard(s, ctx, !!(shown && shown.subagents)); },
        actions: function () { return radarActions(s); },
      });
    });
    var sectors = streams ? R.streamSectors(ctx.projects, list).map(function (p) {
      return { key: p.key, name: p.name + ' · ' + p.count, names: R.sectorNames(p.name, p.count, null), color: p.project ? radarRing(ctx, p.project) : '', description: p.name + ': ' + p.count + (p.count === 1 ? ' session' : ' sessions') };
    }) : projects ? R.projectSectors(ctx.projects, list).map(function (p) {
      return { key: p.key, name: p.name + ' · ' + p.count, names: R.sectorNames(p.name, p.count, null), color: p.key === 'no-project' ? '' : radarRing(ctx, p.key), description: p.name + ': ' + p.count + (p.count === 1 ? ' session' : ' sessions') };
    }) : (function () { var shares = R.fairShares(ctx.machines); return R.machineSectors(ctx.machines, list).map(function (m) {
      var machine = ctx.machines.find(function (candidate) { return candidate.id === m.key; });
      var runway = machine ? R.machineRunway(machine, ctx.memoryFloor, shares[machine.id]) : null;
      var names = R.sectorNames(m.name, m.count, runway, m);
      return { key: m.key, name: names[names.length - 1], names: names, runway: runway, description: R.sectorDescription(m.name, runway, m) };
    }); })();
    var words = [['bad', 'in trouble'], ['warn', 'waiting'], ['ok', 'working'], ['info', 'starting'], ['idle', 'idle'], ['done', 'done'], ['ended', 'ended']]
      .filter(function (t) { return tones[t[0]]; }).map(function (t) { return tones[t[0]] + ' ' + t[1]; });
    var sectorCount = sectors.length;
    var caption = list.length + (list.length === 1 ? ' session' : ' sessions') + (projects ? ' across ' : ' on ') + sectorCount + (streams ? (sectorCount === 1 ? ' project or stream' : ' projects and streams') : projects ? (sectorCount === 1 ? ' project' : ' projects') : (sectorCount === 1 ? ' machine' : ' machines')) + ': ' + words.join(', ') + '. The closer to the centre, the less work is left.';
    var paused = blips.filter(function (b) { return b.paused; }).length;
    if (ctx.handsOff) caption += ' Hands off: ground stop.';
    if (paused) caption += ' ' + paused + ' paused project ' + (paused === 1 ? 'session.' : 'sessions.');
    caption += ' ' + sectors.map(function (sector) { return sector.description; }).filter(Boolean).join('. ');
    var coordinators = blips.filter(function (b) { return b.roleInfo.coordinator; }).length;
    var head = R.panelHead({ count: list.length, noun: ['session', 'sessions'], sectors: sectorCount, sectorNoun: streams ? ['sector', 'sectors'] : projects ? ['project', 'projects'] : ['machine', 'machines'], total: total,
      extras: [coordinators ? R.countWords(coordinators, 'coordinator', 'coordinators') : '', paused ? paused + ' paused' : '', ctx.handsOff ? 'Hands off' : ''] });
    return { blips: blips, sectors: sectors, caption: caption, head: head };
  }

  // streamSector is a session's sector in the Streams mode: its project and stream, its project, or no project.
  function streamSector(s) {
    if (!s.project_id) return 'no-project';
    return s.stream ? s.project_id + '/' + s.stream.id : s.project_id;
  }

  // radarLegend explains every mark of the radar with the radar's own drawing of it (console-api.md, "Reading the radar"):
  // who (the shapes), how it is doing (the states, the beacon and the compaction), whose (the ring and the provider),
  // and the owner's own marks (paused, selected, chosen). Each group is a disclosure, open at the desk and closed on a
  // phone, where the key would otherwise push the radar's lists far down.
  function radarLegend(projects) {
    var G = root.LabRadar.glyph, ring = 'oklch(0.72 0.15 250)', claude = root.LabRadar.providerMark('claude');
    function key(blip, text) { return h('li', null, G(Object.assign({ id: text, ring: ring, marks: [claude] }, blip), 28), h('span', { text: text })); }
    // owned draws a key with the owner's marks (LabRadar.glyph's lit and marked).
    function owned(blip, text, opts) { return h('li', null, G(Object.assign({ id: text, ring: ring, marks: [claude] }, blip), 28, opts), h('span', { text: text })); }
    var phone = !!(root.matchMedia && root.matchMedia('(max-width: 720px)').matches);
    function group(name, keys) {
      var d = h('details', { class: 'rl-group', 'data-legend-group': name.toLowerCase() }, h('summary', { text: name }), h('ul', { class: 'rl-keys' }, keys));
      d.open = !phone;
      return d;
    }
    var station = { role: 'coordinator', coordinator: true };
    return h('aside', { class: 'radar-legend', 'aria-label': 'Legend' },
      h('h2', { text: 'Reading the radar' }),
      h('p', { text: (projects ? 'Each project has a sector, named on the rim with its sessions: HARBOR · 4 is 4 sessions in harbor.' : 'Each machine has a sector, named on the rim with who runs there: ALPHA · 2/6 W · 1 C · +1 is 2 of alpha\'s 6 workers in use (workers and project roles count against its cap), 1 coordinator and 1 other session (started by you, observed or nested); a part that is 0 is left out.') + ' A session starts at the edge and comes in as its work gets done; at the centre, the tower, it has finished. With steps reported (atc_progress), the distance is the share of steps left; without, its state places it. Blips never overlap: a crowded one moves along its sector first, and those with no free place left gather in a group.' }),
      group('Who', [
        key({ tone: 'ok', roleInfo: station }, 'Coordinator: a station, the anchor of its project, always named'),
        key({ tone: 'ok', roleInfo: { role: 'reviewer' } }, 'Project role: planner, reviewer'),
        key({ tone: 'ok', roleInfo: { role: 'worker' } }, 'Worker'),
        key({ tone: 'ok', satellite: true, marks: [], ring: '' }, 'Nested session, beside its parent'),
        key({ tone: 'ok', moons: 3 }, 'Subagents at work: moons round their session (Subagents, on by default)'),
        key({ tone: 'idle', group: 12, marks: [], ring: '' }, 'A group: blips with no free place of their own; hover over it or tap it for the list')]),
      group('How it is doing', [
        key({ tone: 'ok' }, 'Working: solid, drifting in'),
        key({ tone: 'ok', compacting: true }, 'Compacting its context: dashed rings close in; still working'),
        key({ tone: 'warn' }, 'Waiting for input or blocked: amber, it pings'),
        key({ tone: 'info' }, 'Starting: hollow, an arc turns round it, at the edge'),
        key({ tone: 'idle' }, 'Idle: grey, on the middle ring'),
        key({ tone: 'bad' }, 'Unreachable or stalled: dashed and crossed, red'),
        key({ tone: 'done' }, 'Done: hollow, at the centre'),
        key({ tone: 'ended' }, 'Ended: faded, with Show ended'),
        key({ tone: 'ok', roleInfo: station }, 'Beacon: a coordinator\'s four arcs turn while it works'),
        key({ tone: 'warn', roleInfo: station }, 'A still beacon: the coordinator is not working; here it waits and pings')]),
      group('Whose', [
        key({ tone: 'ok', context: { fraction: 0.62, hot: false } }, 'Ring: its project, filled by the context it used'),
        key({ tone: 'ok', context: { fraction: 0.86, hot: true } }, 'Beacon ring: context at 80% or more'),
        key({ tone: 'ok', marks: [claude] }, 'Round dot on the ring: Claude Code'),
        key({ tone: 'ok', marks: [root.LabRadar.providerMark('codex')] }, 'Square dot on the ring: Codex')
      ]),
      group('Your marks', [
        key({ tone: 'ok', paused: true }, 'Two bars: its project is paused'),
        owned({ tone: 'ok' }, 'Brackets: the blip you selected', { lit: true }),
        owned({ tone: 'ok' }, 'Dashed amber ring: a session you chose (Space or Shift-click), to message it', { marked: true })]),
      h('p', { class: 'note', text: 'Hover over a blip for its card; click to pin it, then use Open or Enter to open it. Arrow keys move between sessions. Hover over a coordinator, or pin it, to light its project and team.' }));
  }

  // --- the table ---

  // sessionList is the filtered, sorted list of sessions with its controls: search, machine, provider, order and
  // ended sessions, the state chips, and the table that a phone shows as cards (context bar, project chip, state,
  // times, actions). The Sessions page shows every session; a project's page shows the project's, with its own
  // remembered choices (cfg.key) and no project column. It reads again on the feed's session events and on load().
  function sessionList(cfg) {
    cfg = cfg || {};
    var key = cfg.key || 'lab-ui-sessions';
    var opts = stored(key, { machine: '', project: '', provider: '', state: '', q: '', ended: false, nested: false });
    // The Sessions page shows its sessions as a list or on the radar, the browser's last choice.
    var view = cfg.views && stored(key + '-view', { view: 'list' }).view === 'radar' ? 'radar' : 'list';
    // The radar's sector modes: a project's list has no Projects mode, since every session has the same project.
    var sectorModes = cfg.project ? ['machines', 'streams'] : ['machines', 'projects', 'streams'];
    var sectorMode = sectorModes.indexOf(stored(key + '-sectors', { mode: 'machines' }).mode) >= 0 ? stored(key + '-sectors', { mode: 'machines' }).mode : 'machines';
    var sectorButtons = {}, sectorControl = null, legend = null;
    var radar = null, radarBox = null, viewButtons = {};
    // ownerRows are the messages and launches that wait for the owner, which the radar's Needs attention lists first.
    var ownerRows = [];
    // The radar's command center: the chosen sessions (at most 50 lane IDs, in memory while the page lives), what is
    // known of each, and the broadcast composer while it is open in the panel.
    var chosen = [], chosenInfo = {}, composer = null, previewIds = [], opener = null;
    var sort = U.sortChoice(stored(key + '-sort', {}));
    var ctx = cfg.ctx || { machines: [], projects: [], projectsById: {} };
    var sessions = [];
    var failure = null;
    var loaded = false, staleRead = false;
    var controls = h('div', { class: 'toolbar' });
    var summary = h('div', { class: 'chips' });
    var list = h('div');
    var modeControls = h('div', { class: 'session-view-controls' });
    var node = h('div', { class: 'session-list' }, modeControls, controls, summary, list);

    function persist() { store(key, opts); }

    // The order is the choice of the sort menu, the direction button and the column headers, and it outlives a
    // reload. Picking an order opens it in the direction it had last, or its own.
    function direction() { return sort.dirs[sort.order]; }
    function setOrder(order) { sort.order = order; store(key + '-sort', sort); syncSort(); draw(); }
    function flipDirection() { sort.dirs[sort.order] = direction() === 'asc' ? 'desc' : 'asc'; store(key + '-sort', sort); syncSort(); draw(); }
    function sortFromHeader(order) { if (order === sort.order) flipDirection(); else setOrder(order); }
    var sortSelect = null, sortDirection = null;
    function syncSort() {
      if (!sortSelect) return;
      sortSelect.value = sort.order;
      var dir = sort.order === 'default' ? null : direction();
      sortDirection.disabled = !dir;
      sortDirection.textContent = dir === 'asc' ? '▲ Ascending' : dir === 'desc' ? '▼ Descending' : 'Direction';
      sortDirection.setAttribute('aria-label', dir ? 'Sort direction: ' + (dir === 'asc' ? 'ascending' : 'descending') + '. Press to reverse.' : 'Sort direction (choose an order first)');
    }

    function setView(next) {
      if (next === view) return;
      view = next;
      store(key + '-view', { view: view });
      syncView();
      draw();
    }
    function syncView() {
      Object.keys(viewButtons).forEach(function (k) {
        viewButtons[k].setAttribute('aria-pressed', String(k === view));
        viewButtons[k].classList.toggle('active', k === view);
      });
      node.classList.toggle('as-radar', view === 'radar');
    }

    function buildControls() {
      U.clear(controls);
      U.clear(modeControls);
      if (cfg.views) {
        viewButtons = {
          list: h('button', { type: 'button', class: 'seg-btn', 'data-view': 'list', text: 'List', onclick: function () { setView('list'); } }),
          radar: h('button', { type: 'button', class: 'seg-btn', 'data-view': 'radar', text: 'Radar', onclick: function () { setView('radar'); } }),
        };
        modeControls.appendChild(h('div', { class: 'view-toggle', role: 'group', 'aria-label': 'Show the sessions as' }, viewButtons.list, viewButtons.radar));
        syncView();
      }
      function select(name, label, options) {
        var sel = h('select', { 'aria-label': label, onchange: function () { opts[name] = sel.value; persist(); draw(); load(); } },
          [h('option', { value: '', text: label })].concat(options.map(function (o) { return h('option', { value: o[0], text: o[1], selected: opts[name] === o[0] }); })));
        return sel;
      }
      // The search, then the filters and the order, which a phone shows as one row that scrolls sideways. A project's
      // list has no project order, since every row has the same project.
      var orders = Object.keys(U.SORT_ORDERS).filter(function (k) { return !(cfg.project && k === 'project'); });
      if (cfg.project && sort.order === 'project') sort.order = 'default';
      controls.appendChild(h('input', { type: 'search', placeholder: 'Search title, branch, directory', 'aria-label': 'Search', value: opts.q, oninput: function (e) { opts.q = e.target.value; persist(); draw(); } }));
      sortSelect = h('select', { class: 'sort-control', 'aria-label': 'Sort by', 'data-focus-key': key + '-sort-select', onchange: function () { setOrder(sortSelect.value); } },
        orders.map(function (k) { return h('option', { value: k, text: k === 'default' ? 'Sort: Default' : 'Sort: ' + U.SORT_ORDERS[k].label }); }));
      sortDirection = h('button', { class: 'btn sort-control', type: 'button', 'data-focus-key': key + '-sort-direction', onclick: flipDirection });
      controls.appendChild(h('div', { class: 'filter-row' },
        select('machine', 'All machines', ctx.machines.filter(function (m) { return m.status !== 'revoked'; }).map(function (m) { return [m.id, m.name]; })),
        cfg.project ? null : select('project', 'All projects', [['no-project', 'No project']].concat(ctx.projects.map(function (p) { return [p.id, p.slug]; }).sort(function (a, b) { return a[1].localeCompare(b[1]); }))),
        select('provider', 'All providers', [['claude', 'Claude Code'], ['codex', 'Codex']]),
        sortSelect, sortDirection,
        h('label', { class: 'toggle' }, h('input', { type: 'checkbox', checked: opts.ended, onchange: function (e) { opts.ended = e.target.checked; persist(); load(); } }), ' Show ended'),
        h('label', { class: 'toggle' }, h('input', { type: 'checkbox', checked: opts.nested, onchange: function (e) { opts.nested = e.target.checked; persist(); draw(); } }), ' Show nested')));
      syncSort();
    }

    function visible() {
      var q = opts.q.trim().toLowerCase();
      return U.nestSessions(U.orderSessions(sessions.filter(function (s) {
        if (!opts.nested && s.parent_lane_id) return false;
        if (!cfg.project && opts.project && (s.project_id || 'no-project') !== opts.project) return false;
        if (opts.provider && s.provider !== opts.provider) return false;
        if (opts.state && s.state !== opts.state) return false;
        if (!q) return true;
        return U.sessionMatches(s, q, [projectName(ctx, s.project_id)]);
      }), sort.order, direction(), function (s) { return projectName(ctx, s.project_id); }));
    }

    function draw() {
      var restore = UI.captureState(node);
      U.clear(summary);
      var counts = {};
      sessions.filter(function (s) { return opts.nested || !s.parent_lane_id; }).forEach(function (s) { counts[s.state] = (counts[s.state] || 0) + 1; });
      STATES.forEach(function (st) {
        if (!counts[st]) return;
        summary.appendChild(h('button', {
          type: 'button', class: 'chip' + (opts.state === st ? ' active' : ''),
          onclick: function () { opts.state = opts.state === st ? '' : st; persist(); draw(); },
        }, UI.stateBadge(st), ' ' + counts[st]));
      });
      var radarShown = view === 'radar' && loaded && !failure;
      if (cfg.onRadar) cfg.onRadar(radarShown);
      if (radarShown) { drawRadar(); restore(); return; }
      if (radar) { closeComposer(); radar.suspend(); radar.hideControls(); }
      U.clear(list);
      if (failure) { list.appendChild(UI.errorBox(failure)); restore(); return; }
      if (!loaded) { list.appendChild(UI.loading()); restore(); return; }
      var now = Date.now();
      var coordinator = cfg.coordinator ? cfg.coordinator() : '';
      // On a phone each session is a card: the context bar along its top edge, the project and the state on the
      // first line, the title, then the machine, provider and times, then the actions (app.css, "session cards").
      var columns = [
        { label: 'State', cls: 'state-cell', cell: function (s) { return h('span', null, UI.stateBadge(s.state), compacting(s) ? UI.badge('Compacting', 'info') : null, s.state_reason === 'no_transcript' ? UI.badge('No transcript', 'warn') : null, U.sessionFlags(s).map(function (f) { return UI.badge(f, f === 'observed' || f === 'resumed' ? 'dim' : 'bad'); })); } },
        { label: 'Session', cls: 'main', sort: 'name', cell: function (s) {
          var role = s.lane_id === coordinator ? 'coordinator' : (s.role !== 'driven' ? s.role : '');
          return h('div', null, UI.link(U.sessionHref(s), U.sessionName(s), 'title-link'),
            s.handle ? h('div', { class: 'handle', text: s.handle }) : null,
            s.parent_lane_id ? h('div', { class: 'sub' }, 'started by ', UI.link(U.sessionHref({ lane_id: s.parent_lane_id, handle: s.parent_handle }), s.parent_handle || U.shortId(s.parent_lane_id))) : null,
            h('div', { class: 'sub', text: [role, repositoryOf(s), s.branch, s.issue_ref].filter(Boolean).join(' · ') }));
        } },
        { label: 'Machine', cls: 'meta', cell: function (s) { return UI.link('#/machines/' + s.machine_id, s.machine_name); } },
        cfg.project ? null : { label: 'Project', cls: 'proj-cell', sort: 'project', cell: function (s) { return projectChip(ctx, s.project_id); } },
        { label: 'Provider', cls: 'meta', cell: function (s) { return UI.providerBadge(s.provider); } },
        { label: 'Context', cls: 'ctx-cell', sort: 'context', cell: function (s) { var label = UI.contextLabel(s); return label ? h('span', null, UI.contextBar(s), label) : ''; } },
        { label: 'Running', cls: 'meta labeled', sort: 'running', cell: function (s) { return s.state === 'ended' ? '' : U.runningFor(s, now); } },
        { label: 'Active', cls: 'meta labeled', cell: function (s) { return U.ago(s.last_activity_at || s.state_at, now); } },
        { label: '', cls: 'row-actions', cell: function (s) { return rowActions(s); } },
      ].filter(Boolean);
      list.appendChild(UI.table(columns, visible(), {
        scrollKey: key + '-table',
        cls: 'session-rows',
        // The project's chosen colour runs along the row's (the card's) left edge; a project with none shows nothing.
        stripe: function (s) { return s.project_id ? UI.projectColor(ctx.projectsById[s.project_id]) : ''; },
        onRow: function (s) { root.location.hash = U.sessionHref(s); },
        empty: opts.ended || sessions.length ? 'No session matches.' : (cfg.empty || 'No live session. Launch one, or start one by hand on an enrolled machine.'),
        sort: sort.order === 'default' ? { order: '', dir: '', onSort: sortFromHeader } : { order: sort.order, dir: direction(), onSort: sortFromHeader },
      }));
      restore();
    }

    // drawRadar shows the sessions the list would show on the radar, which keeps its canvas between draws.
    function drawRadar() {
      if (!radar) {
        legend = radarLegend(sectorMode !== 'machines');
        sectorControl = h('div', { class: 'radar-display-controls', role: 'group', 'aria-label': 'Sectors' }, h('span', { text: 'Sectors' }));
        sectorModes.forEach(function (mode) {
          sectorButtons[mode] = h('button', { type: 'button', class: 'chip', text: { machines: 'Machines', projects: 'Projects', streams: 'Streams' }[mode], 'data-sectors': mode, onclick: function () {
            sectorMode = mode; store(key + '-sectors', { mode: mode });
            var nextLegend = radarLegend(mode !== 'machines');
            // The owner's open or closed groups stay as they were.
            legend.querySelectorAll('.rl-group').forEach(function (d) {
              var next = nextLegend.querySelector('.rl-group[data-legend-group="' + d.dataset.legendGroup + '"]');
              if (next) next.open = d.open;
            });
            legend.replaceChildren.apply(legend, Array.from(nextLegend.childNodes));
            draw();
          } });
          sectorControl.appendChild(sectorButtons[mode]);
        });
        radar = root.LabRadar.scope({ itemGroups: [['waiting_for_input', 'Waiting for input'], ['working', 'Working'], ['starting', 'Starting'], ['pending', 'Pending'], ['idle', 'Idle'], ['ended', 'Ended'], ['failed', 'Failed']], communications: true, coordinators: true, subagents: true, states: root.LabRadar.READOUT.sessions, label: 'Sessions on the radar', empty: 'No session matches.', toolbar: { storageKey: key + '-radar', legend: legend },
          command: {
            conversation: function (blip, o) {
              var session = sessions.filter(function (s) { return s.lane_id === blip.id; })[0] || { lane_id: blip.id, handle: blip.label };
              return root.LabConversation.panel(session, o);
            },
            onToggle: toggleChosen, onMessage: toggleComposer, isChoosing: function () { return !!composer && composer.source() === 'chosen'; },
          } });
        radarBox = h('div', { class: 'radar-layout' }, radar.node);
        radar.setOwnerItems(ownerRows);
      }
      // Streams is offered while a shown session has a stream, and never chosen for the owner.
      var streamed = visible().some(function (s) { return s.stream; });
      sectorButtons.streams.hidden = !streamed;
      var effective = sectorMode === 'streams' && !streamed ? (cfg.project ? 'machines' : 'projects') : sectorMode;
      Object.keys(sectorButtons).forEach(function (mode) { sectorButtons[mode].setAttribute('aria-pressed', String(mode === effective)); });
      radar.setControls([controls, summary, sectorControl], [opts.q.trim(), opts.machine, !cfg.project && opts.project, opts.provider, opts.state, opts.ended, opts.nested].filter(Boolean).length);
      var data = radarBlips(visible(), ctx, effective, sessions.length);
      data.caption += ' ' + data.blips.length + ' of ' + sessions.length + ' shown.';
      if (radarBox.parentNode !== list) {
        U.clear(list);
        list.appendChild(radarBox);
        radar.attached();
      }
      radar.update(data.blips, data.sectors, data.caption, { head: data.head, handsOff: ctx.handsOff, sectorLabel: { machines: 'Machine sectors', projects: 'Project sectors', streams: 'Stream sectors' }[effective] });
      if (composer) composer.refresh(false);
    }

    // --- chosen sessions and the broadcast composer (console-api.md, "The radar") ---

    function remember(s) {
      chosenInfo[s.lane_id] = { handle: s.handle || U.sessionName(s), project: s.project_id ? projectName(ctx, s.project_id) : '', state: s.state };
    }
    function syncMarks() {
      if (radar) radar.setMarks(chosen, previewIds, (!!composer && composer.source() === 'chosen') || chosen.length > 0);
    }
    function chosenChanged() {
      syncMarks();
      if (composer) composer.refresh(true);
    }
    function toggleChosen(id) {
      var r = root.LabBroadcast.toggleChosen(chosen, id);
      if (r.refused) { UI.toast('At most ' + root.LabBroadcast.CAP + ' sessions.', 'error'); return; }
      var first = r.added && chosen.length === 0;
      chosen = r.ids;
      if (r.added) sessions.forEach(function (s) { if (s.lane_id === id) remember(s); });
      radar.announce(root.LabBroadcast.chosenWords(chosen.length));
      // The first session chosen with a modifier or Space opens the composer on Chosen.
      if (first && !composer) openComposer('chosen');
      else if (first && composer.source() === 'filter') composer.setSource('chosen');
      chosenChanged();
    }
    function removeChosen(id) {
      chosen = chosen.filter(function (c) { return c !== id; });
      radar.announce(root.LabBroadcast.chosenWords(chosen.length));
      chosenChanged();
    }
    function clearChosen() {
      chosen = [];
      radar.announce(root.LabBroadcast.chosenWords(0));
      chosenChanged();
    }
    function shownLanes() { return new Set(visible().map(function (s) { return s.lane_id; })); }
    function composerData() { return { projects: ctx.projects, machines: ctx.machines, sessions: sessions }; }

    function openComposer(source) {
      if (composer || view !== 'radar' || !radar) return;
      // A row of Items is no opener: focusing a row pins its session.
      var held = root.document.activeElement;
      opener = held && held !== root.document.body && !held.closest('.radar-item') ? held : null;
      composer = root.LabBroadcast.composer({
        mode: 'panel', source: source || (chosen.length ? 'chosen' : 'filter'), data: composerData, shown: shownLanes,
        chosen: { ids: function () { return chosen; }, known: function (id) { return chosenInfo[id]; }, remove: removeChosen, clear: clearChosen },
        onPreview: function (ids) { previewIds = ids; syncMarks(); },
        onClose: function () { closeComposer(true); },
        onSent: function (sent) { if (sent.select.lanes) { chosen = []; chosenChanged(); } },
      });
      radar.setComposer({ form: composer.form, recipients: composer.recipients });
      syncMarks();
      if (cfg.onComposer) cfg.onComposer(true);
    }
    // closeComposer closes the composer; with returnFocus (its own Close button) the focus goes back to what opened it.
    function closeComposer(returnFocus) {
      if (!composer) return;
      var c = composer, back = opener;
      composer = null; previewIds = []; opener = null;
      if (cfg.onComposer) cfg.onComposer(false);
      c.stop();
      if (radar) { radar.setComposer(null); syncMarks(); }
      if (returnFocus === true) {
        if (back && back.isConnected && !back.disabled) back.focus({ preventScroll: true });
        else if (radar) radar.focusMessageControl();
      }
    }
    // An Escape that something else used already (the radar ending a spotlight, clearing its selection or closing a
    // group's list) leaves the composer and its text.
    function composerEscape(e) {
      if (e.key === 'Escape' && !e.defaultPrevented && composer && !root.document.fullscreenElement && !root.document.querySelector('dialog[open]')) { e.preventDefault(); closeComposer(true); }
    }
    root.document.addEventListener('keydown', composerEscape);
    function toggleComposer() { if (composer) closeComposer(); else openComposer(); }

    // broadcast opens the composer where the page shows it: in the radar's panel, or as a dialog over the list.
    // With from (the page's own Broadcast button) a second press closes the composer and keeps the focus on that button,
    // whatever opened it; X and Escape send the focus back to the opener.
    function broadcast(from) {
      if (view === 'radar' && radar && loaded && !failure) {
        if (!composer) openComposer();
        else if (from) { closeComposer(); from.focus(); } else closeComposer(true);
        return;
      }
      root.LabBroadcast.dialog({ data: composerData });
    }

    // upkeepChosen takes the chosen sessions that are not live out of the set. A machine filter limits what the page
    // reads, so then the live sessions are read without it.
    function upkeepChosen() {
      if (!chosen.length) return Promise.resolve();
      sessions.forEach(function (s) { if (chosenInfo[s.lane_id]) remember(s); });
      var pool = opts.machine ? API.sessions({ limit: 1000, live: '1' }).then(function (r) { return r.sessions || []; }) : Promise.resolve(sessions);
      return pool.then(function (all) {
        var kept = root.LabBroadcast.pruneChosen(chosen, all);
        if (!kept.left.length) return;
        var names = kept.left.map(function (id) { return chosenInfo[id] ? chosenInfo[id].handle : U.shortId(id); });
        chosen = kept.ids;
        if (radar) radar.announce(names.join(', ') + ' left the chosen sessions.');
        chosenChanged();
      }, function () { /* the set stays until the next read */ });
    }

    function rowActions(s) {
      if (s.state === 'ended') {
        return canRelaunch(s) ? h('button', { class: 'btn small', type: 'button', text: 'Relaunch', onclick: function () { relaunchDialog(s).then(function (r) { if (r) load(); }); } }) : '';
      }
      return h('span', { class: 'btn-row' },
        canAttach(s) ? UI.action('a', { class: 'btn small', href: U.sessionTerminalHref(s), text: 'Terminal' }) : null,
        canAttach(s) ? UI.action('a', { class: 'btn small', href: U.sessionPaneHref(s), text: 'Pane' }) : null,
        UI.action('button', { class: 'btn small', type: 'button', text: 'Rename', onclick: function () { renameDialog(s).then(function (r) { if (r) load(); }); } }),
        UI.action('button', { class: 'btn small danger-text', type: 'button', text: 'Stop', onclick: function () { stopDialog(s); } }));
    }

    // load reads the sessions again. Only the server applies the machine filter and Show ended, so an answer is applied
    // only if no read started after it: a slower, older answer (another machine's, or with the ended sessions) never
    // comes back over the answer to the owner's latest choice.
    var reads = 0;
    function active() { return !gone && (!cfg.active || cfg.active()); }
    function load() {
      if (!active()) return Promise.resolve();
      var params = { limit: 1000, live: opts.ended ? '0' : '1' };
      if (opts.machine) params.machine = opts.machine;
      if (cfg.project) params.project = cfg.project;
      var mine = ++reads;
      function latest() { return active() && mine === reads; }
      return API.sessions(params).then(function (r) {
        if (!latest()) return;
        sessions = r.sessions || []; failure = null; staleRead = false;
      }, function (e) {
        if (!latest()) return;
        // A radar that shows sessions keeps them, and the composer with its text, through a read that fails (offline, a
        // restart): the error shows as a toast, once for each run of failures.
        if (loaded && view === 'radar' && !failure) {
          if (!staleRead) UI.toast(UI.messageOf(e), 'error');
          staleRead = true;
        } else failure = e;
      })
        .then(function () { return cfg.views && latest() ? upkeepChosen() : null; })
        .then(function () { if (latest()) { loaded = true; draw(); } });
    }

    var stop = null, stopRadio = null, gone = false;
    function refresh() {
      if (!active()) return Promise.resolve();
      return context(!!cfg.views).then(function (c) { if (active()) ctx = c; }, function () {}).then(load);
    }
    var ready = (cfg.ctx ? Promise.resolve(cfg.ctx) : active() ? context(!!cfg.views) : Promise.resolve(ctx)).then(function (c) { ctx = c; buildControls(); return load(); }, function (e) { failure = e; buildControls(); draw(); });
    draw();
    ready.then(function () {
      if (gone) return;
      if (cfg.views) stopRadio = Live.subscribe(function (event) { if (active() && view === 'radar' && radar) radar.radio(event); });
      stop = Live.watch({ types: ['session.', 'machine.', 'project.', 'console.hands_off_changed', 'console.settings_changed'], every: 30000 }, refresh);
    });
    return {
      node: node,
      viewControls: modeControls,
      broadcast: broadcast,
      reload: refresh,
      show: function () { if (radar) radar.attached(); return refresh(); },
      hide: function () { if (radar) radar.suspend(); },
      // setNotices gives the radar's Needs attention the count of the messages and launches that wait for the owner,
      // and the windows the budget guard flags.
      setNotices: function (awaiting, approvals, requests, alerts) {
        ownerRows = root.LabRadar.inboxRows(awaiting, approvals, requests).concat(root.LabRadar.guardRows(alerts));
        if (radar) radar.setOwnerItems(ownerRows);
      },
      // setContext gives the list the machines and projects a page already read, and redraws with them.
      setContext: function (c) { ctx = c; if (loaded && active()) draw(); },
      stop: function () { gone = true; root.document.removeEventListener('keydown', composerEscape); closeComposer(); if (stop) stop(); if (stopRadio) stopRadio(); if (radar) radar.stop(); },
    };
  }

  // noticeWatches are the Live.watch options that reload the Sessions page's notices: messages and approvals, with a
  // poll, and a subscription window's change only while guardOn() says a budget guard is on, since only then can the
  // windows the guard flags change (console-api.md, "The radar").
  function noticeWatches(guardOn) {
    return [
      { types: ['message.', 'approval.', 'request.'], every: 30000 },
      { types: ['usage.window'], match: function () { return guardOn(); } },
    ];
  }

  function sessionsView(host) {
    var ctx = { machines: [], projects: [], projectsById: {} };
    var notices = h('div', { class: 'session-notices' });
    var broadcastButton = h('button', { class: 'btn', type: 'button', text: 'Broadcast', 'aria-pressed': 'false', onclick: function () { sessionsList.broadcast(broadcastButton); } });
    // The view has the class sessions-radar while the radar is in the list: the banners are then Needs attention's owner rows.
    var sessionsList = sessionList({ key: 'lab-ui-sessions', views: true, onComposer: function (open) { broadcastButton.setAttribute('aria-pressed', String(open)); },
      onRadar: function (shown) { host.classList.toggle('sessions-radar', shown); } });
    host.appendChild(h('div', { class: 'page-head page-head-views' }, h('h1', { text: 'Sessions' }),
      h('div', { class: 'page-head-actions' }, sessionsList.viewControls,
        broadcastButton,
        h('button', { class: 'btn primary', type: 'button', text: 'Launch', onclick: function () { launchDialog(ctx); } }))));
    host.appendChild(notices);
    host.appendChild(sessionsList.node);
    context().then(function (c) { ctx = c; }, function () {});

    function drawNotices(awaiting, approvals, requests, alerts) {
      U.clear(notices);
      root.LabRadar.inboxRows(awaiting, approvals, requests).concat(root.LabRadar.guardRows(alerts)).forEach(function (row) { notices.appendChild(h('a', { class: 'banner', href: row.href, text: row.text + '.' })); });
      sessionsList.setNotices(awaiting, approvals, requests, alerts);
    }
    var guardOn = false;
    function loadNotices() {
      return Promise.all([
        API.inbox(1).then(function (r) { return r.awaiting || 0; }, function () { return 0; }),
        API.approvals('pending').then(function (r) { return (r.approvals || []).length; }, function () { return 0; }),
        API.requests({ limit: 1 }).then(function (r) { return r.at_owner || 0; }, function () { return 0; }),
        // The windows the budget guard flags (coordinators.md, "Budget guard"): none while every guard is off.
        API.budgetGuard().then(function (r) { guardOn = !!r.pace_guard; return r.alerts || []; }, function () { return []; }),
      ]).then(function (r) { drawNotices(r[0], r[1], r[2], r[3]); });
    }
    loadNotices();
    var watches = noticeWatches(function () { return guardOn; });
    var stopNotices = Live.watch(watches[0], loadNotices);
    var stopGuardNotices = Live.watch(watches[1], loadNotices);
    return function () { sessionsList.stop(); stopNotices(); stopGuardNotices(); host.classList.remove('sessions-radar'); };
  }

  // --- one session ---

  function eventSummary(ev) {
    var d = ev.data || {};
    switch (ev.type) {
      case 'session.state_changed': return d.from + ' → ' + d.to + (d.reason ? ' (' + d.reason + ')' : '');
      case 'session.launch_failed': return [d.code, d.detail].filter(Boolean).join(': ');
      case 'session.stop_requested': return d.mode + (d.observed_confirmed ? ' (confirmed)' : '');
      case 'session.command_sent': case 'session.command_queued': case 'session.command_typed': return d.command || '';
      case 'session.compaction_queued': return [d.command, d.context_used_tokens != null ? d.context_used_tokens + ' tokens, compacts at ' + d.threshold_tokens : '', d.trigger_reason ? 'after a session of its launch ' + (d.trigger_reason === 'ended' ? 'ended' : 'reported ' + d.trigger_reason.replace('_', ' ')) : ''].filter(Boolean).join(' · ');
      case 'session.command_replaced': case 'session.command_expired': return [d.command, d.reason].filter(Boolean).join(': ');
      case 'session.stopped': case 'session.ended': return d.end_reason || '';
      case 'session.launch_requested': return [d.provider, d.mode, d.branch, d.issue_ref || d.beads_issue, root.LabOverride.summary(d)].filter(Boolean).join(' · ');
      case 'session.worktree_kept': return [d.reason, d.detail].filter(Boolean).join(': ');
      case 'session.worktree_removed': return d.path || '';
      case 'session.generation_started': return 'generation ' + d.generation + ' (' + d.start_reason + ')';
      case 'session.activity': return d.model || '';
      default: return '';
    }
  }

  function sessionView(host, params) {
    var lane = params.lane;
    var head = h('div', { class: 'page-head' });
    var body = h('div', null, UI.loading());
    host.appendChild(head);
    host.appendChild(body);
    var ctxCache = null;
    // The threads this session is part of, with the owner or with other sessions. The panel reads them itself and is
    // put back after each draw, so a refresh of the page does not read them again.
    var current = null;
    var messageButton = UI.action('button', { class: 'btn small', type: 'button', text: 'Message this session', onclick: function () {
      if (current) messageDialog('lane:' + current.lane_id, U.sessionName(current));
    } });
    // The panel filters by the lane ID, which the page knows once the session is read: the address may be a handle.
    var messages = null;
    var stop = null, gone = false;

    function draw(detail, events) {
      // A read that answers after the page was left draws nothing and starts no panel (console-api.md, "Leaving a page").
      if (gone) return;
      var s = detail.session;
      current = s;
      if (!messages) messages = root.LabMessages.threadsPanel({ lane: s.lane_id }, { empty: 'No message to or from this session yet.', actions: messageButton });
      messageButton.classList.toggle('hidden', s.state === 'ended');
      U.clear(head);
      var bar = UI.contextBar(s, true);
      if (bar) head.appendChild(bar);
      // The project leads the page, as it leads the session's card.
      head.appendChild(h('div', { class: 'head-main' }, h('p', { class: 'crumbs' }, UI.link('#/', 'Sessions'), ' / ', s.machine_name),
        h('div', { class: 'head-project' }, projectChip(ctxCache || { projectsById: {} }, s.project_id, true),
          h('span', { class: 'sub' }, 'on ', UI.link('#/machines/' + s.machine_id, s.machine_name), ' ', UI.providerBadge(s.provider))),
        h('h1', null, U.sessionName(s), ' ', UI.stateBadge(s.state), U.sessionFlags(s).map(function (f) { return UI.badge(f, f === 'observed' || f === 'resumed' ? 'dim' : 'bad'); }), ' ', UI.contextLabel(s)),
        s.handle ? h('div', { class: 'handle', text: s.handle }) : null, LL.resumeLinks(s)));
      var actions = h('div', { class: 'btn-row wrap' });
      if (canAttach(s)) {
        actions.appendChild(UI.action('a', { class: 'btn primary', href: U.sessionTerminalHref(s), text: 'Terminal' }));
        actions.appendChild(UI.action('a', { class: 'btn', href: U.sessionPaneHref(s), text: 'Pane view' }));
        if (s.clear_input === true) actions.appendChild(UI.action('button', { class: 'btn', type: 'button', text: 'Clear input', onclick: function () {
          UI.clearInputDialog(s);
        } }));
      }
      if (s.state !== 'ended') {
        actions.appendChild(UI.action('button', { class: 'btn', type: 'button', text: 'Message', onclick: function () { messageDialog('lane:' + s.lane_id, U.sessionName(s)); } }));
        actions.appendChild(UI.action('button', { class: 'btn', type: 'button', text: 'Rename', onclick: function () { renameDialog(s).then(function (r) { if (r) afterRename(r, s, load); }); } }));
        actions.appendChild(UI.action('button', { class: 'btn danger-text', type: 'button', text: 'Stop', onclick: function () { stopDialog(s); } }));
      } else {
        if (canRelaunch(s)) actions.appendChild(h('button', { class: 'btn primary', type: 'button', text: 'Relaunch', onclick: function () { relaunchDialog(s).then(function (r) { if (r) load(); }); } }));
        var here = LL.resumeHereState(s);
        if (here.shown) {
          actions.appendChild(h('button', { class: 'btn primary', type: 'button', text: 'Resume here', disabled: !!here.reason, title: here.reason || null,
            onclick: function () { LL.resumeHereDialog(s, ctxCache || { projects: [], projectsById: {} }); } }));
          if (here.reason) actions.appendChild(h('span', { class: 'note', text: here.reason }));
        }
        actions.appendChild(UI.action('button', { class: 'btn', type: 'button', text: 'Rename handle', onclick: function () { renameDialog(s).then(function (r) { if (r) afterRename(r, s, load); }); } }));
        if (s.kind === 'managed' && (s.worktree_state === 'present' || s.worktree_state === 'kept')) {
          actions.appendChild(UI.action('button', { class: 'btn danger-text', type: 'button', text: 'Remove worktree', onclick: function () { worktreeDialog(s); } }));
        }
      }
      // Files opens the session's working directory in its project's Files view, when it lies in a root (files.md, "Links").
      var dir = s.worktree_path || s.cwd;
      if (dir && s.project_id && root.LabBrowse) {
        actions.appendChild(UI.action('button', { class: 'btn', type: 'button', text: 'Files', title: 'Browse ' + dir, onclick: function () {
          root.LabBrowse.openPath({ machine: s.machine_id, path: dir, project: s.project_id });
        } }));
      }
      head.appendChild(actions);

      var restore = UI.captureState(body);
      U.clear(body);
      var project = ctxCache && s.project_id ? projectName(ctxCache, s.project_id) : '';
      body.appendChild(UI.panel('Details', UI.facts([
        ['Machine', UI.link('#/machines/' + s.machine_id, s.machine_name)],
        ['Project', s.project_id ? UI.link('#/projects/' + s.project_id, project || U.shortId(s.project_id)) : ''],
        ['Provider', h('span', null, UI.providerBadge(s.provider), (s.model ? ' · ' + s.model : '') + (s.effort ? ' · ' + s.effort : ''))],
        ['Kind and role', s.kind + ' · ' + s.role],
        ['Tier', tierLine(s) ? tierLine(s) + (s.tier_reason ? ' — ' + s.tier_reason : '') : ''],
        ['Escalated from', s.escalated_from_lane_id ? UI.link('#/sessions/' + encodeURIComponent(s.escalated_from_lane_id), s.escalated_from || U.shortId(s.escalated_from_lane_id)) : ''],
        ['Launched over', root.LabOverride.launchedOver(events)],
        ['State', s.state + (s.state_reason ? ' (' + s.state_reason + ')' : '') + ' since ' + U.clock(s.state_at) + (s.stalled ? ' · stalled' : '')],
        ['Last activity', s.last_activity_at ? U.ago(s.last_activity_at) + ' ago' : ''],
        ['Directory', s.cwd], ['Worktree', s.worktree_path ? s.worktree_path + ' (' + s.worktree_state + ')' : ''],
        ['Branch', s.branch], ['Issue', s.issue_ref],
      ].concat(LL.optionsFacts(s.launch_options)).concat([
        ['Resumed from', s.resumed_from_lane_id ? UI.link(U.sessionHref({ handle: s.resumed_from_handle, lane_id: s.resumed_from_lane_id }), s.resumed_from_handle || U.shortId(s.resumed_from_lane_id)) : ''],
        ['Terminal', s.tmux_target ? s.tmux_target + (s.tmux_console ? ' (console tmux)' : '') : s.terminal_kind || 'none'],
        ['Process', s.pid ? 'pid ' + s.pid : ''],
        ['CLI', [s.cli_version, s.entrypoint].filter(Boolean).join(' · ')],
        ['Subagents', s.subagents || ''],
        ['Context', U.contextInfo(s) ? U.contextInfo(s).label + ' (' + U.contextInfo(s).tip + ')' : ''],
        ['Warnings', (s.warnings || []).join(', ')],
        ['Ended', s.ended_at ? U.clock(s.ended_at) + ' (' + (s.end_reason || '') + ')' : ''],
        ['Stop requested', s.stop_requested_at ? U.clock(s.stop_requested_at) + ' (' + (s.stop_mode || '') + ')' : ''],
        ['Handle', s.handle], ['Lane', s.lane_id], ['Provider session', s.provider_session_id],
        ['Freshness', s.freshness],
      ]))));
      body.appendChild(UI.panel('Generations', UI.table([
        { label: '#', cell: function (g) { return g.generation; } },
        { label: 'Started', cell: function (g) { return U.clock(g.started_at); } },
        { label: 'Reason', cell: function (g) { return g.start_reason; } },
        { label: 'Ended', cell: function (g) { return g.ended_at ? U.clock(g.ended_at) + (g.end_reason ? ' (' + g.end_reason + ')' : '') : ''; } },
        { label: 'Provider session', cell: function (g) { return g.provider_session_id || ''; } },
      ], (detail.generations || []).slice().reverse(), { empty: 'No generation yet.' })));
      body.appendChild(messages.node);
      var shown = events.filter(function (e) { return e.type !== 'session.activity'; }).slice(-40).reverse();
      body.appendChild(UI.panel('History', UI.table([
        { label: 'When', cell: function (e) { return U.clock(e.occurred_at || e.recorded_at); } },
        { label: 'Event', cell: function (e) { return e.type; } },
        { label: 'By', cell: function (e) { return e.actor.kind; } },
        { label: 'Detail', cls: 'main', cell: function (e) {
          var text = eventSummary(e);
          var tail = e.data && e.data.screen_tail;
          return h('div', null, text, tail ? h('pre', { class: 'screen small', 'data-scroll-key': 'tail-' + e.id, text: tail }) : null);
        } },
      ], shown, { empty: 'No events.' })));
      restore();
    }

    function load() {
      // The history is read by the lane ID, which the detail names; the address may be a handle.
      return API.sessionDetail(lane).then(function (detail) {
        return API.eventsFor('session', detail.session.lane_id).then(function (events) { return [detail, events]; });
      }).then(function (r) { draw(r[0], r[1]); }, function (e) {
        if (gone) return;
        U.clear(body); U.clear(head);
        head.appendChild(h('h1', { text: 'Session' }));
        body.appendChild(UI.errorBox(e.status === 404 ? 'This session is not known to the console.' : e));
      });
    }
    context().then(function (c) { ctxCache = c; }, function () {}).then(load).then(function () {
      if (gone) return;
      stop = Live.watch({ types: ['session.', 'message.'], match: function (ev) { return ev.subject && (ev.subject.id === (current ? current.lane_id : lane) || ev.subject.kind === 'machine'); }, every: 30000 }, load);
    });
    return function () { gone = true; if (stop) stop(); if (messages) messages.stop(); };
  }

  root.LabSessions = {
    sessionsView: sessionsView, sessionList: sessionList, sessionView: sessionView, launchDialog: launchDialog, launchFields: launchFields, launchRequest: launchRequest, withOption: withOption, stopDialog: stopDialog,
    relaunchDialog: relaunchDialog, messageDialog: messageDialog, context: context, projectName: projectName, projectChip: projectChip, canAttach: canAttach,
    radarBlips: radarBlips, noticeWatches: noticeWatches,
  };
})(window);
