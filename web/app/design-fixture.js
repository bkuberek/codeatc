// Prototype of proposal 0016 (messaging and approvals): the invented conversations, decisions and artifacts the
// prototype shows beside what the demo console holds. Design branch only; never merged. Every name is invented.
(function (root) {
  'use strict';

  function svgURL(svg) { return 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg); }
  function esc(s) { return String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;'); }

  var FONT = "font-family='Inter, -apple-system, Segoe UI, sans-serif'";
  var MONO = "font-family='JetBrains Mono, Menlo, monospace'";

  // --- invented designs, screenshots and documents, drawn as SVG ---

  function frame(w, h, inner, bg) {
    return "<svg xmlns='http://www.w3.org/2000/svg' width='" + w + "' height='" + h + "' viewBox='0 0 " + w + ' ' + h + "'>" +
      "<rect width='" + w + "' height='" + h + "' fill='" + (bg || '#f4f6fb') + "'/>" + inner + '</svg>';
  }

  // comboboxMock is a design of the station picker: variant 'a' (an inline hint), 'b' (illustrated), 'loading' (skeleton).
  function comboboxMock(variant) {
    var s = "<rect x='40' y='36' width='720' height='448' rx='18' fill='#fff' stroke='#dde3ee'/>" +
      "<text x='72' y='84' " + FONT + " font-size='20' font-weight='650' fill='#0b1220'>Pick a station</text>" +
      "<text x='72' y='108' " + FONT + " font-size='13' fill='#4a5874'>Stations report every 10 minutes; search by name or code.</text>" +
      "<rect x='72' y='128' width='656' height='48' rx='10' fill='#fff' stroke='#2563eb' stroke-width='2'/>" +
      "<circle cx='98' cy='152' r='7' fill='none' stroke='#5b6b8c' stroke-width='2'/><path d='M103 157l6 6' stroke='#5b6b8c' stroke-width='2'/>" +
      "<text x='120' y='158' " + FONT + " font-size='15' fill='#0b1220'>" + (variant === 'loading' ? 'harb' : 'zzq') + "</text>" +
      "<rect x='72' y='188' width='656' height='" + (variant === 'b' ? 272 : 232) + "' rx='12' fill='#fff' stroke='#dde3ee'/>";
    if (variant === 'loading3') {
      for (var k = 0; k < 3; k++) s += "<rect x='96' y='" + (214 + k * 42) + "' width='" + (300 - k * 40) + "' height='12' rx='6' fill='#ebeff6'/>";
    } else if (variant === 'loading') {
      for (var i = 0; i < 5; i++) {
        s += "<rect x='96' y='" + (210 + i * 42) + "' width='28' height='28' rx='6' fill='#ebeff6'/>" +
          "<rect x='138' y='" + (214 + i * 42) + "' width='" + (260 - i * 22) + "' height='10' rx='5' fill='#ebeff6'/>" +
          "<rect x='138' y='" + (230 + i * 42) + "' width='" + (150 + i * 12) + "' height='8' rx='4' fill='#f1f4f9'/>";
      }
    } else if (variant === 'a') {
      s += "<text x='96' y='226' " + FONT + " font-size='14' font-weight='600' fill='#0b1220'>No station matches “zzq”</text>" +
        "<text x='96' y='250' " + FONT + " font-size='13' fill='#4a5874'>Check the code, or try the harbour’s name.</text>" +
        "<line x1='96' y1='274' x2='704' y2='274' stroke='#ebeff6'/>" +
        "<text x='96' y='302' " + FONT + " font-size='12' font-weight='600' fill='#5b6b8c' letter-spacing='1'>RECENT</text>";
      ['Harbor North · HBN', 'Tidewater Pier 4 · TWP4', 'Outer Reef Buoy · ORB'].forEach(function (t, j) {
        s += "<circle cx='104' cy='" + (330 + j * 36) + "' r='5' fill='#14b8a6'/><text x='120' y='" + (335 + j * 36) + "' " + FONT + " font-size='14' fill='#0b1220'>" + esc(t) + '</text>';
      });
    } else {
      s += "<circle cx='400' cy='268' r='44' fill='#eef4ff'/><path d='M380 268h40M400 248v40' stroke='#7aa2ff' stroke-width='4' stroke-linecap='round' transform='rotate(45 400 268)'/>" +
        "<text x='400' y='344' text-anchor='middle' " + FONT + " font-size='16' font-weight='650' fill='#0b1220'>Nothing found for “zzq”</text>" +
        "<text x='400' y='368' text-anchor='middle' " + FONT + " font-size='13' fill='#4a5874'>Stations are named after their harbour.</text>" +
        "<rect x='328' y='390' width='144' height='36' rx='9' fill='#ffb547'/><text x='400' y='413' text-anchor='middle' " + FONT + " font-size='13' font-weight='650' fill='#070b14'>Browse all</text>";
    }
    return svgURL(frame(800, 520, s));
  }

  // phoneShot is a screenshot of the photo app on a phone, syncing.
  function phoneShot() {
    var s = "<rect x='0' y='0' width='390' height='44' fill='#fff'/><text x='24' y='29' " + FONT + " font-size='15' font-weight='600' fill='#000'>9:41</text>" +
      "<rect x='0' y='44' width='390' height='64' fill='#fff'/><text x='20' y='86' " + FONT + " font-size='26' font-weight='700' fill='#0b1220'>Library</text>" +
      "<rect x='16' y='120' width='358' height='64' rx='14' fill='#fff7e8' stroke='#ffd89a'/>" +
      "<text x='32' y='148' " + FONT + " font-size='14' font-weight='600' fill='#7a4b00'>Syncing 3 of 12 photos</text>" +
      "<rect x='32' y='160' width='326' height='8' rx='4' fill='#ffe6bd'/><rect x='32' y='160' width='82' height='8' rx='4' fill='#e08a00'/>";
    var colors = ['#b6d7ff', '#ffd1c2', '#c9f2e6', '#e7d6ff', '#ffe9a8', '#cfe3ff', '#ffc9d8', '#d7f5c8', '#f3d9b1'];
    for (var i = 0; i < 9; i++) {
      var x = 16 + (i % 3) * 122, y = 200 + Math.floor(i / 3) * 122;
      s += "<rect x='" + x + "' y='" + y + "' width='114' height='114' rx='6' fill='" + colors[i] + "'/>";
      if (i > 2) s += "<circle cx='" + (x + 98) + "' cy='" + (y + 98) + "' r='9' fill='rgba(0,0,0,.45)'/><path d='M" + (x + 94) + ' ' + (y + 98) + 'h8M' + (x + 98) + ' ' + (y + 94) + "v8' stroke='#fff' stroke-width='2'/>";
    }
    s += "<rect x='0' y='780' width='390' height='64' fill='#fff' stroke='#eee'/>";
    ['Library', 'Albums', 'Sync', 'Settings'].forEach(function (t, j) {
      s += "<text x='" + (48 + j * 98) + "' y='818' text-anchor='middle' " + FONT + " font-size='11' fill='" + (j === 2 ? '#e08a00' : '#8d9bb8') + "'>" + t + '</text>';
    });
    return svgURL(frame(390, 844, s, '#f2f2f7'));
  }

  // traceShot is a terminal screenshot of a sync trace.
  function traceShot() {
    var lines = [
      ['#8d9bb8', '$ QUILL_TRACE=sync npm run device:replay -- --net flaky'],
      ['#c2cbdd', '12:04:11.201  queue   enqueue photo_8841 (2.1 MB)'],
      ['#c2cbdd', '12:04:11.340  net     offline'],
      ['#ffb547', '12:04:11.341  retry   schedule photo_8841 in 4s (attempt 1)'],
      ['#c2cbdd', '12:04:13.902  net     online (wifi)'],
      ['#ff6b6b', '12:04:13.903  retry   clearAll() on reconnect  <- timer dropped'],
      ['#c2cbdd', '12:04:13.903  queue   idle, 11 pending'],
      ['#8d9bb8', '...           (no upload for 5m 12s)'],
      ['#4de3c1', '12:09:25.118  queue   manual resume: 11 uploads started'],
    ];
    var s = "<rect x='0' y='0' width='860' height='34' fill='#111a2c'/><circle cx='20' cy='17' r='6' fill='#ff6b6b'/><circle cx='40' cy='17' r='6' fill='#ffb547'/><circle cx='60' cy='17' r='6' fill='#4de3c1'/>" +
      "<text x='430' y='22' text-anchor='middle' " + MONO + " font-size='12' fill='#8d9bb8'>why-the-sync-queue-stalls — nova</text>";
    lines.forEach(function (l, i) { s += "<text x='24' y='" + (70 + i * 28) + "' " + MONO + " font-size='14' fill='" + l[0] + "'>" + esc(l[1]) + '</text>'; });
    return svgURL(frame(860, 340, s, '#070b14'));
  }

  // pdfPage draws page n of the load test report.
  function pdfPage(n) {
    var s = "<rect x='0' y='0' width='612' height='792' fill='#fff'/>";
    function bars(y, count, widths) { for (var i = 0; i < count; i++) s += "<rect x='64' y='" + (y + i * 18) + "' width='" + widths[i % widths.length] + "' height='8' rx='4' fill='#dde3ee'/>"; }
    if (n === 1) {
      s += "<text x='64' y='104' " + FONT + " font-size='26' font-weight='700' fill='#0b1220'>Load test: idempotency keys</text>" +
        "<text x='64' y='132' " + FONT + " font-size='13' fill='#4a5874'>Harbor payments API · branch lab/hb-112 · 2027-01-01</text>" +
        "<rect x='64' y='160' width='484' height='88' rx='10' fill='#f4f6fb'/>" +
        "<text x='84' y='192' " + FONT + " font-size='13' font-weight='600' fill='#0b1220'>Summary</text>" +
        "<text x='84' y='216' " + FONT + " font-size='12' fill='#2a3651'>p99 latency +3.1 ms at 2,400 req/s; no duplicate charge in 1.2 M retries.</text>" +
        "<text x='84' y='234' " + FONT + " font-size='12' fill='#2a3651'>The unique index holds under contention; the lock table stays under 40 rows.</text>";
      bars(280, 8, [484, 470, 440, 484, 300, 484, 455, 210]);
      s += "<text x='64' y='456' " + FONT + " font-size='14' font-weight='650' fill='#0b1220'>Latency by load</text>";
      [[120, 96], [180, 112], [240, 130], [300, 168], [360, 214]].forEach(function (b, i) {
        s += "<rect x='" + (84 + i * 96) + "' y='" + (680 - b[1] * 0.9) + "' width='34' height='" + (b[1] * 0.9) + "' rx='4' fill='#7aa2ff'/>" +
          "<rect x='" + (122 + i * 96) + "' y='" + (680 - (b[1] + 6) * 0.9) + "' width='34' height='" + ((b[1] + 6) * 0.9) + "' rx='4' fill='#ffb547'/>" +
          "<text x='" + (120 + i * 96) + "' y='700' text-anchor='middle' " + FONT + " font-size='11' fill='#4a5874'>" + (i + 1) * 600 + '/s</text>';
      });
      s += "<line x1='64' y1='680' x2='548' y2='680' stroke='#c5cddc'/>";
    } else {
      s += "<text x='64' y='96' " + FONT + " font-size='16' font-weight='650' fill='#0b1220'>" + (n === 2 ? 'Method' : 'Raw numbers') + '</text>';
      bars(120, 10, [484, 460, 484, 420, 484, 380, 470, 484, 300, 250]);
      s += "<rect x='64' y='330' width='484' height='180' rx='8' fill='none' stroke='#dde3ee'/>";
      for (var r = 0; r < 6; r++) s += "<line x1='64' y1='" + (360 + r * 30) + "' x2='548' y2='" + (360 + r * 30) + "' stroke='#ebeff6'/>";
      bars(540, 9, [484, 440, 484, 470, 320]);
    }
    s += "<text x='306' y='760' text-anchor='middle' " + FONT + " font-size='10' fill='#8d9bb8'>" + n + ' / 3</text>';
    return svgURL(frame(612, 792, s, '#fff'));
  }

  // --- documents ---

  var DOCS = {
    spec: '# Combobox empty state\n\nThe station picker shows a message when a search finds nothing. Two variants are attached.\n\n' +
      '## Variant A: inline hint\n\n- One line of help, and the **recent stations** under it.\n- No illustration; the list keeps its height.\n- Works in the 240 px popover of the map view.\n\n' +
      '## Variant B: illustrated\n\n- An icon, a sentence and a **Browse all** button.\n- Taller: the popover grows by 40 px.\n- Matches the empty states of the Stations page.\n\n' +
      '## Recommendation\n\nVariant A: it keeps the popover stable while the owner types, and recent stations are the likely next pick. ' +
      'Variant B reads better on the Stations page, where there is room.\n\n| | A | B |\n|---|---|---|\n| Height | 232 px | 272 px |\n| New strings | 2 | 3 |\n| Fits map popover | yes | no |\n',
    review: '# PR #412: idempotency keys for POST /v1/payments\n\n**Verdict:** ready to merge after the load test.\n\n' +
      '## What changed\n\n- `payments.idempotency_keys` with a unique index on `(account_id, key)`.\n- Middleware that replays the stored response for a repeated key within 24 h.\n- A sweeper that deletes keys older than 24 h, in batches of 5,000.\n\n' +
      '## Checked\n\n- [x] A retry after a timeout returns the first response\n- [x] Two concurrent requests with one key: one charge, one replay\n- [x] Keys of another account are not visible\n- [ ] Load at 2,400 req/s (the attached report)\n\n' +
      '## Risk\n\nThe index adds a write per request. The report shows +3.1 ms at p99, inside the 10 ms budget.\n',
    reviewer: '# Review of HB-109\n\nTwo blocking comments, one nit.\n\n1. **Blocking**: `listStores` still loads stock per row; the N+1 is moved, not removed (`store/list.go:88`).\n2. **Blocking**: the new query has no index on `stores.region_id`.\n3. Nit: the test name says "fast" but asserts nothing about time.\n\nI pushed nothing; the worker has the comments.\n',
    week: '# Lumen, week 52\n\n**Shipped:** dark-mode tokens for the surface scale (LUM-019), date picker keyboard navigation (LUM-017).\n\n' +
      '**In progress:** combobox with async options (LUM-021) waits on your choice of empty state.\n\n**Blocked:** nothing.\n\n' +
      '| Item | State | Worker |\n|---|---|---|\n| LUM-021 | waiting on you | combobox-with-async-options |\n| LUM-023 | in review | lumen-worker-4 |\n| LUM-024 | to do | — |\n',
    backfill: '2027-01-01T16:02:11Z backfill start window=2026-12-30T00:00Z..2026-12-31T06:00Z\n2027-01-01T16:02:12Z hours=30 stations=412 rows_est=51.2M\n' +
      '2027-01-01T16:14:40Z hour 01/30 done rows=1.71M dur=12m28s\n2027-01-01T16:26:03Z hour 02/30 done rows=1.69M dur=11m23s\n2027-01-01T16:37:51Z hour 03/30 done rows=1.70M dur=11m48s\n' +
      '2027-01-01T16:49:12Z hour 04/30 done rows=1.72M dur=11m21s\n2027-01-01T17:00:40Z hour 05/30 done rows=1.68M dur=11m28s\n2027-01-01T17:12:02Z hour 06/30 done rows=1.70M dur=11m22s\n' +
      '2027-01-01T17:12:02Z eta=4h44m rate=1.70M/h errors=0\n',
    diff: '# Diff summary\n\n| File | + | − |\n|---|---|---|\n| `payments/idempotency.go` | 184 | 0 |\n| `payments/middleware.go` | 61 | 12 |\n| `migrations/0031_idempotency_keys.sql` | 14 | 0 |\n| `payments/idempotency_test.go` | 240 | 0 |\n',
    measure: 'station_events  41.0M rows/day  compressed 30.6 GB/day\nrollups_hourly  9.9K rows/day   compressed 4.1 MB/day\nreplay of one month: 6h10m on 8 workers\n',
  };

  // --- the model ---

  // build answers the prototype's own threads, requests and artifacts, with times relative to now. ctx names the demo's
  // real sessions by handle, so a party links to a session when the demo has it.
  function build(now, ctx) {
    var min = 60000, hr = 3600000;
    function party(handle, role, provider, machine, project) {
      var live = ctx && ctx.sessions ? ctx.sessions[handle] : null;
      return { kind: 'session', handle: handle, role: role, provider: provider, machine: machine, project: project, lane_id: live ? live.lane_id : '' };
    }
    var P = {
      comboWorker: party('combobox-with-async-options', 'worker', 'claude', 'nova', 'lumen'),
      lumenCoord: party('lumen-coordinator-1', 'coordinator', 'codex', 'lyra', 'lumen'),
      harborCoord: party('harbor-coordinator-1', 'coordinator', 'claude', 'orion', 'harbor'),
      harborReviewer: party('harbor-reviewer-2', 'reviewer', 'codex', 'atlas', 'harbor'),
      harborWorker: party('idempotency-keys-for-post-v1-payments', 'worker', 'claude', 'vega', 'harbor'),
      tideCoord: party('tidewater-coordinator-1', 'coordinator', 'claude', 'atlas', 'tidewater'),
      tideWorker: party('retention-policy-for-raw-events', 'worker', 'claude', 'kepler', 'tidewater'),
      syncWorker: party('why-the-sync-queue-stalls', 'worker', 'claude', 'nova', 'quill'),
      photoWorker: party('photo-sync-protocol-sketch', 'worker', 'codex', 'orion', 'quill'),
      meridianCoord: party('meridian-coordinator-1', 'coordinator', 'claude', 'kepler', 'meridian'),
    };
    var A = {};
    function art(id, name, type, size, from, at, extra) {
      var a = { id: id, name: name, type: type, size: size, from: from, project: from.project, at: at, versions: [] };
      Object.keys(extra || {}).forEach(function (k) { a[k] = extra[k]; });
      A[id] = a;
      return a;
    }
    art('a-combo-v1', 'combobox-states.png', 'image', 48213, P.comboWorker, now - 3 * hr, { src: comboboxMock('loading3'), w: 800, h: 520, item: 'LUM-021', version: 1 });
    art('a-combo-v2', 'combobox-states.png', 'image', 51840, P.comboWorker, now - 38 * min, { src: comboboxMock('loading'), w: 800, h: 520, item: 'LUM-021', version: 2, prev: 'a-combo-v1' });
    art('a-combo-a', 'empty-state-a.png', 'image', 44120, P.comboWorker, now - 52 * min, { src: comboboxMock('a'), w: 800, h: 520, item: 'LUM-021' });
    art('a-combo-b', 'empty-state-b.png', 'image', 46980, P.comboWorker, now - 52 * min, { src: comboboxMock('b'), w: 800, h: 520, item: 'LUM-021' });
    art('a-spec', 'empty-state.md', 'markdown', 1290, P.comboWorker, now - 52 * min, { text: DOCS.spec, item: 'LUM-021' });
    art('a-review', 'review-summary.md', 'markdown', 1012, P.harborCoord, now - 24 * min, { text: DOCS.review, item: 'HB-112' });
    art('a-loadtest', 'load-test.pdf', 'pdf', 318400, P.harborCoord, now - 24 * min, { pages: [pdfPage(1), pdfPage(2), pdfPage(3)], w: 612, h: 792, item: 'HB-112' });
    art('a-diff', 'diff-summary.md', 'markdown', 402, P.harborCoord, now - 24 * min, { text: DOCS.diff, item: 'HB-112' });
    art('a-reviewer', 'review.md', 'markdown', 388, P.harborReviewer, now - 2 * hr, { text: DOCS.reviewer, item: 'HB-109' });
    art('a-backfill', 'backfill.log', 'text', 612, P.tideCoord, now - 12 * min, { text: DOCS.backfill, item: 'tw-28' });
    art('a-measure', 'storage.txt', 'text', 141, P.tideWorker, now - 70 * min, { text: DOCS.measure, item: 'tw-31' });
    art('a-trace', 'sync-trace.png', 'image', 88230, P.syncWorker, now - 18 * min, { src: traceShot(), w: 860, h: 340, item: 'QL-7' });
    art('a-phone', 'device.png', 'image', 201377, P.photoWorker, now - 9 * min, { src: phoneShot(), w: 390, h: 844, item: 'QL-9' });
    art('a-week', 'week-52.md', 'markdown', 520, P.lumenCoord, now - 5 * hr, { text: DOCS.week });
    A['a-combo-v2'].versions = ['a-combo-v1', 'a-combo-v2'];
    A['a-combo-v1'].versions = ['a-combo-v1', 'a-combo-v2'];

    var ITEMS = {
      'LUM-021': 'Combobox with async options', 'HB-112': 'Idempotency keys for POST /v1/payments', 'HB-109': 'Fix the N+1 query on the store list',
      'tw-28': 'Backfill the hourly rollups after the outage', 'tw-31': 'Retention policy for raw events', 'QL-7': 'Sync queue stalls on a flaky network',
      'QL-9': 'Photo sync protocol sketch', 'MR-4': 'Database version for the new region',
    };

    function msg(id, from, at, body, files, extra) {
      var m = { id: id, from: from, at: at, body: body, files: files || [] };
      Object.keys(extra || {}).forEach(function (k) { m[k] = extra[k]; });
      return m;
    }
    var OWNER = { kind: 'owner', handle: 'you' };
    var threads = [
      { id: 't-combo', with: P.comboWorker, project: 'lumen', item: 'LUM-021', subject: 'Loading state v2 for the station picker', waiting: true, unread: true,
        messages: [
          msg('msg-1', P.comboWorker, now - 3 * hr, 'The loading state of the station picker is in. The list keeps its height while the search runs, so the popover does not jump.', ['a-combo-v1']),
          msg('msg-2', OWNER, now - 2.4 * hr, 'Good. Make the skeleton rows match the real rows: icon, name and code. And keep five rows, not three.'),
          msg('msg-3', P.comboWorker, now - 38 * min, 'Done: five rows, each with the icon, the name and the code, at the real row height. v2 attached; v1 is kept beside it to compare. Should I also show the skeleton on the map popover?', ['a-combo-v2']),
        ] },
      { id: 't-merge', with: P.harborCoord, project: 'harbor', item: 'HB-112', subject: 'PR #412 is ready for your merge', waiting: true, unread: true,
        messages: [
          msg('msg-4', P.harborCoord, now - 24 * min, 'HB-112 passed review by harbor-reviewer-2 and CI. The load test report is attached to the approval I opened; summary here. I will not merge: the project merges by you.', ['a-review']),
        ] },
      { id: 't-sync', with: P.syncWorker, project: 'quill', item: 'QL-7', subject: 'Found why the sync queue stalls', waiting: true, unread: false,
        messages: [
          msg('msg-5', P.syncWorker, now - 80 * min, 'Reproduced on the flaky-network replay: uploads stop for about five minutes after the phone reconnects.'),
          msg('msg-6', P.syncWorker, now - 18 * min, 'Found it: the retry timer is cleared on reconnect (`clearAll()` in `sync/retry.ts`), and nothing schedules the queue again until the next photo. Trace attached. Fix is two lines; want me to add a regression test with the replay first?', ['a-trace']),
        ] },
      { id: 't-backfill', with: P.tideCoord, project: 'tidewater', item: 'tw-28', subject: 'Backfill: 6 of 30 hours done', waiting: false, unread: true,
        messages: [
          msg('msg-7', P.tideCoord, now - 12 * min, 'Backfill of the outage window is at 6 of 30 hours, 1.7 M rows an hour, no errors. ETA under 5 hours. Log attached.', ['a-backfill']),
        ] },
      { id: 't-retention', with: P.tideWorker, project: 'tidewater', item: 'tw-31', subject: 'Storage measured for raw events', waiting: false, unread: false,
        messages: [
          msg('msg-8', P.tideWorker, now - 70 * min, 'Measured today’s rate: 41 M raw events a day, 30.6 GB compressed. I asked you for the retention window in Approvals, with the cost table.', ['a-measure']),
        ] },
      { id: 't-review', with: P.harborReviewer, project: 'harbor', item: 'HB-109', subject: 'Review of HB-109: 2 blocking comments', waiting: false, unread: false,
        messages: [msg('msg-9', P.harborReviewer, now - 2 * hr, 'Two blocking comments on HB-109; details attached. The worker has them.', ['a-reviewer'])] },
      { id: 't-week', with: P.lumenCoord, project: 'lumen', item: null, subject: 'Lumen, week 52', waiting: false, unread: false,
        messages: [msg('msg-10', P.lumenCoord, now - 5 * hr, 'The week in Lumen: two items shipped, one waits on you.', ['a-week'])] },
    ];

    var requests = [
      { id: 'r-combo', kind: 'decision', state: 'at_owner', project: 'lumen', item: 'LUM-021', asker: P.comboWorker, coordinator: P.lumenCoord,
        question: 'Which empty state should the station picker ship with?',
        detail: 'A search that finds nothing shows one of two designs. Both are attached with the spec. **A** keeps the popover’s height and lists recent stations; **B** is illustrated and taller.',
        options: ['Variant A · inline hint', 'Variant B · illustrated', 'Neither: revise'],
        files: ['a-combo-a', 'a-combo-b', 'a-spec'], created_at: now - 52 * min, expires_at: now + 5 * hr,
        escalation: { by: P.lumenCoord, note: 'A design choice for the product, not the code: yours.', at: now - 47 * min } },
      { id: 'r-merge', kind: 'approval', state: 'at_owner', project: 'harbor', item: 'HB-112', asker: P.harborCoord,
        question: 'Merge PR #412 (idempotency keys) into main?',
        detail: 'Reviewed by harbor-reviewer-2, CI green. The load test at 2,400 req/s shows +3.1 ms at p99 and no duplicate charge in 1.2 M retries.',
        options: ['Merge', 'Hold for a longer load test', 'Reject'], files: ['a-loadtest', 'a-review', 'a-diff'], created_at: now - 24 * min, expires_at: now + 2 * 24 * hr },
      { id: 'r-photo', kind: 'check', state: 'at_owner', project: 'quill', item: 'QL-9', asker: P.photoWorker,
        question: 'Does the sync banner on your phone match this screenshot?',
        detail: 'I cannot run the app on a real device. On the simulator the banner shows “Syncing 3 of 12 photos” with the progress bar under it.',
        options: ['It matches', 'It does not match'], files: ['a-phone'], created_at: now - 9 * min, expires_at: now + 38 * min },
      { id: 'r-lock', kind: 'decision', state: 'at_coordinator', project: 'harbor', item: 'HB-112', asker: P.harborWorker, coordinator: P.harborCoord,
        question: 'Unique index or advisory lock for the key table?', detail: 'Both hold under the load test; the index is simpler.',
        options: ['Unique index', 'Advisory lock'], files: [], created_at: now - 6 * min, expires_at: now + 23 * hr },
      { id: 'r-pg', kind: 'decision', state: 'answered', project: 'meridian', item: 'MR-4', asker: P.meridianCoord,
        question: 'Which Postgres version for the new region?', options: ['Keep 16', 'Move to 17'], files: [],
        created_at: now - 26 * hr, expires_at: now + 20 * hr, closed_at: now - 25 * hr,
        answer: { option: 'Keep 16', comment: 'Match the other regions until the 17 upgrade lands everywhere.', notes: 2, at: now - 25 * hr } },
    ];

    return { threads: threads, requests: requests, artifacts: A, items: ITEMS, owner: OWNER, parties: P };
  }

  root.LabDesignData = { build: build };
})(typeof window !== 'undefined' ? window : globalThis);
