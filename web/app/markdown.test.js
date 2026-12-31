'use strict';
const test = require('node:test');
const assert = require('node:assert');
const M = require('./markdown.js');

// A tiny document: elements record what is done to them, and one that is given markup throws, which is how the tests
// prove that nothing is built from a string of HTML.
function fakeDocument() {
  function element(tag) {
    const el = {
      nodeName: tag.toUpperCase(), tag, attrs: {}, children: [], _text: null,
      setAttribute(k, v) { el.attrs[k] = String(v); },
      appendChild(c) { el.children.push(c); return c; },
      insertAdjacentHTML() { throw new Error('insertAdjacentHTML'); },
    };
    return new Proxy(el, {
      set(target, key, value) {
        if (key === 'innerHTML' || key === 'outerHTML') throw new Error(String(key) + ' assigned');
        if (key === 'textContent') { target._text = String(value); target.children = []; return true; }
        target[key] = value;
        return true;
      },
      get(target, key) {
        if (key === 'textContent') return target._text !== null && !target.children.length ? target._text : target.children.map((c) => c.textContent).join('');
        return target[key];
      },
    });
  }
  const doc = {
    created: [],
    createElement(tag) { const e = element(tag); doc.created.push(e); return e; },
    createTextNode(text) { return { nodeName: '#text', tag: '#text', textContent: String(text) }; },
    createDocumentFragment() { return element('#fragment'); },
  };
  return doc;
}

const kinds = (tree) => tree.map((n) => n.tag);
const plain = (n) => (n.tag === '#text' ? n.text : (n.children || []).map(plain).join('') + (n.tag === 'pre' ? n.text : ''));
const find = (n, tag, out = []) => { if (n.tag === tag) out.push(n); (n.children || []).forEach((c) => find(c, tag, out)); return out; };
const findAll = (tree, tag) => tree.flatMap((n) => find(n, tag));

test('paragraphs split on blank lines and a newline inside one is a line break', () => {
  const t = M.parse('one\ntwo\n\nthree');
  assert.deepStrictEqual(kinds(t), ['p', 'p']);
  assert.deepStrictEqual(t[0].children.map((c) => c.tag), ['#text', 'br', '#text']);
  assert.strictEqual(plain(t[1]), 'three');
});

test('headings are h3 to h6, below the page\'s own', () => {
  const t = M.parse('# Title\n## Sub ##\ntext\n\n### Three\n\n###### Six');
  assert.deepStrictEqual(kinds(t), ['h3', 'h4', 'p', 'h5', 'h6']);
  assert.strictEqual(t[0].cls, 'md-heading');
  assert.strictEqual(plain(t[0]), 'Title');
  assert.strictEqual(plain(t[1]), 'Sub');
  assert.strictEqual(plain(t[2]), 'text');
});

test('emphasis, strong and code', () => {
  const t = M.parse('a *b* **c** ***d*** `e *f*` g');
  const p = t[0];
  assert.strictEqual(find(p, 'em').length, 2);
  assert.strictEqual(find(p, 'strong').length, 2);
  assert.strictEqual(plain(find(p, 'code')[0]), 'e *f*');
  assert.strictEqual(plain(p), 'a b c d e *f* g');
});

test('stars that do not close, or sit between spaces, stay text', () => {
  assert.strictEqual(plain(M.parse('2 * 3 * 4')[0]), '2 * 3 * 4');
  assert.strictEqual(find(M.parse('2 * 3 * 4')[0], 'em').length, 0);
  assert.strictEqual(plain(M.parse('a *b')[0]), 'a *b');
  assert.strictEqual(plain(M.parse('**open')[0]), '**open');
  assert.strictEqual(plain(M.parse('a \\*b\\* c')[0]), 'a *b* c');
});

test('fenced code blocks keep their text as it is, even markup and markdown', () => {
  const t = M.parse('before\n```js\n<b>x</b>\n# not a heading\n```\nafter');
  assert.deepStrictEqual(kinds(t), ['p', 'pre', 'p']);
  assert.strictEqual(t[1].text, '<b>x</b>\n# not a heading');
  assert.strictEqual(M.parse('```\nnever closed\n- x')[0].text, 'never closed\n- x');
  assert.strictEqual(M.parse('~~~\na\n~~~')[0].text, 'a');
});

test('bulleted and numbered lists, with nesting', () => {
  const t = M.parse('- a\n- b\n  - c\n  - d\n- e\n\n1. x\n2. y');
  assert.deepStrictEqual(kinds(t), ['ul', 'ol']);
  assert.strictEqual(t[0].children.length, 3);
  assert.strictEqual(plain(t[0].children[0]), 'a');
  const nested = find(t[0].children[1], 'ul');
  assert.strictEqual(nested.length, 1);
  assert.deepStrictEqual(nested[0].children.map(plain), ['c', 'd']);
  assert.deepStrictEqual(t[1].children.map(plain), ['x', 'y']);
  assert.strictEqual(M.parse('3. a\n4. b')[0].start, 3);
  assert.strictEqual(M.parse('1. a\n2. b')[0].start, undefined);
});

test('a list item may wrap onto the next line', () => {
  const t = M.parse('- first line\n  continues here\n- second');
  assert.strictEqual(t[0].children.length, 2);
  assert.strictEqual(plain(t[0].children[0]), 'first linecontinues here');
});

test('a bullet interrupts a paragraph, a stray number does not', () => {
  assert.deepStrictEqual(kinds(M.parse('intro\n- a\n- b')), ['p', 'ul']);
  assert.deepStrictEqual(kinds(M.parse('intro\n2. not a list')), ['p']);
});

test('block quotes hold blocks', () => {
  const t = M.parse('> quoted *text*\n> more\n\nafter');
  assert.deepStrictEqual(kinds(t), ['blockquote', 'p']);
  assert.strictEqual(find(t[0], 'em').length, 1);
  assert.strictEqual(plain(t[0]), 'quoted textmore');
});

test('rules are rules; images show as their text', () => {
  assert.deepStrictEqual(kinds(M.parse('---')), ['hr']);
  assert.deepStrictEqual(kinds(M.parse('text\n\n* * *\n\nmore')), ['p', 'hr', 'p']);
  const img = M.parse('![alt](https://example.com/x.png)');
  assert.strictEqual(plain(img[0]), '![alt](https://example.com/x.png)');
  assert.strictEqual(findAll(img, 'img').length + findAll(img, 'a').length, 0);
});

test('tables: a header, aligned columns, rows with inline markdown, escaped pipes, ragged rows', () => {
  const t = M.parse('intro\n| Name | Value | Note |\n|:---|---:|:-:|\n| **a** | [x](https://example.com) | `c\\|d` |\n| short |\n\nafter');
  assert.deepStrictEqual(kinds(t), ['p', 'div', 'p']);
  assert.strictEqual(t[1].cls, 'md-table');
  const table = t[1].children[0];
  assert.strictEqual(table.tag, 'table');
  const ths = find(table, 'th');
  assert.deepStrictEqual(ths.map(plain), ['Name', 'Value', 'Note']);
  assert.deepStrictEqual(ths.map((n) => n.cls || ''), ['', 'md-right', 'md-center']);
  const rows = find(table, 'tbody')[0].children;
  assert.strictEqual(rows.length, 2);
  assert.strictEqual(find(rows[0], 'strong').length, 1);
  assert.strictEqual(find(rows[0], 'a')[0].href, 'https://example.com/');
  assert.strictEqual(plain(find(rows[0], 'code')[0]), 'c|d');
  assert.deepStrictEqual(rows[1].children.map(plain), ['short', '', ''], 'a short row is filled');
  assert.deepStrictEqual(kinds(M.parse('a | b\nno delimiter')), ['p'], 'a pipe alone is no table');
  assert.deepStrictEqual(kinds(M.parse('| a | b |\n|---|')), ['p'], 'the delimiter has as many columns as the header');
});

test('checklists: a box that says done or not done, and the item\'s text', () => {
  const t = M.parse('- [x] specs\n- [ ] **tests**\n- [X] docs');
  assert.strictEqual(t[0].tag, 'ul');
  assert.strictEqual(t[0].cls, 'md-tasks');
  const items = t[0].children;
  assert.deepStrictEqual(items.map((n) => n.cls), ['md-task done', 'md-task', 'md-task done']);
  assert.deepStrictEqual(items.map((n) => n.children[0].label), ['done', 'not done', 'done']);
  assert.strictEqual(plain(items[1]), '\u2610 tests');
  assert.strictEqual(find(items[1], 'strong').length, 1);
  const mixed = M.parse('- [x] one\n- two');
  assert.strictEqual(mixed[0].cls, undefined, 'a list with a plain item keeps its bullets');
  assert.strictEqual(plain(M.parse('- [y] not a box')[0]), '[y] not a box');
});

test('links: [text](url), <url> and a bare URL', () => {
  const t = M.parse('see [the docs](https://example.com/a?b=1) or <http://example.org> or https://example.net/path.');
  const links = findAll(t, 'a');
  assert.deepStrictEqual(links.map((l) => l.href), ['https://example.com/a?b=1', 'http://example.org/', 'https://example.net/path']);
  assert.deepStrictEqual(links.map((l) => l.host), ['example.com', 'example.org', 'example.net']);
  assert.strictEqual(plain(links[0]), 'the docs');
  assert.ok(plain(t[0]).endsWith('path.'), 'the full stop after a bare URL stays text');
});

test('a link keeps its parenthesis and drops a sentence\'s', () => {
  const links = findAll(M.parse('(see https://example.com/a_(b)) and https://example.com/c)'), 'a');
  assert.deepStrictEqual(links.map((l) => l.href), ['https://example.com/a_(b)', 'https://example.com/c']);
  assert.strictEqual(findAll(M.parse('[x](https://example.com/a_(b))'), 'a')[0].href, 'https://example.com/a_(b)');
});

test('a link title is not part of the URL', () => {
  const l = findAll(M.parse('[x](https://example.com/a "the title")'), 'a');
  assert.strictEqual(l.length, 1);
  assert.strictEqual(l[0].href, 'https://example.com/a');
});

test('hostile links stay text', () => {
  for (const src of [
    '[click](javascript:alert(1))', '[click](JaVaScRiPt:alert(1))', '[x](data:text/html,<script>alert(1)</script>)', '[x](vbscript:msgbox)',
    '[x](file:///etc/passwd)', '[x](/v1/hands-off)', '[x](../up)', '[x](//evil.example/x)', '[x](https:evil.example)', '[x](https:/evil.example)',
    '[x](https://user:pass@example.com/)', '[x](https://user@example.com/)', '<javascript:alert(1)>', '<data:text/html;base64,AAAA>',
    '<https://user:pw@example.com>', 'https://user:pw@example.com/path', 'javascript:alert(1)', '[x](https://)', 
    '[x](&#106;avascript:alert(1))', '[x](java\tscript:alert(1))', '[x](ftp://example.com/)', '[x](mailto:a@b.c)',
  ]) {
    const t = M.parse(src);
    assert.strictEqual(findAll(t, 'a').length, 0, 'no link for ' + JSON.stringify(src));
    assert.strictEqual(plain(t[0]), src.replace(/\t/g, '\t'), 'shown as text: ' + JSON.stringify(src));
  }
});

test('raw HTML shows as text and builds no element', () => {
  const src = '<script>alert(1)</script>\n<img src=x onerror=alert(1)>\n<a href="javascript:alert(1)">x</a> <b>bold</b> &lt;';
  const doc = fakeDocument();
  const box = M.render(src, doc);
  const tags = new Set(doc.created.map((e) => e.tag));
  assert.deepStrictEqual([...tags].sort(), ['br', 'div', 'p']);
  assert.strictEqual(box.textContent, src.replace(/\n/g, ''));
  assert.ok(!doc.created.some((e) => e.attrs.href), 'no href anywhere');
});

test('a link is built as a with href, target and rel, and its host in muted type', () => {
  const doc2 = fakeDocument();
  M.render('[docs](https://Example.COM:8443/a)', doc2);
  const a = doc2.created.find((e) => e.tag === 'a');
  assert.strictEqual(a.attrs.href, 'https://example.com:8443/a');
  assert.strictEqual(a.attrs.target, '_blank');
  assert.strictEqual(a.attrs.rel, 'noopener noreferrer');
  assert.strictEqual(a.textContent, 'docs (example.com:8443)');
  const host = a.children[a.children.length - 1];
  assert.strictEqual(host.attrs.class, 'md-host');
  assert.strictEqual(host.textContent, ' (example.com:8443)');
});

test('a link\'s own text cannot hide where it goes: a lookalike text still shows the real host', () => {
  const doc = fakeDocument();
  M.render('[https://bank.example/login](https://evil.example/x)', doc);
  const a = doc.created.find((e) => e.tag === 'a');
  assert.strictEqual(a.attrs.href, 'https://evil.example/x');
  assert.ok(a.textContent.endsWith('(evil.example)'));
  assert.strictEqual(doc.created.filter((e) => e.tag === 'a').length, 1, 'no link nested in the link');
});

test('an internationalised host is shown in its punycode form', () => {
  const l = findAll(M.parse('[x](https://xn--80ak6aa92e.com/ and https://аррӏе.com/)'), 'a');
  assert.ok(l.every((x) => /^[\x00-\x7f]+$/.test(x.host)));
});

test('render never assigns markup: a fake document that throws on innerHTML sees the whole feature set', () => {
  const doc = fakeDocument();
  const src = [
    '# h', 'text *e* **s** `c` [l](https://example.com) <https://example.org> https://example.net', '', '- a', '  - b', '1. c', '',
    '> q', '', '```', '<b>raw</b>', '```', '<script>x</script>', '', '---', '', '| a | <b>b</b> |', '|---|---|', '| 1 | 2 |', '',
    '- [x] done', '- [ ] not',
  ].join('\n');
  const box = M.render(src, doc);
  assert.strictEqual(box.attrs.class, 'md');
  const tags = new Set(doc.created.map((e) => e.tag));
  for (const t of ['p', 'h3', 'strong', 'em', 'code', 'a', 'ul', 'ol', 'li', 'blockquote', 'pre', 'span', 'hr', 'table', 'thead', 'tbody', 'tr', 'th', 'td']) assert.ok(tags.has(t), t);
  const box2 = doc.created.filter((e) => e.attrs.role === 'img').map((e) => e.attrs['aria-label']);
  assert.deepStrictEqual(box2, ['done', 'not done']);
  assert.ok(!tags.has('script') && !tags.has('b') && !tags.has('img'));
});

test('empty, odd and huge input does not throw, and the parser\'s work is bounded by the input\'s size', () => {
  assert.deepStrictEqual(M.parse(''), []);
  assert.deepStrictEqual(M.parse(null), []);
  assert.deepStrictEqual(M.parse('\n\n  \n'), []);
  // The scanStep hook counts the parser's loop iterations, lookahead included: the bound is on work, not on elapsed
  // time, so the test holds on a loaded machine.
  function work(src) {
    let steps = 0;
    M.parse(src, { scanStep() { steps++; } });
    return steps;
  }
  const odd = {
    stars: (k) => '*'.repeat(k), links: (k) => '[('.repeat(k), ticks: (k) => '`a'.repeat(k),
    emphasis: (k) => ('*a ').repeat(k), quotes: (k) => '> '.repeat(k) + 'x', items: (k) => '- '.repeat(k) + 'x',
    words: (k) => ('word ').repeat(k), open: (k) => ('[a](\n').repeat(k),
    // Backtick runs that all differ in length: no run closes another, so each one looked for its closer to the end.
    tickRuns: (k) => { let out = '', n = 1; while (out.length < k) { out += '`'.repeat(n++) + 'a'; } return out; },
  };
  for (const [name, make] of Object.entries(odd)) {
    for (const k of [300, 3000, 100000]) {
      const src = make(k);
      assert.ok(work(src) <= 503 * src.length, name + ' ' + k + ': lookahead has a fixed per-character bound');
    }
    // Below the paragraph limit, four times the input takes four times the work, never the square of it. The allowance
    // is the lookahead the last 503 characters of the shorter input lose to its end, a constant of the limits.
    const n = work(make(1000)), fourN = work(make(4000));
    assert.ok(fourN <= 4 * n + 503 * 503, name + ': ' + n + ' steps for n, ' + fourN + ' for 4n');
  }
  // Backtick runs that all differ in length made each run look for its closer to the end of the text: 4n cost about
  // 8 times n. Each search is now a lookup in one index of the runs, so 4n costs 4 times n. linkText has no paragraph
  // limit, so the sizes there can show it; parse's paragraphs stop at its inline limit.
  const linkWork = (src) => { let steps = 0; M.linkText(src, { scanStep() { steps++; } }); return steps; };
  for (const [one, four] of [[work(odd.tickRuns(2000)), work(odd.tickRuns(8000))], [linkWork(odd.tickRuns(8000)), linkWork(odd.tickRuns(32000))]]) {
    assert.ok(four <= 5 * one, 'tickRuns: ' + one + ' steps for n, ' + four + ' for 4n');
  }
});

test('deep nesting is cut off as text rather than recursing without end', () => {
  const t = M.parse('>'.repeat(40) + ' deep');
  let depth = 0, n = t[0];
  while (n && n.tag === 'blockquote') { depth++; n = n.children[0]; }
  assert.ok(depth <= 7);
  assert.ok(plain(t[0]).includes('deep'));
});

test('CRLF text reads like LF text', () => {
  assert.deepStrictEqual(M.parse('a\r\n\r\n- b\r\n- c'), M.parse('a\n\n- b\n- c'));
});

test('relative links stay text unless the file browser asks for them, and then only where it says', () => {
  const src = 'See [the plan](../plan.md) and [x](javascript:alert(1)) and [abs](/etc/passwd).';
  assert.strictEqual(findAll(M.parse(src), 'rel').length, 0, 'no relative link without the option');
  const tree = M.parse(src, { relative: true });
  const rel = findAll(tree, 'rel');
  assert.strictEqual(rel.length, 1);
  assert.strictEqual(rel[0].rel, '../plan.md');
  assert.strictEqual(findAll(tree, 'a').length, 0);

  const doc = fakeDocument();
  const asked = [];
  const out = M.build(tree, doc, { relative: (dest) => { asked.push(dest); return '#/projects/demo?tab=files&path=plan.md'; } });
  const links = doc.created.filter((e) => e.tag === 'a');
  assert.deepStrictEqual(asked, ['../plan.md']);
  assert.strictEqual(links.length, 1);
  assert.strictEqual(links[0].attrs.href, '#/projects/demo?tab=files&path=plan.md');
  assert.strictEqual(links[0].attrs.target, undefined, 'it opens in the view');
  assert.ok(out.textContent.includes('[x](javascript:alert(1))'));

  const refused = fakeDocument();
  const text = M.build(tree, refused, { relative: () => null });
  assert.strictEqual(refused.created.filter((e) => e.tag === 'a').length, 0);
  assert.ok(text.textContent.includes('[the plan](../plan.md)'), 'a link the view refuses shows as it was written');
});

test('the code hook wraps an inline code span, and leaves fenced code alone', () => {
  const doc = fakeDocument();
  const seen = [];
  M.build(M.parse('Open `docs/design.html` now.\n\n```\ncode/block.txt\n```'), doc, {
    code: (text, el) => { seen.push(text); const a = doc.createElement('a'); a.appendChild(el); return a; },
  });
  assert.deepStrictEqual(seen, ['docs/design.html']);
  assert.strictEqual(doc.created.filter((e) => e.tag === 'a').length, 1);
});

// --- links in plain text (a message's body): linkText ---

// the fake document does not flatten a fragment that is appended, as a real one does
const flat = (frag) => frag.children.flatMap((c) => (c.tag === '#fragment' ? flat(c) : [c]));
const links = (src) => M.linkText(src).filter((n) => n.tag === 'a').map((n) => n.href);
const shownText = (src) => M.linkText(src).map((n) => (n.tag === '#text' ? n.text : plain(n))).join('');

test('plain text: a bare http or https URL is a link, and the text around it is kept', () => {
  const t = M.linkText('see https://example.com/a?b=1#c now');
  assert.deepStrictEqual(t.map((n) => n.tag), ['#text', 'a', '#text']);
  assert.strictEqual(t[1].href, 'https://example.com/a?b=1#c');
  assert.strictEqual(plain(t[1]), 'https://example.com/a?b=1#c');
  assert.strictEqual(t[0].text + t[2].text, 'see  now');
});

test('plain text: a bare www. host gets https and shows as written', () => {
  const t = M.linkText('go to www.example.com/x.');
  assert.strictEqual(t[1].href, 'https://www.example.com/x');
  assert.strictEqual(plain(t[1]), 'www.example.com/x');
  assert.strictEqual(t[2].text, '.');
  assert.deepStrictEqual(links('awww.example.com and www.'), []);
});

test('plain text: trailing punctuation and quotes are not part of the URL', () => {
  for (const tail of ['.', ',', ';', ':', '!', '?', '"', "'", '?!', '.)']) {
    const t = M.linkText('(x) https://example.com/p' + tail + ' more');
    assert.strictEqual(t.find((n) => n.tag === 'a').href, 'https://example.com/p', JSON.stringify(tail));
  }
});

test('plain text: a closing parenthesis ends the URL only when it is unbalanced', () => {
  assert.deepStrictEqual(links('(see https://example.com/a)'), ['https://example.com/a']);
  assert.deepStrictEqual(links('https://en.example.org/wiki/Go_(language)'), ['https://en.example.org/wiki/Go_(language)']);
  assert.deepStrictEqual(links('(https://en.example.org/wiki/Go_(language))'), ['https://en.example.org/wiki/Go_(language)']);
  assert.strictEqual(shownText('(https://example.com/a)'), '(https://example.com/a)');
});

test('plain text: [text](url) is a link, with its text, and <url> too', () => {
  const t = M.linkText('read [the docs](https://example.com/docs) or <https://example.org/x>');
  const a = t.filter((n) => n.tag === 'a');
  assert.deepStrictEqual(a.map((n) => n.href), ['https://example.com/docs', 'https://example.org/x']);
  assert.strictEqual(plain(a[0]), 'the docs');
  assert.deepStrictEqual(links('[x](javascript:alert(1)) [y](data:text/html,hi) [z](/relative)'), []);
  assert.strictEqual(shownText('[x](javascript:alert(1))'), '[x](javascript:alert(1))');
});

test('plain text: only http and https become links', () => {
  const src = 'javascript:alert(1) data:text/html,<b>x</b> file:///etc/passwd ftp://example.com vbscript:x https://u:p@example.com/ https://';
  assert.deepStrictEqual(links(src), []);
  assert.strictEqual(shownText(src), src);
  assert.deepStrictEqual(links('JAVASCRIPT:alert(1) HTTPS://Example.com/A'), ['https://example.com/A']);
});

test('plain text: URLs inside code spans and fenced blocks stay text', () => {
  assert.deepStrictEqual(links('run `curl https://example.com/a` now'), []);
  assert.deepStrictEqual(links('```\nhttps://example.com/a\nwww.example.com\n```\nbut https://example.com/b'), ['https://example.com/b']);
  assert.strictEqual(shownText('`https://example.com`'), '`https://example.com`');
  assert.deepStrictEqual(links('`a` https://example.com/c `b`'), ['https://example.com/c']);
});

test('plain text: the code hook answers a node for a single-backtick span, and only for that', () => {
  const seen = [];
  const t = M.linkText('`a/b.go` and ``c/d.go`` and `x\ny`', { code: (s) => { seen.push(s); return s === 'a/b.go' ? { fake: true } : null; } });
  assert.deepStrictEqual(seen, ['a/b.go']);
  assert.strictEqual(t[0].tag, '#dom');
  assert.strictEqual(t.slice(1).map((n) => n.text).join(''), ' and ``c/d.go`` and `x\ny`');
});

test('plain text: HTML-looking text and markdown stay inert text', () => {
  const src = '<script>alert(1)</script> <img src=x onerror=alert(1)> **bold** _it_ # not a heading\n- not a list';
  const t = M.linkText(src);
  assert.deepStrictEqual(t.map((n) => n.tag), ['#text']);
  assert.strictEqual(t[0].text, src);
  const doc = fakeDocument();
  const frag = M.linkFragment('<b onclick=x>https://example.com/<i></b>', doc);
  assert.ok(flat(frag).some((c) => c.tag === 'a'));
  assert.ok(!doc.created.some((e) => e.tag === 'b' || e.tag === 'i'), 'no element is made from the text');
});

test('plain text: a link in a URL that carries markup characters keeps them in the href, not in the page', () => {
  const t = M.linkText('https://example.com/a"onmouseover="x');
  assert.strictEqual(t[0].tag, 'a');
  assert.ok(!/"/.test(t[0].href), 'the quote is encoded: ' + t[0].href);
});

test('plain text: a very long URL is still one link, and a very long run of text is not scanned twice', () => {
  const long = 'https://example.com/' + 'a'.repeat(1500);
  assert.deepStrictEqual(links(long), [long]);
  const over = 'https://example.com/' + 'a'.repeat(5000);
  assert.strictEqual(shownText(over), over, 'an over-long URL is cut into link and text, and nothing is lost');
  function measure(scale) {
    const src = '['.repeat(20000 * scale) + 'h'.repeat(20000 * scale) + '\x60'.repeat(5000 * scale);
    let steps = 0;
    const tree = M.linkText(src, { scanStep() { steps++; } });
    assert.strictEqual(tree.map((n) => n.text).join(''), src);
    assert.ok(steps >= src.length, 'the hook counts the scan');
    assert.ok(steps <= 503 * src.length, 'lookahead has a fixed per-character bound');
    return steps;
  }
  const n = measure(1);
  const fourN = measure(4);
  assert.ok(fourN >= n * 3.9 && fourN <= n * 4.1, 'four times the input takes four times the scanner work');
});

test('plain text: build gives each link target=_blank, rel and a title with the whole URL, and no host suffix', () => {
  const doc = fakeDocument();
  const long = 'https://example.com/' + 'a'.repeat(300);
  const frag = M.linkFragment('go ' + long + ' and [here](https://example.org/q)', doc);
  const a = flat(frag).filter((c) => c.tag === 'a');
  assert.strictEqual(a.length, 2);
  for (const el of a) {
    assert.strictEqual(el.attrs.target, '_blank');
    assert.strictEqual(el.attrs.rel, 'noopener noreferrer');
    assert.strictEqual(el.attrs.title, el.attrs.href);
  }
  assert.strictEqual(a[0].attrs.title, long);
  assert.ok(!a[0].children.some((c) => c.attrs && c.attrs.class === 'md-host'), 'a bare URL does not repeat its host');
  assert.ok(a[1].children.some((c) => c.attrs && c.attrs.class === 'md-host'), 'a link with its own text shows its host');
});

test('markdown: a bare www. host is a link too, and markdown links open in a new tab', () => {
  const t = M.parse('see www.example.com/x, and [a](https://example.org) not [b](javascript:x)');
  const a = findAll(t, 'a');
  assert.deepStrictEqual(a.map((n) => n.href), ['https://www.example.com/x', 'https://example.org/']);
  const doc = fakeDocument();
  const built = M.build(t, doc);
  const els = doc.created.filter((e) => e.tag === 'a');
  assert.ok(els.length === 2 && els.every((e) => e.attrs.target === '_blank' && e.attrs.rel === 'noopener noreferrer'));
  assert.deepStrictEqual(findAll(M.parse('`https://example.com` www.example.com'), 'a').map((n) => n.href), ['https://www.example.com/']);
  assert.ok(built);
});


test('file candidates accept paths and anchors but never schemes or network URLs', () => {
  for (const dest of ['../specs/messaging.md#owner-inbox', '/home/user/repo/docs/a.md', './README', 'plan.md']) {
    assert.strictEqual(M.fileTarget(dest), true, dest);
    const doc = fakeDocument(), seen = [];
    M.linkFragment('[inbox](' + dest + ')', doc, { file(path, label) { seen.push([path, label]); return doc.createTextNode(label); } });
    assert.deepStrictEqual(seen, [[dest, 'inbox']]);
  }
  for (const dest of ['javascript:alert(1)', 'data:text/html,hi', 'file:/home/user/a.md', 'vbscript:evil', '//example.com/a.md', '#heading', 'word']) {
    assert.strictEqual(M.fileTarget(dest), false, dest);
    const doc = fakeDocument();
    M.render('[unsafe](' + dest + ')', doc, { file() { assert.fail(dest); } });
  }
});

test('file hooks receive safe text labels and heading IDs handle duplicate slugs', () => {
  const doc = fakeDocument(), seen = [];
  M.render('# Owner inbox!\n\n# Owner inbox!\n\n[x <img>](../plan.md)', doc, { file(dest, label) {
    seen.push([dest, label]); return doc.createTextNode(label);
  } });
  assert.deepStrictEqual(seen, [['../plan.md', 'x <img>']]);
  assert.deepStrictEqual(doc.created.filter(e => e.attrs.id).map(e => e.attrs.id), ['user-content-owner-inbox', 'user-content-owner-inbox-1']);
});
