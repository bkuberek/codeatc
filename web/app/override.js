// The owner's launch over a machine's safeties (terminal.md, "Owner override"). A launch, relaunch or coordinator
// start from the browser that a safety blocks is refused 409 launch_blocked (or machine_unreachable) with the blocks;
// the UI names each in a dialog with "Launch anyway", which sends the same request with override. The logic is apart
// from the DOM so that node can test it; the dialog itself is in ask.
(function (root) {
  'use strict';

  // The short words for a block, as "launched over: memory low" says them.
  var LABELS = {
    unreachable: 'unreachable',
    no_report: 'no report yet',
    no_capacity: 'no capacity',
    memory_low: 'memory low',
    memory_pressure: 'memory pressure',
    disk_low: 'disk low',
    tmux_missing: 'tmux missing',
    worker_cap: 'worker cap',
    machine_not_allowed: 'machine not in the project',
    labd_outdated: 'atcd outdated',
  };

  function label(code) { return LABELS[code] || String(code || '').replace(/_/g, ' '); }

  // blocked says whether a refusal names the safeties that blocked a launch: an ApiError whose detail has blocks.
  function blocked(err) {
    return !!err && (err.code === 'launch_blocked' || err.code === 'machine_unreachable') &&
      !!err.detail && Array.isArray(err.detail.blocks) && err.detail.blocks.length > 0;
  }

  // describe is what the dialog shows for a refusal: a title, one line per block, whether "Launch anyway" is
  // offered, and a note that says why not when it is not.
  function describe(err, what) {
    var d = (err && err.detail) || {};
    var blocks = d.blocks || [];
    var outdated = blocks.some(function (b) { return b.code === 'labd_outdated'; });
    var unreachable = err && err.code === 'machine_unreachable';
    var note = '';
    if (unreachable) note = 'Nothing can launch on a machine the console cannot reach.';
    else if (outdated) note = 'Its atcd is older than this console and would leave the launch pending: upgrade atcd first.';
    else if (d.overridable) note = 'You can ' + (what || 'launch') + ' anyway: the machine’s atcd takes your launch over these. It still refuses what cannot work, such as a missing checkout or CLI.';
    return {
      title: unreachable ? 'The machine is unreachable' : 'A machine safety blocks this',
      items: blocks.map(function (b) { return { code: b.code, label: label(b.code), message: b.message || label(b.code) }; }),
      canQueue: blocks.length > 0 && blocks.every(function (b) { return ['memory_low', 'memory_pressure', 'disk_low', 'worker_cap', 'unreachable', 'no_capacity', 'no_report', 'labd_outdated'].indexOf(b.code) >= 0; }),
      canOverride: !!d.overridable && !unreachable && !outdated,
      note: note,
    };
  }

  // attempt runs call(false), and when a safety blocks it asks the owner (ask(description) answers a promise of
  // true for "Launch anyway") and runs call(true). A refusal the owner does not override is passed on, so the form
  // that asked shows it.
  function attempt(call, ask, what) {
    return Promise.resolve().then(function () { return call(false); }).catch(function (err) {
      if (!blocked(err)) throw err;
      var desc = describe(err, what);
      return Promise.resolve(ask(desc)).then(function (anyway) {
        if (anyway === 'queue' && desc.canQueue) return call('queue');
        if (anyway && desc.canOverride) return call(true);
        throw err;
      });
    });
  }

  // launchedOver is what a lane's current launch went over, from its events (oldest first): the labels of the
  // newest session.launch_requested that has override, or '' when its newest launch went over nothing.
  function launchedOver(events) {
    var last = null;
    (events || []).forEach(function (e) { if (e && e.type === 'session.launch_requested') last = e; });
    var d = (last && last.data) || {};
    if (!d.override) return '';
    return (d.overridden || []).map(function (b) { return label(b.code); }).join(', ') || 'machine safeties';
  }

  // summary is the history line of a launch that went over the machine's safeties.
  function summary(data) {
    if (!data || !data.override) return '';
    return 'launched over: ' + ((data.overridden || []).map(function (b) { return label(b.code); }).join(', ') || 'machine safeties');
  }

  // ask opens the dialog that names each block, with "Launch anyway" when the owner may, and answers whether they
  // chose it.
  function ask(desc, submit, allowQueue) {
    var UI = root.LabUI, h = root.LabUtil.h;
    var intro = h('div', null,
      h('ul', { class: 'override-blocks' }, desc.items.map(function (b) { return h('li', null, h('strong', { text: b.label + ': ' }), b.message); })),
      desc.note ? h('p', { class: 'note', text: desc.note }) : null);
    if (!desc.canOverride && !(allowQueue && desc.canQueue)) return UI.notice(desc.title, intro).then(function () { return false; });
    return UI.form({ title: desc.title, intro: intro, submit: desc.canOverride ? (submit || 'Launch anyway') : 'Queue it', danger: desc.canOverride, fields: [],
      extraActions: desc.canOverride && allowQueue && desc.canQueue ? [{ label: 'Queue it', value: 'queue' }] : [],
      onSubmit: function (v) { return v.action === 'queue' || !desc.canOverride ? 'queue' : true; },
    }).then(function (res) { return res || false; });
  }

  var O = { LABELS: LABELS, label: label, blocked: blocked, describe: describe, attempt: attempt, launchedOver: launchedOver, summary: summary, ask: ask };
  if (typeof module !== 'undefined' && module.exports) module.exports = O; else root.LabOverride = O;
})(typeof window !== 'undefined' ? window : globalThis);
