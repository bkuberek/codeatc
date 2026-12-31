# X76 Current windows without ranking the window history

Branch `fix/x76-windows-index`, on top of X71. Specs: data-model.md (`provider_windows`, migration 0052), metrics.md ("Subscription detection and assignment").

## Scope

X71 made `CurrentProviderWindows` give each machine the newest reading of its account's windows from any machine. It did that with `row_number()` over the whole `provider_windows` table, partitioned by provider, window, subscription and, for unattributed readings, machine. No index matches that partition and order, and a window function over the table reads every row anyway, so each call ranked the whole history. `atc hosts`, every launch's subscription ceiling and role machine ranking call it, and the table keeps 400 days of readings.

Measured on a test database shaped like a real console's: a live console held about 15,500 readings after three weeks (five machines, four subscriptions, two providers, 43% unattributed), so 280,000 rows stands for a full 400 days. The same data on both backends, five machines, two windows per provider:

| Rows | Backend | Before | After |
| --- | --- | --- | --- |
| 280,000 | SQLite | 720 ms a call (`SCAN pw USING INDEX provider_windows_latest`, then a temporary B-tree sort) | under 1 ms a statement, about 10 ms in all under heavy machine load |
| 280,000 | Postgres 16 | 658 to 727 ms (`WindowAgg` over a sort of all rows, spilling to disk) | about 7 ms in all; each statement under 1.5 ms, no sequential scan, no JIT |
| 15,500 | Postgres 16 | 33 to 68 ms | about 7 ms in all |

The change:

- `CurrentProviderWindows` first lists the groups of readings that apply: each account a machine is on (from `machine_subscriptions`) and each machine on no account of a provider (from `machines`). Then, per group, one statement walks the group's window names one index seek at a time (a recursive query, each step "the next name after this one") and reads each window's newest reading by index and primary key. An account's readings are read once and given to every machine on it.
- Migration 0052 adds the partial index `provider_windows_unattributed (machine_id, provider, window_name, observed_at) WHERE subscription_id IS NULL` on both backends. An account's readings use the existing `provider_windows_subscription`.
- Same results as before, including the tie at one instant: of readings of a group observed at the same instant, the one of the lowest machine ID counts. The specs now say so.

## Decisions

- Seek rather than bound to recent rows: a reading stays current until a newer one arrives, however old (it shows as aged or expired), so a time bound would drop a quiet machine's windows.
- One statement per group rather than one statement for everything. A single statement was tried first: on SQLite it took 0.4 ms. On Postgres, the planner cannot estimate a recursive walk anchored on `machine_subscriptions` and `machines`, which are too small for autovacuum ever to analyze. It guessed 27,000 rows where there were 10, and either hash-joined a sequential scan of every reading or, with the row fetch moved into subqueries, priced the plan at 1.4 million and spent over a second compiling it with JIT. A per-group statement's walk starts from one constant row, so its estimate stays near 10 rows on any data. The cost is one round trip per group: an account in use, or a machine on no account, per provider.
- Unattributed groups come from `machines`, not from the readings. Machines are revoked, never deleted, so this lists the same machines.
- The columns of each newest reading are read by primary key in correlated subqueries, not by a join, so neither planner can turn the fetch into a scan.

## Tests

- `go test -race ./internal/store/` on SQLite and on Postgres 16, with the migration numbered 0051 locally because main ends at 0050; it is committed as 0052, the number this task was given.
  - `TestCurrentProviderWindowsAtTheSameInstant`: two machines on one account report a window at the same instant with different use and resets. Both get the reading of the lowest machine ID, whole (use, reset and subscription of one reading), on every call. An unattributed reading at that instant stays its reporter's.
  - `TestCurrentProviderWindowsKeepProvidersAndAccountsApart`: interleaved readings of two Claude accounts, a Codex account, and unattributed readings of both providers, the newest of them unattributed. Each machine gets its own account's newest reading per provider and window, never a newer one of another account, provider or machine. A machine on a Codex account does not get its own unattributed Codex readings.
  - `TestCurrentProviderWindowsSeekRatherThanScan` (SQLite, whose plan does not depend on statistics): every step of every statement that reads `provider_windows` must seek one group, through the account's index, the machine's partial index, or the primary key down to the instant. It fails against the old query, and fails if the partial index is missing (SQLite then searches `provider_windows_subscription` by provider alone, which walks every unattributed reading).
  - X71's two tests of `CurrentProviderWindows` pass unchanged.
- `go test -race ./internal/console/coordinators/` (`atc hosts`, launch limits, role machine choice) on SQLite and Postgres.
- The measurements above came from a temporary test, not committed: it filled the table with `WITH RECURSIVE`, ran `ANALYZE`, compared old and new results row for row (identical), timed 20 calls of each, and printed `EXPLAIN QUERY PLAN` or `EXPLAIN (ANALYZE, BUFFERS)`.
- `golangci-lint run`, `make hygiene`.

## Not done

- A Postgres plan check in the test suite: Postgres prefers a sequential scan of a small test table whatever the indexes, so such a check would say nothing. The per-group statements' plans were checked at 15,500 and 280,000 rows instead.

## Review fix

The SQLite plan guard now requires that some plan step seeks by the account index and some by the machine index, so a change in SQLite's plan wording fails the test instead of matching nothing and passing. Left for later: a revoked machine still costs two statements per call; every caller uses only live machines, so they could be filtered out.
