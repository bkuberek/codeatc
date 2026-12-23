# Proposal 0005: stats per machine and per project

- **Status:** proposed
- **Date:** 2026-12-22
- **Release:** A4, after A3 (schedules) and before A5 (proposal 0003's Work view)
- **Builds on:** releases A1 to A3: the in-memory heartbeat with its 5-minute checkpoint (v0.2.26), `usage_minute` and the nightly rollup into `usage_daily`, `session_generations_started` (migration 0014), `owner_requests` (0015) and `schedules` (0016)
- **Affects:** [metrics.md](../specs/metrics.md#stats-panels), [data-model.md](../specs/data-model.md#usage-snapshots), [console-api.md](../specs/console-api.md#stats)

The owner asked for a stats panel on each machine page and each project page:

- **Machine:** live and recent sessions, workers against the machine's cap, tokens and estimated cost by day, launches and launch failures, reachability and uptime, memory and load.
- **Project:** sessions, workers, tokens and estimated cost by day and by machine, launches and failures, approvals and owner requests, and schedules' runs.

The specs hold the normative text: every number's source and filter, the queries and their indexes, the refresh rules ([metrics.md](../specs/metrics.md#stats-panels)), the routes and their answers, the layout on a desk and a phone ([console-api.md](../specs/console-api.md#stats)), and the new table ([data-model.md](../specs/data-model.md#usage-snapshots)). This proposal records the design and why.

## What the owner gets

A **Stats** panel below the live sessions of each machine page and each project page, with a range of 24 hours, 7 days (the default) or 30 days:

| Panel | Tiles | Charts | Tables |
|---|---|---|---|
| Machine | Live sessions, workers of the cap, load, memory available, tokens, the estimate, launches, reachable share | Tokens and the estimate by provider; load, memory available and sessions running over the last 24 hours | Launch failures by code, ended sessions by reason, the latest 20 ended sessions, unreachable spans |
| Project | Live sessions, workers of `max_workers`, worker launches in the last hour of `launches_per_hour`, tokens, the estimate, launches, approvals, owner requests | Tokens by machine; the estimate by provider | Usage by machine and provider, launch failures by code, ended sessions by reason, the latest 20 ended sessions, approvals and requests by state, each schedule with its runs |

## Design

**The panels only read, and read little.** Everything live (sessions, workers, the newest heartbeat report) comes from what the two pages already read, so it costs no query. Everything over a range is one request (`GET /v1/stats/machines/{id}` or `/v1/stats/projects/{project}`) that runs a fixed set of at most 10 queries, each bound by an index or reading a small table, cached by the console for 60 seconds per scope and range, so any number of open tabs costs at most one run a minute. The panel asks only when it scrolls into view, when the range changes, on the few events that change its numbers (throttled to once a minute), and every 5 minutes as a fallback, never while the tab is hidden. A page opened to reach a terminal runs no stats query at all.

**Daily tables past the last rollup, minutes only for the rest.** A 7-day or 30-day answer reads the days the nightly rollup has finished from a daily table and only the time since then (normally under 28 hours) from `usage_minute`. The store knows how far the rollup has gone from the `updated_at` it stamps on its rows, held in memory, so the split costs no read per request.

**One new daily table, `usage_daily_project`.** `usage_daily` has no project, and the owner asked for project usage by day and by machine. Reading 30 days of minute rows per project page would cost up to 30 times what the machine panel reads. The nightly rollup already scans the minute rows; one more `INSERT ... SELECT` in the same transaction writes a row per project label, machine, provider and day. It never touches a hot path: no write per minute, per heartbeat or per request. It is about 2,400 rows rewritten a night and a few MB a year with its one index, the primary key. Its first night fills the last 30 days from the minute rows still held, so no backfill exists. Migration `0017_usage_daily_project.sql`.

**No new index elsewhere.** Every other query uses an index that exists (`sessions_ended`, `session_generations_started`, `events_type`, `events_subject`, `usage_minute_machine`, `usage_minute_project`, the primary key of `usage_daily`), except three small tables read by sequential scan: `approvals`, `owner_requests` (each 180 days of rows, a few thousand at most) and `schedules` (tens of rows). An index on them would cost a write on every insert for a scan that takes well under a millisecond.

**Load and memory: a ring in memory, no history in the database.** Since v0.2.26 the console holds only the newest heartbeat report per machine and checkpoints it every 5 minutes, so the database has one report per machine and no history. A4 adds a ring in console memory: one sample per minute per machine for 24 hours (the minute's last load and memory, its highest load, its lowest free memory, its worst pressure, its most sessions), fed by the heartbeats already received. That is about 150 KB per machine, no read and no write. It answers "what was this machine doing when the worker stalled". It starts empty when the console restarts, and the chart says since when. Longer history would need writes on the heartbeat path, which A1 removed on purpose.

**Charts reuse the usage page's parts.** `LabCharts.line`, `LabUsageData` (alignment and formatting, with a new `bytes` unit), and the `.stats` tiles and `.chart` styles of `usage.css`. `LabUsage.mount` itself is the Usage page's tabs and filters, so it does not fit a panel. Each panel links to the Usage page with its machine or project filter set (`#/usage?machine=` or `?project=`). The panels live in a new `web/app/stats.js`.

## Decisions

These are the owner's to make; the recommendation is what the specs assume.

| # | Question | Recommendation | Alternative |
|---|---|---|---|
| S1 | "Uptime" on the machine panel: the console's view, or the host's boot time too? | The console's view only in A4: the share of the range the machine was reachable, the unreachable spans, and "connected since" (`labd`'s current session). It needs no change to `labd` or the protocol | `labd` reports an optional `booted_at` in the heartbeat's `machine` section (`/proc/uptime` on Linux, `kern.boottime` on macOS), and the panel shows the host's uptime beside reachability: a `labd` release and a protocol field more |

## Build

One release, one pull request (`single-pr`), in this order:

1. **Store:** migration `0017`, the second rollup statement and `RolledThrough`; the resource ring beside the heartbeat memory; the stats queries.
2. **Console:** the three routes in `internal/console/metrics`, with the 60-second cache.
3. **UI:** `web/app/stats.js`, the panels on the machine and project pages, `LabUsageData`'s `bytes` unit, and the Usage page's hash filter.
4. **Specs:** this proposal's spec changes, already written; the code follows them.

**Done when:** on this console, a worker machine's page shows its tokens by day for 30 days, with the days before the last rollup read from `usage_daily` and today from `usage_minute`, its load and memory since the console started, and its launches and failures; a project's page shows its usage by machine, its approvals, requests and schedule runs; with every page closed the database sees no stats query; and with three tabs of one project open for ten minutes it sees at most one stats run a minute.
