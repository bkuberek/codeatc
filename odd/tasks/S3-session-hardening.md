# S3 Session hardening

Branch `fix/s3-session-hardening`. Specs: security.md (trust model and secrets), deployment.md (serve, service units, setup, and upgrades), terminal.md (environment), architecture.md (configuration), and coordinators.md (the brief).

## Scope

Implement option D of proposal 0009: read console bootstrap secrets directly from a private file, make Linux daemon processes non-dumpable, require a machine opt-in for SSH-agent forwarding, and add the environment-disclosure rule to coordinator briefs and project instructions. A dedicated console OS user remains deferred.

## Decisions

The secrets file accepts only the database URL and owner-token digest as single-quoted assignments. It must be a regular file owned by the console user with exactly mode 0600; symlinks are refused. An explicitly named missing file fails startup. A missing default file permits the one-release environment fallback. File values win, and environment secrets always produce a warning naming the migration step without their values.

Setup saves the secrets file before removing secrets from the service env file. It preserves the existing token digest, points the service environment at the file, and restarts when either file changes. Purge includes setup-owned secrets. The reference systemd unit follows the same file-based configuration.

`ATCD_PASS_SSH_AGENT=1` must come from the daemon's own service environment. Agent launches and provider sign-ins enforce it, including entries in the session env file. The owner’s machine terminals retain the SSH agent and session-env-file overrides without an opt-in; daemon-owned Git operations use the daemon’s own environment, not the scrubbed agent environment. Pane commands clear a stale SSH agent retained by an older tmux server before applying opted-in variables. Other agent sockets are absent from the inherited allowlist.

Linux daemon entry points apply `PR_SET_DUMPABLE=0` before dispatch and refuse startup if it fails. Other platforms use a no-op. Demo agent actors retain their existing process behavior.

## Review fixes

The review corrected the SSH policy boundaries for daemon checkout clones, Clone here, worktree fetches and cleanup, and the owner’s interactive machine terminals. Machine-shell environment composition is shared by production and tests, including filtering stale session identity variables. Provider environment construction now carries the caller’s context through sign-in, probes and usage collectors to the macOS socket lookup. Configuration errors retain one prefix, the Linux same-user inspection test skips root, and service-template comments describe file-based secrets.

Upgrade instructions distinguish setup-owned secrets from hand-written files, require the nonsecret reference-unit env file, remove the old shell-secrets wrapper and bootstrap secrets from login-shell configuration, and persist session SSH forwarding through `ATCD_PASS_SSH_AGENT=1 atcd setup`.

## Initial validation

Validation covers file-based configuration, malformed files, permissions and ownership, precedence and warnings, migration and repeated setup, SSH-agent forwarding enabled and disabled, stale inherited sockets, and a Linux helper process whose environment cannot be opened by its same-user parent.

- Whole-package `go test -race` passed on SQLite for `cmd/atc-tower`, `cmd/atcd`, `deploy`, `internal/console`, `internal/console/coordinators`, `internal/daemon/agentenv`, `internal/daemon/clone`, `internal/daemon/login`, `internal/daemon/terminal`, `internal/processguard`, and `internal/setup`.
- Whole-package race tests passed on Postgres for `cmd/atc-tower`, `internal/console`, and `internal/console/coordinators`, using a disposable container with its data in tmpfs.
- `make stress` passed all 200 selected repetitions: 20 of each selected test, with the race detector on two CPUs beside CPU loaders. The final terminal tests passed another 40 repetitions under the same load.
- `mise x golangci-lint@2.15.0 -- make lint` and a final `golangci-lint run` passed with zero issues.
- `make hygiene` passed with the generic rules and the configured private denylist.

Tests used Go 1.26.12 and temporary home directories. Under heavy concurrent load, initial runs hit the existing ten-second console startup deadline and the coordinator package's ten-minute deadline. Final full-package runs passed without changing waits or timeouts; the startup test also passed three consecutive runs. No web code changed, so browser tests and screenshots were unnecessary.

## Review validation

- Whole-package `go test -race` passed on SQLite for `internal/daemon/agentenv`, `internal/daemon/clone`, `internal/daemon/login`, `internal/daemon/usage`, `internal/daemon`, `internal/console`, `internal/console/logins`, `internal/discovery/proc`, `deploy`, `internal/setup`, and `internal/console/coordinators`; `internal/processguard` compiled but has no macOS tests. All runs used Go 1.26.12 and disposable home directories with the local module and build caches.
- The macOS setup failures in `cmd/atc-tower` (`TestSetupLeavesAUnitItDidNotWrite`, `TestSetupRefusesTheNameOfALiveMachine`) and `cmd/atcd` (`TestSetupJoinsInstallsAndTearsDown`, `TestSetupRefusesBeforeItJoins`, `TestSetupReplacesTheUnitOfLabdSetup`) reproduced unchanged on main `48a6c41`. The terminal package’s `TestCodexReadOnlyFolders` and `TestEveryOperationReachesASessionOnTheOldServer` also failed on main. These pre-existing failures are outside this review-fix scope.
- Two whole-package terminal runs reached the default ten-minute suite deadline; a whole-package run on main `48a6c41` reproduced the same deadline. Under concurrent validation, `TestCodexLaunchesInOneDirectoryTakeTurnsUntilTheFirstIsBound` and `TestALateHookReviewIsSkippedAfterTheLaunchIsReported` also failed; a focused race recheck of those tests and `TestLaunchFailuresAreReportedWithTheirCodes` passed without changing any waits or timeouts.
- Loaded stress gate passed 420 repetitions: 20 runs each of all 21 selected tests available on macOS, with `-race` beside two CPU loaders. This includes real Git checkout clone, worktree fetch, Clone here, pane environment clearing, provider cancellation and shared machine-shell composition. macOS has no `taskset`; the repository runner used all CPUs.
- `make hygiene` passed the generic rules. `make lint` passed with the installed golangci-lint 2.15.0, zero issues. The requested mise invocation could not install the same version because upstream artifact-attestation verification failed; no verification was disabled.
- The Linux process-guard test cross-compiled successfully. Its runtime and stress validation require Linux CI. Docker was unavailable, so Postgres validation is left to CI. No web code changed; browser tests and screenshots do not apply.

## Upgrade

For setup-managed installations, rerun the corresponding console setup command; do not hand-create an unmarked secrets file. For a hand-managed installation, create the reference unit’s nonsecret env file first, move the database URL and owner-token digest into the console user's 0600 secrets file, remove them from the service and shell secrets file, replace and delete the shell-secrets wrapper, and restart. Persist optional agent-session SSH forwarding with `ATCD_PASS_SSH_AGENT=1 atcd setup`; owner terminals and daemon Git retain it without this opt-in. This removes accidental exposure paths; same-user file access is still possible.

## Not done

No OS-user isolation, sandbox, or database migration. No UI change or screenshot is needed.
