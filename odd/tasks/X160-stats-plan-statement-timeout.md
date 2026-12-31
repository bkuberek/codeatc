# X160 The stats plan fixtures seed without the statement timeout

Branch `fix/x160-stats-plan-statement-timeout`. Ledger issue #218. Specs: none change (test-only).

## Scope

`TestStatsQueriesUseTheirIndexes` failed once in CI on Postgres with `ERROR: canceling statement due to statement timeout (SQLSTATE 57014)` after 29.9 s, inside `seedFleet`. The store sets `StatementTimeout` (15 s) on every pooled connection so that a stalled disk fails a query instead of holding its connection. `seedFleet` ran its bulk statements (inserts of up to 129,600 rows, a rollup, and `ANALYZE` at a statistics target of 10,000) through stores with that limit, so on a loaded runner any one of them could pass 15 s. The plan checks themselves (`EXPLAIN` only) were not at fault, and the data size and the `ANALYZE` were already deterministic.

- `seedStore` opens a one-connection store with `statement_timeout = 0`; `seedExec` runs one seed statement through it. `seedFleet` and the `session_usage` seed of `TestThePortableQueriesCostWhatTheOldOnesDid` use them, as does the `RollupUsageDaily` call of the seed.
- The limit stays on every connection the queries under test use.

## Decisions

- Not a longer timeout: the seed has no latency contract, so it has no limit.
- The slow statement could not be reproduced locally (9 s under four CPU loaders on one pinned CPU, 7 s idle), so the cause is the limit applying to bulk seeding rather than a slow plan.

## Tests

- `TestThePlanFixturesSeedWithoutAStatementTimeout` checks the seed store reports `statement_timeout` 0 and the fixture's store keeps its own limit. On the base the helper does not exist, so the test does not compile there.
