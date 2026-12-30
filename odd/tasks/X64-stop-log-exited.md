# X64 Stop logging for exited children

Branch `fix/x64-stop-log-exited`. Spec: terminal.md (Stop).

## Scope

Classify failed child owner and argv reads as already exited when a wrapped gone error or fresh process probe confirms exit. Log these at debug; retain a warning for unreadable live processes. Signal eligibility and scope decisions remain unchanged.

## Decisions

Use the existing process probe, which already classifies zombies as gone on both supported platforms, rather than changing reader behavior for other callers.

## Tests

Added deterministic tests for wrapped gone errors and live versus gone probes for both read failures. These tests start no processes and need no stress gate. Validation includes package race tests, Linux and Darwin daemon vet, lint, and hygiene.

The focused cleanup selection passed with race detection; the new classification tests passed 20 race-enabled runs. Linux and Darwin daemon vet and lint passed. The full terminal package run failed a read-only-folder argument assertion and old-server capture assertions, then hit the ten-minute timeout during upkeep coverage. Full-package validation is therefore not green. No real-process tests were added or changed; platform reader implementations are reused without modification.

Review fix: a wrapped "file not found" (for example a missing ps) no longer counts as exited by itself; only proc.ErrGone or ESRCH do, and any other read error needs a fresh probe that says the process is gone. The left-running line stays at Info, as before X64, because most protected processes (tmux, shared Codex helpers) are expected.
