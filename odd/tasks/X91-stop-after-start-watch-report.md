# X91: a stop after the start watch's dead-pane report writes a second end

Branch `fix/x91-stop-after-start-watch`. Specs: terminal.md ("Launch flow" step 8, "Stop" step 5, "Exit reports").

## Scope

X80 made the start watch yield to a running managed stop under the lane's cleanup lock. It left the other order open: a stop that arrives after the watch has taken the lock and found the launch its to report. The watch journals `session.launch_failed` with `exited_at_start`; the stop then takes the lock, finds the pane dead, and journals `session.stopped` (`exited`) as well. terminal.md ("Exit reports") requires one account of one end. This task closes that order on the daemon side and checks that the console settles such a stop once.

## Cause

`stopManaged` read the pane and reported a dead one as `exited`, whatever had already been reported for the launch. Nothing told it that the watch had journaled the end while it waited for the lock. `TestAStopOfAnAlreadyDeadPaneReportsItAsExited` even asserted the second report: a launch failed at start, then a stop, then `session.stopped`.

`TestAStopAfterTheStartWatchReportedTheCLIDeadWritesNoSecondEnd` holds the watch through a new test hook (`OnWatchReports`), after its checks and before its report, until a stop of the lane is waiting for the lock. It failed 3 of 3 runs on the code before the fix: one `session.launch_failed` and one `session.stopped`.

## Decisions

- **The watch's account wins.** It is journaled first, and a journaled event is never withdrawn. Withdrawing it would mean holding the report until no stop can come, which the watch cannot know. terminal.md says so in "Exit reports".
- **The stop still does its other steps.** It cleans the launch's children (step 4) and closes the session (step 6), then runs the worktree checks (step 7). The owner asked for the lane to be stopped, the watch runs a child cleanup only when one is pending, and a cleanup of a scope that is already empty stops nothing. So the lane's scope is stopped once. The stop is recorded in the journal as applied with the outcome `reported_at_start` and writes no event.
- **The mark is on the ledger entry.** The watch sets `failed_at_start` on the launch's `launches.json` entry once its report is journaled, under the lane's lock, so the stop that waits for the lock reads it, and so does a stop after an `atcd` restart. The launch's journal key is not enough: its first outcome is kept, and it is `started` for a launch that reached step 6. A report that could not be journaled sets no mark, and then the stop's `session.stopped` is the only account.
- **The console needed no change.** It ends the lane on `session.launch_failed`, sends the launching coordinator one failure notice, drops the stop from desired state, and ignores a `session.stopped` for a lane that is already ended. `TestAStopOfALaunchThatFailedAtStartSettlesWithOneEnd` covers this, including the `session.stopped` an older `atcd` still sends.

## Tests

- `TestAStopAfterTheStartWatchReportedTheCLIDeadWritesNoSecondEnd` (`internal/daemon/terminal`, real tmux): failed 3 of 3 before the fix; passes after, with one `launch_failed`, no `session.stopped`, and one scope stop.
- `TestAStopOfAnAlreadyDeadPaneReportsItAsExited` asserted the second account. It is now `TestAStopOfALaunchReportedDeadAtStartReportsNothing`: the stop is applied as `reported_at_start`, writes no `session.stopped`, and the session is closed.
- X80's `TestAStartWatchLeavesARunningStopsCleanupAlone` and `TestAStartWatchThatWakesAfterTheStopReportsNothing` (the reverse order) still pass.
- `TestAStopOfALaunchThatFailedAtStartSettlesWithOneEnd` (`internal/console`).
- `go test -race ./internal/daemon/terminal/ ./internal/console/` on SQLite; `golangci-lint run` on both packages: 0 issues; `make hygiene`.
- Stress gate (`scripts/stress.sh`, Linux, `taskset` on two CPUs beside two busy loops, `-race`, 20 runs each): the four daemon tests above, 80 runs passed in 264 seconds; the console test, 20 runs passed in 12 seconds.

## Not done

- A stop after the upkeep has reported a dead pane as `session.process_exited` can still write `session.stopped` too. That order is outside this task; the console ends the lane once either way.
