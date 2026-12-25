# X6 Clear cursor tails and multiline drafts

Branch `fix/v13-review`. Spec: [terminal.md](../../docs/specs/terminal.md#clear-input).

## Scope

Correct the release review's mid-cursor and multiline clear failures, preserve partial removed-text previews through errors, and reject the described running-turn and hidden-footer search screens.

## Decisions

Move to End with a separate key call and re-capture before Ctrl+U. Each subsequent Ctrl+U must reduce text or input rows, including newline-only progress. Bound attempts by twice the original input rows plus one, capped at 64. Return verified removed text on failure through relay and HTTP error fields and the human-readable error message; never put draft text in events or logs. No Enter is sent.

Recognize Claude's spinner/status immediately above the input box and Codex's queue-message footer as working. Search dismissal needs observed idle-footer evidence; a full overlay hiding that evidence is refused without keys. Review fixtures are explicitly labeled reconstructions from the reviewer's descriptions, not byte-for-byte captures.

## Tests

Affected tmux, protocol, daemon terminal, console terminal, and CLI suites pass with race detection, including real disposable tmux. Regression coverage includes both providers' cursor tails, multiline deletion and newline-only progress, bounded/stalled cleanup, partial failure through the daemon and HTTP error, busy drafts, hidden-footer search, and a running turn appearing after cursor movement.
