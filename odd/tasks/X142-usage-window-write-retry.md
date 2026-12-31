# X142 Usage window journal retries

Branch `fix/x142-usage-window-write-retry`. Spec: [metrics.md](../../docs/specs/metrics.md), “Claude status line drop file.”

## Scope

A failed usage window journal write previously advanced the reader's last-reported state. An unchanged drop file then never retried that reading, even after the refresh interval. The reader now records each window only after its journal write succeeds, so a subsequent poll retries an unchanged failed reading while preserving successful windows' deduplication.

## Decisions

Window selection, emission, and acknowledgement share the reader's mutex. The status line reader, Codex probe, and subscription detector all use this path, retaining their existing gap and refresh rules without maintaining a separate retry queue.

## Tests

- The new regression tests failed against unchanged `origin/main` product code for initial, changed, and refreshed readings, and for either window failing independently.
- `go test -race ./internal/daemon/usage` passed, including the existing gap, expiry, Codex, attribution, and real-journal tests.
- `scripts/stress.sh -n 20 -run '^TestFailedWindow' ./internal/daemon/usage` passed: 40 top-level test runs under the race detector on two CPUs beside two CPU loaders.
- `mise x golangci-lint@2.15.0 -- make lint` passed.
- `make hygiene` passed after committing.

## Not done

No UI or schema changes. The changed package uses no console store, so Postgres and browser runs do not apply.
