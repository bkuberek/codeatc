// A request's file under review (proposal 0016, slice S3; owner-requests.md, "The Approvals page"): on a desk the file
// opens beside the question, the artifact viewer at the left and the decision as a rail at the right, so the owner
// reads and answers without leaving either, and Full screen gives the pair the whole window
// (#/approvals?request=<id>&review=<file>); on a phone the file is a page of its own with a sticky Answer… bar that
// opens the options in a sheet (#/approvals/<id>/review/<file>). The rail is whatever the Approvals page draws for a
// request (today's request card, the decision pane of slice S2): beside() takes it as a function. The pure functions
// run under `node --test web/app`.
(function (root) {
  'use strict';

  var PHONE = '(max-width: 720px)';

  // phone says whether the window is a phone's, where a file under review is a page.
  function phone() { return !!(root.matchMedia && root.matchMedia(PHONE).matches); }

  // href is where a request's file opens: beside the question on a desk, its own page on a phone.
  function href(requestId, fileId, onPhone) {
    var r = encodeURIComponent(requestId), f = encodeURIComponent(fileId);
    return onPhone ? '#/approvals/' + r + '/review/' + f : '#/approvals?request=' + r + '&review=' + f;
  }

  // backHref is where closing a file goes: the request on the Approvals page.
  function backHref(requestId) { return '#/approvals?request=' + encodeURIComponent(requestId); }

  // fileOf finds a request's file by ID, with the asker and the time the viewer names; null when it has none such.
  function fileOf(r, fileId) {
    var list = filesOf(r);
    for (var i = 0; i < list.length; i++) if (list[i].id === fileId) return list[i];
    return null;
  }
  function filesOf(r) {
    var from = (r && r.asker && r.asker.handle) || '';
    return ((r && r.attachments) || []).map(function (a) { return Object.assign({ from: from, at: r.created_at }, a); });
  }

  // answerLabel is what the phone's bar says: Answer… while the request is open, else how it ended.
  function answerLabel(r) {
    var R = root.LabRequests;
    if (R && R.isOpen(r)) return 'Answer…';
    if (R) return R.outcomeOf(r).text;
    return 'Answer…';
  }

  // open opens a request's file: beside the question on a desk, its page on a phone.
  function open(r, file) { root.location.hash = href(r.id, file.id, phone()); }

  // --- DOM ---

  // beside draws a request's file beside its question in host: opts {rail(r) → node, onClose}. It answers
  // {update(r), destroy}: update draws the rail again (a refresh of the page) and keeps the viewer as it is; destroy
  // takes back its Escape key and full screen, and may be called again.
  function beside(host, r, file, opts) {
    var U = root.LabUtil, h = U.h;
    var full = false, gone = false;
    var railBox = h('div', { class: 'rv-rail' });
    var docBox = h('div', { class: 'rv-doc' });
    var node = h('div', { class: 'rv-beside', 'data-request': r.id, 'data-file': file.id }, docBox, railBox);
    var v = null;
    function drawViewer(f) {
      if (v) { v.destroy(); U.clear(docBox); }
      v = root.LabViewer.viewer(f, { files: filesOf(r), lane: r.asker && r.asker.lane_id, full: full,
        onFull: function () { setFull(!full); }, onClose: opts.onClose });
      docBox.appendChild(v.node);
    }
    function setFull(on) {
      full = on;
      node.classList.toggle('full', on);
      document.body.classList.toggle('rv-full', on);
      drawViewer(v ? v.current() : file);
    }
    function onKey(e) { if (e.key === 'Escape' && full && !document.querySelector('dialog[open]')) { e.preventDefault(); setFull(false); } }
    function drawRail(req) {
      r = req;
      var restore = root.LabUI && root.LabUI.captureState ? root.LabUI.captureState(railBox) : function () {};
      U.clear(railBox);
      railBox.appendChild(opts.rail(req));
      var shown = v ? v.current() : file;
      railBox.querySelectorAll('.vw-card').forEach(function (c) { c.classList.toggle('active', c.getAttribute('data-file') === shown.id); });
      restore();
    }
    drawViewer(file);
    drawRail(r);
    host.appendChild(node);
    document.addEventListener('keydown', onKey);
    return {
      node: node,
      update: function (req) { if (!gone) drawRail(req); },
      destroy: function () {
        if (gone) return;
        gone = true;
        if (v) v.destroy();
        document.removeEventListener('keydown', onKey);
        document.body.classList.remove('rv-full');
      },
    };
  }

  // page is a request's file as a page of its own (a phone's review page): the viewer, and under it a sticky bar
  // whose Answer… opens the request's options in a sheet. On a desk it moves to the file beside the question.
  function page(host, params) {
    var U = root.LabUtil, UI = root.LabUI, h = U.h, R = root.LabRequests;
    if (!phone()) { root.location.replace(href(params.request, params.file, false)); return function () {}; }
    var gone = false;
    var v = null;
    var state = R.newState();
    var box = h('div', { class: 'rv-page' }, UI.loading());
    host.appendChild(box);
    function back() { root.location.hash = backHref(params.request); }
    function draw(r, ctx) {
      if (gone) return;
      U.clear(box);
      var file = fileOf(r, params.file);
      if (!file) { box.appendChild(UI.errorBox('This file is not one of the request’s.')); return; }
      v = root.LabViewer.viewer(file, { files: filesOf(r), lane: r.asker && r.asker.lane_id, onClose: back });
      var open = R.isOpen(r) && !state.answered[r.id];
      var answer = h('button', { type: 'button', class: 'btn primary rv-answer', text: open ? 'Answer…' : (state.answered[r.id] ? 'Answered: ' + state.answered[r.id].option : answerLabel(r)), disabled: !open,
        onclick: function () { sheet(r, ctx); } });
      box.appendChild(v.node);
      box.appendChild(h('div', { class: 'rv-answer-bar' }, answer));
    }
    function sheet(r, ctx) {
      var dlg = null;
      var content = h('div', { class: 'rv-sheet' }, R.card(r, ctx, state, { noFiles: true, onAnswered: function () {
        if (dlg) dlg.close();
        draw(r, ctx);
      } }));
      dlg = UI.sheet('Answer', content);
      dlg.classList.add('rv-sheet-dialog');
      // The sheet takes the focus itself, not its first link, and no key answers until the owner chooses.
      dlg.setAttribute('tabindex', '-1');
      dlg.focus();
    }
    Promise.all([root.LabAPI.request(params.request), root.LabSessions.context()]).then(function (res) {
      if (res[0] && res[0].request) draw(res[0].request, res[1]);
      else { U.clear(box); box.appendChild(UI.errorBox('This request is not known to the console.')); }
    }, function (e) { if (gone) return; U.clear(box); box.appendChild(UI.errorBox(e.status === 404 ? 'This request is not known to the console.' : e)); });
    return function () { gone = true; if (v) v.destroy(); };
  }

  var RV = { PHONE: PHONE, phone: phone, href: href, backHref: backHref, fileOf: fileOf, filesOf: filesOf, answerLabel: answerLabel, open: open, beside: beside, page: page };
  if (typeof module !== 'undefined' && module.exports) module.exports = RV; else root.LabReview = RV;
})(typeof window !== 'undefined' ? window : globalThis);
