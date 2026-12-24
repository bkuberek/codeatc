# V12b Terminal, coordinator brief, and discovery review fixes

Branch `fix/v012-terminal`. Specs: terminal.md, coordinators.md, worker-protocol.md, roles.md, and session-discovery.md.

## Scope

Resolve the command-input safety and queue-backpressure findings, cover production review-policy briefs with golden files, and bound retries of failed executable lookups. Each area has its own commit and updates its original task record.

## Decisions

Refuse vim NORMAL mode without changing it. Re-capture the typed command before Enter and fail closed if the captured input does not match. Distinguish command refusals from a full pane queue.

## Tests

- Focused terminal, delivery, coordinator, discovery, and pane suites passed with the race detector. Terminal regression tests use isolated real tmux servers; retry-deadline tests use a deterministic clock.
- `go test -race ./...` ran on SQLite and on Postgres 16 in a disposable tmpfs container. Both runs passed every package except the known local `TestInstallScriptShellcheck` failure from the unavailable shellcheck shim.
- `go test -tags browser ./internal/integration/browser/` passed with the configured headless browser.
- `node --test web/app/*.test.js`: all 269 tests passed.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: zero issues.
- `make hygiene` is checked after the final commits, before pushing.

## Review fixes

The coordinator brief now has twelve production-policy golden combinations and respects a reviewer role that permits provider/model choice. Executable lookup failures wait the configured reconcile interval, invalidating immediately on changed process or command identity. Native release-asset names and loader metadata fail closed as wrapper evidence.

## Not done

No migrations or browser UI changes; no screenshots retained. No live provider sessions were controlled. Native macOS execution and an additional process-start check around lsof remain outside this fix; process identity caching continues to use the process snapshot's PID and start time. The disposable database container was stopped after validation.
