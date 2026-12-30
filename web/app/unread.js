// The inbox's unread count outside the page (console-api.md, "Web UI"; notifications.md, "The unread count outside the
// page"): the tab's title, a dot on the favicon and the installed app's badge, while the owner's unread_badge setting is
// on. The page tells the service worker each count it reads, so the worker can close its alerts once all is read.
(function (root) {
  'use strict';
  var FAVICON = '/ui/brand/favicon.svg';

  // count is a count the page can show: a whole number from 0.
  function count(n) { return typeof n === 'number' && isFinite(n) && n > 0 ? Math.floor(n) : 0; }

  // title is the document's title of a page whose own title is page, with the unread count before it.
  function title(page, n) {
    n = count(n);
    return (n ? '(' + n + ') ' : '') + (page || 'CodeATC') + ' · CodeATC';
  }

  // dotText is what the favicon's dot says: the count, 9+ past 9.
  function dotText(n) { n = count(n); return n > 9 ? '9+' : String(n); }

  // faviconSVG puts the dot with the count in the top-right corner of the mark's SVG (a 64 by 64 viewBox).
  function faviconSVG(svg, n) {
    var text = dotText(n);
    var dot = '<circle cx="43" cy="21" r="21" fill="#c42b2b"/>' +
      '<text x="43" y="21" dy="0.35em" text-anchor="middle" font-family="system-ui,-apple-system,Segoe UI,sans-serif" ' +
      'font-weight="700" font-size="' + (text.length > 1 ? 25 : 30) + '" fill="#ffffff">' + text + '</text>';
    var end = svg.lastIndexOf('</svg>');
    return end < 0 ? svg : svg.slice(0, end) + dot + svg.slice(end);
  }

  function dataURL(svg) { return 'data:image/svg+xml,' + encodeURIComponent(svg); }

  // --- the page's side ---

  var links = null, mark = null, wanted = 0;

  // iconLinks are the page's icon links, with what they held, so a count of 0 gives them back.
  function iconLinks() {
    if (!links) {
      links = Array.prototype.slice.call(root.document.querySelectorAll('link[rel~="icon"]')).map(function (node) {
        return { node: node, href: node.getAttribute('href'), type: node.getAttribute('type'), sizes: node.getAttribute('sizes') };
      });
    }
    return links;
  }
  function restore(l, name) { if (l[name] === null) l.node.removeAttribute(name); else l.node.setAttribute(name, l[name]); }

  function loadMark() {
    if (!mark) {
      mark = root.fetch(FAVICON, { credentials: 'same-origin' }).then(function (res) {
        if (!res.ok) throw new Error('favicon ' + res.status);
        return res.text();
      });
      mark.catch(function () { mark = null; });
    }
    return mark;
  }

  function favicon(n) {
    wanted = n;
    if (!n) {
      iconLinks().forEach(function (l) { restore(l, 'href'); restore(l, 'type'); restore(l, 'sizes'); });
      return;
    }
    loadMark().then(function (svg) {
      if (wanted !== n) return;
      var url = dataURL(faviconSVG(svg, n));
      iconLinks().forEach(function (l) {
        l.node.setAttribute('href', url);
        l.node.setAttribute('type', 'image/svg+xml');
        l.node.removeAttribute('sizes');
      });
    }, function () { /* the plain favicon stays */ });
  }

  // appBadge sets the installed app's badge where the browser has the Badging API; a refusal changes nothing. It sets
  // the badge on every read, since the service worker sets it from pushes too, so the page's last value may be stale.
  function appBadge(n) {
    var nav = root.navigator;
    try {
      var done = n ? (nav.setAppBadge ? nav.setAppBadge(n) : null) : (nav.clearAppBadge ? nav.clearAppBadge() : null);
      if (done && done.catch) done.catch(function () { /* not installed, or not allowed */ });
    } catch (e) { /* the same */ }
  }

  // tellWorker gives the service worker the count and since, the time the read of it began; at 0 the worker closes its
  // inbox alerts shown before since, whatever the setting.
  function tellWorker(n, since) {
    var sw = root.navigator.serviceWorker;
    if (sw && sw.controller) sw.controller.postMessage({ type: 'unread', count: n, since: since });
  }

  // show applies the unread count read from since: the favicon and the app badge while enabled (cleared while not), and
  // answers the count the title shows.
  function show(unread, enabled, since) {
    var n = enabled ? count(unread) : 0;
    favicon(n);
    appBadge(n);
    tellWorker(count(unread), since);
    return n;
  }

  root.LabUnread = { title: title, dotText: dotText, faviconSVG: faviconSVG, dataURL: dataURL, show: show };
})(window);
