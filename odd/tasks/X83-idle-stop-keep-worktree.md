# X83: a refused idle stop leaves no worktree retention behind

Branch `fix/x83-idle-stop-keep-worktree`. Specs: terminal.md and worker-protocol.md ("Retention of idle-stopped worktrees").

## Scope

A bug hunt of the daemon's terminal layer found that `atcd` recorded an automatic idle stop's `keep_worktree` on the lane's `launches.json` entry before the stop did anything, and never took it back. When the fresh-state guard then refused the stop, because work reached the worker between the console's decision and the signal, the worker carried on with retention still on its entry. Its later ordinary stop, or its own exit, then kept the worktree and branch with reason `retained`, even when they were clean and pushed, and the start and daily sweeps kept them for good. The spec says ordinary stops keep their ordinary cleanup policy. The guard refuses routinely on a busy coordinator, so worktrees piled up until the owner removed each one by hand.

This task changes only the stop path in `internal/daemon/terminal/stop.go`. It does not touch the per-lane cleanup lock that X80 adds.

## Decisions

- The retention is still written before the stop does anything, as the spec requires ("persists it in `launches.json` before signalling"). When the stop ends with the guard's refusal (`errIdleStopChanged`), the stop takes the mark back. That error is only returned before the first signal: once a signal has gone out, later signals skip the guard. So taking the mark back never undoes the retention of a worker that was actually stopped. The alternative, writing the mark inside the guard's callback just before the signal, would also have to cover the paths where the provider is already gone and no signal is sent. Those must still retain, so that version would be a larger change.
- A stop takes back only a mark it set itself, for the launch it set it on. If the entry was already retained (an earlier idle stop of the same launch signaled the worker and its cleanup is being retried), or the lane was relaunched in the meantime, the entry is left as it is.
- Other failures of a stop (a process table that cannot be read, a guard that answers with an error) leave the mark in place, as they leave the cleanup mark. The next snapshot retries the same stop.

## Tests

- `TestARefusedIdleStopLeavesNoWorktreeRetention`, the hunt's test: the guard allows the first check and refuses the second. The test checks that no signal was sent and that `keep_worktree` is no longer set, then makes an ordinary stop and checks that the clean, pushed worktree is removed. Against main's `stop.go` it fails with both of the hunt's messages (`left keep_worktree set`, `kept the worktree: reason=retained`), and it passes with the fix.
- `TestARefusedIdleStopKeepsARetentionItDidNotSet`: when the entry is already retained, a refused idle stop leaves the retention in place.
- `go test -race ./internal/daemon/terminal/`, and `golangci-lint run ./internal/daemon/terminal/...` (0 issues).
- Stress: see the report. On the macOS worker machine the load from other jobs made graceful stops under `-race` run past the rig's 10-second waits, untouched tests included (`TestAGracefulStopEndsTheProcessThenTheSession`), so the gate is rerun on Linux.
