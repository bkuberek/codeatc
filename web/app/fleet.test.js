'use strict';
// Run with `node --test web/app`.
const test = require('node:test');
const assert = require('node:assert/strict');
const F = require('./fleet.js');

const readings = (over) => Object.assign({ cpu_used_pct: 18.4, load_per_core: 0.12, memory_used_pct: 40.0, swap_used_pct: 3.1, disk_free_pct_min: 81.2 }, over);
const reason = (code, state, metric, text, path) => Object.assign({ code, state, metric, text }, path ? { path } : {});

// machine is a healthy, reachable machine as GET /v1/machines lists it.
function machine(over) {
  return Object.assign({
    id: 'm-alpha', name: 'alpha', os: 'linux', arch: 'amd64', status: 'reachable', labd_version: '0.4.2', last_beat_at: 1000000,
    allow_workers: true, effective_worker_cap: 4, live_workers: 2, live_sessions: 5, warnings: [], subscriptions: [],
    health: { state: 'ok', reasons: [], readings: readings() },
  }, over);
}

test('a machine has one status, from its reachability and then its health', () => {
  assert.deepEqual(F.statusOf(machine()), { key: 'healthy', text: 'healthy', kind: 'ok' });
  assert.equal(F.statusOf(machine({ health: { state: 'warning', reasons: [], readings: {} } })).kind, 'warn');
  assert.equal(F.statusOf(machine({ health: { state: 'critical', reasons: [], readings: {} } })).key, 'critical');
  assert.equal(F.statusOf(machine({ status: 'unreachable', health: { state: 'unknown', reasons: [], readings: {} } })).key, 'unreachable');
  assert.equal(F.statusOf(machine({ status: 'unreachable' })).kind, 'bad', 'unreachable wins over a healthy last report');
  assert.equal(F.statusOf(machine({ status: 'revoked' })).key, 'revoked');
  assert.deepEqual(F.statusOf(machine({ health: undefined })), { key: 'unknown', text: 'unknown', kind: 'muted' });
});

test('the notes of a status are the reasons and then the report warnings', () => {
  const m = machine({ warnings: ['otlp_unavailable'], health: { state: 'critical', readings: readings(), reasons: [
    reason('disk_free_low', 'critical', 'disk', 'Disk 4.0% free at /home/user, below 5%.', '/home/user'),
    reason('memory_available_low', 'warning', 'memory', 'Memory available 7.9%, below 10%.'),
  ] } });
  assert.deepEqual(F.notesOf(m), {
    reasons: [{ state: 'critical', text: 'Disk 4.0% free at /home/user, below 5%.' }, { state: 'warning', text: 'Memory available 7.9%, below 10%.' }],
    warnings: ['otlp_unavailable'], count: 3,
  });
  assert.equal(F.notesOf(machine({ warnings: undefined })).count, 0);
});

test('the meters are CPU, memory and disk used, marked by their reasons, with the load of the report', () => {
  const ok = F.meters(machine());
  assert.equal(ok.muted, false);
  assert.equal(ok.load, null, 'no report, no load');
  assert.deepEqual(ok.list.map((t) => [t.key, t.text, t.pct, t.mark]), [['cpu', '18%', 18.4, ''], ['memory', '40%', 40, ''], ['disk', '19%', 18.8, '']]);
  assert.equal(ok.list[0].title, 'CPU 18% used');
  const loaded = F.meters(machine({ report: { machine: { cores: 8, load_1: 2, load_5: 1, load_15: 1 } } }));
  assert.equal(loaded.load.text, '0.3× ok');
  assert.equal(loaded.list[0].title, 'CPU 18% used · CPU load 0.3 per thread, ok');
  assert.equal(ok.list[2].title, 'Disk 19% used, 81% free on the fullest volume');

  const hot = F.meters(machine({ health: { state: 'critical', readings: readings({ load_per_core: 3.2, memory_used_pct: 92.1, disk_free_pct_min: 4 }), reasons: [
    reason('load_high', 'critical', 'load', 'Load 3.20 per core.'), reason('memory_available_low', 'warning', 'memory', 'Memory low.'),
    reason('disk_free_low', 'critical', 'disk', 'Disk low.', '/home/user'),
  ] } }));
  assert.deepEqual(hot.list.map((t) => t.text + ':' + t.mark), ['18%:', '92%:warning', '96%:critical']);
});

test('a reading that is null is a dash with no bar, and an unknown state mutes the meters', () => {
  const m = F.meters(machine({ status: 'unreachable', health: { state: 'unknown', reasons: [], readings: readings({ cpu_used_pct: null, load_per_core: null, disk_free_pct_min: null }) } }));
  assert.equal(m.muted, true);
  assert.deepEqual(m.list.map((t) => [t.text, t.pct]), [['—', null], ['40%', 40], ['—', null]]);
  assert.equal(m.list[0].title, 'CPU not reported');
  assert.equal(m.load, null, 'no load reported, no load shown');
  assert.deepEqual(F.meters({}).list.map((t) => t.text), ['—', '—', '—']);
});

test('workers are the live workers against the cap, with every live session under them', () => {
  assert.deepEqual(F.workersOf(machine()), { text: '2 / 4', pct: 50, full: false, sessions: '5 sessions', takes: true });
  assert.equal(F.workersOf(machine({ live_workers: 4 })).full, true);
  assert.equal(F.workersOf(machine({ live_workers: 6 })).pct, 100);
  assert.equal(F.workersOf(machine({ live_sessions: 1 })).sessions, '1 session');
  assert.deepEqual(F.workersOf(machine({ effective_worker_cap: 0, live_workers: 0, allow_workers: false })), { text: '0 / 0', pct: 0, full: false, sessions: '5 sessions', takes: false });
});

test('an account is its email\'s domain or a short name on a chip, never an email', () => {
  assert.equal(F.accountLabel('user@example.com'), 'example.com');
  assert.equal(F.accountLabel('Team plan'), 'Team plan');
  assert.equal(F.accountLabel('A very long subscription name'), 'A very long subsc…');
  assert.equal(F.accountLabel(''), 'Unattributed');
  assert.equal(F.accountLabel(null), 'Unattributed');
  assert.equal(F.accountLabel('not an @ email'), 'not an @ email');
});

test('a chip has the provider, the short label, the full account as its title and the weekly use', () => {
  const windows = [
    { provider: 'claude', subscription_id: 's1', window_name: 'five_hour', used_pct: 12 },
    { provider: 'claude', subscription_id: 's1', window_name: 'weekly', used_pct: 61.4, at_least: false },
    { provider: 'codex', subscription_id: 's2', window_name: 'weekly', used_pct: 96, at_least: true },
    { provider: 'codex', subscription_id: 's3', window_name: 'weekly', used_pct: null },
  ];
  const m = machine({ subscriptions: [
    { provider: 'claude', subscription_id: 's1', name: 'user@example.com', manual: false },
    { provider: 'codex', subscription_id: 's2', name: 'dev@example.org', manual: true },
    { provider: 'codex', subscription_id: 's3', name: null, manual: false },
  ] });
  assert.deepEqual(F.providerChips(m, windows).map(({ details, ...c }) => c), [
    { provider: 'claude', label: 'example.com', use: '61%', full: 'Claude Code: user@example.com · weekly 61%', weekly: { pct: 61.4, atLeast: false }, kind: 'ok', version: '' },
    { provider: 'codex', label: 'example.org', use: '96%', full: 'Codex: dev@example.org (manual) · weekly at least 96%', weekly: { pct: 96, atLeast: true }, kind: 'bad', version: '' },
    { provider: 'codex', label: 'Unattributed', use: '', full: 'Codex: Unattributed', weekly: null, kind: '', version: '' },
  ]);
  assert.equal(F.weeklyOf(windows, 'claude', null), null);
  assert.deepEqual(F.providerChips(machine({ subscriptions: undefined }), []), []);
});

test('a chip carries its provider CLI version from the last report, and none when it is unknown', () => {
  const m = machine({
    subscriptions: [
      { provider: 'claude', subscription_id: 's1', name: 'user@example.com', manual: false },
      { provider: 'codex', subscription_id: 's2', name: 'dev@example.org', manual: false },
    ],
    providers: [
      { provider: 'claude', present: true, version: '2.1.353', sign_in: 'signed_in' },
      { provider: 'codex', present: true, sign_in: 'unknown' },
    ],
  });
  const chips = F.providerChips(m, []);
  assert.deepEqual(chips.map((c) => c.version), ['2.1.353', '']);
  assert.equal(chips[0].details[2], 'CLI 2.1.353');
  assert.equal(chips[1].details[2], 'CLI version unknown');
  const gone = machine({ subscriptions: m.subscriptions, providers: [{ provider: 'claude', present: false, version: '2.1.353', sign_in: 'unknown' }] });
  assert.equal(F.providerChips(gone, [])[0].version, '', 'a CLI that is not installed has no version');
  assert.equal(F.providerChips(machine({ subscriptions: m.subscriptions }), [])[0].version, '', 'an older console sends no providers');
});

test('the system is the OS by its name and the architecture', () => {
  assert.deepEqual(F.systemOf(machine()), { os: 'linux', name: 'Linux', arch: 'amd64', text: 'Linux · amd64', raw: 'linux/amd64' });
  assert.equal(F.systemOf(machine({ os: 'darwin', arch: 'arm64' })).text, 'macOS · arm64');
  assert.equal(F.systemOf(machine({ os: 'plan9', arch: '' })).text, 'plan9');
  assert.equal(F.systemOf({}).text, '');
});

test('heard is a relative time, stale while unreachable or past a minute', () => {
  const now = 1000000;
  assert.deepEqual([F.heardOf(machine(), now + 2000).text, F.heardOf(machine(), now + 2000).stale], ['now', false]);
  assert.deepEqual([F.heardOf(machine(), now + 45000).text, F.heardOf(machine(), now + 45000).stale], ['45s ago', false]);
  assert.equal(F.heardOf(machine(), now + F.STALE_MS + 1000).stale, true);
  assert.equal(F.heardOf(machine({ status: 'unreachable' }), now + 1000).stale, true);
  assert.deepEqual([F.heardOf(machine({ last_beat_at: null }), now).text, F.heardOf(machine({ last_beat_at: null }), now).stale], ['never', true]);
});

test('atcd is flagged only when it differs from the console', () => {
  assert.deepEqual(F.atcdOf(machine(), '0.4.2'), { version: '0.4.2', flag: null });
  assert.equal(F.atcdOf(machine(), '0.4.3').flag.text, 'update available');
  assert.equal(F.atcdOf(machine(), '0.4.1').flag.text, 'newer than console');
  assert.equal(F.atcdOf(machine({ labd_version: '' }), '0.4.2').version, '');
});

test('the fleet line counts machines, sessions, workers against the caps that take them, and what needs a look', () => {
  const fleet = [
    machine(),
    machine({ id: 'b', live_workers: 1, live_sessions: 1, health: { state: 'warning', reasons: [], readings: {} } }),
    machine({ id: 'c', allow_workers: false, effective_worker_cap: 2, live_workers: 0, live_sessions: 0, health: { state: 'critical', reasons: [], readings: {} } }),
    machine({ id: 'd', status: 'unreachable', live_workers: 0, live_sessions: 0 }),
  ];
  assert.deepEqual(F.summary(fleet).map((p) => p.text + (p.kind ? ':' + p.kind : '')),
    ['4 machines', '6 sessions', '3 / 8 workers', '1 critical:bad', '1 warning:warn', '1 unreachable:bad']);
  assert.deepEqual(F.summary([machine()]).map((p) => p.text), ['1 machine', '5 sessions', '2 / 4 workers', 'all healthy']);
  assert.deepEqual(F.summary([]).map((p) => p.text), ['0 machines', '0 sessions', '0 / 0 workers']);
});

test('the fleet line says all healthy only when every machine is reachable, reporting and healthy', () => {
  const tail = (fleet) => F.summary(fleet).slice(3).map((p) => p.text + (p.kind ? ':' + p.kind : ''));
  const health = (state) => ({ state: state, reasons: [], readings: {} });
  assert.deepEqual(tail([machine(), machine({ id: 'b' })]), ['all healthy:ok']);
  assert.deepEqual(tail([machine({ health: health('unknown') })]), ['1 unknown:muted'], 'a reachable machine with no report or a stale one');
  assert.deepEqual(tail([machine({ health: undefined })]), ['1 unknown:muted']);
  assert.deepEqual(tail([machine(), machine({ id: 'b', health: health('unknown') })]), ['1 unknown:muted'], 'one unknown among healthy machines');
  assert.deepEqual(tail([machine({ status: 'unreachable' })]), ['1 unreachable:bad']);
  assert.deepEqual(tail([machine({ status: 'revoked' })]), ['1 revoked:dim']);
  assert.deepEqual(tail([machine(), machine({ id: 'b', health: health('warning') })]), ['1 warning:warn']);
  assert.deepEqual(tail([machine({ health: health('critical') })]), ['1 critical:bad']);
  assert.deepEqual(tail([
    machine({ health: health('critical') }), machine({ id: 'b', health: health('warning') }), machine({ id: 'c', health: health('warning') }),
    machine({ id: 'd', health: health('unknown') }), machine({ id: 'e', status: 'unreachable' }), machine({ id: 'f', status: 'revoked' }), machine({ id: 'g' }),
  ]), ['1 critical:bad', '2 warnings:warn', '1 unknown:muted', '1 unreachable:bad', '1 revoked:dim']);
});

test('a chip has the weekly limit inside it and its details: provider, account, CLI, windows with their resets, last read', () => {
  const now = Date.UTC(2026, 11, 31, 12, 0, 0);
  const resets = Date.UTC(2027, 0, 3, 14, 0, 0);
  const windows = [
    { provider: 'claude', subscription_id: 's1', window_name: 'weekly', used_pct: 6.2, at_least: false, resets_at: resets, observed_at: now - 120000 },
    { provider: 'claude', subscription_id: 's1', window_name: 'five_hour', used_pct: 41, at_least: true, resets_at: null, observed_at: now - 60000 },
    { provider: 'claude', subscription_id: 's9', window_name: 'weekly', used_pct: 90, observed_at: now },
  ];
  const m = machine({
    subscriptions: [{ provider: 'claude', subscription_id: 's1', name: 'user@example.com', manual: true }, { provider: 'codex', subscription_id: null, name: null, manual: false }],
    providers: [{ provider: 'claude', present: true, version: '2.1.353', sign_in: 'signed_in' }],
  });
  const [claude, codex] = F.providerChips(m, windows, now);
  assert.equal(claude.use, '6%');
  assert.equal(claude.kind, 'ok');
  const d = claude.details;
  assert.deepEqual(d.slice(0, 3), ['Claude Code', 'Account: user@example.com (manual)', 'CLI 2.1.353']);
  assert.match(d[3], /^Weekly limit 6% · resets .+/);
  assert.ok(d[3].includes(new Date(resets).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })), d[3] + ' names the reset time');
  assert.equal(d[4], '5-hour session at least 41%');
  assert.equal(d[5], 'Read 1m ago');
  assert.equal(d.length, 6, 'another subscription\'s window is not this chip\'s');
  assert.equal(codex.use, '');
  assert.deepEqual(codex.details, ['Codex', 'Account: Unattributed', 'CLI version unknown', 'Weekly limit unknown']);
  assert.equal(F.windowLabel('seven_day_opus'), 'Seven day opus');
});

test('the load is per thread, on the larger of the 1- and 5-minute load, with a level', () => {
  const at = (load1, load5, os) => F.loadOf(machine({ os: os || 'linux', report: { machine: { cores: 8, load_1: load1, load_5: load5, load_15: 1 } } }));
  assert.deepEqual([0, 5.5, 5.6, 7.9, 8, 12, 12.1].map((l) => at(l, 0).level), ['ok', 'ok', 'busy', 'busy', 'full', 'full', 'overloaded']);
  assert.deepEqual([at(2, 13.1).text, at(13.1, 2).text], ['1.6× overloaded', '1.6× overloaded'], 'the larger of the two counts');
  assert.deepEqual([at(4, 0).mark, at(6, 0).mark, at(9, 0).mark, at(13, 0).mark], ['ok', 'busy', 'warning', 'critical']);
  assert.equal(at(13.1, 2).label, 'CPU load 1.6 per thread, overloaded');
  assert.equal(F.loadOf(machine()), null);
  assert.equal(F.loadOf(machine({ report: { machine: { cores: 0, load_1: 1 } } })), null);

  const linux = F.loadOf(machine({ report: { machine: {
    cores: 8, load_1: 13.1, load_5: 9.8, load_15: 7.2, cpu_model: 'Example CPU 9000',
    cpu_pressure_some_avg10: 30, cpu_pressure_some_avg60: 22, cpu_pressure_some_avg300: 10.4,
    io_pressure_some_avg10: 0.4, io_pressure_some_avg60: 0.6, io_pressure_some_avg300: 0.5,
    top_processes: [{ name: 'node', cpu_pct: 180.4 }, { name: 'go', cpu_pct: 95 }], cpu_throttled: true,
  } } }));
  assert.deepEqual(linux.details, [
    'CPU load: overloaded, 1.6× (13.1 / 8 threads)',
    'CPU-bound: work waits for the CPU 22% of the time; fewer workers would run faster.',
    'The level reads the larger of the 1 and 5 min load; the status word reads the 5 min load',
    'Load 13.10 · 9.80 · 7.20 (1, 5, 15 min)',
    'Load per thread 1.64 · 1.23 · 0.90',
    '8 threads · Example CPU 9000',
    'CPU pressure 30% · 22% · 10% (10 s, 1 min, 5 min)',
    'IO pressure 0% · 1% · 1% (10 s, 1 min, 5 min)',
    'Busiest: node 180% · go 95%',
    'Thermal throttling since the last reading',
  ]);

  const mac = F.loadOf(machine({ os: 'darwin', report: { machine: { cores: 10, load_1: 4, load_5: 3, load_15: 2, cpu_model: 'Apple M1 Pro', performance_cores: 8, efficiency_cores: 2 } } }));
  assert.equal(mac.text, '0.4× ok');
  assert.equal(mac.label, 'CPU load 0.4 per core, ok');
  assert.deepEqual(mac.details, [
    'CPU load: ok, 0.4× (4.0 / 10 cores (8 performance, 2 efficiency))',
    'Plenty of room.',
    'The level reads the larger of the 1 and 5 min load; the status word reads the 5 min load',
    'Load 4.00 · 3.00 · 2.00 (1, 5, 15 min)',
    'Load per core 0.40 · 0.30 · 0.20',
    '10 cores (8 performance, 2 efficiency) · Apple M1 Pro',
  ]);
});

test('the load reading says in one line what the load means', () => {
  assert.equal(F.loadReading('ok', 0.2), 'Plenty of room.');
  assert.equal(F.loadReading('busy', 0.8, 0.5), 'Busy, with some room left.');
  assert.equal(F.loadReading('full', 1.2, 8), 'Every thread is busy; work waits for the CPU 8% of the time. More work will wait.');
  assert.equal(F.loadReading('overloaded', 1.83), 'CPU-bound: about 1.8 tasks want each thread; fewer workers would run faster.');
  assert.equal(F.loadReading('overloaded', 2, 3, 40), 'Disk-bound: work waits on the disk 40% of the time; the load counts that waiting, so the CPU may have room.');
});

test('placement explains why new workers would not go to a machine, apart from its status', () => {
  const GiB = 1073741824;
  const machines = [
    machine({ id: 'a', live_workers: 4, effective_worker_cap: 4, report: { machine: { memory_available_bytes: 3.1 * GiB, memory_pressure: 'warn' }, capacity: { available: false, reasons: ['memory_low', 'memory_pressure', 'disk_low'] } } }),
    machine({ id: 'b', live_workers: 0, effective_worker_cap: 4, report: { machine: { memory_available_bytes: 40 * GiB }, capacity: { available: true, reasons: [] } } }),
    machine({ id: 'c', allow_workers: false, live_workers: 1, effective_worker_cap: 2 }),
    machine({ id: 'd', status: 'unreachable', live_workers: 3 }),
  ];
  const shares = F.fairShare(machines);
  assert.deepEqual(Object.keys(shares).sort(), ['a', 'b'], 'the pool is the reachable machines that take workers');
  assert.deepEqual([shares.a.share, shares.a.over, shares.b.over], [2, true, false]);
  assert.deepEqual(F.placementOf(machines[0], shares, 4 * GiB), [
    'At its worker cap: 4 of 4 workers; no new workers.',
    'Over its fair share of workers: 4 running, fair share 2.0; new workers go to other machines first.',
    'Below the memory floor: 3.1 GiB available, floor 4 GiB; no new workers.',
    'Memory pressure warn: atcd takes no workers.',
    'Less than 10 GiB free on the home disk: atcd takes no workers.',
  ]);
  assert.deepEqual(F.placementOf(machines[0], shares, null).slice(2, 3), ['Less than 4 GiB of memory available: atcd takes no workers.'], 'without the floor, atcd\'s own');
  assert.deepEqual(F.placementOf(machines[1], shares, 4 * GiB), []);
  assert.deepEqual(F.placementOf(machines[2], shares, 4 * GiB), ['Not taking workers: the owner has not marked it for workers.']);
  assert.deepEqual(F.placementOf(machines[3], shares, 4 * GiB), [], 'an unreachable machine has its status to say so');
  assert.match(F.warningText('otlp_unavailable'), /^Telemetry does not reach atcd/);
  assert.equal(F.warningText('something_new'), '');
});

test('descriptions end each line with one full stop', () => {
  assert.equal(F.sentences(['CPU load: ok, 0.4×', 'Plenty of room.', 'Busiest: node 9%']), 'CPU load: ok, 0.4×. Plenty of room. Busiest: node 9%.');
});
