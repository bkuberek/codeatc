# N3 More notification channels

Branch `feat/more-channels`. Specs: [notifications.md](../../docs/specs/notifications.md) and [proposal 0007](../../docs/proposals/0007-notifications.md).

## Scope

Add Pushover, Gotify, Matrix client-server delivery, and email through an SMTP relay. Each destination uses the existing encrypted credential record, primary/fan-out selection, durable batching, quiet hours, synthetic Test, and metadata-only delivery log. Settings provides replacement fields, setup prerequisites, and content previews for all four channels. A scoped hidden-field rule keeps unrelated provider fields out of each form, including on phones.

## Decisions

Pushover uses its fixed messages endpoint with normal priority and checks application acceptance. Gotify uses an application token in a header and plain text. Matrix sends `m.text` so default notice-suppression rules do not silence alerts. It uses a stable delivery ID as its transaction ID, bearer authentication, a literal text body, escaped HTML, and an empty mentions object. The receiving account must already belong to a dedicated unencrypted notification room; end-to-end encrypted rooms are outside this sender's contract.

SMTP requires verified STARTTLS before AUTH PLAIN or message data, including on explicitly permitted private networks. Configuration contains a username, app password, sender, and one recipient mailbox. Messages use a fixed subject, stable Message-ID, and multipart plain text plus escaped minimal HTML. SMTP 4xx and transport errors retry; 5xx, absent STARTTLS, and certificate verification failures produce sanitized permanent failures. Reply reads and the complete exchange are bounded.

Custom Gotify, Matrix, and SMTP hosts reuse connection-time address checks. Private permission remains bound to the exact host and effective port, with SMTP defaulting to 587. Credentials remain encrypted and write-only; blank edits and key rotation preserve every new field.

Migration `0032_notification_channels.sql` follows `0031_api_trackers` on the release integration branch. It extends the provider constraint on both backends. SQLite rebuilds the destination table with foreign keys checked afterward, preserving ciphertext, devices, queued jobs, and pacing timestamps.

## Tests

Provider tests use fake HTTP transports and loopback services. SMTP tests exercise a real local STARTTLS conversation, certificate rejection, absent STARTTLS, authentication ordering, temporary and permanent rejection, response limits, and MIME escaping. API tests cover encrypted save, blank replacement, and rotation for every new provider. Migration tests verify existing state, constraints, foreign keys, and cascading deletion.

Browser tests cover all four forms on desktop and phone, hidden replacement values after editing, local fake Gotify and Matrix test sends, and screenshots. Pushover and email forms are saved without contacting external services.

Go tests used a temporary home directory. Validation passed:

- `go test ./...` on SQLite.
- `go test ./internal/store ./internal/console/notifications` on a disposable tmpfs Postgres 16 database.
- `go test -race ./internal/console/notifications`.
- `node --test web/app/*.test.js`: all 289 tests.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: no issues.
- `ATC_BROWSER_TESTS=1 go test -tags browser ./internal/integration/browser/`: full suite, plus a focused rerun after fixing rendered field visibility.

Desktop and phone screenshots are saved outside the repository in `/tmp/n3-screenshots/`, including `notifications-desk-{pushover,gotify,matrix,email}-editor.png` and corresponding `notifications-phone-*-editor.png` files. The post-commit delivery check runs `make hygiene` with the configured denylist. The migration SQL was verified before renumbering; renumbering preserves its bytes. The branch is rebased onto the release integration branch, so migration numbering is contiguous.

## Not done

Matrix end-to-end encryption and real provider account acceptance checks are outside this task. Development verification uses synthetic data and local fakes.
