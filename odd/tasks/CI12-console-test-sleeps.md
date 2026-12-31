# CI12 Console tests wait on conditions, not sleeps

Branch `ci/ci12-console-test-sleeps`. Follows [CI7](CI7-nosleeps.md) ("Not done"). Specs: none changed; no product behaviour changes. CONTRIBUTING.md ("Stress gate").

## Scope

The console's share of the files CI7 left in the `forbidigo` allowlist: `cmd/atc-tower/main_test.go` and 19 files under `internal/console/`. Before: 37 `time.Sleep` calls in 21 test files (34 in the 20 files below, plus 3 in the `synctest` file). After: 3, in `internal/console/terminal/terminals_expiry_test.go`, which runs in a `testing/synctest` bubble where a sleep advances the fake clock and stays excepted. The 20 allowlist lines are gone from `.golangci.yml`; a probe test that sleeps in one of those packages is refused by the rule.

- **Poll loops** (14 calls) became `testwait.Until`: the `eventually` and `waitFor` helpers of the coordinators, schedules, work and terminal packages, the clone, login-state, relay-count and healthz waits, the log-line waits, and the retention and expiry sweep waits. No guard was raised.
- **"Sleep, then assert nothing happened"** (13 calls in `coordinators`, 1 in `work`) now waits for the loop under test to go round a counted number of times, as the delivery tests do:
  - The coordinators module counts its finished supervisor passes (`Module.sweeps`, read by `coordinators.Sweeps` in `export_test.go`), and `rig.sweeps(n)` waits for `n` more. It replaces twelve sleeps: the settings saves that start nothing, a role or coordinator that is not restarted, a command that is not typed during a turn, a dropped command that is not typed, and the periodic idle-worker tick.
  - The early timer of a pending command counts its handled firings (`Module.commandFires`); the test fires the timer and waits for the loop to handle it before it asserts that nothing was read.
  - The work test, for "an unchanged tracker writes no summary", counts the clock reads of atcd's relay loop (`Timing.Now` is called at the start of each read) and waits for four more. The console records only what atcd sends, and atcd sends only a changed snapshot, so there is nothing on the console side to count.
- **Waits on a state the sleep stood for:** the pane relay that closes idle (`terminal.OpenPanes`, a test export) replaces a 900 ms guess of "the idle close, twice"; four "make the machine stale" sleeps of 5 to 10 ms became `markUnreachable`, which calls `MarkUnreachable(1ms)` until it reports a machine; the files test's fake atcd waits between its desired-state polls with a context-aware timer, not a sleep.

## Decisions

- **Two counters in product code**, both atomic and only read by tests: `sweeps` (one add per supervisor pass) and `commandFires` (one add per handled timer firing). CI7's delivery tests counted in the test source; here the coordinators loop has no seam a test can wrap, and a counter costs one atomic add per tick.
- **Absence is shown by passes, not time** (CONTRIBUTING.md). The idle-worker tick test used a 250 ms sleep so that the debounced hub wake would have run before the clock moved; it now waits for five supervisor passes. The debounce timer is not a pass, so a wake that is still pending after five passes could make the warning come from it rather than from the tick. The test then still passes, but proves less; the 250 ms sleep did not prove it either under load.
- **The sweep count is a lower bound on whole passes.** `sweeps(n)` waits for `n` finished passes after the call, so `n-1` began after the test changed something. It uses `n` of 4 to 6 where the sleeps covered four to six ticks.

## Tests

Under a temporary HOME, Go 1.26.12:

- `go test -race -count=1 ./internal/console/... ./cmd/atc-tower/ ./internal/testwait/` on SQLite and on Postgres 16 (tmpfs, `ATC_TEST_REQUIRE_DATABASE=1`): pass.
- `golangci-lint run` (2.15.0) over `./cmd/... ./internal/console/...`: 0 issues. A probe `_test.go` with a `time.Sleep` in `internal/console/files` is reported by `forbidigo`.
- `scripts/stress.sh` (20 runs of each selected test, `-race`, two CPUs beside busy loops, SQLite): every selected test of `cmd/atc-tower` and the console packages passes, 1,700 runs in all. A first run on two CPUs that other jobs on the machine kept busy failed `TestServeRunsAndStopsCleanly` at its 10 s guard in 13 of 20 runs, with `TestDBCopyToSQLiteStartsAConsole` beside it taking 58 to 79 s instead of 3 s; the unchanged test passes 20 of 20 on `origin/main` and on this branch on quiet CPUs, so the starved CPUs were the cause, not the change. The Postgres runs of the stress gate are left to CI; the plain package tests ran on Postgres above.
- `make hygiene`.

## Not done

The rest of CI7's list: the daemon, discovery, tmux, setup, store, mcpserver, protocol, demo, fakeagent and integration files (about 92 calls in 51 files).
