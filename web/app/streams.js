// A project's workstreams (work.md, "Streams"): the stream list of the project Settings page's Streams section, with
// a card per stream (its scope, paths, notes file and cap), Add, Edit, Up, Down and Remove. The first half is the
// logic that node tests; the second draws the panel. A stream's text goes into the page as text, never as markup.
(function (root) {
  'use strict';

  var SLUG = /^[a-z][a-z0-9-]{0,31}$/;
  var UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
  var MAX_PATHS = 16;
  var MAX_STREAMS = 12;
  // LEADS are the leads a stream takes (coordinators.md, "Streams" and "Leads").
  var LEADS = ['none', 'standing', 'on_demand'];
  // CEILING is the project_worker_cap_max setting's default, the ceiling of a worker cap when the page was not told one.
  var CEILING = 20;

  function ceilingOf(ceiling) { return typeof ceiling === 'number' && ceiling >= 1 ? ceiling : CEILING; }

  // capAbove is true when a stream's cap is above the ceiling: the owner lowered project_worker_cap_max since. The cap
  // stays until the owner changes it (data-model.md, "Workstreams").
  function capAbove(s, ceiling) {
    return !!s && typeof s.max_workers === 'number' && s.max_workers > ceilingOf(ceiling);
  }

  // capHelp is the worker cap field's help: what it does, the ceiling, and that a cap above it stays.
  function capHelp(s, ceiling) {
    var c = ceilingOf(ceiling);
    var text = 'At most this many of the project’s workers for this stream, up to ' + c + ' (Settings: Most workers a project may allow). Blank: the project’s cap alone.';
    if (capAbove(s, ceiling)) text += ' ' + s.max_workers + ' is above that ceiling: it stays until you change it, and a new cap must be at most ' + c + '.';
    return text;
  }

  // scopeOptions are the scopes a project's tracker allows: a tracker project only with Linear, a label with any
  // tracker, and paths alone always.
  function scopeOptions(trackerKind) {
    var out = [['none', 'Paths only']];
    if (trackerKind === 'linear') out.push(['tracker_project', 'Linear project']);
    if (trackerKind && trackerKind !== 'none') out.push(['label', 'Label']);
    return out;
  }

  // scopeText says what a stream's scope selects: "Linear project 0b6f…", "label search", or "paths only".
  function scopeText(s) {
    var scope = s.scope || {};
    if (scope.kind === 'tracker_project') return 'Linear project ' + scope.ref;
    if (scope.kind === 'label') return 'label ' + scope.ref;
    return 'paths only';
  }

  // parsePaths reads the paths field: one path a line, blanks dropped.
  function parsePaths(text) {
    return String(text || '').split(/\r?\n/).map(function (s) { return s.trim(); }).filter(Boolean);
  }

  // streamBody turns the dialog's values into a request: every field when adding (s null), and only the changed ones
  // when editing. It throws an Error that names what is wrong, before anything is sent. ceiling is the
  // project_worker_cap_max setting: a new cap must fit it, while the cap the stream has already may stay above it.
  function streamBody(v, s, ceiling) {
    var body = {};
    var name = String(v.name || '').trim();
    if (!name) throw new Error('A stream needs a name.');
    var kind = v.scope_kind || 'none';
    var ref = kind === 'none' ? '' : String(v.scope_ref || '').trim();
    var paths = parsePaths(v.paths);
    if (kind === 'none' && !paths.length) throw new Error('A stream needs a scope or paths, or both.');
    if (kind !== 'none' && !ref) throw new Error(kind === 'label' ? 'Name the label.' : 'Give the Linear project’s ID.');
    if (kind === 'tracker_project' && !UUID.test(ref)) throw new Error('A Linear project’s ID is a UUID.');
    if (paths.length > MAX_PATHS) throw new Error('A stream owns at most ' + MAX_PATHS + ' paths.');
    var cap = String(v.max_workers === undefined || v.max_workers === null ? '' : v.max_workers).trim();
    var maxWorkers = cap === '' ? null : Number(cap);
    var c = ceilingOf(ceiling);
    if (maxWorkers !== null && (!Number.isInteger(maxWorkers) || maxWorkers < 0)) throw new Error('The worker cap is a whole number from 0 to ' + c + ', or blank.');
    var storedCap = s && typeof s.max_workers === 'number' ? s.max_workers : null;
    if (maxWorkers !== null && maxWorkers !== storedCap && maxWorkers > c) {
      throw new Error('The worker cap is at most ' + c + ', the project_worker_cap_max setting (Settings: Most workers a project may allow), or blank.');
    }
    var notesPath = String(v.notes_path || '').trim();
    var notes = notesPath ? { root: String(v.notes_root || '').trim(), path: notesPath } : null;
    if (notes && !notes.root) throw new Error('Choose where the notes file is.');
    var lead = v.lead || 'none';
    if (LEADS.indexOf(lead) < 0) throw new Error('A stream’s lead is None, a standing coordinator or On demand.');
    if (!s) {
      var slug = String(v.slug || '').trim();
      if (slug && !SLUG.test(slug)) throw new Error('The slug is a lowercase letter, then letters, digits and hyphens, up to 32 characters.');
      if (slug) body.slug = slug;
      body.name = name;
      if (kind !== 'none') body.scope = { kind: kind, ref: ref };
      body.paths = paths;
      if (notes) body.notes = notes;
      if (maxWorkers !== null) body.max_workers = maxWorkers;
      if (lead !== 'none') body.lead = lead;
      return body;
    }
    if (name !== s.name) body.name = name;
    var was = s.scope || { kind: 'none' };
    if (kind !== was.kind || ref !== (was.ref || '')) body.scope = { kind: kind, ref: ref };
    if (paths.join('\n') !== (s.paths || []).join('\n')) body.paths = paths;
    var wasNotes = s.notes ? s.notes.root + '\n' + s.notes.path : '';
    if ((notes ? notes.root + '\n' + notes.path : '') !== wasNotes) body.notes = notes;
    if (maxWorkers !== (s.max_workers === undefined ? null : s.max_workers)) body.max_workers = maxWorkers;
    if (v.lead !== undefined && lead !== (s.lead || 'none')) body.lead = lead;
    return body;
  }

  // leadOptions are the leads a stream may take (coordinators.md, "Streams" and "Leads"): none, a standing coordinator
  // of its own while the project allows one or the stream has that lead already, and on demand.
  function leadOptions(p, s) {
    var out = [['none', 'None: the project’s coordinator handles it']];
    if (p.standing_leads_allowed !== false || (s && s.lead === 'standing')) out.push(['standing', 'A standing coordinator of its own']);
    out.push(['on_demand', 'On demand: the project’s coordinator may start a lead for it']);
    return out;
  }

  // leadNote is what a stream's card says of its lead: "" unless its lead is on_demand, and that leads are off when the
  // project does not allow them, so the project's coordinator handles the stream itself.
  function leadNote(p, s) {
    if (s.lead !== 'on_demand' || p.leads_allowed !== false) return '';
    return 'Leads are off: the project’s coordinator handles this stream itself until you allow leads.';
  }

  // proposalBody is the request of Make a stream: the tracker project's scope and name.
  function proposalBody(p) { return { name: p.name || p.id, scope: { kind: 'tracker_project', ref: p.id } }; }

  var X = { leadOptions: leadOptions, scopeOptions: scopeOptions, scopeText: scopeText, parsePaths: parsePaths, streamBody: streamBody, proposalBody: proposalBody, leadNote: leadNote, capAbove: capAbove, capHelp: capHelp, MAX_STREAMS: MAX_STREAMS };
  if (typeof module !== 'undefined' && module.exports) { module.exports = X; return; }

  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI;
  var h = U.h;

  // roots are the project's repositories and folders, by slug: where a notes file can be.
  function roots(p) {
    return (p.repositories || []).map(function (r) { return [r.slug, r.name + ' (repository)']; })
      .concat((p.folders || []).map(function (f) { return [f.slug, f.name + ' (folder)']; }));
  }

  function streamDialog(p, s, ceiling) {
    var scope = (s && s.scope) || { kind: 'none', ref: '' };
    var fields = [{ name: 'name', label: 'Name', value: s ? s.name : '', required: true }];
    if (!s) fields.push({ name: 'slug', label: 'Slug', value: '', mono: true, placeholder: 'made from the name', help: 'Addresses name it; it never changes.' });
    fields.push(
      { name: 'scope_kind', label: 'Scope', type: 'select', value: scope.kind, options: scopeOptions(p.tracker_kind),
        help: 'Which tracker items are the stream’s: those of a Linear project, or those with a label. The first stream in order whose scope matches has an item.' },
      { name: 'scope_ref', label: 'Linear project ID or label', value: scope.ref || '', mono: true },
      { name: 'paths', label: 'Paths', type: 'textarea', rows: 3, value: (s && s.paths || []).join('\n'), mono: true, placeholder: 'services/api/billing/',
        help: 'The parts of the repository the stream owns, one a line: a prefix in the home repository, or <repository>:<prefix>.' },
      { name: 'notes_root', label: 'Notes file in', type: 'select', value: s && s.notes ? s.notes.root : ((p.repositories || [])[0] || {}).slug || '', options: roots(p) },
      { name: 'notes_path', label: 'Notes file', value: s && s.notes ? s.notes.path : '', mono: true, placeholder: 'docs/streams/billing.md',
        help: 'A short markdown file the stream’s sessions read first. Blank: none. The console never reads it.' },
      // No max attribute: the browser would refuse a cap the stream keeps above a lowered ceiling, with its own words.
      { name: 'max_workers', label: 'Worker cap', type: 'number', min: 0, value: s && s.max_workers !== null && s.max_workers !== undefined ? s.max_workers : '',
        help: capHelp(s, ceiling) },
      { name: 'lead', label: 'Lead', type: 'select', value: (s && s.lead) || 'none', options: leadOptions(p, s),
        help: 'Who handles the stream’s items: the project’s coordinator, a coordinator of its own that you start or adopt from the Roles panel, or on demand a lead, a session with the coordinator’s rights over this stream alone that the project’s coordinator starts within the project’s lead settings.' });
    return UI.form({
      title: s ? 'Edit ' + s.slug : 'Add a stream to ' + p.name,
      submit: s ? 'Save' : 'Add',
      fields: fields,
      onSubmit: function (v) {
        var body = streamBody(v, s, ceiling);
        if (!s) return API.addStream(p.id, body);
        if (!Object.keys(body).length) return true;
        return API.updateStream(p.id, s.id, body);
      },
    });
  }

  function confirmRemove(p, s) {
    var skip = s.scope && s.scope.kind === 'tracker_project';
    return UI.form({
      title: 'Remove ' + s.slug + ' from ' + p.name,
      danger: true,
      submit: 'Remove',
      intro: 'The stream’s items show under No stream; the tracker is not changed.' + (skip ? ' Its Linear project is not proposed or made a stream again automatically until you make one for it.' : ''),
      onSubmit: function () { return API.removeStream(p.id, s.id); },
    });
  }

  function card(p, s, count, reload, ceiling) {
    function move(to) { return UI.run(API.updateStream(p.id, s.id, { position: to })).then(function (r) { if (r) reload(); }); }
    var unmatched = s.scope && s.scope.kind === 'tracker_project' && p.tracker_kind !== 'linear';
    var capBadge = s.max_workers !== null && s.max_workers !== undefined
      ? UI.badge('at most ' + s.max_workers + ' workers' + (capAbove(s, ceiling) ? ', above the ceiling of ' + ceilingOf(ceiling) : ''), capAbove(s, ceiling) ? 'warn' : 'accent') : null;
    return h('article', { class: 'folder-card stream-card', 'data-stream': s.slug },
      h('header', { class: 'folder-head' },
        h('div', { class: 'folder-title' }, h('strong', { text: s.name }), ' ', h('span', { class: 'sub mono', text: s.slug })),
        h('div', { class: 'folder-badges' }, UI.badge(scopeText(s), 'muted'), capBadge,
          s.lead === 'standing' ? UI.badge('own coordinator', 'accent') : null, s.lead === 'on_demand' ? UI.badge('lead on demand', 'accent') : null)),
      unmatched ? h('p', { class: 'note warn', text: 'The project no longer reads Linear: this stream matches no item.' }) : null,
      leadNote(p, s) ? h('p', { class: 'note warn leads-off', text: leadNote(p, s) }) : null,
      h('p', { class: 'folder-meta', text: 'Paths: ' + ((s.paths || []).join(', ') || 'none') + ' · Notes: ' + (s.notes ? s.notes.root + ':' + s.notes.path : 'none') }),
      h('div', { class: 'btn-row wrap' },
        UI.action('button', { class: 'btn small', type: 'button', text: 'Up', 'aria-label': 'Move ' + s.name + ' up', disabled: s.position === 0, onclick: function () { return move(s.position - 1); } }),
        UI.action('button', { class: 'btn small', type: 'button', text: 'Down', 'aria-label': 'Move ' + s.name + ' down', disabled: s.position >= count - 1, onclick: function () { return move(s.position + 1); } }),
        UI.action('button', { class: 'btn small', type: 'button', text: 'Edit', 'aria-label': 'Edit ' + s.name, onclick: function () { streamDialog(p, s, ceiling).then(function (res) { if (res) reload(); }); } }),
        UI.action('button', { class: 'btn small danger-text', type: 'button', text: 'Remove', 'aria-label': 'Remove ' + s.name, onclick: function () { confirmRemove(p, s).then(function (res) { if (res) reload(); }); } })));
  }

  // panel is the stream list of a project's Settings page: it reads the streams again after each change. ceiling is the
  // project_worker_cap_max setting, which a new worker cap must fit.
  function panel(p, ceiling) {
    var list = h('div', { class: 'folder-cards stream-cards' });
    var add = UI.action('button', { class: 'btn small', type: 'button', text: 'Add stream', onclick: function () { streamDialog(p, null, ceiling).then(function (res) { if (res) reload(); }); } });
    function draw(streams) {
      U.clear(list);
      add.disabled = streams.length >= MAX_STREAMS;
      if (!streams.length) {
        list.appendChild(h('p', { class: 'note empty', text: 'No streams: the project’s work is one stream. A stream is a part of it, by Linear project, label or paths.' }));
        return;
      }
      streams.forEach(function (s) { list.appendChild(card(p, s, streams.length, reload, ceiling)); });
    }
    function reload() { return UI.run(API.streams(p.id)).then(function (r) { if (r) draw(r.streams || []); }); }
    draw(p.streams || []);
    var skipped = (p.stream_skip || []).length;
    var skipNote = skipped ? h('p', { class: 'note stream-skip' }, skipped + (skipped === 1 ? ' Linear project is' : ' Linear projects are') + ' not proposed or made a stream automatically: you removed its stream, moved the stream off it, or dismissed it. ',
      UI.action('button', { class: 'link-btn', type: 'button', text: 'Clear the list', onclick: function () {
        return UI.run(API.updateProject(p.id, { stream_skip: [] }), 'Cleared.').then(function (r) { if (r) skipNote.remove(); });
      } })) : null;
    var node = h('div', { class: 'streams-panel' }, h('div', { class: 'btn-row' }, add), skipNote, list);
    return node;
  }

  root.LabStreams = { panel: panel, logic: X };
})(typeof window !== 'undefined' ? window : globalThis);
