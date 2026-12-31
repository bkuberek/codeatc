# X73 Worktree cleanup on macOS

Branch `fix/x73-macos-worktree-cleanup`. Specs: terminal.md ("Keep the server alive across `atcd` restarts", "Worktrees"), session-discovery.md ("Test process isolation"), worker-protocol.md ("Heartbeat", `worktrees`), coordinators.md ("Tools", `atc_hosts`).

## Scope

A macOS worker machine kept five worktrees of ended workers for more than a day. Each was clean and its commits were on the remote; one was still locked `initializing`. Neither the cleanup at the end of a session nor the start and daily sweeps removed them.

The cause, from the machine's `atcd` log and its process table: every sweep kept all five with the reason `in_use`. The processes holding them were tmux servers from the workers' own test runs (`lab-test-*` and `labtest` sockets), plus one fake agent in a pane, with parent PID 1 and their working directories in the worktrees' package directories. A test tmux server keeps the working directory of the test process that started it. Each test server was started after its worker's session had ended or while it was ending. The stop of a managed session ends the launch's descendants and every process that carries the lane's `ATC_LANE_ID` and `ATC_GENERATION`, but never a tmux process (terminal.md, "Stop"). So it took the test binary and the `tmuxtest` watchdog with it, since the watchdog was a child of the test binary and carried the lane's markers. Nothing was left to stop the servers. The `initializing` lock stayed because the cleanup checks run before the unlock, and `in_use` failed first. Path ownership checks were not the cause: a clean, pushed worktree under a home reached through a link (as `/tmp` and `/var` lead to `/private` on macOS) is removed, locked or not.

This task changes:

- The `tmuxtest` watchdog starts through a launcher that exits at once, so the watchdog is no descendant of the test process. Its environment drops the lane markers. A lane stop that kills a test binary leaves the watchdog to stop the test's servers.
- The tmux adapter runs the call that can start the server in `/`, so the server never keeps a checkout or worktree as its working directory.
- A worktree kept `in_use` names up to 5 of the processes that hold it, by command name and PID, so the owner sees the cause without `lsof`.
- `atcd` counts the worktrees below its worktree root and the disk space they take, every 15 minutes, and the resource report carries the count as `worktrees`. `atc_hosts` and `atc hosts` show it in a WORKTREES column.

The machine page does not show the count; `atc hosts` does.

## Decisions

- The stop still never kills a tmux process, and cleanup still never infers ownership from a working directory. A leftover server is not proven to be the lane's, so the fix is on the side that leaks.
- The watchdog leaves the test's process tree through a launcher instead of being protected by name in `atcd`, so production code stays unaware of test helpers. A lane stop could still see the watchdog in the moment between the launcher's start and its exit, when a pass of upkeep records the launch's descendants. That window is milliseconds long.
- The count of worktrees is a walk of the worktree root: directories whose `.git` is a file, at most 4 levels down, links not followed, with 30 seconds per count. A count that runs out reports `partial`, and `atc hosts` prints "at least".

## Tests

- `TestAServerOutlivesNoLaneStop` (internal/tmuxtest) runs a helper test binary with lane markers that owns a server. It ends the helper as a lane stop does: the helper, its descendants and every process with the markers, but no tmux process. Then it waits for the server and its pane to be gone. It failed before the watchdog change ("server true, pane process alive true") and passes after it.
- `TestTheServerKeepsNoDirectoryInUse` (internal/tmux) reads the working directory of a server the adapter started from the package directory. It was the package directory before the change and is `/` after it.
- `TestAWorktreeAProcessWorksInIsKept` checks that the detail names `sleep (pid N)`. `TestLsofHoldersNamesTheProcessesInsideTheWorktree` and `TestInUseDetailNamesAtMostFiveProcesses` cover the parsing and the cap.
- `TestAWorktreeUnderALinkedHomeIsRemoved` (internal/daemon/terminal) removes a clean worktree locked `initializing` under a home that is a link.
- `TestCountWorktrees*`, `TestACountThatRunsOutOfTimeIsPartial` and `TestTheReportCarriesTheWorktreeCount` (internal/daemon), `TestHostsCarryTheWorktreeCount` (internal/console/coordinators) and `TestHostsTextShowsTheWorktrees` (cmd/atc) cover the count.
- `go test -race` of every changed package and of the packages that assert on reports and hosts, on macOS with `TMPDIR=/tmp`; `golangci-lint run`; `make hygiene`.

## Not done

- `TestATestServersPanesCarryTheTestRunMarker` fails on macOS on `main` as well: the pane's environment is not readable there in time. It is unrelated to this task.
- The test tmux servers that leaked before this change keep running on the machine until someone stops them by their socket path.

## Review fix

The review found that a size walk running out of time stopped the whole count, so a root of a few large worktrees reported only those (for example "at least 5" of 40). `countWorktrees` now finds every worktree first and sizes them after, within what is left of the 30 seconds; `partial` then usually means only the bytes fall short. `TestASizeThatRunsOutOfTimeStillCountsEveryWorktree` proves it.
