# X79: long Go tests plan for their loaded duration

Branch `ci/x79-stress-budget`. Specs: deployment.md ("Pull-request stress gate").

## Scope

A pull request's stress chunk on SQLite ran past its 1,320-second execution budget with no failed test (CI run 52874094316). The planner had estimated that chunk at 1,090 seconds. One chunk held 14 runs of `TestUsageSlotBackfillMatchesOriginalDailyRollup` in `internal/store`, planned at 15 seconds a run. They took 752 seconds, about 54 seconds a run, and the store tests after them never finished, so verification reported "missing or incomplete backend results" for 17 tests.

This task changes how the planner turns a Go test's measured duration into its estimate. It does not change the test.

## Cause

The planner had a measurement. It did not fall back to the 10-second default. The unit job on main and on the pull request both measured the test at 14.21 seconds on SQLite (4.6 to 5.4 on Postgres). The planner takes the larger backend duration and multiplies it by the Go load factor, 1.0 since X54, which gave 15 seconds. Replaying the planner on those reports gives the same three chunks and the same 1,090-second estimate the CI run printed.

The factor was wrong for this test. On SQLite under the stress gate's load, it ran 1.7 times its unit time on one runner (6 runs in 142 seconds) and 3.8 times on the other (14 runs in 752 seconds). On Postgres it took 0.6 times. A CPU profile shows the test spends about three quarters of its time in SQLite migrations, which run twice in each of its seven subtests. That is CPU-bound pure-Go SQLite under the race detector, so its speed follows its share of the two loaded CPUs. Short Go tests in the same run finished near or under their estimates. `TestBroadcastRowsAreHeldByTheProjectLimit` measured 8.8 seconds, and its group of three tests finished in 250 seconds against 320 estimated. Locally, under the same load, runs took 12 to 26 seconds with no growth across `-count`, so the slowdown comes from the runner's CPU, not from repetition.

## Decisions

- (Replaced in the review fixes below.) Go tests plan their first two seconds at 1.0 and the rest at 3.0: a 14.21-second test now plans at 39 seconds. Short tests keep X54's factor, so large selections of short tests still fit in eight chunks. A long Go test is usually CPU-bound, and these are the tests whose underestimates are large enough to overrun a chunk. 3.0 covers the faster runner with room to spare. On the slow runner's 54 seconds a run, a chunk of 20 runs (900 estimated seconds with its build) still finishes within the 1,320-second budget. Replaying the failed run's selection gives four chunks of 540 to 1,071 estimated seconds instead of three.
- No cap on a test's repetitions, and no forced split of its runs across chunks: the gate still requires all 20, and once the estimate is right, the planner already spreads runs that do not fit.
- `TestUsageSlotBackfillMatchesOriginalDailyRollup` stays a unit test. It is the second-slowest unit test (14 seconds in CI, 12 to 17 seconds locally with `-race`), but it is deterministic, single-goroutine and checks migration correctness across seven time-zone edge cases, so dropping cases would lose coverage. The store package runs no test in parallel, and this task does not start that. It entered the stress selection only because X38 changed its lines.

## Tests

- `go test -race ./scripts/stresscheck/`: passes. `TestLoadFactorsByKind` covers the 2.5 browser factor and both parts of the Go estimate. `TestLongGoTestPlansForItsLoadedDuration` covers the X79 case, a 14.21-second test planned at 39 seconds that fits 20 runs in one chunk.
- Replaying the planner on the failed run's plan and its own and main's unit, system and browser reports reproduced the original 1,090-second chunk before the change and gave four chunks within the target after it.
- `TestUsageSlotBackfillMatchesOriginalDailyRollup`, 8 runs with `-race` on two CPUs beside two busy loops: 12 to 26 seconds a run, with no trend across runs.

## Review fixes

A review found three problems with the rule above.

- The first version claimed that overestimating wait-bound long tests "costs at most another runner". That was wrong. It tripled every Go test's time past two seconds, including the integration tests, which spend their 14 to 21 seconds waiting on tmux, processes and sockets. Priced on main's latest unit and system reports (run 52882933911), the 24 `internal/integration` tests at 20 runs went from 5,140 to 13,020 seconds. Eight chunks hold about 7,840 seconds after builds, so a pull request that touched about nine of them failed "exceeds eight chunks", and the only remedy was to split the pull request.
- Only CPU-bound time now plans at 3.0, and the reports measure it. Each test runs on both databases, so the reports carry its SQLite and Postgres durations. Its SQLite excess is the time its SQLite run took beyond its Postgres run and beyond two seconds. That is in-process work of the pure-Go SQLite engine under the race detector, the time that load slowed. A Go test plans at its longest duration plus twice its SQLite excess, so the excess plans at 3.0 and the rest at 1.0. On main's reports, the backfill test has 11.6 seconds of SQLite excess (15.30 against 3.71), and the integration tests have at most 1.5. A test with no Postgres duration counts all its time past two seconds as excess, as the first version did, and a test measured only without a database or only on Postgres has none. The reports carry no CPU time, and the stress results record only pass, skip and fail counts, so the backend gap is the signal available. It also overprices some tests that hold SQLite locks rather than CPU: `TestBroadcastRowsAreHeldByTheProjectLimit` (10.03 seconds on SQLite, 2.16 on Postgres) plans at 21 seconds a run, and its group of three finished in 250 seconds against 320 estimated at 1.0. That only costs capacity.
- The residual overrun: at 3.0, 20 runs of the store test (39 seconds each, 780 seconds) plus a 120-second build and 200 seconds of other tests is 1,100 estimated seconds, but 1,400 on the slower runner at 54 seconds a run, over the 1,320-second budget. 54 seconds a run fit only when the test had the chunk nearly to itself. The planner now lowers the target of a chunk that holds such runs. Each Go run carries a reserve of 2.2 times its SQLite excess, the gap between 3.0 and the 5.2 that covers 54 seconds a run (14.21 + 4.2 × 9.63 = 54.7). A chunk takes a run only while its estimate stays within 1,100 seconds and its estimate plus its runs' reserves stays within 1,320. The planner logs both numbers for each chunk.

Replays, with the planner fed the same reports CI would read (artifacts/X79/replay.txt in the workspace repository):

- X38's selection (main run 52873685907 and pull-request run 52874094316): four chunks of 540, 754, 840 and 1,026 estimated seconds, 540 to 1,284 with reserves. The store test plans at 34 seconds a run with a 22-second reserve, split 11 and 9 across two chunks. At 54 seconds a run those chunks take 974 and 1,206 seconds, within the budget.
- All 24 `internal/integration` tests on main's run 52882933911: 5,760 planned seconds of runs in six chunks of 991 to 1,100 estimated seconds, 1,150 to 1,300 with reserves. X54's factor gave 5,140 seconds and the first version of this task 13,020, which failed.

Tests: `TestReportBackend` reads the database from the artifact name; `TestOnlySQLiteExcessPlansAtThreeTimes` loads unit reports of both databases and checks the store test (34, reserve 22), an integration-like test (23, reserve 2) and tests measured only without a database or only on Postgres (1.0, no reserve); `TestReservesLowerTheTargetOfASQLiteHeavyChunk` shows 20 runs of the store test and 20 short runs of another package sharing a chunk without reserves and splitting with them; `TestLongGoTestPlansForItsLoadedDuration` fits the store test's 20 runs in one chunk at 1,240 seconds with reserves.

## Not done

- A faster backfill test: about half of its time goes to building a database before migration 0043, once per subtest. A shared pre-0043 template in `storetest`, copied per subtest the way `New` copies the migrated one, would cut most of that. That is a test-infrastructure change for its own task.
