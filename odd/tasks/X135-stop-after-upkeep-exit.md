# X135: a stop after the upkeep's process exit report writes a second end

Branch `fix/x135-stop-after-upkeep`, on top of `fix/x91-stop-after-start-watch` (X91). Specs: terminal.md ("Stop" step 5, "Exit reports").

## Scope

X91 stopped a stop from writing `session.stopped` after the start watch reported the CLI dead. The same double account was still possible when the upkeep had already reported `session.process_exited` for a dead pane and a stop of the lane then found that pane dead: the stop read it as `exited` and journaled `session.stopped` as well. This task applies X91's rule, the first journaled account wins, to the upkeep path. It also corrects an overclaim in terminal.md found in X91's review.

## Cause

The upkeep retires a live entry of `launches.json` with its exit report in one write, but left no mark that a stop could read once the report was journaled (the entry's `pending_exit` is dropped then). `stopManaged` only looked for X91's `failed_at_start` mark.

## Decisions

- **One mark per account.** The entry gets `exit_reported`, set in the same write that retires it with its report (a dead pane, and a session that is gone). Setting it at the claim, not at the journaling, means a stop that comes while the report is still pending sees it too, and the upkeep keeps journaling its report under the same event ID. A stop reads `failed_at_start` or `exit_reported` under the lane's cleanup lock, then cleans the children, closes the session and is recorded as applied with the outcome `reported_at_start`, as in X91.
- **The console needed no change.** It applies `session.process_exited` to a live lane and ignores a later `session.stopped` for a lane that already ended.
- **terminal.md no longer promises more than it does.** A crash between journaling `launch_failed` and writing `failed_at_start` still lets a restarted stop write `session.stopped`, which the console ignores. The spec now says so instead of "a stop after a restart sees it too".

## Tests

- `TestAStopAfterTheUpkeepReportedTheProcessExitedWritesNoSecondEnd` (`internal/daemon/terminal`, real tmux): the CLI is killed, the upkeep reports `process_exited`, then a stop of the dead pane. It failed before the change (the stop was applied as `exited` and journaled `session.stopped`); it passes after, with no `session.stopped` and the dead pane's session closed.

## Not done

- A crash between journaling `launch_failed` and writing `failed_at_start` (launch.go) is still open. Closing it needs the mark in the same write as the journal entry, which the journal does not offer.
- X91's test `TestAStopOfALaunchReportedDeadAtStartReportsNothing` uses PID 12345 rather than the launch's own PID. It passes because the stop only reads the pane; left as it is.
