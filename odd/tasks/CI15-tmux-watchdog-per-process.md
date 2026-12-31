# CI15 One tmux watchdog per test process

Branch `ci/ci15-tmux-watchdog`. Specs: session-discovery.md ("Test process isolation").

## Scope

X73 made `tmuxtest` start its watchdog through a launcher, so that the watchdog is no descendant of the test process and carries no lane markers. It did so for every test tmux server: each `tmuxtest.Own` and `tmuxtest.WatchDir` ran the race-built test binary twice (the launcher, then the watchdog), and the cleanup waited for that watchdog to exit. On CI the shortest rig test of `internal/daemon/terminal` went from 1.1 s to 2.1 s, the package from 326 s to 531 s, `internal/tmux` from 129 s to 181 s and `internal/discovery` from 43 s to 64 s.

This task starts one watchdog per test process, at the first registration, and talks to it over the pipe on its standard input:

- `Own` sends `own <id> <socket>` and `WatchDir` sends `dir <id> <directory>`; each cleanup sends `release <id>` once the server is stopped, without waiting for the watchdog.
- When the pipe closes, because the test process exited however it exited, the watchdog stops every target still registered and not released, in the order of registration, through the same `stopSocket` as before, and exits.
- The launcher and the watchdog run in `/`, so the watchdog, which now lives as long as the test process, never keeps a checkout or worktree in use.

Every guarantee X73 and the tasks before it gave stays: the watchdog leaves the test's process tree through the launcher, its environment has no lane markers, it is in a session of its own, only the test process holds the pipe's write end (close-on-exec), and a stop kills a captured process only while its PID keeps its start time. What the tests assert is unchanged.

## Decisions

- Registrations carry an ID, not just the path: a test can own one socket twice (`NewSocket` then `Own`), and a release frees only its own registration.
- A release is a message, not a wait. The watchdog reads the pipe in order, so a release written before the process dies is always seen before the end of the pipe, and the watchdog never stops a server that a later test starts on a released path.
- Paths are quoted with `strconv.Quote`, so a path with a space or newline stays one message.

## Tests

- `TestOneWatchdogServesEveryServerOfATestProcess` (internal/tmuxtest) registers three sockets and a directory and checks that the process launched one watchdog.
- `TestTheWatchdogKeepsWhatIsRegisteredAndNotReleased` covers the messages: releases, a path registered again, unreadable lines.
- `TestAKilledTestProcessLeavesNoServerItOwns` runs a helper test process that owns two live servers and has released a third socket, kills it with `SIGKILL`, waits for both servers and their stubborn panes to be gone, and checks that a server the parent started on the released socket survives. With the watchdog's stop disabled it fails ("servers or panes are left"); with releases ignored it fails ("the watchdog stopped a server on a socket the test process had released").
- `TestAKilledTestProcessLeavesNoServerOrHeldWorktree` (internal/daemon/terminal) runs a helper that launches a session in a worktree on a rig, kills it with `SIGKILL` mid-rig, and waits for the server, the provider process and every process whose working directory is in the worktree to be gone. With the watchdog's stop disabled it fails.
- The existing watchdog tests (`TestAServerOutlivesNoTestProcessThatExitsWithoutCleanup`, `TestAServerOutlivesNoLaneStop`, `TestAStopNeverSignalsAReusedPID`) pass unchanged.

Timings on a Linux worker machine, `go test -race -p 1 -count=1 -timeout 40m`, the same machine and cache, before (main) and after:

| Package | Before | After |
| --- | --- | --- |
| `internal/daemon/terminal` | 571 s | 113 s |
| `internal/tmux` | 188 s | 79 s |
| `internal/discovery` | 70 s | 20 s |
| `internal/tmuxtest` | 31 s | 11 s |

A rig test that fails before launching (`TestLaunchWithoutTmuxFailsWithTmuxMissing`, the subtests of `TestLaunchFailuresAreReportedWithTheirCodes`) took 2.2 s before and 0.24 s after; the first rig of the process pays the one watchdog start, about 1 s. A first run of the four packages on main hit the default 10-minute timeout in `internal/daemon/terminal`.

`scripts/stress.sh` (20 runs, `-race`, CPUs 0 and 1 beside two busy loops): the seven watchdog tests of internal/tmuxtest passed 140 runs, and `TestAKilledTestProcessLeavesNoServerOrHeldWorktree` with four rig tests of internal/daemon/terminal passed 100 runs. `go test -race` of internal/tmuxtest, internal/daemon/terminal, internal/tmux, internal/discovery, internal/discovery/tmux, internal/daemon/delivery, internal/console/terminal, internal/setup and internal/integration (SQLite) passed; `golangci-lint run` reports no issues.

## Not done

Nothing.
