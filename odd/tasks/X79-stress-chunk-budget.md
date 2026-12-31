# X79: long Go tests plan for their loaded duration

Branch `ci/x79-stress-budget`. Specs: deployment.md ("Pull-request stress gate").

## Scope

A pull request's stress chunk on SQLite ran past its 1,320-second execution budget with no failed test (CI run 52874094316). The planner had estimated that chunk at 1,090 seconds. One chunk held 14 runs of `TestUsageSlotBackfillMatchesOriginalDailyRollup` in `internal/store`, planned at 15 seconds a run. They took 752 seconds, about 54 seconds a run, and the store tests after them never finished, so verification reported "missing or incomplete backend results" for 17 tests.

This task changes how the planner turns a Go test's measured duration into its estimate. It does not change the test.

## Cause

The planner had a measurement. It did not fall back to the 10-second default. The unit job on main and on the pull request both measured the test at 14.21 seconds on SQLite (4.6 to 5.4 on Postgres). The planner takes the larger backend duration and multiplies it by the Go load factor, 1.0 since X54, which gave 15 seconds. Replaying the planner on those reports gives the same three chunks and the same 1,090-second estimate the CI run printed.

The factor was wrong for this test. On SQLite under the stress gate's load, it ran 1.7 times its unit time on one runner (6 runs in 142 seconds) and 3.8 times on the other (14 runs in 752 seconds). On Postgres it took 0.6 times. A CPU profile shows the test spends about three quarters of its time in SQLite migrations, which run twice in each of its seven subtests. That is CPU-bound pure-Go SQLite under the race detector, so its speed follows its share of the two loaded CPUs. Short Go tests in the same run finished near or under their estimates. `TestBroadcastRowsAreHeldByTheProjectLimit` measured 8.8 seconds, and its group of three tests finished in 250 seconds against 320 estimated. Locally, under the same load, runs took 12 to 26 seconds with no growth across `-count`, so the slowdown comes from the runner's CPU, not from repetition.

## Decisions

- Go tests plan their first two seconds at 1.0 and the rest at 3.0: a 14.21-second test now plans at 39 seconds. Short tests keep X54's factor, so large selections of short tests still fit in eight chunks. A long Go test is usually CPU-bound, and these are the tests whose underestimates are large enough to overrun a chunk. 3.0 covers the faster runner with room to spare. On the slow runner's 54 seconds a run, a chunk of 20 runs (900 estimated seconds with its build) still finishes within the 1,320-second budget. Wait-bound long tests are overestimated, which costs at most another runner. Replaying the failed run's selection gives four chunks of 540 to 1,071 estimated seconds instead of three.
- No cap on a test's repetitions, and no forced split of its runs across chunks: the gate still requires all 20, and once the estimate is right, the planner already spreads runs that do not fit.
- `TestUsageSlotBackfillMatchesOriginalDailyRollup` stays a unit test. It is the second-slowest unit test (14 seconds in CI, 12 to 17 seconds locally with `-race`), but it is deterministic, single-goroutine and checks migration correctness across seven time-zone edge cases, so dropping cases would lose coverage. The store package runs no test in parallel, and this task does not start that. It entered the stress selection only because X38 changed its lines.

## Tests

- `go test -race ./scripts/stresscheck/`: passes. `TestLoadFactorsByKind` covers the 2.5 browser factor and both parts of the Go estimate. `TestLongGoTestPlansForItsLoadedDuration` covers the X79 case, a 14.21-second test planned at 39 seconds that fits 20 runs in one chunk.
- Replaying the planner on the failed run's plan and its own and main's unit, system and browser reports reproduced the original 1,090-second chunk before the change and gave four chunks within the target after it.
- `TestUsageSlotBackfillMatchesOriginalDailyRollup`, 8 runs with `-race` on two CPUs beside two busy loops: 12 to 26 seconds a run, with no trend across runs.

## Not done

- A faster backfill test: about half of its time goes to building a database before migration 0043, once per subtest. A shared pre-0043 template in `storetest`, copied per subtest the way `New` copies the migrated one, would cut most of that. That is a test-infrastructure change for its own task.
