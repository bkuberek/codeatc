'use strict';
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

// A tiny document with what the pane view uses: elements, events, a select whose value follows its options as a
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

// loadPane runs util.js, ui.js and pane.js with a stub API whose calls the test settles, and an EventSource that
// counts the streams the page opens and closes.
function loadPane() {
  const document = fakeDOM();
  const streams = [];
  class FakeEventSource {
    constructor(url) { this.url = url; this.readyState = 1; this.closed = false; streams.push(this); }
    addEventListener() {}
    close() { this.closed = true; this.readyState = 2; }
  }
  FakeEventSource.CLOSED = 2;
  const ctx = vm.createContext({ document, console, Date, JSON, Object, Array, String, Math, Promise, setTimeout, clearTimeout, EventSource: FakeEventSource });
  ctx.window = ctx;
  for (const f of ['util.js', 'ui.js']) vm.runInContext(fs.readFileSync(path.join(__dirname, f), 'utf8'), ctx, { filename: f });
  const toasts = [];
  ctx.LabUI.toast = (text, kind) => toasts.push([text, kind]);
  let resolveDetail;
  const inputs = [];
  const pending = [];
  ctx.LabAPI = {
    sessionDetail: () => new Promise((r) => { resolveDetail = r; }),
    paneURL: (lane) => '/v1/sessions/' + lane + '/pane',
    paneInput: (lane, input, observed) => { inputs.push(input); return new Promise((r, j) => pending.push({ r, j })); },
  };
  vm.runInContext(fs.readFileSync(path.join(__dirname, 'pane.js'), 'utf8'), ctx, { filename: 'pane.js' });
  const session = (kind) => ({ session: { lane_id: 'LANE-A', handle: 'alpha-1', name: 'w', machine_name: 'alpha', kind: kind || 'managed', state: 'working' } });
  return { document, P: ctx.LabPane, streams, inputs, pending, toasts, detail: (kind) => resolveDetail(session(kind)) };
}
const tick = () => new Promise((r) => setImmediate(r));

// form, field and button find the pane view's input form, its text field and its Send button.
function parts(host) {
  const form = host.all((e) => e.tagName === 'FORM')[0];
  return { form, field: form.all((e) => e.tagName === 'INPUT')[0], button: form.all((e) => e.tagName === 'BUTTON')[0] };
}
const submitOf = (form) => () => (form.listeners.submit || []).forEach((fn) => fn({ preventDefault() {} }));

test('a second Enter while the first send is out types the text into the session once', async () => {
  const { document, P, inputs, pending, detail } = loadPane();
  const host = document.createElement('main');
  P.paneView(host, { lane: 'LANE-A' });
  detail();
  await tick();
  const { form, field, button } = parts(host);
  const submit = submitOf(form);
  field.value = 'git push --force';
  submit();
  assert.strictEqual(button.disabled, true, 'Send is off while the send is out');
  submit(); // a second Enter (or a double tap on Send) before the console answers the first
  assert.strictEqual(JSON.stringify(inputs), JSON.stringify([{ text: 'git push --force', enter: true }]), 'sent ' + inputs.length + ' times: ' + JSON.stringify(inputs));
  pending[0].r(null); // 204
  await tick();
  assert.strictEqual(field.value, '', 'the sent text is cleared');
  assert.strictEqual(button.disabled, false, 'Send is on again once the console answered');
  field.value = 'next';
  submit();
  assert.strictEqual(JSON.stringify(inputs[1]), JSON.stringify({ text: 'next', enter: true }), 'the next line sends');
});

test('a refused send to an observed session keeps the typed text', async () => {
  const { document, P, inputs, toasts, detail } = loadPane();
  const host = document.createElement('main');
  P.paneView(host, { lane: 'LANE-A' });
  detail('observed');
  await tick();
  const { form, field, button } = parts(host);
  field.value = 'a long instruction the owner typed';
  submitOf(form)();
  await tick();
  assert.strictEqual(inputs.length, 0, 'nothing is sent before the confirmation is ticked');
  assert.match(toasts[0][0], /Tick the confirmation/);
  assert.strictEqual(field.value, 'a long instruction the owner typed', 'the text the owner typed was cleared although nothing was sent');
  assert.strictEqual(button.disabled, false);
});

test('a failed send keeps the typed text and says why', async () => {
  const { document, P, pending, toasts, detail } = loadPane();
  const host = document.createElement('main');
  P.paneView(host, { lane: 'LANE-A' });
  detail();
  await tick();
  const { form, field, button } = parts(host);
  field.value = 'run the tests';
  submitOf(form)();
  pending[0].j(new Error('The machine did not answer.'));
  await tick();
  assert.strictEqual(field.value, 'run the tests', 'a send that failed cleared the text');
  assert.strictEqual(button.disabled, false);
  assert.strictEqual(JSON.stringify(toasts.map((t) => t[0])), JSON.stringify(['The machine did not answer.']));
});

test('text typed while a send is out is kept when it answers', async () => {
  const { document, P, pending, detail } = loadPane();
  const host = document.createElement('main');
  P.paneView(host, { lane: 'LANE-A' });
  detail();
  await tick();
  const { form, field } = parts(host);
  field.value = 'first';
  submitOf(form)();
  field.value = 'first, and then more';
  pending[0].r(null);
  await tick();
  assert.strictEqual(field.value, 'first, and then more');
});

test('the keys stay repeatable while a text send is out', async () => {
  const { document, P, inputs, detail } = loadPane();
  const host = document.createElement('main');
  P.paneView(host, { lane: 'LANE-A' });
  detail();
  await tick();
  const { form, field } = parts(host);
  field.value = 'hello';
  submitOf(form)();
  const up = host.all((e) => e.tagName === 'BUTTON' && e.textContent === '↑')[0];
  up.listeners.click.forEach((fn) => fn({}));
  up.listeners.click.forEach((fn) => fn({}));
  assert.strictEqual(JSON.stringify(inputs.slice(1)), JSON.stringify([{ key: 'Up' }, { key: 'Up' }]));
});
