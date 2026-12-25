# X6 Clear cursor tails and multiline drafts

Branches `fix/v13-review` and `fix/v13-review2`. Spec: [terminal.md](../../docs/specs/terminal.md#clear-input).

## Scope

Correct the release review's mid-cursor and multiline clear failures, preserve partial removed-text previews through errors, and reject the described running-turn and hidden-footer search screens.

## Decisions

Require column-zero markers, a verified composer frame, an idle footer, and a non-option row before clearing. Move to End with a separate key call and re-capture before Ctrl+U. If multiline cleanup stalls, send Down and End separately, require unchanged text, and retry within the existing bound. Refuse a second consecutive stall. Each subsequent Ctrl+U must reduce text or input rows, including newline-only progress. Bound attempts by twice the original input rows plus one, capped at 64. Compute removed text using common prefix and suffix boundaries rather than a greedy character subsequence; retain line breaks in previews. Return verified removed text on failure through relay and HTTP error fields and the human-readable error message; never put draft text in events or logs. No Enter is sent.

Recognize Claude's spinner/status, with or without an ellipsis, immediately above the input box, skipping its update notice and excluding completed past-tense duration statuses, and Codex's queue-message footer as working. Search dismissal needs observed idle-footer evidence; a full overlay hiding that evidence is refused without keys. Review fixtures are explicitly labeled reconstructions from the reviewer's descriptions, not byte-for-byte captures.

## Tests

Affected tmux, protocol, daemon terminal, console terminal, and CLI suites pass with race detection, including real disposable tmux. Regression coverage includes both providers' cursor tails, multiline deletion and newline-only progress, bounded/stalled cleanup, partial failure through the daemon and HTTP error, busy drafts, hidden-footer search, and a running turn appearing after cursor movement.

## Round-three live verification

A temporary Go harness called the production ClearInput against a disposable tmux server with temporary homes and dummy credentials. Claude Code 2.1.353 cleared a two-line draft with the cursor on line one and returned both lines with a newline. Its model dialog and queued connection-retry turn received no keys. The retry capture includes an update notice between the active spinner and input box. Codex 0.172.0 was installed, rather than the reviewer's 0.179.0: its folder-trust dialog received no keys, and its multiline draft hid the idle footer and was safely refused without keys. Styled captures with placeholder paths are in `internal/tmux/testdata/command-prompts/live-*.ansi`. All live agents and their tmux server were stopped.

The targeted tmux and nested-session regression tests pass with race detection. All 289 JavaScript tests pass, and golangci-lint 2.15.0 reports no issues.

## Release validation

The complete affected race suites pass on SQLite and PostgreSQL 16 in tmpfs. The full PostgreSQL Go suite passes. The final enabled CLI/MCP, console, coordinator, tmux and desktop/phone browser checks pass. A partial first-line failure returns exactly `first line one`, preserving its spaces. All 289 JavaScript tests and golangci-lint pass. The existing release switch is enabled for v0.14.0 in a separate commit; the main X6 record documents the unrelated full-browser failures and their focused retries.
