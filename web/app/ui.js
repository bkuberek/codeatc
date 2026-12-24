// Shared pieces of the web UI: toasts, dialogs and forms, badges and tables. Nothing here builds markup from text.
(function (root) {
  'use strict';
  var U = root.LabUtil;
  var h = U.h;

  // --- toasts ---

  var toastHost = null;
  function toast(message, kind) {
    if (!toastHost) {
      toastHost = h('div', { class: 'toasts', role: 'status', 'aria-live': 'polite' });
      document.body.appendChild(toastHost);
    }
    var node = h('div', { class: 'toast ' + (kind || '') , text: message });
    toastHost.appendChild(node);
    root.setTimeout(function () { node.remove(); }, kind === 'error' ? 8000 : 4000);
  }

  function messageOf(err) { return (err && err.message) || String(err); }

  // --- dialogs ---

  // buildField makes one field of a form from its spec, and answers {node, field, wrap}: the control, its spec and the
  // element that holds the label, the control and the help. host is the element the field will be a part of, which a
  // custom field's mount(host) listens on.
  function buildField(f, id, host) {
    var control;
    if (f.type === 'select') {
      control = h('select', { id: id, name: f.name }, (f.options || []).map(function (o) {
        return h('option', { value: o[0], text: o[1], selected: String(o[0]) === String(f.value) });
      }));
    } else if (f.type === 'textarea') {
      control = h('textarea', { id: id, name: f.name, rows: f.rows || 4, placeholder: f.placeholder, spellcheck: 'false' });
      control.value = f.value || '';
    } else if (f.type === 'checkbox') {
      control = h('input', { id: id, name: f.name, type: 'checkbox', checked: !!f.value });
    } else if (f.type === 'custom') {
      // A control of its own, such as the attachments of a message: f.node is its element, f.get() its value,
      // and f.mount(form) lets it listen on the whole form (a paste, say). f.find(name) answers the {node, wrap}
      // of a field inside it, so that a refusal can be shown under that field.
      control = f.node;
    } else {
      control = h('input', {
        id: id, name: f.name, type: f.type || 'text', placeholder: f.placeholder, autocomplete: 'off', autocapitalize: 'off',
        spellcheck: 'false', min: f.min, max: f.max, list: f.list,
      });
      control.value = f.value === undefined || f.value === null ? '' : f.value;
    }
    if (f.required) control.required = true;
    if (f.mount) f.mount(host, control);
    var label = h('label', { for: id, text: f.label });
    var wrap = h('div', { class: f.type === 'checkbox' ? 'field check' : 'field' },
      f.type === 'checkbox' ? [control, label] : [label, control],
      f.help ? h('span', { class: 'help', text: f.help }) : null);
    if (f.mono) control.classList.add('mono');
    return { node: control, field: f, wrap: wrap };
  }

  // readValues reads the fields of a form or a group: a custom field's get(), a checkbox's state, else the value.
  function readValues(inputs) {
    var values = {};
    Object.keys(inputs).forEach(function (name) {
      var n = inputs[name].node, f = inputs[name].field;
      if (f.type === 'custom') values[name] = f.get ? f.get() : null;
      else values[name] = n.type === 'checkbox' ? n.checked : n.value;
    });
    return values;
  }

  // findInput answers the {node, wrap} of a field by name: one of the form's own, else one inside a custom field that
  // has a find(name).
  function findInput(inputs, name) {
    if (inputs[name]) return inputs[name];
    var found = null;
    Object.keys(inputs).forEach(function (k) {
      var f = inputs[k].field;
      if (!found && f.type === 'custom' && f.find) found = f.find(name);
    });
    return found;
  }

  // fieldGroup builds the fields of specs (as form takes them) into one element, to sit inside a custom field: a tab's
  // fields, say. It answers {node, values(), find(name)}. Names stay as they are, so a custom field's mount(host) finds
  // its siblings by name (the Options section follows the provider menu).
  var groupCount = 0;
  function fieldGroup(specs) {
    groupCount += 1;
    var node = h('div', { class: 'field-group' });
    var inputs = {};
    specs.forEach(function (f, i) {
      var built = buildField(f, 'g' + groupCount + '-' + i, node);
      inputs[f.name] = built;
      node.appendChild(built.wrap);
    });
    return { node: node, inputs: inputs, values: function () { return readValues(inputs); }, find: function (name) { return findInput(inputs, name); } };
  }

  // form opens a modal form and answers with what onSubmit answered, or null when the person cancelled. A refusal
  // of onSubmit shows in the form and leaves it open.
  //
  // spec: {title, intro, fields: [{name, label, type, options, value, required, help, placeholder, rows, node, get, mount, find}], submit,
  //        cls (a class of the dialog), danger, confirmText: {label, expect}, onSubmit(values), errorField(err, values)}
  //
  // errorField names the field a refusal belongs to (or answers null): the message then shows under that field,
  // and any other refusal shows at the foot of the form.
  function form(spec) {
    return new Promise(function (resolve) {
      var result = null;
      var dlg = h('dialog', { class: 'modal' + (spec.cls ? ' ' + spec.cls : ''), 'aria-label': spec.title });
      var error = h('p', { class: 'form-error', role: 'alert' });
      var inputs = {};
      var body = h('form', { class: 'form', novalidate: false });
      body.appendChild(h('h2', { text: spec.title }));
      if (spec.intro) body.appendChild(typeof spec.intro === 'string' ? h('p', { class: 'note', text: spec.intro }) : spec.intro);

      (spec.fields || []).forEach(function (f, i) {
        var built = buildField(f, 'f' + Date.now() + '-' + i, body);
        inputs[f.name] = built;
        body.appendChild(built.wrap);
      });

      var confirmInput = null;
      if (spec.confirmText) {
        confirmInput = h('input', { type: 'text', autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false', id: 'confirm-text' });
        body.appendChild(h('div', { class: 'field' }, h('label', { for: 'confirm-text', text: spec.confirmText.label }), confirmInput));
      }

      var submit = h('button', { type: 'submit', class: spec.danger ? 'btn danger' : 'btn primary', text: spec.submit || 'OK' });
      var cancel = h('button', { type: 'button', class: 'btn', text: 'Cancel', onclick: function () { dlg.close(); } });
      if (confirmInput) {
        submit.disabled = true;
        confirmInput.addEventListener('input', function () { submit.disabled = confirmInput.value.trim() !== spec.confirmText.expect; });
      }
      body.appendChild(error);
      var actions = h('div', { class: 'actions' }, cancel);
      (spec.extraActions || []).forEach(function (action) { actions.appendChild(h('button', { type: 'submit', class: 'btn', text: action.label, value: action.value })); });
      actions.appendChild(submit);
      body.appendChild(actions);

      body.addEventListener('submit', function (e) {
        e.preventDefault();
        var values = readValues(inputs);
        if (spec.extraActions && e.submitter) values.action = e.submitter.value || 'submit';
        error.textContent = '';
        body.querySelectorAll('.field-error').forEach(function (shown) { shown.remove(); });
        body.querySelectorAll('[aria-invalid]').forEach(function (n) { n.removeAttribute('aria-invalid'); });
        submit.disabled = true;
        Promise.resolve().then(function () { return spec.onSubmit ? spec.onSubmit(values) : true; }).then(function (res) {
          result = res === undefined ? true : res;
          dlg.close();
        }, function (err) {
          var named = spec.errorField ? spec.errorField(err, values) : null;
          var target = named ? findInput(inputs, named) : null;
          if (target) {
            target.node.setAttribute('aria-invalid', 'true');
            target.wrap.appendChild(h('span', { class: 'form-error field-error', role: 'alert', text: messageOf(err) }));
          } else {
            error.textContent = messageOf(err);
          }
          submit.disabled = confirmInput ? confirmInput.value.trim() !== spec.confirmText.expect : false;
        });
      });

      dlg.appendChild(body);
      dlg.addEventListener('close', function () { dlg.remove(); resolve(result); });
      document.body.appendChild(dlg);
      dlg.showModal();
      var first = dlg.querySelector('input, select, textarea');
      if (first && root.matchMedia && !root.matchMedia('(pointer: coarse)').matches) first.focus();
    });
  }

  // notice shows a message with one button, for a secret that is shown once.
  function notice(title, content) {
    return new Promise(function (resolve) {
      var dlg = h('dialog', { class: 'modal', 'aria-label': title });
      dlg.appendChild(h('div', { class: 'form' }, h('h2', { text: title }), content,
        h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn primary', text: 'Close', onclick: function () { dlg.close(); } }))));
      dlg.addEventListener('close', function () { dlg.remove(); resolve(); });
      document.body.appendChild(dlg);
      dlg.showModal();
    });
  }

  // --- badges and rows ---

  // A session's state takes the brand's fixed colours: working is Radar, waiting for input Beacon, idle and ended Ink.
  var STATE_KIND = { working: 'ok', waiting_for_input: 'warn', idle: 'muted', starting: 'info', pending: 'muted', ended: 'dim' };
  function stateBadge(state) {
    return h('span', { class: 'badge badge-' + (STATE_KIND[state] || 'muted'), text: String(state || '').replace(/_/g, ' ') });
  }
  function badge(text, kind) { return h('span', { class: 'badge badge-' + (kind || 'muted'), text: text }); }

  // contextLabel is the text "ctx 54%" of a session, with the tokens as its tooltip; nothing while the context use is
  // unknown. It turns red from 80%.
  function contextLabel(s) {
    var c = U.contextInfo(s);
    if (!c) return null;
    return h('span', { class: 'ctx-label ctx-' + c.level, title: c.tip, text: c.label });
  }

  // contextBar is the thin bar of a session's context use, from 0 to 100%. Its width is a custom property set
  // through the style object, which a strict style-src allows; markup never carries a style attribute. A wide bar
  // is the session page's. Nothing while the context use is unknown.
  function contextBar(s, wide) {
    var c = U.contextInfo(s);
    if (!c) return null;
    var fill = h('span', { class: 'ctx-fill' });
    var bar = h('span', {
      class: 'ctx-bar ctx-' + c.level + (wide ? ' wide' : ''), role: 'progressbar', 'aria-valuemin': '0', 'aria-valuemax': '100',
      'aria-valuenow': String(c.pct), 'aria-label': c.label + ', ' + c.tip,
    }, fill);
    bar.style.setProperty('--ctx-pct', c.pct + '%');
    return bar;
  }

  function link(href, text, cls) { return h('a', { href: href, class: cls, text: text }); }

  // providerBadge is a provider's label in its brand's colours (usage.css, .prov): text, else the provider's own name.
  function providerBadge(provider, text) {
    return h('span', { class: 'prov prov-' + provider, text: text || provider || '' });
  }

  // --- projects ---

  // paintProject sets the custom properties that draw a project on a node, through the style object as the context
  // bar's width is. Without a chosen colour it is the hue of the slug (LabUtil.projectHue). With one, --proj-color is
  // that colour, which the dot and the stripe show as it is, and the text takes its hue (and its chroma when that is
  // lower than the theme's) at the theme's own lightness, so that it keeps the theme's contrast.
  function paintProject(node, p) {
    var color = U.normalizeColor(p.color);
    if (!color) {
      node.style.setProperty('--proj-h', String(U.projectHue(p.slug || U.shortId(p.id))));
      return node;
    }
    var o = U.oklch(color);
    node.style.setProperty('--proj-color', color);
    node.style.setProperty('--proj-h', o.h.toFixed(1));
    if (o.c < 0.11) {
      node.style.setProperty('--proj-c', o.c.toFixed(3));
      node.style.setProperty('--proj-bg-c', o.c.toFixed(3));
    }
    return node;
  }

  // projectColor is a project's chosen colour, '#rrggbb', or '' when it has none.
  function projectColor(p) { return (p && U.normalizeColor(p.color)) || ''; }

  // projectDot is the coloured dot of a project (p is {id, slug, color}): its chosen colour, or the hue of its slug.
  function projectDot(p) {
    return paintProject(h('span', { class: 'proj-dot', 'aria-hidden': 'true' }), p);
  }

  // projectChip names a session's project at the top of its card and page: the slug in the project's colour, as a
  // link when href is given, and a muted "No project" for a session with none. p is {id, slug, name, color}; opts:
  // {href, large}.
  function projectChip(p, opts) {
    opts = opts || {};
    var size = opts.large ? ' large' : '';
    if (!p) return h('span', { class: 'proj-chip none' + size, text: 'No project' });
    var label = p.slug || U.shortId(p.id);
    var chip = h(opts.href ? 'a' : 'span', { class: 'proj-chip' + size, href: opts.href, title: p.name && p.name !== label ? p.name : null },
      h('span', { class: 'proj-dot', 'aria-hidden': 'true' }), h('span', { class: 'proj-name', text: label }));
    return paintProject(chip, p);
  }

  // --- icons ---

  // The line icons: the brand's icon set (a 24 px grid, a 1.75 px stroke in the current colour, round caps and joins,
  // no fill but a dot), and a few of the UI's own drawn to the same rules. Each is a list of shapes separated by "|":
  // "p" and path data, "c" and a circle's cx cy r, "C" the same circle filled, "r" and a rectangle's x y width height rx.
  var ICONS = {
    sessions: 'c12 12 9|c12 12 4.5|pM12 12 18.4 5.6|C16 15.5 .9',
    projects: 'pM6.5 4.5h11l-2 5h-7z|pM9.5 9.5 9 20.5M14.5 9.5l.5 11M6 20.5h12M12 4.5V2.5',
    inbox: 'c12 12 1.8|pM8.6 8.6a4.8 4.8 0 0 0 0 6.8M15.4 8.6a4.8 4.8 0 0 1 0 6.8M5.6 5.6a9 9 0 0 0 0 12.8M18.4 5.6a9 9 0 0 1 0 12.8',
    machines: 'r3 4 18 6.5 1.8|r3 13.5 18 6.5 1.8|pM7 7.25h.01M7 16.75h.01M11 7.25h6M11 16.75h6',
    approvals: 'r3.5 3.5 17 17 4.5|pm8.2 12.4 2.6 2.6 5-6',
    usage: 'pM4 17.5a8 8 0 1 1 16 0|pm12 17.5 4.2-5|c12 17.5 1.2',
    switches: 'pM8.3 3h7.4L21 8.3v7.4L15.7 21H8.3L3 15.7V8.3z|pM8 12h8',
    schedules: 'c12 12 9|pM12 7v5l3.2 2',
    board: 'r3 4 18 16 2.5|pM9 4v16M15 4v16M5.5 8h1.5M11 8h2M11 11.5h2M17 8h1.5M17 11.5h1.5M17 15h1.5',
    stats: 'pM3 20.5h18|pM6.5 17v-4M11 17V8M15.5 17v-6M20 17V5',
    files: 'pM3 7.5a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8.5a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z|pM7 12.5h10M7 15.5h6',
    roles: 'c9 8 3|pM3.5 20a5.5 5.5 0 0 1 11 0|pM15.5 5.2a3 3 0 0 1 0 5.6M17.5 14.2a5.5 5.5 0 0 1 3 5.8',
    terminal: 'r3 4 18 16 2.5|pm7 9 3 3-3 3M12.5 15H17',
    launch: 'pM3.5 20.5h17|pM6.5 16.5 17 6|pM10 6h7v7',
    copy: 'r8.5 8.5 12 12 2.2|pM15.5 8.5v-3a2 2 0 0 0-2-2h-8a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h3',
    threads: 'pM4.5 5h15A1.5 1.5 0 0 1 21 6.5v9a1.5 1.5 0 0 1-1.5 1.5H10l-4.5 3.5V17h-1A1.5 1.5 0 0 1 3 15.5v-9A1.5 1.5 0 0 1 4.5 5z',
    settings: 'pM4 7h9M17 7h3M4 17h3M11 17h9M15 4.5v5M9 14.5v5',
    more: 'pM5 12h.01M12 12h.01M19 12h.01',
    back: 'pM15 5l-7 7 7 7',
    filter: 'pM3 4h18l-7 8v7l-4 2V12Z',
    panel: 'pM3 4h18v16H3ZM14 4v16',
    expand: 'pM4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5',
    shrink: 'pM9 4v5H4M15 4v5h5M9 20v-5H4M15 20v-5h5',
    signout: 'pM14 4.5h3.5A1.5 1.5 0 0 1 19 6v12a1.5 1.5 0 0 1-1.5 1.5H14M10 16l-4-4 4-4M6 12h9',
  };
  var SVG = 'http://www.w3.org/2000/svg';

  // brandMark is the logo's mark, which follows the scheme (favicon.svg), and brandWordmark the name in the brand's
  // outlined Space Grotesk, the file for the scheme's background: together the lockup of the top bar.
  function brandMark(size) {
    return h('img', { class: 'brand-logo', src: '/ui/brand/favicon.svg', alt: '', width: String(size), height: String(size) });
  }
  function brandWordmark() {
    return h('picture', { class: 'brand-name' },
      h('source', { srcset: '/ui/brand/wordmark-on-dark.svg', media: '(prefers-color-scheme: dark)' }),
      h('img', { src: '/ui/brand/wordmark-on-light.svg', alt: '', width: '79', height: '20' }));
  }
  var SHAPE = { p: ['path', ['d']], c: ['circle', ['cx', 'cy', 'r']], C: ['circle', ['cx', 'cy', 'r']], r: ['rect', ['x', 'y', 'width', 'height', 'rx']] };
  function icon(name) {
    var svg = document.createElementNS(SVG, 'svg');
    svg.setAttribute('viewBox', '0 0 24 24');
    svg.setAttribute('class', 'icon icon-' + name);
    svg.setAttribute('aria-hidden', 'true');
    svg.setAttribute('focusable', 'false');
    (ICONS[name] || '').split('|').forEach(function (part) {
      var kind = SHAPE[part.charAt(0)];
      if (!kind) return;
      var el = document.createElementNS(SVG, kind[0]);
      var values = kind[0] === 'path' ? [part.slice(1)] : part.slice(1).split(' ');
      kind[1].forEach(function (attr, i) { el.setAttribute(attr, values[i]); });
      if (part.charAt(0) === 'C') el.setAttribute('fill', 'currentColor');
      svg.appendChild(el);
    });
    return svg;
  }

  // sheet opens a menu that rises from the bottom on a phone (a dialog elsewhere), and closes on a tap outside it, on
  // Escape, or when one of its links is followed. It answers the dialog.
  function sheet(label, content) {
    var dlg = h('dialog', { class: 'modal menu-sheet', 'aria-label': label }, content);
    dlg.addEventListener('click', function (e) {
      if (e.target === dlg || e.target.closest('a[href]')) dlg.close();
    });
    dlg.addEventListener('close', function () { dlg.remove(); });
    document.body.appendChild(dlg);
    dlg.showModal();
    return dlg;
  }

  // table builds a table that becomes a list of cards on a phone. cols: [{label, cell(row) -> node|string, cls}].
  // opts: {empty, scrollKey, cls, rowClass(row), stripe(row), onRow(row), sort: {order, dir, onSort(key)}}. cls is a
  // class of the table, for a card of its own shape. stripe answers a colour ('#rrggbb') that the row, or the card,
  // shows as a stripe along its left edge, or '' for none. onRow makes the whole row (the card) a target, except its
  // links, buttons and fields, and a click that ends a text selection. A column with a `sort` key has a button in
  // its header that calls onSort(key); the header of the active order says its direction (aria-sort).
  function sortHeader(c, sort) {
    var active = sort.order === c.sort;
    var arrow = active ? (sort.dir === 'asc' ? ' ▲' : ' ▼') : '';
    var button = h('button', {
      type: 'button', class: 'sort-btn' + (active ? ' active' : ''), 'data-focus-key': 'sort-' + c.sort,
      title: 'Sort by ' + c.label.toLowerCase(), onclick: function () { sort.onSort(c.sort); },
    }, c.label + arrow);
    return h('th', { class: c.cls, 'aria-sort': active ? (sort.dir === 'asc' ? 'ascending' : 'descending') : null }, button);
  }

  function table(cols, rows, opts) {
    opts = opts || {};
    if (!rows.length) return h('p', { class: 'note empty', text: opts.empty || 'Nothing to show.' });
    var head = h('tr', null, cols.map(function (c) {
      if (opts.sort && c.sort) return sortHeader(c, opts.sort);
      var th = h('th', { text: c.label, class: c.cls });
      if (c.title) th.title = c.title;
      return th;
    }));
    var body = rows.map(function (row) {
      var stripe = opts.stripe ? opts.stripe(row) : '';
      var tr = h('tr', { class: (opts.rowClass ? opts.rowClass(row) : '') + (opts.onRow ? ' clickable' : '') + (stripe ? ' proj-stripe' : '') },
        cols.map(function (c) {
          var td = h('td', { 'data-label': c.label, class: c.cls });
          var v = c.cell(row);
          if (v !== null && v !== undefined && v !== '') td.appendChild(typeof v === 'object' ? v : document.createTextNode(String(v)));
          return td;
        }));
      if (stripe) tr.style.setProperty('--proj-color', stripe);
      if (opts.onRow) {
        tr.addEventListener('click', function (e) {
          if (e.target.closest('a, button, input, select, summary')) return;
          var selection = root.getSelection ? String(root.getSelection()) : '';
          if (!selection) opts.onRow(row);
        });
      }
      return tr;
    });
    return h('div', { class: 'table-wrap', 'data-scroll-key': opts.scrollKey },
      h('table', { class: 'rows' + (opts.cls ? ' ' + opts.cls : '') }, h('thead', null, head), h('tbody', null, body)));
  }

  // versionLink shows a version: a link to its release page, opening in a new tab, for a release; plain text for a dev build.
  function versionLink(version) {
    if (!version) return null;
    var url = U.releaseURL(version);
    return url ? h('a', { class: 'version', href: url, target: '_blank', rel: 'noopener noreferrer', text: version, title: 'Release notes for ' + version })
      : h('span', { class: 'version', text: version });
  }

  // facts is a definition list of label and value pairs; a pair with an empty value is left out.
  function facts(pairs) {
    var dl = h('dl', { class: 'facts' });
    pairs.forEach(function (p) {
      if (p[1] === null || p[1] === undefined || p[1] === '') return;
      dl.appendChild(h('dt', { text: p[0] }));
      dl.appendChild(h('dd', null, typeof p[1] === 'object' ? p[1] : String(p[1])));
    });
    return dl;
  }

  function panel(title, content, actions) {
    return h('section', { class: 'panel' },
      h('div', { class: 'panel-head' }, h('h2', { text: title }), actions ? h('div', { class: 'panel-actions' }, actions) : null),
      content);
  }

  // copyButton copies the text that getText answers when it is pressed, and shows "Copied" for a moment.
  function copyButton(getText, label) {
    var idle = label || 'Copy';
    var timer = null;
    var button = h('button', { class: 'btn small', type: 'button', text: idle, onclick: function () {
      U.copyTo(root.navigator && root.navigator.clipboard, getText()).then(function (ok) {
        if (!ok) { toast('Select the text and copy it by hand.', 'error'); return; }
        button.textContent = 'Copied';
        root.clearTimeout(timer);
        timer = root.setTimeout(function () { button.textContent = idle; }, 1500);
      });
    } });
    return button;
  }

  // captureState notes which <details data-key> are open and where each [data-scroll-key] is scrolled inside the
  // container, and answers a function that puts that back on whatever the container holds once it is rebuilt. A
  // polling view calls it before it clears its container and the result after it has refilled it, so a refresh does
  // not close what the reader opened. It also keeps the page's own scroll position and the focus of an element with a
  // data-focus-key, so a rebuilt table neither jumps nor drops the keyboard's place.
  function captureState(container) {
    var open = {}, scrolled = {};
    var page = [root.scrollX || 0, root.scrollY || 0];
    var active = document.activeElement;
    var focused = active && active !== document.body && container.contains(active) ? active.getAttribute('data-focus-key') : null;
    container.querySelectorAll('details[data-key]').forEach(function (d) { if (d.open) open[d.getAttribute('data-key')] = true; });
    container.querySelectorAll('[data-scroll-key]').forEach(function (n) {
      if (n.scrollTop || n.scrollLeft) scrolled[n.getAttribute('data-scroll-key')] = [n.scrollTop, n.scrollLeft];
    });
    return function restore() {
      container.querySelectorAll('details[data-key]').forEach(function (d) { if (open[d.getAttribute('data-key')]) d.open = true; });
      container.querySelectorAll('[data-scroll-key]').forEach(function (n) {
        var at = scrolled[n.getAttribute('data-scroll-key')];
        if (at) { n.scrollTop = at[0]; n.scrollLeft = at[1]; }
      });
      if (focused) {
        var again = container.querySelector('[data-focus-key="' + focused + '"]');
        if (again && again !== document.activeElement) again.focus({ preventScroll: true });
      }
      if ((root.scrollX || 0) !== page[0] || (root.scrollY || 0) !== page[1]) root.scrollTo(page[0], page[1]);
    };
  }

  function errorBox(err) { return h('p', { class: 'error', role: 'alert', text: messageOf(err) }); }
  // loading is the placeholder of a view or a panel while it reads: three shimmering rows, which a screen reader
  // announces as "Loading…".
  function loading() {
    return h('div', { class: 'skeleton', role: 'status' }, h('span', { class: 'sr-only', text: 'Loading…' }),
      h('span', { class: 'skeleton-row', 'aria-hidden': 'true' }), h('span', { class: 'skeleton-row', 'aria-hidden': 'true' }), h('span', { class: 'skeleton-row', 'aria-hidden': 'true' }));
  }

  // run shows the outcome of a button's call as a toast, and answers whether it worked.
  function run(promise, okMessage) {
    return promise.then(function (r) { if (okMessage) toast(okMessage); return r; }, function (err) { toast(messageOf(err), 'error'); return null; });
  }

  root.LabUI = {
    toast: toast, form: form, fieldGroup: fieldGroup, notice: notice, sheet: sheet, icon: icon, brandMark: brandMark, brandWordmark: brandWordmark, stateBadge: stateBadge, badge: badge, contextLabel: contextLabel, contextBar: contextBar, link: link, providerBadge: providerBadge,
    projectChip: projectChip, projectDot: projectDot, projectColor: projectColor, table: table, facts: facts, versionLink: versionLink,
    panel: panel, copyButton: copyButton, captureState: captureState, errorBox: errorBox, loading: loading, run: run, messageOf: messageOf,
  };
})(window);
