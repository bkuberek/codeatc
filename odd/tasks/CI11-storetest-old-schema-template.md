# CI11: a shared template for store tests that start before a migration

Branch `ci/ci11-storetest-template`. Specs: data-model.md ("Tests", "Test database setup").

## Scope

X79 left `TestUsageSlotBackfillMatchesOriginalDailyRollup` as the second-slowest unit test: about 14 seconds on SQLite in CI, and about 54 seconds a run under the stress gate's load. Most of that time went to its fixture. Each of its seven subtests opened an empty database and replayed every migration up to 0042 (`beforeUsageSlots`), and the rest of the test then migrated the database the rest of the way. `before0041`, the `migrate_00NN_test.go` files, and the 0039 and 0041 tests in `launch_lineage_test.go` and `checkouts_test.go` built their partial schemas the same way. Ordinary fixtures already copy a migrated template (`storetest.New`).

This task adds `storetest.OpenAt(t, version, opts...)` and moves those fixtures onto it. Each test keeps its assertions, so coverage stays the same. The task changes no product behaviour.

## Decisions

- `OpenAt` returns a fresh store that holds the backend's embedded migrations before `version` and none from it on. It copies a template the same way `New` does: SQLite copies a checkpointed file, and Postgres runs `CREATE DATABASE ... TEMPLATE` from a database that refuses connections. Each version and backend gets its own template, built on first use. `storetest.Run` drops every template. Without `Run`, Postgres migrates a fresh database instead, as `New` already does. Template names keep the `lab_test_template_` prefix, and partial templates add `v00NN_`.
- `storetest` cannot call the store's test-only `MigrateWith`, which `export_test.go` compiles into the store package's own tests. So the store gains one exported method, `(*Store).MigrateBefore(ctx, version)`. It applies the embedded migrations before `version` and fails if `version` is not one of them. Its comment says it is for tests only. No product code calls it: `rg MigrateBefore` outside `_test.go` finds only its definition and `storetest/template.go`. The coordinator approved the method in place of the brief's "no product code changes".
- `OpenUnmigrated` and `DatabaseURL` still create empty databases. The migration-path tests in `migrate_test.go` (fresh, idempotent, checksum, rollback, newer schema, concurrent starts) keep using them.
- The 0024 and 0030 tests applied "every migration but the newest", and they still do: `OpenAt(t, newestMigration(t))`. The Postgres-only 0011 to 0020 tests keep the name checks that guard their versions (`openMigratedTo`). Steps after the first still use `migrateTo`.
- `MigrateBefore` takes a version, not a slice. The notification-channels test found its migration by name suffix, and now names 0032 directly.

## Tests

The measurements used one console machine with `-race`, `-count=1`, the store package alone, and Postgres 16 in tmpfs with `fsync=off`.

| | before | after |
|---|---|---|
| `TestUsageSlotBackfillMatchesOriginalDailyRollup` alone, SQLite | 32.7 s | 6.5 s |
| the same, Postgres | 3.8 s | 1.2 s |
| `go test -race ./internal/store/`, SQLite | 240.8 s | 89.9 s |
| the same, Postgres | 79.9 s | 82.6 s |
| the moved tests and their neighbours, summed, SQLite | 84.4 s | 29.8 s |

- On Postgres, a full migration costs about as much as building a template, so the package time does not change beyond noise. On SQLite, a partial template still costs one migration the first time each version is used. A test that is the only user of its version, such as 0029 or 0040, stays at about 1.3 seconds. The time saved comes from the versions used more than once: 0043 has seven backfill subtests and five more tests, and 0041 has three tests.
- On both backends, the same tests pass (432 on SQLite, 447 on Postgres) and the same tests skip (19 and 4) before and after.
- `storetest` tests, on both backends: `TestOpenAtHoldsTheMigrationsBeforeItsVersion` checks two versions (0041 and 0043). Each copy holds the migrations from the backend's first one through `version-1` and none after, and still migrates to the embedded version. A second copy taken after the first one migrated is still at its version. `TestOpenAtCopiesAreIndependent` runs four parallel copies, and each sees only its own write. `TestOpenAtCopyKeepsTheFixtureClock` checks that migration timestamps come from the fixture's clock. `TestPostgresTemplateIsDroppedAfterRun` now also checks that the partial template is dropped. `TestFixtureWorksWithoutPackageRun` now also checks `OpenAt` without `Run`.
- `go test -race ./internal/store/...` passes on SQLite and on Postgres. `golangci-lint run ./internal/store/...` reports 0 issues.
- The stress gate (`scripts/stress.sh`: 20 runs, `-race`, two loaded CPUs) selected 37 tests. On SQLite, the store tests passed 460 runs in 767 seconds and `storetest` passed 100 runs in 51 seconds. On Postgres, they passed 620 runs in 173 seconds and 120 runs in 62 seconds. The Postgres-only tests skip on SQLite. `TestFixtureWorksWithoutPackageRun` and `TestPostgresTemplateIsDroppedAfterRun` start a child test process, and the selection reached them only through their helpers, so they also ran 20 times each by name. Both passed on Postgres. On SQLite the first passed and the second skips. No `lab_test_%` database remained on the server afterwards.

## Not done

- Tests that are the only user of their version still pay for one migration on SQLite. Building each partial template from the nearest smaller one would remove most of that cost, but the brief did not ask for it.
