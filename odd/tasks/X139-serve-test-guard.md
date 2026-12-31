# X139 Serve test guard

Branch `fix/x139-serve-test-guard`. No spec changes: the console's behavior is unchanged, only a test waited wrongly.

## Scope

`TestServeRunsAndStopsCleanly` (and `TestDBCopyToSQLiteStartsAConsole`, which shares `runAndStop`) raced a fixed 10 s guard against the console's start. Nearly all of the start is applying the migrations: about 1.5 s under `-race` on one CPU on Linux, and 8 s or more on a loaded macOS machine, so the test sat close to its guard and failed once in a full parallel run.

`runAndStop` now waits on conditions only. A new helper, `awaitServing`, polls `/healthz` until it answers 200 and ends the wait with an error as soon as the run exits first or the test's context ends. The stop is awaited on the run's exit alone; a hang is the test binary's own timeout, not a guess at how long a start or a stop takes.

## Tests

- To check the cause, the old helper with its guard cut to 1 s fails on one CPU under `-race` (the migrations take 1.5 s): `the console never answered`.
- `TestAwaitServingWaitsForASlowStart` (50 refused polls, then 200), `TestAwaitServingFailsWhenTheRunEnds` and `TestAwaitServingStopsWithItsContext` cover the helper.
- `go test -race ./cmd/atc-tower/` passes; `make stress` for the changed tests, 20 runs under load, passes.

## Not done

The second step of the task, the `Timing.Now` comment in the work module test and the logins stale-machine test's dependence on beat order, concerns code that only exists on the open CI12 change (`ci/ci12-console-test-sleeps`). It is left for a follow-up once that change merges.
