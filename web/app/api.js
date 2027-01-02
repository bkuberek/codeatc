// Every call the web UI makes to the console, in one place. The routes are those of console-api.md, terminal.md,
// messaging.md, metrics.md and coordinators.md; console-api.md names each with its answer.
(function (root) {
  'use strict';
  var U = root.LabUtil;

  // ApiError is a refusal of the console: the envelope's code and message, the HTTP status, and the envelope's other
  // fields as detail (such as the blocks and overridable of a launch a machine safety refused), and the answer's body,
  // for a field beside the envelope (the preview of a refused broadcast).
  function ApiError(status, code, message, detail, body) {
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.message = message;
    this.detail = detail || {};
    this.body = body || {};
  }
  ApiError.prototype = Object.create(Error.prototype);

  // request sends a call and answers with its JSON (or null for 204). A lost session sends the browser to sign in.
  function request(method, path, body, opts) {
    var init = { method: method, credentials: 'same-origin', headers: { Accept: 'application/json' } };
    if (body !== undefined) {
      init.headers['Content-Type'] = 'application/json';
      init.body = JSON.stringify(body);
    }
    if (opts && opts.signal) init.signal = opts.signal;
    return root.fetch(path, init).then(function (r) {
      if (r.status === 204) return null;
      return r.text().then(function (text) {
        var data = null;
        try { data = text ? JSON.parse(text) : null; } catch (e) { data = null; }
        if (r.ok) return data;
        var err = (data && data.error) || {};
        if (r.status === 401 && err.code === 'session_required') root.location.assign('/sign-in');
        throw new ApiError(r.status, err.code || 'http_' + r.status, err.message || ('HTTP ' + r.status), err, data);
      });
    });
  }

  // upload posts a multipart form (the browser sets its boundary) and answers with its JSON.
  function upload(path, form) {
    return root.fetch(path, { method: 'POST', credentials: 'same-origin', headers: { Accept: 'application/json' }, body: form }).then(function (r) {
      return r.text().then(function (text) {
        var data = null;
        try { data = text ? JSON.parse(text) : null; } catch (e) { data = null; }
        if (r.ok) return data;
        var err = (data && data.error) || {};
        if (r.status === 401 && err.code === 'session_required') root.location.assign('/sign-in');
        throw new ApiError(r.status, err.code || 'http_' + r.status, err.message || ('HTTP ' + r.status), err, data);
      });
    });
  }

  function get(path, params) { return request('GET', path + U.query(params)); }
  function post(path, body) { return request('POST', path, body === undefined ? {} : body); }
  function enc(id) { return encodeURIComponent(id); }
  function repositoryPath(project, repo) { return '/v1/projects/' + enc(project) + '/repositories/' + enc(repo); }
  function folderPath(project, folder) { return '/v1/projects/' + enc(project) + '/folders/' + enc(folder); }
  function rolePath(project, role) { return '/v1/projects/' + enc(project) + '/roles/' + enc(role); }
  function streamPath(project, stream) { return '/v1/projects/' + enc(project) + '/streams/' + enc(stream); }

  var consoleInfo = null;

  var API = {
    ApiError: ApiError,
    notificationRequest: function (method, suffix, body) { return request(method, "/v1/notifications" + suffix, body); },

    // --- the owner's session ---
    session: function () { return get('/v1/session'); },
    signOut: function () { return request('DELETE', '/v1/session'); },

    // --- machines (console-api.md, "Machines", "Join tokens and revocation") ---
    terminals: function (machine) { return get('/v1/terminals', { machine: machine }); },
    terminal: function (id) { return get('/v1/terminals/' + enc(id)); },
    openTerminal: function (machine, cwd) { return post('/v1/machines/' + enc(machine) + '/terminals', cwd ? { cwd: cwd } : {}); },
    closeTerminal: function (id) { return post('/v1/terminals/' + enc(id) + '/close'); },
    terminalHistory: function (id, lines) { return get('/v1/terminals/' + enc(id) + '/pane/scrollback', { lines: lines }); },
    // --- files from the terminal page (terminal.md, "Files from the browser") ---
    // body is {id, attachments, confirm}; the answer is {delivery}, 202 for a new one and 200 for a repeat of its id.
    sessionFiles: function (lane, body) { return post('/v1/sessions/' + enc(lane) + '/files', body); },
    terminalFiles: function (id, body) { return post('/v1/terminals/' + enc(id) + '/files', body); },
    fileDelivery: function (id) { return get('/v1/file-deliveries/' + enc(id)); },
    terminalURL: function (id, p) {
      var scheme = root.location.protocol === 'https:' ? 'wss:' : 'ws:';
      return scheme + '//' + root.location.host + '/v1/terminals/' + enc(id) + '/attach' + U.query(p);
    },

    machines: function (includeRevoked) { return get('/v1/machines', { include_revoked: includeRevoked ? '1' : '' }); },
    machine: function (id) { return get('/v1/machines/' + enc(id)); },
    revokeMachine: function (id) { return post('/v1/machines/' + enc(id) + '/revoke'); },
    // A machine's provider accounts and sign-in (console-api.md, "Subscriptions and provider sign-in"). The code is
    // sent once in its request's body and nowhere else.
    machineSubscriptions: function (id) { return get('/v1/machines/' + enc(id) + '/subscriptions'); },
    refreshSubscriptions: function (id) { return post('/v1/machines/' + enc(id) + '/subscriptions/refresh'); },
    startLogin: function (id, body) { return post('/v1/machines/' + enc(id) + '/logins', body); },
    login: function (id, login) { return get('/v1/machines/' + enc(id) + '/logins/' + enc(login)); },
    sendLoginCode: function (id, login, code) { return post('/v1/machines/' + enc(id) + '/logins/' + enc(login) + '/code', { code: code }); },
    cancelLogin: function (id, login) { return post('/v1/machines/' + enc(id) + '/logins/' + enc(login) + '/cancel'); },
    // body is {name}, {handle} or both: only what changed. The answer is {lane_id, name, handle}; lane takes a handle too.
    renameSession: function (lane, body) { return post('/v1/sessions/' + enc(lane) + '/rename', body); },
    allowWorkers: function (id, on) { return post('/v1/machines/' + enc(id) + '/allow-workers', { allow_workers: !!on }); },
    // The machine's own cap of workers; null goes back to the default_worker_cap setting. {"id", "worker_cap", "effective_worker_cap"}
    setWorktreeRoot: function (id, root) { return request('PUT', '/v1/machines/' + enc(id) + '/worktree-root', { worktree_root: root }); },
    setWorkerCap: function (id, cap) { return request('PUT', '/v1/machines/' + enc(id) + '/worker-cap', { worker_cap: cap }); },

    // --- settings (console-api.md, "Settings") ---
    settings: function () { return get('/v1/settings'); },                                  // {"settings", "set", "defaults", "console"}
    // updateSettings sends only the keys that changed; null resets a setting to its default. The answer is the GET's.
    // consoleInfo is the console's bootstrap info ({"version", "commit", "built", ...}); it is read once and kept, for the
    // footer and the More menu. fresh reads it again and keeps the new answer: the Machines pages compare each atcd
    // with the console that runs now, which an upgrade changes under an open tab.
    consoleInfo: function (fresh) {
      if (!consoleInfo || fresh) consoleInfo = get('/v1/settings').then(function (r) { return r.console || {}; }, function (e) { consoleInfo = null; throw e; });
      return consoleInfo;
    },
    updateSettings: function (patch) { return request('PATCH', '/v1/settings', patch); },
    joinTokens: function () { return get('/v1/join-tokens'); },
    createJoinToken: function (machineName) { return post('/v1/join-tokens', { machine_name: machineName }); },
    revokeJoinToken: function (id) { return post('/v1/join-tokens/' + enc(id) + '/revoke'); },

    // --- sessions and events (console-api.md, "Sessions", "Events") ---
    sessions: function (params) { return get('/v1/sessions', params); },
    sessionDetail: function (lane) { return get('/v1/sessions/' + enc(lane)); },
    // eventsFor lists the events about one subject, oldest first. The route's subject filter works without a type
    // only, so this asks for no type; it reads at most five pages of 1000.
    eventsFor: function (kind, id) {
      var all = [];
      function page(after, left) {
        return get('/v1/events', { subject_kind: kind, subject_id: id, after: after, limit: 1000 }).then(function (r) {
          all = all.concat(r.events || []);
          if ((r.events || []).length < 1000 || left <= 1) return all;
          return page(r.next, left - 1);
        });
      }
      return page(0, 5);
    },
    // recentEvents lists roughly the last n events of the log.
    recentEvents: function (n) {
      return get('/v1/events', { after: 0, limit: 1 }).then(function (r) {
        return get('/v1/events', { after: Math.max(0, r.latest - n), limit: n });
      });
    },
    eventStreamURL: '/v1/events/stream',

    // --- terminal (terminal.md) ---
    launchQueue: function (filters) { return get('/v1/launch-queue', filters); },
    unqueue: function (id) { return request('DELETE', '/v1/launch-queue/' + enc(id)); },
    launch: function (req) { return post('/v1/launches', req); },
    stop: function (lane, req) { return post('/v1/sessions/' + enc(lane) + '/stop', req); },
    removeWorktree: function (lane, force) { return post('/v1/sessions/' + enc(lane) + '/worktree/remove', { force: !!force }); },
    // relaunch starts generation n + 1 of an ended managed session (console-api.md, "Projects, approvals and
    // switches"). resume continues the last conversation; a prompt that is not blank replaces the last opening prompt
    // (a resume with none sends none). options, when given, are launch options that replace the last ones; override
    // relaunches over the machine's safeties that refused it before (terminal.md, "Owner override").
    relaunch: function (lane, resume, prompt, options, override) {
      var req = Object.assign({ resume: !!resume }, options || {});
      if (prompt) req.prompt = prompt;
      if (override) req.override = true;
      return post('/v1/sessions/' + enc(lane) + '/relaunch', req);
    },
    // resumeHere continues an ended observed session as a new managed lane (terminal.md, "Resume here").
    resumeHere: function (lane, body) { return post('/v1/sessions/' + enc(lane) + '/resume-here', body || {}); },
    paneURL: function (lane) { return '/v1/panes/' + enc(lane); },
    paneInput: function (lane, input, observed) {
      return post('/v1/panes/' + enc(lane) + '/input' + (observed ? '?confirm=observed' : ''), input);
    },
    clearInput: function (lane, observed) {
      return post('/v1/panes/' + enc(lane) + '/clear' + (observed ? '?confirm=observed' : ''), {});
    },
    paneScrollback: function (lane, lines) { return get('/v1/panes/' + enc(lane) + '/scrollback', { lines: lines }); },
    attachURL: function (lane, p) {
      var scheme = root.location.protocol === 'https:' ? 'wss:' : 'ws:';
      return scheme + '//' + root.location.host + '/v1/sessions/' + enc(lane) + '/attach' + U.query(p);
    },
    ATTACH_PROTOCOL: 'lab.attach.v1',

    // --- messages (console-api.md, "Messages" of the messaging feature) ---
    // inbox reads the owner's inbox: a number is the limit, an object the query ({limit, cursor, project, lane,
    // unread}). The answer has messages, awaiting, unread (the badge) and next, the cursor of the next page.
    inbox: function (params) { return get('/v1/inbox', typeof params === 'number' ? { limit: params } : params); },
    // markRead marks messages of the inbox read, or all of them.
    markRead: function (ids, all) { return post('/v1/inbox/read', all ? { all: true } : { ids: ids || [] }); },
    // inboxMark closes messages of the inbox without a reply: as is 'answered' (answered elsewhere) or 'dismissed'.
    // The answer is {results: [{id, result}], marked}.
    inboxMark: function (ids, as) { return post('/v1/inbox/mark', { ids: ids, as: as }); },
    // inboxReply sends one answer to several messages of the inbox from one session; id makes a retry send once.
    inboxReply: function (ids, body, attachments, id) {
      var req = { ids: ids, body: body };
      if (attachments && attachments.length) req.attachments = attachments;
      if (id) req.id = id;
      return post('/v1/inbox/reply', req);
    },
    // threads takes {limit, cursor, project, lane, unread}.
    threads: function (params) { return get('/v1/threads', params); },
    thread: function (id) { return get('/v1/threads/' + enc(id)); },
    directory: function () { return get('/v1/directory'); },
    // conversation reads a session's messages with the owner, newest first: {limit, cursor}. The answer is {lane_id,
    // handle, can_receive, receive_reason, messages, next}. It marks nothing read.
    conversation: function (lane, params) { return get('/v1/sessions/' + enc(lane) + '/messages', params); },
    // deliverDigest is Deliver now (messaging.md, "Digest"): a coordinator's held messages go at once. {digest_id, held}.
    deliverDigest: function (lane) { return post('/v1/sessions/' + enc(lane) + '/digest'); },
    // The owner's broadcasts (console-api.md, "Broadcasts"). select is {role, role_slug, project, machine, states,
    // include_nested} or {lanes}. broadcastPreview answers {recipients, skipped, count, cap, over_cap, hands_off, rate};
    // sendBroadcast takes {id, select, recipients, body, kind, expires_in_ms, attachments}.
    broadcastPreview: function (select) { return post('/v1/broadcasts/preview', { select: select }); },
    sendBroadcast: function (body) { return post('/v1/broadcasts', body); },
    broadcasts: function (params) { return get('/v1/broadcasts', params); },     // {"broadcasts", "next"}
    broadcast: function (id) { return get('/v1/broadcasts/' + enc(id)); },       // {"broadcast"}
    // uploadAttachment uploads one file for a message the owner is about to send, and answers {"attachments": [...]}.
    uploadAttachment: function (file) {
      var form = new root.FormData();
      form.append('file', file, file.name || 'pasted');
      return upload('/v1/attachments', form);
    },
    attachmentURL: function (id) { return '/v1/attachments/' + enc(id); },
    // send sends as the owner. to is an address (lane:<id>, coordinator:<project>, project:<slug>, name:<n>), and may
    // be left out for a reply, which goes to the sender of the message it answers. attachments are the IDs of uploads.
    send: function (to, body, replyTo, kind, attachments) {
      var req = { body: body };
      if (to) req.to = to;
      if (replyTo) req.reply_to = replyTo;
      if (kind) req.kind = kind;
      if (attachments && attachments.length) req.attachments = attachments;
      return post('/v1/messages', req);
    },

    // --- usage (metrics.md) is read by LabUsage.mount, which makes its own calls ---
    // usageWindows is the limit cards ({as_of, windows}), for the weekly use on the Machines list's provider chips.
    usageWindows: function () { return get('/v1/usage/windows'); },

    // --- projects, approvals and switches (console-api.md, "Projects, approvals and switches") ---
    projects: function (params) { return get('/v1/projects', params); },                    // {"projects": [...]}; {with: 'summary'} asks for each project's summary
    project: function (id) { return get('/v1/projects/' + enc(id)); },                      // {"project": ...}, with its repositories
    createProject: function (p) { return post('/v1/projects', p); },                        // {"project": ...}; p.repositories inline
    updateProject: function (id, patch) { return request('PATCH', '/v1/projects/' + enc(id), patch); }, // home_repository moves the home
    // --- the Work view (work.md, "Owner routes") ---
    workStreamURL: function (id) { return '/v1/projects/' + enc(id) + '/work/stream'; },                   // server-sent snapshot events
    workRefresh: function (id) { return post('/v1/projects/' + enc(id) + '/work/refresh'); },             // {"refreshed"}
    workItem: function (id, item) { return get('/v1/projects/' + enc(id) + '/work/items/' + enc(item)); }, // {"item": ...} with its body
    workTest: function (id, tracker) { return post('/v1/projects/' + enc(id) + '/work/test', tracker); }, // {"ok", "counts", "samples", "states", "error"}
    workSummaries: function () { return get('/v1/work/summaries'); },                                   // {"summaries": [...]}
    refreshWorkSummaries: function () { return post('/v1/work/summaries/refresh'); },                    // {"projects"}
    // A project's repositories; repo is a repository's ID or slug, machine a machine's ID or name.
    repositories: function (id) { return get('/v1/projects/' + enc(id) + '/repositories'); },          // {"repositories": [...]}
    addRepository: function (id, r) { return post('/v1/projects/' + enc(id) + '/repositories', r); }, // {"repository": ...}
    updateRepository: function (id, repo, patch) { return request('PATCH', repositoryPath(id, repo), patch); },
    removeRepository: function (id, repo) { return request('DELETE', repositoryPath(id, repo)); },  // {"id"}
    setCheckout: function (id, repo, machine, path) {
      return request('PUT', repositoryPath(id, repo) + '/checkouts/' + enc(machine), { path: path });
    },
    removeCheckout: function (id, repo, machine) { return request('DELETE', repositoryPath(id, repo) + '/checkouts/' + enc(machine)); },
    // Clone here (console-api.md, "Projects, approvals and switches"): {"clone": ...}.
    cloneCheckout: function (id, repo, machine) { return post(repositoryPath(id, repo) + '/checkouts/' + enc(machine) + '/clone'); },
    checkoutClone: function (id, repo, machine) { return get(repositoryPath(id, repo) + '/checkouts/' + enc(machine) + '/clone'); },
    // The file browser (files.md, "Owner routes"); loc is {machine, root, worktree, path}.
    filesMachines: function (id) { return get('/v1/projects/' + enc(id) + '/files/machines'); },                 // {"machines": [...]}
    filesRoots: function (id, machine) { return get('/v1/projects/' + enc(id) + '/files/roots', { machine: machine }); }, // {"machine", "roots"}
    filesList: function (id, loc, prefix) {                                                                       // {"entries", "more"}
      return get('/v1/projects/' + enc(id) + '/files/list', { machine: loc.machine, root: loc.root, worktree: loc.worktree, path: loc.path, prefix: prefix });
    },
    fileURL: function (id, loc, kind, download) {                                                                 // kind: raw or artifact
      return '/v1/projects/' + enc(id) + '/files/' + (kind || 'raw') + U.query({ machine: loc.machine, root: loc.root, worktree: loc.worktree, path: loc.path, download: download ? '1' : '' });
    },
    resolveFile: function (params) { return get('/v1/files/resolve', params); },                                  // {"project", "machine", "root", "worktree", "path"}
    // A project's folders (folders.md, "Routes"); folder is a folder's ID or slug, machine a machine's ID or name.
    addFolder: function (id, f) { return post('/v1/projects/' + enc(id) + '/folders', f); },        // {"folder": ...}; f.paths by machine
    updateFolder: function (id, folder, patch) { return request('PATCH', folderPath(id, folder), patch); },
    removeFolder: function (id, folder) { return request('DELETE', folderPath(id, folder)); },     // {"id"}
    setFolderPath: function (id, folder, machine, path) { return request('PUT', folderPath(id, folder) + '/paths/' + enc(machine), { path: path }); },
    removeFolderPath: function (id, folder, machine) { return request('DELETE', folderPath(id, folder) + '/paths/' + enc(machine)); },
    checkFolder: function (id, folder) { return post(folderPath(id, folder) + '/check', {}); },    // {"checks": [...]}
    // A project's roles (roles.md, "Routes"); role is a role's ID or slug.
    addRole: function (id, r) { return post('/v1/projects/' + enc(id) + '/roles', r); },             // {"role": ...}
    updateRole: function (id, role, patch) { return request('PATCH', rolePath(id, role), patch); },
    removeRole: function (id, role) { return request('DELETE', rolePath(id, role)); },             // {"id"}
    startRole: function (id, role, body) { return post(rolePath(id, role) + '/start', body || {}); }, // {"lane_id", "handle", ...}
    adoptRole: function (id, role, lane, brief) { return request('PUT', rolePath(id, role) + '/session', { lane_id: lane, brief: brief || '' }); },
    releaseRole: function (id, role) { return request('DELETE', rolePath(id, role) + '/session'); },
    // A project's workstreams (work.md, "Owner routes"); stream is a stream's ID or slug.
    streams: function (id) { return get('/v1/projects/' + enc(id) + '/streams'); },             // {"streams": [...]}
    addStream: function (id, s) { return post('/v1/projects/' + enc(id) + '/streams', s); },       // {"stream": ...}
    updateStream: function (id, stream, patch) { return request('PATCH', streamPath(id, stream), patch); },
    removeStream: function (id, stream) { return request('DELETE', streamPath(id, stream)); },  // {"id"}
    skipTrackerProject: function (id, trackerProject) { return post('/v1/projects/' + enc(id) + '/stream-skip', { id: trackerProject }); }, // {"stream_skip"}
    // A standing stream's coordinator (coordinators.md, "Streams"): start, adopt, release, and its brief for an adoption.
    startStream: function (id, stream, body) { return post(streamPath(id, stream) + '/start', body || {}); }, // {"lane_id", "handle", ...}
    adoptStream: function (id, stream, lane, brief) { return request('PUT', streamPath(id, stream) + '/session', { lane_id: lane, brief: brief || '' }); },
    releaseStream: function (id, stream) { return request('DELETE', streamPath(id, stream) + '/session'); },
    streamBrief: function (id, stream, lane) { return get(streamPath(id, stream) + '/brief' + (lane ? '?lane=' + enc(lane) : '')); }, // {"brief"}
    pauseProject: function (id) { return post('/v1/projects/' + enc(id) + '/pause'); },
    resumeProject: function (id) { return post('/v1/projects/' + enc(id) + '/resume'); },
    stopProjectWorkers: function (id) { return post('/v1/projects/' + enc(id) + '/stop-workers'); },
    // The project's coordinator: start a new one from the project's settings (or restart an ended one the console
    // launched), make a live session of the project the coordinator, or let the coordinator go without stopping it.
    // override starts it over the machine's safeties that refused it before (terminal.md, "Owner override").
    restartCoordinator: function (id, prompt, directory, name, extra, override) {
      var body = Object.assign({}, extra || {});
      if (prompt !== undefined) body.prompt = prompt;
      if (directory) body.directory = directory;
      if (name) body.name = name;
      if (override) body.override = true;
      return post('/v1/projects/' + enc(id) + '/coordinator', body);
    },              // the new lane
    // adoptCoordinator sends the brief only when one is given (the owner's edited text); {"project", "message_ids"}.
    adoptCoordinator: function (id, lane, brief) { return request('PUT', '/v1/projects/' + enc(id) + '/coordinator', brief ? { lane_id: lane, brief: brief } : { lane_id: lane }); },
    briefTemplate: function (id) { return get('/v1/projects/' + enc(id) + '/brief', { template: 1 }); },
    projectBrief: function (id, lane) { return get('/v1/projects/' + enc(id) + '/brief', lane ? { lane: lane } : {}); },                  // {"project_id", "brief"}
    releaseCoordinator: function (id) { return request('DELETE', '/v1/projects/' + enc(id) + '/coordinator'); },  // {"project"}
    // approvals takes a state (pending, approved, denied, expired, canceled), or {state, project, closed_since, order, limit};
    // order is asc (the default, oldest first) or desc (newest first), and closed_since keeps the approvals settled since then.
    approvals: function (q) { return get('/v1/approvals', q && typeof q === 'object' ? q : { state: q }); },        // {"approvals": [...]}
    approval: function (id) { return get('/v1/approvals/' + enc(id)); },                   // {"approval": ...}
    budgetGuard: function () { return get('/v1/budget-guard'); },             // {"alerts": [...]}: the windows the budget guard flags
    decideApproval: function (id, approve, note) {
      return post('/v1/approvals/' + enc(id) + (approve ? '/approve' : '/deny'), { note: note || '' });
    },
    // --- owner requests (owner-requests.md, console-api.md "Owner requests") ---
    // requests takes {state, project, lane, kind, limit, cursor, closed_since}; state is open (the default), at_owner,
    // at_coordinator, answered, expired, canceled or all. The answer is {requests, at_owner, at_coordinator, next}, oldest first.
    requests: function (params) { return get('/v1/requests', params); },
    request: function (id) { return get('/v1/requests/' + enc(id)); },                      // {"request": ...}
    // answerRequest answers with one of the request's options, and a comment when one is written. The answer is {"request"}.
    answerRequest: function (id, option, comment) {
      var body = { option: option };
      if (comment) body.comment = comment;
      return post('/v1/requests/' + enc(id) + '/answer', body);
    },
    // --- schedules (schedules.md, "Owner routes"); a schedule is an ID or a name ---
    schedules: function () { return get('/v1/schedules'); },                                // {"schedules": [...], "time_zone"}
    createSchedule: function (body) { return post('/v1/schedules', body); },                 // {name, cron | at, action, paused}: {"schedule"}
    // previewSchedule reads nothing: {cron} or {at} answers {time_zone, timing_text, next: [the next 5 slots]}.
    previewSchedule: function (timing, opts) { return request('POST', '/v1/schedules/preview', timing, opts); },
    schedule: function (id) { return get('/v1/schedules/' + enc(id)); },                     // {"schedule", "runs": [the newest 20]}
    // updateSchedule sends only what changed: name, cron or at, and action fields with the action's kind.
    updateSchedule: function (id, patch) { return request('PATCH', '/v1/schedules/' + enc(id), patch); },
    deleteSchedule: function (id) { return request('DELETE', '/v1/schedules/' + enc(id)); }, // {"id"}
    // scheduleRuns pages a schedule's runs, newest first: {limit, cursor}. The answer is {runs, next}; next is empty after the last.
    scheduleRuns: function (id, params) { return get('/v1/schedules/' + enc(id) + '/runs', params); },
    pauseSchedule: function (id) { return post('/v1/schedules/' + enc(id) + '/pause'); },    // {"schedule"}
    resumeSchedule: function (id) { return post('/v1/schedules/' + enc(id) + '/resume'); },  // {"schedule"}
    runSchedule: function (id) { return post('/v1/schedules/' + enc(id) + '/run'); },        // {"run"}
    handsOff: function () { return get('/v1/hands-off'); },                                 // {"on": bool, "projects"}
    setHandsOff: function (on) { return post('/v1/hands-off', { on: !!on }); },

    // --- the stats panels (console-api.md, "Stats") ---
    machineStats: function (id, range) { return get('/v1/stats/machines/' + enc(id), { range: range }); },
    machineResources: function (id) { return get('/v1/stats/machines/' + enc(id) + '/resources'); },
    projectStats: function (id, range) { return get('/v1/stats/projects/' + enc(id), { range: range }); },
  };

  root.LabAPI = API;
})(window);
