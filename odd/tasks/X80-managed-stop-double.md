# X80: a start watch overlaps a managed stop's cleanup

Branch `fix/x80-managed-stop`. Specs: terminal.md ("Launch flow" step 8, "Stop").

## Scope

`TestManagedStopOnlyStopsRecordedPaneScope` (`internal/daemon/terminal`) failed 2 of 10 runs on an idle macOS machine: `Scopes.Stop` ran twice for lane A. This task finds whether the test's fake or the product caused it, and fixes the cause.

## Cause

Both, and the product is the one that matters.

Stack traces from the fake's `Pane` and `Stop` in the failing runs (2 of 15 with `-race` on macOS) show the second `Stop` coming from the start watch, not the stop: `watchStart` → `reportDeadAtStart` → `finishCleanup` → `stopChildren` → `Scopes.Stop`. A `kill` stop sends `SIGKILL` and the pane dies at once, but the stop closes the tmux session only after its child cleanup and its `session.stopped`. A watch read in that window sees a dead pane and:

1. builds the dead entry with `entryFor`, which calls `Scopes.Pane` again. The fake's `Pane` marked any unit it named alive again; production's reads the pane's cgroup and changes nothing. That is the fake's part, and alone it would only hide the overlap behind an already stopped scope.
2. copies the entry's `CleanupPending`, which the running stop has set, and runs `finishCleanup` beside the stop. Upkeep skips a lane while a stop runs; the watch did not. That is the product's part: two child cleanups of one launch at once, a second `systemctl --user kill`/`stop` of a scope that still holds processes, and, for a graceful stop, a `kill` cleanup that cuts the children's graceful window short.
3. reports `session.launch_failed` with `exited_at_start` for a CLI the stop ended, beside the stop's own `session.stopped`.

`TestAStartWatchLeavesARunningStopsCleanupAlone` shows it without the fake's resurrection. Its scope controller only observes in `Pane` and holds the first `Stop` until the test sees either a second `Stop` or a second holder of the lane's cleanup lock. On the code before this change it failed 3 of 3 runs with two scope stops and a `launch_failed` each time.

No cross-lane stop was found: every `Stop` named the lane's own recorded unit.

## Decisions

- The start watch leaves a dead pane to a running stop of the lane, as upkeep does: it reports nothing and runs no cleanup. A launch that a recovered `atcd` finds dead still reports `exited_at_start` whatever runs, because that launch has no `launch_started` yet and must record an outcome.
- A lane's child cleanups take turns on a per-lane lock: the managed stop holds it from finding the pane to the end of its child cleanup, the watch's dead-pane report holds it while it writes the dead entry and retries a pending cleanup, and every `finishCleanup` takes it. The watch checks for a running stop under the lock, so it either sees the stop or finished before the stop began. `finishCleanup` re-reads the launch's entry under the lock, so a cleanup another holder finished is not run again: a scope is stopped once per cleanup.
- The worktree path locks and the lane cleanup locks share one keyed-lock type.
- The test fake's `Pane` names a unit without making a stopped one alive again, as production's does.

## Tests

- `TestAStartWatchLeavesARunningStopsCleanupAlone`: fails 3 of 3 on the old code, passes after.
- `TestManagedStopOnlyStopsRecordedPaneScope` and the new test, `-race -count=5` on macOS: pass.
- Stress gate (`scripts/stress.sh`, macOS, no `taskset`, two loaders on every CPU, `-race`, 20 runs each) of both tests: 40 runs passed in 400 seconds.
- `go test -race ./internal/daemon/terminal/` on macOS (1,378 seconds): everything passes except `TestCodexReadOnlyFolders` and `TestEveryOperationReachesASessionOnTheOldServer`, the macOS baseline failures X57 fixes on its own branch, in files this task does not touch.
- `golangci-lint run ./internal/daemon/terminal/...`: 0 issues; `make hygiene`.

## Not done

- A stop that arrives after the watch has already taken the lock and reported the CLI dead still runs, and the console gets both reports. That order predates this task and needs a stop to arrive within the same moment the CLI dies.
- The Linux stress run under `taskset` is left to the coordinator.

## Review fix

The review asked for changes: one MUST and two SHOULDs.

- **A watch that wakes after the stop ended (MUST).** The watch read the dead pane before it waited for the lane lock, and `stopping()` is true only until the stop returns. The stop releases the lock before it emits `session.stopped`, closes the session and closes or forgets the entry. A watch scheduled after all that reported `exited_at_start` after `session.stopped`, and wrote a `dead` entry back for the lane, without `KeepWorktree`, so a kept worktree could be removed. Under the lock, the watch now also returns unless the lane's entry is still this launch's and `live`, and returns when the session is gone (`tmux.ErrNotFound`). `TestAStartWatchThatWakesAfterTheStopReportsNothing` holds the watch through a test hook (`OnWatchLocked`), right after it takes the lock, until the stop has returned. It fails 2 of 2 runs on the code before this fix (one `launch_failed` and a `dead` entry) and passes after.
- **Spec, step 8 (SHOULD).** It now says that a watch that finds the stop already ended reports nothing, and that when a stop the watch yielded to fails, upkeep takes the dead pane: a `kill` retry of the cleanup, then `process_exited` (`pane_dead`), not `exited_at_start`.
- **A retry for a forgotten lane (SHOULD).** Took the preferred fix: `finishCleanupLocked` returns `true` when the lane has no entry, because every `forget` follows a finished cleanup (closed entries only, and every path to `closed` passes `finishCleanup`). The spec says so. `TestACleanupRetryForAForgottenLaneRunsNothing` fails on the code before this fix (it stopped the stale entry's scope) and passes after.
