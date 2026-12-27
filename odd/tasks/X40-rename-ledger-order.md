# X40 Rename ledger ordering

Branch `fix/x40-rename-ledger`. Spec: [terminal.md, Session naming](../../docs/specs/terminal.md#session-naming). CI failure ledger issue: #64.

## Scope

A tmux rename recorded its successful journal outcome before writing the new session name to `launches.json`. This let a reader observe completion with a stale launch target, and a daemon crash could preserve that mismatch. The terminal handler now persists the target before journaling either `renamed:<name>` or `named`, preserving the window and pane IDs.

## Decisions

This is a product ordering defect, option (a), rather than an asynchronous-ledger test contract. A completed rename must imply that the existing launch ledger entry follows the tmux session. A failed write leaves the request unapplied. On retry, including after a daemon restart, an already named session repairs the ledger before recording completion; this also covers the fallback name. The terminal spec states this ordering.

The ordering regression inspects the on-disk ledger at the exact journal boundary, without depending on scheduling. Another regression forces the ledger's atomic replacement to fail, checks that no completion was journaled, and restarts with the stale ledger before retrying, for both the requested and fallback names. Both regressions fail against the original implementation and pass with the fix. All tmux sessions use disposable test sockets.

## Tests

The targeted regressions pass with `-race`. `scripts/stress.sh -c 0 -n 20` passes for the original attached-client rename test and both new regressions: 60 top-level test runs, 20 consecutive runs per test, with `-race` pinned to CPU 0 beside a busy loop. The retry regression covers both requested and fallback names on every run. Go tests use Go 1.26.12 under a temporary `HOME` with the machine's module and build caches.

`go test -race ./internal/daemon/terminal/` passes for the whole package. `mise x golangci-lint@2.15.0 -- make lint` passes with no issues. `make hygiene` passes with the generic rules and private denylist.

## Not done

No UI or store behavior changes. This package does not use a database, so no Postgres run is needed. The full repository test suite is left to CI, as required.
