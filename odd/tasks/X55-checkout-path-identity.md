# X55 Checkout path identity and launch failure notices

Branch `fix/x55-checkout-path-identity`. Specs: terminal.md ("Worktrees," "Failure cases"), messaging.md ("Sending").

## Scope

Recognize checkout and registered worktree directories by filesystem identity. A Git-reported path can differ from the configured path through a symlinked parent or a case alias on a case-insensitive filesystem. Comparing their spelling incorrectly rejected valid checkouts before an agent started.

Send the live coordinator that launched a worker a console notice when a daemon-reported launch failure ends that worker. Include the lane, machine, failure code, and redacted detail, including when no pane was created. Preserve the lane's existing `launch_failed` end reason and failure event.

## Decisions

Use `os.Stat` and `os.SameFile` for existing directories; failed stats and files do not establish directory identity. Avoid platform-wide case folding, which can conflate distinct directories on case-sensitive filesystems.

Store notices in the same transaction as the failure. Only the transition that ends the launch sends a notice, so replayed events and repeated reports do not duplicate it. A failure after `launch_started` follows the same rule. Do not send to an ended or missing coordinator.

## Tests

- Whole-package `go test -race` runs pass for `internal/checkout`, `internal/console`, `internal/daemon/terminal`, and `internal/console/coordinators` on SQLite, under a temporary home with Go 1.26.12.
- The console, coordinator, and console terminal packages also pass on a disposable Postgres 16 database in tmpfs.
- The stress helper passes 20 consecutive runs with `-race` and CPU load for `TestCheckoutDirectoryIdentity`, `TestLaunchFailureNotifiesLaunchingCoordinatorOnce`, and `TestAWorktreeLaunchSurvivesAFailedFetchAndReusesAWorktree`.
- Checkout tests cover a symlinked parent, a differently cased alias, distinct directories, missing paths, and files. The native case-alias subtest skips on case-sensitive filesystems; a symlink simulates that alias there.
- Notice tests cover checkout and CLI failures before launch, an exit after launch started, replayed and repeated reports, the lane's end reason, and credential redaction.
- `mise x golangci-lint@2.15.0 -- make lint` passes with zero issues. `make hygiene` passes with the configured private denylist.
- The additional SQLite run of `internal/console/terminal` fails `TestAnObservedSessionNeedsConfirmationForAnInteractiveAttachAndInput`: the race detector finds PTY close in `serveAttach` overlapping `pty.Setsize` in `followWindowSize`, both in unchanged `internal/daemon/terminal/attach.go`. The same package passes on Postgres. This attach race is outside the checkout and launch-failure change.

## Not done

No remote machine inspection or deployment was needed; the assignment supplied the diagnosed failure. No UI change or schema migration is required.

The unrelated attach race remains for separate work.
