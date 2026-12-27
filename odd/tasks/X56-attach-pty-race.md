# X56 Attach PTY resize shutdown

Branch `fix/attach-pty-race`. Spec: [terminal.md, Attach relay](../../docs/specs/terminal.md#attach-relay).

## Scope

Prevent attach teardown from closing its PTY while a resize still accesses its
file descriptor. Both resize sources (the read-only window follower and the
interactive input reader) and the close now go through one lock (`ptySizer`):
no resize runs during or after the close. Session lifetime, relay frames and detach behavior stay unchanged.

## Decisions

Guard both resize sources, not only the reported read-only follower: interactive
resize frames also call `pty.Setsize`. A first version joined both goroutines
before the close; review found that the input reader can block in a PTY write
that ignores cancellation (a large paste into a full PTY), which would keep the
close from ever running. Serializing only the descriptor's size calls with the
close keeps teardown unblocked.

## Tests

The regression uses real tmux on disposable sockets and a fake provider, never a
real provider CLI. It repeatedly changes window sizes and queues resize frames
while closing read-only and interactive attaches. It checks that the client
leaves and the session survives; waits are on frames, channels and tmux state,
never fixed sleeps.

Test teardown explicitly stops its fake provider gracefully and waits for the
session to close before killing the disposable tmux server, so tmux can reap the
provider first. The initial stress attempt had 18 passing runs and two failures
only in process-table cleanup. Teardown now waits for provider exit and session
closure without extending a timeout or adding a sleep; one shared process-table
cleanup deadline still failed in the final stress attempt.

With the unchanged attach implementation from `origin/main`,
`TestAttachCloseWhileResizing` under `-race -count=20` reports a data race between
`serveAttach`'s deferred PTY close and `followWindowSize`'s `pty.Setsize`, matching
the reported failure. The race occurs in the read-only case. An earlier single
run passed; repetition is necessary to expose the scheduling window.
This reproduction used the same resize/disconnect loop before the explicit
graceful-provider cleanup was added. A second old-code run with that final
cleanup encountered a launch/process-table deadline rather than the PTY race.

All Go checks used Go 1.26.12, a temporary `HOME`, and the machine's existing
module and build caches. Results on macOS:

- `go test -race ./internal/daemon/terminal/ ./internal/console/terminal/`:
  failed. The daemon package had `TestCodexReadOnlyFolders`'s temporary-root
  expectation failure, `TestEveryOperationReachesASessionOnTheOldServer`'s
  capture failure, Codex launch/binding waits, and tmux cleanup process-table
  deadlines; the package ultimately hit Go's default ten-minute deadline.
  The console package failed on tmux cleanup process-table deadlines in
  `TestAReadOnlyViewerSeesTheSessionAndCannotTypeIntoIt` and
  `TestAnObservedSessionNeedsConfirmationForAnInteractiveAttachAndInput`.
  No PTY race was reported with the fix. The new regression also encountered
  a tmux cleanup deadline in this broad run; the separate loaded stress run
  checks its repeatability below.
- `TestCodexReadOnlyFolders` also fails unchanged on the original attach-code
  test binary with the same missing `exclude_slash_tmp` expectation, confirming
  that failure is independent of the PTY fix.
- `go test -race ./internal/console/terminal/ -run
  '^TestAnObservedSessionNeedsConfirmationForAnInteractiveAttachAndInput$'
  -count=1`: passed separately with the fix.
- `make lint`: passed, zero issues, with installed golangci-lint 2.15.0.
  The requested `mise x golangci-lint@2.15.0 -- make lint` could not install
  its copy because artifact-attestation transport/workflow verification failed;
  verification was not bypassed.
- `scripts/stress.sh -run '^TestAttachCloseWhileResizing$'
  ./internal/daemon/terminal`: the final attempt ran all 20 repetitions with
  `-race` and two CPU loaders. Nineteen passed; one read-only repetition failed
  only at `internal/tmuxtest/server.go:217`, `verify test processes: ps: context
  deadline exceeded`. No fixed-code PTY race was reported. macOS has no
  `taskset`, so the documented stress-script fallback used all CPUs.
- `make hygiene`: passed before commit; the post-commit check is also required.

## Not done

No UI changes or screenshots. Postgres could not run locally because Docker's
daemon is unavailable; CI supplies that backend coverage.

The required 20 consecutive stress passes remain unverified locally, as do
passing whole-package results. The coordinator needs a Linux/CI run of both
terminal packages and the regression's 20-run stress gate. Shared tmux cleanup,
Codex configuration and unrelated capture/launch failures were not changed by
this PTY task.
