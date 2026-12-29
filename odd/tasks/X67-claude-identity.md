# X67 Claude subscription identity follows live sign-in

Branch `fix/x67-claude-identity`. Specs: metrics.md (subscription detection and names), security.md (subscription fingerprints), console-api.md (subscriptions).

## Scope

Claude detection compares the live CLI organization with local account metadata before attaching an email. Matching organizations retain existing keys. Stale files use a separate live-organization key and that answer's email. The CLI is checked on metadata changes, on a wake, and every five minutes after an answer, with a ten-minute retry delay after failure. Switching remains visible even when local metadata stays stale.

## Decisions

The CLI exposes an organization identifier but no account identifier. Matching organizations permit the existing account-based digest for compatibility. A mismatch uses the approved five-element HMAC input with an `org:` identity and allowlisted plan. Mismatches log once without identifiers or email addresses. Failed or incomplete live answers use the file key without an email; signed-out answers clear detection.

No migration: the existing store replaces nonempty email reports for the same digest while retaining owner names. Correct reports repair mislabeled subscriptions. Switching changes the machine's current subscription while preserving previous usage attribution.

## Tests

Regression coverage includes macOS-style config-only metadata, Linux-style credentials metadata, unchanged compatible keys, stale-file account switches, a failed CLI, signed-out status, private-data-free mismatch logging, two subscriptions with distinct labels, repair by another machine, and preserved historical usage.

The usage package passed `go test -race` on SQLite and Postgres. Linux and Darwin vet passed for usage and store; golangci-lint reported zero issues. Hygiene passed with the private denylist. Under CPU load with the race detector, the final live identity, cadence, report and logging tests passed 20 times each (80 runs), and the store account-switch/history regression passed 20 times.

A whole SQLite store race run exceeded the default ten-minute package deadline in the unchanged idle-worker tests. Remaining whole-store and dependent console package checks were handed off for Linux verification; their macOS attempts were still running when the coordinator requested delivery.

## Not done

No UI change or migration. Existing historical attribution is not rewritten.
