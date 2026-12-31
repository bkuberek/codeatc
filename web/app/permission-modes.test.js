'use strict';
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

// A tiny document with what the permission field uses: elements, events, a select whose value follows its options as a
// browser's does, and querySelector for tag[name="..."].
function fakeDOM() {
  class Node {
    constructor() { this.childNodes = []; this.parentNode = null; }
    appendChild(c) {
      if (c.parentNode) c.parentNode.removeChild(c);
      c.parentNode = this; this.childNodes.push(c); this.changed();
      return c;
    }
    removeChild(c) { this.childNodes = this.childNodes.filter((x) => x !== c); c.parentNode = null; this.changed(); return c; }
    changed() {}
    get firstChild() { return this.childNodes[0] || null; }
    get children() { return this.childNodes.filter((c) => c.nodeType === 1); }
  }
  class Text extends Node {
    constructor(t) { super(); this.nodeType = 3; this.data = String(t); }
    get textContent() { return this.data; }
  }
  class El extends Node {
    constructor(tag) {
      super();
      this.nodeType = 1; this.tagName = tag.toUpperCase(); this.attrs = {}; this.listeners = {}; this.className = '';
      this.hidden = false; this.disabled = false; this.checked = false; this.selected = false; this.raw = ''; this.unset = false;
      const el = this;
      this.classList = {
        add: (c) => { if (!el.classList.contains(c)) el.className = (el.className + ' ' + c).trim(); },
        remove: (c) => { el.className = el.className.split(/\s+/).filter((x) => x && x !== c).join(' '); },
        contains: (c) => el.className.split(/\s+/).includes(c),
        toggle: (c, on) => { if (on === undefined) on = !el.classList.contains(c); if (on) el.classList.add(c); else el.classList.remove(c); },
      };
    }
    get id() { return this.attrs.id || ''; }
    set id(v) { this.attrs.id = String(v); }
    get options() { return this.children.filter((c) => c.tagName === 'OPTION'); }
    // A select with no option selected shows its first, until its value is set to one it lacks.
    get value() {
      if (this.tagName === 'OPTION') return 'value' in this.attrs ? this.attrs.value : this.textContent;
      if (this.tagName !== 'SELECT') return this.raw;
      if (this.unset) return '';
      const chosen = this.options.find((o) => o.selected) || this.options[0];
      return chosen ? chosen.value : '';
    }
    set value(v) {
      v = String(v);
      if (this.tagName === 'OPTION') { this.attrs.value = v; return; }
      if (this.tagName !== 'SELECT') { this.raw = v; return; }
      const match = this.options.find((o) => o.value === v);
      this.options.forEach((o) => { o.selected = o === match; });
      this.unset = !match;
    }
    changed() { if (this.tagName === 'SELECT') this.unset = false; }
    setAttribute(k, v) { this.attrs[k] = String(v); if (k === 'class') this.className = String(v); if (k === 'selected') this.selected = true; }
    getAttribute(k) { return k in this.attrs ? this.attrs[k] : null; }
    addEventListener(t, fn) { (this.listeners[t] = this.listeners[t] || []).push(fn); }
    fire(t) { (this.listeners[t] || []).forEach((fn) => fn({ target: this, type: t })); }
    get textContent() { return this.childNodes.map((c) => c.textContent).join(''); }
    set textContent(v) { this.childNodes = []; if (v !== '') this.appendChild(new Text(v)); }
    all(pred, out = []) { this.children.forEach((c) => { if (pred(c)) out.push(c); c.all(pred, out); }); return out; }
    querySelectorAll(sel) {
      const m = /^(\w+)(?:\[name="([^"]+)"\])?$/.exec(sel);
      return this.all((e) => e.tagName === m[1].toUpperCase() && (m[2] === undefined || e.attrs.name === m[2]));
    }
    querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
    remove() { if (this.parentNode) this.parentNode.removeChild(this); }
  }
  const body = new El('body');
  return {
    body, createElement: (t) => new El(t), createTextNode: (t) => new Text(t), createElementNS: (ns, t) => new El(t),
    getElementById: (id) => body.all((e) => e.attrs.id === id)[0] || null,
  };
}

// load runs the UI's own files in a context that has the tiny document.
function load() {
  const document = fakeDOM();
  const ctx = vm.createContext({ document, console, crypto: globalThis.crypto, Date, JSON, Object, Array, String, Math, Promise, setTimeout, clearTimeout });
  ctx.window = ctx;
  for (const f of ['util.js', 'ui.js', 'launch.js', 'sessions.js']) {
    vm.runInContext(fs.readFileSync(path.join(__dirname, f), 'utf8'), ctx, { filename: f });
  }
  return { document, L: ctx.LabLaunch, S: ctx.LabSessions, UI: ctx.LabUI };
}

function select(document, name, values) {
  const s = document.createElement('select');
  s.setAttribute('name', name);
  values.forEach((v) => { const o = document.createElement('option'); o.value = v; s.appendChild(o); });
  return s;
}

const values = (s) => s.options.map((o) => o.value);
const CLAUDE = ['', 'default', 'acceptEdits', 'auto', 'manual', 'dontAsk', 'plan', 'bypassPermissions'];
const CODEX = ['', 'default', 'full_auto', 'bypass', 'approve_for_me', 'custom'];

test('the launch dialog’s permission field follows the provider and sends a Codex pair as <sandbox>:<approval>', () => {
  const { document, L } = load();
  const host = document.createElement('form');
  const provider = select(document, 'provider', ['claude', 'codex']);
  host.appendChild(provider);
  const field = L.permissionField('claude', '', 'permission_mode', 'provider');
  host.appendChild(field.node);
  field.mount(host);
  const mode = host.querySelector('select[name="permission_mode"]');
  const sandbox = host.querySelector('select[name="permission_mode_sandbox"]');
  const approval = host.querySelector('select[name="permission_mode_approval"]');
  assert.strictEqual(field.labelFor, mode);
  assert.deepStrictEqual(values(mode), CLAUDE);
  assert.strictEqual(field.get(), '');
  assert.ok(sandbox.hidden && approval.hidden);
  mode.value = 'dontAsk';
  assert.strictEqual(field.get(), 'dontAsk');

  provider.value = 'codex';
  provider.fire('change');
  assert.deepStrictEqual(values(mode), CODEX);
  assert.deepStrictEqual(values(sandbox), ['read-only', 'workspace-write', 'danger-full-access']);
  assert.deepStrictEqual(values(approval), ['on-request', 'never']);
  assert.strictEqual(field.get(), '');
  mode.value = 'approve_for_me';
  assert.strictEqual(field.get(), 'approve_for_me');
  mode.value = 'custom';
  mode.fire('change');
  assert.ok(!sandbox.hidden && !approval.hidden);
  sandbox.value = 'workspace-write';
  approval.value = 'never';
  assert.strictEqual(field.get(), 'workspace-write:never');
  sandbox.value = 'read-only';
  approval.value = 'on-request';
  assert.strictEqual(field.get(), 'read-only:on-request');

  provider.value = 'claude';
  provider.fire('change');
  assert.deepStrictEqual(values(mode), CLAUDE);
  assert.strictEqual(field.get(), '');
  assert.ok(sandbox.hidden && approval.hidden);
});

test('a project setting shows a stored pair as its sandbox and approval, with no project default to choose', () => {
  const { L } = load();
  const field = L.permissionField('codex', 'danger-full-access:on-request', 'codex_permission_mode', null, 'Codex permission mode');
  const [mode, sandbox, approval] = field.node.children;
  assert.deepStrictEqual(values(mode), CODEX.slice(1));
  assert.strictEqual(mode.value, 'custom');
  assert.strictEqual(sandbox.value, 'danger-full-access');
  assert.strictEqual(approval.value, 'on-request');
  assert.ok(!sandbox.hidden && !approval.hidden);
  assert.strictEqual(field.get(), 'danger-full-access:on-request');
  assert.strictEqual(L.permissionField('codex', 'full_auto', 'codex_permission_mode').get(), 'full_auto');
  assert.strictEqual(L.permissionField('claude', 'auto', 'claude_permission_mode').get(), 'auto');
});

test('the field’s label names its mode menu, and the sandbox and approval menus carry their own names', () => {
  const { L, UI } = load();
  const field = L.permissionField('codex', '', 'permission_mode');
  const group = UI.fieldGroup([field]);
  const label = group.node.querySelector('label');
  const mode = group.node.querySelector('select[name="permission_mode"]');
  assert.ok(mode.id);
  assert.strictEqual(label.getAttribute('for'), mode.id);
  assert.strictEqual(group.node.querySelector('select[name="permission_mode_sandbox"]').getAttribute('aria-label'), 'Codex sandbox');
  assert.strictEqual(group.node.querySelector('select[name="permission_mode_approval"]').getAttribute('aria-label'), 'Codex approval');
});

test('the Launch dialog prefills a Codex pair, follows its provider menu and sends the mode', () => {
  const { S, UI } = load();
  const ctx = { machines: [{ name: 'alpha', reachable: true }], projects: [{ slug: 'example', name: 'Example' }] };
  const fields = S.launchFields(ctx, { machine: 'alpha', project: 'example', provider: 'codex', permission_mode: 'workspace-write:never' });
  const group = UI.fieldGroup(fields);
  const v = group.values();
  assert.strictEqual(v.provider, 'codex');
  assert.strictEqual(v.permission_mode, 'workspace-write:never');
  assert.strictEqual(S.launchRequest(v).permission_mode, 'workspace-write:never');

  const provider = group.node.querySelector('select[name="provider"]');
  provider.value = 'claude';
  provider.fire('change');
  const mode = group.node.querySelector('select[name="permission_mode"]');
  assert.deepStrictEqual(values(mode), CLAUDE);
  mode.value = 'plan';
  assert.strictEqual(S.launchRequest(group.values()).permission_mode, 'plan');
  mode.value = '';
  assert.ok(!('permission_mode' in S.launchRequest(group.values())));
});

test('the Launch dialog offers a project\'s streams by ID, and leaves the field out for a project without', () => {
  const { S, UI } = load();
  const projects = [
    { slug: 'shop', name: 'Shop', streams: [{ id: 'S1', slug: 'billing', name: 'Billing' }, { id: 'S2', slug: 'web', name: 'Web' }] },
    { slug: 'docs', name: 'Docs', streams: [] },
  ];
  const ctx = { machines: [{ name: 'alpha', reachable: true }], projects };
  const group = UI.fieldGroup(S.launchFields(ctx, { machine: 'alpha', project: 'shop', provider: 'claude' }));
  const stream = group.node.querySelector('select[name="stream"]');
  assert.deepStrictEqual(values(stream), ['', 'S1', 'S2']);
  assert.ok(!('stream' in S.launchRequest(group.values())), 'No stream sends none');
  stream.value = 'S1';
  assert.strictEqual(S.launchRequest(group.values()).stream, 'S1');
  const plain = UI.fieldGroup(S.launchFields(ctx, { machine: 'alpha', project: 'docs', provider: 'claude' }));
  assert.strictEqual(plain.node.querySelector('select[name="stream"]'), null);
  assert.ok(!('stream' in S.launchRequest(plain.values())));
});

test('a schedule\'s Launch tab offers no stream, which a schedule\'s launch does not take', () => {
  const { S, UI } = load();
  const X = require('./schedules.js');
  const ctx = { machines: [{ name: 'alpha', reachable: true }], projects: [{ slug: 'shop', name: 'Shop', streams: [{ id: 'S1', slug: 'billing', name: 'Billing' }] }] };
  const group = UI.fieldGroup(S.launchFields(ctx, { machine: 'alpha', project: 'shop', provider: 'claude' }, X.LAUNCH_FIELDS));
  assert.strictEqual(group.node.querySelector('select[name="stream"]'), null);
  assert.strictEqual(group.node.querySelector('select[name="role"]'), null);
  assert.ok(!('stream' in S.launchRequest(group.values())));
});
