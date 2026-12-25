# X10 Store test setup speed

Branch `test/store-speed`. Spec: data-model.md (Tests).

## Scope

Avoid replaying the complete migration history for every ordinary store fixture. Keep real databases, independent fixture data, the production durability settings, and every existing contract and migration assertion.

## Profile

The old helper migrated every database created by `New` and `NewSQLite`. SQLite applies 11 files and PostgreSQL applies 30. The contract tests are serial. In the SQLite baseline CPU profile, `applyMigration` accounts for 51.3% of sampled CPU time. A fresh migrated fixture takes far longer than an empty database or an idempotent migration check.

The same three-iteration migrated-fixture benchmark invocation produces 80 fsync calls before and 40 after. A wall-clock syscall trace totals 623.0 ms before and 274.4 ms after, including the benchmark warm-up. Template reuse reduces both migration CPU work and durable commits; FULL sync stays enabled.

## Decisions

SQLite builds one migrated database, closes its pool to checkpoint the WAL, reads its immutable bytes, and removes the source directory. Each fixture copies those bytes to its own temporary file and opens a fresh store with its own options and caches. No live WAL, lock file, or test data is shared.

PostgreSQL creates one migrated template per configured server during `storetest.Run`, closes its pool, and disables connections to the template. Each fixture gets its own database cloned from it. Run drops the template before stopping any disposable cluster and fails if template cleanup fails. Calls without Run retain the original fresh-database migration path on PostgreSQL.

Each copy records migration timestamps using its fixture clock. `OpenUnmigrated` and `DatabaseURL` still create empty databases. Upgrade, checksum, rollback, schema-equivalence and migration-idempotence tests therefore retain their original migration coverage. SQLite retains WAL, FULL synchronous writes, foreign keys, file locking, on-disk persistence and reopening.

Do not add blanket `t.Parallel` to the contract suite: remove the measured setup bottleneck without changing its scheduling or increasing its connection footprint. Four parallel-copy regressions exercise cache initialization and independent fixture data without parallelizing timing-sensitive query-plan comparisons.

## Measurements

Linux amd64, Go 1.26.12, race-enabled test binaries, `GOMAXPROCS=2`, uncached runs, and CPU profiling enabled on both package runs. Background CPU load continued during measurements. PostgreSQL 16 used Docker tmpfs storage. Elapsed times include the test runner; these are measurements of this environment, not performance guarantees.

| Backend | Package before | Package after | Speedup | Median passing top-level test before → after |
|---|---:|---:|---:|---:|
| SQLite | 387.924 s | 140.194 s | 2.77× | 1.61 s → 0.37 s |
| PostgreSQL | 183.677 s | 113.236 s | 1.62× | 0.47 s → 0.12 s |

Setup benchmarks use three timed iterations, with migrated fixtures warmed before timing:

| Setup | SQLite before → after | PostgreSQL before → after |
|---|---:|---:|
| Empty database | 67.9 ms → 45.3 ms | 65.9 ms → 42.4 ms |
| Migrated fixture | 1,759.9 ms → 114.7 ms | 475.5 ms → 72.3 ms |
| Apply migrations to an empty database | 1,363.9 ms → 1,236.7 ms | 527.4 ms → 410.0 ms |
| Check already-applied migrations | 1.86 ms → 2.44 ms | 9.94 ms → 3.23 ms |

The ordinary migrated fixture is 15.35× faster on SQLite and 6.58× on PostgreSQL. The explicit migration benchmark still applies the actual migrations. The control timings also show the variation expected under background load.

## Tests

- Before/after package runs pass on both backends with identical original test outcomes: SQLite has 290 passes and 17 PostgreSQL-only skips; PostgreSQL has 307 passes and no skips. No original test or assertion was removed or edited.
- New helper regressions pass with race detection on SQLite and PostgreSQL: first-fixture cleanup, independent parallel copies, clean event sequences, per-fixture clocks/ID generators/query hooks, genuinely empty raw fixtures, SQLite durability/locking/reopen behaviour, template removal after Run, and operation without a package Run.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: zero issues.
- All 286 Node tests pass.
- Required-Chromium terminal-page browser regression passes under a disposable HOME.
- Full `go test -race -count=1 -p 4 ./...` passes with a disposable HOME and Go’s default timeout on both backends. SQLite completes in 317.49 s overall (`internal/store`: 114.488 s); PostgreSQL completes in 240.41 s overall (`internal/store`: 91.132 s). PostgreSQL storage is in tmpfs.
- Post-commit `make hygiene` is required before pushing.

## Not done

No production store, migrations, synchronization pragmas, in-memory database substitution, query datasets, or test assertions are changed. No blanket parallelization of the contract suite.
