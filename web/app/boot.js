// boot.js is the first script of the UI page and the terminal page, ahead of their stylesheets (console-api.md, "Web
// UI", "A page whose files do not load"). A script or stylesheet of the console that fails to load leaves a page that
// never starts: a phone that changes networks while the page loads, or a browser that drops its connections when the
// machine's network changes (net::ERR_NETWORK_CHANGED). So the first such failure reloads the page, at most twice in a
// row: the count forgets only a whole load, the Try again button, or ten minutes without a reload. After that the page
// says that it could not load its files, with a button that tries again.
(function (root) {
  'use strict';
  var KEY = 'atc-boot-reloads';
  var LIMIT = 2;
  var STALE = 600000;
  var doc = root.document;
  var done = false;

  // reloads reads the failed loads in a row this tab made, counted from its last reload, or null where session storage is unavailable.
  function reloads(now) {
    try {
      var kept = JSON.parse(root.sessionStorage.getItem(KEY) || 'null');
      if (!kept || typeof kept.n !== 'number' || typeof kept.at !== 'number' || now - kept.at > STALE || now < kept.at) return { n: 0, at: now };
      return kept;
    } catch (e) { return null; }
  }

  function remember(value) {
    try {
      if (value) root.sessionStorage.setItem(KEY, JSON.stringify(value)); else root.sessionStorage.removeItem(KEY);
      return true;
    } catch (e) { return false; }
  }

  // own says whether the element that failed is a script or stylesheet of this console.
  function own(el) {
    if (!el || !el.tagName) return '';
    var tag = String(el.tagName).toUpperCase(), src = '';
    if (tag === 'SCRIPT') src = el.src;
    else if (tag === 'LINK' && String(el.rel).toLowerCase() === 'stylesheet') src = el.href;
    if (!src) return '';
    try { return new root.URL(src, root.location.href).origin === root.location.origin ? src : ''; } catch (e) { return ''; }
  }

  // show replaces the page with the message once every file has loaded or failed, so no later script draws over it.
  function show() {
    var body = doc.body;
    if (!body || doc.readyState !== 'complete') { root.addEventListener('load', show); return; }
    while (body.firstChild) body.removeChild(body.firstChild);
    body.className = 'offline-page';
    var main = doc.createElement('main'), h = doc.createElement('h1'), p = doc.createElement('p'), b = doc.createElement('button');
    main.className = 'offline';
    main.setAttribute('role', 'alert');
    h.textContent = 'CodeATC could not load its files';
    p.textContent = 'Some of the console\'s files did not load, so the page cannot start. Check the connection, then try again.';
    b.type = 'button';
    b.className = 'btn primary';
    b.textContent = 'Try again';
    b.addEventListener('click', function () { remember(null); root.location.reload(); });
    main.appendChild(h);
    main.appendChild(p);
    main.appendChild(b);
    body.appendChild(main);
  }

  function failed(event) {
    if (done || !own(event && event.target)) return;
    done = true;
    var now = Date.now(), kept = reloads(now);
    if (kept && kept.n < LIMIT && remember({ n: kept.n + 1, at: now })) {
      root.location.reload();
      return;
    }
    show();
  }

  // Errors of loading do not bubble: listen in the capture phase. Once the page has loaded, nothing more is watched,
  // and a page that loaded whole forgets the reloads.
  doc.addEventListener('error', failed, true);
  root.addEventListener('load', function () {
    doc.removeEventListener('error', failed, true);
    if (!done) remember(null);
  });
  root.LabBoot = { failed: failed, LIMIT: LIMIT, STALE: STALE, KEY: KEY };
})(window);
