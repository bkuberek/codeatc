// The usage views of the console (metrics.md, "Console dashboard fields" and "Console charts"). LabUsage.mount(el)
// draws them into any element, so the console's UI can mount them in its own page; /usage is a page that only does
// that. Every dollar figure says "API-equivalent (estimate)". Text from the data goes in with textContent, never as
// markup: a session title holds words a person typed.
(function (root) {
  'use strict';
  var D = root.LabUsageData, C = root.LabCharts;
  var ESTIMATE = 'API-equivalent (estimate)';
  var RANGES = [['1h', '1 hour'], ['6h', '6 hours'], ['24h', '24 hours'], ['7d', '7 days'], ['30d', '30 days'], ['90d', '90 days (daily)']];
  var TABS = [['overview', 'Usage'], ['subscriptions', 'Subscriptions'], ['sessions', 'Sessions'], ['tasks', 'Per task'], ['windows', 'Subscription windows'], ['claude', 'Claude Code'], ['codex', 'Codex'], ['history', 'History'], ['fleet', 'Fleet']];

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text !== undefined && text !== null) e.textContent = text;
    return e;
  }

  // providerLabel is a provider's label in its brand's colours (usage.css, .prov): text, else the provider's own name.
  function providerLabel(provider, text) { return el('span', 'prov prov-' + provider, text || provider || ''); }

  // brandColor is a provider's brand colour from the page's tokens (usage.css), or '' for anything else.
  function brandColor(provider) {
    return provider ? getComputedStyle(document.documentElement).getPropertyValue('--' + provider).trim() : '';
  }

  function query(params) {
    var parts = [];
    Object.keys(params).forEach(function (k) {
      if (params[k] !== '' && params[k] !== null && params[k] !== undefined) parts.push(encodeURIComponent(k) + '=' + encodeURIComponent(params[k]));
    });
    return parts.join('&');
  }

  function mount(host, opts) {
    opts = opts || {};
    var base = opts.base || '';
    var state = { tab: 'overview', range: '24h', provider: '', machine: '', project: '', lane: '' };
    try { var saved = JSON.parse(root.localStorage.getItem('lab-usage') || '{}'); ['tab', 'range', 'provider', 'machine', 'project'].forEach(function (k) { if (saved[k]) state[k] = saved[k]; }); } catch (e) { /* no storage */ }
    // opts.scope ({machine} or {project}, from #/usage?machine=beta) sets that filter, clears the other and opens the
    // Usage tab, as a choice of the filters would (console-api.md, "Web UI").
    if (opts.scope && (opts.scope.machine || opts.scope.project)) {
      state.machine = opts.scope.machine || '';
      state.project = opts.scope.machine ? '' : opts.scope.project;
      state.tab = 'overview';
      state.lane = '';
    }
    var charts = [];
    var machines = [];
    var generation = 0;

    function get(path, params) {
      return root.fetch(base + path + (params ? '?' + query(params) : ''), { credentials: 'same-origin', headers: { Accept: 'application/json' } }).then(function (r) {
        if (!r.ok) return r.json().catch(function () { return {}; }).then(function (b) { throw new Error((b.error && b.error.message) || ('HTTP ' + r.status)); });
        return r.json();
      });
    }

    function save() { try { root.localStorage.setItem('lab-usage', JSON.stringify(state)); } catch (e) { /* no storage */ } }
    if (opts.scope && (opts.scope.machine || opts.scope.project)) save();

    // --- layout ---
    host.classList.add('lab-usage');
    host.textContent = '';
    var tabs = el('nav', 'usage-tabs');
    var filters = el('div', 'usage-filters');
    var content = el('div', 'usage-content');
    host.appendChild(tabs); host.appendChild(filters); host.appendChild(content);

    function renderTabs() {
      tabs.textContent = '';
      TABS.forEach(function (t) {
        var b = el('button', t[0] === state.tab ? 'tab active' : 'tab', t[1]);
        b.type = 'button';
        b.addEventListener('click', function () { state.tab = t[0]; state.lane = ''; save(); render(); });
        tabs.appendChild(b);
      });
    }

    function select(label, value, options, onChange) {
      var wrap = el('label', 'filter');
      wrap.appendChild(el('span', null, label));
      var s = document.createElement('select');
      options.forEach(function (o) { var opt = el('option', null, o[1]); opt.value = o[0]; if (o[0] === value) opt.selected = true; s.appendChild(opt); });
      s.addEventListener('change', function () { onChange(s.value); });
      wrap.appendChild(s);
      return wrap;
    }

    function renderFilters() {
      filters.textContent = '';
      filters.appendChild(select('Range', state.range, RANGES, function (v) { state.range = v; save(); render(); }));
      // The Per task ledger reads every provider and machine (metrics.md, "Spend per task"), so its tab shows only the
      // filters it applies.
      if (state.tab !== 'tasks') {
        filters.appendChild(select('Provider', state.provider, [['', 'All'], ['claude', 'Claude Code'], ['codex', 'Codex']], function (v) { state.provider = v; save(); render(); }));
        filters.appendChild(select('Machine', state.machine, [['', 'All']].concat(machines.map(function (m) { return [m.name, m.name]; })), function (v) { state.machine = v; save(); render(); }));
      }
      var project = el('label', 'filter');
      project.appendChild(el('span', null, 'Project'));
      var input = document.createElement('input');
      input.value = state.project; input.placeholder = 'all'; input.size = 14;
      input.addEventListener('change', function () { state.project = input.value.trim(); save(); render(); });
      project.appendChild(input);
      filters.appendChild(project);
      if (state.lane) {
        var clear = el('button', 'tab', 'Lane ' + state.lane.slice(-6) + ' ✕');
        clear.type = 'button';
        clear.addEventListener('click', function () { state.lane = ''; render(); });
        filters.appendChild(clear);
      }
    }

    function scope(extra) {
      var p = { range: state.range, provider: state.provider, machine: state.machine, project: state.project, lane: state.lane };
      Object.keys(extra || {}).forEach(function (k) { p[k] = extra[k]; });
      return p;
    }

    // --- pieces ---
    function note(parent, text) { parent.appendChild(el('p', 'note', text)); }
    function section(title) { var s = el('section', 'panel'); if (title) s.appendChild(el('h2', null, title)); content.appendChild(s); return s; }

    // chart fetches one or more series and draws them. spec: title, unit, requests [{metric, group, provider...}],
    // top (keep the n biggest series), estimate (a dollar figure), marks.
    function chart(parent, spec) {
      var box = el('div', 'chart');
      parent.appendChild(box);
      box.appendChild(el('div', 'chart-title', spec.title));
      var mine = generation;
      Promise.all(spec.requests.map(function (r) { return get('/v1/usage/series', scope(r)); })).then(function (responses) {
        if (mine !== generation) return;
        var merged = D.merge(responses);
        if (spec.top) merged = D.topN(merged, spec.top);
        var aligned = D.align(merged);
        var title = spec.estimate ? spec.title + ' — ' + ESTIMATE : spec.title;
        // A chart by provider draws each provider in its brand's colour.
        var byProvider = spec.requests.every(function (r) { return r.group === 'provider'; });
        var c = C.line(box, {
          title: title, xs: aligned.xs, ys: aligned.ys, labels: aligned.labels, marks: spec.marks,
          colors: byProvider ? aligned.keys.map(function (k) { return brandColor(D.providerOf(k)); }) : null,
          format: function (v) { return D.formatValue(v, spec.unit); }
        });
        charts.push(c);
        if (spec.estimate && responses[0].estimator) box.title = responses[0].estimator;
        if (responses[0].breaks && responses[0].breaks.length) {
          var shown = responses[0].breaks.slice(0, 6).map(function (b) {
            return b.machine + ' ' + (b.reason === 'dropped' ? 'dropped a rollup at ' : 'unreachable from ') + new Date(b.from).toLocaleString();
          });
          note(box, 'Breaks in the line: ' + shown.join('; '));
        }
      }).catch(function (e) { if (mine === generation) { box.appendChild(el('div', 'error', e.message)); } });
    }

    function stat(parent, label, value, sub, title) {
      var s = el('div', 'stat');
      s.appendChild(el('div', 'stat-label', label));
      s.appendChild(el('div', 'stat-value', value));
      if (sub) s.appendChild(el('div', 'stat-sub', sub));
      if (title) s.title = title;
      parent.appendChild(s);
    }

    // windowCard draws a window's card; with paceGuard (a project's budget guard is on) its bar gains the pace mark,
    // where use would be now on an even pace through the window (coordinators.md, "Budget guard").
    function windowCard(parent, w, paceGuard) {
      var card = el('div', 'limit ' + w.freshness);
      var name = el('div', 'limit-name');
      name.appendChild(providerLabel(w.provider, w.provider === 'claude' ? 'Claude' : 'Codex'));
      name.appendChild(document.createTextNode(' · '));
      name.appendChild(el('span', 'limit-subscription', w.subscription_name || 'Unattributed'));
      name.appendChild(document.createTextNode(' · ' + w.window_name.replace('_', ' ')));
      card.appendChild(name);
      var pct;
      if (w.freshness === 'expired') pct = 'unknown';
      else pct = (w.at_least ? 'at least ' : '') + D.formatValue(w.used_pct, 'pct');
      card.appendChild(el('div', 'limit-pct', pct));
      var bar = el('div', 'limit-bar');
      var fill = el('div', 'limit-fill');
      fill.style.width = (w.used_pct === null ? 0 : Math.min(w.used_pct, 100)) + '%';
      bar.appendChild(fill);
      var pace = paceGuard && w.freshness !== 'expired' ? D.paceLine(w.used_pct, w.even_pct) : '';
      if (pace) {
        var mark = el('div', 'limit-pace');
        mark.style.left = Math.min(Math.max(w.even_pct, 0), 100) + '%';
        mark.title = pace;
        bar.appendChild(mark);
      }
      card.appendChild(bar);
      var lines = [];
      if (w.freshness === 'expired') lines.push('Reset at ' + new Date(w.resets_at).toLocaleString() + ', no reading since');
      else if (w.resets_in_ms !== null) lines.push('Resets in ' + D.formatAge(w.resets_in_ms));
      if (pace) lines.push(pace);
      else if (paceGuard && w.freshness === 'expired') lines.push('No reading: pacing cannot apply');
      lines.push('Read ' + D.formatAge(w.age_ms) + ' ago on ' + w.machine + (w.plan_type ? ' · plan ' + w.plan_type : ''));
      lines.forEach(function (l) { card.appendChild(el('div', 'limit-sub', l)); });
      card.title = 'A reading is a lower bound: other machines, claude.ai and ChatGPT spend from the same window.';
      parent.appendChild(card);
    }

    function mutate(path, method, body) {
      return root.fetch(base + path, { method: method, credentials: 'same-origin', headers: { 'Content-Type': 'application/json', Accept: 'application/json' }, body: JSON.stringify(body) }).then(function (r) {
        if (!r.ok) return r.json().catch(function () { return {}; }).then(function (b) { throw new Error((b.error && b.error.message) || ('HTTP ' + r.status)); });
        return r.json();
      });
    }

    function subscriptionUsage() {
      var panel = section('Usage by subscription');
      var mine = generation;
      note(panel, 'Tokens, API-equivalent estimate, and distinct sessions over the selected range. Older usage without a subscription is unattributed.');
      get('/v1/usage/subscriptions', scope()).then(function (r) {
        if (mine !== generation) return;
        var names = {};
        (r.subscriptions || []).forEach(function (s) { names[s.id] = s.name; });
        var rows = r.usage || [];
        if (!rows.length) { note(panel, 'No usage in this range.'); return; }
        [['tokens', 'Tokens', 'tokens'], ['cost_usd', ESTIMATE, 'usd'], ['sessions', 'Sessions', 'count']].forEach(function (metric) {
          var fig = el('figure', 'subscription-chart');
          fig.appendChild(el('figcaption', null, metric[1] + ' by subscription, stacked by provider'));
          var maximum = Math.max.apply(null, ['claude', 'codex'].map(function (p) { return rows.filter(function (u) { return u.provider === p; }).reduce(function (n, u) { return n + (u[metric[0]] || 0); }, 0); }));
          ['claude', 'codex'].forEach(function (provider) {
            var values = rows.filter(function (u) { return u.provider === provider; });
            var total = values.reduce(function (n, u) { return n + (u[metric[0]] || 0); }, 0);
            var line = el('div', 'subscription-stack-row');
            line.appendChild(providerLabel(provider));
            var bar = el('div', 'subscription-stack');
            values.forEach(function (u, index) {
              var value = u[metric[0]], name = names[u.subscription_id] || 'Unattributed';
              var segment = el('span', 'subscription-segment provider-' + provider + ' shade-' + (index % 4));
              segment.style.width = (maximum ? (value || 0) / maximum * 100 : 0) + '%';
              segment.title = name + ': ' + (value === null ? 'unknown' : D.formatValue(value, metric[2]));
              segment.setAttribute('aria-label', segment.title);
              bar.appendChild(segment);
            });
            line.appendChild(bar);
            line.appendChild(el('span', 'subscription-total', metric[0] === 'cost_usd' && values.some(function (u) { return u.cost_usd === null; }) ? 'unknown' : D.formatValue(total, metric[2])));
            fig.appendChild(line);
          });
          panel.appendChild(fig);
        });
        panel.appendChild(table('Subscription totals', ['Subscription', 'Provider', 'Tokens', ESTIMATE, 'Sessions'], rows.map(function (u) {
          var label = el('span', 'subscription-legend'), index = rows.filter(function (x) { return x.provider === u.provider; }).indexOf(u);
          label.appendChild(el('span', 'subscription-key provider-' + u.provider + ' shade-' + (index % 4)));
          label.appendChild(document.createTextNode(names[u.subscription_id] || 'Unattributed'));
          return [label, providerLabel(u.provider), D.formatNumber(u.tokens), u.cost_usd === null ? 'unknown' : D.formatValue(u.cost_usd, 'usd'), D.formatNumber(u.sessions)];
        })));
        var manage = el('button', 'tab', 'Manage subscriptions'); manage.type = 'button';
        manage.addEventListener('click', function () { state.tab = 'subscriptions'; save(); render(); }); panel.appendChild(manage);
      }).catch(function (e) { panel.appendChild(el('p', 'error', e.message)); });
    }

    function subscriptionManager() {
      var panel = section('Subscriptions');
      var mine = generation;
      note(panel, 'Rename detected subscriptions, merge matching subscriptions, or split future usage by assigning a machine to a new subscription. A detected subscription shows its account\'s email until you rename it.');
      get('/v1/usage/subscriptions').then(function (r) {
        if (mine !== generation) return;
        var subs = r.subscriptions || [], assignments = r.assignments || [];
        function machineName(id) { var m = machines.find(function (m) { return m.id === id; }); return m ? m.name : id; }
        function formAction(form, label, action) {
          var button = el('button', 'tab', label); button.type = 'submit'; form.appendChild(button);
          var error = el('p', 'error'); error.setAttribute('role', 'alert'); form.appendChild(error);
          form.addEventListener('submit', function (e) { e.preventDefault(); button.disabled = true; error.textContent = ''; Promise.resolve().then(action).then(function () { render(); }).catch(function (e) { error.textContent = e.message; button.disabled = false; }); });
        }
        function field(form, label, value) {
          var wrap = el('label', 'filter', label), input = el('input'); input.value = value || ''; input.required = true; input.maxLength = 80;
          wrap.appendChild(input); form.appendChild(wrap); return input;
        }
        function picker(form, label, options) {
          var wrap = el('label', 'filter', label), input = el('select');
          options.forEach(function (o) { var opt = el('option', null, o[1]); opt.value = o[0]; input.appendChild(opt); });
          wrap.appendChild(input); form.appendChild(wrap); return input;
        }
        if (!subs.length) note(panel, 'No subscription detected yet. You can create one and assign a machine manually.');
        subs.forEach(function (sub) {
          var card = el('section', 'subscription-editor'); card.dataset.subscriptionId = sub.id;
          var memberNames = assignments.filter(function (a) { return a.subscription_id === sub.id; }).map(function (a) { return machineName(a.machine_id) + (a.manual ? ' (manual)' : ''); });
          card.appendChild(el('h3', null, sub.name + (sub.plan_type ? ' · ' + sub.plan_type : '') + (memberNames.length ? ' · ' + memberNames.join(', ') : '')));
          var emailNote = D.subscriptionEmailNote(sub);
          if (emailNote) card.appendChild(el('p', 'note subscription-email', emailNote));
          var rename = el('form', 'subscription-form'), name = field(rename, 'Subscription name', sub.name);
          formAction(rename, 'Rename', function () { return mutate('/v1/usage/subscriptions/' + sub.id, 'PATCH', { name: name.value.trim() }); }); card.appendChild(rename);
          var resetLabel = D.subscriptionResetLabel(sub);
          if (resetLabel) {
            // An empty name clears the owner's name.
            var reset = el('form', 'subscription-form subscription-reset');
            formAction(reset, resetLabel, function () { return mutate('/v1/usage/subscriptions/' + sub.id, 'PATCH', { name: '' }); }); card.appendChild(reset);
          }
          var targets = subs.filter(function (s) { return s.provider === sub.provider && s.id !== sub.id; });
          if (targets.length) {
            var merge = el('form', 'subscription-form');
            var target = picker(merge, 'Merge into', targets.map(function (s) { return [s.id, s.name]; }));
            note(merge, 'Moves all attributed history and machine assignments into the target.');
            formAction(merge, 'Merge', function () { return mutate('/v1/usage/subscriptions/' + sub.id + '/merge', 'POST', { target_id: target.value }); }); card.appendChild(merge);
          }
          panel.appendChild(card);
        });
        var create = el('form', 'subscription-form'); create.appendChild(el('h3', null, 'Create a subscription'));
        var provider = picker(create, 'Provider', [['claude', 'Claude Code'], ['codex', 'Codex']]), name = field(create, 'New subscription name');
        formAction(create, 'Create', function () { return mutate('/v1/usage/subscriptions', 'POST', { provider: provider.value, name: name.value.trim() }); }); panel.appendChild(create);
        var assign = el('form', 'subscription-form'); assign.appendChild(el('h3', null, 'Assign a machine'));
        note(assign, 'Assignment overrides detection for future usage. Create a subscription above to split a machine from its detected group. Choose Automatic detection to clear an override.');
        var machine = picker(assign, 'Machine', machines.map(function (m) { return [m.id, m.name]; }));
        var agent = picker(assign, 'Provider', [['claude', 'Claude Code'], ['codex', 'Codex']]);
        var target = picker(assign, 'Subscription', []);
        function options() {
          target.textContent = '';
          [['', 'Automatic detection']].concat(subs.filter(function (s) { return s.provider === agent.value; }).map(function (s) { return [s.id, s.name]; })).forEach(function (o) {
            var option = el('option', null, o[1]); option.value = o[0]; target.appendChild(option);
          });
          var a = assignments.find(function (a) { return a.machine_id === machine.value && a.provider === agent.value; });
          if (a && a.manual) target.value = a.subscription_id;
        }
        agent.addEventListener('change', options); machine.addEventListener('change', options); options();
        formAction(assign, 'Assign', function () { return mutate('/v1/usage/subscriptions/assignment', 'PUT', { machine: machine.value, provider: agent.value, subscription_id: target.value }); }); panel.appendChild(assign);
      }).catch(function (e) { panel.appendChild(el('p', 'error', e.message)); });
    }

    // --- tabs ---
    function overview() {
 subscriptionUsage();
      get('/v1/usage/overview').then(function (o) {
        var top = section();
        var tiles = el('div', 'stats');
        top.appendChild(tiles);
        stat(tiles, 'Tokens today', D.formatNumber(o.today.total.total_tokens), 'since midnight, ' + o.zone.replace('_', ' '));
        stat(tiles, ESTIMATE + ' today', o.today.total.cost_usd === null ? 'n/a' : D.formatValue(o.today.total.cost_usd, 'usd'), 'not billing', 'Every dollar figure is what the same tokens would cost at API list prices.');
        stat(tiles, 'Machines online', o.machines.online + ' of ' + o.machines.total);
        var states = Object.keys(o.sessions_by_state).map(function (k) { return o.sessions_by_state[k] + ' ' + k.replace(/_/g, ' '); }).join(' · ');
        stat(tiles, 'Sessions', String(Object.keys(o.sessions_by_state).reduce(function (a, k) { return a + o.sessions_by_state[k]; }, 0)), states);

        var limits = section('Current windows');
        var row = el('div', 'limits');
        limits.appendChild(row);
        if (!o.windows.length) note(limits, 'No subscription reading yet.');
        o.windows.forEach(function (w) { windowCard(row, w, o.pace_guard); });

        var by = section('Today');
        [['By provider', o.today.by_provider], ['By machine', o.today.by_machine], ['By project (top 10)', o.today.by_project]].forEach(function (g) {
          by.appendChild(table(g[0], ['', 'Tokens', 'Input', 'Output', 'Cache read', 'Cache creation', ESTIMATE], g[1].map(function (r) {
            return [g[1] === o.today.by_provider ? providerLabel(r.key, r.label) : r.label, D.formatNumber(r.total_tokens), D.formatNumber(r.input_tokens), D.formatNumber(r.output_tokens), D.formatNumber(r.cache_read_tokens),
              D.formatNumber(r.cache_creation_tokens), r.cost_usd === null ? 'n/a' : D.formatValue(r.cost_usd, 'usd')];
          })));
        });

        var grid = section('Over time');
        chart(grid, { title: 'Tokens by provider', unit: 'tokens', requests: [{ metric: 'tokens', group: 'provider' }] });
        chart(grid, { title: 'Tokens by machine', unit: 'tokens', requests: [{ metric: 'tokens', group: 'machine' }] });
        chart(grid, { title: 'Tokens by project (top 10)', unit: 'tokens', top: 10, requests: [{ metric: 'tokens', group: 'project' }] });
        chart(grid, { title: 'Estimate by provider', unit: 'usd', estimate: true, requests: [{ metric: 'cost', group: 'provider' }] });
      }).catch(fail);
    }

    function table(title, head, rows, onRow) {
      var wrap = el('div', 'table-wrap');
      if (title) wrap.appendChild(el('h3', null, title));
      var t = el('table');
      var hr = el('tr');
      head.forEach(function (h) { hr.appendChild(el('th', null, h)); });
      t.appendChild(el('thead')).appendChild(hr);
      var tb = el('tbody');
      rows.forEach(function (r, i) {
        var tr = el('tr');
        r.forEach(function (cell) {
          var td = el('td');
          if (cell && cell.nodeType) td.appendChild(cell); else td.textContent = cell === null || cell === undefined ? '' : String(cell);
          tr.appendChild(td);
        });
        if (onRow) { tr.className = 'clickable'; tr.addEventListener('click', function () { onRow(i); }); }
        tb.appendChild(tr);
      });
      t.appendChild(tb);
      wrap.appendChild(t);
      if (!rows.length) note(wrap, 'Nothing to show.');
      return wrap;
    }

    function sessions() {
      if (state.lane) return sessionDetail(state.lane);
      get('/v1/usage/sessions', { provider: state.provider, machine: state.machine, project: state.project, range: state.range === '90d' ? '30d' : state.range, limit: 200 }).then(function (r) {
        var s = section('Sessions');
        s.appendChild(table(null,
          ['Machine', 'Project', 'Provider', 'Title', 'State', 'Model', 'Tokens', 'Context', ESTIMATE, 'Kind', 'Role', 'Issue', 'Warnings'],
          r.sessions.map(function (x) {
            var tokens = el('span', null, D.formatNumber(x.total_tokens));
            tokens.title = 'input ' + x.input_tokens + ', output ' + x.output_tokens + ', cache read ' + x.cache_read_tokens + ', cache creation ' + x.cache_creation_tokens + ', reasoning ' + x.reasoning_tokens;
            return [x.machine, x.project, providerLabel(x.provider), x.title, x.state + (x.last_activity_at ? ' · ' + D.formatAge(Date.now() - x.last_activity_at) : ''), x.model,
              tokens, x.context_tokens === null ? '' : D.formatNumber(x.context_tokens), x.cost_usd === null ? 'n/a' : D.formatValue(x.cost_usd, 'usd'),
              x.kind, x.role, x.issue_ref, x.warnings.join(', ')];
          }), function (i) { state.lane = r.sessions[i].lane_id; render(); }));
      }).catch(fail);
    }

    function sessionDetail(lane) {
      get('/v1/usage/sessions/' + encodeURIComponent(lane)).then(function (d) {
        var s = section('Session ' + d.session.provider + ' on ' + d.session.machine);
        var tiles = el('div', 'stats');
        s.appendChild(tiles);
        stat(tiles, 'State', d.session.state, d.session.project);
        stat(tiles, 'Tokens', D.formatNumber(d.session.total_tokens), 'all generations');
        stat(tiles, ESTIMATE, d.session.cost_usd === null ? 'n/a' : D.formatValue(d.session.cost_usd, 'usd'));
        stat(tiles, 'Subagents', String(d.subagents), d.branch || '');
        s.appendChild(table('Generations', ['#', 'Provider session', 'Started', 'Ended', 'Model', 'Input', 'Output', 'Cache read', 'Cache creation', 'Reasoning', 'Context', ESTIMATE],
          d.generations.map(function (g) {
            return [g.generation, g.provider_session_id, new Date(g.started_at).toLocaleString(), g.ended_at ? new Date(g.ended_at).toLocaleString() + ' ' + (g.end_reason || '') : '', g.model,
              D.formatNumber(g.input_tokens), D.formatNumber(g.output_tokens), D.formatNumber(g.cache_read_tokens), D.formatNumber(g.cache_creation_tokens), D.formatNumber(g.reasoning_tokens),
              g.context_tokens === null ? '' : D.formatNumber(g.context_tokens), g.cost_usd === null ? 'n/a' : D.formatValue(g.cost_usd, 'usd')];
          })));
        var grid = section('Charts');
        chart(grid, { title: 'Tokens by type', unit: 'tokens', requests: [{ metric: 'tokens', group: 'type' }] });
        timeline(section('State timeline'), d.states);
        var ev = section('Events');
        ev.appendChild(table(null, ['When', 'Event', 'Actor'], d.events.slice(-100).reverse().map(function (e) { return [new Date(e.at).toLocaleString(), e.type, e.actor]; })));
      }).catch(fail);
    }

    // timeline draws the states of a lane as spans of one bar.
    function timeline(parent, states) {
      if (!states.length) { note(parent, 'No state changes recorded.'); return; }
      var start = states[0].at, end = Date.now();
      var bar = el('div', 'timeline');
      states.forEach(function (st, i) {
        var next = i + 1 < states.length ? states[i + 1].at : end;
        var seg = el('div', 'seg seg-' + st.state);
        seg.style.flexGrow = String(Math.max(next - st.at, 1));
        seg.title = st.state + ' from ' + new Date(st.at).toLocaleString() + ' for ' + D.formatAge(next - st.at) + (st.reason ? ' (' + st.reason + ')' : '');
        bar.appendChild(seg);
      });
      parent.appendChild(bar);
      note(parent, 'From ' + new Date(start).toLocaleString() + ' to now. Hover a span for its state.');
    }

    function windows() {
      get('/v1/usage/windows').then(function (r) {
        var s = section('Subscription windows');
        var row = el('div', 'limits');
        s.appendChild(row);
        if (!r.windows.length) note(s, 'No subscription reading yet.');
        r.windows.forEach(function (w) {
          windowCard(row, w, r.pace_guard);
          var box = section((w.subscription_name || 'Unattributed') + ' · ' + w.window_name.replace('_', ' '));
          get('/v1/usage/windows/history', { provider: w.provider, subscription: w.subscription_id || 'unattributed', window: w.window_name, range: state.range === '90d' ? '30d' : state.range }).then(function (h) {
            var xs = h.readings.map(function (p) { return p.t; });
            var machinesSeen = {};
            h.readings.forEach(function (p) { machinesSeen[p.machine] = true; });
            var names = Object.keys(machinesSeen).sort();
            var ys = names.map(function (n) { return h.readings.map(function (p) { return p.machine === n ? p.used_pct : null; }); });
            var chartBox = el('div', 'chart');
            box.appendChild(chartBox);
            charts.push(C.line(chartBox, { title: 'Used percentage (a reading is a lower bound)', xs: xs, ys: ys, labels: names, marks: h.resets, format: function (v) { return D.formatValue(v, 'pct'); } }));
            var lines = ['Newest reading ' + (h.age_ms === null ? 'none' : D.formatAge(h.age_ms) + ' ago') + '.'];
            if (h.projection) {
              if (h.projection.full_at) lines.push('At the last hour\'s rate (' + D.formatNumber(h.projection.rate_pct_per_hour) + ' points per hour) it reaches 100% no sooner than ' + new Date(h.projection.full_at).toLocaleString() + (h.projection.before_reset ? ', before it resets.' : ', after it resets.'));
              else lines.push('It did not rise in the last hour.');
            }
            note(box, lines.join(' ') + (h.resets.length ? ' Dashed lines mark resets.' : ''));
          }).catch(function (e) { box.appendChild(el('div', 'error', e.message)); });
        });
      }).catch(fail);
    }

    function claude() {
      var g = section('Claude Code');
      var p = { provider: 'claude' };
      function req(r) { return Object.assign({}, p, r); }
      chart(g, { title: 'By model', unit: 'usd', estimate: true, requests: [req({ metric: 'cost', group: 'model' })] });
      chart(g, { title: 'Active time', unit: 'ms', requests: [req({ metric: 'active_ms' })] });
      chart(g, { title: 'Lines of code', unit: 'lines', requests: [req({ metric: 'lines_added' }), req({ metric: 'lines_removed' })] });
      chart(g, { title: 'Commits and pull requests', unit: 'count', requests: [req({ metric: 'commits' }), req({ metric: 'pull_requests' })] });
      chart(g, { title: 'Edit decisions', unit: 'count', requests: [req({ metric: 'edit_accepted' }), req({ metric: 'edit_rejected' })] });
      chart(g, { title: 'API errors by status', unit: 'count', requests: [req({ metric: 'errors_by_status' })] });
      chart(g, { title: 'Average request duration', unit: 'ms', requests: [req({ metric: 'request_ms_avg' })] });
    }

    function codex() {
      var g = section('Codex');
      var p = { provider: 'codex' };
      function req(r) { return Object.assign({}, p, r); }
      chart(g, { title: 'Turn token usage by model', unit: 'tokens', requests: [req({ metric: 'tokens', group: 'model' })] });
      chart(g, { title: 'Average turn duration', unit: 'ms', requests: [req({ metric: 'turn_ms_avg' })] });
      chart(g, { title: 'Average time to first token', unit: 'ms', requests: [req({ metric: 'ttft_ms_avg' })] });
      chart(g, { title: 'Tool calls by tool', unit: 'count', requests: [req({ metric: 'tool_calls', group: 'tool' })] });
      chart(g, { title: 'Tool calls by result', unit: 'count', requests: [req({ metric: 'tool_calls', group: 'result' })] });
      chart(g, { title: 'API request errors', unit: 'count', requests: [req({ metric: 'errors' })] });
    }

    function history() {
      var range = state.range === '90d' || state.range === '30d' ? '400d' : '90d';
      var g = section('History (daily)');
      chart(g, { title: 'Tokens by provider', unit: 'tokens', requests: [{ metric: 'tokens', group: 'provider', range: range }] });
      chart(g, { title: 'Tokens by model', unit: 'tokens', requests: [{ metric: 'tokens', group: 'model', range: range }] });
      chart(g, { title: 'Tokens by machine', unit: 'tokens', requests: [{ metric: 'tokens', group: 'machine', range: range }] });
      chart(g, { title: 'Estimate by provider', unit: 'usd', estimate: true, requests: [{ metric: 'cost', group: 'provider', range: range }] });
      get('/v1/usage/history', { range: range, provider: state.provider, machine: state.machine }).then(function (h) {
        var legacy = h.rows.filter(function (r) { return r.legacy; });
        if (legacy.length) {
          var old = section('Legacy days');
          note(old, 'These days keep their original time zone and exact coverage. They are not regrouped when the display zone changes.');
          old.appendChild(table(null, ['Day', 'Zone', 'From (UTC)', 'To (UTC)', 'Machine', 'Provider', 'Tokens'], legacy.map(function (r) { return [r.day, r.time_zone, new Date(r.from_ms).toISOString(), new Date(r.to_ms).toISOString(), r.machine, providerLabel(r.provider), D.formatNumber(r.input_tokens + r.output_tokens + r.cache_read_tokens + r.cache_creation_tokens)]; })));
        }
        var s = section('Rollups against ccusage');
        note(s, 'The daily gap between atcd\'s rollup rows and ccusage\'s. A full day above ' + h.gap_threshold_pct + '% is a receiver or tailing defect, or a machine whose telemetry was off. ' + h.note + '.');
        s.appendChild(table(null, ['Day', 'Provider', 'Rollup tokens', 'ccusage tokens', 'Gap', ''],
          h.reconciliation.slice().reverse().map(function (r) { return [r.day, providerLabel(r.provider), D.formatNumber(r.rollup_tokens), D.formatNumber(r.ccusage_tokens), r.rollup_tokens && r.ccusage_tokens ? D.formatValue(r.gap_pct, 'pct') : '', r.flagged ? 'check' : '']; })));
      }).catch(fail);
    }

    function fleet() {
      get('/v1/usage/fleet', { range: state.range === '90d' ? '30d' : state.range }).then(function (f) {
        var s = section('Fleet');
        var flagNames = [['untested_version', 'untested version'], ['watch_degraded', 'watch degraded'], ['telemetry_content_enabled', 'content logging on'], ['otlp_unavailable', 'OTLP unavailable']];
        s.appendChild(table(null, ['Machine', 'Reachable', 'atcd', 'CLIs', 'Sessions', 'Parse rejects (1 h)', 'Warnings'],
          f.machines.map(function (m) {
            return [m.name, m.reachable ? 'yes' : 'no', m.labd_version, m.cli_versions.map(function (c) { return c.provider + ' ' + (c.present ? c.version || '?' : 'absent'); }).join(', '),
              m.live_sessions, m.parse_rejects_1h, flagNames.filter(function (n) { return m.flags[n[0]]; }).map(function (n) { return n[1]; }).join(', ')];
          })));
        var b = section('Unreachable spans');
        b.appendChild(table(null, ['Machine', 'From', 'To'], f.breaks.map(function (x) { return [x.machine, new Date(x.from).toLocaleString(), x.to ? new Date(x.to).toLocaleString() : 'still']; })));
        var w = section('Sessions with warnings');
        w.appendChild(table(null, ['Machine', 'Project', 'Provider', 'Title', 'Warnings'], f.sessions_with_warnings.map(function (x) { return [x.machine, x.project, providerLabel(x.provider), x.title, x.warnings.join(', ')]; })));
      }).catch(fail);
    }

    // perTask draws the spend-per-task ledger (metrics.md, "Spend per task"): per project, the spend of a task
    // delivered and the coordinator's share; the items; each coordinator's wakes by class and sender; and each
    // subscription window's points per dollar. The ledger reads 30 days at most, so the 90-day choice reads 30.
    function perTask() {
      var params = { range: state.range === '90d' ? '30d' : state.range, project: state.project === 'unassigned' ? '' : state.project };
      var usd = function (v) { return v === null || v === undefined ? 'n/a' : D.formatValue(v, 'usd'); };
      Promise.all([get('/v1/usage/tasks', params), get('/v1/usage/wakes', params)]).then(function (r) {
        var ledger = r[0], wakes = r[1];
        var s = section('Per task');
        note(s, 'Every session on a work item, every review of it and the coordinator turns of its project. ' +
          'A task is delivered when its newest report says done or in review. ' + ESTIMATE + ' throughout.');
        if (!ledger.projects.length) { note(s, 'No session worked on an item in this range.'); }
        else {
          s.appendChild(table('Projects', ['Project', 'Tasks', 'Delivered', 'Per task delivered', 'Coordinator per task', 'Coordinator share', 'Wakes per task', 'Review rounds', 'Same-tier retries'],
            ledger.projects.map(function (p) {
              return [p.project, p.tasks, p.delivered, usd(p.cost_per_delivered), usd(p.coordinator_cost_per_delivered), D.shareLabel(p.coordinator_share),
                p.wakes_per_delivered === null ? '' : D.formatNumber(p.wakes_per_delivered), p.review_rounds, p.same_tier_retries];
            })));
          s.appendChild(table('Tasks', ['Project', 'Item', 'Outcome', 'Attempts', 'Tokens', ESTIMATE, 'Window points'],
            ledger.tasks.map(function (t) {
              return [t.project, t.item, t.outcome + (t.report ? ' (' + t.report + ')' : ''), D.taskAttemptsLabel(t), D.formatNumber(t.total_tokens), usd(t.cost_usd), D.windowPointsLabel(t.window_points)];
            })));
        }
        var w = section('Coordinator wakes');
        if (!wakes.coordinators.length) note(w, 'No message reached a coordinator in this range.');
        else w.appendChild(table(null, ['Coordinator', 'Project', 'Wakes', 'Wake', 'Digest', 'Console', 'Senders'],
          wakes.coordinators.map(function (c) {
            return [c.handle, c.project, c.total, c.by_class.wake, c.by_class.digest, c.by_class.console,
              c.senders.slice(0, 4).map(function (x) { return x.name + ' ' + x.message_kind + ' ×' + x.count; }).join(', ')];
          })));
        var p = section('Window points per dollar');
        note(p, 'Points of a subscription window one estimated dollar took: a reading is a lower bound, so this overstates what CodeATC\'s own dollar costs.');
        if (!ledger.windows.length) note(p, 'No subscription window has two readings of one reset period in this range.');
        else p.appendChild(table(null, ['Subscription', 'Window', 'Periods', 'Points', ESTIMATE, 'Points per $'],
          ledger.windows.map(function (x) {
            return [x.subscription_name || x.subscription_id, x.window, x.periods, D.formatNumber(x.points), usd(x.cost_usd), x.points_per_usd === null ? 'n/a' : D.formatNumber(x.points_per_usd)];
          })));
      }).catch(fail);
    }

    function fail(e) { content.appendChild(el('div', 'error', 'The usage views could not load: ' + e.message)); }

    function render() {
      generation++;
      charts.forEach(function (c) { if (c && c.destroy) c.destroy(); });
      charts = [];
      content.textContent = '';
      renderTabs();
      renderFilters();
      ({ overview: overview, subscriptions: subscriptionManager, sessions: sessions, tasks: perTask, windows: windows, claude: claude, codex: codex, history: history, fleet: fleet })[state.tab]();
    }

    get('/v1/machines').then(function (r) { machines = (r.machines || []).filter(function (m) { return m.status !== 'revoked'; }); }).catch(function () { /* filters still work with no list */ }).then(render);
    return { refresh: render, state: state };
  }

  root.LabUsage = { mount: mount };
})(window);
