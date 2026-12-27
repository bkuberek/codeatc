# X29 Prompt suggestion input

Branch `fix/x29-prompt-suggestion`. Spec: [terminal.md](../../docs/specs/terminal.md), "Launch command," "Commands," and "Clear input."

## Scope

Disable predicted next-prompt suggestions for every new or resumed Claude Code launch with the fixed argument `--settings '{"promptSuggestionEnabled":false}'`. Keep styled suggestion recognition for existing and observed sessions, and protect queued commands, message fallback, and clearing with regression tests.

## Decisions

The reported field cause is unproven. A live Claude Code 2.1.353 session in a disposable tmux server produced a predicted next prompt after a trivial tool-free turn. Its input row was `❯`, a nonbreaking space, SGR `2`, the suggestion, and SGR `0`. Typed draft text had no dim attribute and replaced the suggestion. The existing `commandPromptText` already ignores that captured suggestion, so no reader behavior change is justified. The existing real Codex capture likewise treats the dim `Ask Codex to do anything` hint as empty.

All production input guards preserve styling: queued commands call `Typer.Screen`, pane commands and Clear input use `Console.Screen` or `Observer.Screen`, and message fallback calls `Typer.Screen`. These read `capture-pane -p -e`, not plain `Capture`. The real tmux regression demonstrates why plain captures cannot be substituted.

A disposable live CLI launched with `NO_COLOR=1` rendered hints without SGR attributes. Such text cannot safely be distinguished from an owner's draft; the reader continues to count it as input rather than matching its wording or trying to clear it automatically. The daemon's base variable allowlist does not copy `NO_COLOR`, `FORCE_COLOR`, or `TERM`; its tmux server sets `default-terminal` to `screen-256color`. An explicit env-file entry or an inherited tmux server environment can still suppress styling, since the pane's `/usr/bin/env` command does not clear inherited variables. Neither was established for the reported worker, and this change does not alter environment policy.

Claude Code 2.1.353 documents `--settings <file-or-json>` in its help and accepted the setting in the live capture session. Disabling suggestions is a daemon-owned fixed setting, not a new configurable launch argument. The coordinator confirmed this decision after the capture did not reproduce a styled-reader failure.

## Tests

Real redacted fixtures cover a suggestion and a typed draft. Derived cases cover typed text followed by a suggestion, loss of styles, and an unknown layout. Clear input sends no keys for a suggestion-only composer and refuses an unknown layout without keys.

A fake agent in a disposable real tmux server draws a dim suggestion, removes it on typing, and redraws it after submission. The real delivery path submits a queued `/compact` before its message, with neither submission containing suggestion text. Launch tests cover the fixed settings argument on new and resumed Claude launches and its absence on Codex launches.

Validation results:

- `go test -race` passed for `internal/tmux` and `internal/daemon/delivery`.
- `scripts/stress.sh` passed 20 consecutive runs of each of six selected tests with `-race`, pinned to CPU 0 beside a busy loop: the two fixture/clear tests, real tmux command/message delivery, launch argument table, folder launch, and handle launch. No selected run skipped.
- `node --test web/app/*.test.js` passed all 330 tests.
- `mise x golangci-lint@2.15.0 -- make lint` passed with zero issues.
- `make hygiene` passed with the configured private denylist.
- Full `go test -race ./...` runs were started on SQLite and disposable Postgres. The SQLite run observed an unrelated `cmd/atc-tower` `TestServeRunsAndStopsCleanly` startup timeout under host load. Neither full run completed: the coordinator directed stopping local full-suite work and leaving it to CI. No timeout was increased and no unrelated test was changed. The coordinator report includes the local log paths.

## Not done

The original worker's cause is not established. Existing sessions retain their provider settings; styled suggestions remain supported, while unstyled nonempty input remains refused for commands and clearing. No UI changed, so no browser test or screenshot was needed. Disposable capture servers were stopped by socket path.
