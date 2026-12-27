# X44 Notification collection-window test isolation

Branch `fix/x44-notification-window`. Specs: notifications.md ("Verification"), messaging.md ("Outbound owner alerts").

## Scope

Fix the notification batch test's attribution of HTTP requests, not product scheduling. Its fake webhook counted every request, including a failed JSON decode, as a delivery. An unrelated readiness probe could therefore report "collection window skipped" without a notification being sent early.

## Evidence and decisions

Local instrumentation recorded the injected module and store clocks at `1798113600000`, the job's `created_at` at that same instant, and `due_at` at `1798113615000`. The first dispatch sent nothing. The first real payload at the deadline had kind `message`, count 1, the stored message preview, and `occurred_at` equal to the deadline. Enqueue uses the store's injected clock; dispatch passes the module's matching injected clock to the due-job query. Neither decision uses database wall time.

Injecting `GET /healthz` before the first dispatch deterministically reproduced the original failure. The original handler decoded an empty envelope (version 0, no ID, count 0), ignored the decode error, and incremented its call counter. This is a test bug (a cross-package flake), not an early batch. The matching caller is the released-port readiness probe in `internal/console/serve_test.go`: `answers` sends `GET /healthz` to an address that `freeAddr` no longer owns. Concurrent test packages can reuse that port. X43 removes that probe separately; this task makes the receiving test robust independently. The original CI request was not captured, so its exact caller is inferred from this matching probe and the deterministic reproduction.

The fake now accepts only POSTs to this test's unique destination path with a decodable envelope. Regression controls reject the readiness GET, a valid foreign webhook on another path, and malformed JSON on the destination path without consuming delivery or retry counters. The test checks the persisted collection deadline, no delivery at enqueue or at 14.999 seconds, and the correct message envelope at exactly 15 seconds. Existing retry, restart/read suppression, pacing, and quiet-hour digest checks remain. The notification spec documents these verification requirements; product code and messaging behavior are unchanged.

## Tests

- Before the fix, an injected `GET /healthz` reproduced "collection window skipped" under `-race` with the matching clock and deadline evidence above.
- Focused `go test -race ./internal/console/notifications -run '^TestBatchRetryAndSuppressionAfterRead$' -v`: passed after the fix.
- Whole changed package, `go test -race ./internal/console/notifications/`: passed on SQLite under a temporary HOME with Go 1.26.12 and local module/build caches.
- `make stress`: passed all 20 runs of the changed test with `-race` under CPU load. On macOS, the repository script uses all CPUs with two busy-loop loaders because `taskset` is unavailable.
- `make lint`: passed, zero issues, with the already-installed golangci-lint 2.15.0. The requested `mise x golangci-lint@2.15.0 -- make lint` could not install its copy because artifact attestation verification failed; verification was not bypassed.
- `make hygiene`: passed with exit code 0 before committing; the post-commit check is also required before pushing.

## Not done

No product change, UI change, migration, issue-label edit, or pull request. No screenshots are needed. Docker's daemon is unavailable, so Postgres coverage remains with CI. X43 owns removal of the foreign readiness probe.
