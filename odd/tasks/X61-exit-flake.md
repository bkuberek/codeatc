# X61 Wait for process exit before checking lane endings

Branch `fix/x61-exit-flake`. Spec: [session discovery](../../docs/specs/session-discovery.md), "Process identification" and "Test process isolation".

## Scope

Fix the exit precondition of `TestRealTmuxOneWorkerExitEndsOnlyItsLane`. Its wait required `kill(pid, 0)` to return `ESRCH`, which proves that the PID disappeared, rather than that the process exited. An unreaped Linux zombie retains its PID and satisfies that system call indefinitely. The wait now uses the production process probe's `ErrGone` result, with the same ten-second deadline. Probe errors remain insufficient evidence of exit.

## Decisions

Use the same exit evidence as discovery. The existing Linux process source already omits fully exited zombies and keeps an exited leader while another thread still runs. No product behavior changes are needed for this case. A real child deliberately left unreaped makes the previous wait fail deterministically, then verifies that the corrected wait returns while the PID still exists. Cleanup reaps that child.

The original tmux test passed all twenty pristine repetitions under load locally. The historical failures did not capture the remaining PID's state, so their exact process state cannot be recovered from those logs. The deterministic regression proves the invalid reaping precondition without depending on scheduler timing.

## Tests

- Before the fix, `TestWaitGoneAcceptsAnUnreapedChild` failed after ten seconds with the original wait.
- After the fix, the regression, `TestAZombieSessionEnds`, and `TestRealTmuxOneWorkerExitEndsOnlyItsLane` pass with `-race`.
- The complete discovery package passes with `go test -race ./internal/discovery`. The changed tests pass `make stress STRESS_ARGS='-c 0'`: twenty repetitions per test with `-race`, pinned to one CPU beside a busy loop, forty passing test runs total.
- `mise x golangci-lint@2.15.0 -- make lint` passes with zero issues; `node --test web/app/*.test.js` passes all 411 tests. `make hygiene` checks the staged change and is repeated after committing.

## Not done

No store or UI changes. Postgres and browser tests do not apply. The new unreaped-child regression uses Linux `/proc` and skips on other platforms; the real tmux exit test remains cross-platform.
