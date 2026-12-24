// A project's folders (folders.md, "UI"): the Folders panel of the project Settings page, under Repositories, with a card per
// folder (its purpose, access, attach, manager, description and its paths per machine with each machine's state),
// Add, Edit, Check and Remove; and the Folder and Folders fields of the launch form. The first half is the logic that
// node tests; the second draws the panel. A folder's text goes into the page as text, never as markup.
(function (root) {
  'use strict';

  var PURPOSES = ['notes', 'knowledge', 'data', 'context', 'tasks'];
  var SLUG = /^[a-z0-9][a-z0-9-]{0,62}$/;
  var CONTROL = /[\u0000-\u001f\u007f-\u009f]/;
  var MAX_DESCRIPTION = 2000;
  var ACCESS_LINE = 'Codex cannot write a read folder; Claude Code is told not to.';
  var STATUS_TEXT = { ok: 'ok', missing: 'missing', not_dir: 'not a directory', refused: 'refused', unreachable: 'unreachable', unsupported: 'atcd too old' };
  var STATUS_KIND = { ok: 'ok', missing: 'bad', not_dir: 'bad', refused: 'bad', unreachable: 'warn', unsupported: 'warn' };

  // pathProblem says what is wrong with a folder path, as the console's shape check does, or '' when nothing is. The
  // console checks the places a path may not be.
  function pathProblem(path) {
    if (path.charAt(0) !== '/') return path + ' is not an absolute path';
    if (path.length > 1024) return path + ' is longer than 1024 bytes';
    if (CONTROL.test(path)) return path + ' holds a control character';
    if (path !== '/' && (/\/$/.test(path) || /\/\//.test(path) || path.split('/').some(function (p) { return p === '.' || p === '..'; }))) {
      return path + ' is not a clean path: no . or .., no double or trailing slash';
    }
    return '';
  }

  // folderBody turns the dialog's values into a request: every field when adding (f null), and only the changed ones
  // when editing. It throws an Error that names what is wrong, before anything is sent.
  function folderBody(v, f) {
    var body = {};
    var name = String(v.name || '').trim();
    var purpose = String(v.purpose || '').trim();
    var description = String(v.description || '').trim();
    if (!name) throw new Error('A folder needs a name.');
    if (description.length > MAX_DESCRIPTION) throw new Error('The description is at most ' + MAX_DESCRIPTION + ' characters.');
    if (!f) {
      var slug = String(v.slug || '').trim();
      if (!SLUG.test(slug)) throw new Error('The slug is lowercase letters, digits and hyphens, up to 63 characters.');
      body.slug = slug;
    }
    var access = v.access || 'read';
    // Only a writer pushes, so a read folder never keeps git_push.
    var next = { name: name, purpose: purpose, description: description, access: access, attach: v.attach || 'on_request', git_push: access === 'write' && !!v.git_push };
    Object.keys(next).forEach(function (k) {
      if (!f || f[k] !== next[k]) body[k] = next[k];
    });
    // The manager role (roles.md, "Folders and their manager") is set on an edit, by the role's slug; empty clears it.
    if (f && v.manager_role !== undefined && (v.manager_role || '') !== (f.manager_role || '')) body.manager_role = v.manager_role || '';
    return body;
  }

  // pathChanges compares the dialog's paths (by machine ID) with the folder's, and answers what to set and what to
  // remove; it throws on a path of the wrong shape.
  function pathChanges(values, f) {
    var current = {};
    ((f && f.paths) || []).forEach(function (p) { current[p.machine_id] = p.path; });
    var out = { set: {}, remove: [] };
    Object.keys(values || {}).forEach(function (id) {
      var path = String(values[id] || '').trim();
      if (path) {
        var problem = pathProblem(path);
        if (problem) throw new Error(problem + '.');
        if (current[id] !== path) out.set[id] = path;
      } else if (current[id]) {
        out.remove.push(id);
      }
    });
    return out;
  }

  // pathRows are a folder's paths with each machine's name and state: online while it is reachable.
  function pathRows(f, machines) {
    var byID = {};
    (machines || []).forEach(function (m) { byID[m.id] = m; });
    return (f.paths || []).map(function (p) {
      var m = byID[p.machine_id];
      var state = !m ? 'unknown' : m.status === 'reachable' ? 'online' : m.status === 'revoked' ? 'revoked' : 'offline';
      return { machineID: p.machine_id, machine: p.machine || (m && m.name) || p.machine_id, path: p.path, state: state };
    }).sort(function (a, b) { return a.machine < b.machine ? -1 : a.machine > b.machine ? 1 : 0; });
  }

  // accessText says who may write the folder.
  function accessText(f) {
    if (f.access !== 'write') return 'read only';
    return f.git_push ? 'writable, pushes after a commit' : 'writable';
  }

  // checkLine is one machine's answer to Check, as a sentence.
  function checkLine(c) {
    var where = c.machine + ': ';
    if (c.status === 'ok') {
      var parts = [c.real_path && c.real_path !== c.path ? 'at ' + c.real_path : 'found'];
      if (c.git) parts.push('a Git checkout' + (c.git.branch ? ' on ' + c.git.branch : ' with a detached HEAD') + (c.git.remote ? ', remote ' + c.git.remote : ''));
      else parts.push('not a Git checkout');
      return where + parts.join('; ') + '.';
    }
    return where + (STATUS_TEXT[c.status] || c.status) + (c.message ? ': ' + c.message : '') + '.';
  }

  // launchFolders are the folders of a project the launch form offers: those with a path on the machine when one is
  // chosen, each with whether it is attached to every launch.
  function launchFolders(project, machineName) {
    return ((project && project.folders) || []).filter(function (f) {
      return !machineName || (f.paths || []).some(function (p) { return p.machine === machineName; });
    }).map(function (f) { return { slug: f.slug, name: f.name, always: f.attach === 'always', access: f.access }; });
  }

  // folderLaunch puts the form's folder choices into a launch request: a folder makes a directory launch in it, so the
  // request names no mode, directory or branch; folders lists the ones checked that are not attached anyway.
  function folderLaunch(req, folder, folders) {
    if (folder) {
      req.folder = folder;
      delete req.mode; delete req.directory; delete req.branch;
    }
    var list = (folders || []).filter(function (s) { return s && s !== folder; });
    if (list.length) req.folders = list;
    return req;
  }

  var X = {
    PURPOSES: PURPOSES, ACCESS_LINE: ACCESS_LINE, pathProblem: pathProblem, folderBody: folderBody, pathChanges: pathChanges,
    pathRows: pathRows, accessText: accessText, checkLine: checkLine, launchFolders: launchFolders, folderLaunch: folderLaunch,
    STATUS_KIND: STATUS_KIND,
  };

  if (typeof module !== 'undefined' && module.exports) { module.exports = X; return; }

  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI;
  var h = U.h;

  // folderDialog adds a folder (f null) or edits one, with a path per live machine; a blank path is none.
  function folderDialog(p, f, machines) {
    var listID = 'folder-purposes';
    var datalist = h('datalist', { id: listID }, PURPOSES.map(function (x) { return h('option', { value: x }); }));
    var fields = (f ? [] : [{ name: 'slug', label: 'Slug', required: true, placeholder: 'notes', help: 'Lowercase letters, digits and hyphens. Launches and the brief name the folder by it; it never changes.' }]).concat([
      { name: 'name', label: 'Name', required: true, value: f ? f.name : '', placeholder: 'Personal notes' },
      { name: 'purpose', label: 'Purpose', value: f ? f.purpose : '', list: listID, placeholder: 'notes, knowledge, data, context or tasks', help: 'A short label the brief prints.' },
      { name: 'description', label: 'Description', type: 'textarea', rows: 3, value: f ? f.description : '', help: 'What is in it and how to use it, for the brief. At most 2,000 characters.' },
      { name: 'access', label: 'Access', type: 'select', value: f ? f.access : 'read', options: [['read', 'Read: sessions read it, nobody writes it'], ['write', 'Write: a session of the project may change it, one change at a time']], help: ACCESS_LINE },
      { name: 'git_push', label: 'Push after a commit (a writable Git folder)', type: 'checkbox', value: f ? f.git_push : false },
      { name: 'attach', label: 'Attach', type: 'select', value: f ? f.attach : 'on_request', options: [['on_request', 'When a launch names it'], ['always', 'To every launch on a machine where it has a path']] },
    ]);
    if (f && (p.roles || []).length) {
      fields.push({ name: 'manager_role', label: 'Manager', type: 'select', value: f.manager_role || '',
        options: [['', 'None: any session of the project writes a writable folder']].concat(p.roles.map(function (r) { return [r.slug, r.name + ' (' + r.address + ')']; })),
        help: 'The role whose sessions alone write it; the others send it their changes.' });
    }
    var current = {};
    ((f && f.paths) || []).forEach(function (x) { current[x.machine_id] = x.path; });
    machines.forEach(function (m) {
      fields.push({ name: 'path:' + m.id, label: 'Path on ' + m.name, value: current[m.id] || '', mono: true, placeholder: '/home/user/notes',
        help: 'An absolute path the folder already has there. Blank: the folder is not on ' + m.name + '.' });
    });
    return UI.form({
      title: f ? 'Edit ' + f.slug : 'Add a folder to ' + p.name,
      submit: f ? 'Save' : 'Add',
      intro: h('div', null, datalist, h('p', { class: 'note', text: 'A folder is a directory you already have: the console never clones or pulls it. A Git folder’s writer commits on its current branch.' })),
      fields: fields,
      onSubmit: function (v) {
        var body = folderBody(v, f);
        var paths = {};
        machines.forEach(function (m) { paths[m.id] = v['path:' + m.id]; });
        var changes = pathChanges(paths, f);
        if (!f) {
          body.paths = changes.set;
          return API.addFolder(p.id, body);
        }
        var steps = Object.keys(body).length ? [function () { return API.updateFolder(p.id, f.id, body); }] : [];
        Object.keys(changes.set).forEach(function (id) { steps.push(function () { return API.setFolderPath(p.id, f.id, id, changes.set[id]); }); });
        changes.remove.forEach(function (id) { steps.push(function () { return API.removeFolderPath(p.id, f.id, id); }); });
        return steps.reduce(function (chain, step) { return chain.then(step); }, Promise.resolve()).then(function () { return true; });
      },
    });
  }

  function confirmRemove(p, f) {
    return UI.form({
      title: 'Remove ' + f.slug + ' from ' + p.name,
      danger: true,
      submit: 'Remove',
      intro: 'The console forgets the folder and its paths; the directories stay as they are, and sessions working in them go on.',
      onSubmit: function () { return API.removeFolder(p.id, f.id); },
    });
  }

  // card draws one folder.
  function card(p, f, machines, reload, openFiles) {
    var checks = h('div', { class: 'folder-checks', 'aria-live': 'polite' });
    var checkButton = h('button', { class: 'btn small', type: 'button', text: 'Check' });
    checkButton.addEventListener('click', function () {
      checkButton.disabled = true;
      U.clear(checks);
      checks.appendChild(h('p', { class: 'note', text: 'Asking each machine…' }));
      API.checkFolder(p.id, f.id).then(function (res) {
        U.clear(checks);
        var list = res.checks || [];
        if (!list.length) checks.appendChild(h('p', { class: 'note', text: 'The folder has no path to check.' }));
        list.forEach(function (c) {
          checks.appendChild(h('p', { class: 'folder-check' }, UI.badge(STATUS_TEXT[c.status] || c.status, STATUS_KIND[c.status] || 'muted'), ' ', h('span', { text: checkLine(c) })));
        });
      }, function (e) {
        U.clear(checks);
        checks.appendChild(h('p', { class: 'form-error', text: e.message || String(e) }));
      }).then(function () { checkButton.disabled = false; });
    });
    var rows = pathRows(f, machines);
    return h('article', { class: 'folder-card', 'data-folder': f.slug },
      h('header', { class: 'folder-head' },
        h('div', { class: 'folder-title' }, h('strong', { text: f.name }), ' ', h('span', { class: 'sub mono', text: f.slug })),
        h('div', { class: 'folder-badges' },
          f.purpose ? UI.badge(f.purpose, 'muted') : null,
          UI.badge(f.access === 'write' ? 'write' : 'read', f.access === 'write' ? 'warn' : 'ok'),
          f.attach === 'always' ? UI.badge('attached to every launch', 'accent') : null)),
      f.description ? h('p', { class: 'folder-desc', text: f.description }) : null,
      h('p', { class: 'folder-meta', text: 'Access: ' + accessText(f) + ' · Manager: ' + (f.manager || 'none') }),
      rows.length
        ? h('ul', { class: 'folder-paths' }, rows.map(function (r) {
          return h('li', null, h('span', { class: 'folder-machine' }, h('span', { class: 'state-dot ' + r.state, 'aria-hidden': 'true' }), r.machine, ' ', h('span', { class: 'sub', text: r.state })),
            h('span', { class: 'mono folder-path', text: r.path }),
            openFiles ? UI.action('button', { class: 'link-btn', type: 'button', text: 'Browse', onclick: function () { openFiles({ machine: r.machineID, root: f.slug, path: '' }); } }) : null);
        }))
        : h('p', { class: 'note', text: 'No path yet: edit it to say where the folder is.' }),
      checks,
      h('div', { class: 'btn-row wrap' },
        UI.action('button', { class: 'btn small', type: 'button', text: 'Edit', onclick: function () { folderDialog(p, f, machines).then(function (res) { if (res) reload(); }); } }),
        checkButton,
        UI.action('button', { class: 'btn small danger-text', type: 'button', text: 'Remove', onclick: function () { confirmRemove(p, f).then(function (res) { if (res) reload(); }); } })));
  }

  // panel is the Folders panel of a project's Settings page.
  function panel(p, machines, reload, openFiles) {
    var live = machines.filter(function (m) { return m.status !== 'revoked'; });
    var add = UI.action('button', { class: 'btn small', type: 'button', text: 'Add folder', onclick: function () { folderDialog(p, null, live).then(function (res) { if (res) reload(); }); } });
    var folders = p.folders || [];
    var content = folders.length
      ? h('div', { class: 'folder-cards' }, folders.map(function (f) { return card(p, f, machines, reload, openFiles); }))
      : h('p', { class: 'note empty', text: 'No folders. A folder is a directory beside the repositories: notes, knowledge, data or context.' });
    var node = UI.panel('Folders', content, add);
    node.classList.add('folders-panel');
    return node;
  }

  // launchFields are the Folder and Folders fields of the launch form, for a dialog opened on a project; none when the
  // project has no folder.
  function launchFields(project) {
    var list = launchFolders(project, '');
    if (!list.length) return [];
    var boxes = list.map(function (f) {
      var box = h('input', { type: 'checkbox', value: f.slug, checked: f.always, disabled: f.always });
      return { slug: f.slug, node: h('label', { class: 'folder-option' }, box, ' ', f.name + ' (' + f.slug + ')' + (f.always ? ', always' : '') + (f.access === 'write' ? ', writable' : '')), box: box };
    });
    return [
      { name: 'folder', label: 'Folder', type: 'select', value: '', options: [['', 'None: the repository or directory above']].concat(list.map(function (f) { return [f.slug, 'Run in ' + f.name + ' (' + f.slug + ')']; })),
        help: 'The session runs in the folder’s path on the machine, as it is.' },
      { name: 'folders', label: 'Folders', type: 'custom', node: h('div', { class: 'folder-options' }, boxes.map(function (b) { return b.node; })),
        get: function () { return boxes.filter(function (b) { return b.box.checked && !b.box.disabled; }).map(function (b) { return b.slug; }); },
        help: 'Folders the session gets beside its directory. One attached to every launch comes anyway. The machine must have each one.' },
    ];
  }

  root.LabFolders = { panel: panel, launchFields: launchFields, folderLaunch: folderLaunch, logic: X };
})(typeof window !== 'undefined' ? window : globalThis);
