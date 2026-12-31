# X114 Redaction gaps

Branch `fix/x114-redaction-gaps`. Specs: security.md ("Secrets in data"), coordinators.md ("Autonomy"), console-api.md (approvals), data-model.md (`approval.decided`), worker-protocol.md (`message.report`), terminal.md ("Exit reports").

A security review found four places where text with the shape of a credential reached storage, events or another agent although security.md promises redaction. Each has a test that failed before the fix.

## Scope

1. **The redactor missed formats security.md lists** (`internal/redact`). An assignment matched only `api_key` or `private_key` among names holding `key`, so `SIGNING_KEY=`, `ACCESS_KEY:` and `key:` passed; it needed `:` or `=` right after the name, so every JSON member (`"password": "…"`) passed; a Google API key ending in `-` defeated the trailing `\b`; Slack refresh (`xoxe-`, `xoxe.xoxp-`) and client (`xoxc-`) tokens were not matched; and a group was replaced by its text's first occurrence in the match, so a name ending in its own value lost the name and kept the value. Now: the name holds `key`, `secret`, `token`, `passw(or)d` or `credential` anywhere, the name and value may be quoted, the Google pattern has no trailing boundary, Slack is `xox<letter>-` (and `xox<letter>.xox<letter>-`), and a group is replaced by its position (`FindAllStringSubmatchIndex`). Tests: `internal/redact/redact_test.go`, `internal/console/messaging/redaction_formats_test.go` (end to end through a send).
2. **A private key whose BEGIN line scrolled out of an exit report's 40-line tail was journaled and stored.** The PEM rule needed the BEGIN line. A second `private_key` rule, run after the first, takes everything from the start of the text through the last END line of a private key that no BEGIN line precedes. Both `atcd`'s `exitTail` and the console's `redactTail` use `redact.Text`, so both are covered. Test: `internal/daemon/terminal/pem_tail_test.go` (real tmux).
3. **Approval notes and approval inbox messages were stored unredacted.** The owner's note is redacted before `DecideApproval` (approve and deny), so the approval row, `approval.decided` and the coordinator's notice get the redacted text; a note over 2000 bytes after redaction is `400 invalid`. The inbox message of a launch and a relaunch approval (a message of the coordinator's session, quoting its prompt) is redacted before `CreateMessage`. Test: `internal/console/coordinators/approval_redaction_test.go`.
4. **A reply that `atcd` reports with `message.report` was stored as given.** The console redacts it before `TransitionMessage` and bounds it again to 8192 bytes, keeping its start. Test: `internal/console/messaging/report_reply_redaction_test.go`.

## Decisions

- **An END line with no BEGIN takes everything above it.** Nothing tells a key's first line from the text above it (a pane prints prefixes such as a program's echo), so the whole start of the text goes. A false positive costs context; a false negative leaks a key.
- **`key` anywhere in a name.** security.md already said "a name that holds `key`"; the code narrowed it. Names such as `sort_key: created_at_desc_index` now lose their value, which is the stated trade-off of the redactor.
- **A reported reply that grows past 8192 bytes is cut, not refused.** Refusing the report would leave the message unsettled; a send's body is refused instead because its sender is there to retry.
- **The approval's stored launch request is not redacted.** It holds the prompt that the approved launch sends, as every launch's prompt is kept; only the texts that are messages, events and notices are redacted.

## Tests

Under a temporary HOME with Go 1.26.12: the five new tests failed on `origin/main` and pass. `go test -race` of `internal/redact`, `internal/console`, `internal/console/messaging`, `internal/console/coordinators`, `internal/console/requests`, `internal/daemon/terminal`, `internal/daemon/usage`, `internal/daemon/work/remote`, `internal/protocol`, `internal/otel`, `internal/fixtures/capture`, `internal/integration` and `cmd/atc`; the store-touching packages on Postgres in tmpfs; the tmux test 20 runs under load (`make stress`); lint; `make hygiene`.

## Not done

- The coordinator is not told (`redacted`) that its approval's inbox message was redacted: `atc_launch`'s answer has no such field.
