// Task conversations use the same records and attachment renderer as Inbox and Approvals.
// href and chip accept a project object {id, slug, color}, or a project ID/slug string.
(function (root) {
  'use strict';
  function href(project, item) {
    project = typeof project === 'object' && project ? project.id || project.slug : project;
    return '#/projects/' + encodeURIComponent(project) + '/work?item=' + encodeURIComponent(item); }
  function files(requests, threads) {
    var seen = Object.create(null), out = [];
    requests.concat.apply(requests.slice(), threads).forEach(function (record) {
      (record.attachments || []).forEach(function (a) { if (!seen[a.id]) { seen[a.id] = true; out.push(a); } });
    });
    return out;
  }
  function chip(project, item) {
    if (!project || !item) return null;
    return root.LabUtil.h('a', { class: 'task-chip mono', href: href(project, item), text: item });
  }
  function pages(read, params, key) {
    var out = [];
    function next(cursor) {
      return read(Object.assign({}, params, { cursor: cursor || '' })).then(function (r) {
        out = out.concat(r[key] || []);
        return r.next ? next(r.next) : out;
      });
    }
    return next('');
  }
  function viewer(a, files) {
    if (root.LabViewer) return root.LabViewer.open(a, { files: files });
    var U = root.LabUtil, h = U.h;
    var dlg = h('dialog', { class: 'modal task-file-viewer', 'aria-label': a.filename },
      h('div', { class: 'form' }, h('div', { class: 'task-conversation-head' }, h('h2', { text: a.filename }),
        h('button', { class: 'btn small', type: 'button', text: 'Close', onclick: function () { dlg.close(); } })), root.LabFiles.node([a])));
    dlg.addEventListener('close', function () { dlg.remove(); });
    document.body.appendChild(dlg); dlg.showModal();
  }
  function node(project, item) {
    var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, h = U.h;
    var box = h('section', { class: 'task-conversation', 'aria-label': 'Conversation' }, h('h3', { text: 'Conversation' }), UI.loading());
    var params = { project: project.id, item: item.id, limit: 100 };
    Promise.all([pages(API.requests, Object.assign({ state: 'all' }, params), 'requests'), pages(API.threads, params, 'threads')]).then(function (r) {
      return Promise.all(r[1].map(function (t) { return API.thread(t.thread_id).then(function (v) { return v.messages || []; }); })).then(function (threads) {
        U.clear(box);
        var reqs = r[0], arts = files(reqs, threads);
        var counts = [reqs.length + (reqs.length === 1 ? ' decision' : ' decisions'), threads.length + (threads.length === 1 ? ' thread' : ' threads'), arts.length + (arts.length === 1 ? ' file' : ' files')];
        box.appendChild(h('div', { class: 'task-conversation-head' }, h('h3', { text: 'Conversation' }), h('span', { class: 'sub', text: counts.join(' · ') })));
        if (!reqs.length && !threads.length && !arts.length) box.appendChild(h('p', { class: 'note', text: 'No message, decision or file names this item yet.' }));
        reqs.forEach(function (q) {
          var decided = q.answer && q.answer.option;
          box.appendChild(h('a', { class: 'task-conversation-row task-decision', href: '#/approvals?request=' + encodeURIComponent(q.id) },
            h('div', { class: 'task-conversation-head' }, UI.badge(q.kind || 'decision', 'accent'), h('span', { class: 'sub', text: decided ? 'Answered: ' + decided : q.state === 'at_owner' ? 'Waits for you' : q.state === 'at_coordinator' ? 'On coordinator' : q.state })),
            h('strong', { text: q.question }), h('span', { class: 'sub mono', text: q.asker && (q.asker.handle || q.asker.name) || 'Session' })));
        });
        threads.forEach(function (messages, i) {
          var first = messages[0] || r[1][i].root || {}, last = messages[messages.length - 1] || first;
          box.appendChild(h('a', { class: 'task-conversation-row task-thread', href: '#/threads/' + encodeURIComponent(r[1][i].thread_id) },
            h('div', { class: 'task-conversation-head' }, h('span', { class: 'mono', text: first.from && (first.from.name || first.from.handle) || 'Conversation' }), h('span', { class: 'sub', text: U.ago(last.created_at) === 'now' ? 'now' : U.ago(last.created_at) + ' ago' })),
            h('strong', { text: (first.body || 'Conversation').split('\n')[0] }), h('p', { class: 'sub task-thread-preview', text: last.body || '' })));
        });
        if (arts.length) box.appendChild(h('div', { class: 'task-conversation-files' }, arts.map(function (a) {
          return h('button', { class: 'task-file-card', type: 'button', onclick: function () { viewer(a, arts); } },
            /^image\//.test(a.media_type) ? h('img', { src: a.url || API.attachmentURL(a.id), alt: '', loading: 'lazy' }) : h('span', { class: 'task-file-type', text: (a.media_type || 'file').split('/').pop() }),
            h('strong', { text: a.filename }), h('span', { class: 'sub', text: U.bytes(a.size_bytes) }));
        })));
      });
    }).catch(function (e) { U.clear(box); box.appendChild(h('h3', { text: 'Conversation' })); box.appendChild(UI.errorBox(e)); });
    return box;
  }
  var C = { href: href, files: files, chip: chip, node: node };
  if (typeof module !== 'undefined' && module.exports) module.exports = C; else root.LabTaskConversation = C;
})(typeof window !== 'undefined' ? window : globalThis);
