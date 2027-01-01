# X126 Text fields written to the store

Branch `fix/x126-text-fields`. Specs: worker-protocol.md ("Common rules"), console-api.md, work.md ("atc_progress").

## Scope

Postgres refuses a null character in `text` and in `jsonb`. A request field that reached the store with one answered `500 internal`, which `atcd` maps to "try again in 5 seconds", so an agent retried a call that could never succeed. An earlier task closed that for progress notes and message bodies only. This task audits the other text fields and closes the class.

The audit listed every route that reads a JSON body (`protocol.DecodeBody` and `protocol.DecodeJSON`: about 90 call sites across the console modules: launches, stops, renames, projects, roles, folders, repositories, schedules, requests and answers, approvals, settings, notification rules, sign-in, subscriptions, checkouts and the machine routes `atcd` posts to). A per-field check would leave the next field unchecked, so the boundary refuses the null instead:

- `decodeJSON` refuses any JSON string, key or value at any depth, that holds the escape `\u0000` with `400 invalid`. That covers the schedule send body the review of the earlier task named (`normalizeSend` kept the body as raw JSON), a schedule's name and action, and every `jsonb` column a body fills. An escaped backslash (`\\u0000`) is not a null and passes.
- Invalid UTF-8 needs no check: Go's JSON decoder turns it into U+FFFD, which Postgres accepts. Multipart file names go through `SanitizeFilename`, which already drops control characters and invalid bytes. Frames that `atcd` relays over a WebSocket (screens, work, files, logins) are streamed to the browser and not stored.
- `atc_progress` notes: a control character of any kind and U+2028 or U+2029 are `400 invalid` (the separators are not control characters in Unicode, and a browser draws them as a line break). The `atc progress --help` text and the MCP tool's `note` description say so.

## Decisions

- One check at the decode boundary, not one per field. The refusal names no field (the body is not echoed). The spec states the rule once, in the worker protocol's common rules.
- The note's rule is written into `ProgressBody.Check` as well as the earlier task's change to it: the two say the same thing, and whichever lands second leaves one redundant case.

## Tests

- `internal/protocol/nul_test.go`: a null in a value, a key, a nested value, a list item and after an escaped quote is `invalid`; `\\u0000`, `\u0001` and other escapes pass. It fails on `origin/main`.
- `internal/console/schedules/nul_test.go`: a schedule created or changed with a null in its send body, name or target is `400 invalid` (the body and change cases answered 201 and 200 on `origin/main`).
- `internal/protocol/work_test.go`: notes with a null, a tab, an escape, invalid UTF-8, U+2028 and U+2029 are refused.
- `cmd/atc` and `internal/mcpserver`: the help text and the tool description name the control characters.

## Not done

Nothing stored is read back through the check: a null already in a database is not touched.

## Review fix: atcd scrubs a null character

The console's refusal of a null made a null from atcd's own sources (a discovery title, an event payload) fail a whole heartbeat or upload batch with `400 invalid`, and atcd resends the same batch, so the upload stayed wedged. `protocol.ScrubNUL` replaces each `\u0000` escape with U+FFFD; `Journal.Append` applies it to an event's data and the link client to every request body. The console keeps its refusal. Spec: `worker-protocol.md`, "No null character in a body". Tests: `internal/protocol/nul_test.go`, `internal/protocol/link/nul_test.go` (heartbeat title and upload payload reach a decoding console scrubbed) and `internal/daemon/journal/journal_test.go`; the last two fail without the fix.
