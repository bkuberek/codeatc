// Owner notification setup. Saved transport credentials are write-only.
(function (root) {
  'use strict';
  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, h = U.h;
  var path = '/v1/notifications', deviceKey = 'codeatc-notification-device';
  var kinds = [['message', 'Inbox messages'], ['request', 'Owner requests'], ['approval', 'Launch approvals'], ['notice', 'Operational notices (project opt-in)']];
  function call(method, suffix, body) { return API.notificationRequest(method, suffix, body); }
  function button(text, fn) { return UI.action('button', { type: 'button', class: 'btn small', text: text, onclick: fn }); }
  function field(label, input) { return h('label', { class: 'field' }, h('span', { text: label }), input); }
  function check(label, value) { var input = h('input', { type: 'checkbox', checked: !!value }); var node = field(label, input); node.classList.add('check'); return { input: input, node: node }; }
  function select(values, value) { return h('select', null, values.map(function (v) { return h('option', { value: v[0], text: v[1], selected: value === v[0] }); })); }
  function action(promise, load) { return promise.then(function (r) { if (load) load(); return r; }, function (e) { UI.toast(UI.messageOf(e), 'error'); }); }
  function render(host, scope, opts) {
    var content = h('div', { class: 'notification-content' }, UI.loading());
    var box = scope ? UI.panel('Notifications', h('div', null,
      h('p', { class: 'help', text: opts && opts.help || 'Choose which project alerts override global notification defaults.' }), content))
      : h('section', { class: 'notifications', 'aria-label': 'Notifications' });
    if (scope) {
      box.classList.add('notifications', 'project-notifications');
      function keepProjectDraft(e) {
        if (e.key === 'Enter' && e.target.tagName === 'INPUT') e.preventDefault();
      }
      content.addEventListener('keydown', keepProjectDraft);
      content.addEventListener('keypress', keepProjectDraft);
    }
    host.appendChild(box);
    function load() { return call('GET', '').then(function (state) {
      if (scope) { U.clear(content); content.appendChild(ruleForm(scope, state, load)); return; }
      U.clear(box); box.appendChild(h('h2', { text: 'Notifications' }));
      box.appendChild(h('p', { class: 'note', text: 'Alerts can arrive while signed out or off the private network. Opening the console still requires access and sign-in. Provider acceptance does not prove display or reading.' }));
      if (state.key_unavailable) {
        box.appendChild(h('p', { class: 'note', role: 'alert', text: 'key_unavailable: Notifications are disabled. Restore the separate keyring backup, or reset to discard saved credentials, devices, rules, and pending deliveries.' }));
        box.appendChild(button('Reset notifications', function () { if (root.confirm('Discard all notification credentials, devices, rules, and pending deliveries? This cannot be undone.')) action(call('POST', '/reset', { confirm: true }), load); }));
        box.appendChild(logPanel(state)); return;
      }
      if (!state.links_available) box.appendChild(h('p', { class: 'note', text: 'Links are unavailable until canonical HTTPS ATC_TOWER_BASE_URL is configured. You can send alerts without links.' }));
      box.appendChild(h('p', { text: state.pending + ' pending · ' + state.failed + ' failed deliveries' }));
      box.appendChild(UI.panel('Destinations', h('div', null,
        h('p', { class: 'note', text: 'Choose one primary destination. Enable fan-out explicitly to send to additional destinations. Credentials stay hidden after saving; blank replacement fields keep saved values.' }),
        (state.destinations || []).map(function (d) { return destination(d, state, load); }),
        button('Add destination', function () { editor(null, state, box, load); }))));
      box.appendChild(devices(state, load));
      box.appendChild(UI.panel('Default triggers, batching, and quiet hours', ruleForm('global', state, load)));
      box.appendChild(UI.panel('Inbox without a project', ruleForm('unprojected', state, load)));
      box.appendChild(logPanel(state));
    }, function (e) { var target = scope ? content : box; U.clear(target); target.appendChild(UI.errorBox(e)); }); }
    box.atcReady = load(); return box;
  }
  function destination(d, state, load) {
    var last = (state.last_results || {})[d.id];
    var enabled = check('Enabled', d.enabled);
    enabled.input.addEventListener('change', function () { var value = Object.assign({}, d, { enabled: enabled.input.checked }); delete value.id; delete value.created_at; delete value.updated_at; delete value.last_sent_at; delete value.last_test_at; action(call('PUT', '/destinations/' + encodeURIComponent(d.id), value), load); });
    return h('article', { class: 'notification-destination' }, h('h3', { text: d.label }), h('p', { class: 'sub', text: d.provider + ' · credentials configured' + (d.primary ? ' · primary' : '') + (d.fanout ? ' · fan-out' : '') }), enabled.node, last ? h('p', { class: 'sub', text: 'Last result: ' + last.status + ' · ' + U.clock(last.time) + (last.error_code ? ' · ' + last.error_code : '') }) : null,
      h('p', { class: 'note', text: 'Sent to ' + d.provider + ': ' + (d.private_alert ? 'A message is waiting in CodeATC' : 'example · reviewer · request · Review the deployment plan') + (d.include_link ? ' + console link' : ' (no link)') }),
      h('div', { class: 'btn-row' }, button('Edit', function () { editor(d, state, null, load); }), button('Test', function () {
        action(call('POST', '/destinations/' + encodeURIComponent(d.id) + '/test', {})).then(function (r) { if (r) { UI.toast(r.status === 'accepted' ? 'Test accepted by provider.' : 'Test failed: ' + r.result.error_code, r.status === 'accepted' ? '' : 'error'); load(); } });
      }), button('Delete', function () { action(call('DELETE', '/destinations/' + encodeURIComponent(d.id)), load); })));
  }
  function editor(d, state, host, load) {
    d = d || {}; var name = h('input', { type: 'text', maxlength: '80', value: d.label || '', required: true, 'aria-label': 'Destination label' });
    var provider = select([['ntfy', 'ntfy'], ['discord', 'Discord webhook'], ['telegram', 'Telegram bot'], ['google_chat', 'Google Chat webhook'], ['slack', 'Slack incoming webhook'], ['pushover', 'Pushover'], ['gotify', 'Gotify'], ['matrix', 'Matrix room'], ['email', 'Email (SMTP STARTTLS)'], ['webhook', 'Signed JSON webhook'], ['webpush', 'Web Push device']], d.provider || 'ntfy');
    if (d.id) provider.disabled = true;
    var url = h('input', { type: 'password', autocomplete: 'new-password', 'aria-label': 'Destination URL', placeholder: d.id ? 'Leave blank to keep saved URL' : 'https://…' });
    var token = h('input', { type: 'password', autocomplete: 'new-password', 'aria-label': 'Access token' });
    var chat = h('input', { type: 'password', autocomplete: 'new-password', 'aria-label': 'Telegram chat ID' });
    var signing = h('input', { type: 'password', autocomplete: 'new-password', 'aria-label': 'Signing secret' });
    var extra = {};
    [['user_key', 'Pushover user / group key'], ['room_id', 'Matrix room ID'], ['username', 'SMTP username'], ['password', 'SMTP app password'], ['from', 'Sender mailbox'], ['to', 'Recipient mailbox']].forEach(function (v) { extra[v[0]] = { input: h('input', { type: 'password', autocomplete: 'new-password', 'aria-label': v[1] }), label: v[1] }; });
    var enabled = check('Enabled', d.enabled), primary = check('Primary destination', d.primary), fanout = check('Also send here (fan-out)', d.fanout), privateAlert = check('Private alert', d.private_alert), link = check('Include console link', d.id ? d.include_link : false), privateNetwork = check('Allow this host and port on a private network', d.allow_private);
    var privateHostConfirmed = false;
    url.addEventListener('input', function () { privateNetwork.input.checked = false; privateHostConfirmed = false; });
    privateNetwork.input.addEventListener('change', function () { privateHostConfirmed = privateNetwork.input.checked; });
    var sample = h('p', { class: 'note', role: 'status' }), hint = h('p', { class: 'note' });
    function update() { var p = provider.value; sample.textContent = 'Sent to ' + p + ': ' + (privateAlert.input.checked ? 'A message is waiting in CodeATC' : 'example · reviewer · request · Review the deployment plan (at most 240 characters)') + (link.input.checked ? ' + console link' : ' (no link)');
      hint.textContent = { pushover: 'Register a Pushover application and supply its API token and your user or group key. A receiving Pushover client is required.', gotify: 'Create an application in your Gotify server. Supply the server base URL and application token; receiving clients must reach that server.', matrix: 'Supply the homeserver base URL, room ID (not alias), and access token of an account already joined to a dedicated unencrypted room. Encrypted rooms are unsupported. Source markdown is sent literally.', email: 'Supply smtp://host:port (default 587), SMTP username, app password, sender and one recipient mailbox. The relay must support STARTTLS with a trusted certificate and AUTH PLAIN. Never supply your account password.', ntfy: 'Supply the topic URL and optional access token. Protected topics are recommended. Self-hosted mobile clients must reach their server; iOS origin fetch may fail off-network.', discord: 'Create a channel incoming webhook; no bot registration is needed.', telegram: 'Reuse or create a bot, send /start, and supply the bot token and chat ID.', google_chat: 'Requires a space webhook in an eligible Google Workspace account.', slack: 'Requires an app with incoming webhooks enabled.', webhook: 'Supply your HTTPS endpoint and a signing secret of at least 32 characters. Verify HMAC-SHA256 and timestamp within five minutes; deduplicate delivery IDs for 24 hours.', webpush: 'Register from Enable on this device. Use this form to change delivery policy.' }[p];
      url.placeholder = p === 'email' ? 'smtp://smtp.example.com:587' : (d.id ? 'Leave blank to keep saved URL' : 'https://…'); url.parentNode.hidden = p === 'telegram' || p === 'webpush' || p === 'pushover'; token.parentNode.hidden = ['telegram', 'ntfy', 'webhook', 'pushover', 'gotify', 'matrix'].indexOf(p) < 0; chat.parentNode.hidden = p !== 'telegram'; signing.parentNode.hidden = p !== 'webhook'; privateNetwork.node.hidden = ['ntfy', 'webhook', 'gotify', 'matrix', 'email'].indexOf(p) < 0; Object.keys(extra).forEach(function (key) { extra[key].input.parentNode.hidden = key === 'user_key' ? p !== 'pushover' : key === 'room_id' ? p !== 'matrix' : p !== 'email'; }); }
    var saveButton = h('button', { type: 'submit', class: 'btn primary', text: 'Save destination' });
    var form = h('form', { class: 'settings-form notification-editor' }, field('Label', name), field('Channel', provider), hint, field('Destination URL (secret)', url), field('Access / bot token (replacement)', token), field('Telegram chat ID (replacement)', chat), field('Webhook signing secret (replacement)', signing), Object.keys(extra).map(function (key) { return field(extra[key].label + ' (replacement)', extra[key].input); }), enabled.node, primary.node, fanout.node, privateAlert.node, link.node, h('p', { class: 'note', text: 'Including a console link shares its hostname with the receiving service, including hosted chat providers.' }), privateNetwork.node, sample,
      saveButton);
    var saving = false;
    form.addEventListener('submit', function (e) { e.preventDefault(); if (saving) return; if (!d.id && provider.value === 'webpush') { UI.toast('Use Enable on this device.', 'error'); return; }
      var value = { label: name.value, provider: provider.value, enabled: enabled.input.checked, primary: primary.input.checked, fanout: fanout.input.checked, private_alert: privateAlert.input.checked, include_link: link.input.checked, allow_private: !privateNetwork.node.hidden && privateNetwork.input.checked, confirm_private_host: privateHostConfirmed, credentials: { url: url.parentNode.hidden ? '' : url.value, token: token.parentNode.hidden ? '' : token.value, chat_id: chat.parentNode.hidden ? '' : chat.value, signing_secret: signing.parentNode.hidden ? '' : signing.value } };
      Object.keys(extra).forEach(function (key) { if (!extra[key].input.parentNode.hidden) value.credentials[key] = extra[key].input.value; });
      saving = true; saveButton.disabled = true;
      action(call(d.id ? 'PUT' : 'POST', '/destinations' + (d.id ? '/' + encodeURIComponent(d.id) : ''), value)).then(function (r) { saving = false; saveButton.disabled = false; if (r) { close(); load(); } });
    });
    var close = function () { form.remove(); }; form.appendChild(button('Cancel', function () { close(); }));
    if (!host) { host = root.document.querySelector('.notifications'); }
    host.appendChild(form); provider.addEventListener('change', update); privateAlert.input.addEventListener('change', update); link.input.addEventListener('change', update); update(); name.focus();
  }
  function ruleForm(scope, state, load) {
    var own = state.rules[scope], rule = own || state.rules.global, choices = kinds.filter(function (k) { return k[0] !== 'notice' || scope !== 'global' && scope !== 'unprojected'; }).map(function (k) { return { kind: k[0], control: check(k[1], (rule.kinds || []).indexOf(k[0]) >= 0) }; });
    var destinations = (state.destinations || []).map(function (d) { return { id: d.id, control: check(d.label, (rule.destinations || []).indexOf(d.id) >= 0) }; });
    var immediate = check('Immediate requests and approvals', rule.immediate_decisions), bypass = check('Requests and approvals bypass quiet hours', rule.decision_bypass);
    var quiet = check('Enable quiet hours', rule.quiet_start), start = h('input', { type: 'time', value: rule.quiet_start || '22:00' }), end = h('input', { type: 'time', value: rule.quiet_end || '08:00' }), zone = h('input', { type: 'text', value: rule.time_zone || 'UTC', 'aria-label': 'Quiet hours time zone' });
    return h('div', { class: 'settings-form' }, scope !== 'global' ? h('p', { class: 'note notification-inheritance', role: 'status', text: own ? (scope === 'unprojected' ? 'Custom choices for inbox without a project.' : 'Custom choices for this project.') : 'Inherits global defaults.' }) : null,
      choices.map(function (c) { return c.control.node; }), h('p', { class: 'note', text: 'Collect for 15 seconds; at most one batch per minute per destination. Empty destination selection uses primary and fan-out.' }), destinations.map(function (d) { return d.control.node; }), immediate.node, quiet.node, field('Quiet start', start), field('Quiet end', end), field('IANA time zone', zone), bypass.node,
      h('div', { class: 'btn-row' }, button('Save notification choices', function () { action(call('PUT', '/rules/' + encodeURIComponent(scope), { kinds: choices.filter(function (c) { return c.control.input.checked; }).map(function (c) { return c.kind; }), destinations: destinations.filter(function (d) { return d.control.input.checked; }).map(function (d) { return d.id; }), immediate_decisions: immediate.input.checked, quiet_start: quiet.input.checked ? start.value : '', quiet_end: quiet.input.checked ? end.value : '', time_zone: zone.value, decision_bypass: bypass.input.checked }), load); }), scope !== 'global' ? button('Use global defaults', function () { action(call('PUT', '/rules/' + encodeURIComponent(scope), null), load); }) : null));
  }
  function devices(state, load) {
    var label = h('input', { type: 'text', maxlength: '80', placeholder: 'Device label', 'aria-label': 'Device label' });
    return UI.panel('Web Push devices', h('div', null, h('p', { class: 'note', text: 'Install CodeATC over trusted HTTPS, then enable from this device. On Android, choose Install in Chrome\'s menu, not Create shortcut: a shortcut\'s alerts show as Chrome. After installing, open the app, sign in if asked and enable this device again from the installed app. On iOS 16.4 or later, use the Home Screen app. Subscriptions survive sign-out. Push service sees routing metadata; alert content is encrypted.' }),
      field('This device', label), button('Enable on this device', function () { if (!root.Notification || !root.navigator.serviceWorker || !root.PushManager) { UI.toast('Web Push is unavailable in this browser.', 'error'); return; }
        // Permission request stays directly inside the user gesture.
        action(root.Notification.requestPermission().then(function (permission) { if (permission !== 'granted') throw new Error('Notification permission was not granted.'); return call('POST', '/devices/prepare', {}).then(function (prepared) { state.vapid_public_key = prepared.vapid_public_key; return root.navigator.serviceWorker.ready; }); }).then(function (registration) {
          return registration.pushManager.getSubscription().then(function (subscription) { if (subscription) return subscription; var b = state.vapid_public_key.replace(/-/g, '+').replace(/_/g, '/'); var raw = root.atob(b), key = Uint8Array.from(raw, function (c) { return c.charCodeAt(0); }); return registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key }); });
        }).then(function (subscription) { return call('POST', '/devices', { label: label.value.trim() || 'This device', subscription: subscription.toJSON() }); }).then(function (d) { root.localStorage.setItem(deviceKey, d.id); load(); }));
      }), button('Stop on this device', function () { action(stopDevice(), load); }),
      h('div', { class: 'notification-devices' }, (state.devices || []).length ? state.devices.map(function (d) { return h('article', { class: 'notification-device' }, h('strong', { text: d.label }), h('p', { class: 'sub', text: 'Registered ' + U.clock(d.created_at) }), button('Revoke device', function () { action(call('DELETE', '/devices/' + encodeURIComponent(d.id)), load); })); }) : h('p', { text: 'No devices registered.' }))));
  }
  function stopDevice() { var id = root.localStorage.getItem(deviceKey); return (id ? call('DELETE', '/devices/' + encodeURIComponent(id)) : Promise.resolve()).then(function () { root.localStorage.removeItem(deviceKey); if (!root.navigator.serviceWorker) return; return root.navigator.serviceWorker.getRegistration().then(function (registration) { if (registration) return registration.pushManager.getSubscription().then(function (s) { if (s) return s.unsubscribe(); }); }); }); }
  function logPanel(state) {
    var status = select([['', 'All results']].concat(['held', 'skipped_seen', 'accepted', 'retrying', 'failed', 'expired'].map(function (s) { return [s, s]; })), ''), kind = select([['', 'All kinds']].concat(kinds), ''), destination = select([['', 'All destinations']].concat((state.destinations || []).map(function (d) { return [d.id, d.label]; })), '');
    var rows = h('div'); function load() { call('GET', '/log' + U.query({ status: status.value, kind: kind.value, destination: destination.value })).then(function (r) { U.clear(rows); rows.appendChild(UI.table([{ label: 'When', cell: function (e) { return U.clock(e.time); } }, { label: 'Destination', cell: function (e) { return e.destination_label; } }, { label: 'Kind', cell: function (e) { return e.kind; } }, { label: 'Result', cell: function (e) { return e.status; } }, { label: 'Attempts', cell: function (e) { return String(e.attempts); } }, { label: 'Code', cell: function (e) { return e.error_code || String(e.http_status || ''); } }], r.entries, { empty: 'No deliveries yet.' })); }, function (e) { UI.toast(UI.messageOf(e), 'error'); }); }
    [status, kind, destination].forEach(function (s) { s.addEventListener('change', load); }); load(); return UI.panel('Delivery log (30 days, metadata only)', h('div', null, h('div', { class: 'btn-row' }, field('Result', status), field('Kind', kind), field('Destination', destination)), rows));
  }
  function ruleSummary(state, scope) {
    return state.rules && state.rules[scope] ? 'custom' : 'global defaults';
  }
  // summary is a project's notification rules in a few words: a link to its Settings section, or with plain the words
  // alone, for a place that is a link already.
  function summary(scope, plain) {
    var link = plain ? h('span', { class: 'notification-summary', text: 'Loading…' })
      : UI.link('#/projects/' + encodeURIComponent(scope) + '/settings?section=notifications', 'Loading…', 'notification-summary');
    call('GET', '').then(function (state) { link.textContent = ruleSummary(state, scope); }, function () { link.textContent = 'unavailable'; });
    return link;
  }

  // Acknowledge only after insertion, foreground visibility, and actual viewport intersection. One watch per card: a
  // redraw replaces the card's watch, and a watch whose card has left the page is released (console-api.md, "Leaving a page").
  var acknowledged = new Set(), watching = new Map();
  function observeAttention(node, kind, id) {
    var key = kind + '/' + id;
    if (watching.has(key)) watching.get(key)();
    if (!root.IntersectionObserver || acknowledged.has(key)) return;
    var target = node.querySelector('header') || node;
    var observer = new root.IntersectionObserver(function (entries) { entries.forEach(function (entry) { if (entry.isIntersecting) seen(); }); }, { threshold: 0.5 });
    function release() {
      observer.disconnect(); root.document.removeEventListener('visibilitychange', seen);
      if (watching.get(key) === release) watching.delete(key);
    }
    function seen() {
      if (!target.isConnected) { release(); return; }
      if (root.document.visibilityState !== 'visible') return;
      var rect = target.getBoundingClientRect();
      if (rect.bottom <= 0 || rect.top >= root.innerHeight) return;
      release();
      call('POST', '/attention/' + kind + '/' + encodeURIComponent(id), {}).then(function () { if (acknowledged.size > 1000) acknowledged.clear(); acknowledged.add(key); }).catch(function () {});
    }
    watching.set(key, release);
    root.document.addEventListener('visibilitychange', seen); observer.observe(target);
  }
  root.LabNotifications = { render: render, summary: summary, ruleSummary: ruleSummary, stopDevice: stopDevice, observeAttention: observeAttention };
})(window);
