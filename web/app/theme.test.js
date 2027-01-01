'use strict';
// The themes' contrast (console-api.md, "Themes"): every text and shape pair of the light and the dark theme, read from
// the style sheets themselves, against WCAG 2.1 AA: 4.5:1 for text, 3:1 for the shapes that carry meaning (state dots,
// bars, focus rings, chart lines, project dots). The tokens are resolved as a browser would: usage.css and then app.css,
// the :root of the light theme, and the dark theme's :root inside @media (prefers-color-scheme: dark) over it.
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const U = require('./util.js');

// usage.css, app.css, then radar.css: the radar's own rules, which the display toggles' test reads.
const sheets = [path.join(__dirname, '../usage/usage.css'), path.join(__dirname, 'app.css'), path.join(__dirname, 'radar.css')].map((f) => fs.readFileSync(f, 'utf8'));

// rootBlocks returns the declarations of the :root rules of a sheet: those outside any @media, and those inside the dark
// scheme's @media.
function rootBlocks(css) {
  const out = { light: {}, dark: {} };
  const clean = css.replace(/\/\*[\s\S]*?\*\//g, '');
  const read = (body, into) => {
    for (const m of body.matchAll(/(--[\w-]+)\s*:\s*([^;]+);/g)) into[m[1]] = m[2].trim();
  };
  let depth = 0, media = null;
  for (let i = 0; i < clean.length; i++) {
    const rest = clean.slice(i);
    const darkMedia = rest.match(/^@media\s*\(prefers-color-scheme:\s*dark\)\s*\{/);
    if (darkMedia && depth === 0) { media = 'dark'; depth = 1; i += darkMedia[0].length - 1; continue; }
    const root = rest.match(/^:root\s*\{([^}]*)\}/);
    if (root && (depth === 0 || media === 'dark')) {
      read(root[1], depth === 0 ? out.light : out.dark);
      i += root[0].length - 1;
      continue;
    }
    if (clean[i] === '{') depth++;
    if (clean[i] === '}') { depth--; if (depth === 0) media = null; }
  }
  return out;
}

const tokens = { light: {}, dark: {} };
for (const css of sheets) {
  const b = rootBlocks(css);
  Object.assign(tokens.light, b.light);
  Object.assign(tokens.dark, b.dark);
}
tokens.dark = Object.assign({}, tokens.light, tokens.dark);

// --- colour arithmetic ---

function hexToRgb(hex) { return [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16)); }
function rgbToHex(rgb) { return '#' + rgb.map((v) => Math.max(0, Math.min(255, Math.round(v))).toString(16).padStart(2, '0')).join(''); }
function luminance(hex) {
  const lin = hexToRgb(hex).map((v) => { v /= 255; return v <= 0.04045 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); });
  return 0.2126 * lin[0] + 0.7152 * lin[1] + 0.0722 * lin[2];
}
function contrast(a, b) {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}
// mix is color-mix(in srgb, a p, b): with b transparent, a at opacity p over the given background.
function mix(a, p, b) {
  const x = hexToRgb(a), y = hexToRgb(b);
  return rgbToHex(x.map((v, i) => v * p + y[i] * (1 - p)));
}
// fromOklch is an OKLCH colour in sRGB, clipped to the gamut as a browser does for a colour it cannot show.
function fromOklch(l, c, h) {
  const a = c * Math.cos(h * Math.PI / 180), b = c * Math.sin(h * Math.PI / 180);
  const l_ = Math.pow(l + 0.3963377774 * a + 0.2158037573 * b, 3);
  const m_ = Math.pow(l - 0.1055613458 * a - 0.0638541728 * b, 3);
  const s_ = Math.pow(l - 0.0894841775 * a - 1.2914855480 * b, 3);
  const lin = [
    4.0767416621 * l_ - 3.3077115913 * m_ + 0.2309699292 * s_,
    -1.2684380046 * l_ + 2.6097574011 * m_ - 0.3413193965 * s_,
    -0.0041960863 * l_ - 0.7034186147 * m_ + 1.7076147010 * s_,
  ];
  return rgbToHex(lin.map((v) => { v = Math.max(0, Math.min(1, v)); return 255 * (v <= 0.0031308 ? 12.92 * v : 1.055 * Math.pow(v, 1 / 2.4) - 0.055); }));
}

// color resolves a token of a theme to '#rrggbb': var() references, hex, and color-mix over a colour.
function color(theme, value) {
  value = value.trim();
  const ref = value.match(/^var\((--[\w-]+)\)$/);
  if (ref) {
    assert.ok(ref[1] in tokens[theme], ref[1] + ' is defined in the ' + theme + ' theme');
    return color(theme, tokens[theme][ref[1]]);
  }
  if (/^#[0-9a-f]{6}$/i.test(value)) return value.toLowerCase();
  const m = value.match(/^color-mix\(in srgb, (.+) (\d+)%, (.+)\)$/);
  if (m) return mix(color(theme, m[1]), Number(m[2]) / 100, color(theme, m[3]));
  throw new Error('cannot read the colour ' + value + ' of the ' + theme + ' theme');
}
function tok(theme, name) { return color(theme, 'var(--' + name + ')'); }
function num(theme, name) { return Number(tokens[theme]['--' + name]); }

const THEMES = ['light', 'dark'];
const results = [];
function check(theme, what, fg, bg, min) {
  const ratio = contrast(fg, bg);
  results.push({ theme, what, ratio, min });
  assert.ok(ratio >= min, theme + ': ' + what + ' ' + fg + ' on ' + bg + ' is ' + ratio.toFixed(2) + ':1, want ' + min + ':1');
}

test('both themes define every role', () => {
  const roles = ['bg', 'panel', 'panel-2', 'bar', 'ink', 'ink-2', 'muted', 'line', 'line-strong', 'field-line', 'accent', 'on-accent',
    'accent-ink', 'accent-line', 'link', 'focus', 'ok', 'ok-ink', 'warn', 'warn-ink', 'bad', 'bad-ink', 'on-bad', 'info', 'info-ink', 'dim',
    'screen-bg', 'screen-ink', 'claude', 'codex', 'claude-ink', 'codex-ink'];
  for (const theme of THEMES) for (const role of roles) assert.match(tok(theme, role), /^#[0-9a-f]{6}$/, theme + ' --' + role);
  assert.notStrictEqual(tok('light', 'bg'), tok('dark', 'bg'), 'the dark theme has its own page');
  assert.strictEqual(tok('dark', 'bg'), '#070b14', 'the dark page is Night');
  assert.strictEqual(tok('light', 'bg'), '#f4f6fb', 'the light page is Paper');
});

test('text is at least 4.5:1 on every surface it sits on, in both themes', () => {
  for (const theme of THEMES) {
    const surfaces = ['bg', 'panel', 'panel-2', 'bar'].map((s) => [s, tok(theme, s)]);
    for (const text of ['ink', 'ink-2', 'muted', 'link', 'accent-ink', 'ok-ink', 'warn-ink', 'bad-ink', 'info-ink']) {
      for (const [name, bg] of surfaces) check(theme, '--' + text + ' on --' + name, tok(theme, text), bg, 4.5);
    }
    check(theme, 'a primary button', tok(theme, 'on-accent'), tok(theme, 'accent'), 4.5);
    check(theme, 'a danger button', tok(theme, 'on-bad'), tok(theme, 'bad'), 4.5);
    check(theme, 'a toast', tok(theme, 'bg'), tok(theme, 'ink'), 4.5);
    check(theme, 'the screen', tok(theme, 'screen-ink'), tok(theme, 'screen-bg'), 4.5);
  }
});

test('a badge, a chip, a banner and the tab bar keep their text at 4.5:1 on their tints', () => {
  for (const theme of THEMES) {
    const panel = tok(theme, 'panel');
    for (const kind of ['ok', 'warn', 'bad', 'info']) {
      check(theme, 'a ' + kind + ' badge', tok(theme, kind + '-ink'), mix(tok(theme, kind), 0.12, panel), 4.5);
    }
    check(theme, 'a muted badge', tok(theme, 'muted'), tok(theme, 'panel-2'), 4.5);
    check(theme, 'an active chip', tok(theme, 'ink'), mix(tok(theme, 'accent'), 0.14, panel), 4.5);
    check(theme, 'a banner', tok(theme, 'ink'), mix(tok(theme, 'warn'), 0.15, panel), 4.5);
    check(theme, 'the active tab', tok(theme, 'accent-ink'), mix(tok(theme, 'accent'), 0.22, tok(theme, 'bar')), 4.5);
    check(theme, 'an owner row of Needs attention', tok(theme, 'ink'), mix(tok(theme, 'warn'), 0.08, panel), 4.5);
    check(theme, 'an owner row of Needs attention under the pointer', tok(theme, 'ink'), mix(tok(theme, 'warn'), 0.15, panel), 4.5);
    check(theme, 'a selected row', tok(theme, 'ink'), mix(tok(theme, 'accent'), 0.14, panel), 4.5);
  }
});

test('the shapes that carry meaning are at least 3:1 on the page and on a panel', () => {
  for (const theme of THEMES) {
    for (const shape of ['ok', 'warn', 'bad', 'info', 'dim', 'accent-line', 'focus', 'field-line']) {
      for (const s of ['bg', 'panel']) check(theme, '--' + shape + ' on --' + s, tok(theme, shape), tok(theme, s), 3);
    }
    for (let i = 1; i <= 8; i++) check(theme, 'chart series ' + i, tok(theme, 'chart-' + i), tok(theme, 'panel'), 3);
    check(theme, 'a chart axis label', tok(theme, 'chart-ink'), tok(theme, 'panel'), 4.5);
  }
});

test('the terminal colours are readable on the Night screen', () => {
  const screen = tok('dark', 'screen-bg');
  assert.strictEqual(tok('light', 'screen-bg'), screen, 'a screen is Night in both themes');
  for (let i = 1; i <= 15; i++) if (i !== 8) check('screen', 'ANSI colour ' + i, tok('dark', 'ansi-' + i), screen, 4.5);
  check('screen', 'ANSI bright black (dim text)', tok('dark', 'ansi-8'), screen, 4.5);
});

test('a project in the hue of its slug keeps its chip text at 4.5:1 and its dot at 3:1, in both themes', () => {
  for (const theme of THEMES) {
    const l = num(theme, 'proj-l'), c = num(theme, 'proj-c'), dotL = num(theme, 'proj-dot-l'), a = num(theme, 'proj-bg-a');
    for (const surface of ['bg', 'panel']) {
      const bg = tok(theme, surface);
      for (let h = 35; h <= 324; h += 1) {
        const chip = mix(fromOklch(0.62, 0.14, h), a, bg);
        check(theme, 'a project chip at hue ' + h + ' on --' + surface, fromOklch(l, c, h), chip, 4.5);
        check(theme, 'a project dot at hue ' + h + ' on --' + surface, fromOklch(dotL, 0.17, h), bg, 3);
      }
    }
  }
});

test('PROJECT_COLORS are about ten distinct colours, each at least 3:1 against the panels and pages of both themes', () => {
  assert.ok(U.PROJECT_COLORS.length >= 8 && U.PROJECT_COLORS.length <= 12);
  const seen = new Set();
  for (const { name, color: c } of U.PROJECT_COLORS) {
    assert.ok(name, 'a preset has a name');
    assert.strictEqual(U.normalizeColor(c), c, name + ' is stored as it is: lowercase #rrggbb');
    assert.ok(!seen.has(c), name + ' is offered once');
    seen.add(c);
    for (const theme of THEMES) for (const s of ['panel', 'bg']) check(theme, 'the preset ' + name, c, tok(theme, s), 3);
  }
});

test('the providers\' brand colours are Anthropic orange and a violet for Codex, the same in both schemes', () => {
  for (const theme of THEMES) {
    assert.strictEqual(tok(theme, 'claude'), '#d97757');
    assert.strictEqual(tok(theme, 'codex'), '#a463f2');
    for (const s of ['panel', 'bg']) check(theme, 'the codex dot', tok(theme, 'codex'), tok(theme, s), 3);
  }
});

// cvd simulates colour vision deficiency on a colour (Machado, Oliveira and Fernandes 2009, severity 1: the matrices
// act on linear RGB) and answers it in linear RGB; difference is the distance of two colours in Oklab, times 100.
const CVD = {
  protanopia: [[0.152286, 1.052583, -0.204868], [0.114503, 0.786281, 0.099216], [-0.003882, -0.048116, 1.051998]],
  deuteranopia: [[0.367322, 0.860646, -0.227968], [0.280085, 0.672501, 0.047413], [-0.01182, 0.04294, 0.968881]],
  tritanopia: [[1.255528, -0.076749, -0.178779], [-0.078411, 0.930809, 0.147602], [0.004733, 0.691367, 0.3039]],
};
function linear(hex) { return hexToRgb(hex).map((v) => { v /= 255; return v <= 0.04045 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); }); }
function oklab([r, g, b]) {
  const l = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b), m = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b), sv = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b);
  return [0.2104542553 * l + 0.793617785 * m - 0.0040720468 * sv, 1.9779984951 * l - 2.428592205 * m + 0.4505937099 * sv, 0.0259040371 * l + 0.7827717662 * m - 0.808675766 * sv];
}
function difference(a, b, deficiency) {
  const seen = (hex) => { const lin = linear(hex); return deficiency ? CVD[deficiency].map((row) => row[0] * lin[0] + row[1] * lin[1] + row[2] * lin[2]) : lin; };
  const x = oklab(seen(a)), y = oklab(seen(b));
  return 100 * Math.hypot(x[0] - y[0], x[1] - y[1], x[2] - y[2]);
}

test('Codex\'s colour is told from Claude Code\'s and from the states it sits beside under protanopia, deuteranopia and tritanopia', () => {
  // The states a provider's dot sits beside: Radar (working), Beacon (waiting), Ground stop (errors), at both shades of
  // each. Sky (starting) is blue like violet, so it is held to less and the dot's shape and the labels carry the rest.
  const near = { 'Claude Code': ['claude'], Radar: ['radar-400', 'radar-600'], Beacon: ['beacon-400', 'beacon-600'], 'Ground stop': ['red-400', 'red-700'] };
  const sky = ['sky-400', 'sky-700'];
  for (const theme of THEMES) {
    const codex = tok(theme, 'codex');
    for (const deficiency of [null, 'protanopia', 'deuteranopia', 'tritanopia']) {
      for (const [name, tokensOf] of Object.entries(near)) {
        for (const t of tokensOf) assert.ok(difference(codex, tok(theme, t), deficiency) >= 12, 'Codex and ' + name + ' (' + t + ') under ' + (deficiency || 'normal vision') + ': ' + difference(codex, tok(theme, t), deficiency).toFixed(1));
      }
      for (const t of sky) assert.ok(difference(codex, tok(theme, t), deficiency) >= 7, 'Codex and Sky (' + t + ') under ' + (deficiency || 'normal vision') + ': ' + difference(codex, tok(theme, t), deficiency).toFixed(1));
    }
  }
});

test('a provider label\'s text is at least 4.5:1 on its tint and on the panels and pages of both schemes', () => {
  const tint = Number((sheets[0].match(/\.prov \{[^}]*color-mix\(in srgb, var\(--prov, var\(--muted\)\) (\d+)%, transparent\)/) || [])[1]) / 100;
  assert.ok(tint > 0 && tint < 0.3, 'the label is a light tint of the brand: ' + tint);
  for (const theme of THEMES) {
    for (const provider of ['claude', 'codex']) {
      for (const s of ['panel', 'bg']) {
        const surface = tok(theme, s);
        for (const background of [surface, mix(tok(theme, provider), tint, surface)]) {
          check(theme, provider + ' label', tok(theme, provider + '-ink'), background, 4.5);
        }
      }
    }
  }
});

test.after(() => {
  if (!process.env.ATC_CONTRAST_REPORT) return;
  const worst = {};
  for (const r of results) {
    const key = r.theme + ' ' + r.what.replace(/ at hue \d+/, '');
    if (!worst[key] || r.ratio < worst[key].ratio) worst[key] = r;
  }
  for (const key of Object.keys(worst).sort()) console.log(key.padEnd(60) + ' ' + worst[key].ratio.toFixed(2) + ':1 (min ' + worst[key].min + ')');
});


test('radar display toggles distinguish on and off with readable text and borders in both themes', () => {
  const css = sheets[2];
  const overlay = css.match(/\.radar-toolbar-controls \{[^}]*background: rgba\(([^)]+)\)/)[1].split(',').map(Number);
  const night = mix(rgbToHex(overlay.slice(0, 3)), overlay[3], '#0d1a2b');
  const states = {};
  for (const state of ['true', 'false']) {
    const rule = css.match(new RegExp('\\.radar-display-controls \\.chip\\[aria-pressed="' + state + '"\\] \\{([^}]+)\\}'))[1];
    const fg = rule.match(/(?:^|;)\s*color: (#[0-9a-f]{6})/)[1];
    const border = rule.match(/border-color: (#[0-9a-f]{6})/)[1];
    const bg = rule.match(/background: ([^;]+);/)[1];
    states[state] = { fg, border, bg };
    for (const theme of THEMES) {
      check(theme, 'radar toggle ' + state + ' text', fg, bg === 'transparent' ? night : bg, 4.5);
      check(theme, 'radar toggle ' + state + ' border', border, night, 3);
    }
  }
  assert.notStrictEqual(states.true.bg, states.false.bg);
  assert.notStrictEqual(states.true.fg, states.false.fg);
});
