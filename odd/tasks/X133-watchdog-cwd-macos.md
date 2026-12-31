# X133 The killed-rig test checks held worktrees on macOS too

Branch `fix/x133-watchdog-cwd-macos`, on top of `ci/ci15-tmux-watchdog`. Specs: session-discovery.md ("Test process isolation").

## Scope

CI15 gave `tmuxtest` one watchdog per test process. Its review found that the worktree check of `TestAKilledTestProcessLeavesNoServerOrHeldWorktree` read `/proc` and so did nothing on macOS, where the leak it guards against was seen: a pane's descendant with its working directory in the worktree could survive the watchdog's stop, and the test would pass. This task makes the check work on both systems, and fixes four weaknesses of the watchdog and its tests that the review listed.

- `cwdHolders` reads working directories through `proc.System().Cwd`, which is `/proc` on Linux and `lsof` on macOS. On macOS each read is one `lsof` run, a third of a second, so it reads the processes of the rig only: the pane processes of the rig's server and everything below them, and the provider's child, captured with their start times before the helper is killed. A captured PID that no longer has its start time does not count. The test also asserts, before the kill, that the provider's child is among the holders, so a reader that finds nothing fails the test instead of passing it.
- The helper's fake provider runs in the `daemon-child` mode, so the pane has a descendant that detached from it (`setsid`) and whose working directory is the worktree. The watchdog has to reach it through the process tree, which is what a stop that did not walk the descendants would miss.
- The watchdog's `PATH` no longer depends on the process's `PATH` at its first registration: it is the process's `PATH`, then the one the process started with, then `/usr/sbin:/usr/bin:/sbin:/bin`. A test that points `PATH` at fakes before the first registration no longer leaves the watchdog without `tmux`, `ps` and `lsof`.
- The watchdog reads each message to the end of its line, however long. The scanner it used stopped at a line over 1 MiB and ended the reading as if the pipe had closed, which stops every server of a process that still runs.
- `TestOneWatchdogServesEveryServerOfATestProcess` registers from several goroutines at once, so it also catches a guard that is not safe under parallel registration.

## Decisions

- Candidates, not the whole process table, on every OS. Reading the working directory of each of 560 processes with `lsof` takes about two and a half minutes on a Mac, and a wait polls it. The rig's own processes are what the watchdog is responsible for; the test names them before the kill.
- A read error other than the end of the pipe ends the watchdog's reading, like the end. The pipe has no other reader, so nothing can be released any more, and a server left running is the worse outcome.
- No change for the watchdog's death being noticed late. `register` already fails before a new server starts: a write to a pipe whose reader is gone fails with `EPIPE`, which Go returns for every descriptor but 1 and 2. What stays unnoticed is a death after the last message, and a status pipe would not make the servers that are already running safe.

## Tests

- `TestCwdHoldersSeesAProcessInTheDirectory` runs a `cat` in a temporary directory and checks the holders of that directory, of a directory below it, of another one, and after the process ended.
- `TestAKilledTestProcessLeavesNoServerOrHeldWorktree` also names the provider's detached child, checks that it holds the worktree before the kill, and that it is gone, with the server and the provider, afterwards.
- `TestTheWatchdogFindsTmuxWhateverThePath` kills a helper whose `PATH` is one empty directory from its first registration, and checks that the watchdog still stops its servers and panes.
- `TestTheWatchdogReadsPastAnOverlongLine`, `TestTheWatchdogSkipsACutOffLineAndEndsOnAReadError` and `TestTheWatchdogPathHasTmuxAndTheSystemDirectories` cover the reading and the `PATH`.

Checked against the head of CI15 (`7a6088fe`), which has no `cwdHolders` for macOS:

- With `cwdHolders` returning nothing, as it did on macOS, `TestAKilledTestProcessLeavesNoServerOrHeldWorktree` and `TestCwdHoldersSeesAProcessInTheDirectory` fail.
- With the stop in `stopSocket` limited to the pane processes, without their descendants, `TestAKilledTestProcessLeavesNoServerOrHeldWorktree` fails ("timed out waiting for the rig's server, provider and worktree holders to be gone"); with the old check it passes on macOS.
- With the old `server.go`, `TestTheWatchdogFindsTmuxWhateverThePath` and `TestTheWatchdogReadsPastAnOverlongLine` fail.

## Not done

- The watchdog's death is not detected earlier (see Decisions).
- `TestOneWatchdogServesEveryServerOfATestProcess` still counts launches in the test process, not watchdog processes: processes of other helpers and of earlier runs make a count of the table unreliable.
