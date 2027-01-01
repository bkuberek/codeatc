# X159 The exit-at-start console test watches the pane while it waits

Branch `fix/x159-cli-exit-at-start-timeout`. Specs: terminal.md ("Launch flow", step 8; "Exit reports"), unchanged. CI failure ledger issue #250.

## Scope

`TestACliThatExitsAtStartEndsTheLaunchAsFailedWithItsScreen` (`internal/console/terminal`) timed out once on main, in the Postgres system job: `timed out waiting for the launch to fail` after 15.6 s. Its log ends with atcd's `launched` line, so atcd had reported the launch started.

atcd reports a CLI that exits at start in two places: the pane check right after it opens the session, before it reports the launch started, and the start watch, which reads the pane at set times afterwards. The upkeep leaves a launch in its start watch to the watch, so that one exit is never reported twice. The console tests start atcd with `fastTiming`, whose start watch has one read, after an hour. A fake CLI that had not exited by the first pane check, which a loaded runner allows, was reported started; the watch then slept for an hour and the upkeep left the launch alone, so nothing reported the exit and the test timed out.

The product behaves as terminal.md says. The test now starts atcd with `exitWatchTiming`: `fastTiming` with a start watch that reads the pane every 50 ms for as long as `waitFor` waits (`waitTimeout`, 15 s, now a constant). The exit is reported as `exited_at_start` by whichever of the two checks finds the pane dead, and the test still waits on the session ending, not on time.

## Decisions

- A test fix, not a product one, and no longer deadline. The production start watch (2, 5, 15 and 30 s) already covers a CLI that outlives the first check; the console test had switched that watch off.
- Only this test gets the dense watch. The other console tests keep the one-hour watch, which keeps the watch out of what they check.

## Tests

- Not reproduced by load alone: 40 runs on two loaded CPUs and 30 runs on one CPU beside four busy loops passed on the base.
- With the fake CLI's `exit` mode delayed by one second before it exits (a temporary change, not committed), the base fails 3 of 3 runs with CI's signature (`launched`, then `timed out waiting for the launch to fail`) and the fix passes 3 of 3.
- Stress gate: 20 runs with `-race` on two loaded CPUs, on Postgres and on SQLite, pass. The whole package passes on both.

## Not done

- The daemon rig's `fastStart` watch (200 and 400 ms) in `internal/daemon/terminal` has the same shape: a fake that outlives the last read would be reported as an exit instead of a launch failure. It has not failed in CI, so it is left as is.
