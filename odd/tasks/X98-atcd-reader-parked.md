# X98 A refresh during a slow read parks atcd's relay socket reader

Branch `fix/x98-atcd-reader-parked`. Specs: work.md ("Limits").

## Scope

Keep `atcd` reading a work relay's socket while a read or item read runs. Before this change, the goroutine that reads the socket took the relay's read lock to store the branch hints of every `refresh` frame. A read holds that lock for up to the 30-second read timeout, and an item read for up to 30 seconds more. The console sends `branches` with every refresh (the project's Refresh, every `atc_progress`, every hint update), and an empty list decodes as a non-nil slice, so a refresh during a slow API read parked the socket reader. While it was parked, `atcd` answered no ping and took no item request, and the console's or `atcd`'s keepalive could close the relay after 30 seconds (`machine_unreachable`).

## Decisions

- The socket reader never takes the read lock. It stores the latest hints under a small lock of their own; each read and item read hands them to the reader at its start, inside the read lock, as before. Hints that arrive during a read apply from the next read, which the same refresh triggers.
- The server hands hints to any reader that takes them (an unexported `setBranches` method) rather than to the heads reader's concrete type, so the relay tests observe what a reader receives. Only the heads reader has the method.
- work.md's "Limits" now says a running read never stops `atcd` reading the socket, and when hints apply.

## Tests

All Go commands use Go 1.26.12 and a temporary `HOME`. The package has no store, so there is no SQLite or Postgres split.

- New tests in `internal/daemon/work/refresh_test.go`, from the bug hunt's proof: a refresh during a held read must not stop pings (`TestRefreshDuringSlowReadStillAnswersPings`), a control without the refresh (`TestSlowReadStillAnswersPings`), and hints sent during a read reach the next read and not the running one (`TestRefreshHintsDuringReadReachNextRead`). On `origin/main` the first and third fail with "failed to wait for pong"; the control passes.
- `go test -race ./internal/daemon/work/...`: passes.
- `scripts/stress.sh` with the three new tests and the existing relay and heads-hint tests (`TestARelaySendsOnlyWhatChanged`, `TestARefreshReadsAtMostEveryTwoSeconds`, `TestAOnceRelayEndsAfterItsFirstRead`, `TestSessionBranchHeadAndReviewStates`, `TestLedgerHeadWinsSessionHint`): 160 runs, 20 each, with `-race` on two loaded CPUs, all pass.
- `golangci-lint run` and `make hygiene`: pass.

## Not done

The ticker loop still waits for an item read to finish before its next read; that is the "one read at a time" rule, not a socket stall.
