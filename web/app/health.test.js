'use strict';
// Run with `node --test web/app`.
const test = require('node:test');
const assert = require('node:assert/strict');
const X = require('./health.js');
const D = require('../usage/data.js');

const GIB = 2 ** 30;
const DAY = 86400000;

const readings = (over) => Object.assign({ cpu_used_pct: 18.4, load_per_core: 0.12, memory_used_pct: 40.0, swap_used_pct: 3.1, disk_free_pct_min: 81.2 }, over);

// linux is a healthy Linux machine's view, as GET /v1/machines/{id} answers it.
function linux(over) {
  return Object.assign({
    id: 'm-alpha', name: 'alpha', os: 'linux', arch: 'amd64', status: 'reachable', revoked_at: null, reported_at: 1765690009860,
    health: { state: 'ok', reasons: [], readings: readings() },
    report: {
      sessions_running: 3,
      machine: {
        cores: 16, load_1: 2.4, load_5: 1.9, load_15: 1.5,
        memory_total_bytes: 64 * GIB, memory_available_bytes: 38.4 * GIB, memory_pressure: 'normal',
        memory_pressure_some_avg10: 0, memory_pressure_some_avg60: 0.1, cpu_used_pct: 18.4,
        swap_total_bytes: 8 * GIB, swap_used_bytes: 0.25 * GIB,
        cpu_pressure_some_avg10: 2.1, cpu_pressure_some_avg60: 1.8, io_pressure_some_avg10: 0.4, io_pressure_some_avg60: 0.6,
        uptime_ms: 12 * DAY,
        volumes: [{ path: '/home/user', roles: ['home', 'worktrees'], free_bytes: 812e9, total_bytes: 1000e9 }],
      },
    },
  }, over);
}

// mac is a macOS machine's view: no pressure files, a memory level, and swap that only shows.
function mac() {
  const m = linux({ id: 'm-beta', name: 'beta', os: 'darwin', arch: 'arm64' });
  const mc = Object.assign({}, m.report.machine);
  ['memory_pressure_some_avg10', 'memory_pressure_some_avg60', 'cpu_pressure_some_avg10', 'cpu_pressure_some_avg60', 'io_pressure_some_avg10', 'io_pressure_some_avg60'].forEach((k) => delete mc[k]);
  m.report = Object.assign({}, m.report, { machine: mc });
  return m;
}

// older is a machine whose atcd sends only the first readings.
function older() {
  const m = linux({ id: 'm-gamma', name: 'gamma' });
  m.report = { sessions_running: 1, machine: { cores: 4, load_1: 0.5, load_5: 0.4, load_15: 0.3, memory_total_bytes: 8 * GIB, memory_available_bytes: 4 * GIB, memory_pressure: 'normal' } };
  m.health = { state: 'ok', reasons: [], readings: { cpu_used_pct: null, load_per_core: 0.1, memory_used_pct: 50, swap_used_pct: null, disk_free_pct_min: null } };
  return m;
}

const reason = (code, state, metric, text, path) => Object.assign({ code: code, state: state, metric: metric, text: text }, path ? { path: path } : {});
const byKey = (list) => Object.fromEntries(list.map((t) => [t.key, t]));
const texts = (t) => [t.label, t.value, t.sub];

test('the badge of each state, and of a state it does not know', () => {
  assert.deepEqual(X.stateBadge('ok'), { text: 'healthy', kind: 'ok' });
  assert.deepEqual(X.stateBadge('warning'), { text: 'warning', kind: 'warn' });
  assert.deepEqual(X.stateBadge('critical'), { text: 'critical', kind: 'bad' });
  assert.deepEqual(X.stateBadge('unknown'), { text: 'unknown', kind: 'muted' });
  assert.deepEqual(X.stateBadge('something else'), { text: 'unknown', kind: 'muted' });
  assert.deepEqual(X.stateBadge(undefined), { text: 'unknown', kind: 'muted' });
});

test('the tiles of a Linux machine say what the spec says', () => {
  const t = byKey(X.tiles(linux()));
  assert.deepEqual(Object.keys(t), ['cpu', 'load', 'memory', 'swap', 'pressure', 'disk:/home/user', 'uptime', 'sessions']);
  assert.deepEqual(texts(t.cpu), ['CPU', '18%', '16 cores']);
  assert.deepEqual(texts(t.load), ['Load', '0.12 per core', 'load 2.4 · 1.9 · 1.5']);
  assert.deepEqual(texts(t.memory), ['Memory', '40% used', '38.4 GiB available of 64.0 GiB']);
  assert.deepEqual(texts(t.swap), ['Swap', '3% used', '256.0 MiB of 8.0 GiB']);
  assert.deepEqual(texts(t.pressure), ['Pressure', '0.1% memory', 'cpu 1.8% · io 0.6% over 1 min']);
  assert.deepEqual(texts(t['disk:/home/user']), ['Disk · home, worktrees', '81% free', D.formatValue(812e9, 'bytes') + ' free of ' + D.formatValue(1000e9, 'bytes')]);
  assert.equal(t['disk:/home/user'].title, '/home/user');
  assert.deepEqual(texts(t.uptime), ['Uptime', '12 d 0 h', '']);
  assert.deepEqual(texts(t.sessions), ['Agent sessions', '3', 'running']);
  assert.equal(t.swap.title, undefined, 'only macOS explains its swap');
  X.tiles(linux()).forEach((tile) => { assert.equal(tile.mark, ''); assert.equal(tile.muted, false); });
});

test('a machine with two volumes has a Disk tile for each, and one with no swap says so', () => {
  const m = linux();
  m.report.machine.volumes.push({ path: '/srv/src/example-repo', roles: ['projects'], free_bytes: 2400e9, total_bytes: 4000e9 });
  m.report.machine.swap_total_bytes = 0;
  m.report.machine.swap_used_bytes = 0;
  const t = byKey(X.tiles(m));
  assert.deepEqual(Object.keys(t).filter((k) => k.indexOf('disk:') === 0), ['disk:/home/user', 'disk:/srv/src/example-repo']);
  assert.deepEqual(texts(t['disk:/srv/src/example-repo']).slice(0, 2), ['Disk · projects', '60% free']);
  assert.deepEqual(texts(t.swap), ['Swap', 'none', 'no swap']);
});

test('a macOS machine shows its memory level and explains its swap', () => {
  const t = byKey(X.tiles(mac()));
  assert.deepEqual(texts(t.pressure), ['Pressure', 'normal', 'macOS memory level']);
  assert.equal(t.swap.title, 'macOS grows swap as it needs it; health does not count it.');
  assert.deepEqual(texts(t.swap).slice(0, 2), ['Swap', '3% used']);
});

test('a Linux machine without pressure files shows the level', () => {
  const m = mac();
  m.os = 'linux';
  assert.deepEqual(texts(byKey(X.tiles(m)).pressure), ['Pressure', 'normal', 'memory level']);
});

test('a swap whose usage is absent or null is a dash, never 0% used', () => {
  [undefined, null].forEach((used) => {
    const m = linux();
    m.report.machine.swap_used_bytes = used;
    assert.deepEqual(texts(byKey(X.tiles(m)).swap), ['Swap', '—', 'not reported'], String(used));
  });
  const m = linux();
  m.report.machine.swap_used_bytes = 0;
  assert.deepEqual(texts(byKey(X.tiles(m)).swap), ['Swap', '0% used', '0.0 MiB of 8.0 GiB']);
});

// withPressure is a Linux machine whose report holds only the pressures given (avg60 of memory, cpu and io).
function withPressure(memory, cpu, io) {
  const m = linux();
  const mc = m.report.machine;
  ['memory_pressure_some_avg60', 'cpu_pressure_some_avg60', 'io_pressure_some_avg60'].forEach((k) => delete mc[k]);
  if (memory !== undefined) mc.memory_pressure_some_avg60 = memory;
  if (cpu !== undefined) mc.cpu_pressure_some_avg60 = cpu;
  if (io !== undefined) mc.io_pressure_some_avg60 = io;
  return byKey(X.tiles(m)).pressure;
}

test('the Pressure tile shows each resource that is reported, on its own', () => {
  assert.deepEqual(texts(withPressure(2.5)), ['Pressure', '2.5% memory', 'over 1 min']);
  assert.deepEqual(texts(withPressure(0.1, 1.8, 0.6)), ['Pressure', '0.1% memory', 'cpu 1.8% · io 0.6% over 1 min']);
  assert.deepEqual(texts(withPressure(undefined, 12, 8)), ['Pressure', '12.0% cpu', 'io 8.0% over 1 min']);
  assert.deepEqual(texts(withPressure(undefined, undefined, 8)), ['Pressure', '8.0% io', 'over 1 min']);
  assert.deepEqual(texts(withPressure(undefined, 12)), ['Pressure', '12.0% cpu', 'over 1 min']);
  assert.deepEqual(texts(withPressure(null, 0, null)), ['Pressure', '0.0% cpu', 'over 1 min'], 'zero is a measurement, null is none');
});

test('the Pressure tile with no pressure shows the level, or says it is not reported', () => {
  assert.deepEqual(texts(withPressure()), ['Pressure', 'normal', 'memory level']);
  const m = linux();
  const mc = m.report.machine;
  ['memory_pressure_some_avg60', 'cpu_pressure_some_avg60', 'io_pressure_some_avg60'].forEach((k) => delete mc[k]);
  mc.memory_pressure = 'unknown';
  assert.deepEqual(texts(byKey(X.tiles(m)).pressure), ['Pressure', '—', 'not reported']);
});

test('a reading an older atcd lacks is a dash, never a zero', () => {
  const t = byKey(X.tiles(older()));
  ['cpu', 'swap', 'uptime', 'disk'].forEach((k) => {
    assert.equal(t[k].value, '—', k);
    assert.equal(t[k].sub, 'not reported', k);
  });
  assert.deepEqual(texts(t.pressure), ['Pressure', 'normal', 'memory level']);
  assert.deepEqual(texts(t.load), ['Load', '0.10 per core', 'load 0.5 · 0.4 · 0.3']);
  assert.deepEqual(texts(t.memory), ['Memory', '50% used', '4.0 GiB available of 8.0 GiB']);
  assert.deepEqual(texts(t.sessions), ['Agent sessions', '1', 'running']);
});

test('a machine with no report has a dash in every tile', () => {
  const t = X.tiles(linux({ report: null, health: { state: 'unknown', reasons: [reason('no_report', 'unknown', 'heartbeat', 'No report from atcd yet.')], readings: readings({ cpu_used_pct: null }) } }));
  assert.ok(t.length >= 6);
  t.forEach((tile) => { assert.equal(tile.value, '—', tile.key); assert.equal(tile.sub, 'no report', tile.key); assert.equal(tile.muted, true, tile.key); });
});

test('a zero for cores or memory total is a dash, not a division', () => {
  const m = linux();
  m.report.machine.cores = 0;
  m.report.machine.memory_total_bytes = 0;
  const t = byKey(X.tiles(m));
  assert.equal(t.load.value, '—');
  assert.equal(t.memory.value, '—');
  assert.equal(t.cpu.sub, '');
});

test('a reason marks its metric and nothing else', () => {
  const m = linux({ health: { state: 'warning', reasons: [reason('load_high', 'warning', 'load', 'Load 1.82 per core over 5 minutes (21.8 on 12 cores), above 1.5.')], readings: readings() } });
  const marks = Object.fromEntries(X.tiles(m).map((t) => [t.key, t.mark]));
  assert.equal(marks.load, 'warning');
  Object.keys(marks).filter((k) => k !== 'load').forEach((k) => assert.equal(marks[k], '', k));
});

test('a disk reason marks only the tile of its path', () => {
  const m = linux();
  m.report.machine.volumes.push({ path: '/srv/src/example-repo', roles: ['projects'], free_bytes: 100e9, total_bytes: 4000e9 });
  m.health = { state: 'critical', reasons: [reason('disk_free_low', 'critical', 'disk', 'Disk 2.5% free at /srv/src/example-repo (93.1 GiB of 3725.3 GiB), below 5%.', '/srv/src/example-repo')], readings: readings() };
  const marks = Object.fromEntries(X.tiles(m).map((t) => [t.key, t.mark]));
  assert.equal(marks['disk:/srv/src/example-repo'], 'critical');
  assert.equal(marks['disk:/home/user'], '');
});

test('a metric with a warning and a critical reason is critical', () => {
  const reasons = [reason('a', 'warning', 'memory', 'w'), reason('b', 'critical', 'memory', 'c'), reason('c', 'warning', 'load', 'w')];
  assert.equal(X.markOf(reasons, 'memory'), 'critical');
  assert.equal(X.markOf(reasons.slice(0, 1), 'memory'), 'warning');
  assert.equal(X.markOf(reasons, 'swap'), '');
  assert.equal(X.markOf([reason('r', 'unknown', 'heartbeat', 'x')], 'heartbeat'), '', 'an unknown state marks no tile');
  assert.equal(X.markOf(null, 'cpu'), '');
  const disks = [reason('d', 'warning', 'disk', 'w', '/home/user'), reason('d', 'critical', 'disk', 'c', '/srv')];
  assert.equal(X.markOf(disks, 'disk', '/home/user'), 'warning');
  assert.equal(X.markOf(disks, 'disk', '/srv'), 'critical');
  assert.equal(X.markOf(disks, 'disk', '/elsewhere'), '');
  assert.equal(X.markOf(disks, 'disk'), 'critical', 'without a path, any disk reason counts');
});

test('an unknown machine keeps its last numbers, muted', () => {
  const m = linux({ health: { state: 'unknown', reasons: [reason('unreachable', 'unknown', 'heartbeat', 'No heartbeat for 30 seconds.')], readings: readings() } });
  const t = X.tiles(m);
  assert.equal(byKey(t).cpu.value, '18%');
  t.forEach((tile) => { assert.equal(tile.muted, true, tile.key); assert.equal(tile.mark, '', tile.key); });
  assert.equal(X.isMuted(m), true);
  assert.equal(X.isMuted(linux()), false);
});

test('an uptime is days and hours, hours and minutes, or minutes', () => {
  assert.equal(X.uptimeText(0), '0 min');
  assert.equal(X.uptimeText(59 * 60000), '59 min');
  assert.equal(X.uptimeText(60 * 60000), '1 h 0 min');
  assert.equal(X.uptimeText(5 * 3600000 + 3 * 60000), '5 h 3 min');
  assert.equal(X.uptimeText(25 * 3600000), '1 d 1 h');
  assert.equal(X.uptimeText(12 * DAY + 4 * 3600000), '12 d 4 h');
  assert.equal(X.uptimeText(null), '');
  assert.equal(X.uptimeText(undefined), '');
});

test('the Machines list shows the key numbers, each marked by its reason, and leaves out a null reading', () => {
  const m = linux({ health: {
    state: 'critical',
    reasons: [reason('disk_free_low', 'critical', 'disk', 'Disk 4.0% free at /home/user (18.6 GiB of 465.0 GiB), below 5%.', '/home/user'), reason('memory_available_low', 'warning', 'memory', 'Memory available 7.9% (2.8 GiB of 36.0 GiB), below 10%.')],
    readings: readings({ memory_used_pct: 92.1, disk_free_pct_min: 4.0 }),
  } });
  assert.deepEqual(X.listParts(m), [
    { metric: 'cpu', text: 'CPU 18%', mark: '' },
    { metric: 'load', text: 'load 0.12', mark: '' },
    { metric: 'memory', text: 'mem 92%', mark: 'warning' },
    { metric: 'disk', text: 'disk 4% free', mark: 'critical' },
  ]);
  assert.deepEqual(X.listParts(older()).map((p) => p.text), ['load 0.10', 'mem 50%']);
  assert.deepEqual(X.listParts({ health: { state: 'unknown', reasons: [], readings: { cpu_used_pct: null, load_per_core: null, memory_used_pct: null, swap_used_pct: null, disk_free_pct_min: null } } }), []);
  assert.deepEqual(X.listParts({}), []);
});

test('the charts that an answer draws', () => {
  const t = [1, 2, 3];
  const empty = [null, null, null];
  assert.deepEqual(X.chartPlan(null), []);
  assert.deepEqual(X.chartPlan({ t: [] }), []);
  assert.deepEqual(X.chartPlan({ t: t, cpu_used_pct: empty, cpu_pressure_some_avg60_max: empty, memory_pressure_some_avg60_max: empty, io_pressure_some_avg60_max: empty }), ['load', 'memory', 'sessions']);
  assert.deepEqual(X.chartPlan({ t: t }), ['load', 'memory', 'sessions'], 'an answer without the columns draws none of theirs');
  assert.deepEqual(X.chartPlan({ t: t, cpu_used_pct: [null, 18.4, null], memory_pressure_some_avg60_max: [0, 0, null] }), ['cpu', 'load', 'memory', 'pressure', 'sessions']);
  assert.deepEqual(X.chartPlan({ t: t, io_pressure_some_avg60_max: [null, null, 0.6] }), ['load', 'memory', 'pressure', 'sessions']);
  assert.deepEqual(X.chartPlan({ t: t, cpu_used_pct: [18, 19, 20], io_pressure_some_avg60_max: [1, 1, 1] }), ['cpu', 'load', 'memory', 'pressure', 'sessions']);
});

test('a revoked machine reads no ring', () => {
  assert.equal(X.readsRing(linux()), true);
  assert.equal(X.readsRing(linux({ revoked_at: 1765690009860 })), false);
});

test('the ring is read every 5 minutes', () => {
  assert.equal(X.REFRESH_MS, 5 * 60000);
});
