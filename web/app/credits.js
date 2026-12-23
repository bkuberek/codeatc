// The Credits page (#/credits): who made CodeATC, how to sponsor the work, and the open-source projects it ships with.
// Every link leaves the console in a new tab without a referrer, so the console's own address (a private host name)
// never reaches another site; the author's link carries UTM tags instead, so a visit is still attributed.
(function (root) {
  'use strict';
  // The UI's parts are read when a page is drawn, so node --test loads this file without them.
  function h() { return root.LabUtil.h.apply(null, arguments); }

  var AUTHOR = { name: 'Bastian Kuberek', url: 'https://bkuberek.com' };
  var SPONSORS = [
    { label: 'GitHub Sponsors', url: 'https://github.com/sponsors/bkuberek' },
    { label: 'Ko-fi', url: 'https://ko-fi.com/bkuberek' },
  ];
  // The projects the console ships with, in its binaries or its pages, and their licenses.
  var BUILT_WITH = [
    ['xterm.js', 'https://xtermjs.org', 'MIT', 'the terminal in the browser'],
    ['uPlot', 'https://github.com/leeoniya/uPlot', 'MIT', 'the charts'],
    ['Inter, Space Grotesk and JetBrains Mono', 'https://fonts.google.com', 'SIL OFL 1.1', 'the type'],
    ['pgx', 'https://github.com/jackc/pgx', 'MIT', 'Postgres'],
    ['modernc.org/sqlite', 'https://gitlab.com/cznic/sqlite', 'BSD-3-Clause', 'SQLite, in pure Go'],
    ['coder/websocket', 'https://github.com/coder/websocket', 'ISC', 'the live feed and the terminals'],
    ['creack/pty', 'https://github.com/creack/pty', 'MIT', 'pseudo-terminals'],
    ['fsnotify', 'https://github.com/fsnotify/fsnotify', 'BSD-3-Clause', 'watching session files'],
    ['go-cron', 'https://github.com/netresearch/go-cron', 'MIT', 'schedules'],
    ['tmux', 'https://github.com/tmux/tmux', 'ISC', 'where every session lives'],
  ];

  // authorURL is the author's site, tagged with where in the console the visit came from.
  function authorURL(placement) {
    return AUTHOR.url + '/?utm_source=codeatc-app&utm_medium=referral&utm_campaign=codeatc-app&utm_content=' + encodeURIComponent(placement);
  }

  // out is a link that opens in a new tab and sends no referrer.
  function out(href, text, cls) {
    return h('a', { href: href, target: '_blank', rel: 'noopener noreferrer', referrerpolicy: 'no-referrer', class: cls || null, text: text });
  }

  function creditsView(host) {
    host.appendChild(h('div', { class: 'page-head' }, h('h1', { text: 'Credits' })));
    host.appendChild(root.LabUI.panel('Made by', h('div', { class: 'credits-lead' },
      h('p', null, 'CodeATC is made by ', out(authorURL('credits'), AUTHOR.name, 'credits-author'), '.'),
      h('p', { class: 'note', text: 'It is free and open source. If it helps you, sponsoring keeps it going.' }),
      h('div', { class: 'btn-row wrap' }, SPONSORS.map(function (s) { return out(s.url, s.label, 'btn sponsor'); })))));
    host.appendChild(root.LabUI.panel('Built with', root.LabUI.table([
      { label: 'Project', cls: 'main', cell: function (p) { return out(p[1], p[0]); } },
      { label: 'For', cell: function (p) { return p[3]; } },
      { label: 'License', cell: function (p) { return p[2]; } },
    ], BUILT_WITH)));
    return function () {};
  }

  var api = { creditsView: creditsView, authorURL: authorURL, SPONSORS: SPONSORS };
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  root.LabCredits = api;
})(typeof window !== 'undefined' ? window : globalThis);
