# X114 Redaction gaps

Branch `fix/x114-redaction-gaps`. Specs: security.md ("Secrets in data"), coordinators.md ("Autonomy"), console-api.md (approvals), data-model.md (`approval.decided`), worker-protocol.md (`message.report`), terminal.md ("Exit reports").

A security review found four places where text with the shape of a credential reached storage, events or another agent although security.md promises redaction. Each has a test that failed before the fix.

## Scope

1. **The redactor missed formats security.md lists** (`internal/redact`). An assignment matched only `api_key` or `private_key` among names holding `key`, so `SIGNING_KEY=`, `ACCESS_KEY:` and `key:` passed; it needed `:` or `=` right after the name, so every JSON member (`"password": "…"`) passed; a Google API key ending in `-` defeated the trailing `\b`; Slack refresh (`xoxe-`, `xoxe.xoxp-`) and client (`xoxc-`) tokens were not matched; and a group was replaced by its text's first occurrence in the match, so a name ending in its own value lost the name and kept the value. Now: the name holds `key`, `secret`, `token`, `passw(or)d` or `credential` anywhere, the name and value may be quoted, the Google pattern has no trailing boundary, Slack is `xox<letter>-` (and `xox<letter>.xox<letter>-`), and a group is replaced by its position (`FindAllStringSubmatchIndex`). Tests: `internal/redact/redact_test.go`, `internal/console/messaging/redaction_formats_test.go` (end to end through a send).
2. **A private key whose BEGIN line scrolled out of an exit report's 40-line tail was journaled and stored.** The PEM rule needed the BEGIN line. A second `private_key` rule, run after the first, takes everything from the start of the text through the last END line of a private key that no BEGIN line precedes. Both `atcd`'s `exitTail` and the console's `redactTail` use `redact.Text`, so both are covered. Test: `internal/daemon/terminal/pem_tail_test.go` (real tmux).
3. **Approval notes and approval inbox messages were stored unredacted.** The owner's note is redacted before `DecideApproval` (approve and deny), so the approval row, `approval.decided` and the coordinator's notice get the redacted text; a note over 2000 bytes after redaction is `400 invalid`. The inbox message of a launch and a relaunch approval (a message of the coordinator's session, quoting its prompt) is redacted before `CreateMessage`. Test: `internal/console/coordinators/approval_redaction_test.go`.
4. **A reply that `atcd` reports with `message.report` was stored as given.** The console redacts it before `TransitionMessage` and bounds it again to 8192 bytes, keeping its start. Test: `internal/console/messaging/report_reply_redaction_test.go`.

## Decisions

- **An END line with no BEGIN takes the base64 lines directly above it.** See Review fix: prose above the key body stays.
- **`key` only as the end of a secret-like name.** See Review fix.
- **A reported reply that grows past 8192 bytes is cut, not refused.** Refusing the report would leave the message unsettled; a send's body is refused instead because its sender is there to retry.
- **The approval's stored launch request is not redacted.** It holds the prompt that the approved launch sends, as every launch's prompt is kept; only the texts that are messages, events and notices are redacted.

## Tests

Under a temporary HOME with Go 1.26.12: the five new tests failed on `origin/main` and pass. `go test -race` of `internal/redact`, `internal/console`, `internal/console/messaging`, `internal/console/coordinators`, `internal/console/requests`, `internal/daemon/terminal`, `internal/daemon/usage`, `internal/daemon/work/remote`, `internal/protocol`, `internal/otel`, `internal/fixtures/capture`, `internal/integration` and `cmd/atc`; the store-touching packages on Postgres in tmpfs; the tmux test 20 runs under load (`make stress`); lint; `make hygiene`.

## Not done

- The coordinator is not told (`redacted`) that its approval's inbox message was redacted: `atc_launch`'s answer has no such field.

## Review fix

A security review asked for four changes; each has a test that failed before it.

1. **worker-protocol.md lost its title.** The first edit landed on line 1 and replaced `# Worker protocol`. The heading is back and the sentence on the reply's redaction and its 8192-byte bound is in the `message.report` row, where the event is defined.
2. **The orphan END rule took everything above a quoted END line.** It now matches only the contiguous base64 lines directly above an END line that no BEGIN precedes, so prose such as "the file must end with -----END OPENSSH PRIVATE KEY-----" keeps everything and a pane tail whose BEGIN scrolled off still loses the key body. The first lines of such a tail may be cut mid-line; they are base64 too. A line of plain word characters directly above an END line goes with it, which errs towards redacting. Tests: `TestTextReplacesOnlyTheSecret` (prose case unchanged, prose above a cut key stays), `internal/daemon/terminal/pem_tail_test.go` still passes. Body lines may carry a short prefix (a program's echo) and blank lines may lie between, as a pane prints them; the test now waits for each key line's echo before it types the next, so the terminal's echo cannot land in the middle of the program's output under load (20 runs in a row under load, `-race`, one CPU).
3. **`key` matched anywhere in a name.** It now counts only after `api`, `private`, `secret`, `access`, `signing`, `auth`, `encryption`, `master`, `client`, `license`, `ssh`, `session` or `service` (with or without `_` or `-`: `api_key`, `x-api-key`, `apiKey`, `SIGNING_KEY`). `Key: docs/specs/security.md`, `sort_key`, `keyboard`, `idempotency_key` ULIDs and `Primary key: ...` keep their values. A bare `key: <value>` is no longer redacted (it was too common in ordinary text); `secret`, `token`, `password` and `credential` still match anywhere in a name. security.md says so.
4. **A token across the 1500-byte prompt cut leaked its first part.** The prompt is redacted before the excerpt cut. Test: `TestAPromptTokenAcrossTheExcerptCutLeavesNoPiece`.
