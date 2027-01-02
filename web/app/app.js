// The shell of the web UI: the top bar, the navigation with its badges, and the router. The pages are views that
// draw into the main element and answer a function that stops what they started (event watches, streams). On a desk
// the navigation is a row of links under the top bar; on a phone it is a tab bar at the bottom, with More for the
// sections that do not fit, and the top bar carries the page's title and a back button on a page below a section.
(function (root) {
  'use strict';
  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, Live = root.LabLive;
  var h = U.h;

  var NAV = [
    ['#/', 'Sessions', 'sessions'], ['#/projects', 'Projects', 'projects'], ['#/approvals', 'Approvals', 'approvals'], ['#/machines', 'Machines', 'machines'],
    ['#/inbox', 'Inbox', 'inbox'], ['#/schedules', 'Schedules', 'schedules'], ['#/usage', 'Usage', 'usage'], ['#/switches', 'Switches', 'switches'],
    ['#/settings', 'Settings', 'settings'],
  ];
  // The tabs of a phone, and the sections of its More menu.
  var TABS = [['#/', 'Sessions', 'sessions'], ['#/projects', 'Projects', 'projects'], ['#/inbox', 'Inbox', 'inbox'], ['#/approvals', 'Approvals', 'approvals']];
  var MORE = [['#/machines', 'Machines', 'machines'], ['#/threads', 'Threads', 'threads'], ['#/schedules', 'Schedules', 'schedules'], ['#/usage', 'Usage', 'usage'],
    ['#/switches', 'Switches', 'switches'], ['#/settings', 'Settings', 'settings']];

  // The routes, in the order they are tried. A view is called with the main element and the named parts of the path.
  // nav is the section the route belongs to. A route below a section has a title for the top bar and up, the page a
  // back button returns to when the app was opened on it; a section's own page has neither and takes its title from
  // its heading. immersive hides the tab bar, as the terminal page has none.
  var ROUTES = [
    { re: /^$/, nav: 'sessions', view: function (el) { return root.LabSessions.sessionsView(el); } },
    { re: /^sessions\/([^/]+)\/pane$/, nav: 'sessions', title: 'Pane', immersive: true, up: function (m) { return '#/sessions/' + encodeURIComponent(m[1]); },
      view: function (el, m) { return root.LabPane.paneView(el, { lane: m[1] }); } },
    { re: /^sessions\/([^/]+)$/, nav: 'sessions', title: 'Session', up: '#/', view: function (el, m) { return root.LabSessions.sessionView(el, { lane: m[1] }); } },
    { re: /^machines$/, nav: 'machines', view: function (el) { return root.LabMachines.machinesView(el); } },
    { re: /^machines\/([^/]+)$/, nav: 'machines', title: 'Machine', up: '#/machines', view: function (el, m) { return root.LabMachines.machineView(el, { id: m[1] }); } },
    { re: /^projects$/, nav: 'projects', view: function (el) { return root.LabProjects.projectsView(el); } },
    { re: /^projects\/([^/]+)\/work$/, nav: 'projects', title: 'Work', wide: true, up: function (m) { return '#/projects/' + encodeURIComponent(m[1]); },
      view: function (el, m) { return root.LabProjects.workView(el, { id: m[1] }); } },
    { re: /^projects\/([^/]+)\/settings$/, nav: 'projects', title: 'Settings', up: function (m) { return '#/projects/' + encodeURIComponent(m[1]); },
      view: function (el, m, q) { return root.LabProjects.settingsView(el, { id: m[1], query: q }); } },
    { re: /^projects\/([^/]+)$/, nav: 'projects', title: 'Project', up: '#/projects', view: function (el, m, q) { return root.LabProjects.projectView(el, { id: m[1], query: q }); } },
    { re: /^inbox$/, nav: 'inbox', view: function (el, m, q) { return root.LabMessages.inboxView(el, q); } },
    { re: /^threads$/, nav: 'inbox', more: 'threads', view: function (el, m, q) { return root.LabMessages.threadsView(el, q); } },
    { re: /^threads\/([^/]+)$/, nav: 'inbox', title: 'Thread', up: '#/threads', view: function (el, m) { return root.LabMessages.threadView(el, { id: m[1] }); } },
    { re: /^broadcasts$/, nav: 'inbox', title: 'Broadcasts', up: '#/inbox', view: function (el) { return root.LabBroadcast.listView(el); } },
    { re: /^broadcasts\/([^/]+)$/, nav: 'inbox', title: 'Broadcast', up: '#/broadcasts', view: function (el, m) { return root.LabBroadcast.detailView(el, { id: m[1] }); } },
    { re: /^approvals$/, nav: 'approvals', view: function (el, m, q) { return root.LabControl.approvalsPage(el, q); } },
    { re: /^schedules$/, nav: 'schedules', view: function (el) { return root.LabSchedules.schedulesView(el); } },
    { re: /^schedules\/([^/]+)$/, nav: 'schedules', title: 'Schedule', up: '#/schedules', view: function (el, m) { return root.LabSchedules.scheduleView(el, { name: m[1] }); } },
    { re: /^usage$/, nav: 'usage', view: function (el, m, q) { return root.LabControl.usageView(el, q); } },
    { re: /^switches$/, nav: 'switches', view: function (el) { return root.LabControl.switchesView(el); } },
    { re: /^settings$/, nav: 'settings', view: function (el) { return root.LabSettings.settingsView(el); } },
    { re: /^credits$/, nav: 'settings', title: 'Credits', up: '#/settings', view: function (el) { return root.LabCredits.creditsView(el); } },
  ];

  function start() {
    var app = document.getElementById('app');
    var main = h('main', { class: 'view', id: 'view', tabindex: '-1' });
    var liveDot = h('span', { class: 'live-dot', role: 'img', 'aria-label': 'Connecting to the live feed', title: 'Connecting to the live feed' });
    var login = h('span', { class: 'login' });
    var badges = {};
    var navLinks = {};
    var tabLinks = {};
    var counts = { inbox: 0, inboxSince: null, approvals: 0, inboxTitle: '' };

    // --- the top bar ---
    var up = null;
    var back = h('button', { class: 'bar-back', type: 'button', 'aria-label': 'Back', title: 'Back', onclick: goBack }, UI.icon('back'));
    var title = h('div', { class: 'bar-title' });
    // --- the navigation of a desk: on the row of the top bar, after the brand ---
    var nav = h('nav', { class: 'nav', 'aria-label': 'Main' }, NAV.map(function (n) {
      var badge = h('span', { class: 'nav-badge hidden' });
      badges[n[2]] = [badge];
      var a = h('a', { href: n[0], title: n[1] }, UI.icon(n[2]), h('span', { class: 'nav-label', text: n[1] }), badge);
      navLinks[n[2]] = a;
      return a;
    }));
    app.appendChild(h('header', { class: 'topbar' },
      back,
      h('a', { class: 'brand', href: '#/', 'aria-label': 'CodeATC' }, UI.brandMark(28), UI.brandWordmark()),
      title, nav, h('span', { class: 'grow' }), liveDot, login,
      h('button', { class: 'btn small signout', type: 'button', text: 'Sign out', onclick: signOut })));

    app.appendChild(main);
    // A quiet footer with the console's version and a link to the credits, on a desk; a phone has both in the More menu.
    var footer = h('footer', { class: 'app-footer' });
    app.appendChild(footer);
    var consoleVersion = '';
    API.consoleInfo().then(function (c) {
      consoleVersion = c.version || '';
      footer.appendChild(h('span', null, 'atc-tower ', UI.versionLink(consoleVersion), ' · ', h('a', { href: '#/credits', class: 'credits-link', text: 'Credits' })));
    }, function () { /* the footer stays empty */ });

    // --- the tab bar of a phone ---
    function tab(node, name, label, iconName) {
      var badge = h('span', { class: 'nav-badge tab-badge hidden' });
      node.appendChild(h('span', { class: 'tab-icon' }, UI.icon(iconName), badge));
      node.appendChild(h('span', { class: 'tab-label', text: label }));
      (badges[name] = badges[name] || []).push(badge);
      tabLinks[name] = node;
      return node;
    }
    var moreButton = tab(h('button', { class: 'tab-item', type: 'button', 'aria-haspopup': 'dialog', onclick: openMore }), 'more', 'More', 'more');
    app.appendChild(h('nav', { class: 'tabbar', 'aria-label': 'Sections' },
      TABS.map(function (t) { return tab(h('a', { class: 'tab-item', href: t[0] }), t[2], t[1], t[2]); }), moreButton));

    function signOut() {
      var stop = root.LabNotifications && root.localStorage.getItem('codeatc-notification-device') && root.confirm('Also stop notifications on this device? Cancel keeps notifications enabled.');
      (stop ? root.LabNotifications.stopDevice() : Promise.resolve()).then(function () { return API.signOut(); }).then(function () { root.location.assign('/sign-in'); }, function (e) { UI.toast(UI.messageOf(e), 'error'); });
    }

    // openMore shows the sections the tab bar has no room for, who is signed in, and signing out.
    function openMore() {
      var items = MORE.map(function (m) {
        return h('a', { class: 'sheet-item', href: m[0] }, UI.icon(m[2]), h('span', { class: 'grow', text: m[1] }));
      });
      UI.sheet('More', h('div', { class: 'sheet-menu' },
        h('div', { class: 'sheet-account' },
          UI.brandMark(36),
          h('div', { class: 'grow' }, h('strong', { text: 'CodeATC' }), h('div', { class: 'sub', text: login.textContent ? 'Signed in as ' + login.textContent : '' }),
            consoleVersion ? h('div', { class: 'sub sheet-version' }, 'atc-tower ', UI.versionLink(consoleVersion), ' · ', h('a', { href: '#/credits', class: 'credits-link', text: 'Credits' })) : null)),
        h('nav', { class: 'sheet-list', 'aria-label': 'More sections' }, items),
        h('button', { class: 'sheet-item danger-text', type: 'button', onclick: signOut }, UI.icon('signout'), h('span', { class: 'grow', text: 'Sign out' }))));
    }

    Live.onStatus(function (status) {
      liveDot.className = 'live-dot ' + status;
      var text = status === 'live' ? 'Live' : status === 'closed' ? 'The live feed is down' : 'Reconnecting to the live feed';
      liveDot.title = text;
      liveDot.setAttribute('aria-label', text);
    });
    API.session().then(function (s) { login.textContent = s.login; }, function () { /* a lost session was sent to sign in */ });

    function setBadge(name, count) {
      (badges[name] || []).forEach(function (b) {
        b.textContent = count > 99 ? '99+' : String(count);
        b.classList.toggle('hidden', !count);
      });
    }
    // The inbox's badge counts the messages to the owner that the owner has not read; its tooltip also says how many
    // instructions wait for an answer. Approvals' badge counts the pending approvals and the requests at the owner; its tooltip says so.
    function refreshBadges() {
      // since is when this read began; an answer older than the one shown is dropped.
      var since = Date.now();
      API.inbox(1).then(function (r) {
        if (counts.inboxSince !== null && since < counts.inboxSince) return;
        counts.inbox = r.unread || 0;
        counts.inboxSince = since;
        setBadge('inbox', counts.inbox);
        showUnread();
        var tip = counts.inbox + ' unread' + (r.awaiting ? ', ' + r.awaiting + ' waiting for your answer' : '');
        navLinks.inbox.title = 'Inbox, ' + tip;
        tabLinks.inbox.title = tip;
      }, function () { /* a failed read keeps the count the page shows; only a newer answer changes it */ });
      // The badge of Approvals is the launch approvals pending plus the requests at the owner
      // (owner-requests.md, "The Approvals page"); either read that fails counts as none.
      Promise.all([
        API.approvals('pending').then(function (r) { return (r.approvals || []).length; }, function () { return 0; }),
        API.requests({ limit: 1 }).then(function (r) { return r.at_owner || 0; }, function () { return 0; }),
      ]).then(function (n) {
        counts.approvals = root.LabRequests.badgeCount(n[0], n[1]);
        setBadge('approvals', counts.approvals);
        var tip = counts.approvals + ' pending';
        navLinks.approvals.title = 'Approvals, ' + tip;
        tabLinks.approvals.title = tip;
      });
    }
    // The inbox's count also shows on the tab and the app icon while the owner's unread_badge setting is on
    // (console-api.md, "Web UI"): the title, the favicon's dot and the app badge, from the count read above.
    var pageTitle = 'CodeATC', unreadOn = null, unreadShown = 0;
    function showTitle() { document.title = root.LabUnread.title(pageTitle, unreadShown); }
    function showUnread() {
      if (unreadOn === null || counts.inboxSince === null) return;
      unreadShown = root.LabUnread.show(counts.inbox, unreadOn, counts.inboxSince);
      showTitle();
    }
    // Only the latest read of the setting counts: an earlier answer that lands later is dropped, and a save's own
    // answer (the atc:settings-saved event of settings.js) applies at once and drops every read begun before it. A
    // failed read keeps the last value; before any value, the setting's default, on.
    var settingSeq = 0;
    function applyUnreadSetting(s) {
      unreadOn = !(s && s.unread_badge === false);
      showUnread();
    }
    function readUnreadSetting() {
      var seq = ++settingSeq;
      API.settings().then(function (r) {
        if (seq === settingSeq) applyUnreadSetting(r.settings);
      }, function () { if (seq === settingSeq && unreadOn === null) applyUnreadSetting(null); });
    }
    readUnreadSetting();
    Live.watch({ types: ['console.settings_changed'] }, readUnreadSetting);
    root.addEventListener('atc:settings-saved', function (e) {
      if (!e.detail || !e.detail.settings) return;
      settingSeq++;
      applyUnreadSetting(e.detail.settings);
    });
    refreshBadges();
    Live.watch({ types: ['message.', 'approval.', 'request.', 'console.'], every: 60000 }, refreshBadges);
    root.addEventListener('atc:inbox-read', refreshBadges);

    // --- history: the back button goes back within the app, or up when the app was opened on this page ---
    var stamp = 0;
    function stampEntry() {
      var state = root.history.state;
      if (state && typeof state.lab === 'number') { stamp = state.lab; return; }
      stamp += 1;
      try { root.history.replaceState({ atc: stamp }, ''); } catch (e) { /* no history: up still works */ }
    }
    function goBack() {
      var state = root.history.state;
      if (state && typeof state.lab === 'number' && state.lab > first) root.history.back();
      else if (up) root.location.hash = up;
    }

    // --- the title of a section's page follows its heading, which a view may change (the inbox counts what is new) ---
    var titleWatch = null;
    function followHeading(level) {
      if (titleWatch) { titleWatch.disconnect(); titleWatch = null; }
      var heading = main.querySelector('.page-head h1');
      if (!heading) return;
      function copy() { U.setText(title, heading.textContent.trim()); pageTitle = heading.textContent.trim(); showTitle(); }
      copy();
      if (level === 'top' && root.MutationObserver) {
        titleWatch = new root.MutationObserver(copy);
        titleWatch.observe(heading, { childList: true, characterData: true, subtree: true });
      }
    }

    var cleanup = null, renderedHash = root.location.hash;
    function render() {
      if (main.atcSettingsSection && root.location.hash.split('?')[0] === renderedHash.split('?')[0]) {
        main.atcSettingsSection(new URLSearchParams(root.location.hash.split('?')[1] || '').get('section'));
        renderedHash = root.location.hash;
        return;
      }
      if (main.atcBeforeLeave && !main.atcBeforeLeave()) {
        return;
      }
      renderedHash = root.location.hash;
      if (cleanup) { try { cleanup(); } catch (e) { /* a view that cannot stop is gone anyway */ } cleanup = null; }
      U.clear(main);
      stampEntry();
      var raw = root.location.hash.replace(/^#\/?/, '');
      var at = raw.indexOf('?');
      var path = (at >= 0 ? raw.slice(0, at) : raw).replace(/\/+$/, '');
      var query = parseQuery(at >= 0 ? raw.slice(at + 1) : '');
      var found = null, match = null;
      // The prototypes of proposals 0016 and 0017, behind the design flag: their routes come first.
      var design = root.LabDesign && root.LabDesign.on();
      var d17 = root.LabDesign17 && root.LabDesign17.on();
      document.body.classList.toggle('design-0016', !!design);
      document.body.classList.toggle('design-0017', !!d17);
      var routes = design ? root.LabDesign.routes().concat(ROUTES) : ROUTES;
      if (d17) routes = root.LabDesign17.routes().concat(routes);
      routes.some(function (r) {
        var m = r.re.exec(path);
        if (m) { found = r; match = m; return true; }
        return false;
      });
      var name = found ? found.nav : '';
      Object.keys(navLinks).forEach(function (k) { navLinks[k].classList.toggle('active', k === name); });
      Object.keys(tabLinks).forEach(function (k) {
        var on = k === name || (k === 'more' && !!name && !tabLinks[name]);
        tabLinks[k].classList.toggle('active', on);
        if (on && k !== 'more') tabLinks[k].setAttribute('aria-current', 'page'); else tabLinks[k].removeAttribute('aria-current');
      });
      up = found && found.up ? (typeof found.up === 'function' ? found.up(decodeParts(match)) : found.up) : null;
      var level = found && !found.up ? 'top' : 'below';
      main.setAttribute('data-level', level);
      document.body.classList.toggle('has-up', !!up);
      document.body.classList.toggle('immersive', !!(found && found.immersive));
      main.classList.toggle('wide', !!(found && found.wide));
      title.textContent = found ? (found.title || '') : 'Not found';
      enter();
      if (!found) {
        main.appendChild(h('div', { class: 'page-head' }, h('h1', { text: 'Not found' })));
        main.appendChild(h('p', null, 'There is no such page. ', UI.link('#/', 'Back to the sessions')));
        followHeading('top');
        return;
      }
      try {
        var stop = found.view(main, decodeParts(match), query);
        cleanup = typeof stop === 'function' ? stop : null;
      } catch (e) {
        main.appendChild(UI.errorBox(e));
      }
      if (level === 'top') followHeading(level); else { pageTitle = found.title || 'CodeATC'; showTitle(); }
      root.scrollTo(0, 0);
    }
    // enter plays the short fade of a page that opens; a live refresh of the same page does not.
    function enter() {
      main.classList.remove('entering');
      void main.offsetWidth; // restart the animation
      main.classList.add('entering');
    }
    main.addEventListener('animationend', function () { main.classList.remove('entering'); });

    // parseQuery reads the query of the hash (#/inbox?project=x&unread=1), which a view's filters live in.
    function parseQuery(text) {
      var out = {};
      text.split('&').forEach(function (pair) {
        if (!pair) return;
        var eq = pair.indexOf('=');
        var k = eq >= 0 ? pair.slice(0, eq) : pair, v = eq >= 0 ? pair.slice(eq + 1) : '';
        try { out[decodeURIComponent(k)] = decodeURIComponent(v.replace(/\+/g, ' ')); } catch (e) { /* a broken pair is left out */ }
      });
      return out;
    }
    function decodeParts(m) {
      var out = m.slice();
      for (var i = 1; i < out.length; i++) out[i] = decodeURIComponent(out[i]);
      return out;
    }

    var first = root.history.state && typeof root.history.state.lab === 'number' ? root.history.state.lab : 1;
    stamp = first - 1;
    root.addEventListener('hashchange', render);
    render();
    watchScroll();
    watchKeyboard();
    registerWorker();
  }

  // watchScroll gives the top bar its shadow once the page has scrolled under it.
  function watchScroll() {
    var bar = document.querySelector('.topbar');
    var frame = 0;
    function update() { frame = 0; bar.classList.toggle('scrolled', (root.scrollY || 0) > 4); }
    root.addEventListener('scroll', function () { if (!frame) frame = root.requestAnimationFrame(update); }, { passive: true });
    update();
  }

  // watchKeyboard marks the page while a phone's keyboard is up, which hides the tab bar: a field has the focus and the
  // visible height has shrunk (Chrome shrinks the window under interactive-widget=resizes-content, Safari only the
  // visual viewport). A browser that reports neither hides the bar while a field has the focus.
  function watchKeyboard() {
    var vv = root.visualViewport;
    var tallest = 0, width = 0;
    function typing() {
      var el = document.activeElement;
      if (!el || el === document.body) return false;
      if (el.isContentEditable) return true;
      if (el.tagName === 'TEXTAREA') return !el.readOnly;
      if (el.tagName !== 'INPUT' || el.readOnly) return false;
      return !/^(checkbox|radio|button|submit|reset|file|range|color|image|hidden)$/.test(el.type);
    }
    function update() {
      var height = Math.min(root.innerHeight, vv ? vv.height : root.innerHeight);
      if (root.innerWidth !== width) { width = root.innerWidth; tallest = 0; }
      var editing = typing();
      if (!editing || !tallest) tallest = Math.max(tallest, height);
      document.body.classList.toggle('kb-open', editing && (!vv || tallest - height > 120));
    }
    function soon() { root.setTimeout(update, 0); }
    document.addEventListener('focusin', soon);
    document.addEventListener('focusout', soon);
    root.addEventListener('resize', update);
    if (vv) vv.addEventListener('resize', update);
    update();
  }

  // registerWorker installs the service worker (/sw.js), which makes the console installable and shows a page of its
  // own when the console cannot be reached. The console works the same without it.
  function registerWorker() {
    var nav = root.navigator;
    if (!nav.serviceWorker || !root.isSecureContext) return;
    function register() { nav.serviceWorker.register('/sw.js', { scope: '/', updateViaCache: 'none' }).catch(function () { /* not installable */ }); }
    if (document.readyState === 'complete') register(); else root.addEventListener('load', register);
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start); else start();
})(window);
