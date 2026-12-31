# X110 Env-file secrets off the command line

Branch `fix/x110-env-secrets-argv`. Specs: terminal.md ("Launch command", "Machine terminals"), security.md ("Secrets in data").

## Scope

A security hunt proved that every launch and every machine terminal put each variable of the session, the values of `atcd`'s env file included, on two command lines: the `tmux` client's (`new-session ... -- /usr/bin/env -u SSH_AUTH_SOCK KEY=VALUE ... <cli> <args>`) and the pane process's, which the tmux server starts with the same arguments. Any local user reads a command line in `ps` or `/proc/<pid>/cmdline`, and process-accounting and audit tools keep it. The env file is refused unless it is mode 0600 because it holds secrets, and launch briefs were already kept off command lines for the same reason.

`atcd` now writes a pane's variables to a new mode-0600 file in `~/.local/state/atcd/pane-env/` (a 0700 directory), one `NAME='value'` line each. The pane runs `/bin/sh -c '<fixed script>' sh <file> <cli> <args>`: the script unsets `SSH_AUTH_SOCK`, opens the file, removes it with `/bin/rm`, sources the open descriptor with `set -a`, and `exec`s the CLI, so the pane's PID is still the CLI's. When tmux starts no session, `atcd` removes the file. Launches and machine terminals share the path (`paneCommand` in `internal/daemon/terminal/env.go`).

Other values on command lines that the hunt listed as specified (message bodies typed with `send-keys`) are left to their own tasks.

## Decisions

- **A fixed shell script and a private file, not `new-session -e` or an `atcd` helper.** `-e KEY=VALUE` is itself an argument of the `tmux` client, so it needs the tmux commands on standard input (`source-file -`), with tmux's own quoting rules and version differences. An `atcd` helper subcommand would need `atcd`'s path in every pane and a built binary in every test of the package. The shell is `/bin/sh` on Linux and macOS; its script is a constant that no value reaches, the file holds only single-quoted assignments, and the CLI and its arguments are passed as they are, so the only shell parsing is of text `atcd` wrote. The spec's "no shell" now reads "this is the pane's only shell".
- **Single-quote escaping.** Each value is written `'...'` with every `'` written `'\''`: inside single quotes the shell expands nothing, so `$`, backquotes, `$(...)`, newlines and semicolons stay literal. A name that is not a shell name refuses the pane (`spawn_failed`); the env file's own names already match that pattern.
- **`rm` by path.** The file may set `PATH`, so the script runs `/bin/rm`.

## Tests

- `TestQ6EnvFileSecretsStayOffTheCommandLine` (the hunt's test, kept) and `TestMachineTerminalEnvFileSecretsStayOffTheCommandLine`: real tmux, with a wrapper that records every `tmux` client's argument vector; both fail on `origin/main` with the invented secret on the `new-session` line and in `pane_start_command`, and pass with the fix. Both also check that the variable reached the CLI or the shell, and that the private file was removed.
- `TestPaneCommandPassesValuesThroughAPrivateFile`: values with quotes, backslashes, `$HOME`, backquotes, `$(...)`, newlines, an empty value, Unicode and a `PATH` that names no directory reach the CLI byte for byte, nothing in them runs, no value is in the command, the file is mode 0600 and is removed. `TestPaneCommandRefusesAnUnassignableName` covers the refusal and the removal of an unread file. `TestPaneCommandClearsInheritedSSHAgent` now runs the new command.
- `go test -race -timeout 20m ./internal/daemon/terminal/` passed (SQLite; the package does not touch the store), as did `./cmd/atcd/`, `./internal/demo/`, `./internal/console/terminal/` and `./internal/integration/`, the packages that run launches through this code.
- Stress gate: the five tests above plus `TestMachineTerminalLifecycle` and `TestMachineTerminalFailures`, whose rig helper changed, passed 20 runs each in a row with `-race` on two CPUs beside two busy loops (140 runs).
- `golangci-lint run` reports no issue.

## Not done

Message bodies typed into a pane with `tmux send-keys -l` and `codex queue --message` remain on command lines as messaging.md specifies; that is a separate decision.

## Review fix

A security review of the first version asked for three changes.

- **The file is removed before it is sourced.** Bash running as `sh` (the `/bin/sh` of macOS, and of some Linux distributions) ends the shell when a sourced file assigns a readonly variable (`UID`, `EUID`, `PPID`, `SHELLOPTS`, `BASHOPTS`). The first script sourced the file and then removed it, so the pane died and the file stayed. The script now opens the file on descriptor 3, removes it, and sources `/dev/fd/3`, which exists on Linux and macOS; the file is gone whatever the sourcing does. `paneEnvFile` also refuses those names, and `BASH_VERSINFO`, with `spawn_failed` naming the variable: the old `env NAME=value` accepted them, but the pane's shell cannot, and failing at launch is clearer than a pane that dies at start.
- **A sweep at bind.** `atcd` that stops between writing the file and starting tmux, or a close at launch before the pane's shell has read the file, leaves a file with secrets in `pane-env/`. `Bind` now removes the regular files named `env-*` there that are more than a minute old, long enough for the pane of an earlier `atcd` to have read its file. A younger file, a link, a directory and any other name stay. terminal.md ("Launch command") and security.md ("Secrets in data") say so.
- **The spec names the NUL refusal.** A value that holds a NUL was already refused; terminal.md now says so.
- `variables.list()` is only the environment of `atcd`'s own tmux clients; its comment says a pane's variables never go through it.

Tests: `TestPaneScriptRemovesTheFileWhenSourcingFails` runs the script under the machine's `/bin/sh` and under bash started as `sh` for each readonly name, and asserts the file is gone (fails on the first version on macOS and wherever bash is installed). `TestPaneCommandRefusesAReadonlyShellName` and `TestPaneCommandRefusesANULValue` cover the refusals and that nothing is written. `TestBindSweepsStalePaneEnvFiles` covers the sweep and what it leaves; `TestBindWithoutPaneEnvDirectory` covers a state directory without the directory.

## Purge fix

CI on a merge batch failed `setup-local`: after `atcd teardown --purge` the state directory was still there, because `pane-env/` (made once a terminal session opens) was not on the purge list. `purgeState` now removes the files directly in `pane-env/`, which includes the leftover temp files (`env-*`), and then the directory when empty; deployment.md lists `pane-env/` in the state table and in Teardown. `TestSetupJoinsInstallsAndTearsDown` writes pane-env files before `teardown --purge` and asserts that only the unknown file is left.
