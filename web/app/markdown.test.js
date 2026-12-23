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

test('headings are bold lines', () => {
  const t = M.parse('# Title\n## Sub ##\ntext');
  assert.strictEqual(t[0].tag, 'p');
  assert.strictEqual(t[0].cls, 'md-heading');
  assert.strictEqual(t[0].children[0].tag, 'strong');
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

test('rules, tables and images show as their text', () => {
  assert.strictEqual(plain(M.parse('---')[0]), '---');
  assert.strictEqual(plain(M.parse('| a | b |\n|---|---|\n| 1 | 2 |')[0]), '| a | b ||---|---|| 1 | 2 |');
  const img = M.parse('![alt](https://example.com/x.png)');
  assert.strictEqual(plain(img[0]), '![alt](https://example.com/x.png)');
  assert.strictEqual(findAll(img, 'img').length + findAll(img, 'a').length, 0);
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
    '> q', '', '```', '<b>raw</b>', '```', '<script>x</script>',
  ].join('\n');
  const box = M.render(src, doc);
  assert.strictEqual(box.attrs.class, 'md');
  const tags = new Set(doc.created.map((e) => e.tag));
  for (const t of ['p', 'strong', 'em', 'code', 'a', 'ul', 'ol', 'li', 'blockquote', 'pre', 'span']) assert.ok(tags.has(t), t);
  assert.ok(!tags.has('script') && !tags.has('b') && !tags.has('img'));
});

test('empty, odd and huge input does not throw and stays quick', () => {
  assert.deepStrictEqual(M.parse(''), []);
  assert.deepStrictEqual(M.parse(null), []);
  assert.deepStrictEqual(M.parse('\n\n  \n'), []);
  const started = Date.now();
  M.parse('*'.repeat(9000));
  M.parse('[('.repeat(4000));
  M.parse('`a'.repeat(4000));
  M.parse(('*a ').repeat(3000));
  M.parse('> '.repeat(500) + 'x');
  M.parse('- '.repeat(300) + 'x');
  M.parse(('word ').repeat(100000));
  assert.ok(Date.now() - started < 3000, 'took ' + (Date.now() - started) + ' milliseconds');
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
