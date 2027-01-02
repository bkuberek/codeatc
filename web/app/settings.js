// The Settings page (console-api.md, "Web UI"): the runtime settings of the console, each machine's part in taking
// workers, and the bootstrap settings, which the page shows and never changes. The calls are GET and PATCH
// /v1/settings, the allow-workers route and PUT /v1/machines/{id}/worker-cap.
(function (root) {
  'use strict';
  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, Live = root.LabLive;
  var h = U.h;

  var GiB = 1024 * 1024 * 1024;
  // atcd reports low memory below its own 4 GiB, whatever the console's floor (architecture.md, decision A8).
  var ATCD_FLOOR = 4 * GiB;

  // zoneNames is the browser's list of IANA zones, for the time zone field's suggestions.
  function zoneNames() {
    try { return (root.Intl && root.Intl.supportedValuesOf) ? root.Intl.supportedValuesOf('timeZone') : []; } catch (e) { return []; }
  }

  function gib(bytes) { return Math.round((bytes / GiB) * 10) / 10; }

  // newProjectsHold keeps the Defaults for new projects panel across a refresh while it holds unsaved changes: pick
  // answers the panel node it already drew then, and builds a fresh one otherwise. The rest of the page is redrawn.
  function newProjectsHold() {
    var hold = { unsaved: false, node: null };
    hold.pick = function (build) {
      if (hold.unsaved && hold.node) return hold.node;
      hold.node = build();
      return hold.node;
    };
    hold.discard = function () { hold.unsaved = false; hold.node = null; };
    return hold;
  }

  function settingsView(host) {
    var body = h('div', null, UI.loading());
    host.appendChild(h('div', { class: 'page-head' }, h('h1', { text: 'Settings' })));
    host.appendChild(body);
    var editing = false;
    // drafts say, for each form on the page, whether it holds an edit that is not saved: a refresh leaves such a page
    // alone, so a value typed and refused (and the refusal's message) is not wiped by the next poll.
    var drafts = [];
    // hold keeps the Defaults for new projects panel's unsaved changes across a refresh; the rest of the page redraws.
    var hold = newProjectsHold(), myHash = root.location.hash;
    // renders counts the page's draws (data-settings-render on the body), and kept the refreshes whose answer came back
    // during an edit and was not drawn (data-settings-kept), so a test can wait for either.
    var renders = 0, kept = 0;

    // held says whether the owner is in the middle of an edit that a redraw would replace.
    function held() {
      return editing || drafts.some(function (unsaved) { return unsaved(); }) || !!body.querySelector(".notification-editor") || !!(root.document.activeElement && root.document.activeElement.closest(".notifications"));
    }

    function load() {
      if (held()) return Promise.resolve();
      var P = root.LabProjects;
      return Promise.all([API.settings(), API.machines()]).then(function (r) {
        // An edit begun while the reads were in flight (a key typed just after a save) holds the page too: drawing now
        // would replace the field under the owner's hands and drop the draft and its message. The next refresh draws.
        if (held()) { body.setAttribute('data-settings-kept', String(++kept)); return; }
        var restore = UI.captureState(body);
        U.clear(body);
        drafts = [];
        var live = (r[1].machines || []).filter(function (m) { return !m.revoked_at; });
        body.appendChild(consolePanel(r[0], live));
        if (P) body.appendChild(hold.pick(function () { return newProjectsPanel(r[0], r[0].economy_presets); }));
        body.appendChild(machinesPanel(r[0], live));
        body.appendChild(thisConsolePanel(r[0]));
        if (root.LabNotifications) root.LabNotifications.render(body);
        restore();
        body.setAttribute('data-settings-render', String(++renders));
      }, function (e) { U.clear(body); body.appendChild(UI.errorBox(e)); });
    }

    // --- the runtime settings ---

    function consolePanel(state, machines) {
      var s = state.settings || {}, set = state.set || [], defaults = state.defaults || {};
      var isSet = function (key) { return set.indexOf(key) >= 0; };
      var errors = {};

      function mark(key) {
        if (!isSet(key)) return h('span', { class: 'badge badge-muted', text: 'default' });
        if (key === 'time_zone') return null;
        return h('a', { href: '#', class: 'reset', text: 'Reset', onclick: function (e) {
          e.preventDefault();
          var patch = {};
          patch[key] = null;
          save(patch);
        } });
      }

      function row(key, label, control, extra) {
        errors[key] = h('p', { class: 'form-error', role: 'alert' });
        return h('div', { class: 'field setting' },
          h('label', { text: label }, ' ', mark(key)), control, extra || null, errors[key]);
      }

      var zoneList = h('datalist', { id: 'zone-names' }, zoneNames().map(function (z) { return h('option', { value: z }); }));
      var zone = h('input', { type: 'text', list: 'zone-names', autocomplete: 'off', spellcheck: 'false', 'data-focus-key': 'zone' });
      zone.value = s.time_zone || '';
      var worktreeRoot = h('input', { type: 'text', 'aria-label': 'Default worktree root', 'data-focus-key': 'worktree-root' });
      worktreeRoot.value = s.default_worktree_root || defaults.default_worktree_root || '';
      var cap = h('input', { type: 'number', min: '0', max: '100', step: '1', 'data-focus-key': 'cap' });
      cap.value = s.default_worker_cap;
      var projectCapMax = h('input', { type: 'number', min: '1', max: '1000', step: '1', name: 'project_worker_cap_max', 'aria-label': 'Most workers a project may allow', 'data-focus-key': 'project-cap-max' });
      projectCapMax.value = s.project_worker_cap_max;
      var floor = h('input', { type: 'number', min: '0', step: '0.1', 'data-focus-key': 'floor' });
      floor.value = gib(s.memory_floor_bytes);
      var floorNote = h('p', { class: 'note', text: 'A floor below 4 GiB does not lower atcd\'s own threshold: atcd still reports low memory below 4 GiB.' });
      function showFloorNote() { floorNote.hidden = !(Number(floor.value) * GiB < ATCD_FLOOR); }
      floor.addEventListener('input', showFloorNote);
      showFloorNote();
      var runs = h('input', { type: 'checkbox', checked: !!s.new_machines_run_workers, 'data-focus-key': 'runs' });
      var autoWork = h('input', { type: 'checkbox', checked: s.work_summaries_auto_refresh !== false, 'aria-label': 'Refresh work summaries automatically', 'data-focus-key': 'auto-work-summaries' });
      var unreadBadge = h('input', { type: 'checkbox', checked: s.unread_badge !== false, 'aria-label': 'Show the unread count on the tab and app icon', 'data-focus-key': 'unread-badge' });
      var noticesInInbox = h('input', { type: 'checkbox', checked: s.notices_in_inbox !== false, 'aria-label': 'Show the console\'s notices in the Inbox', 'data-focus-key': 'notices-in-inbox' });
      var answerAlerts = h('input', { type: 'checkbox', checked: s.notification_actions !== false, 'aria-label': 'Answer from notifications', 'data-focus-key': 'notification-actions' });
      var projectSpend = h('input', { type: 'checkbox', checked: s.show_project_spend !== false, 'aria-label': 'Show spend on project cards', 'data-focus-key': 'project-spend' });
      var autoPlacement = h('input', { type: 'checkbox', checked: s.auto_placement !== false, 'aria-label': 'Place launches without a machine automatically', 'data-focus-key': 'auto-placement' });
      var answerDialogs = h('input', { type: 'checkbox', checked: s.answer_first_run_dialogs !== false, 'aria-label': 'atcd answers Claude\'s first-run dialogs to match the console\'s permission mode', 'data-focus-key': 'answer-dialogs' });
      var approvalsInInbox = h('input', { type: 'checkbox', checked: s.approvals_in_inbox === true, 'aria-label': 'Also show approvals in the Inbox', 'data-focus-key': 'approvals-in-inbox' });
      var grace = h('input', { type: 'number', min: '0', max: '1440', step: '1', 'aria-label': 'Minutes before the owner hears of a worker\'s dialog', 'data-focus-key': 'dialog-grace' });
      grace.value = s.dialog_owner_grace_minutes != null ? s.dialog_owner_grace_minutes : defaults.dialog_owner_grace_minutes;
      var commandWait = h('input', { type: 'number', min: '0', max: '1440', step: '1', 'aria-label': 'Queued command notice (minutes)', 'data-focus-key': 'command-wait' });
      commandWait.value = s.command_wait_notice_minutes == null ? (defaults.command_wait_notice_minutes == null ? 10 : defaults.command_wait_notice_minutes) : s.command_wait_notice_minutes;
      var current = isSet('default_coordinator_machine') && s.default_coordinator_machine ? s.default_coordinator_machine.id : '';
      var coordinator = h('select', { 'data-focus-key': 'coordinator' },
        [h('option', { value: '', text: 'None', selected: current === '' })].concat(machines.map(function (m) {
          return h('option', { value: m.id, text: m.name, selected: m.id === current });
        })));
      var coordinatorNote = !current && s.default_coordinator_machine
        ? h('p', { class: 'note', text: 'With none set, a coordinator starts on ' + s.default_coordinator_machine.name + ', the only machine.' })
        : null;

      [zone, cap, floor, runs, autoWork, autoPlacement, commandWait, coordinator, worktreeRoot, unreadBadge, noticesInInbox, answerAlerts, answerDialogs, grace].forEach(function (c) {
        c.addEventListener('focus', function () { editing = true; });
        c.addEventListener('blur', function () { editing = false; });
      });

      function changes() {
        var patch = {};
        // A cleared field resets the default root.
        var rootValue = worktreeRoot.value.trim();
        if (!rootValue) { if (isSet('default_worktree_root')) patch.default_worktree_root = null; }
        else if (rootValue !== s.default_worktree_root) patch.default_worktree_root = rootValue;
        if (zone.value.trim() && zone.value.trim() !== s.time_zone) patch.time_zone = zone.value.trim();
        if (cap.value !== '' && Number(cap.value) !== s.default_worker_cap) patch.default_worker_cap = Number(cap.value);
        // Sent as typed, so the console's refusal of 0, 1001 or a fraction shows beside the field.
        if (projectCapMax.value !== '' && Number(projectCapMax.value) !== s.project_worker_cap_max) patch.project_worker_cap_max = Number(projectCapMax.value);
        if (floor.value !== '') {
          var bytes = Math.round(Number(floor.value) * 10) * GiB / 10;
          if (Math.abs(bytes - s.memory_floor_bytes) >= GiB / 20) patch.memory_floor_bytes = Math.round(bytes);
        }
        if (runs.checked !== !!s.new_machines_run_workers) patch.new_machines_run_workers = runs.checked;
        if (coordinator.value !== current) patch.default_coordinator_machine = coordinator.value || null;
        if (autoWork.checked !== (s.work_summaries_auto_refresh !== false)) patch.work_summaries_auto_refresh = autoWork.checked;
        if (unreadBadge.checked !== (s.unread_badge !== false)) patch.unread_badge = unreadBadge.checked;
        if (noticesInInbox.checked !== (s.notices_in_inbox !== false)) patch.notices_in_inbox = noticesInInbox.checked;
        if (answerAlerts.checked !== (s.notification_actions !== false)) patch.notification_actions = answerAlerts.checked;
        if (projectSpend.checked !== (s.show_project_spend !== false)) patch.show_project_spend = projectSpend.checked;
        if (autoPlacement.checked !== (s.auto_placement !== false)) patch.auto_placement = autoPlacement.checked;
        if (answerDialogs.checked !== (s.answer_first_run_dialogs !== false)) patch.answer_first_run_dialogs = answerDialogs.checked;
        if (approvalsInInbox.checked !== (s.approvals_in_inbox === true)) patch.approvals_in_inbox = approvalsInInbox.checked;
        if (grace.value !== '' && Number(grace.value) !== s.dialog_owner_grace_minutes) patch.dialog_owner_grace_minutes = Number(grace.value);
        if (commandWait.value !== '' && Number(commandWait.value) !== s.command_wait_notice_minutes) patch.command_wait_notice_minutes = Number(commandWait.value);
        return patch;
      }

      // A notice bound the field cannot read as a number (badInput: e, -), or an empty one, is refused beside the field
      // rather than left out of the save without a word.
      function commandWaitUnread() {
        return (commandWait.validity && commandWait.validity.badInput) || commandWait.value.trim() === '';
      }

      function save(patch) {
        Object.keys(errors).forEach(function (k) { errors[k].textContent = ''; });
        if (commandWaitUnread()) {
          errors.command_wait_notice_minutes.textContent = 'The notice is a whole number of minutes from 0 to 1440; 0 never tells.';
          return;
        }
        if (!Object.keys(patch).length) { UI.toast('Nothing changed.'); return; }
        API.updateSettings(patch).then(function (r) {
          // The answer is the settings now: the panel compares the next change with it until load draws it anew.
          if (r && r.settings) {
            Object.keys(r.settings).forEach(function (k) { s[k] = r.settings[k]; });
            set = r.set || [];
            current = isSet('default_coordinator_machine') && s.default_coordinator_machine ? s.default_coordinator_machine.id : '';
          }
          root.dispatchEvent(new root.CustomEvent('atc:settings-saved', { detail: r }));
          editing = false;
          UI.toast('Settings saved.');
          load();
        }, function (err) {
          // A refusal names its setting so the error can appear beside that field.
          var key = Object.keys(patch).filter(function (k) { return (err.message || '').indexOf(k) >= 0; })[0];
          if (key && errors[key]) errors[key].textContent = UI.messageOf(err);
          else UI.toast(UI.messageOf(err), 'error');
        });
      }

      drafts.push(function () { return Object.keys(changes()).length > 0 || commandWaitUnread(); });
      return UI.panel('Console', h('div', { class: 'settings-form' },
        zoneList,
        row('time_zone', 'Time zone', zone, h('p', { class: 'note', text: 'Usage display days, the nightly backup and schedules follow this zone. You can change it freely: usage is stored in UTC slots. Older legacy days keep their original zone.' })),
        row('default_worktree_root', 'Default worktree root', worktreeRoot, h('p', { class: 'note', text: 'New worktrees go here unless the machine has its own root. Use ~/ or an absolute path.' })),
        row('default_worker_cap', 'Default worker cap', cap, h('p', { class: 'note', text: 'Workers of all projects a machine runs at a time, unless it has a cap of its own. The default is ' + defaults.default_worker_cap + '.' })),
        row('project_worker_cap_max', 'Most workers a project may allow', projectCapMax, h('p', { class: 'note', text: 'The highest Concurrent workers, and stream worker cap, a project may set: 1 to 1000. Lowering it changes no project: a cap above it stays until you edit it. It is not a machine\'s cap. The default is ' + defaults.project_worker_cap_max + '.' })),
        row('memory_floor_bytes', 'Memory floor (GiB)', floor, floorNote),
        row('new_machines_run_workers', 'New machines run workers', runs),
        row('auto_placement', 'Place launches without a machine automatically', autoPlacement, h('p', { class: 'note', text: 'A worker launch that names no machine, or auto, goes to the allowed machine with the fewest workers against its cap, then the most free memory. Off: such a launch is refused. A launch that names a machine always goes there.' })),
        row('command_wait_notice_minutes', 'Queued command notice (minutes)', commandWait, h('p', { class: 'note', text: 'A command a coordinator queued for when its worker is idle (atc command --when-idle) that is still not typed after this long: the coordinator is told once why it waits. 0 never tells. The default is ' + (defaults.command_wait_notice_minutes == null ? 10 : defaults.command_wait_notice_minutes) + '.' })),
        row('default_coordinator_machine', 'Default coordinator machine', coordinator, coordinatorNote),
        row('answer_first_run_dialogs', 'atcd answers Claude\'s first-run dialogs to match the console\'s permission mode', answerDialogs, h('p', { class: 'note', text: 'Claude Code\'s offer to make auto mode the default is answered "No, keep …", so the session keeps its mode, and its Bypass Permissions warning is accepted only for a session the console runs in bypass permissions. Claude\'s own default is never changed. The trust dialog follows each project\'s own setting.' })),
        row('dialog_owner_grace_minutes', 'Minutes before the owner hears of a worker\'s dialog', grace, h('p', { class: 'note', text: 'A worker that waits on a dialog before its first prompt is told to the coordinator that launched it at once, and to you only if it still waits after this many minutes; 0 tells you at once. Sessions of one machine and project within a minute come as one notice. The default is ' + defaults.dialog_owner_grace_minutes + '.' })),
        row('work_summaries_auto_refresh', 'Refresh work summaries automatically', autoWork, h('p', { class: 'note', text: 'Read tracker summaries every ten minutes while a browser is connected.' })),
        row('approvals_in_inbox', 'Also show approvals in the Inbox', approvalsInInbox, h('p', { class: 'note', text: 'Launch and relaunch approvals, and requests that wait for you, show on the Approvals page, which counts them. On: each also puts a message in the Inbox. Turning it off moves the Inbox messages that wait on an approval or a request off the Inbox.' })),
        row('unread_badge', 'Show the unread count on the tab and app icon', unreadBadge, h('p', { class: 'note', text: 'The inbox\'s unread messages, in the tab\'s title, on its icon and on the installed app\'s icon where the browser can badge it. Android shows a dot while an alert is unread.' })),
        row('notices_in_inbox', 'Show the console\'s notices in the Inbox', noticesInInbox, h('p', { class: 'note', text: 'Sessions that ended, launches that failed and loops that stopped, folded into one row at the end of the Inbox. Off: the Inbox hides them, and the unread count leaves them out.' })),
        row('notification_actions', 'Answer from notifications', answerAlerts, h('p', { class: 'note', text: 'Web Push alerts of one launch approval, or of one approval request whose two options are approve and deny, show Approve and Deny buttons that answer it with your session. Any other alert has no buttons: tap it to open it. The buttons can run from a locked phone: to keep them off the lock screen, hide sensitive notification content in the phone\'s settings, or turn this off.' })),
        row('show_project_spend', 'Show spend on project cards', projectSpend, h('p', { class: 'note', text: 'Each card of the Projects list shows the project\'s API-equivalent spend of the last 7 days: an estimate, not a bill. Turn it off if your subscriptions are flat-rate.' })),
        h('div', { class: 'btn-row' }, h('button', { class: 'btn primary', type: 'button', text: 'Save', onclick: function () { save(changes()); } }))));
    }

    // --- the defaults for new projects ---

    // newProjectsPanel is Defaults for new projects (console-api.md, "Web UI"): the project settings' Models and tiers
    // panel, with its presets, and the idle stop, for new_project_economy and
    // new_project_stop_idle_workers_after_minutes. Its Save sends only what changed: the economy keys as a merge patch.
    function newProjectsPanel(state, presets) {
      var s = state.settings || {}, d = state.defaults || {};
      var p = { economy: s.new_project_economy || {}, economy_defaults: d.new_project_economy || {} };
      var idleNow = s.new_project_stop_idle_workers_after_minutes;
      var idle = h('input', { type: 'number', id: 'new-project-idle', name: 'stop_idle_workers_after_minutes', min: '0', max: '10080', value: String(idleNow) });
      var fields = root.LabProjects.economyFields(p, presets, function () { return idle; });
      var error = h('p', { class: 'form-error', role: 'alert' });
      var count = h('span', { class: 'help', role: 'status', 'data-unsaved-count': '' });
      var saveButton = h('button', { class: 'btn primary', type: 'button', text: 'Save', 'data-save-defaults': '' });
      var discardButton = h('button', { class: 'btn', type: 'button', text: 'Discard', 'data-discard-defaults': '', onclick: function () { hold.discard(); load(); } });
      function changes() {
        var patch = {}, body = {};
        fields.forEach(function (f) { f.update(patch); });
        if (patch.economy) body.new_project_economy = patch.economy;
        var v = idle.value.trim();
        if (v === '' ? idleNow !== d.new_project_stop_idle_workers_after_minutes : Number(v) !== Number(idleNow)) body.new_project_stop_idle_workers_after_minutes = v === '' ? null : Number(v);
        return body;
      }
      function changed() {
        fields.forEach(function (f) { if (f.refresh) f.refresh(); });
        var n = Object.keys(changes().new_project_economy || {}).length + (changes().new_project_stop_idle_workers_after_minutes !== undefined ? 1 : 0);
        hold.unsaved = n > 0;
        count.textContent = n ? n + ' unsaved change' + (n === 1 ? '' : 's') : '';
        saveButton.disabled = !hold.unsaved;
        discardButton.disabled = !hold.unsaved;
      }
      saveButton.addEventListener('click', function () {
        error.textContent = '';
        saveButton.disabled = true;
        API.updateSettings(changes()).then(function () {
          hold.discard();
          UI.toast('Defaults for new projects saved.');
          load();
        }, function (err) { error.textContent = UI.messageOf(err); changed(); });
      });
      var form = h('form', { class: 'settings-form new-project-defaults', 'data-new-project-defaults': '', onsubmit: function (e) { e.preventDefault(); } },
        h('p', { class: 'note', text: 'A new project starts with these settings, and you change them in its own Settings. Changing them here changes no existing project.' }),
        fields.map(function (f) { return h('div', { class: 'field settings-full' }, f.node); }),
        h('div', { class: 'field' }, h('label', { for: 'new-project-idle', text: 'Stop idle workers after' }), idle,
          h('span', { class: 'economy-default', text: 'Default: ' + d.new_project_stop_idle_workers_after_minutes }),
          h('span', { class: 'help', text: 'Minutes idle before warning the coordinator, then stopping the worker after a five-minute grace period. 0: off.' })),
        error, h('div', { class: 'btn-row' }, count, discardButton, saveButton));
      form.addEventListener('input', changed);
      form.addEventListener('change', changed);
      changed();
      return UI.panel('Defaults for new projects', form);
    }

    // --- the machines ---

    function machinesPanel(state, machines) {
      var defaultCap = (state.settings || {}).default_worker_cap;
      return UI.panel('Machines', UI.table([
        { label: 'Machine', cls: 'main', cell: function (m) { return UI.link('#/machines/' + m.id, m.name); } },
        { label: 'Runs workers', cell: function (m) {
          var box = h('input', { type: 'checkbox', checked: !!m.allow_workers, 'aria-label': 'Runs workers', 'data-focus-key': 'runs-' + m.id });
          box.addEventListener('change', function () {
            UI.run(API.allowWorkers(m.id, box.checked), box.checked ? m.name + ' runs workers.' : m.name + ' runs no new workers.').then(load);
          });
          return box;
        } },
        { label: 'Worker cap', cell: function (m) {
          var input = h('input', { type: 'number', min: '0', max: '100', step: '1', class: 'narrow', placeholder: String(defaultCap),
            'aria-label': 'Worker cap of ' + m.name, 'data-focus-key': 'cap-' + m.id });
          input.value = m.worker_cap === null || m.worker_cap === undefined ? '' : m.worker_cap;
          var saved = input.value;
          drafts.push(function () { return input.value !== saved; });
          input.addEventListener('focus', function () { editing = true; });
          input.addEventListener('blur', function () { editing = false; });
          var saveButton = h('button', { class: 'btn small', type: 'button', text: 'Save', onclick: function () {
            // A number field holding text it cannot parse reads as empty, which would clear the cap: refuse it instead.
            if (input.validity && input.validity.badInput) { UI.toast('The cap is a whole number from 0 to 100, or empty for the default.', 'error'); return; }
            var value = input.value === '' ? null : Number(input.value);
            UI.run(API.setWorkerCap(m.id, value), value === null ? m.name + ' takes the default cap.' : m.name + ' takes ' + value + ' workers.').then(function (done) { editing = false; if (done !== null) saved = input.value; load(); });
          } });
          return h('span', { class: 'btn-row' }, input, h('span', { class: 'note', text: 'effective ' + m.effective_worker_cap }), saveButton);
        } },
      ], machines, { empty: 'No machine yet.' }));
    }

    // --- the bootstrap settings ---

    function thisConsolePanel(state) {
      var c = state.console || {};
      return UI.panel('This console', h('div', null,
        UI.facts([['Mode', c.mode], ['Access', c.access],
          ['Base URL', c.base_url_set || !c.base_url ? c.base_url : c.base_url + ' (from this request; ATC_TOWER_BASE_URL is unset)'],
          ['Version', c.version ? UI.versionLink(c.version) : ''], ['Build', U.buildLine(c.commit, c.built)]]),
        h('p', { class: 'note', text: 'These are set in the console\'s environment, and change only when it restarts.' })));
    }

    // Leaving the page with unsaved defaults asks first, as the project's Settings page does.
    function beforeUnload(e) { if (hold.unsaved) { e.preventDefault(); e.returnValue = ''; } }
    host.atcBeforeLeave = function () {
      if (!hold.unsaved || root.confirm('Discard unsaved defaults for new projects?')) return true;
      root.history.replaceState(root.history.state, '', myHash);
      return false;
    };
    root.addEventListener('beforeunload', beforeUnload);
    load();
    var stop = Live.watch({ types: ['console.settings_changed', 'machine.'], every: 30000 }, load);
    return function () { stop(); root.removeEventListener('beforeunload', beforeUnload); delete host.atcBeforeLeave; };
  }

  root.LabSettings = { settingsView: settingsView, newProjectsHold: newProjectsHold };
})(typeof window !== 'undefined' ? window : globalThis);
