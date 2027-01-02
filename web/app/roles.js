// A project's roles (roles.md, "UI"): the Roles panel of the project page, which takes the Coordinator panel's place.
// The coordinator's card comes first, as before; a card follows for each role, with its address, lifecycle, provider,
// machine and home, its live sessions, and the actions the role allows; Add role offers the Planner, Reviewer and
// Folder manager templates. The first half is the logic that node tests; the second draws the panel. A role's text goes
// into the page as text, never as markup.
(function (root) {
  'use strict';

  var SLUG = /^[a-z][a-z0-9-]{0,31}$/;
  var RESERVED = ['coordinator', 'worker', 'driven', 'owner', 'lane', 'name', 'handle', 'project', 'role'];
  // The store's limits (protocol.MaxRoleName, MaxRoleDescription, MaxRoleInstruction) count UTF-8 bytes, not characters.
  var MAX_NAME = 200;
  var MAX_DESCRIPTION = 500;
  var MAX_INSTRUCTIONS = 64 * 1024;
  function utf8Length(text) { return new TextEncoder().encode(text).length; }
  var PROVIDERS = [['claude', 'Claude Code'], ['codex', 'Codex'], ['other', 'The other provider: the one that did not write the work it serves'], ['random', 'Random']];
  var PROVIDER_NAME = { claude: 'Claude Code', codex: 'Codex', other: 'the other provider', random: 'random' };
  // CHOOSES is the provider list's choice for coordinator_chooses: it is no provider of its own.
  var CHOOSES = 'coordinator';
  var CHOOSES_OPTION = [CHOOSES, 'Coordinator chooses: the provider and model, at each launch'];
  // providerChoice is what the provider list shows for a role.
  function providerChoice(r) { return r && r.coordinator_chooses ? CHOOSES : (r && r.provider) || 'claude'; }

  // templates fill the role dialog (roles.md, "UI"); the owner edits any field.
  function templates(project) {
    var home = project.home_repository || ((project.repositories || [])[0] || {}).slug || '';
    var folder = ((project.folders || [])[0] || {}).slug || '';
    return {
      planner: {
        slug: 'planner', name: 'Planner', lifecycle: 'standing', home: home, mode: 'checkout', provider: 'claude',
        description: 'Plans any task larger than one worker’s, and answers with the plan.',
        instructions: 'When the coordinator asks for a plan, write it to a markdown file under plans/ in your home, commit nothing, and answer in the thread with the plan attached: the steps, the workers it needs, and the acceptance checks of each. Launch nothing.',
      },
      reviewer: {
        slug: 'reviewer', name: 'Reviewer', lifecycle: 'on_demand', home: home, mode: 'worktree', provider: 'other', reviews: true,
        description: 'Reviews a worker’s review target as the provider that did not write it.',
        instructions: 'Review the pull request or branch and exact commit named in your opening prompt. Check out that commit in your worktree and run its tests. With a pull request, record your review with gh pr review; without one, answer the coordinator in its thread with [review approve] <branch>@<sha> or [review changes] <branch>@<sha> and your findings.',
      },
      manager: {
        slug: folder ? folder + '-manager' : 'folder-manager', name: 'Folder manager', lifecycle: 'standing', home: folder, mode: 'directory',
        provider: 'claude', manages: true,
        description: 'Keeps the folder committed: the only session that writes it.',
        instructions: 'You are the only session that writes this folder. Pull with --rebase when you start and before each change, apply the changes other sessions send you one at a time, commit each with a Conventional Commit on the folder’s current branch, and answer each sender in its thread.',
      },
    };
  }

  // homeOptions are the repositories and folders a role's home may be, by slug.
  function homeOptions(project) {
    var out = (project.repositories || []).map(function (r) { return [r.slug, 'Repository ' + r.slug + (r.home ? ' (home)' : '')]; });
    return out.concat((project.folders || []).map(function (f) { return [f.slug, 'Folder ' + f.slug]; }));
  }

  // homeKind says whether a slug is a folder of the project.
  function homeKind(project, slug) {
    return (project.folders || []).some(function (f) { return f.slug === slug; }) ? 'folder' : 'repository';
  }

  // goTrim trims as Go's strings.TrimSpace does: JS trim() keeps U+0085, which TrimSpace strips.
  function goTrim(s) { return String(s || '').replace(/^[\s\u0085]+|[\s\u0085]+$/g, ''); }

  // CONTROL is any Unicode control character (category Cc), which the store refuses in a name and a description.
  var CONTROL = /[\u0000-\u001f\u007f-\u009f]/;

  // roleBody turns the dialog's values into a request: every field when adding (r null), and only the changed ones when
  // editing. It throws an Error that names what is wrong, before anything is sent.
  function roleBody(v, r, project) {
    var name = goTrim(v.name);
    var description = goTrim(v.description);
    var instructions = goTrim(v.instructions);
    if (!name) throw new Error('A role needs a name.');
    if (utf8Length(name) > MAX_NAME || CONTROL.test(name)) throw new Error('The name is one line of at most ' + MAX_NAME + ' bytes.');
    if (utf8Length(description) > MAX_DESCRIPTION || CONTROL.test(description)) throw new Error('The description is one line of at most ' + MAX_DESCRIPTION + ' bytes.');
    if (utf8Length(instructions) > MAX_INSTRUCTIONS) throw new Error('The instructions are at most 64 KiB.');
    var home = String(v.home || '');
    if (!home) throw new Error('Choose the role’s home: a repository or a folder.');
    var kind = homeKind(project, home);
    var mode = kind === 'folder' ? 'directory' : (v.mode === 'worktree' ? 'worktree' : 'checkout');
    var max = Number(v.max_sessions || 1);
    if (!(max >= 1 && max <= 5) || Math.floor(max) !== max) throw new Error('Sessions at once is from 1 to 5.');
    var body = {};
    if (!r) {
      var slug = String(v.slug || '').trim();
      if (!SLUG.test(slug) || RESERVED.indexOf(slug) >= 0) {
        throw new Error('The slug is a lowercase letter, then letters, digits and hyphens, up to 32 characters, and not one of ' + RESERVED.join(', ') + '.');
      }
      body.slug = slug;
    }
    var next = {
      name: name, description: description, instructions: instructions, lifecycle: v.lifecycle === 'on_demand' ? 'on_demand' : 'standing',
      home: home, mode: mode, provider: v.provider || 'claude', model: String(v.model || '').trim(), effort: String(v.effort || ''), tier: String(v.tier || ''), machine: v.machine === 'choose' ? '' : String(v.machine || ''),
      machine_choice: v.machine === 'choose' ? 'choose' : 'configured',
      coordinator_chooses: false,
      max_sessions: max, coordinator_may_start: !!v.coordinator_may_start, reviews: !!v.reviews,
      folders: (v.folders || []).filter(function (s) { return s && s !== home; }),
    };
    // "Coordinator chooses" is a choice of the provider list, for an on-demand role: the coordinator names the provider
    // and the model at each launch, and a launch that names none falls back to the other provider and the CLI's model.
    if (next.provider === CHOOSES) {
      if (next.lifecycle !== 'on_demand') throw new Error('Only an on-demand role lets the coordinator choose its provider.');
      next.provider = 'other';
      next.model = '';
      next.effort = '';
      next.tier = '';
      next.coordinator_chooses = true;
    }
    Object.keys(next).forEach(function (k) {
      var current = r ? (k === 'machine' ? (r.machine_id || '') : r[k]) : undefined;
      if (r && k === 'coordinator_chooses') current = !!current;
      if (r && k === 'machine_choice') current = current || 'configured';
      if (r && k === 'effort') current = current || '';
      if (r && k === 'tier') current = current || '';
      if (!r || JSON.stringify(current) !== JSON.stringify(next[k])) body[k] = next[k];
    });
    return body;
  }

  // liveSessions are the role's sessions that have not ended.
  function liveSessions(r) {
    return (r.sessions || []).filter(function (s) { return s.state !== 'ended'; });
  }

  // actions says what the role's card offers (roles.md, "UI"): a standing role Start (Restart once its session ended),
  // Adopt and Release, Message while it runs; an on-demand role Launch while it has room; every role Edit and Delete.
  function actions(r) {
    var live = liveSessions(r);
    var out = [];
    if (r.lifecycle === 'standing') {
      if (!live.length) out.push(r.lane_id && !r.adopted ? 'restart' : 'start');
      if (!live.length) out.push('adopt');
      if (r.lane_id) out.push('release');
      if (live.length) out.push('message');
    } else if (live.length < r.max_sessions) {
      out.push('launch');
    }
    return out.concat(['edit', 'delete']);
  }

  // summary is the role's provider, model, machine and home, as a line of its card.
  function summary(r) {
    var parts = [r.coordinator_chooses ? 'the coordinator chooses the provider and model' : PROVIDER_NAME[r.provider] || r.provider];
    if (r.model && !r.coordinator_chooses) parts[0] += ' (' + r.model + ')';
    parts.push(r.machine_choice === 'choose' ? 'the coordinator chooses the machine' : 'on ' + (r.machine || 'the coordinator’s machine'));
    var home = r.home_kind === 'folder' ? 'the folder ' + r.home : (r.mode === 'worktree' ? 'a worktree of ' : 'the checkout of ') + r.home;
    parts.push('in ' + home);
    if (r.lifecycle === 'on_demand') parts.push('up to ' + r.max_sessions + ' at once');
    var line = parts.join(' · ');
    return line.charAt(0).toUpperCase() + line.slice(1);
  }

  var TIER_NAMES = { light: 'Light', standard: 'Standard', deep: 'Deep' };

  // reviewTier says at what tier a launch of the role for the session lane runs when the owner names no tier
  // (coordinators.md, "Review sizing"): sized is the lane's tier when the project sizes reviews and the role is its
  // reviewer at a tier (one the coordinator chooses for, or bound to a tier), and text is the start dialog's hint.
  function reviewTier(p, r, lane) {
    var sizing = !!(p && p.economy && p.economy.review_sizing) && !!r.reviews;
    if (sizing && !r.coordinator_chooses && !r.tier) {
      return { sized: '', text: 'It binds its own model and effort, so it keeps them whatever the work\u2019s tier.' };
    }
    if (sizing && lane && TIER_NAMES[lane.tier]) {
      return { sized: lane.tier, text: 'Reviews are sized to the work: it runs at ' + TIER_NAMES[lane.tier] + ', the tier of ' + (lane.handle || lane.lane_id) + ', unless you pick a tier here.' };
    }
    if (sizing) {
      return { sized: '', text: 'Reviews are sized to the work: for a session that ran at a tier, it runs at that session\u2019s tier unless you pick one here.' + (r.tier ? ' Otherwise its own tier, ' + (TIER_NAMES[r.tier] || r.tier) + '.' : '') };
    }
    return { sized: '', text: r.tier ? 'Blank: its own tier, ' + (TIER_NAMES[r.tier] || r.tier) + '.' : 'Blank: its own model and effort.' };
  }

  // standingStreams are the project's streams with a standing coordinator of their own, in their order (coordinators.md,
  // "Streams").
  function standingStreams(p) {
    return (p.streams || []).filter(function (s) { return s.lead === 'standing'; });
  }

  // streamRunning says the stream names a coordinator that has not ended.
  function streamRunning(s) {
    return !!s.coordinator_lane_id && !!s.state && s.state !== 'ended';
  }

  // streamActions says what a stream coordinator's card offers (roles.md, "UI"): Start (Restart once a coordinator the
  // console launched ended) and Adopt while none runs and the project allows standing coordinators, Release while the
  // stream names one, and Message while it runs.
  function streamActions(s, allowed) {
    var running = streamRunning(s);
    var out = [];
    if (!running && allowed) {
      out.push(s.coordinator_lane_id && !s.coordinator_adopted ? 'restart' : 'start');
      out.push('adopt');
    }
    if (s.coordinator_lane_id) out.push('release');
    if (running) out.push('message');
    return out;
  }

  // streamCandidates are the sessions the owner may make a stream's coordinator: live workers and sessions of the
  // owner's, of the stream or of none.
  function streamCandidates(s, sessions) {
    return (sessions || []).filter(function (x) {
      return x.state !== 'pending' && x.state !== 'ended' && (x.role === 'worker' || x.role === 'driven') && (!x.stream || x.stream.slug === s.slug);
    });
  }

  var X = {
    reviewTier: reviewTier,
    templates: templates, homeOptions: homeOptions, homeKind: homeKind, roleBody: roleBody, liveSessions: liveSessions,
    actions: actions, summary: summary, providerChoice: providerChoice, CHOOSES: CHOOSES, RESERVED: RESERVED,
    standingStreams: standingStreams, streamActions: streamActions, streamCandidates: streamCandidates,
  };

  if (typeof module !== 'undefined' && module.exports) { module.exports = X; return; }

  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, S = root.LabSessions;
  var h = U.h;

  // roleDialog adds a role (r null, from a template's values t) or edits one.
  function roleDialog(p, r, t, machines) {
    var v = r || t || {};
    var folders = (p.folders || []).map(function (f) {
      var box = h('input', { type: 'checkbox', value: f.slug, checked: (v.folders || []).indexOf(f.slug) >= 0 });
      return { slug: f.slug, node: h('label', { class: 'folder-option' }, box, ' ', f.name + ' (' + f.slug + ')'), box: box };
    });
    // The provider list offers "Coordinator chooses" only for an on-demand role, and the model field hides with it.
    var provider = h('select', { name: 'provider', 'aria-label': 'Provider' });
    function fillProviders() {
      var was = provider.value || providerChoice(v);
      var options = PROVIDERS.concat(lifecycle.value === 'on_demand' ? [CHOOSES_OPTION] : []);
      U.clear(provider);
      options.forEach(function (o) { provider.appendChild(h('option', { value: o[0], text: o[1] })); });
      provider.value = options.some(function (o) { return o[0] === was; }) ? was : 'claude';
      syncModel();
    }
    // syncModel hides the Model and Effort fields, labels and all, while the coordinator chooses them.
    function syncModel() {
      var off = provider.value === CHOOSES;
      var form = provider.closest && provider.closest('form');
      if (!form) return;
      ['model', 'effort', 'tier'].forEach(function (n) {
        var c = form.querySelector('[name="' + n + '"]');
        var f = c && c.closest('.field');
        if (f) f.style.display = off ? 'none' : '';
      });
    }
    var lifecycle = h('select', { name: 'lifecycle', 'aria-label': 'Lifecycle' },
      h('option', { value: 'standing', text: 'Standing: one session, kept running and restarted' }),
      h('option', { value: 'on_demand', text: 'On demand: launched for a task, then stopped' }));
    lifecycle.value = v.lifecycle || 'standing';
    lifecycle.addEventListener('change', fillProviders);
    provider.addEventListener('change', syncModel);
    fillProviders();
    root.setTimeout(syncModel, 0);
    var fields = (r ? [] : [{ name: 'slug', label: 'Slug', required: true, value: v.slug || '', placeholder: 'planner', help: 'Its address is <slug>:' + p.slug + '. Lowercase, it never changes.' }]).concat([
      { name: 'name', label: 'Name', required: true, value: v.name || '' },
      { name: 'description', label: 'Description', value: v.description || '', help: 'One line: what it is for. The coordinator’s brief and the directory show it.' },
      { name: 'instructions', label: 'Instructions', type: 'textarea', rows: 6, value: v.instructions || '', help: 'Its part of its brief, as markdown.' },
      { name: 'lifecycle', label: 'Lifecycle', type: 'custom', node: lifecycle, get: function () { return lifecycle.value; } },
      { name: 'home', label: 'Home', type: 'select', value: v.home || '', options: [['', 'Choose…']].concat(homeOptions(p)), help: 'Where it runs. A folder’s manager has the folder as its home.' },
      { name: 'mode', label: 'In a repository', type: 'select', value: v.mode === 'worktree' ? 'worktree' : 'checkout', options: [['checkout', 'Its checkout'], ['worktree', 'A worktree of its own']] },
      { name: 'provider', label: 'Provider', type: 'custom', node: provider, get: function () { return provider.value; } },
      root.LabLaunch.modelField(providerChoice(v), v.model),
      root.LabLaunch.effortField(providerChoice(v), v.effort),
      { name: 'tier', label: 'Tier', type: 'select', value: v.tier || '', options: [['', 'None: its own model and effort'], ['light', 'Light'], ['standard', 'Standard'], ['deep', 'Deep']],
        help: 'A tier gives it the project\u2019s model and effort for that tier (Settings, Models and tiers); a model or effort above wins.' +
          (p.economy && p.economy.review_sizing ? ' The project\u2019s reviewer at a tier, or one the coordinator chooses for, runs at the tier of the work it reviews instead (Settings, Models and tiers, Reviews), unless its launch names one.' : '') },
      { name: 'machine', label: 'Machine', type: 'select', value: v.machine_choice === 'choose' ? 'choose' : (v.machine_id || ''), options: [['', 'The coordinator’s machine'], ['choose', 'Coordinator chooses']].concat(machines.map(function (m) { return [m.id, m.name]; })) },
      { name: 'max_sessions', label: 'Sessions at once (on demand)', type: 'number', min: 1, max: 5, value: v.max_sessions || 1 },
      { name: 'coordinator_may_start', label: 'The coordinator may launch it (on demand)', type: 'checkbox', value: v.coordinator_may_start === undefined ? true : v.coordinator_may_start },
      { name: 'reviews', label: 'It is the project’s reviewer: its approving review lets the coordinator merge', type: 'checkbox', value: !!v.reviews },
    ]);
    if (folders.length) {
      fields.push({ name: 'folders', label: 'Folders', type: 'custom', node: h('div', { class: 'folder-options' }, folders.map(function (f) { return f.node; })),
        get: function () { return folders.filter(function (f) { return f.box.checked; }).map(function (f) { return f.slug; }); },
        help: 'Folders its launches get beside its home.' });
    }
    if (!r && t && t.manages) {
      fields.push({ name: 'manages', label: 'Make it the manager of its home folder: the only session that writes it', type: 'checkbox', value: true });
    }
    return UI.form({
      title: r ? 'Edit the role ' + r.slug : 'Add a role to ' + p.name,
      submit: r ? 'Save' : 'Add',
      intro: 'A role is a session with a job. The coordinator asks a standing role by message and launches an on-demand one; only you start, adopt or release a standing one.',
      fields: fields,
      onSubmit: function (values) {
        if (!values.folders) values.folders = [];
        var body = roleBody(values, r, p);
        if (r) return Object.keys(body).length ? API.updateRole(p.id, r.id, body) : true;
        return API.addRole(p.id, body).then(function (res) {
          if (values.manages && homeKind(p, body.home) === 'folder') return API.updateFolder(p.id, body.home, { manager_role: body.slug });
          return res;
        });
      },
    });
  }

  // addRole asks for a template, then opens the role dialog with its values.
  function addRole(p, machines) {
    var t = templates(p);
    var options = [['planner', 'Planner: standing, in the home repository'], ['reviewer', 'Reviewer: on demand, the other provider, a worktree']];
    if ((p.folders || []).length) options.push(['manager', 'Folder manager: standing, in a folder, its only writer']);
    options.push(['', 'Empty: start from nothing']);
    var chosen = null;
    return UI.form({
      title: 'Add a role to ' + p.name,
      submit: 'Next',
      intro: 'Start from a template; you edit every field next.',
      fields: [{ name: 'template', label: 'Template', type: 'select', value: 'planner', options: options }],
      onSubmit: function (v) { chosen = v.template; return true; },
    }).then(function (res) {
      if (!res) return res;
      return roleDialog(p, null, chosen ? t[chosen] : { home: p.home_repository }, machines);
    });
  }

  // startDialog starts a standing role's session, or launches an on-demand one's, with an opening prompt of the
  // owner's choice: the role's brief when the field is left as it is.
  function startDialog(p, r, sessions) {
    var restart = r.lifecycle === 'standing' && r.lane_id && !r.adopted;
    var fields = [
      { name: 'prompt', label: 'Opening prompt', type: 'textarea', rows: 5, value: '', placeholder: restart ? 'Blank: the prompt of its last generation' : 'Blank: the role’s brief',
        help: restart ? 'The task it starts with. A restart repeats its last prompt when blank.' : 'Blank sends the role’s brief, rendered from the project and its instructions.' },
      { name: 'name', label: 'Session name', value: '', placeholder: p.slug + '-' + r.slug, help: 'Blank: its handle.' },
    ];
    if (r.lifecycle === 'on_demand') {
      fields.push(root.LabLaunch.queueSection());
      var others = (sessions || []).filter(function (s) { return s.state !== 'ended' && s.role !== r.slug; });
      var laneOf = function (v) { return others.filter(function (s) { return (s.handle || s.lane_id) === v; })[0] || null; };
      var forLane = h('select', { name: 'for_lane' }, [['', 'None']].concat(others.map(function (s) { return [s.handle || s.lane_id, U.sessionName(s) + ' · ' + s.provider]; })).map(function (o) {
        return h('option', { value: o[0], text: o[1] });
      }));
      var tierHint = h('span', { class: 'help', 'data-review-tier': '' });
      var tier = h('select', { name: 'tier' });
      var syncTier = function () {
        var at = reviewTier(p, r, laneOf(forLane.value));
        var keep = tier.value;
        tier.replaceChildren.apply(tier, [['', at.sized ? 'The work\u2019s tier: ' + TIER_NAMES[at.sized] : (r.tier ? 'Its own: ' + (TIER_NAMES[r.tier] || r.tier) : 'Its own model and effort')]]
          .concat([['light', 'Light'], ['standard', 'Standard'], ['deep', 'Deep']]).map(function (o) { return h('option', { value: o[0], text: o[1] }); }));
        tier.value = keep;
        tierHint.textContent = at.text;
        tierHint.dataset.reviewTier = at.sized;
      };
      forLane.addEventListener('change', syncTier);
      syncTier();
      fields.push({ name: 'for_lane', label: 'For the session', type: 'custom', node: forLane, labelFor: forLane, get: function () { return forLane.value; },
        help: 'The session whose work it serves, such as the worker whose review target it reviews. The provider other is the one that session is not.' });
      fields.push({ name: 'tier', label: 'Tier', type: 'custom', node: h('div', { class: 'field-stack' }, tier, tierHint), labelFor: tier, get: function () { return tier.value; } });
    }
    var verb = r.lifecycle === 'standing' ? (restart ? 'Restart' : 'Start') : 'Launch';
    return UI.form({
      title: verb + ' ' + r.name,
      submit: verb,
      intro: summary(r) + '.',
      fields: fields,
      onSubmit: function (v) {
        var body = {};
        if (v.prompt.trim()) body.prompt = v.prompt;
        if (v.name.trim()) body.name = v.name.trim();
        if (v.for_lane) body.for_lane = v.for_lane;
        if (v.tier) body.tier = v.tier;
        if (v.launch_queue && v.launch_queue.queue) { body.queue = true; body.ttl = v.launch_queue.ttl; }
        return root.LabOverride.attempt(function (override) {
          var req = Object.assign({}, body);
          if (override === 'queue') { req.queue = true; req.ttl = '30m'; }
          else if (override) { req.override = true; delete req.queue; delete req.ttl; }
          return API.startRole(p.id, r.id, req);
        }, function (desc) { return root.LabOverride.ask(desc, verb + ' anyway', r.lifecycle === 'on_demand' && !body.queue); }, verb.toLowerCase() + ' it');
      },
    }).then(function (res) { if (res) UI.toast(r.name + ' requested.'); return res; });
  }

  // adoptDialog makes one of the project's live sessions the standing role's session.
  function adoptDialog(p, r, sessions) {
    var candidates = (sessions || []).filter(function (s) { return s.state !== 'pending' && s.state !== 'ended' && (s.role === 'worker' || s.role === 'driven'); });
    if (!candidates.length) {
      return UI.notice('No session to adopt', h('p', { class: 'note', text: 'The project has no live worker or session of yours to make its ' + r.slug + '. Start one instead.' }));
    }
    return UI.form({
      title: 'Adopt a session into ' + r.name,
      submit: 'Adopt',
      intro: 'It keeps running where it runs; ' + r.address + ' reaches it, and the console does not restart it if it ends.',
      fields: [
        { name: 'lane', label: 'Session', type: 'select', value: candidates[0].lane_id, options: candidates.map(function (s) { return [s.lane_id, U.sessionName(s) + ' · ' + s.machine_name + ' · ' + s.provider + ' · ' + s.role]; }) },
        { name: 'brief', label: 'Send it a brief as your message', type: 'textarea', rows: 4, value: '', help: 'Blank sends nothing.' },
      ],
      onSubmit: function (v) { return API.adoptRole(p.id, r.id, v.lane, v.brief); },
    }).then(function (res) { if (res) UI.toast('Adopted into ' + r.slug + '.'); return res; });
  }

  function confirmRelease(p, r) {
    return UI.form({
      title: 'Release ' + r.name,
      submit: 'Release',
      intro: 'Its session stops being the ' + r.slug + ' and keeps running in its earlier role. The role has no session until you start or adopt one.',
      onSubmit: function () { return API.releaseRole(p.id, r.id); },
    });
  }

  function confirmDelete(p, r) {
    return UI.form({
      title: 'Delete the role ' + r.slug,
      danger: true,
      submit: 'Delete',
      intro: 'The project forgets the role; a folder it manages loses its manager. Ended sessions keep its name. A role with a live session cannot be deleted: stop or release it first.',
      onSubmit: function () { return API.removeRole(p.id, r.id); },
    });
  }

  // sessionsList shows a role's live sessions, each with a link and, for an on-demand role, Stop.
  function sessionsList(r, sessions, reload) {
    var live = liveSessions(r);
    if (!live.length) return h('p', { class: 'note', text: r.lifecycle === 'standing' ? 'No session runs.' : 'No session runs. Launch one, or the coordinator does.' });
    var full = {};
    (sessions || []).forEach(function (s) { full[s.lane_id] = s; });
    return h('ul', { class: 'role-sessions' }, live.map(function (s) {
      var row = full[s.lane_id] || { lane_id: s.lane_id, handle: s.handle, machine_name: s.machine, kind: 'managed' };
      return h('li', null, UI.link(U.sessionHref(row), s.handle || U.shortId(s.lane_id)), ' ', UI.stateBadge(s.state), ' ',
        h('span', { class: 'sub', text: s.machine + ' · ' + s.provider + ' · by ' + s.launched_by }),
        UI.action('button', { class: 'link-btn danger-text', type: 'button', text: 'Stop', onclick: function () { S.stopDialog(row).then(function (res) { if (res) reload(); }); } }));
    }));
  }

  // card draws one role.
  function card(p, r, sessions, machines, reload) {
    function after(promise) { return promise.then(function (res) { if (res) reload(); }); }
    var live = liveSessions(r);
    var buttons = actions(r).map(function (a) {
      switch (a) {
        case 'start': return h('button', { class: 'btn small primary', type: 'button', text: 'Start', onclick: function () { after(startDialog(p, r, sessions)); } });
        case 'restart': return h('button', { class: 'btn small primary', type: 'button', text: 'Restart', onclick: function () { after(startDialog(p, r, sessions)); } });
        case 'launch': return h('button', { class: 'btn small primary', type: 'button', text: 'Launch', onclick: function () { after(startDialog(p, r, sessions)); } });
        case 'adopt': return h('button', { class: 'btn small', type: 'button', text: 'Adopt', onclick: function () { after(adoptDialog(p, r, sessions)); } });
        case 'release': return h('button', { class: 'btn small', type: 'button', text: 'Release', onclick: function () { after(confirmRelease(p, r)); } });
        case 'message': return UI.action('button', { class: 'btn small', type: 'button', text: 'Message', onclick: function () { S.messageDialog(r.address, r.address); } });
        case 'edit': return UI.action('button', { class: 'btn small', type: 'button', text: 'Edit', onclick: function () { after(roleDialog(p, r, null, machines)); } });
        default: return UI.action('button', { class: 'btn small danger-text', type: 'button', text: 'Delete', onclick: function () { after(confirmDelete(p, r)); } });
      }
    });
    var failure = r.launch_failure && !live.length
      ? h('p', { class: 'form-error', text: 'Its session could not start (' + r.launch_failure.code + (r.launch_failure.detail ? ': ' + r.launch_failure.detail : '') + ').' })
      : null;
    return h('article', { class: 'role-card', 'data-role': r.slug },
      h('header', { class: 'folder-head' },
        h('div', { class: 'folder-title' }, h('strong', { text: r.name }), ' ', h('span', { class: 'sub mono', text: r.address })),
        h('div', { class: 'folder-badges' },
          UI.badge(r.lifecycle === 'standing' ? 'standing' : 'on demand', r.lifecycle === 'standing' ? 'accent' : 'muted'),
          r.reviews ? UI.badge('reviewer', 'ok') : null,
          r.adopted ? UI.badge('adopted', 'warn') : null,
          r.lifecycle === 'on_demand' && !r.coordinator_may_start ? UI.badge('owner launches', 'muted') : null)),
      r.description ? h('p', { class: 'folder-desc', text: r.description }) : null,
      h('p', { class: 'folder-meta', text: summary(r) }),
      sessionsList(r, sessions, reload),
      failure,
      h('div', { class: 'btn-row wrap' }, buttons));
  }

  // streamStartDialog starts a standing stream's coordinator, or restarts the ended one the console launched, with an
  // opening prompt of the owner's choice: the stream coordinator's brief when the field is left as it is.
  function streamStartDialog(p, s, restart) {
    var verb = restart ? 'Restart' : 'Start';
    return UI.form({
      title: verb + ' the coordinator of ' + s.name,
      submit: verb,
      intro: 'It runs on the project’s coordinator machine, in the checkout of its home repository, with the project’s coordinator provider and model; ' + s.address + ' reaches it.',
      fields: [
        { name: 'prompt', label: 'Opening prompt', type: 'textarea', rows: 5, value: '', placeholder: restart ? 'Blank: the prompt of its last generation' : 'Blank: the stream coordinator’s brief',
          help: restart ? 'A restart repeats its last prompt when blank.' : 'Blank sends the stream coordinator’s brief, rendered from the project and the stream.' },
        { name: 'name', label: 'Session name', value: '', placeholder: p.slug + '-' + s.slug + '-coordinator', help: 'Blank: its handle.' },
      ],
      onSubmit: function (v) {
        var body = {};
        if (v.prompt.trim()) body.prompt = v.prompt;
        if (v.name.trim()) body.name = v.name.trim();
        return root.LabOverride.attempt(function (override) {
          var req = Object.assign({}, body);
          if (override) req.override = true;
          return API.startStream(p.id, s.id, req);
        }, function (desc) { return root.LabOverride.ask(desc, verb + ' anyway', false); }, verb.toLowerCase() + ' it');
      },
    }).then(function (res) { if (res) UI.toast('The coordinator of ' + s.name + ' requested.'); return res; });
  }

  // streamAdoptDialog makes one of the project's live sessions the stream's coordinator, with a brief the owner may
  // fill from the stream coordinator's brief and edit.
  function streamAdoptDialog(p, s, sessions) {
    var candidates = streamCandidates(s, sessions);
    if (!candidates.length) {
      return UI.notice('No session to adopt', h('p', { class: 'note', text: 'The project has no live worker or session of yours, of this stream or of none, to make the coordinator of ' + s.name + '. Start one instead.' }));
    }
    var lane = h('select', { 'aria-label': 'Session' }, candidates.map(function (x) {
      return h('option', { value: x.lane_id, text: U.sessionName(x) + ' · ' + x.machine_name + ' · ' + x.provider + ' · ' + x.role });
    }));
    var brief = h('textarea', { rows: 6, spellcheck: 'false', class: 'brief-text', 'aria-label': 'Brief' });
    var fill = UI.action('button', { class: 'link-btn', type: 'button', text: 'Fill with the stream coordinator’s brief', onclick: function () {
      return UI.run(API.streamBrief(p.id, s.id, lane.value)).then(function (r) { if (r) brief.value = r.brief || ''; });
    } });
    return UI.form({
      title: 'Adopt a session as the coordinator of ' + s.name,
      submit: 'Adopt',
      intro: 'It keeps running where it runs; ' + s.address + ' reaches it, its launches go into the stream, and the console does not restart it if it ends.',
      fields: [
        { name: 'lane', label: 'Session', type: 'custom', node: lane, get: function () { return lane.value; } },
        { name: 'brief', label: 'Send it a brief as your message', type: 'custom', node: h('div', null, brief, fill), get: function () { return brief.value.trim(); }, help: 'Blank sends nothing.' },
      ],
      onSubmit: function (v) { return API.adoptStream(p.id, s.id, v.lane, v.brief); },
    }).then(function (res) { if (res) UI.toast('Adopted as the coordinator of ' + s.name + '.'); return res; });
  }

  function confirmStreamRelease(p, s) {
    return UI.form({
      title: 'Release the coordinator of ' + s.name,
      submit: 'Release',
      intro: 'Its session stops being the stream’s coordinator and keeps running in its earlier role, in the stream. The project’s coordinator handles the stream until you start or adopt another.',
      onSubmit: function () { return API.releaseStream(p.id, s.id); },
    });
  }

  // streamCard draws a standing stream's coordinator, after the project's coordinator (roles.md, "UI").
  function streamCard(p, s, sessions, reload) {
    function after(promise) { return promise.then(function (res) { if (res) reload(); }); }
    var allowed = p.standing_leads_allowed !== false;
    var buttons = streamActions(s, allowed).map(function (a) {
      switch (a) {
        case 'start': return h('button', { class: 'btn small primary', type: 'button', text: 'Start', onclick: function () { after(streamStartDialog(p, s, false)); } });
        case 'restart': return h('button', { class: 'btn small primary', type: 'button', text: 'Restart', onclick: function () { after(streamStartDialog(p, s, true)); } });
        case 'adopt': return h('button', { class: 'btn small', type: 'button', text: 'Adopt', onclick: function () { after(streamAdoptDialog(p, s, sessions)); } });
        case 'release': return h('button', { class: 'btn small', type: 'button', text: 'Release', onclick: function () { after(confirmStreamRelease(p, s)); } });
        default: return UI.action('button', { class: 'btn small', type: 'button', text: 'Message', onclick: function () { S.messageDialog(s.address, s.address); } });
      }
    });
    var current = null;
    (sessions || []).forEach(function (x) { if (x.lane_id === s.coordinator_lane_id) current = x; });
    var line;
    if (!s.coordinator_lane_id) {
      line = h('p', { class: 'note', text: 'No coordinator: the project’s coordinator handles the stream.' });
    } else {
      var row = current || { lane_id: s.coordinator_lane_id, kind: 'managed' };
      line = h('p', { class: 'note stream-coordinator' }, UI.link(U.sessionHref(row), (current && current.handle) || U.shortId(s.coordinator_lane_id)), ' ', UI.stateBadge(s.state || 'ended'));
    }
    return h('article', { class: 'role-card stream-coordinator-card', 'data-stream': s.slug },
      h('header', { class: 'folder-head' },
        h('div', { class: 'folder-title' }, h('strong', { text: 'Coordinator of ' + s.name }), ' ', h('span', { class: 'sub mono', text: s.address })),
        h('div', { class: 'folder-badges' }, UI.badge('standing', 'accent'), UI.badge('stream', 'muted'), s.coordinator_adopted ? UI.badge('adopted', 'warn') : null)),
      line,
      allowed ? null : h('p', { class: 'note warn', text: 'Standing stream coordinators are off for this project: the stream keeps the one it has, and gets no new one.' }),
      h('div', { class: 'btn-row wrap' }, buttons));
  }

  // panel is the Roles panel: the coordinator's card (coordinator, the Coordinator panel's content), a card per
  // standing stream coordinator, then a card per role, and Add role.
  function panel(p, coordinator, sessions, machines, reload) {
    var live = machines.filter(function (m) { return m.status !== 'revoked'; });
    var add = UI.action('button', { class: 'btn small', type: 'button', text: 'Add role', onclick: function () { addRole(p, live).then(function (res) { if (res) reload(); }); } });
    var roles = p.roles || [];
    var coordinatorCard = h('article', { class: 'role-card coordinator-card', 'data-role': 'coordinator' },
      h('header', { class: 'folder-head' },
        h('div', { class: 'folder-title' }, h('strong', { text: 'Coordinator' }), ' ', h('span', { class: 'sub mono', text: 'coordinator:' + p.slug })),
        h('div', { class: 'folder-badges' }, UI.badge('standing', 'accent'), UI.badge('built in', 'muted'))),
      coordinator);
    var cards = [coordinatorCard].concat(standingStreams(p).map(function (s) { return streamCard(p, s, sessions, reload); })).concat(roles.map(function (r) { return card(p, r, sessions, machines, reload); }));
    var content = h('div', null, h('div', { class: 'role-cards' }, cards),
      roles.length ? null : h('p', { class: 'note empty', text: 'No roles yet. A role is a session with a job: a planner, a reviewer, a folder’s manager.' }));
    var node = UI.panel('Roles', content, add);
    node.classList.add('roles-panel');
    return node;
  }

  root.LabRoles = { panel: panel, logic: X };
})(typeof window !== 'undefined' ? window : globalThis);
