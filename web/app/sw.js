// The service worker of the web UI (console-api.md, "Web UI"): what makes the console installable as an app, and the
// page it shows when the phone cannot reach the console. It keeps the static shell only: the scripts, styles and
// icons under /ui/, network first, so a release takes effect on the next load and the cache serves only when the
// network fails. It caches nothing of the API, the event streams, the attachments, the terminal's socket or a page:
// pages go to the network, and only a failure becomes the offline page. Its one call of the API is the owner's answer
// from an alert's Approve or Deny button (notifications.md, "Answering from an alert"). The console serves this file
// at /sw.js with the build's ID in place of the mark below, so each build has a cache of its own and removes the ones
// before it, and the access provider's name in place of the other, which picks what the offline page asks the owner
// to check.
'use strict';

var BUILD = '__LAB_BUILD__';
var ACCESS = '__LAB_ACCESS__';
var PREFIX = 'lab-shell-';
var CACHE = PREFIX + BUILD;

// What the offline page needs, fetched when the worker installs.
var SHELL = [
  '/ui/usage/usage.css', '/ui/app/app.css', '/ui/brand/favicon.svg',
  '/ui/brand/icon-192.png', '/ui/brand/icon-512.png', '/ui/brand/icon-maskable-192.png', '/ui/brand/icon-maskable-512.png',
];

// The static files: a plain file name below the UI's own directories, with no query. Nothing else is cached.
var STATIC = /^\/ui\/(app|brand|usage|vendor\/xterm|vendor\/uplot)\/[A-Za-z0-9][A-Za-z0-9._-]*$/;

var OFFLINE_PAGE = '<!doctype html>\n<html lang="en"><head><meta charset="utf-8">' +
  '<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">' +
  '<meta name="color-scheme" content="light dark"><title>Offline · CodeATC</title>' +
  '<link rel="stylesheet" href="/ui/usage/usage.css"><link rel="stylesheet" href="/ui/app/app.css"></head>' +
  '<body class="offline-page"><main class="offline">' +
  '<img class="offline-logo" src="/ui/brand/favicon.svg" alt="" width="72" height="72">' +
  '<h1>CodeATC is out of reach</h1>' +
  '<p>The phone could not reach the console, or the console did not answer. ' +
  (ACCESS === 'tailscale' ? 'Check that Tailscale is on, then try again.' : 'Check that the console is running on this machine, then try again.') +
  '</p>' +
  '<a class="btn primary" href="">Try again</a>' +
  '</main></body></html>\n';

function offline() {
  return new Response(OFFLINE_PAGE, {
    status: 503,
    headers: {
      'Content-Type': 'text/html; charset=utf-8',
      'Cache-Control': 'no-store',
      'Content-Security-Policy': "default-src 'none'; style-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
    },
  });
}

self.addEventListener('install', function (event) {
  // A file that cannot be fetched now (a lapsed session, say) is left out: the worker installs anyway.
  event.waitUntil(caches.open(CACHE).then(function (cache) {
    return Promise.all(SHELL.map(function (url) {
      return fetch(url, { credentials: 'same-origin', cache: 'no-store' }).then(function (res) {
        if (res.ok) return cache.put(url, res);
        return null;
      }, function () { return null; });
    }));
  }).then(function () { return self.skipWaiting(); }));
});

self.addEventListener('activate', function (event) {
  event.waitUntil(caches.keys().then(function (keys) {
    return Promise.all(keys.filter(function (k) { return k.indexOf(PREFIX) === 0 && k !== CACHE; }).map(function (k) { return caches.delete(k); }));
  }).then(function () { return self.clients.claim(); }));
});

// A page is the network's answer; when there is none, or the console's proxy says the console is down, the offline
// page. A redirect (to sign in) passes through as it came.
function page(request) {
  return fetch(request).then(function (res) {
    return res.status === 502 || res.status === 503 || res.status === 504 ? offline() : res;
  }, offline);
}

// A static file comes from the network and is kept; when the network fails, the kept copy answers.
function shell(request) {
  return fetch(request).then(function (res) {
    if (res.ok && res.type === 'basic') {
      var copy = res.clone();
      caches.open(CACHE).then(function (cache) { return cache.put(request, copy); });
    }
    return res;
  }, function (err) {
    return caches.match(request, { cacheName: CACHE }).then(function (hit) {
      if (hit) return hit;
      throw err;
    });
  });
}

self.addEventListener('fetch', function (event) {
  var request = event.request;
  if (request.method !== 'GET') return;
  var url = new URL(request.url);
  if (url.origin !== self.location.origin) return;
  if (request.mode === 'navigate') {
    // A file of a message opened in a tab, or any other route of the API, goes to the network untouched.
    if (url.pathname.indexOf('/v1/') !== 0) event.respondWith(page(request));
    return;
  }
  if (url.search || !STATIC.test(url.pathname)) return;
  event.respondWith(shell(request));
});

// Push payloads are self-contained; receiving an alert never calls the private API.
self.addEventListener('push', function (event) {
  var data;
  try { data = event.data.json(); } catch (e) { return; }
  if (!data || typeof data.body !== 'string' || typeof data.id !== 'string') return;
  var body = Array.from(data.body).slice(0, 240).join('');
  // An alert whose buttons answer an approval or a request opens the Approvals page when tapped.
  var answer = alertAnswer(data.answer);
  var actions = answerActions(answer, maxActions());
  var route = safeNotificationURL(data.url || (answer ? '/#/approvals' : ''));
  var options = {
    body: body, tag: data.id, icon: '/ui/brand/icon-192.png', badge: '/ui/brand/badge-96.png',
    data: { url: route, inbox: data.inbox === true, shown: Date.now(), answer: actions.length ? answer : null, body: body },
  };
  if (actions.length) options.actions = actions;
  var shown = self.registration.showNotification('CodeATC', options);
  // The payload carries the inbox's unread count while the owner's unread_badge setting is on (notifications.md,
  // "The unread count outside the page"), so the app's icon follows new alerts while the app is closed.
  var unread = data.unread;
  event.waitUntil(typeof unread === 'number' ? shown.then(function () { return appBadge(unread); }) : shown);
});

// alertAnswer is the approval or owner request a payload's buttons answer (notifications.md, "Answering from an
// alert"): its kind and ID, or null for anything else.
function alertAnswer(raw) {
  if (!raw || (raw.kind !== 'approval' && raw.kind !== 'request') || typeof raw.id !== 'string' || !/^[0-9A-Za-z]{1,64}$/.test(raw.id)) return null;
  return { kind: raw.kind, id: raw.id };
}

// maxActions is how many buttons this browser shows on an alert: Notification.maxActions, or 0 where it is missing.
function maxActions() {
  var N = self.Notification;
  return N && typeof N.maxActions === 'number' && isFinite(N.maxActions) ? N.maxActions : 0;
}

// answerActions are an alert's buttons: Approve and Deny for an answer, where the browser shows at least two;
// otherwise none, and tapping the alert opens it.
function answerActions(answer, max) {
  if (!answer || !(max >= 2)) return [];
  return [{ action: 'approve', title: 'Approve' }, { action: 'deny', title: 'Deny' }];
}

// answerCall is the owner route a button posts to, the same the Approvals page uses, with the alert as its source.
function answerCall(answer, action) {
  var id = encodeURIComponent(answer.id);
  if (answer.kind === 'approval') return { path: '/v1/approvals/' + id + '/' + action, body: { source: 'notification' } };
  return { path: '/v1/requests/' + id + '/answer', body: { choice: action, source: 'notification' } };
}

// answerOutcome is the line of the alert that replaces the answered one: the decision, or why nothing was answered.
// res is {ok, status, body} of the console's answer, or null when the console could not be reached.
function answerOutcome(action, res) {
  if (!res) return 'Could not reach CodeATC. Tap to check.';
  if (res.ok) return action === 'approve' ? (res.status === 202 ? 'Approved, queued' : 'Approved') : 'Denied';
  var err = (res.body && res.body.error) || {};
  if (err.code === 'approval_closed' || err.code === 'request_closed' || err.code === 'not_found') return 'Already answered or expired. Nothing changed.';
  if (err.code === 'session_required') return 'Sign in to CodeATC to answer. Nothing changed.';
  var why = typeof err.message === 'string' && err.message ? Array.from(err.message).slice(0, 160).join('') : 'HTTP ' + res.status;
  return 'Not answered: ' + why;
}

// answerFromAlert posts a button's answer with the owner's session and replaces the alert with the outcome.
function answerFromAlert(tag, d, action) {
  var call = answerCall(d.answer, action);
  var controller = new AbortController();
  var timeout = setTimeout(function () { controller.abort(); }, 10000);
  return fetch(call.path, {
    signal: controller.signal,
    method: 'POST', credentials: 'same-origin', cache: 'no-store',
    headers: { 'Content-Type': 'application/json', Accept: 'application/json' }, body: JSON.stringify(call.body),
  }).then(function (r) {
    return r.text().then(function (text) {
      var body = null;
      try { body = text ? JSON.parse(text) : null; } catch (e) { body = null; }
      return { ok: r.ok, status: r.status, body: body };
    });
  }).then(null, function () { return null; }).then(function (res) {
    clearTimeout(timeout);
    var line = answerOutcome(action, res);
    var text = typeof d.body === 'string' && d.body ? line + ' · ' + d.body : line;
    return self.registration.showNotification('CodeATC', {
      body: Array.from(text).slice(0, 240).join(''), tag: tag, icon: '/ui/brand/icon-192.png', badge: '/ui/brand/badge-96.png',
      data: { url: safeNotificationURL('/#/approvals'), inbox: false, shown: Date.now(), answer: null, body: d.body },
    });
  });
}

// appBadge sets or clears the app's badge where the Badging API is; where it is missing or refuses, nothing more.
function appBadge(n) {
  var nav = self.navigator;
  if (typeof n !== 'number' || !isFinite(n) || n < 0) return Promise.resolve();
  n = Math.floor(n);
  try {
    var done = n > 0 ? (nav && nav.setAppBadge ? nav.setAppBadge(n) : null) : (nav && nav.clearAppBadge ? nav.clearAppBadge() : null);
    return Promise.resolve(done).catch(function () { /* not allowed */ });
  } catch (e) { return Promise.resolve(); }
}

// The open page tells the worker each unread count it reads, with since, the time the read began. At 0 every inbox
// alert shown before since is about something read, so the worker closes those, which also clears the dot Android
// draws on the icon while an alert is in the shade. An alert about an approval, a request or a failed session carries
// no inbox flag and stays, and so does an inbox alert shown after since.
self.addEventListener('message', function (event) {
  var data = event.data;
  if (!data || data.type !== 'unread' || data.count !== 0 || typeof data.since !== 'number' || !isFinite(data.since)) return;
  event.waitUntil(self.registration.getNotifications().then(function (list) {
    list.forEach(function (n) {
      var d = n.data || {};
      if (d.inbox === true && typeof d.shown === 'number' && d.shown <= data.since) n.close();
    });
  }));
});
function safeNotificationURL(raw) {
  try {
    var url = new URL(raw || '/', self.location.origin);
    if (url.origin === self.location.origin && url.pathname === '/' && !url.search &&
      (!url.hash || url.hash === '#/inbox' || url.hash === '#/approvals')) return url.href;
  } catch (e) { /* Fall back to the console root. */ }
  return self.location.origin + '/';
}
// A button answers the alert's approval or request where the worker runs, without opening a window; a tap on the alert
// opens its page.
self.addEventListener('notificationclick', function (event) {
  var n = event.notification;
  var d = n.data || {};
  if ((event.action === 'approve' || event.action === 'deny') && alertAnswer(d.answer)) {
    event.waitUntil(answerFromAlert(n.tag, d, event.action));
    return;
  }
  n.close();
  var url = safeNotificationURL(d.url);
  event.waitUntil(self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then(function (clients) {
    var client = clients.find(function (c) { return new URL(c.url).origin === self.location.origin; });
    if (client) return client.navigate(url).then(function (c) { return c ? c.focus() : self.clients.openWindow(url); }, function () { return self.clients.openWindow(url); });
    return self.clients.openWindow(url);
  }));
});
