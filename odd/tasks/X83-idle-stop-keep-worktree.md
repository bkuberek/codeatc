# X83: a refused idle stop leaves no worktree retention behind

Branch `fix/x83-idle-stop-keep-worktree`. Specs: terminal.md and worker-protocol.md ("Retention of idle-stopped worktrees").

## Scope

A bug hunt of the daemon's terminal layer found that `atcd` recorded an automatic idle stop's `keep_worktree` on the lane's `launches.json` entry before the stop did anything, and never took it back. When the fresh-state guard then refused the stop, because work reached the worker between the console's decision and the signal, the worker carried on with retention still on its entry. Its later ordinary stop, or its own exit, then kept the worktree and branch with reason `retained`, even when they were clean and pushed, and the start and daily sweeps kept them for good. The spec says ordinary stops keep their ordinary cleanup policy. The guard refuses routinely on a busy coordinator, so worktrees piled up until the owner removed each one by hand.

This task changes only the stop path in `internal/daemon/terminal/stop.go`. It does not touch the per-lane cleanup lock that X80 adds.

## Decisions

- The retention is still written before the stop does anything, as the spec requires ("persists it in `launches.json` before signalling"). When the stop ends with the guard's refusal (`errIdleStopChanged`), the stop takes the mark back. That error is only returned before the first signal: once a signal has gone out, later signals skip the guard. So taking the mark back never undoes the retention of a worker that was actually stopped. The alternative, writing the mark inside the guard's callback just before the signal, would also have to cover the paths where the provider is already gone and no signal is sent. Those must still retain, so that version would be a larger change.
- A stop takes back only a mark it set itself, for the launch it set it on. If the entry was already retained (an earlier idle stop of the same launch signaled the worker and its cleanup is being retried), or the lane was relaunched in the meantime, the entry is left as it is.
- Superseded by the review fix below: other failures before the signal do not leave the mark either.

## Tests

- `TestARefusedIdleStopLeavesNoWorktreeRetention`, the hunt's test: the guard allows the first check and refuses the second. The test checks that no signal was sent and that `keep_worktree` is no longer set, then makes an ordinary stop and checks that the clean, pushed worktree is removed. Against main's `stop.go` it fails with both of the hunt's messages (`left keep_worktree set`, `kept the worktree: reason=retained`), and it passes with the fix.
- `TestARefusedIdleStopKeepsARetentionItDidNotSet`: when the entry is already retained, a refused idle stop leaves the retention in place.
- `go test -race ./internal/daemon/terminal/`, and `golangci-lint run ./internal/daemon/terminal/...` (0 issues).
- Stress: see the report. On the macOS worker machine the load from other jobs made graceful stops under `-race` run past the rig's 10-second waits, untouched tests included (`TestAGracefulStopEndsTheProcessThenTheSession`), so the gate is rerun on Linux.

## Review fix

A review asked for changes. The third decision above was wrong: the console withdraws `stop_idle_state_at` and `stop_keep_worktree` once work reaches the worker, so a stop that failed is not retried.

- **Any failure before a signal takes the mark back.** The stop tracks whether a signal went out (or was about to, or the pane was already dead or gone, which retains by design) instead of matching on the error type. A failing process table, a tmux error, a write that fails, or a canceled context at shutdown no longer leaves a stale mark. The guard's refusal is one case of this.
- **A concurrent stop of another generation keeps its retention.** Two stops of one lane at once (after a `/clear` raises the generation): the stop that gets refused skips the unmark while another `stop:<lane>:` key is in flight. Residual: if both are refused, the mark stays, because the second stop never set it.
- **Crash window (chosen: recorded as a residual, not fixed).** A crash between recording the mark and the signal or the unmark leaves the mark on the entry. At startup `atcd` cannot tell whether a stop is still wanted (desired state has not arrived), so clearing marks there would be a guess and is not contained. The spec says so.
- **Third-check refusal test** added, for the refusal inside the signal guard.

Tests: `TestAnIdleStopThatFailsBeforeAnySignalLeavesNoWorktreeRetention` and `TestARefusedIdleStopLeavesTheRetentionOfAConcurrentStop` fail against the previous `stop.go`; `TestAnIdleStopRefusedAtTheSignalGuardLeavesNoWorktreeRetention` covers the third check.

## Merge with main (X80)

X80 makes a managed stop hold the lane's cleanup lock for the whole stop, so two stops of one lane no longer overlap. The merge conflicted in `stop.go` (`stopManaged`'s signature against the lock) and `export_test.go` (both sides added helpers).

- **Where the mark sat.** This branch recorded the retention in `stop()` before `stopManaged` took the lock, and took it back after the lock was released. Under X80's lock the review's scenario could still happen: stop B, queued on the lock, recorded nothing because A's mark was there, then A, refused, took the mark back and B signaled without one. `stoppingBesides` covered that, but with a check-then-act gap: B could arrive between A's check and A's unmark.
- **Decision: the mark and the unmark move under the lock**, at the start of `stopManaged` and on its pre-signal failure path. A stop queued behind another now runs only after that stop's unmark and records its own mark before its signal, so no stop relies on a mark another stop may take back. The `stoppingBesides` branch is dead and is removed, and with it the residual where two refused stops left a mark. X80's lock is unchanged; the retention steps only join it. The start watch and `finishCleanup` read `stopping` and the ledger under the same lock, so they see either no mark or a settled one. An observed stop records nothing: the ledger holds only managed launches.
- **Test.** `TestARefusedIdleStopLeavesTheRetentionOfAConcurrentStop` assumed both stops ran together and hung once merged. It is replaced by `TestAnIdleStopQueuedBehindARefusedOneRetainsItsOwnWorktree`: A is held at its early check under the lock, the test waits until B waits on the lock (`CleanupLockUsers == 2`), A is refused, and B must find its own mark at its early check and keep the worktree with reason `retained`. Every wait fails fast, and a cleanup releases A. Moving the mark back in front of the lock makes the test fail with both of its messages.
