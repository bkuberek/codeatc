# U2 Usage in UTC slots

Branch `feat/usage-utc-slots`. Specs: data-model.md (Settings, UTC usage slots, Retention, Day math), console-api.md (Settings, Usage), architecture.md (A4), metrics.md, schedules.md, and deployment.md.

## Scope

Store retained usage in UTC 15-minute slots and sum display days at read time. The time zone changes freely after usage is counted. Today, daily history, subscription totals, and machine/project stats use slots; session cumulative counters and raw telemetry detail charts retain their existing purpose. Settings explains the behavior, and history and stats show older legacy days separately.

## Decisions

- Migration 0043 is additive on SQLite and Postgres. Its Go backfill runs inside the schema/version transaction, using Go’s host zone lookup with embedded fallback so both backends agree. The version-specific backfill SQL is frozen independently of runtime projections so later schemas cannot break upgrades through 0043. The migration version makes reruns idempotent, and startup reports the number of retained legacy days.
- `usage_slot` is keyed by machine, provider, provider session, model, immutable subscription bucket, lane, generation, project, and UTC slot start in epoch milliseconds. Attribution survives session deletion. Subscription merges move the attributed ID while preserving bucket provenance.
- The fixed cutover is the later of the original-zone start of the earliest retained minute’s day and the original-zone retention boundary at migration time (30 days plus one millisecond earlier). A stray older minute cannot hide legacy daily history. With no minutes, cutover follows all legacy days and is no earlier than the migration's local day.
- Before cutover, daily history is immutable and labeled with its original zone and exact half-open epoch coverage. In a different display zone a legacy day remains a whole, separately labeled day. Old daily rows at or after cutover remain physically present but never add to slot totals. A partial first slot records its exact coverage.
- Current-zone boundaries that cut a historical slot assign the whole slot to the display day containing its coverage start. No missing minutes or fractional counters are invented. Modern +05:30/+05:45 offsets and the tested daylight-saving boundaries align with slots.
- Bulk demo/fixture ingestion groups its just-inserted stored minute rows into UTC slot keys in batches in the same transaction, preserving backend cost precision rather than summing unrounded client floats. This preserves additive counters, nullable costs, and rollback without one transaction per fixture minute.
- Minute ingestion and slot deltas share the upload transaction and its sequence idempotency. The nightly job repairs only expiring UTC days, one transaction per day under a day-specific lock, before raw deletion. Late usage in expired raw history adds its delta to retained slots; late usage before migration cutover cannot rewrite unrecoverable legacy days.
- Slots stay indefinitely, matching the prior retention of daily history. Only raw minutes expire in whole UTC days after 30 days. Retention still fires at 03:30 local. Active cron schedules recompute their next firing in the settings transaction; once-schedules keep their instant, and paused cron schedules use the current zone when resumed.
- ccusage remains an independent reconciliation source. Daily series prefer slot-derived rollup figures on telemetry days and preserve ccusage-only history from before telemetry.
- First-start defaults retain A3: only legacy daily rollup rows select the pre-settings upgrade zone when no zone is stored. UTC slots alone do not change the machine-zone default, and neither source locks later changes.
- Stats cache keys include the display zone. The compatibility `rolled_through` field identifies the current-zone day start of the newest slot; reads no longer use it to split sources.

## Tests

Validation covers both database backends, schema equivalence, exact migration/backfill and reruns, partial first-slot coverage, spring/fall DST in America/New_York and Europe/Berlin, +05:30/+05:45 display days, zone roundtrips, subscription merges, rollback, whole-UTC-day raw retention, and indefinite slots. Browser coverage saves a new zone after counting usage and checks separately labeled legacy history, alongside the existing stats and subscription tests. The existing stats test waits for completed rendered range responses and an observed live-update marker, replacing fixed sleeps; its month of history uses bulk seeding, dense recent-day points, and representative historical daily totals. Exact time-zone aggregation is covered independently in the store.

The completed package checks use Go 1.26.12, a temporary home, `-race`, and explicit module/build caches. `go test -race -timeout 20m ./internal/store` passes on SQLite and Postgres; the package budget matches CI and does not change any condition wait. Full `internal/console`, `internal/console/metrics`, `internal/console/schedules`, and `internal/protocol` packages pass on both backends. `go test -race ./web/...` passes. `node --test web/app/*.test.js` passes all 387 tests. The existing stats, subscriptions, and new usage-zone browser tests pass with headless Chromium on SQLite and Chrome stable on Postgres. `mise x golangci-lint@2.15.0 -- make lint` reports zero issues. Private-denylist hygiene passes; it is also required after the commit. The full repository suite remains a CI check.

The inherited portable-query performance check now alternates adjacent new/baseline measurements and compares the median of three paired budget ratios. Under sustained load the prior separate measurement batches compared a transiently overloaded unchanged query with a later idle baseline. The performance budget remains twice the baseline plus one millisecond; index assertions remain unchanged.

`make stress` passes 20 consecutive rounds with `-race` beside CPU loaders on both backends, including the changed Chrome stable browser tests, DST/backfill/retention cases, and the final revised performance comparison. The consolidated result verifies all 58 changed test/backend cases plus the supporting SQLite bulk-ingestion concurrency test, for 1,180 successful case-runs. The startup-default correction has its own final 20-round checks on each backend. Private verification artifacts retain earlier interrupted/failed runs alongside the final passes.

## Not done

Deployment is separate from this change. A homelab upgrade requires a backup and the owner's approval because the migration changes stored-data interpretation and backfills retained minutes. The backup remains the rollback path. A review of the migration is required before rollout.

## Review fixes

The review found that a stray old minute could move migration cutover before the retained raw window and hide daily history. The migration now clamps cutover to the original-zone retention boundary. A regression preserves 4,205 tokens with a stray old minute. The backfill comparison runs against the original schema-42 SQL rollup across New York spring/fall, Berlin, Kathmandu, Lord Howe, Chatham, and Beirut, on both backends.

Daily usage and machine/project stats now aggregate slots in SQL using Go-computed epoch day bounds passed as a VALUES CTE. The queries select only their grouped numeric columns and use bounded slot indexes. Subscription reads also bound slot_at. Postgres plan tests require the range indexes, reject sequential slot scans, and compare complete call latency with server work to catch a return to scanning slots in Go. UsageToday has its own plan and latency check again.

Nightly maintenance replaces the full retained-window delete/reinsert with replacement upserts of only expiring UTC days. It never acquires the events lock. Ingestion and repair serialize on a UTC-day advisory lock; a condition-driven concurrency test proves current uploads and owner writes proceed during repair and a same-day delta survives. Already expired days are never reconstructed from incomplete minutes. Migration 0044 adds indexes for minute time-range repair and subscription merges, without changing an existing SQL migration.

Slot labels now follow the stored minute’s first-non-null coalescing rule. Learning a label immediately transfers the minute’s prior counters and removes an empty former key. ccusage-only pre-telemetry history is restored in stats, daily charts, and unattributed subscription totals; the original 999-token stats expectation and a daily-chart assertion cover it.

The inexpensive review notes are addressed: RolledThrough reads indexed slot time, skipped-midnight days start at their first real instant, migration settings/date helpers are frozen, time-zone lookup comments describe host data with embedded fallback, stale comments are corrected, and subscription merges have an index. The specs document late pre-cutover minute differences and the 15-minute resolution of subscription instant ranges. No review finding is intentionally deferred.

The Postgres probe uses the race detector, 32 days of data, and medians of three complete calls. Its fixtures approximate the review’s row counts; host load and session distribution differ. Measurements are milliseconds:

| Query | Review, 165k | Fixed, 165k | Review, about 1M | Fixed, 1M |
|---|---:|---:|---:|---:|
| Daily history, 30 days | 657 | 67 | 2,950 | 167 |
| Daily history, all | 448 | 72 | 3,600 | 170 |
| Machine days | 191 | 27 | 479 | 37 |
| Project days | 88 | 40 | 517 | 79 |
| Nightly slot repair | 2,300–2,800 | 71 | 13,400–14,000 | 958 |

The repaired job touches the expiring day rather than the full retained month. The 1M-row subscription and today calls take 17 ms and 8 ms. The last plan correction replaces an existence probe that could choose a sequential scan with an indexed first-slot lookup; the migration includes its machine/provider/time index.

An upgrade containing only ccusage dates creates no migration cutover. A regression seeds a machine-local date ahead of the console, upgrades from schema 42, and verifies current telemetry remains visible. Only authoritative rollup/project/subscription history defines legacy coverage; ccusage remains an independent date-labeled source.

Final review validation passes the complete `internal/store/...`, `internal/console`, `internal/console/metrics`, and `internal/protocol` packages with the race detector on SQLite and Postgres. The detached local package runs use a 40-minute package cap alongside the load gates. The store correctness, concurrency, and query-plan cases complete 20 repetitions under CPU load; the repository stress verifier confirms per-case counts, with explicit SQLite skips for Postgres-only plan checks. The corrected retention, today, and daily-chart cases also pass 20 rounds on both backends. The final ccusage-only upgrade regression has its own 20-round checks on both engines. Web unit tests pass all 390 cases. The existing stats and usage-zone browser checks pass on both backends. Lint reports zero issues, and private-denylist hygiene passes.
