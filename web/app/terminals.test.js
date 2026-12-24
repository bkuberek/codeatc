'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const fs = require('node:fs');

const window = {
  LabUtil: { h: (tag, props, ...children) => ({ tag, ...props, children }), clock: String },
  LabUI: {
    action: (tag, props) => ({ tag, ...props }),
    panel: (title, body, button) => ({ title, body, button }),
    table: (cols, rows) => rows.map(row => cols.map(col => col.cell(row))),
    link: (href, text) => ({ href, text }),
  },
};
vm.runInNewContext(fs.readFileSync(__dirname + '/machines.js', 'utf8'), { window });
const panel = window.LabMachines.terminalPanel;
const machine = { status: 'reachable', manifest: { features: ['terminals'] } };

test('New terminal explains reachability, support and the four shell limit', () => {
  for (const [m, rows, why] of [
    [{ ...machine, status: 'unreachable' }, [], /unreachable/],
    [{ status: 'reachable' }, [], /support/],
    [machine, Array(4).fill({}), /four/],
  ]) {
    const p = panel(m, rows);
    assert.ok(p.button.disabled);
    assert.match(p.body.children[0].text, why);
  }
  assert.equal(panel(machine, []).button.disabled, false);
});

test('terminals show pending, open and closing rows', () => {
  const rows = panel(machine, [{}, { id: 'a/b', opened_at: 42, cwd: '/repo', attached: 2 }, { close_requested_at: 7 }]).body.children[1];
  assert.equal(rows[0][1], 'Opening…');
  assert.equal(rows[1][0], '/repo');
  assert.equal(rows[1][2], '2');
  assert.equal(rows[1][3].children[0].href, '/terminal?terminal=a%2Fb');
  assert.equal(rows[1][3].children[1].text, 'Close');
  assert.equal(rows[2][3], 'Closing…');
});
