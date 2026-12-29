# X25 Stop detached worker children

Branch `fix/x25-stop-children`. Specs: [terminal.md](../../docs/specs/terminal.md) ("Stop") and [session-discovery.md](../../docs/specs/session-discovery.md) ("Nested sessions" and "Merge algorithm").

## Scope

A managed stop cleans up the launch's detached children before reporting completion or removing its worktree. Discovery excludes Codex `app-server` and `pid-update-loop` helpers even when they run outside the default provider directory without `--listen`.

## Decisions

Linux records the launched pane's dedicated systemd scope. Scope resolution rejects a scope shared with the pane's parent or the daemon. Tests inject scope operations so they cannot kill the runner's real scope. Stopping one lane leaves another lane's scope and process alive.

The launch ledger retains descendant process identities. Cleanup also finds processes of the same user carrying the exact inherited lane ID and launch generation, including when the original pane has exited. Every child signal rechecks its exact PID and start time. A conversation reset does not change the launch generation used for cleanup.

Without a dedicated scope, a child that escapes recorded ancestry and clears its inherited markers can escape cleanup. This includes macOS; the limit is documented in the terminal spec. Observed sessions retain their existing stop behavior.

## Tests

Regression tests fail against the original stop and discovery implementations: detached children survive graceful, immediate, and already-exited stops, and both helper commands appear as sessions. With the change, these tests pass using a fake provider that starts a child in a new session.

Additional tests cover scope isolation, rejection of shared scopes, exact lane and generation matching, reused PIDs, and the generation environment allowlist. A fake `systemctl` verifies the exact unit and arguments and checks that a failed scope kill leaves cleanup incomplete. Go checks use temporary home directories and the pinned toolchain.

Validation commands cover the changed packages and their callers:

- `go test -race ./internal/daemon/terminal ./internal/discovery ./internal/discovery/proc ./internal/tmuxtest ./internal/console/terminal ./internal/integration ./internal/fixtures/capture` on SQLite.
- `go test -race ./cmd/atcd ./internal/daemon/discover ./internal/discovery/merge` for the other callers.
- `go test -race ./internal/integration ./internal/console/terminal` on a disposable tmpfs Postgres instance.
- `make lint` with the pinned linter and `make hygiene` with the private denylist.
- The stress gate runs selected new and existing stop, integration, and end-to-end tests 20 consecutive times with `-race`, pinned to one CPU beside a CPU loader.
- Cross-compilation of the terminal and process-source test packages for `darwin/arm64`.

All listed checks passed. The final selected stress runs passed 460 top-level test repetitions across 23 tests, with no skips.

## Not done

Native macOS execution requires a macOS runner. Linux tests exercise the shared marker cleanup, and cross-compilation checks the macOS implementations.
