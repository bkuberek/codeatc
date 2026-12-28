# G26 Radar conversation disclosure and newest messages

Branch `fix/radar-conversation`. Spec: console-api.md, “The radar / Conversation”.

## Scope

The pinned session's conversation has a keyboard-operable disclosure button with its loaded message count. The browser remembers collapse across reloads. Collapsing cancels pending reads and stops the live watch; expanding catches up while the radar is visible.

Radar conversations display newest messages first, including live arrivals, and append older pages below. The shared conversation component takes options for this behavior so other callers retain their order. The composer remains below the bounded scrolling list.

## Decisions

The count is the loaded count, with a plus sign when older pages remain. Collapse retains loaded messages in memory without fetching to update the count. The remembered choice applies to the radar across pinned sessions.

## Tests

Validation covers desktop and phone layouts, actual document reload, expansion catching up, newest-first live arrivals, and the existing radar conversation paging and composer flows. All waits use conditions.

- `node --test web/app/*.test.js`: all 384 tests passed initially. Loaded reruns passed 383 and hit the known X57 markdown long-URL timing assertion.
- Chrome stable with `-race`: disclosure reload, catch-up and live-order checks passed on desktop and phone in both themes, on SQLite and a disposable tmpfs Postgres instance.
- The existing radar conversation paging/composer checks complete before the command-center flow fails at its later broadcast selection assertion (`radar_command_test.go:1013`, one chosen recipient instead of two). The unchanged G25 base `33d3651f` reproduces the same failure. The full command-center stress gate therefore remains blocked by that pre-existing failure.
- `TestRadarShowsHostileMarkupAsText` passed with Chrome stable and `-race`.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: zero issues.
- `make hygiene`: passed with the configured private denylist.

- Original disclosure stress: 20 consecutive rounds with race detection and CPU load.

## Review fixes

Discard disconnected cached ranges and stale cursors on refresh. The same-panel regression adds 105 messages while collapsed and pages through all 150 exactly once in newest-first order. Live arrivals now assert the visible message identity and offset within two pixels.

Review validation after merging current main: web unit tests, lint, and hygiene passed. Chrome stable disclosure stress passed 20 consecutive repetitions with race detection and two CPU loaders in 2,386 seconds. A separate disclosure run passed and captured desktop and phone screenshots. The updated command-center paging assertion passed before the known broadcast-selection failure at line 1021; its whole-test stress gate remains blocked by that failure. The radar/conversation area suite reported that same failure and a thousand-blip context deadline, then reached its 60-minute package limit while running the toolbar test. These area-wide failures remain outside this review fix; no passing area-suite result is claimed.

## Not done

The full browser package and full Go suite are left to CI, as requested. No production store code changed. This task does not fix the baseline broadcast selection failure.
