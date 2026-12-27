# S3 Session hardening

Branch `fix/s3-session-hardening`. Specs: security.md (trust model and secrets), deployment.md (serve, service units, setup, and upgrades), terminal.md (environment), architecture.md (configuration), and coordinators.md (the brief).

## Scope

Implement option D of proposal 0009: read console bootstrap secrets directly from a private file, make Linux daemon processes non-dumpable, require a machine opt-in for SSH-agent forwarding, and add the environment-disclosure rule to coordinator briefs and project instructions. A dedicated console OS user remains deferred.

## Decisions

The secrets file accepts only the database URL and owner-token digest as single-quoted assignments. It must be a regular file owned by the console user with exactly mode 0600; symlinks are refused. An explicitly named missing file fails startup. A missing default file permits the one-release environment fallback. File values win, and environment secrets always produce a warning naming the migration step without their values.

Setup saves the secrets file before removing secrets from the service env file. It preserves the existing token digest, points the service environment at the file, and restarts when either file changes. Purge includes setup-owned secrets. The reference systemd unit follows the same file-based configuration.

`ATCD_PASS_SSH_AGENT=1` must come from the daemon's own service environment. Launches, provider sign-ins, and machine terminals enforce it, including entries in the session env file. Pane commands clear a stale SSH agent retained by an older tmux server before applying opted-in variables. Other agent sockets are absent from the inherited allowlist.

Linux daemon entry points apply `PR_SET_DUMPABLE=0` before dispatch and refuse startup if it fails. Other platforms use a no-op. Demo agent actors retain their existing process behavior.

## Tests

Validation covers file-based configuration, malformed files, permissions and ownership, precedence and warnings, migration and repeated setup, SSH-agent forwarding enabled and disabled, stale inherited sockets, and a Linux helper process whose environment cannot be opened by its same-user parent.

- Whole-package `go test -race` passed on SQLite for `cmd/atc-tower`, `cmd/atcd`, `deploy`, `internal/console`, `internal/console/coordinators`, `internal/daemon/agentenv`, `internal/daemon/clone`, `internal/daemon/login`, `internal/daemon/terminal`, `internal/processguard`, and `internal/setup`.
- Whole-package race tests passed on Postgres for `cmd/atc-tower`, `internal/console`, and `internal/console/coordinators`, using a disposable container with its data in tmpfs.
- `make stress` passed all 200 selected repetitions: 20 of each selected test, with the race detector on two CPUs beside CPU loaders. The final terminal tests passed another 40 repetitions under the same load.
- `mise x golangci-lint@2.15.0 -- make lint` and a final `golangci-lint run` passed with zero issues.
- `make hygiene` passed with the generic rules and the configured private denylist.

Tests used Go 1.26.12 and temporary home directories. Under heavy concurrent load, initial runs hit the existing ten-second console startup deadline and the coordinator package's ten-minute deadline. Final full-package runs passed without changing waits or timeouts; the startup test also passed three consecutive runs. No web code changed, so browser tests and screenshots were unnecessary.

## Upgrade

For setup-managed installations, rerun the corresponding console setup command. For a hand-managed installation, move the database URL and owner-token digest into the console user's 0600 secrets file, remove them from the service or wrapper environment, point `ATC_TOWER_SECRETS_FILE` at the file, and restart. Restart each daemon and opt in to SSH-agent forwarding only where needed. This removes accidental exposure paths; same-user file access is still possible.

## Not done

No OS-user isolation, sandbox, or database migration. No UI change or screenshot is needed.
