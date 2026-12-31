# X99: a NUL in a progress note or message body

Branch `fix/x99-nul-in-bodies`. Specs: work.md ("atc_progress"), messaging.md (limits of a message).

## Cause

`ProgressBody.Check` refused only line breaks in a note, and `SendBody.Validate` checked no character of the body. Postgres refuses a NUL in text, so the store write failed and the console answered `500 internal`. `atcd` maps that to "unavailable, try again", so an agent retried a call that could never succeed, and each `atc_progress` retry spent one of the lane's 60 calls an hour. SQLite accepts a NUL, so the SQLite suite never saw it.

## Fix

- A progress note refuses every control character (a line break, a tab, a NUL) and text that is not UTF-8: `400 invalid`.
- A message body refuses a NUL and text that is not UTF-8: `400 invalid`. Escape sequences, tabs and line breaks stay allowed in a body (pasted tool output).
- Specs updated: work.md and messaging.md.

## Tests

- `TestNULInNoteAndBodyIsInvalid` (`internal/console/work`) fails on `origin/main` on SQLite and on Postgres (`500 internal`), and passes after.
- Table cases in `TestProgressBodies` and `TestSendBodyValidateAndRefusal`.
- `go test -race` of `internal/protocol` and `internal/console/work` on SQLite and on Postgres.
