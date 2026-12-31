# X147 Cost-only statusline corrections

Branch `fix/x147-cost-only-statusline`. Specs: metrics.md ("Claude status line drop file"), session-discovery.md ("Report to the console").

## Scope

Discovery now compares the selected cost value and source alongside the token and context counters before deciding whether to emit `usage.session`. A late statusline estimate, a change of source at the same value, a zero estimate, or a transition to or from an unknown estimate reaches the console without requiring a transcript append. The event uses the same cost snapshot that was compared.

Live corrections retain the existing reporting gap. Process exit and generation retirement flush a pending correction without that gap. Unchanged estimates do not produce duplicate reports.

## Tests

The original late-statusline proof and all added regression tests failed against `origin/main` before the fix. The regression tests cover price-table and unknown fallbacks, source changes at an equal value, zero estimates, withdrawn estimates, unchanged token/context payloads, reporting gaps, duplicate suppression, process exit, and generation retirement.

`go test -race ./internal/discovery` passed. The four new tests passed 20 runs each under CPU load with the race detector (80 total runs), using `scripts/stress.sh`. `mise x golangci-lint@2.15.0 -- make lint` and `make hygiene` passed. The changed package uses no database, and the change has no web UI component.
