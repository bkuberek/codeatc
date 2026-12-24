# V12b Terminal, coordinator brief, and discovery review fixes

Branch `fix/v012-terminal`. Specs: terminal.md, coordinators.md, worker-protocol.md, roles.md, session-discovery.md, and notifications.md.

## Scope

Resolve the command-input safety and queue-backpressure findings, cover production review-policy briefs with golden files, bound retries of failed executable lookups, and preserve opted-in Google Chat console links. Each area has its own commit and updates its original task record.

## Decisions

Refuse unverifiable command input before Enter; a mode-less vim NORMAL prompt is detected through its post-typing history-search overlay. Re-capture the typed command before Enter and fail closed if the captured input does not match. Distinguish command refusals from a full pane queue.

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

## Round-two review fixes

Real Claude Code captures exposed inverse-space cursor cells that were mistaken for input, and cleanup keys sent together that Claude interpreted as Meta-Ctrl-U. Input parsing now removes one inverse-space cursor cell, including after typed text. Cleanup uses separate single-key calls, pauses, and re-captures after each: Escape only dismisses a recognized history-search overlay, and Ctrl-U only clears a recognizable nonempty prompt. Running turns, unreadable captures, and unknown layouts receive no cleanup keys. Unverified cleanup returns a manual-clearing error; Enter and command events remain withheld.

All eight supplied capture cases are fixtures. The two blank cursor files were derived by replacing only the prompt line in corresponding real captures with the reviewer's quoted bytes; the fixture README records that provenance. A real vim NORMAL capture has no indicator, so the spec no longer claims pre-typing mode detection. Its history-search result fails verification and is dismissed without Enter.

Round-two focused race-enabled tmux, delivery, daemon terminal, console terminal, and coordinator suites validate cursor parsing, history-search refusal, separate cleanup keys, re-capture ordering, running-turn safety, and cleanup failure reporting. Real tmux helpers verify plain-draft clearing and overlay dismissal without Enter.

Google Chat now escapes only the notification body and appends the explicitly opted-in console URL unchanged. Regression tests cover link enabled and disabled, body link neutralization, and byte-for-byte preservation of the console URL; the focused notifications suite passes with the race detector. The notifications spec states the same contract.

Round-two final validation: `go test -race ./...` on SQLite and Postgres 16 (disposable tmpfs container) passed every package except the known local `TestInstallScriptShellcheck` shim failure. The final tmux regressions passed with the race detector. The browser suite passed, all 270 Node tests passed, and lint reported zero issues. The database container was stopped. Hygiene is checked after the commits before pushing; no screenshots were retained because there are no browser UI changes.

## Round-three review fixes

Post-dialog Claude vim NORMAL can search history inline, leaving the prompt visible and putting `search prompts:` or `no matching prompt:` in the footer below the lower rule. Input recognition now refuses both prefixes before comparing typed text, including when a history entry exactly matches the command. Search cleanup sends Escape alone and polls for a recognizable prompt every 50 milliseconds for up to 500 milliseconds. It sends no Ctrl-U during search dismissal, preserves a restored draft for manual clearing, and never submits while search is active. The running-turn guard now checks only the footer, so a conversation mentioning `esc to interrupt` no longer blocks idle commands.

Four additional reviewer-supplied real Claude Code 2.1.353 captures are fixtures with documented provenance. Regressions cover inline no-match and empty-query states, exact and stale history matches, redraw polling, and footer-only interrupt/search recognition. Both real tmux adapters exercise an inline search whose loaded entry equals the attempted command and a delayed redraw after Escape; cleanup sends only Escape and no Enter.

Round-three validation: focused race-enabled tmux, delivery, daemon terminal, console terminal, and coordinator suites passed. Full `go test -race ./...` on SQLite and Postgres 16 passed every package except the known local `TestInstallScriptShellcheck` shim failure. The browser suite passed; all 270 Node tests passed; lint reported zero issues. The disposable tmpfs database container was stopped. Hygiene is checked after this commit before pushing. No migrations, browser UI changes, or retained screenshots; no live provider sessions were controlled by the implementation tests.
