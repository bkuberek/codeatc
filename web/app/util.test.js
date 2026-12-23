'use strict';
const test = require('node:test');
const assert = require('node:assert');
const U = require('./util.js');

test('ansiSegments reads colours and emphasis into classes and drops other escapes', () => {
  const segs = U.ansiSegments('plain \x1b[1;31mred bold\x1b[0m \x1b[38;5;3mpalette\x1b[0m \x1b[38;5;200mhigh\x1b[0m\x1b[2J\x1b]0;title\x07 end');
  assert.deepStrictEqual(segs.map((s) => s.text), ['plain ', 'red bold', ' ', 'palette', ' high end']);
  assert.strictEqual(segs[0].cls, '');
  assert.strictEqual(segs[1].cls, 'a-bold a-fg1');
  assert.strictEqual(segs[3].cls, 'a-fg3');
  assert.strictEqual(segs[4].cls, '', 'a colour past the 16 of the palette keeps no colour');
});

test('ansiSegments never produces markup: text stays text', () => {
  const segs = U.ansiSegments('<script>alert(1)</script>\x1b[32m<b>x</b>');
  assert.strictEqual(segs.map((s) => s.text).join(''), '<script>alert(1)</script><b>x</b>');
});

test('sortSessions puts what waits for a person first, then the busiest', () => {
  const list = [
    { lane_id: 'a', state: 'idle', state_at: 5 },
    { lane_id: 'b', state: 'working', state_at: 1, last_activity_at: 9 },
    { lane_id: 'c', state: 'waiting_for_input', state_at: 1 },
    { lane_id: 'd', state: 'working', state_at: 1, last_activity_at: 20 },
    { lane_id: 'e', state: 'ended', state_at: 99 },
  ];
  assert.deepStrictEqual(U.sortSessions(list).map((s) => s.lane_id), ['c', 'd', 'b', 'a', 'e']);
});

test('ulid is 26 Crockford characters, sorted by time', () => {
  const fixed = (bytes) => bytes.fill(7);
  const a = U.ulid(1700000000000, fixed);
  const b = U.ulid(1700000001000, fixed);
  assert.match(a, /^[0-9A-HJKMNP-TV-Z]{26}$/);
  assert.ok(a < b);
});

test('formatting of time and size', () => {
  assert.strictEqual(U.ago(1000, 1000 + 3 * 60000), '3m');
  assert.strictEqual(U.ago(null, 5), 'never');
  assert.strictEqual(U.until(10000 + 90 * 60000, 10000), '1h 30m');
  assert.strictEqual(U.bytes(2048), '2.0 KiB');
  assert.strictEqual(U.query({ a: 'x y', b: '', c: ['1', '2'] }), '?a=x%20y&c=1&c=2');
  assert.strictEqual(U.tail('/home/user/development/o/r', 2), 'o/r');
});

test('reportText pretty-prints a report and answers nothing for an empty one', () => {
  assert.strictEqual(U.reportText({ a: 1, b: { c: [2] } }), '{\n  "a": 1,\n  "b": {\n    "c": [\n      2\n    ]\n  }\n}');
  assert.strictEqual(U.reportText({}), '');
  assert.strictEqual(U.reportText(null), '');
});

test('setText writes only a change, so a refresh leaves an unchanged node alone', () => {
  const node = { textContent: 'same' };
  assert.strictEqual(U.setText(node, 'same'), false);
  assert.strictEqual(U.setText(node, 'new'), true);
  assert.strictEqual(node.textContent, 'new');
});

test('copyTo writes the text and answers whether the clipboard took it', async () => {
  const written = [];
  assert.strictEqual(await U.copyTo({ writeText: (t) => { written.push(t); return Promise.resolve(); } }, 'json'), true);
  assert.deepStrictEqual(written, ['json']);
  assert.strictEqual(await U.copyTo({ writeText: () => Promise.reject(new Error('denied')) }, 'x'), false);
  assert.strictEqual(await U.copyTo(undefined, 'x'), false);
});

test('tokens are written short', () => {
  assert.strictEqual(U.tokens(536000), '536k');
  assert.strictEqual(U.tokens(1000000), '1M');
  assert.strictEqual(U.tokens(19885), '19.9k');
  assert.strictEqual(U.tokens(475000), '475k');
  assert.strictEqual(U.tokens(950), '950');
});

test('contextInfo gives the label, tooltip and level, and nothing while unknown', () => {
  const c = U.contextInfo({ context_pct: 53.6, context_used_tokens: 536000, context_window_tokens: 1000000 });
  assert.deepStrictEqual(c, { pct: 54, level: 'ok', label: 'ctx 54%', tip: '536k of 1M tokens' });
  assert.strictEqual(U.contextInfo({ context_pct: 59.6, context_window_tokens: 200000, context_used_tokens: 1 }).level, 'warn');
  assert.strictEqual(U.contextInfo({ context_pct: 80, context_window_tokens: 200000, context_used_tokens: 160000 }).level, 'hot');
  assert.strictEqual(U.contextInfo({ context_pct: null, context_window_tokens: null, context_used_tokens: null }), null);
  assert.strictEqual(U.contextInfo({}), null);
});

const ids = (list) => list.map((s) => s.lane_id);
const noProject = () => '';

test('orderSessions by context puts the fullest first and unknown last, in either direction', () => {
  const list = [
    { lane_id: 'a', state: 'idle', state_at: 1 },
    { lane_id: 'b', state: 'idle', state_at: 2, context_pct: 20, context_window_tokens: 1000, context_used_tokens: 200 },
    { lane_id: 'c', state: 'idle', state_at: 3, context_pct: 80, context_window_tokens: 1000, context_used_tokens: 800 },
  ];
  assert.deepStrictEqual(ids(U.orderSessions(list, 'context', 'desc', noProject)), ['c', 'b', 'a']);
  assert.deepStrictEqual(ids(U.orderSessions(list, 'context', 'asc', noProject)), ['b', 'c', 'a']);
});

test('orderSessions by project is A to Z, sessions with none last, default order within a project', () => {
  const names = { p1: 'beta', p2: 'alpha' };
  const list = [
    { lane_id: 'a', state: 'idle', state_at: 1, project_id: 'p1' },
    { lane_id: 'b', state: 'working', state_at: 1, last_activity_at: 5 },
    { lane_id: 'c', state: 'idle', state_at: 9, project_id: 'p2' },
    { lane_id: 'd', state: 'working', state_at: 1, last_activity_at: 5, project_id: 'p1' },
  ];
  const byProject = (s) => names[s.project_id];
  assert.deepStrictEqual(ids(U.orderSessions(list, 'project', 'asc', byProject)), ['c', 'd', 'a', 'b']);
  assert.deepStrictEqual(ids(U.orderSessions(list, 'project', 'desc', byProject)), ['d', 'a', 'c', 'b']);
});

test('orderSessions by name ignores case and reads numbers as numbers', () => {
  const list = ['w10', 'W2', 'alpha', 'w1'].map((title, i) => ({ lane_id: title, title, state: 'idle', state_at: i }));
  assert.deepStrictEqual(ids(U.orderSessions(list, 'name', 'asc', noProject)), ['alpha', 'w1', 'W2', 'w10']);
  assert.deepStrictEqual(ids(U.orderSessions(list, 'name', 'desc', noProject)), ['w10', 'W2', 'w1', 'alpha']);
});

test('orderSessions by running time puts the longest running first and ended sessions last', () => {
  const list = [
    { lane_id: 'new', state: 'idle', state_at: 1, process_started_at: 5000 },
    { lane_id: 'old', state: 'idle', state_at: 1, started_at: 1000 },
    { lane_id: 'done', state: 'ended', state_at: 1, process_started_at: 10, ended_at: 20 },
    { lane_id: 'unknown', state: 'idle', state_at: 1 },
  ];
  assert.deepStrictEqual(ids(U.orderSessions(list, 'running', 'desc', noProject)), ['old', 'new', 'unknown', 'done']);
  assert.deepStrictEqual(ids(U.orderSessions(list, 'running', 'asc', noProject)), ['new', 'old', 'unknown', 'done']);
});

test('orderSessions keeps the default order for the default or an unknown order', () => {
  const list = [{ lane_id: 'a', state: 'idle', state_at: 1 }, { lane_id: 'b', state: 'working', state_at: 1 }];
  assert.deepStrictEqual(ids(U.orderSessions(list, 'default', 'asc', noProject)), ['b', 'a']);
  assert.deepStrictEqual(ids(U.orderSessions(list, 'nonsense', 'asc', noProject)), ['b', 'a']);
});

test('sortChoice repairs a stored choice', () => {
  assert.deepStrictEqual(U.sortChoice(null).order, 'default');
  assert.strictEqual(U.sortChoice({ order: 'bogus' }).order, 'default');
  const c = U.sortChoice({ order: 'name', dirs: { name: 'desc', context: 'sideways' } });
  assert.strictEqual(c.order, 'name');
  assert.strictEqual(c.dirs.name, 'desc');
  assert.strictEqual(c.dirs.context, 'desc');
  assert.strictEqual(c.dirs.project, 'asc');
});

test('projectHue gives a project the same hue every time, from its slug', () => {
  const hue = U.projectHue('ropeshift');
  assert.ok(Number.isInteger(hue) && hue >= 35 && hue < 325, 'clear of the reds');
  assert.strictEqual(U.projectHue('ropeshift'), hue);
  assert.notStrictEqual(U.projectHue('atc-tower'), hue);
  assert.strictEqual(U.projectHue(''), U.projectHue(null));
});

// WCAG 2.1 relative luminance and contrast ratio of '#rrggbb' colours.
function luminance(hex) {
  const lin = [1, 3, 5].map((i) => {
    const v = parseInt(hex.slice(i, i + 2), 16) / 255;
    return v <= 0.04045 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4);
  });
  return 0.2126 * lin[0] + 0.7152 * lin[1] + 0.0722 * lin[2];
}
function contrast(a, b) {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}

// cssColors reads the values of a colour token of usage.css, which both pages build on, in the order they appear: the
// light scheme's, then the dark one's when it has its own. themeColor wants both.
const usageCSS = require('node:fs').readFileSync(require('node:path').join(__dirname, '../usage/usage.css'), 'utf8');
function cssColors(name) {
  return [...usageCSS.matchAll(new RegExp('--' + name + ':\\s*(#[0-9a-fA-F]{6})', 'g'))].map((m) => m[1].toLowerCase());
}
function themeColor(name) {
  const found = cssColors(name);
  assert.strictEqual(found.length, 2, '--' + name + ' has a light and a dark value');
  return found;
}

// over is a colour at an opacity over a background, as color-mix(in srgb, colour N%, transparent) paints it.
function over(hex, alpha, background) {
  const ch = (c, i) => parseInt(c.slice(i, i + 2), 16);
  return '#' + [1, 3, 5].map((i) => Math.round(ch(hex, i) * alpha + ch(background, i) * (1 - alpha)).toString(16).padStart(2, '0')).join('');
}

test('normalizeColor takes #rrggbb in either case and blanks around it, and nothing else', () => {
  assert.strictEqual(U.normalizeColor(' #A1B2c3 '), '#a1b2c3');
  assert.strictEqual(U.normalizeColor('#2563eb'), '#2563eb');
  assert.strictEqual(U.normalizeColor(''), '');
  assert.strictEqual(U.normalizeColor(null), '');
  assert.strictEqual(U.normalizeColor(undefined), '');
  for (const bad of ['2563eb', '#256', '#2563eg', '#2563eb0', 'blue', '# 2563eb']) assert.strictEqual(U.normalizeColor(bad), null, bad);
});

test('PROJECT_COLORS are about ten distinct colours, each at least 3:1 against the panels and pages of both themes', () => {
  assert.ok(U.PROJECT_COLORS.length >= 8 && U.PROJECT_COLORS.length <= 12);
  const surfaces = themeColor('panel').concat(themeColor('bg'));
  const seen = new Set();
  for (const { name, color } of U.PROJECT_COLORS) {
    assert.ok(name, 'a preset has a name');
    assert.strictEqual(U.normalizeColor(color), color, name + ' is stored as it is: lowercase #rrggbb');
    assert.ok(!seen.has(color), name + ' is offered once');
    seen.add(color);
    for (const surface of surfaces) {
      assert.ok(contrast(color, surface) >= 3, name + ' ' + color + ' against ' + surface + ' is ' + contrast(color, surface).toFixed(2) + ':1');
    }
  }
});

test('oklch gives the lightness, chroma and hue of a colour', () => {
  const white = U.oklch('#ffffff');
  assert.ok(Math.abs(white.l - 1) < 1e-3 && white.c < 1e-3);
  const red = U.oklch('#ff0000');
  assert.ok(Math.abs(red.l - 0.628) < 2e-3 && Math.abs(red.c - 0.258) < 2e-3 && Math.abs(red.h - 29.2) < 0.5, JSON.stringify(red));
  const blue = U.oklch('#2563eb');
  assert.ok(blue.h > 255 && blue.h < 270, 'blue is near 263 degrees: ' + blue.h);
  assert.ok(U.oklch('#64748b').c < 0.11, 'slate is nearly grey');
});

test('the providers\' brand colours are Anthropic orange and OpenAI green, the same in both schemes', () => {
  assert.deepStrictEqual(cssColors('claude'), ['#d97757']);
  assert.deepStrictEqual(cssColors('codex'), ['#10a37f']);
});

test('a provider label\'s text is at least 4.5:1 on its tint and on the panels and pages of both schemes', () => {
  const tint = Number((usageCSS.match(/\.prov \{[^}]*color-mix\(in srgb, var\(--prov, var\(--muted\)\) (\d+)%, transparent\)/) || [])[1]) / 100;
  assert.ok(tint > 0 && tint < 0.3, 'the label is a light tint of the brand: ' + tint);
  const surfaces = { light: [themeColor('panel')[0], themeColor('bg')[0]], dark: [themeColor('panel')[1], themeColor('bg')[1]] };
  for (const provider of ['claude', 'codex']) {
    const brand = cssColors(provider)[0];
    const inks = themeColor(provider + '-ink');
    ['light', 'dark'].forEach((scheme, i) => {
      for (const surface of surfaces[scheme]) {
        for (const background of [surface, over(brand, tint, surface)]) {
          const ratio = contrast(inks[i], background);
          assert.ok(ratio >= 4.5, provider + ' ink ' + inks[i] + ' on ' + background + ' (' + scheme + ') is ' + ratio.toFixed(2) + ':1');
        }
      }
    });
  }
});
