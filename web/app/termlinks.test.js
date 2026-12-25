const { test } = require('node:test');
const assert = require('node:assert/strict');
const links = require('./termlinks.js');
test('terminal links allow only web destinations without credentials', () => {
  assert.equal(links.destination('www.example.test/a'), 'https://www.example.test/a');
  assert.equal(links.destination('https://example.test/a'), 'https://example.test/a');
  for (const text of ['javascript:alert(1)', 'file:///tmp/a', 'data:text/html,a', 'https://user:secret@example.test', 'broken']) {
    assert.equal(links.destination(text), null);
  }
});
test('provider resolves wrapped web URLs and preserves buffer coordinates', () => {
  let provider;
  const rows = ['界 https://example.', 'test/a             '];
  const term = {cols: 19, options: {}, buffer: {active: {length: 2, getLine(y) {
    return {isWrapped: y === 1, getCell(x) {
      if (y === 0 && x === 1) return {getWidth: () => 0};
      const char = y === 0 ? (x === 0 ? '界' : rows[y][x-1]) : rows[y][x];
      return {getWidth: () => x === 0 && y === 0 ? 2 : 1, getChars: () => char || ''};
    }};
  }}}, registerLinkProvider(p) {provider=p;} };
  links.install(term, {addEventListener() {}}, () => {});
  provider.provideLinks(2, found => {
    assert.equal(found.length, 1);
    assert.equal(found[0].text, 'https://example.test/a');
    assert.deepEqual(found[0].range, {start: {x:4,y:1}, end: {x:6,y:2}});
  });
});
